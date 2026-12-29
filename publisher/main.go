// The publisher: friends' agents publish apps through it. See ../README.md.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/publisher"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(log); err != nil {
		log.Error("stopping", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	var missing []string
	env := func(name string) string {
		v := strings.TrimSuffix(os.Getenv(name), "/")
		if v == "" {
			missing = append(missing, name)
		}
		return v
	}
	cfg := publisher.Config{
		PublicURL: env("PUBLIC_URL"), Issuer: env("ISSUER"), Scope: env("SCOPE"), AppsDomain: env("APPS_DOMAIN"), DataDir: env("DATA_DIR"),
		WorkerURL: env("WORKER_URL"), WorkerCert: env("WORKER_CERT"), WorkerKey: env("WORKER_KEY"), WorkerCA: env("WORKER_CA"),
	}
	listen := env("LISTEN")
	if missing != nil {
		return fmt.Errorf("not set: %s", strings.Join(missing, ", "))
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	p, err := publisher.New(cfg, log)
	if err != nil {
		return err
	}
	defer p.Close()
	if err := p.Resume(ctx); err != nil {
		return err
	}
	go p.Housekeep(ctx)

	s := publisher.Server(listen, p.Handler())
	failed := make(chan error, 1)
	go func() { failed <- s.ListenAndServe() }()
	log.Info("serving", "listen", listen)
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	// Deployments under way go on in the worker, and Resume picks them up.
	end, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := s.Shutdown(end); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Warn("requests cut off", "err", err)
	}
	return nil
}
