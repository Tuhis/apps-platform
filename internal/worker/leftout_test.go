package worker

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestOutputLeftOutIsReported(t *testing.T) {
	w, _, _ := testWorker(t, nil)
	w.cfg.OutputCounts = t.TempDir()
	quotaReport(t, w, "#1001 100 0 512000 00 [--------]")
	// 7 lines are from before the worker started.
	for _, lines := range []string{"7", "12", "12", "13"} {
		os.WriteFile(filepath.Join(w.cfg.OutputCounts, "poll"), []byte(lines+"\n"), 0o600)
		if err := w.look(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if got := eventsOf(w); !slices.Equal(got, []string{"output 6"}) {
		t.Errorf("events are %q", got)
	}
}
