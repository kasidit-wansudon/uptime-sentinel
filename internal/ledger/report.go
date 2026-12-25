package ledger

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"time"
)

var ErrNotFound = errors.New("not found")

// Status is the state of a service now.
type Status struct {
	ID           int64      `json:"id"`
	Name         string     `json:"name"`
	Target       string     `json:"target"`
	Status       string     `json:"status"` // up, down, timeout; unknown without a recent check
	LatencyMS    *int64     `json:"latency_ms"`
	StatusCode   int        `json:"status_code,omitempty"`
	Error        string     `json:"error,omitempty"`
	CheckedAt    *time.Time `json:"checked_at"`
	Uptime24h    *float64   `json:"uptime_24h"` // percent, null without data
	Uptime7d     *float64   `json:"uptime_7d"`
	Uptime30d    *float64   `json:"uptime_30d"`
	LastIncident *time.Time `json:"last_incident"`
	OpenIncident *int64     `json:"open_incident"`
}

func millis(ms int64) *time.Time {
	t := time.UnixMilli(ms).UTC()
	return &t
}

func (l *Ledger) Services(ctx context.Context, now time.Time) ([]Status, error) {
	return l.services(ctx, now, `position > 0 ORDER BY position`)
}

func (l *Ledger) Service(ctx context.Context, now time.Time, id int64) (Status, error) {
	list, err := l.services(ctx, now, `position > 0 AND s.id = ?`, id)
	if err == nil && len(list) == 0 {
		err = ErrNotFound
	}
	if err != nil {
		return Status{}, err
	}
	return list[0], nil
}

func (l *Ledger) services(ctx context.Context, now time.Time, where string, args ...any) ([]Status, error) {
	rows, err := l.db.QueryContext(ctx, `SELECT s.id, s.name, s.target, s.max_gap, c.at, c.status, c.latency, c.code, c.error,
			(SELECT MAX(started_at) FROM incidents WHERE service_id = s.id),
			(SELECT id FROM incidents WHERE service_id = s.id AND resolved_at IS NULL)
		FROM services s LEFT JOIN checks c ON c.service_id = s.id
			AND c.at = (SELECT MAX(at) FROM checks WHERE service_id = s.id)
		WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []Status{}
	for rows.Next() {
		s := Status{Status: "unknown"}
		var gap int64
		var at, latency, code, incident, open sql.NullInt64
		var status, text sql.NullString
		if err := rows.Scan(&s.ID, &s.Name, &s.Target, &gap, &at, &status, &latency, &code, &text, &incident, &open); err != nil {
			return nil, err
		}
		if at.Valid {
			s.CheckedAt = millis(at.Int64)
			// An old "up" is not "up": perhaps this program was asleep.
			if now.UnixMilli()-at.Int64 <= gap {
				s.Status, s.LatencyMS, s.StatusCode, s.Error = status.String, &latency.Int64, int(code.Int64), text.String
			}
		}
		if incident.Valid {
			s.LastIncident = millis(incident.Int64)
		}
		if open.Valid {
			s.OpenIncident = &open.Int64
		}
		list = append(list, s)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range list {
		s := &list[i]
		for _, w := range []struct {
			into **float64
			days time.Duration
		}{{&s.Uptime24h, 1}, {&s.Uptime7d, 7}, {&s.Uptime30d, 30}} {
			if *w.into, err = l.uptime(ctx, s.ID, now.Add(-w.days*24*time.Hour), now); err != nil {
				return nil, err
			}
		}
	}
	return list, nil
}

// uptime is the share of up in the time that is known, in percent. Time without
// checks counts neither way. nil if nothing is known.
func (l *Ledger) uptime(ctx context.Context, id int64, from, to time.Time) (*float64, error) {
	var up, known sql.NullInt64
	err := l.db.QueryRowContext(ctx, `SELECT SUM(up * (MIN(ended_at, ?2) - MAX(started_at, ?1))), SUM(MIN(ended_at, ?2) - MAX(started_at, ?1))
		FROM spans WHERE service_id = ?3 AND ended_at > ?1 AND started_at < ?2`, from.UnixMilli(), to.UnixMilli(), id).Scan(&up, &known)
	if err != nil || known.Int64 == 0 {
		return nil, err
	}
	// Rounded down, so 100 means that no downtime is known.
	p := math.Floor(float64(up.Int64)*1e5/float64(known.Int64)) / 1e3
	return &p, nil
}

type Point struct {
	At     time.Time `json:"at"`
	Avg    *float64  `json:"latency_avg"` // of the successful checks, null if there was none
	Max    *int64    `json:"latency_max"`
	Checks int       `json:"checks"`
	Failed int       `json:"failed"`
}

type Span struct {
	Status string    `json:"status"` // up or down; what lies between two spans is unknown
	From   time.Time `json:"from"`
	To     time.Time `json:"to"`
}

type History struct {
	From     time.Time `json:"from"`
	To       time.Time `json:"to"`
	Step     int64     `json:"step_seconds"`
	Points   []Point   `json:"points"`
	Timeline []Span    `json:"timeline"`
}

// History returns the time from from to to in at most n points. Steps without a
// check are missing.
func (l *Ledger) History(ctx context.Context, id int64, from, to time.Time, n int64) (History, error) {
	a, b := from.UnixMilli(), to.UnixMilli()
	step := max(1000, (b-a)/n)
	h := History{From: from.UTC(), To: to.UTC(), Step: step / 1000, Points: []Point{}, Timeline: []Span{}}

	rows, err := l.db.QueryContext(ctx, `SELECT (at - ?1) / ?2 AS bucket, AVG(latency) FILTER (WHERE status = 'up'),
			MAX(latency) FILTER (WHERE status = 'up'), COUNT(*), COUNT(*) FILTER (WHERE status <> 'up')
		FROM checks WHERE service_id = ?3 AND at >= ?1 AND at < ?4 GROUP BY bucket ORDER BY bucket`, a, step, id, b)
	if err != nil {
		return h, err
	}
	defer rows.Close()
	for rows.Next() {
		var p Point
		var bucket int64
		if err := rows.Scan(&bucket, &p.Avg, &p.Max, &p.Checks, &p.Failed); err != nil {
			return h, err
		}
		p.At = *millis(a + bucket*step)
		h.Points = append(h.Points, p)
	}
	if err := rows.Err(); err != nil {
		return h, err
	}

	// The state of the last check lasts until now, unless the next one is overdue.
	spans, err := l.db.QueryContext(ctx, `SELECT up, MAX(started_at, ?1), MIN(?2, CASE
			WHEN sp.id = (SELECT id FROM spans WHERE service_id = ?3 ORDER BY ended_at DESC, id DESC LIMIT 1) AND ?2 - ended_at <= max_gap THEN ?2
			ELSE ended_at END)
		FROM spans sp JOIN services s ON s.id = service_id
		WHERE service_id = ?3 AND ended_at > ?1 AND started_at < ?2 ORDER BY started_at, sp.id`, a, b, id)
	if err != nil {
		return h, err
	}
	defer spans.Close()
	for spans.Next() {
		var up bool
		var from, to int64
		if err := spans.Scan(&up, &from, &to); err != nil {
			return h, err
		}
		s := Span{Status: "down", From: *millis(from), To: *millis(to)}
		if up {
			s.Status = "up"
		}
		h.Timeline = append(h.Timeline, s)
	}
	return h, spans.Err()
}

type Incident struct {
	ID        int64      `json:"id"`
	ServiceID int64      `json:"service_id"`
	Service   string     `json:"service"`
	StartedAt time.Time  `json:"started_at"`
	Resolved  *time.Time `json:"resolved_at"`
	Seconds   int64      `json:"duration_seconds"` // until now if it is open
	Cause     string     `json:"cause"`
	Ending    string     `json:"ending,omitempty"` // recovered, or unmonitored if the service left the configuration
	Alerts    []Delivery `json:"alerts,omitempty"` // only for a single incident
}

type Delivery struct {
	Channel  string     `json:"channel"`
	Kind     string     `json:"kind"`
	SentAt   *time.Time `json:"sent_at"`
	Attempts int        `json:"attempts"`
	Error    string     `json:"error,omitempty"`
}

// Incidents returns the newest first, starting below the ID before if it is not 0.
func (l *Ledger) Incidents(ctx context.Context, now time.Time, before int64, limit int) ([]Incident, error) {
	if before == 0 {
		before = math.MaxInt64
	}
	return l.incidents(ctx, now, `i.id < ? ORDER BY i.id DESC LIMIT ?`, before, limit)
}

func (l *Ledger) Incident(ctx context.Context, now time.Time, id int64) (Incident, error) {
	list, err := l.incidents(ctx, now, `i.id = ?`, id)
	if err == nil && len(list) == 0 {
		err = ErrNotFound
	}
	if err != nil {
		return Incident{}, err
	}
	in := list[0]
	rows, err := l.db.QueryContext(ctx, `SELECT channel, kind, sent_at, attempts, error FROM alerts WHERE incident_id = ? ORDER BY id`, id)
	if err != nil {
		return in, err
	}
	defer rows.Close()
	for rows.Next() {
		var d Delivery
		var sent sql.NullInt64
		if err := rows.Scan(&d.Channel, &d.Kind, &sent, &d.Attempts, &d.Error); err != nil {
			return in, err
		}
		if sent.Valid {
			d.SentAt = millis(sent.Int64)
		}
		in.Alerts = append(in.Alerts, d)
	}
	return in, rows.Err()
}

func (l *Ledger) incidents(ctx context.Context, now time.Time, where string, args ...any) ([]Incident, error) {
	rows, err := l.db.QueryContext(ctx, `SELECT i.id, i.service_id, s.name, i.started_at, i.resolved_at, i.cause, i.ending
		FROM incidents i JOIN services s ON s.id = i.service_id WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []Incident{}
	for rows.Next() {
		var i Incident
		var started int64
		var resolved sql.NullInt64
		if err := rows.Scan(&i.ID, &i.ServiceID, &i.Service, &started, &resolved, &i.Cause, &i.Ending); err != nil {
			return nil, err
		}
		i.StartedAt = *millis(started)
		end := now.UnixMilli()
		if resolved.Valid {
			i.Resolved, end = millis(resolved.Int64), resolved.Int64
		}
		i.Seconds = (end - started) / 1000
		list = append(list, i)
	}
	return list, rows.Err()
}

type Overview struct {
	Services      int `json:"services"`
	Up            int `json:"up"`
	Down          int `json:"down"` // includes timeouts
	Unknown       int `json:"unknown"`
	OpenIncidents int `json:"open_incidents"`
	Incidents30d  int `json:"incidents_30d"`
}

func (l *Ledger) Overview(ctx context.Context, now time.Time) (Overview, error) {
	list, err := l.Services(ctx, now)
	if err != nil {
		return Overview{}, err
	}
	o := Overview{Services: len(list)}
	for _, s := range list {
		switch s.Status {
		case "up":
			o.Up++
		case "unknown":
			o.Unknown++
		default:
			o.Down++
		}
	}
	err = l.db.QueryRowContext(ctx, `SELECT COUNT(*) FILTER (WHERE resolved_at IS NULL), COUNT(*) FILTER (WHERE started_at >= ?) FROM incidents`,
		now.AddDate(0, 0, -30).UnixMilli()).Scan(&o.OpenIncidents, &o.Incidents30d)
	return o, err
}
