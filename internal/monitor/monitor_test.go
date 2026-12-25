package monitor

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kasidit-wansudon/uptime-sentinel/internal/ledger"
	"github.com/kasidit-wansudon/uptime-sentinel/internal/settings"
)

func TestCheck(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			fmt.Fprint(w, "fine")
		case "/login":
			http.Redirect(w, r, "/ok", http.StatusFound)
		case "/slow":
			<-r.Context().Done()
		case "/half":
			w.Header().Set("Content-Length", "99")
			fmt.Fprint(w, "fi")
		default:
			w.WriteHeader(http.StatusBadGateway)
		}
	}))
	defer srv.Close()
	port := strings.TrimPrefix(srv.URL, "http://")
	for _, c := range []struct {
		service settings.Service
		status  string
		code    int
		text    string
	}{
		{settings.Service{URL: srv.URL + "/ok", ExpectStatus: 200}, "up", 200, ""},
		{settings.Service{URL: srv.URL + "/ok", ExpectStatus: 200, Method: "HEAD"}, "up", 200, ""},
		{settings.Service{URL: srv.URL + "/login", ExpectStatus: 200}, "up", 200, ""},
		{settings.Service{URL: srv.URL + "/login", ExpectStatus: 302}, "up", 302, ""},
		{settings.Service{URL: srv.URL + "/bad", ExpectStatus: 200}, "down", 502, "status 502 instead of 200"},
		{settings.Service{URL: srv.URL + "/half", ExpectStatus: 200}, "down", 200, "unexpected EOF"},
		{settings.Service{URL: srv.URL + "/slow", ExpectStatus: 200}, "timeout", 0, "no answer within 300ms"},
		{settings.Service{URL: "http://127.0.0.1:1/?token=hunter2", ExpectStatus: 200}, "down", 0, "refused"},
		{settings.Service{Type: "tcp", Host: port}, "up", 0, ""},
		{settings.Service{Type: "tcp", Host: "127.0.0.1:1"}, "down", 0, "refused"},
	} {
		c.service.Timeout = 300 * time.Millisecond
		got := Check(t.Context(), c.service)
		if got.Status != c.status || got.Code != c.code || !strings.Contains(got.Error, c.text) || (c.text == "") != (got.Error == "") {
			t.Errorf("%s%s: %+v", c.service.URL, c.service.Host, got)
		}
		if strings.Contains(got.Error, "hunter2") {
			t.Errorf("secret in %q", got.Error)
		}
	}
}

// A server that never answers must not hold up the others, and must not be asked
// again while it is still being asked.
func TestWatch(t *testing.T) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer lis.Close() // accepts nothing, the kernel does; no HTTP answer ever
	good := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer good.Close()
	services := []settings.Service{
		{Name: "silent", URL: "http://" + lis.Addr().String(), ExpectStatus: 200, Interval: 200 * time.Millisecond, Timeout: 180 * time.Millisecond},
		{Name: "good", URL: good.URL, ExpectStatus: 200, Interval: 50 * time.Millisecond, Timeout: 50 * time.Millisecond},
	}
	var mu sync.Mutex
	seen := map[int][]ledger.Check{}
	ctx, cancel := context.WithTimeout(t.Context(), 1100*time.Millisecond)
	defer cancel()
	Watch(ctx, services, 2, func(i int, c ledger.Check) {
		mu.Lock()
		defer mu.Unlock()
		seen[i] = append(seen[i], c)
	})
	if n := len(seen[0]); n < 3 || n > 6 {
		t.Errorf("silent service: %d checks", n)
	}
	for i := 1; i < len(seen[0]); i++ {
		if before := seen[0][i-1]; seen[0][i].At.Before(before.At.Add(before.Latency)) {
			t.Error("two checks of one service at the same time")
		}
	}
	for _, c := range seen[0] {
		if c.Status != "timeout" {
			t.Errorf("%+v", c) // an interrupted check at the end would be one too
		}
	}
	if n := len(seen[1]); n < 8 {
		t.Errorf("good service: only %d checks", n)
	}
}

// The query of a url may hold a token. The checked server decides where a
// redirect goes, and the next one must not read it in the Referer.
func TestRedirectDoesNotPassOnTheURL(t *testing.T) {
	seen := make(chan string, 1)
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { seen <- r.Referer() }))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/loop" {
			http.Redirect(w, r, "/loop", http.StatusFound)
			return
		}
		http.Redirect(w, r, other.URL, http.StatusFound)
	}))
	defer srv.Close()
	s := settings.Service{URL: srv.URL + "/?token=hunter2", ExpectStatus: 200, Timeout: 2 * time.Second}
	if c := Check(t.Context(), s); c.Status != "up" {
		t.Fatalf("%+v", c)
	}
	if got := <-seen; got != "" {
		t.Errorf("Referer %q", got)
	}
	s.URL = srv.URL + "/loop"
	if c := Check(t.Context(), s); c.Status != "down" || !strings.Contains(c.Error, "redirects") {
		t.Errorf("%+v", c)
	}
}

func TestEveryCheckOpensAConnection(t *testing.T) {
	var opened atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	srv.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			opened.Add(1)
		}
	}
	srv.Start()
	defer srv.Close()
	for range 3 {
		Check(t.Context(), settings.Service{URL: srv.URL, ExpectStatus: 200, Timeout: time.Second})
	}
	if opened.Load() != 3 {
		t.Errorf("%d connections for 3 checks", opened.Load())
	}
}

func TestStoppingIsNotAnOutage(t *testing.T) {
	asked := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		asked <- struct{}{}
		<-r.Context().Done()
	}))
	defer srv.Close()
	ctx, cancel := context.WithCancel(t.Context())
	go func() { <-asked; cancel() }()
	Watch(ctx, []settings.Service{{URL: srv.URL, ExpectStatus: 200, Interval: time.Minute, Timeout: time.Minute}}, 1,
		func(_ int, c ledger.Check) { t.Errorf("recorded %+v", c) })
}
