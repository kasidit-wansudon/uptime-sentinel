package courier

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kasidit-wansudon/uptime-sentinel/internal/ledger"
	"github.com/kasidit-wansudon/uptime-sentinel/internal/settings"
)

func TestText(t *testing.T) {
	start := time.Date(2026, 3, 1, 9, 30, 0, 0, time.UTC)
	a := ledger.Alert{Kind: "down", Service: "Shop", Target: "https://shop.test/", Cause: "status 502 instead of 200", Started: start}
	if got := Text(a); got != "Shop is down since 2026-03-01 09:30:00 UTC\nstatus 502 instead of 200\nhttps://shop.test/" {
		t.Error(got)
	}
	a.Kind, a.Resolved = "up", start.Add(84*time.Second)
	if got := Text(a); got != "Shop is up again. It was down for 1m24s, from 2026-03-01 09:30:00 UTC\nstatus 502 instead of 200" {
		t.Error(got)
	}
}

func TestWebhooks(t *testing.T) {
	var status int
	var answer, body, query string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body, query = string(b), r.URL.RawQuery
		w.WriteHeader(status)
		_, _ = io.WriteString(w, answer)
	}))
	defer srv.Close()
	m := Channels(settings.Alerts{
		Slack:    &settings.Slack{WebhookURL: srv.URL},
		DingTalk: &settings.DingTalk{WebhookURL: srv.URL + "/?access_token=abc", Secret: "SECx"},
	})
	for _, c := range []struct {
		channel string
		status  int
		answer  string
		ok      bool
	}{
		{"slack", 200, "ok", true},
		{"slack", 403, "invalid_token", false},
		{"dingtalk", 200, `{"errcode":0,"errmsg":"ok"}`, true},
		{"dingtalk", 200, `{"errcode":130101,"errmsg":"send too fast"}`, false},
		{"dingtalk", 200, `{}`, false},
		{"dingtalk", 200, `<html>`, false},
		{"dingtalk", 500, `{"errcode":0}`, false},
	} {
		status, answer = c.status, c.answer
		if err := m[c.channel](t.Context(), "a <!here> & b"); (err == nil) != c.ok {
			t.Errorf("%s with %d %s: %v", c.channel, c.status, c.answer, err)
		}
		if c.channel == "slack" && body != `{"text":"a \u0026lt;!here\u0026gt; \u0026amp; b"}` {
			t.Error(body)
		}
		if c.channel == "dingtalk" && (!strings.Contains(query, "access_token=abc") || !strings.Contains(query, "sign=") || !strings.Contains(query, "timestamp=")) {
			t.Error(query)
		}
	}
	// A proxy that sends everybody to its login page has not delivered anything.
	status, answer = 200, `{"errcode":0}`
	redirect := httptest.NewServer(http.RedirectHandler(srv.URL, http.StatusFound))
	defer redirect.Close()
	if err := Slack(redirect.URL)(t.Context(), "x"); err == nil {
		t.Error("a redirect was taken for a success")
	}
	srv.Close()
	for name, send := range m {
		if err := send(t.Context(), "x"); err == nil || strings.Contains(err.Error(), "abc") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Stopped in the moment in which the chat accepts the message: it must not come
// a second time after the restart.
func TestDeliveredWhileStopping(t *testing.T) {
	book, err := ledger.Open(filepath.Join(t.TempDir(), "x.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()
	s := &ledger.Service{Name: "a", Failures: 1, Channels: []string{"chat"}, MaxGap: time.Hour}
	if err := book.Sync(t.Context(), []*ledger.Service{s}); err != nil {
		t.Fatal(err)
	}
	if _, err := book.Record(t.Context(), s, ledger.Check{At: time.Now().Add(-time.Second), Status: "down"}); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	Deliver(ctx, book, "chat", func(context.Context, string) error { stop(); return nil }, nil, slog.New(slog.DiscardHandler))
	in, err := book.Incident(t.Context(), time.Now(), 1)
	if err != nil || len(in.Alerts) != 1 || in.Alerts[0].SentAt == nil {
		t.Errorf("%+v %v", in, err)
	}
	if tried, err := one(t.Context(), book, "chat", func(context.Context, string) error { return errors.New("again") }); tried || err != nil {
		t.Error("sent again", err)
	}
}

func TestPace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		book, err := ledger.Open(filepath.Join(t.TempDir(), "x.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer book.Close()
		var services []*ledger.Service
		for i := range 30 {
			services = append(services, &ledger.Service{Name: fmt.Sprint(i), Failures: 1, Channels: []string{"chat"}, MaxGap: time.Hour})
		}
		if err := book.Sync(t.Context(), services); err != nil {
			t.Fatal(err)
		}
		for _, s := range services {
			if _, err := book.Record(t.Context(), s, ledger.Check{At: time.Now(), Status: "down"}); err != nil {
				t.Fatal(err)
			}
		}
		ctx, stop := context.WithTimeout(t.Context(), time.Minute)
		defer stop()
		n := 0
		Deliver(ctx, book, "chat", func(context.Context, string) error { n++; return nil }, nil, slog.New(slog.DiscardHandler))
		if n < 15 || n > 20 {
			t.Errorf("%d messages in the first minute", n)
		}
	})
}
