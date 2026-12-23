package runlooptrace

import (
	"bytes"
	"math"
	"strings"
	"testing"
	"time"
)

func TestRecorderRoundTrip(t *testing.T) {
	var b bytes.Buffer
	r, err := NewRecorder(&b)
	if err != nil {
		t.Fatal(err)
	}
	mode := r.Mode(7, func() string { return "kCFRunLoopDefaultMode" })
	if again := r.Mode(7, func() string { t.Fatal("name asked twice"); return "" }); again != mode {
		t.Fatalf("mode numbered %d then %d", mode, again)
	}
	other := r.Mode(9, func() string { return "Event Tracking" })
	r.Add(100.0000001, Wake, 0, mode)
	r.Add(100.0005, Scroll, 99.9951234, 4|1<<8)
	if err := r.Flush(); err != nil {
		t.Fatal(err)
	}
	r.Add(100.001, Wait1, 0, other)
	if err := r.Flush(); err != nil {
		t.Fatal(err)
	}
	tr, err := Read(&b)
	if err != nil {
		t.Fatalf("%v\n%s", err, b.String())
	}
	want := []Record{
		{T: 100.0000001, Kind: Wake, Aux: mode},
		{T: 100.0005, Kind: Scroll, Arg: 99.9951234, Aux: 4 | 1<<8},
		{T: 100.001, Kind: Wait1, Aux: other},
	}
	if len(tr.Records) != len(want) {
		t.Fatalf("read %d records, want %d", len(tr.Records), len(want))
	}
	for i, w := range want {
		g := tr.Records[i]
		if g.Kind != w.Kind || g.Aux != w.Aux || math.Abs(g.T-w.T) > 1e-9 || math.Abs(g.Arg-w.Arg) > 1e-9 {
			t.Errorf("record %d = %+v, want %+v", i, g, w)
		}
	}
	if tr.ModeName(mode) != "kCFRunLoopDefaultMode" || tr.ModeName(other) != "Event_Tracking" || tr.ModeName(0) != "" {
		t.Errorf("modes %q", tr.Modes)
	}
}

// TestRecorderRingFull fills the ring to its capacity, then one past it,
// and checks that it keeps working after a flush wraps it around.
func TestRecorderRingFull(t *testing.T) {
	var b bytes.Buffer
	r, err := NewRecorder(&b)
	if err != nil {
		t.Fatal(err)
	}
	for i := range ringLen {
		r.Add(float64(i), Tick, 0, 0)
	}
	if d := r.dropped.Load(); d != 0 {
		t.Fatalf("%d dropped at capacity", d)
	}
	r.Add(ringLen, Tick, 0, 0)
	if d := r.dropped.Load(); d != 1 {
		t.Fatalf("%d dropped one past capacity, want 1", d)
	}
	if err := r.Flush(); err != nil {
		t.Fatal(err)
	}
	r.Add(ringLen+1, TickEnd, 0, 0) // lands in slot 0 again
	if err := r.Flush(); err != nil {
		t.Fatal(err)
	}
	tr, err := Read(&b)
	if err != nil {
		t.Fatal(err)
	}
	if len(tr.Records) != ringLen+1 || tr.Dropped != 1 {
		t.Fatalf("read %d records, %d dropped; want %d and 1", len(tr.Records), tr.Dropped, ringLen+1)
	}
	if last := tr.Records[ringLen]; last.Kind != TickEnd || last.T != ringLen+1 {
		t.Errorf("record after the wrap = %+v", last)
	}
}

func TestReadRejects(t *testing.T) {
	for _, in := range []string{
		"",
		"runlooptrace 2\n",
		"runlooptrace 1\n1.0 nosuchkind 0 0\n",
		"runlooptrace 1\n1.0 wake x 0\n",
		"runlooptrace 1\nmode 0 kCFRunLoopDefaultMode\n",
		"runlooptrace 1\nmode 2 kCFRunLoopDefaultMode\n",
		"runlooptrace 1\n1.0 wake\n",
		"runlooptrace 1\nNaN wake 0 0\n",
		"runlooptrace 1\nInf wake 0 0\n",
		"runlooptrace 1\n-Inf wake 0 0\n",
		"runlooptrace 1\n1.0 scroll NaN 0\n",
		"runlooptrace 1\n1.0 scroll Inf 0\n",
	} {
		if _, err := Read(strings.NewReader(in)); err == nil {
			t.Errorf("Read(%q) succeeded", in)
		}
	}
}

func TestTraceTimes(t *testing.T) {
	wall := time.Date(2026, 12, 6, 14, 0, 0, 0, time.UTC)
	tr := &Trace{Records: []Record{
		{T: 50, Kind: Clock, Arg: float64(wall.UnixNano()) / 1e9},
		{T: 51, Kind: Mark}, {T: 52, Kind: Mark}, {T: 53, Kind: Tick},
	}}
	if h, ok := tr.HostTime(wall.Add(1500 * time.Millisecond)); !ok || math.Abs(h-51.5) > 1e-6 {
		t.Errorf("HostTime = %v, %v; want 51.5", h, ok)
	}
	if m, ok := tr.LastMark(); !ok || m != 52 {
		t.Errorf("LastMark = %v, %v; want 52", m, ok)
	}
	if _, ok := (&Trace{}).HostTime(wall); ok {
		t.Error("HostTime without a clock record succeeded")
	}
}

// TestAnalyze builds a trace of three frames at 1, 9 and 17 ms with one
// scroll event per class and checks how Analyze sorts them.
func TestAnalyze(t *testing.T) {
	ms := func(x float64) float64 { return 10 + x/1000 }
	rec := func(at float64, k Kind, arg float64) Record {
		if arg != 0 {
			arg = ms(arg)
		}
		return Record{T: ms(at), Kind: k, Arg: arg, Aux: 1}
	}
	recs := []Record{
		// Frame 1; the loop sleeps from 3.0 to 8.9.
		rec(0.9, Wake, 0), rec(1.0, Tick, 0), rec(2.0, TickEnd, 0), rec(2.5, Wait0, 0), rec(3.0, Wait1, 0),
		// Asleep: stamped at 4.0, the loop wakes at 8.9 and dispatches at
		// 8.95, then runs frame 2 in the same wake.
		rec(8.9, Wake, 0), rec(8.94, Send, 4.0), rec(8.95, Scroll, 4.0), rec(8.96, Handled, 0),
		rec(9.0, Tick, 0), rec(10.0, TickEnd, 0), rec(10.5, Wait0, 0), rec(11.0, Wait1, 0),
		// Pending: stamped at 10.8, before the sleep at 11.0; the loop wakes
		// at 12 without dispatching it and sleeps again at 12.5.
		rec(12.0, Wake, 0), rec(12.2, Wait0, 0), rec(12.5, Wait1, 0),
		rec(16.9, Wake, 0), rec(16.95, Scroll, 10.8),
		// Awake: stamped at 17.5, inside frame 3.
		rec(17.0, Tick, 0), rec(17.8, Scroll, 17.5), rec(18.0, TickEnd, 0), rec(18.4, Wait0, 0), rec(18.5, Wait1, 0),
		// Outside the window.
		rec(30.0, Wake, 0), rec(30.1, Scroll, 29.0),
	}
	tr := &Trace{Records: recs, Modes: []string{"kCFRunLoopDefaultMode"}, Dropped: 2}
	s := Analyze(tr, ms(0), ms(20))
	check := func(name string, got, want int) {
		t.Helper()
		if got != want {
			t.Errorf("%s = %d, want %d", name, got, want)
		}
	}
	near := func(name string, got, want float64) {
		t.Helper()
		if math.Abs(got-want) > 1e-6 {
			t.Errorf("%s = %.6f, want %.6f", name, got, want)
		}
	}
	check("Scrolls", s.Scrolls, 3)
	check("Asleep", s.Asleep, 1)
	check("Pending", s.Pending, 1)
	check("PendingWoke", s.PendingWoke, 1)
	check("Awake", s.Awake, 1)
	check("AwakeInTick", s.AwakeInTick, 1)
	check("NoWake", s.NoWake, 0)
	check("WithTick", s.WithTick, 3)
	check("TickAfter", s.TickAfter, 2)
	check("Frames", s.Frames, 3)
	check("NoSleep", s.NoSleep, 0)
	check("Wakes", s.Wakes, 4)
	check("WakesByMode", s.WakesByMode["kCFRunLoopDefaultMode"], 4)
	near("StampToWake", s.StampToWake.P50, 4.9)
	near("WakeToDispatch", s.WakeToDispatch.P50, 0.05)
	near("PendingToWake", s.PendingToWake.P50, 6.1)
	near("PendingSleepAge", s.PendingSleepAge.P50, 1.7)
	near("AwakeBusy", s.AwakeBusy.P50, 0.3)
	near("SendToScroll", s.SendToScroll.P50, 0.01)
	check("Handler", s.Handler.N, 1)
	near("DispatchToTick max", s.DispatchToTick.Max, 0.05)
	near("TickToWait0", s.TickToWait0.Max, 0.5)
	near("Wait0Wait1", s.Wait0Wait1.P50, 0.5)
	near("Sleep", s.Sleep.P50, 5.9)
	near("Wait max", s.Wait.Max, 6.15)
	check("PendingWokeEmpty", s.PendingWokeEmpty, 1)
	var out bytes.Buffer
	s.Write(&out)
	for _, want := range []string{"2 dropped", "asleep when stamped: 1 (33.3%)", "kCFRunLoopDefaultMode 4"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("summary lacks %q:\n%s", want, out.String())
		}
	}
}

// TestAnalyzePendingWakes checks how Analyze tells apart the wakes that
// came between a pending event's stamp and its dispatch.
func TestAnalyzePendingWakes(t *testing.T) {
	ms := func(x float64) float64 { return 10 + x/1000 }
	rec := func(at float64, k Kind, arg float64) Record {
		if arg != 0 {
			arg = ms(arg)
		}
		return Record{T: ms(at), Kind: k, Arg: arg, Aux: 1}
	}
	sleep := func(at float64) []Record { return []Record{rec(at, Wait0, 0), rec(at+0.1, Wait1, 0)} }
	var recs []Record
	add := func(r ...Record) { recs = append(recs, r...) }
	// Stamped at 0.1, before the sleep at 0.5; the wake at 1.0 does
	// nothing, the one at 2.0 dispatches it.
	add(rec(0, Wake, 0))
	add(sleep(0.4)...)
	add(rec(1.0, Wake, 0))
	add(sleep(1.2)...)
	add(rec(2.0, Wake, 0), rec(2.05, Send, 0.1), rec(2.06, Scroll, 0.1))
	add(sleep(2.1)...)
	// Stamped at 2.15; the wake at 3.0 runs a frame callback and sends
	// another event without dispatching it.
	add(rec(3.0, Wake, 0), rec(3.05, Send, 2.9), rec(3.1, Tick, 0), rec(3.5, TickEnd, 0))
	add(sleep(3.6)...)
	add(rec(4.0, Wake, 0), rec(4.05, Scroll, 2.15))
	add(sleep(4.1)...)
	// Stamped at 4.15; the wake at 5.0 sends another event only, the
	// one at 5.5 does nothing.
	add(rec(5.0, Wake, 0), rec(5.05, Send, 4.9))
	add(sleep(5.1)...)
	add(rec(5.5, Wake, 0))
	add(sleep(5.6)...)
	add(rec(6.0, Wake, 0), rec(6.05, Scroll, 4.15))
	add(sleep(6.1)...)
	// Stamped at 6.15, before the sleep at 6.2, and dispatched in the
	// next wake: pending without a wake in between.
	add(rec(7.0, Wake, 0), rec(7.1, Tick, 0), rec(7.2, Scroll, 6.15), rec(7.3, TickEnd, 0))
	add(sleep(7.4)...)
	s := Analyze(&Trace{Records: recs, Modes: []string{"kCFRunLoopDefaultMode"}}, ms(0), ms(10))
	got := [5]int{s.Pending, s.PendingWoke, s.PendingWokeTick, s.PendingWokeSend, s.PendingWokeEmpty}
	if want := [5]int{4, 3, 1, 1, 1}; got != want {
		t.Errorf("Pending, PendingWoke, PendingWokeTick, PendingWokeSend, PendingWokeEmpty = %v, want %v", got, want)
	}
	var out bytes.Buffer
	s.Write(&out)
	if want := "those wakes: 1 ran a frame callback, 1 sent other events, 1 did neither"; !strings.Contains(out.String(), want) {
		t.Errorf("summary lacks %q:\n%s", want, out.String())
	}
}

func TestRecorderLosslessFloatRoundTrip(t *testing.T) {
	var b bytes.Buffer
	r, err := NewRecorder(&b)
	if err != nil {
		t.Fatal(err)
	}
	ts := 12345.123456789123
	arg := 98765.987654321987
	r.Add(ts, Scroll, arg, 1)
	if err := r.Flush(); err != nil {
		t.Fatal(err)
	}
	tr, err := Read(&b)
	if err != nil {
		t.Fatal(err)
	}
	if len(tr.Records) != 1 || tr.Records[0].T != ts || tr.Records[0].Arg != arg {
		t.Fatalf("round-trip lost precision: got %+v, want T=%v Arg=%v", tr.Records, ts, arg)
	}
}

func TestAnalyzeSameTimestampAndDroppedRecordGuards(t *testing.T) {
	ms := func(x float64) float64 { return 10 + x/1000 }
	rec := func(at float64, k Kind, arg float64) Record {
		if arg != 0 {
			arg = ms(arg)
		}
		return Record{T: ms(at), Kind: k, Arg: arg, Aux: 1}
	}

	// Same-timestamp causal ordering: Wake, Tick, Wake, Send, Scroll, Handled at 5.0 ms.
	// Pending scroll stamped at 4.0 ms before Wait1 at 4.5 ms must see Tick between Wake[wk] and Wake[wi].
	sameTS := []Record{
		rec(4.5, Wait1, 0),
		rec(5.0, Wake, 0),
		rec(5.0, Tick, 0),
		rec(5.0, Wake, 0),
		rec(5.0, Send, 4.0),
		rec(5.0, Scroll, 4.0),
		rec(5.0, Handled, 0),
	}
	s := Analyze(&Trace{Records: sameTS, Modes: []string{"m"}}, ms(0), ms(10))
	if s.Pending != 1 || s.PendingWoke != 1 || s.PendingWokeTick != 1 || s.SendToScroll.N != 1 || s.Handler.N != 1 {
		t.Fatalf("same-timestamp analyze = %+v", s)
	}

	// Dropped records must not pair across the next Tick:
	// 1. Missing TickEnd on frame 1 must not count AwakeInTick from frame 2's TickEnd.
	// 2. Missing Wait1 on frame 1 must not pair with frame 2's Wait1.
	// 3. Missing Wake on frame 2 must not pair with frame 3's Wake.
	dropped := []Record{
		rec(0.9, Wake, 0), rec(1.0, Tick, 0), rec(1.8, Scroll, 1.5), // missing TickEnd, Wait0, Wait1
		rec(2.0, Tick, 0), rec(3.0, TickEnd, 0), rec(3.2, Wait0, 0), // missing Wait1
		rec(4.0, Tick, 0), rec(5.0, TickEnd, 0), rec(5.2, Wait0, 0), rec(5.4, Wait1, 0), // missing Wake
		rec(6.0, Tick, 0), rec(7.0, TickEnd, 0), rec(7.2, Wait0, 0), rec(7.4, Wait1, 0), rec(8.0, Wake, 0),
	}
	sd := Analyze(&Trace{Records: dropped, Modes: []string{"m"}}, ms(0), ms(10))
	if sd.AwakeInTick != 0 || sd.Wait0Wait1.N != 2 || sd.Sleep.N != 1 || sd.TickToWait0.N != 3 {
		t.Fatalf("dropped-guard analyze: AwakeInTick=%d Wait0Wait1.N=%d Sleep.N=%d TickToWait0.N=%d",
			sd.AwakeInTick, sd.Wait0Wait1.N, sd.Sleep.N, sd.TickToWait0.N)
	}

	// Same-timestamp order Scroll(5.0, e=5.0), Tick(5.0), TickEnd(6.0) must not count AwakeInTick.
	scrollBeforeTick := []Record{
		rec(4.0, Wake, 0),
		rec(5.0, Scroll, 5.0),
		rec(5.0, Tick, 0),
		rec(6.0, TickEnd, 0),
	}
	if got := Analyze(&Trace{Records: scrollBeforeTick, Modes: []string{"m"}}, ms(0), ms(10)); got.AwakeInTick != 0 {
		t.Fatalf("Scroll before same-timestamp Tick counted AwakeInTick=%d, want 0", got.AwakeInTick)
	}
}
