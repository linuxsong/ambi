// Package runlooptrace records what a macOS main run loop does around input
// dispatch, to find where a scroll event waits between its NSEvent.timestamp
// and its scrollWheel: (D1178 R4, D3522, D3523). It records the run loop's
// own activities (entering, waking, going to sleep, with the mode),
// -[NSApplication sendEvent:], scrollWheel: and the scroll handler's return,
// and the frame callbacks, each stamped in host time, the clock of
// NSEvent.timestamp. Analyze reads a trace back and tells, for each scroll
// event, whether the main thread was asleep or busy while it waited.
//
// It is a diagnostic. ambi's darwin platform layer uses it only in
// -tags ambi_metrics builds with AMBI_RUNLOOP_TRACE set, and the AppKit
// probe (internal/cmd/appkit-wait) uses it with -trace; both write the same
// format. Records come from one thread, the main thread, into a fixed ring
// that a goroutine writes out as text, so recording does not allocate.
//
// The file is text: a "runlooptrace 1" header, then one line per record,
// "<host seconds> <kind> <arg> <aux>"; "mode <n> <name>" lines name the run
// loop modes that records refer to by number (from 1), and "dropped <n>"
// lines count records lost while the ring was full.
package runlooptrace

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Kind is what a record marks.
type Kind uint8

const (
	_ Kind = iota
	// Run loop activities, from observers on the main run loop in its
	// common modes. Aux is the mode's number.
	Entry   // kCFRunLoopEntry
	Timers  // kCFRunLoopBeforeTimers
	Sources // kCFRunLoopBeforeSources
	Wait0   // kCFRunLoopBeforeWaiting, before the other observers (Core Animation's commit, autorelease pools)
	Wait1   // kCFRunLoopBeforeWaiting, after them: the loop sleeps next
	Wake    // kCFRunLoopAfterWaiting, before the other observers
	Exit    // kCFRunLoopExit

	Send    // -[NSApplication sendEvent:] begins; Arg is the event's timestamp, Aux its NSEventType
	Scroll  // scrollWheel: begins; Arg is the event's timestamp, Aux phase | momentumPhase<<8
	Handled // the scroll handler returned
	Tick    // a frame callback begins: Aux 0 for the display link, 1 for a fallback timer
	TickEnd // the frame callback returns
	Mark    // the driver's measured interval starts
	Clock   // Arg is the wall clock at T, in Unix seconds
	numKinds
)

var kindNames = [numKinds]string{
	Entry: "entry", Timers: "timers", Sources: "sources", Wait0: "wait0", Wait1: "wait1", Wake: "wake", Exit: "exit",
	Send: "send", Scroll: "scroll", Handled: "handled", Tick: "tick", TickEnd: "tickend", Mark: "mark",
	Clock: "clock",
}

func (k Kind) String() string {
	if k > 0 && k < numKinds {
		return kindNames[k]
	}
	return "kind" + strconv.Itoa(int(k))
}

func parseKind(s string) (Kind, bool) {
	for k := Kind(1); k < numKinds; k++ {
		if kindNames[k] == s {
			return k, true
		}
	}
	return 0, false
}

// Record is one traced moment.
type Record struct {
	T    float64 // host time in seconds (CACurrentMediaTime)
	Arg  float64
	Kind Kind
	Aux  uint32
}

// ringLen holds several seconds of a busy run loop (a few thousand records
// a second at 120 Hz); the file writer empties it every flushEvery.
const (
	ringLen    = 1 << 15
	flushEvery = 50 * time.Millisecond
)

// Recorder keeps records in a ring that one goroutine fills (Add, Mode) and
// another empties (Flush).
type Recorder struct {
	ring    [ringLen]Record
	head    atomic.Uint64 // records added
	tail    atomic.Uint64 // records written
	dropped atomic.Uint64 // records refused while the ring was full

	modeIDs map[uintptr]uint32 // producer only
	modesMu sync.Mutex
	modes   []string

	w        *bufio.Writer // consumer only
	modesOut int
	line     []byte

	file *os.File // set by Create
	stop chan struct{}
	done chan error
}

// NewRecorder returns a recorder writing to w when flushed; w gets the
// header now.
func NewRecorder(w io.Writer) (*Recorder, error) {
	r := &Recorder{modeIDs: map[uintptr]uint32{}, w: bufio.NewWriter(w)}
	if _, err := r.w.WriteString("runlooptrace 1\n"); err != nil {
		return nil, err
	}
	return r, nil
}

// Create returns a recorder writing to a new file at path, flushed by a
// goroutine every 50 ms so that a killed process loses only its last
// moments. Close stops it.
func Create(path string) (*Recorder, error) {
	f, err := os.Create(path)
	if err != nil {
		return nil, err
	}
	r, err := NewRecorder(f)
	if err != nil {
		f.Close()
		return nil, err
	}
	r.file, r.stop, r.done = f, make(chan struct{}), make(chan error, 1)
	go func() {
		tick := time.NewTicker(flushEvery)
		defer tick.Stop()
		for {
			select {
			case <-r.stop:
				r.done <- nil
				return
			case <-tick.C:
				if err := r.Flush(); err != nil {
					r.done <- err
					return
				}
			}
		}
	}()
	return r, nil
}

// Close stops the writer of a Create recorder, writes what is left and
// closes the file. Records added after Close are lost.
func (r *Recorder) Close() error {
	if r.file == nil {
		return errors.New("runlooptrace: Close of a recorder not from Create")
	}
	close(r.stop)
	err := <-r.done
	if err == nil {
		err = r.Flush()
	}
	if cerr := r.file.Close(); err == nil {
		err = cerr
	}
	return err
}

// Add records k at host time t. Only one goroutine may call Add and Mode.
func (r *Recorder) Add(t float64, k Kind, arg float64, aux uint32) {
	h := r.head.Load()
	if h-r.tail.Load() >= ringLen {
		r.dropped.Add(1)
		return
	}
	r.ring[h%ringLen] = Record{T: t, Arg: arg, Kind: k, Aux: aux}
	r.head.Store(h + 1)
}

// Mode returns the number of the run loop mode identified by key, calling
// name for its name the first time the key is seen.
func (r *Recorder) Mode(key uintptr, name func() string) uint32 {
	if n, ok := r.modeIDs[key]; ok {
		return n
	}
	s := strings.Join(strings.Fields(name()), "_")
	if s == "" {
		s = "?"
	}
	r.modesMu.Lock()
	r.modes = append(r.modes, s)
	n := uint32(len(r.modes))
	r.modesMu.Unlock()
	r.modeIDs[key] = n
	return n
}

// Flush writes the records added since the last Flush. Only one goroutine
// may call it.
func (r *Recorder) Flush() error {
	// Load head before the modes: a mode is named before any record that
	// refers to it is published.
	t, h := r.tail.Load(), r.head.Load()
	r.modesMu.Lock()
	modes := r.modes[r.modesOut:]
	r.modesMu.Unlock()
	for i, m := range modes {
		fmt.Fprintf(r.w, "mode %d %s\n", r.modesOut+i+1, m)
	}
	r.modesOut += len(modes)
	for ; t < h; t++ {
		rec := r.ring[t%ringLen]
		b := strconv.AppendFloat(r.line[:0], rec.T, 'g', -1, 64)
		b = append(b, ' ')
		b = append(b, rec.Kind.String()...)
		b = append(b, ' ')
		b = strconv.AppendFloat(b, rec.Arg, 'g', -1, 64)
		b = append(b, ' ')
		b = strconv.AppendUint(b, uint64(rec.Aux), 10)
		b = append(b, '\n')
		r.line = b
		if _, err := r.w.Write(b); err != nil {
			return err
		}
	}
	r.tail.Store(h)
	if d := r.dropped.Swap(0); d > 0 {
		fmt.Fprintf(r.w, "dropped %d\n", d)
	}
	return r.w.Flush()
}

// Trace is a trace read back.
type Trace struct {
	Records []Record
	Modes   []string // Modes[n-1] names mode n
	Dropped uint64
}

// LastMark returns the time of the last Mark record.
func (t *Trace) LastMark() (float64, bool) {
	for i := len(t.Records) - 1; i >= 0; i-- {
		if t.Records[i].Kind == Mark {
			return t.Records[i].T, true
		}
	}
	return 0, false
}

// HostTime converts a wall clock time to host time by the trace's first
// Clock record.
func (t *Trace) HostTime(wall time.Time) (float64, bool) {
	for _, r := range t.Records {
		if r.Kind == Clock {
			return r.T + float64(wall.UnixNano())/1e9 - r.Arg, true
		}
	}
	return 0, false
}

// ModeName returns the name of mode n, or "" for none.
func (t *Trace) ModeName(n uint32) string {
	if n == 0 || int(n) > len(t.Modes) {
		return ""
	}
	return t.Modes[n-1]
}

// Read reads a trace written by a Recorder.
func Read(r io.Reader) (*Trace, error) {
	sc := bufio.NewScanner(r)
	if !sc.Scan() || sc.Text() != "runlooptrace 1" {
		if err := sc.Err(); err != nil {
			return nil, err
		}
		return nil, errors.New(`runlooptrace: not a trace: no "runlooptrace 1" header`)
	}
	t := &Trace{}
	modes := map[uint64]string{}
	for line := 2; sc.Scan(); line++ {
		f := strings.Fields(sc.Text())
		bad := func(why string) error {
			return fmt.Errorf("runlooptrace: line %d %q: %s", line, sc.Text(), why)
		}
		switch {
		case len(f) == 3 && f[0] == "mode":
			n, err := strconv.ParseUint(f[1], 10, 32)
			if err != nil || n == 0 {
				return nil, bad("bad mode number")
			}
			modes[n] = f[2]
		case len(f) == 2 && f[0] == "dropped":
			n, err := strconv.ParseUint(f[1], 10, 64)
			if err != nil {
				return nil, bad("bad count")
			}
			t.Dropped += n
		case len(f) == 4:
			var rec Record
			var ok bool
			ts, err1 := strconv.ParseFloat(f[0], 64)
			arg, err2 := strconv.ParseFloat(f[2], 64)
			aux, err3 := strconv.ParseUint(f[3], 10, 32)
			if rec.Kind, ok = parseKind(f[1]); !ok || err1 != nil || err2 != nil || err3 != nil {
				return nil, bad("bad record")
			}
			if math.IsNaN(ts) || math.IsInf(ts, 0) || math.IsNaN(arg) || math.IsInf(arg, 0) {
				return nil, bad("non-finite float")
			}
			rec.T, rec.Arg, rec.Aux = ts, arg, uint32(aux)
			t.Records = append(t.Records, rec)
		default:
			return nil, bad("want a record, mode or dropped line")
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	t.Modes = make([]string, len(modes))
	for n, name := range modes {
		if n > uint64(len(modes)) {
			return nil, fmt.Errorf("runlooptrace: mode %d of %d", n, len(modes))
		}
		t.Modes[n-1] = name
	}
	return t, nil
}
