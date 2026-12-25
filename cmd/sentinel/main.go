// Command sentinel monitors services, keeps their history and shows it.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/kasidit-wansudon/uptime-sentinel/frontend"
	"github.com/kasidit-wansudon/uptime-sentinel/internal/api"
	"github.com/kasidit-wansudon/uptime-sentinel/internal/courier"
	"github.com/kasidit-wansudon/uptime-sentinel/internal/ledger"
	"github.com/kasidit-wansudon/uptime-sentinel/internal/monitor"
	"github.com/kasidit-wansudon/uptime-sentinel/internal/settings"
)

const (
	parallel  = 32                  // checks at the same time
	keepSpans = 90 * 24 * time.Hour // uptime needs 30 days
)

func main() {
	config := flag.String("config", "config.yaml", "configuration `file`")
	data := flag.String("data", "sentinel.db", "database `file`, created if missing")
	listen := flag.String("listen", "127.0.0.1:8080", "`address` of the dashboard")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, *config, *data, *listen, slog.New(slog.NewTextHandler(os.Stderr, nil))); err != nil {
		fmt.Fprintln(os.Stderr, "sentinel:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, config, data, listen string, log *slog.Logger) error {
	conf, err := settings.Load(config)
	if err != nil {
		return err
	}
	lis, err := net.Listen("tcp", listen)
	if err != nil {
		return err
	}
	defer lis.Close()
	book, err := ledger.Open(data)
	if err != nil {
		return err
	}
	defer book.Close()

	services := make([]*ledger.Service, len(conf.Services))
	for i, s := range conf.Services {
		services[i] = &ledger.Service{
			Name: s.Name, Target: s.Target(), Failures: s.Failures, Channels: s.Alerts, Cooldown: conf.AlertCooldown,
			MaxGap: 2*s.Interval + s.Timeout, // one check may be missing
		}
	}
	if err := book.Sync(ctx, services); err != nil {
		return err
	}

	// Everything below stops before the database is closed.
	var wg sync.WaitGroup
	defer wg.Wait()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var bells []chan struct{}
	for name, send := range courier.Channels(conf.Alerts) {
		bell := make(chan struct{}, 1)
		bells = append(bells, bell)
		wg.Go(func() { courier.Deliver(ctx, book, name, send, bell, log) })
	}
	live := api.NewLive()
	wg.Go(func() {
		monitor.Watch(ctx, conf.Services, parallel, func(i int, c ledger.Check) {
			changed, err := book.Record(ctx, services[i], c)
			if err != nil {
				if ctx.Err() == nil {
					log.Error("check not saved", "service", services[i].Name, "error", err)
				}
				return
			}
			if changed {
				log.Info("incident began or ended", "service", services[i].Name, "status", c.Status, "error", c.Error)
				for _, bell := range bells {
					select {
					case bell <- struct{}{}:
					default:
					}
				}
			}
			if s, err := book.Service(ctx, time.Now(), services[i].ID); err == nil {
				live.Publish("service", s)
			}
		})
	})
	wg.Go(func() {
		for ctx.Err() == nil {
			if err := book.Purge(ctx, time.Now().Add(-conf.KeepChecks), time.Now().Add(-keepSpans)); err != nil && ctx.Err() == nil {
				log.Error("old checks not deleted", "error", err)
			}
			select {
			case <-ctx.Done():
			case <-time.After(time.Hour):
			}
		}
	})

	srv := &http.Server{
		Handler:           api.Handler(book, live, frontend.Site(), log),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       time.Minute,
		BaseContext:       func(net.Listener) context.Context { return ctx }, // ends the event streams
	}
	failed := make(chan error, 1)
	go func() { failed <- srv.Serve(lis) }()
	log.Info("started", "services", len(services), "dashboard", "http://"+lis.Addr().String())
	select {
	case err = <-failed:
	case <-ctx.Done():
		grace, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		err = srv.Shutdown(grace)
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
