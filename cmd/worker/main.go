// worker runs on the VM as root and builds and runs friends' apps.
package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/Tuhis/apps-platform/internal/worker"
)

func main() {
	config := flag.String("config", "/etc/apps/worker.json", "")
	flag.Parse()
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
		if a.Key == slog.TimeKey { // the journal has it
			return slog.Attr{}
		}
		return a
	}}))
	if err := serve(*config, log); err != nil {
		log.Error("stopping", "err", err)
		os.Exit(1)
	}
}

func serve(path string, log *slog.Logger) error {
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer cancel()
	cfg, err := worker.LoadConfig(path)
	if err != nil {
		return err
	}
	w, err := worker.New(ctx, cfg, log)
	if err != nil {
		return err
	}
	w.Recover(ctx)
	go w.Housekeep(ctx)
	go w.Watch(ctx)
	go w.Guard(ctx)

	api := worker.Server(cfg.Listen, w.Handler())
	api.TLSConfig = w.TLSConfig()
	metrics := worker.Server(cfg.Metrics, w.MetricsHandler())
	failed := make(chan error, 2)
	go func() { failed <- metrics.ListenAndServe() }()
	go func() { failed <- api.ListenAndServeTLS("", "") }()
	log.Info("ready", "listen", cfg.Listen)
	select {
	case err = <-failed:
	case <-ctx.Done():
	}
	// Whatever is cut off here is undone at the next start.
	api.Close()
	metrics.Close()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
