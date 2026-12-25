// Package monitor checks the services on their schedule.
package monitor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/kasidit-wansudon/uptime-sentinel/internal/ledger"
	"github.com/kasidit-wansudon/uptime-sentinel/internal/settings"
)

// Watch checks every service until ctx ends and hands each result to record.
// At most limit checks run at the same time, one per service.
func Watch(ctx context.Context, services []settings.Service, limit int, record func(i int, c ledger.Check)) {
	slots := make(chan struct{}, limit)
	var wg sync.WaitGroup
	for i, s := range services {
		wg.Go(func() {
			// Spread the first round, and with it all later ones.
			next := time.NewTimer(min(s.Interval, 10*time.Second) * time.Duration(i) / time.Duration(len(services)))
			defer next.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-next.C:
				}
				next.Reset(s.Interval)
				select {
				case <-ctx.Done():
					return
				case slots <- struct{}{}:
				}
				c := Check(ctx, s)
				<-slots
				if ctx.Err() != nil {
					return // interrupted by us, the service is not to blame
				}
				record(i, c)
			}
		})
	}
	wg.Wait()
}

// Check asks a service once, over a new connection.
func Check(ctx context.Context, s settings.Service) ledger.Check {
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	start := time.Now()
	ask := askHTTP
	if s.Type == "tcp" {
		ask = askTCP
	}
	code, err := ask(ctx, s)
	c := ledger.Check{At: start, Status: "up", Latency: time.Since(start), Code: code}
	if err == nil {
		return c
	}
	if errors.Is(err, context.DeadlineExceeded) {
		c.Status, c.Error = "timeout", fmt.Sprintf("no answer within %v", s.Timeout)
		return c
	}
	c.Status, c.Error = "down", plain(err)
	return c
}

func askTCP(ctx context.Context, s settings.Service) (int, error) {
	conn, err := new(net.Dialer).DialContext(ctx, "tcp", s.Host)
	if err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return 0, err
	}
	return 0, conn.Close()
}

var transport = func() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.DisableKeepAlives = true
	t.TLSHandshakeTimeout = 0 // the timeout of the service counts
	return t
}()

func askHTTP(ctx context.Context, s settings.Service) (int, error) {
	client := http.Client{Transport: transport, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if s.ExpectStatus/100 == 3 {
			return http.ErrUseLastResponse
		}
		if len(via) == 10 {
			return errors.New("stopped after 10 redirects")
		}
		r.Header.Del("Referer") // it has the query of our URL
		return nil
	}}
	req, err := http.NewRequestWithContext(ctx, s.Method, s.URL, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("User-Agent", "uptime-sentinel")
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != s.ExpectStatus {
		return resp.StatusCode, fmt.Errorf("status %d instead of %d", resp.StatusCode, s.ExpectStatus)
	}
	_, err = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, err
}

// plain is the error without the URL, whose query may hold a token.
func plain(err error) string {
	if ue, ok := errors.AsType[*url.Error](err); ok {
		err = ue.Err
	}
	r := []rune(strings.ToValidUTF8(err.Error(), "?"))
	return string(r[:min(len(r), 300)])
}
