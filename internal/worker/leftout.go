package worker

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const outputAnnotation = "apps.output.app" // as in cmd/runsc-output

// linesLeftOut counts the lines of output that were over the app's budget.
func (w *Worker) linesLeftOut() (map[string]uint64, error) {
	files, err := os.ReadDir(w.cfg.OutputCounts)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	now := map[string]uint64{}
	for _, f := range files {
		file, err := os.Open(filepath.Join(w.cfg.OutputCounts, f.Name()))
		if err != nil {
			continue // of an app that was just deleted
		}
		b, _ := io.ReadAll(io.LimitReader(file, 32)) // no number is longer
		file.Close()
		if n, err := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64); err == nil {
			now[f.Name()] = n
		}
	}
	w.refused.mu.Lock()
	defer w.refused.mu.Unlock()
	return w.refused.lines.since(now), nil
}
