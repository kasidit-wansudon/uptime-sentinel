// Package api serves the dashboard and its data.
package api

import (
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/kasidit-wansudon/uptime-sentinel/internal/ledger"
)

type query func(r *http.Request, now time.Time) (any, error)

var ranges = map[string]time.Duration{"24h": 24 * time.Hour, "7d": 7 * 24 * time.Hour, "30d": 30 * 24 * time.Hour}

// Handler serves the API, the events and the built frontend.
func Handler(l *ledger.Ledger, live *Live, site fs.FS, log *slog.Logger) http.Handler {
	mux := http.NewServeMux()
	get := func(path string, f query) {
		mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
			status := http.StatusOK
			out, err := f(r, time.Now())
			var bad badRequest
			switch {
			case errors.As(err, &bad):
				status, out = http.StatusBadRequest, map[string]string{"error": string(bad)}
			case errors.Is(err, ledger.ErrNotFound):
				status, out = http.StatusNotFound, map[string]string{"error": "not found"}
			case err != nil:
				if r.Context().Err() == nil {
					log.Error("request failed", "path", r.URL.Path, "error", err)
				}
				status, out = http.StatusInternalServerError, map[string]string{"error": "internal error"}
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(out)
		})
	}

	get("/api/services", func(r *http.Request, now time.Time) (any, error) {
		list, err := l.Services(r.Context(), now)
		return map[string]any{"services": list}, err
	})
	get("/api/services/{id}", func(r *http.Request, now time.Time) (any, error) {
		return l.Service(r.Context(), now, id(r))
	})
	get("/api/services/{id}/history", func(r *http.Request, now time.Time) (any, error) {
		name := r.FormValue("range")
		if name == "" {
			name = "24h"
		}
		length, ok := ranges[name]
		if !ok {
			return nil, badRequest("range must be 24h, 7d or 30d")
		}
		if _, err := l.Service(r.Context(), now, id(r)); err != nil {
			return nil, err
		}
		return l.History(r.Context(), id(r), now.Add(-length), now, 144)
	})
	get("/api/incidents", func(r *http.Request, now time.Time) (any, error) {
		before, limit := int64(0), 50
		var err error
		if s := r.FormValue("before"); s != "" {
			if before, err = strconv.ParseInt(s, 10, 64); err != nil || before < 1 {
				return nil, badRequest("before must be the id of an incident")
			}
		}
		if s := r.FormValue("limit"); s != "" {
			if limit, err = strconv.Atoi(s); err != nil || limit < 1 || limit > 200 {
				return nil, badRequest("limit must be between 1 and 200")
			}
		}
		list, err := l.Incidents(r.Context(), now, before, limit)
		return map[string]any{"incidents": list}, err
	})
	get("/api/incidents/{id}", func(r *http.Request, now time.Time) (any, error) {
		return l.Incident(r.Context(), now, id(r))
	})
	get("/api/stats/overview", func(r *http.Request, now time.Time) (any, error) {
		return l.Overview(r.Context(), now)
	})
	mux.Handle("GET /api/events", live)
	get("/api/", func(*http.Request, time.Time) (any, error) { return nil, ledger.ErrNotFound })
	mux.Handle("GET /", http.FileServerFS(site))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		if strings.HasPrefix(r.URL.Path, "/assets/") { // the names contain a hash
			h.Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		mux.ServeHTTP(w, r)
	})
}

type badRequest string

func (b badRequest) Error() string { return string(b) }

// id is 0, which no row has, if the path has no number.
func id(r *http.Request) int64 {
	n, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return n
}
