package publisher

import (
	"strings"
	"testing"
)

func TestEveryStateHasWords(t *testing.T) {
	status := func(state string, latest string) *Status {
		s := &Status{App: App{Live: 2}, State: state}
		if latest != "" {
			s.Latest = &Version{Version: 3, State: latest}
		}
		return s
	}
	for _, c := range []struct{ state, latest, kind, text string }{
		{"running", "live", "live", "Running"},
		{"running", "queued", "building", "Version 3 waits for its turn"},
		{"running", "building", "building", "Building version 3"},
		{"running", "starting", "building", "Starting version 3"},
		{"stopped", "live", "stopped", "Stopped"},
		{crashed, "live", "stopped", "Stopped after crashes"},
		{stoppedByOperator, "live", "stopped", "Stopped by the operator"},
		{notOnWorker, "live", "stopped", "Not on the app server"},
		{neverWorked, "failed", "stopped", "No version has worked yet"},
		{neverDeployed, "", "unknown", "Nothing published yet"},
		{workerAway, "building", "unknown", "Not known"},
		{"<b>All is well</b>", "live", "unknown", "Not known"},
		{"", "", "unknown", "Not known"},
	} {
		if got := status(c.state, c.latest).shown(); got.Kind != c.kind || got.Text != c.text {
			t.Errorf("%q, %q: %+v", c.state, c.latest, got)
		}
	}
}

func TestWorstTroubleFirst(t *testing.T) {
	hit := []Event{{Kind: "exited"}, {Kind: "memory", Value: 512}}
	failed := &Version{Version: 3, State: "failed"}
	for _, c := range []struct {
		s    Status
		hits []Event
		rank int
	}{
		{Status{App: App{Stopped: true, Live: 2}, State: stoppedByOperator, Latest: failed}, hit, troubleStopped},
		{Status{App: App{Live: 2}, State: crashed, Latest: failed}, hit, troubleCrashed},
		{Status{App: App{Live: 2}, State: "stopped", Latest: failed}, hit, troubleCrashed},
		{Status{App: App{Live: 2}, State: notOnWorker, Latest: failed}, hit, troubleCrashed},
		{Status{State: neverWorked, Latest: failed}, hit, troubleNeverWorked},
		{Status{App: App{Live: 2}, State: "running", Latest: failed}, hit, troubleHit},
		{Status{App: App{Live: 2}, State: "running", Latest: failed}, hit[:1], troubleNewest},
		{Status{App: App{Live: 3}, State: "running", Latest: failed}, nil, 0}, // it was rolled back to
		{Status{App: App{Live: 2}, State: "running"}, nil, 0},
		{Status{State: neverWorked, Latest: &Version{Version: 1, State: "building"}}, nil, 0},
		{Status{State: neverDeployed}, nil, 0},
		{Status{App: App{Live: 2}, State: workerAway, Latest: failed}, hit, 0},
	} {
		got := c.s.trouble(c.hits)
		if rank := 0; got != nil {
			rank = got.Rank
			if rank != c.rank || got.Text[0] != ' ' || got.Help == "" {
				t.Errorf("%q: %+v, not %d", c.s.State, got, c.rank)
			}
		} else if c.rank != 0 {
			t.Errorf("%q: nothing, not %d", c.s.State, c.rank)
		}
	}
	for kind, k := range eventKinds {
		if k.limit != "" && !strings.HasSuffix(hitTexts[kind], ".") {
			t.Errorf("nothing to say about %s", kind)
		}
	}
}
