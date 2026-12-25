// Package ledger writes down what the checks found and derives everything else:
// spans, incidents and the alerts that have to go out. One check is one
// transaction, so a crash never leaves an incident without its alert.
package ledger

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"net/url"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schema string

type Ledger struct{ db *sql.DB }

// Service is what the ledger has to know about a monitored service.
type Service struct {
	Name     string
	Target   string
	MaxGap   time.Duration // after this long without a check the state is unknown
	Failures int           // failed checks in a row that make an incident
	Channels []string      // where its alerts go
	Cooldown time.Duration // between two "down" alerts
	ID       int64         // set by Sync
}

type Check struct {
	At      time.Time
	Status  string // up, down or timeout
	Latency time.Duration
	Code    int
	Error   string
}

func Open(path string) (*Ledger, error) {
	q := url.Values{"_txlock": {"immediate"}, "_pragma": {
		"busy_timeout(10000)", "journal_mode(WAL)", "synchronous(NORMAL)", "foreign_keys(ON)",
	}}
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Opaque: url.PathEscape(path), RawQuery: q.Encode()}).String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &Ledger{db}, nil
}

func (l *Ledger) Close() error { return l.db.Close() }

func (l *Ledger) write(ctx context.Context, f func(tx *sql.Tx) error) error {
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := f(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// Sync makes the services in the list the active ones and sets their IDs. A
// service keeps its ID and history as long as it keeps its name. If a service
// left the configuration, its open incident ends as "unmonitored".
func (l *Ledger) Sync(ctx context.Context, services []*Service) error {
	return l.write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE services SET position = 0`); err != nil {
			return err
		}
		for i, s := range services {
			err := tx.QueryRow(`INSERT INTO services (name, target, max_gap, position) VALUES (?, ?, ?, ?)
				ON CONFLICT (name) DO UPDATE SET target = excluded.target, max_gap = excluded.max_gap, position = excluded.position
				RETURNING id`, s.Name, s.Target, s.MaxGap.Milliseconds(), i+1).Scan(&s.ID)
			if err != nil {
				return err
			}
		}
		// The end is the last check: nobody looked after that.
		_, err := tx.Exec(`UPDATE incidents SET ending = 'unmonitored', resolved_at = MAX(started_at,
				COALESCE((SELECT MAX(ended_at) FROM spans WHERE spans.service_id = incidents.service_id), 0))
			WHERE resolved_at IS NULL AND service_id IN (SELECT id FROM services WHERE position = 0)`)
		if err != nil {
			return err
		}
		_, err = tx.Exec(`UPDATE alerts SET due_at = NULL WHERE sent_at IS NULL AND kind = 'down'
			AND incident_id IN (SELECT id FROM incidents WHERE ending = 'unmonitored')`)
		return err
	})
}

// Record stores a check with all its consequences. It reports whether an
// incident began or ended.
func (l *Ledger) Record(ctx context.Context, s *Service, c Check) (changed bool, err error) {
	err = l.write(ctx, func(tx *sql.Tx) error {
		up := c.Status == "up"
		at, gap, err := extendSpan(tx, s, up, c.At.UnixMilli())
		if err != nil {
			return err
		}
		_, err = tx.Exec(`INSERT OR REPLACE INTO checks (service_id, at, status, latency, code, error) VALUES (?, ?, ?, ?, ?, ?)`,
			s.ID, at, c.Status, c.Latency.Milliseconds(), c.Code, c.Error)
		if err != nil {
			return err
		}
		if up {
			if _, err := tx.Exec(`UPDATE services SET streak = 0 WHERE id = ?`, s.ID); err != nil {
				return err
			}
			changed, err = closeIncident(tx, s, at)
			return err
		}
		// Failures before and after a long gap are not "in a row".
		var streak int
		var since int64
		err = tx.QueryRow(`UPDATE services SET
				bad_since = CASE WHEN streak = 0 OR ?1 THEN ?2 ELSE bad_since END,
				streak    = CASE WHEN ?1 THEN 1 ELSE streak + 1 END
			WHERE id = ?3 RETURNING streak, bad_since`, gap, at, s.ID).Scan(&streak, &since)
		if err != nil || streak < s.Failures {
			return err
		}
		changed, err = openIncident(tx, s, since, at, c.Error)
		return err
	})
	return changed && err == nil, err
}

// extendSpan adds a check to the timeline. A state lasts until the next check;
// if that comes too late, it lasts until the last one and the rest is unknown.
// It returns the time under which the check is filed: if the clock was set back
// that is the time of the last check, as the timeline never runs backwards.
func extendSpan(tx *sql.Tx, s *Service, up bool, at int64) (filed int64, gap bool, err error) {
	var id, ended int64
	var wasUp bool
	err = tx.QueryRow(`SELECT id, up, ended_at FROM spans WHERE service_id = ? ORDER BY ended_at DESC, id DESC LIMIT 1`, s.ID).
		Scan(&id, &wasUp, &ended)
	first := errors.Is(err, sql.ErrNoRows)
	if err != nil && !first {
		return 0, false, err
	}
	if !first {
		at = max(at, ended)
		gap = at-ended > s.MaxGap.Milliseconds()
		if !gap {
			if _, err := tx.Exec(`UPDATE spans SET ended_at = ? WHERE id = ?`, at, id); err != nil {
				return 0, false, err
			}
		}
	}
	if first || gap || wasUp != up {
		_, err = tx.Exec(`INSERT INTO spans (service_id, up, started_at, ended_at) VALUES (?, ?, ?, ?)`, s.ID, up, at, at)
	} else {
		err = nil
	}
	return at, gap, err
}

func openIncident(tx *sql.Tx, s *Service, since, now int64, cause string) (bool, error) {
	var id int64
	err := tx.QueryRow(`INSERT INTO incidents (service_id, started_at, cause) VALUES (?, ?, ?)
		ON CONFLICT DO NOTHING RETURNING id`, s.ID, since, cause).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil // is open already
	}
	if err != nil {
		return false, err
	}
	for _, channel := range s.Channels {
		// Within the cooldown the alert waits. If the incident is over by then,
		// closeIncident has taken it back.
		var last sql.NullInt64
		err := tx.QueryRow(`SELECT MAX(sent_at) FROM alerts JOIN incidents ON incidents.id = incident_id
			WHERE service_id = ? AND channel = ? AND kind = 'down'`, s.ID, channel).Scan(&last)
		if err != nil {
			return false, err
		}
		due := now
		if last.Valid {
			due = max(now, last.Int64+s.Cooldown.Milliseconds())
		}
		if _, err := tx.Exec(`INSERT INTO alerts (incident_id, channel, kind, due_at) VALUES (?, ?, 'down', ?)`, id, channel, due); err != nil {
			return false, err
		}
	}
	return true, nil
}

func closeIncident(tx *sql.Tx, s *Service, now int64) (bool, error) {
	var id int64
	err := tx.QueryRow(`UPDATE incidents SET resolved_at = ?, ending = 'recovered'
		WHERE service_id = ? AND resolved_at IS NULL RETURNING id`, now, s.ID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// Whoever was not told that it is down does not need to know that it is up.
	// After an attempt we cannot be sure: the message may have arrived although
	// the answer did not. Then "up" is sent, which also says what happened.
	if _, err := tx.Exec(`INSERT INTO alerts (incident_id, channel, kind, due_at)
		SELECT incident_id, channel, 'up', ? FROM alerts WHERE incident_id = ? AND kind = 'down' AND attempts > 0`, now, id); err != nil {
		return false, err
	}
	_, err = tx.Exec(`UPDATE alerts SET due_at = NULL WHERE incident_id = ? AND kind = 'down' AND sent_at IS NULL`, id)
	return true, err
}

// Purge deletes checks before one time and spans before another.
func (l *Ledger) Purge(ctx context.Context, checks, spans time.Time) error {
	return l.write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM checks WHERE at < ?`, checks.UnixMilli()); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM spans WHERE ended_at < ?`, spans.UnixMilli())
		return err
	})
}
