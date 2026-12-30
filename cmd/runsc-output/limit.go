package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	// The publisher passes on no more than this to the operator, and counts in
	// the same way (publisher/internal/publisher/logs.go): a line costs one, and
	// one more for each 256 bytes.
	lineRate  = 50
	lineBurst = 60 * lineRate

	// How fast an app can get rid of what is left out. Beyond it, printing waits.
	readRate = 256 << 10
	maxReads = 100 // a second, however little there is each time

	bufferSize = 64 << 10 // what a pipe holds
)

func limitOutput(user string) {
	state := os.NewFile(5, "state")
	n, err := strconv.Atoi(user)
	if err == nil {
		err = confine(n)
	}
	if err != nil {
		fmt.Fprint(state, err)
		os.Exit(1)
	}
	io.WriteString(state, ready)
	state.Close()

	l := &limit{left: lineBurst, at: time.Now(), count: os.NewFile(4, "count")}
	var streams sync.WaitGroup
	streams.Go(func() { l.copy(os.Stdout, os.Stdin) })
	streams.Go(func() { l.copy(os.Stderr, os.NewFile(3, "stderr")) })
	streams.Wait()
	for range 10 {
		if l.save() {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
}

type limit struct {
	mu     sync.Mutex
	left   float64
	at     time.Time
	lost   int // not saved yet
	saving bool
	free   time.Time // when more may be read

	countMu sync.Mutex // before mu
	count   *os.File
}

// copy passes on lines from r to w until r ends.
func (l *limit) copy(w io.Writer, r io.Reader) {
	out := bufio.NewWriterSize(w, bufferSize)
	defer out.Flush()
	in := bufio.NewReaderSize(&slowReader{l, r, out}, bufferSize)
	inLine, skip := false, false // in the middle of a line, and of one that is left out
	for {
		// A longer line comes in pieces.
		piece, err := in.ReadSlice('\n')
		if len(piece) > 0 {
			ends := piece[len(piece)-1] == '\n'
			switch {
			case skip:
			case l.take(len(piece)):
				out.Write(piece)
			default:
				skip = true
				if inLine {
					out.WriteByte('\n')
				}
			}
			inLine = !ends
			skip = skip && !ends
		}
		if err != nil && err != bufio.ErrBufferFull {
			return
		}
	}
}

// take says whether the budget has room for a line of n bytes, and counts it as
// lost if not.
func (l *limit) take(n int) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	cost := float64(1 + n/256)
	if l.left >= cost {
		l.left -= cost
		return true
	}
	l.lost++
	l.saveLater()
	return false
}

// saveLater needs mu.
func (l *limit) saveLater() {
	if !l.saving {
		l.saving = true
		time.AfterFunc(time.Second, func() { l.save() })
	}
}

// save adds what was lost to the app's count, or tries again later. No line
// waits for it.
func (l *limit) save() bool {
	l.countMu.Lock()
	defer l.countMu.Unlock()
	l.mu.Lock()
	lost := l.lost
	l.lost, l.saving = 0, false
	l.mu.Unlock()
	if lost == 0 || l.add(lost) {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lost += lost
	l.saveLater()
	return false
}

// add fails if the file is in use: the container before this one may not be
// quite done with it.
func (l *limit) add(lost int) bool {
	fd := int(l.count.Fd())
	if syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return false
	}
	defer syscall.Flock(fd, syscall.LOCK_UN)
	b := make([]byte, 32)
	n, _ := l.count.ReadAt(b, 0)
	before, _ := strconv.ParseUint(strings.TrimSpace(string(b[:n])), 10, 64)
	_, err := l.count.WriteAt(fmt.Appendf(nil, "%d\n", before+uint64(lost)), 0)
	return err == nil
}

// slowReader reads no faster than readRate, for both streams together. It is
// where time passes, so it also passes on what was written, in one piece, and
// fills up the budget. The clock is read here and not for each line: in some VMs
// that is slow.
type slowReader struct {
	*limit
	r   io.Reader
	out *bufio.Writer
}

func (s *slowReader) Read(p []byte) (int, error) {
	if err := s.out.Flush(); err != nil {
		return 0, err // nobody reads it any more
	}
	s.mu.Lock()
	wait := time.Until(s.free)
	s.mu.Unlock()
	time.Sleep(wait) // meanwhile the pipe fills
	n, err := s.r.Read(p)
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	s.left = min(lineBurst, s.left+now.Sub(s.at).Seconds()*lineRate)
	s.at = now
	if s.free.Before(now) {
		s.free = now
	}
	s.free = s.free.Add(time.Duration(max(n, readRate/maxReads)) * time.Second / readRate)
	return n, err
}
