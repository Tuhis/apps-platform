package worker

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/Tuhis/apps-platform/internal/docker"
)

// The publisher collects what apps and the VM's own services wrote, for the
// operator. It asks again and again for what came after the last line it has,
// so nothing here has to know where logs go, or to reach it.

// Line is one line of output.
type Line struct {
	Time int64  `json:"time"` // Unix, in nanoseconds
	Unit string `json:"unit,omitempty"`
	Text string `json:"text"`
}

// maxOutput is the size of one answer. The rest comes with the next.
const (
	maxOutput = 1 << 20
	maxLine   = 16 << 10 // where Docker cuts them too
)

// room counts what lines take up as JSON, where a byte can become six.
type room struct{ left int }

func (r *room) take(l Line) bool {
	b, _ := json.Marshal(l)
	r.left -= len(b) + 1
	return r.left >= 0
}

// output returns what a container wrote after a time, oldest first, and
// whether there is more.
func output(ctx context.Context, d *docker.Client, name string, after int64, max int) (lines []Line, more bool, err error) {
	from, now := after+1, time.Now().UnixNano()
	res, err := d.Do(ctx, "GET", fmt.Sprintf("/containers/%s/logs?stdout=1&stderr=1&timestamps=1&since=%d.%09d", name, from/1e9, from%1e9), nil, "")
	if err != nil {
		return nil, false, err
	}
	defer res.Body.Close()
	r := bufio.NewReader(res.Body)
	space := room{max}
	last := after
	var header [8]byte // as in logs
	for {
		if _, err := io.ReadFull(r, header[:]); err == io.EOF {
			return lines, false, nil
		} else if err != nil {
			return nil, false, err
		}
		frame := io.LimitReader(r, int64(binary.BigEndian.Uint32(header[4:])))
		b, err := io.ReadAll(io.LimitReader(frame, maxLine+100))
		if err != nil {
			return nil, false, err
		}
		if _, err := io.Copy(io.Discard, frame); err != nil {
			return nil, false, err
		}
		stamp, text, _ := strings.Cut(string(b), " ")
		at, err := time.Parse(time.RFC3339Nano, stamp)
		if err != nil {
			return nil, false, fmt.Errorf("docker: a line without a time: %.40q", b)
		}
		// Docker cuts a long line into pieces of maxLine, all with the time of the
		// first, and the other stream's lines can come between them. Only what is
		// newer than all before it is kept: a time couldn't say which piece comes
		// next, and must never go back.
		// Lines from the future are left for later: the clock was ahead when they
		// were written, and they would keep out everything until then.
		if at.UnixNano() <= last || at.UnixNano() > now {
			continue
		}
		last = at.UnixNano()
		l := Line{Time: last, Text: line(text)}
		if !space.take(l) {
			return lines, true, nil
		}
		lines = append(lines, l)
	}
}

func line(s string) string {
	s = strings.TrimRight(s, "\r\n")
	if len(s) > maxLine {
		s = s[:maxLine]
	}
	return strings.ToValidUTF8(s, "\uFFFD")
}

// What of the VM is worth keeping: who logged in, what was deployed to it, and
// the services around the apps.
var journalUnits = []string{"apps-worker", "apps-caddy", "apps-tls", "comin", "comin-prune", "docker", "sshd*"}

// journal is output for the VM's own services. It takes a time too, and not the
// journal's cursor: the caller can tell a time that makes no sense. Entries often
// share a time, a crash's trace for example. So those stay in one answer, and
// the newest wait for the next, in case more of them come.
func journal(ctx context.Context, after int64, max int) (lines []Line, more bool, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	from := after / 1000 // it counts in microseconds, and isn't exact
	settled := time.Now().Add(-time.Second).UnixNano()
	args := []string{fmt.Sprintf("--since=@%d.%06d", from/1e6, from%1e6), "-o", "json", "--all", "--no-pager", "-q"} // without --all, fields over 4 KiB are null
	for _, u := range journalUnits {
		args = append(args, "-u", u)
	}
	cmd := exec.CommandContext(ctx, "journalctl", args...)
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, err
	}
	if err := cmd.Start(); err != nil {
		return nil, false, err
	}
	defer cmd.Wait()
	defer cancel() // first, so that Wait doesn't wait for the rest
	dec := json.NewDecoder(out)
	space := room{max}
	for {
		var e struct {
			Time    string          `json:"__REALTIME_TIMESTAMP"`
			Unit    string          `json:"_SYSTEMD_UNIT"`
			About   string          `json:"UNIT"` // if systemd itself wrote it
			Message json.RawMessage `json:"MESSAGE"`
		}
		if err := dec.Decode(&e); err == io.EOF {
			if err := cmd.Wait(); err != nil {
				return nil, false, fmt.Errorf("journalctl: %w", err)
			}
			return lines, false, nil
		} else if err != nil {
			return nil, false, err
		}
		micros, err := strconv.ParseInt(e.Time, 10, 64)
		if err != nil {
			return nil, false, err
		}
		at := micros * 1000
		if at <= after || at > settled {
			continue
		}
		if e.About != "" {
			e.Unit = e.About
		}
		l := Line{Time: at, Unit: strings.TrimSuffix(e.Unit, ".service"), Text: line(message(e.Message))}
		if !space.take(l) {
			n := len(lines)
			for n > 0 && lines[n-1].Time == at {
				n--
			}
			if n == 0 { // too many to stay together
				n = len(lines)
			}
			return lines[:n], true, nil
		}
		lines = append(lines, l)
	}
}

// message reads a journal field: text, or an array of bytes if it isn't clean
// UTF-8.
func message(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var numbers []uint8
	var wide []int
	if json.Unmarshal(raw, &wide) != nil {
		return ""
	}
	for _, n := range wide {
		numbers = append(numbers, uint8(n))
	}
	return string(numbers)
}

func afterTime(r *http.Request) (int64, error) {
	s := r.URL.Query().Get("after")
	if s == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 0 || n == math.MaxInt64 {
		return 0, refuse(http.StatusBadRequest, "bad time")
	}
	return n, nil
}

func (w *Worker) output(_ http.ResponseWriter, r *http.Request) (any, error) {
	name := r.PathValue("app")
	if _, err := w.entry(name); err != nil {
		return nil, err
	}
	after, err := afterTime(r)
	if err != nil {
		return nil, err
	}
	lines, more, err := output(r.Context(), w.docker, containerName(name), after, maxOutput)
	if err != nil && !docker.IsStatus(err, http.StatusNotFound) { // stopped, or between two versions
		return nil, err
	}
	return m{"lines": append([]Line{}, lines...), "more": more}, nil
}

func (w *Worker) journal(_ http.ResponseWriter, r *http.Request) (any, error) {
	after, err := afterTime(r)
	if err != nil {
		return nil, err
	}
	lines, more, err := journal(r.Context(), after, maxOutput)
	if err != nil {
		return nil, err
	}
	return m{"lines": append([]Line{}, lines...), "more": more}, nil
}
