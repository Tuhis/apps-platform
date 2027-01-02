// worker runs on the VM as root and builds and runs friends' apps.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/Tuhis/apps-platform/internal/sealed"
	"github.com/Tuhis/apps-platform/internal/worker"
)

func main() {
	config := flag.String("config", "/etc/apps/worker.json", "")
	keys := flag.String("keys", "/run/apps-secret-keys", "where check-key looks for private keys")
	flag.Parse()
	if flag.NArg() > 0 {
		if err := command(flag.Args(), *keys); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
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

// command is for the operator, about the key that opens apps' secrets.
func command(args []string, keys string) error {
	switch {
	case len(args) == 1 && args[0] == "new-key":
		// There is no other copy, and none may be left by accident.
		out, err := os.Stdout.Stat()
		if err != nil {
			return err
		}
		if out.Mode()&os.ModeNamedPipe == 0 {
			return errors.New("the private key goes to standard output: pipe it into what encrypts it, not to a file or a terminal")
		}
		return sealed.NewKey(os.Stdout, os.Stderr)
	case len(args) == 2 && args[0] == "check-key":
		return sealed.CheckKey(keys, args[1], os.Stdout)
	}
	return errors.New("usage: worker [-config <file>] | worker new-key | <what encrypts it> | worker [-keys <directory>] check-key <public key>")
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
	w.LogKeys()
	w.Recover(ctx)
	go w.Housekeep(ctx)
	go w.Watch(ctx)
	go w.Guard(ctx)
	go w.Prepare(ctx)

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
