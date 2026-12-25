package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type program struct {
	t    *testing.T
	url  string
	stop func()
}

func start(t *testing.T, config, data string) program {
	t.Helper()
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := free.Addr().String()
	free.Close()
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan error, 1)
	go func() { ended <- run(ctx, config, data, addr, slog.New(slog.DiscardHandler)) }()
	p := program{t: t, url: "http://" + addr}
	p.stop = func() {
		cancel()
		select {
		case err := <-ended:
			if err != nil {
				t.Error("run:", err)
			}
		case <-time.After(4 * time.Second):
			t.Fatal("does not stop")
		}
	}
	p.until("the program answers", func() bool {
		r, err := http.Get(p.url + "/api/stats/overview")
		if err == nil {
			r.Body.Close()
		}
		return err == nil
	})
	return p
}

func (p program) until(what string, f func() bool) {
	p.t.Helper()
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(30 * time.Millisecond) {
		if f() {
			return
		}
	}
	p.t.Fatal("waited in vain until", what)
}

func (p program) get(path string) (int, map[string]any) {
	p.t.Helper()
	r, err := http.Get(p.url + path)
	if err != nil {
		p.t.Fatal(err)
	}
	defer r.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(r.Body).Decode(&out)
	return r.StatusCode, out
}

func TestOutageAcrossARestart(t *testing.T) {
	var broken atomic.Bool
	shop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if broken.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer shop.Close()
	heard := make(chan string, 10)
	chat := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		heard <- string(b)
	}))
	defer chat.Close()
	hear := func(want string) {
		t.Helper()
		select {
		case got := <-heard:
			if !strings.Contains(got, want) {
				t.Fatalf("heard %q, want %q", got, want)
			}
		case <-time.After(15 * time.Second):
			t.Fatalf("no message, want %q", want)
		}
	}

	dir := t.TempDir()
	config, data := filepath.Join(dir, "config.yaml"), filepath.Join(dir, "sentinel.db")
	err := os.WriteFile(config, fmt.Appendf(nil, `
interval: 1s
services:
  - {name: Shop, url: "%s/?key=hunter2", timeout: 500ms, alerts: [slack]}
alerts: {slack: {webhook_url: "%s"}}
`, shop.URL, chat.URL), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	p := start(t, config, data)
	events, err := http.Get(p.url + "/api/events")
	if err != nil {
		t.Fatal(err)
	}
	defer events.Body.Close()
	status := func(want string) {
		p.until("the status is "+want, func() bool { _, s := p.get("/api/services/1"); return s["status"] == want })
	}
	status("up")
	broken.Store(true)
	hear("Shop is down")
	p.stop() // with an open event stream

	stream := bufio.NewScanner(events.Body)
	var last map[string]any
	for stream.Scan() {
		if d, ok := strings.CutPrefix(stream.Text(), "data: "); ok {
			if strings.Contains(d, "hunter2") {
				t.Error("secret in an event:", d)
			}
			_ = json.Unmarshal([]byte(d), &last)
		}
	}
	if last["status"] != "down" || last["name"] != "Shop" {
		t.Errorf("last event: %v", last)
	}

	p = start(t, config, data)
	defer p.stop()
	status("down")
	if _, o := p.get("/api/stats/overview"); o["open_incidents"] != 1.0 || o["incidents_30d"] != 1.0 {
		t.Errorf("after the restart: %v", o)
	}
	broken.Store(false)
	hear("Shop is up again. It was down for")
	_, in := p.get("/api/incidents/1")
	if in["ending"] != "recovered" || len(in["alerts"].([]any)) != 2 {
		t.Errorf("%v", in)
	}
	_, h := p.get("/api/services/1/history?range=7d")
	if len(h["timeline"].([]any)) < 3 || len(h["points"].([]any)) != 1 {
		t.Errorf("%v", h)
	}
	if len(heard) != 0 {
		t.Errorf("one message too many: %s", <-heard)
	}

	for path, want := range map[string]int{
		"/": 200, "/api/services": 200, "/api/incidents?limit=1&before=5": 200,
		"/api/services/2": 404, "/api/services/x": 404, "/api/services/9/history": 404, "/api/incidents/7": 404, "/api/nothing": 404, "/nothing": 404,
		"/api/services/1/history?range=1y": 400, "/api/incidents?limit=0": 400, "/api/incidents?limit=201": 400, "/api/incidents?before=x": 400,
	} {
		if got, _ := p.get(path); got != want {
			t.Errorf("%s: %d, want %d", path, got, want)
		}
	}
}
