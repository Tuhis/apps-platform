package check

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"
)

// Places knows which apps run on their author's own computer
// (docs/20-home-apps.md). It asks the relay, which has that from the publisher.
// While the relay doesn't answer, the last answer counts. It may be wrong for some
// seconds: the relay and the VM each refuse visits to apps that they don't have.
type Places struct {
	url  string
	http *http.Client
	log  *slog.Logger
	home atomic.Pointer[map[string]bool]
}

// NewPlaces takes the address of the relay's status, or "": then all are in the
// cloud.
func NewPlaces(url string, log *slog.Logger) *Places {
	return &Places{url: url, log: log, http: &http.Client{Timeout: 3 * time.Second}}
}

// AtHome says whether visits to this app go to the relay.
func (p *Places) AtHome(app string) bool {
	if p == nil {
		return false
	}
	home := p.home.Load()
	return home != nil && (*home)[app]
}

// Run keeps asking until ctx ends.
func (p *Places) Run(ctx context.Context) {
	if p.url == "" {
		return
	}
	failed := false
	for {
		err := p.Ask(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil && !failed {
			p.log.Warn("asking the relay which apps are at home", "err", err)
		}
		failed = err != nil
		select {
		case <-ctx.Done():
			return
		case <-time.After(3 * time.Second):
		}
	}
}

func (p *Places) Ask(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.url+"/apps", nil)
	if err != nil {
		return err
	}
	resp, err := p.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("it answered %d", resp.StatusCode)
	}
	var apps []string
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&apps); err != nil {
		return err
	}
	home := make(map[string]bool, len(apps))
	for _, app := range apps {
		home[app] = true
	}
	p.home.Store(&home)
	return nil
}
