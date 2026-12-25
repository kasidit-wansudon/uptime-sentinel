package ledger

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Alert is a message that is due, with everything needed to write it.
type Alert struct {
	ID       int64
	Kind     string // down or up
	Service  string
	Target   string
	Cause    string
	Started  time.Time
	Resolved time.Time // zero while the incident is open
	Attempts int       // this one included
}

// Claim returns the oldest alert that is due for a channel, or nil. The attempt
// is counted and the next one scheduled before anything is sent. If the process
// dies in the middle, the message is repeated later: twice is better than never.
//
// An alert waits for the older ones about the same service. Otherwise an "up"
// that is being repeated could arrive after the "down" of the next incident.
func (l *Ledger) Claim(ctx context.Context, channel string, now time.Time) (*Alert, error) {
	var a Alert
	err := l.write(ctx, func(tx *sql.Tx) error {
		var started int64
		var resolved sql.NullInt64
		err := tx.QueryRow(`SELECT a.id, a.kind, s.name, s.target, i.cause, i.started_at, i.resolved_at, a.attempts + 1
			FROM alerts a JOIN incidents i ON i.id = a.incident_id JOIN services s ON s.id = i.service_id
			WHERE a.channel = ? AND a.sent_at IS NULL AND a.due_at <= ?
			AND NOT EXISTS (SELECT 1 FROM alerts b JOIN incidents j ON j.id = b.incident_id
				WHERE j.service_id = i.service_id AND b.channel = a.channel AND b.id < a.id AND b.sent_at IS NULL AND b.due_at IS NOT NULL)
			ORDER BY a.due_at, a.id LIMIT 1`, channel, now.UnixMilli()).
			Scan(&a.ID, &a.Kind, &a.Service, &a.Target, &a.Cause, &started, &resolved, &a.Attempts)
		if err != nil {
			return err
		}
		a.Started = time.UnixMilli(started).UTC()
		if resolved.Valid {
			a.Resolved = time.UnixMilli(resolved.Int64).UTC()
		}
		// 10s, 20s, 40s ... 10m, and never again after half a day.
		due := sql.NullInt64{Int64: now.Add(min(10*time.Second<<min(a.Attempts-1, 10), 10*time.Minute)).UnixMilli(), Valid: a.Attempts < 78}
		_, err = tx.Exec(`UPDATE alerts SET attempts = ?, due_at = ? WHERE id = ?`, a.Attempts, due, a.ID)
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// Settle writes down how the attempt ended.
func (l *Ledger) Settle(ctx context.Context, id int64, now time.Time, failure error) error {
	if failure != nil {
		_, err := l.db.ExecContext(ctx, `UPDATE alerts SET error = ? WHERE id = ?`, failure.Error(), id)
		return err
	}
	_, err := l.db.ExecContext(ctx, `UPDATE alerts SET sent_at = ?, error = '' WHERE id = ?`, now.UnixMilli(), id)
	return err
}
