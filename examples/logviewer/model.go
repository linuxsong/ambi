package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math/rand/v2"
	"strings"
	"time"

	"github.com/linuxsong/ambi/ui"
)

// Level is a log severity.
type Level uint8

const (
	LevelOther Level = iota
	LevelDebug
	LevelInfo
	LevelWarn
	LevelError
)

var levelNames = [...]string{"", "DEBUG", "INFO", "WARN", "ERROR"}

func (l Level) String() string { return levelNames[l] }

// Log is an immutable, indexed log file. Lines are slices of data.
type Log struct {
	Name   string
	data   []byte
	starts []int32 // byte offset of each line; len = lines+1 (sentinel)
	levels []Level
}

// Len returns the number of lines.
func (l *Log) Len() int { return len(l.levels) }

// Line returns line i without its newline.
func (l *Log) Line(i int) string {
	b := l.data[l.starts[i]:l.starts[i+1]]
	b = bytes.TrimRight(b, "\r\n")
	return string(b)
}

// Level returns the severity of line i.
func (l *Log) Level(i int) Level { return l.levels[i] }

// detectLevel finds a level keyword in the first 64 bytes of a line.
func detectLevel(line []byte) Level {
	if len(line) > 64 {
		line = line[:64]
	}
	switch {
	case bytes.Contains(line, []byte("ERROR")) || bytes.Contains(line, []byte("FATAL")):
		return LevelError
	case bytes.Contains(line, []byte("WARN")):
		return LevelWarn
	case bytes.Contains(line, []byte("INFO")):
		return LevelInfo
	case bytes.Contains(line, []byte("DEBUG")) || bytes.Contains(line, []byte("TRACE")):
		return LevelDebug
	}
	return LevelOther
}

const maxLogBytes = 1<<31 - 1 // The sentinel offset must fit in int32.

// Index builds a Log from data, reporting progress (0..1) periodically.
func Index(name string, data []byte, progress func(float64)) (*Log, error) {
	if len(data) > maxLogBytes {
		return nil, fmt.Errorf("%s: files must be smaller than 2 GiB", name)
	}
	l := &Log{Name: name, data: data}
	n := bytes.Count(data, []byte{'\n'}) + 1
	l.starts = make([]int32, 0, n+1)
	l.levels = make([]Level, 0, n)
	next := len(data) / 20
	for off := 0; off < len(data); {
		end := bytes.IndexByte(data[off:], '\n')
		if end < 0 {
			end = len(data)
		} else {
			end += off + 1
		}
		l.starts = append(l.starts, int32(off))
		l.levels = append(l.levels, detectLevel(data[off:end]))
		off = end
		if progress != nil && off >= next {
			progress(float64(off) / float64(len(data)))
			next += len(data) / 20
		}
	}
	l.starts = append(l.starts, int32(len(data)))
	return l, nil
}

// Load reads and indexes a file.
func Load(path string, progress func(float64)) (*Log, error) {
	return loadFile(context.Background(), ui.LocalFile(path), progress)
}

// A superseded load stops at the next read, even for a stream of unknown size.
type logReader struct {
	ctx context.Context
	r   io.Reader
}

func (r logReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

func readLog(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("log exceeds the %d byte limit", limit)
	}
	return data, nil
}

func loadFile(ctx context.Context, f ui.FileHandle, progress func(float64)) (*Log, error) {
	defer f.Close()
	name := f.Path()
	if name == "" {
		name = f.Name()
	}
	if f.Size() > maxLogBytes {
		return nil, fmt.Errorf("%s: files must be smaller than 2 GiB", name)
	}
	r, err := f.OpenRead()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	data, err := readLog(logReader{ctx, r}, maxLogBytes)
	if err != nil {
		return nil, err
	}
	return Index(name, data, progress)
}

// Generate returns a synthetic log with n lines (deterministic).
func Generate(n int) []byte {
	r := rand.New(rand.NewPCG(1, 2))
	services := []string{"api", "auth", "billing", "search", "worker"}
	msgs := []string{
		"request completed path=/v1/orders status=200 duration=%dms",
		"cache miss key=user:%d",
		"retrying upstream call attempt=%d",
		"connection reset by peer conn=%d",
		"job finished items=%d",
		"slow query detected elapsed=%dms table=orders",
	}
	levels := []string{"DEBUG", "INFO", "INFO", "INFO", "WARN", "ERROR"}
	var b strings.Builder
	t := time.Date(2026, 11, 10, 8, 0, 0, 0, time.UTC)
	for i := 0; i < n; i++ {
		t = t.Add(time.Duration(r.IntN(900)) * time.Millisecond)
		fmt.Fprintf(&b, "%s %-5s [%s] ", t.Format("2006-01-02T15:04:05.000"), levels[r.IntN(len(levels))], services[r.IntN(len(services))])
		fmt.Fprintf(&b, msgs[r.IntN(len(msgs))], r.IntN(5000))
		b.WriteByte('\n')
	}
	return []byte(b.String())
}

// Query selects lines by level and case-insensitive substring.
type Query struct {
	Levels [5]bool // indexed by Level; all false = all levels
	Text   string
}

func (q Query) allLevels() bool {
	for _, on := range q.Levels {
		if on {
			return false
		}
	}
	return true
}

// Filter returns the matching line numbers. cancel is polled periodically.
func (l *Log) Filter(q Query, cancel func() bool) ([]int32, bool) {
	needle := []byte(strings.ToLower(q.Text))
	all := q.allLevels()
	out := make([]int32, 0, min(l.Len(), 1<<16))
	var buf []byte
	for i := 0; i < l.Len(); i++ {
		if i&0xffff == 0 && cancel != nil && cancel() {
			return nil, false
		}
		if !all && !q.Levels[l.levels[i]] {
			continue
		}
		if len(needle) > 0 {
			line := l.data[l.starts[i]:l.starts[i+1]]
			buf = bytes.ToLower(append(buf[:0], line...))
			if !bytes.Contains(buf, needle) {
				continue
			}
		}
		out = append(out, int32(i))
	}
	return out, true
}
