package win32

import (
	"encoding/binary"
	"math"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestParseDWMTimingBufferABIAndFrequencies(t *testing.T) {
	var buf [dwmTimingInfoSize]byte
	if len(buf) != 292 {
		t.Fatalf("packed DWM_TIMING_INFO size = %d, want 292", len(buf))
	}

	// Uninitialized cbSize must fail validation.
	if d, ok := parseDWMTimingBuffer(&buf, 10_000_000); ok || d != 0 {
		t.Fatalf("zero cbSize parsed as (%v, %v), want false", d, ok)
	}
	if d, ok := parseDWMTimingBuffer(nil, 10_000_000); ok || d != 0 {
		t.Fatalf("nil buffer parsed as (%v, %v), want false", d, ok)
	}

	// Standard Windows 10 MHz QPC at 120 Hz -> 83333 ticks -> 8.3333 ms.
	initDWMTimingBuffer(&buf)
	binary.LittleEndian.PutUint64(buf[dwmTimingQPCRefreshOff:dwmTimingQPCRefreshOff+8], 83333)
	binary.LittleEndian.PutUint32(buf[dwmTimingRateNumOffset:dwmTimingRateNumOffset+4], 120)
	binary.LittleEndian.PutUint32(buf[dwmTimingRateDenomOffset:dwmTimingRateDenomOffset+4], 1)
	got, ok := parseDWMTimingBuffer(&buf, 10_000_000)
	if !ok || got != 8333300*time.Nanosecond {
		t.Fatalf("120Hz QPC parsed as (%v, %v), want 8.3333ms", got, ok)
	}

	// Fractional 59.94 Hz (60000 / 1001) rateRefresh fallback when qpcRefreshPeriod is 0.
	initDWMTimingBuffer(&buf)
	binary.LittleEndian.PutUint32(buf[dwmTimingRateNumOffset:dwmTimingRateNumOffset+4], 60000)
	binary.LittleEndian.PutUint32(buf[dwmTimingRateDenomOffset:dwmTimingRateDenomOffset+4], 1001)
	got, ok = parseDWMTimingBuffer(&buf, 0)
	want := time.Duration(16_683_333) * time.Nanosecond
	if !ok || got < want-time.Microsecond || got > want+time.Microsecond {
		t.Fatalf("59.94Hz rateRefresh parsed as (%v, %v), want ~%v", got, ok, want)
	}

	// Sanity range guards reject bogus frequencies (>500Hz or <10Hz) and fall back cleanly.
	initDWMTimingBuffer(&buf)
	binary.LittleEndian.PutUint64(buf[dwmTimingQPCRefreshOff:dwmTimingQPCRefreshOff+8], 1000) // 10kHz out of range
	binary.LittleEndian.PutUint32(buf[dwmTimingRateNumOffset:dwmTimingRateNumOffset+4], 144)
	binary.LittleEndian.PutUint32(buf[dwmTimingRateDenomOffset:dwmTimingRateDenomOffset+4], 1)
	got, ok = parseDWMTimingBuffer(&buf, 10_000_000)
	if !ok || got < 6940*time.Microsecond || got > 6950*time.Microsecond {
		t.Fatalf("fallback to 144Hz rateRefresh got (%v, %v)", got, ok)
	}

	// Out-of-range in both QPC and rateRefresh -> false.
	initDWMTimingBuffer(&buf)
	binary.LittleEndian.PutUint64(buf[dwmTimingQPCRefreshOff:dwmTimingQPCRefreshOff+8], 1)
	binary.LittleEndian.PutUint32(buf[dwmTimingRateNumOffset:dwmTimingRateNumOffset+4], 5)
	binary.LittleEndian.PutUint32(buf[dwmTimingRateDenomOffset:dwmTimingRateDenomOffset+4], 1)
	if got, ok := parseDWMTimingBuffer(&buf, 10_000_000); ok || got != 0 {
		t.Fatalf("out-of-range inputs got (%v, %v), want (0, false)", got, ok)
	}

	// 128-bit mulDivUint64 handles large operands and catches quotient overflow.
	if q, ok := mulDivUint64(math.MaxUint64/10, 10, 10); !ok || q != math.MaxUint64/10 {
		t.Fatalf("mulDivUint64 large product = (%d, %v)", q, ok)
	}
	if q, ok := mulDivUint64(math.MaxUint64, math.MaxUint64, 1); ok || q != 0 {
		t.Fatalf("mulDivUint64 overflow = (%d, %v), want (0, false)", q, ok)
	}
}

func TestClampMonotonicTargetAndNextFrameDueFor(t *testing.T) {
	t0 := time.Unix(100, 0)
	interval120 := 8333333 * time.Nanosecond
	if got := nextFrameDueFor(t0, t0.Add(2*time.Millisecond), interval120); !got.Equal(t0.Add(interval120)) {
		t.Fatalf("120Hz cadence shifted: %v", got.Sub(t0))
	}

	t1 := clampMonotonicTarget(t0, 16*time.Millisecond, time.Time{})
	t2 := clampMonotonicTarget(t0.Add(2*time.Millisecond), 8*time.Millisecond, t1)
	if !t2.Equal(t1) {
		t.Fatalf("Target moved backward from %v to %v on refresh rate contraction", t1, t2)
	}
	t3 := clampMonotonicTarget(t0.Add(16*time.Millisecond), 8*time.Millisecond, t2)
	if !t3.After(t2) {
		t.Fatalf("Target did not advance on subsequent tick: %v vs %v", t3, t2)
	}
}

func TestFallbackFrameDispatchHeterogeneousMonitors(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// The initial simultaneous tick establishes both phases. Measure
		// callbacks in the following second, including every timer wait.
		start := time.Now()
		var mu sync.Mutex
		alarm := frameAlarm{frameWant: make(chan struct{}, 1)}
		var windows [2]frameCadence
		var calls [2][]time.Time
		intervals := [...]time.Duration{time.Second / 60, time.Second / 120}
		for i := range windows {
			windows[i].frameRequested = true
			alarm.arm(windows[i].nextFrame)
		}
		for wake := 0; wake <= 120; wake++ {
			select {
			case <-alarm.frameWant:
			default:
				t.Fatalf("lost wake %d", wake)
			}
			alarm.wait(&mu, nil)
			tick := time.Now()
			alarm.posted()
			alarm.frameArmed = false
			// The slow window requests first. Its pending request must
			// survive intermediate ticks for the fast window.
			for i := range windows {
				c := &windows[i]
				info, _ := windowFrameInfo(tick, intervals[0], intervals[i], true, false, c.lastFrameTarget, true)
				c.dispatch(tick, info, true, false, alarm.arm, func(info platform.FrameInfo) {
					if wake > 0 {
						calls[i] = append(calls[i], time.Now())
					}
					c.frameRequested = true
					alarm.arm(c.nextFrame)
				})
			}
		}
		if !alarm.due.After(start.Add(time.Second)) {
			t.Fatalf("more ticks due in first second: %v", alarm.due.Sub(start))
		}
		for i, hz := range []int{60, 120} {
			if len(calls[i]) != hz {
				t.Fatalf("%d Hz: dispatched %d frames in one second", hz, len(calls[i]))
			}
			prev := start
			for _, tick := range calls[i] {
				if tick.Sub(prev) != intervals[i] || tick.After(start.Add(time.Second)) {
					t.Fatalf("%d Hz: interval = %v at %v", hz, tick.Sub(prev), tick.Sub(start))
				}
				prev = tick
			}
		}
	})
}

func TestFallbackFrameEarlierRequestAndComposition(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		fast := now.Add(time.Second / 120)
		var mu sync.Mutex
		alarm := frameAlarm{frameWant: make(chan struct{}, 1)}
		alarm.arm(now.Add(time.Second / 60))
		<-alarm.frameWant
		done := make(chan time.Time)
		go func() {
			alarm.wait(&mu, nil)
			done <- time.Now()
		}()
		synctest.Wait()
		mu.Lock()
		alarm.arm(fast)
		mu.Unlock()
		if got := <-done; got != fast {
			t.Fatalf("earlier request woke after %v", got.Sub(now))
		}
		// A simultaneous deadline change must not queue a second tick.
		alarm.arm(now)
		alarm.posted()
		alarm.arm(time.Time{})
		if len(alarm.frameWant) != 0 || !alarm.frameArmed {
			t.Fatal("another tick queued while the first was in flight")
		}
		alarm.frameArmed = false
		c := frameCadence{frameRequested: true, nextFrame: fast}
		info := platform.FrameInfo{Interval: time.Second / 120}
		calls := 0
		deliver := func(platform.FrameInfo) { calls++ }
		c.dispatch(now, info, true, false, alarm.arm, deliver)
		if !c.frameRequested || calls != 0 || alarm.due != fast || !alarm.frameArmed {
			t.Fatal("early timer consumed pending work or failed to rearm")
		}
		c.dispatch(now, info, false, false, alarm.arm, deliver)
		if calls != 1 || c.frameRequested {
			t.Fatal("a real composition was gated by the fallback timer")
		}
	})
}

func TestDevModeWAndDWMFallbackAndHeterogeneousMonitors(t *testing.T) {
	// Verify DEVMODEW packed layout, display frequency flag check, and invalid guards.
	var dm [devModeWSize]byte
	if len(dm) != 220 {
		t.Fatalf("devModeWSize = %d, want 220", len(dm))
	}
	initDevModeWBuffer(&dm)
	binary.LittleEndian.PutUint32(dm[devModeWFieldsOffset:devModeWFieldsOffset+4], dmFieldDisplayFreq)
	binary.LittleEndian.PutUint32(dm[devModeWDisplayFreqOff:devModeWDisplayFreqOff+4], 60)
	if d, ok := parseDevModeWRefreshBuffer(&dm); !ok || d != time.Second/60 {
		t.Fatalf("60Hz DEVMODEW parsed as (%v, %v), want %v", d, ok, time.Second/60)
	}
	// freq=1 means "default/unknown" on Win32 and must not succeed.
	binary.LittleEndian.PutUint32(dm[devModeWDisplayFreqOff:devModeWDisplayFreqOff+4], 1)
	if d, ok := parseDevModeWRefreshBuffer(&dm); ok || d != 0 {
		t.Fatalf("freq=1 parsed as (%v, %v), want (0, false)", d, ok)
	}

	// Verify DWM query failure does not stick to prior 120Hz and falls back to
	// display mode frequency or safe 60Hz frameInterval.
	iv120 := resolveFrameClockInterval(time.Second/120, true, func() (time.Duration, bool) {
		t.Fatal("fallback should not be called when DWM succeeded")
		return 0, false
	})
	if iv120 != time.Second/120 {
		t.Fatalf("DWM 120Hz = %v, want %v", iv120, time.Second/120)
	}
	ivDisplay := resolveFrameClockInterval(0, false, func() (time.Duration, bool) {
		return time.Second / 75, true
	})
	if ivDisplay != time.Second/75 {
		t.Fatalf("DWM failed -> display fallback = %v, want %v", ivDisplay, time.Second/75)
	}
	ivSafe60 := resolveFrameClockInterval(0, false, func() (time.Duration, bool) {
		return 0, false
	})
	if ivSafe60 != frameInterval {
		t.Fatalf("DWM + display failed -> safe fallback = %v, want %v", ivSafe60, frameInterval)
	}

	// Verify multi-monitor heterogeneous refresh rates (120Hz primary + 60Hz secondary)
	// receive independent intervals instead of pinning every screen to 120Hz.
	t0 := time.Unix(200, 0)
	primaryInfo, target1 := windowFrameInfo(t0, time.Second/120, time.Second/120, true, true, time.Time{}, false)
	secondaryInfo, target2 := windowFrameInfo(t0, time.Second/120, time.Second/60, true, true, time.Time{}, false)
	if primaryInfo.Interval != time.Second/120 {
		t.Fatalf("primary interval = %v, want 120Hz", primaryInfo.Interval)
	}
	if secondaryInfo.Interval != time.Second/60 {
		t.Fatalf("secondary interval = %v, want 60Hz", secondaryInfo.Interval)
	}
	if !target1.Before(target2) {
		t.Fatalf("expected 120Hz target (%v) < 60Hz target (%v)", target1, target2)
	}
	// Fractional DWM rate (59.94Hz) is preserved over rounded 60Hz when on the same nominal monitor.
	frac5994 := time.Duration(16_683_333) * time.Nanosecond
	sameInfo, _ := windowFrameInfo(t0, frac5994, time.Second/60, true, true, time.Time{}, false)
	if sameInfo.Interval != frac5994 {
		t.Fatalf("same-nominal fractional DWM rate overridden: %v vs %v", sameInfo.Interval, frac5994)
	}

	// Verify reusable query buffers incur 0 heap allocations per tick.
	q := new(dwmTimingQuery)
	if allocs := testing.AllocsPerRun(100, func() {
		initDWMTimingBuffer(&q.buf)
		binary.LittleEndian.PutUint64(q.buf[dwmTimingQPCRefreshOff:dwmTimingQPCRefreshOff+8], 83333)
		_, _ = parseDWMTimingBuffer(&q.buf, 10_000_000)
	}); allocs != 0 {
		t.Fatalf("reusable DWM buffer allocs/run = %v, want 0", allocs)
	}
}

func TestMonitorRefreshCacheQueriesOncePerMonitorUntilInvalidated(t *testing.T) {
	queries := map[uintptr]int{}
	c := monitorRefreshCache{query: func(hmon uintptr) (time.Duration, bool) {
		queries[hmon]++
		if hmon == 2 {
			return 0, false
		}
		return time.Second / 120, true
	}}
	for range 3 {
		if iv, ok := c.interval(1); !ok || iv != time.Second/120 {
			t.Fatalf("monitor 1 = %v, %v", iv, ok)
		}
		if _, ok := c.interval(2); ok {
			t.Fatal("failed query reported ok")
		}
	}
	if queries[1] != 1 || queries[2] != 1 {
		t.Fatalf("queries across ticks = %v, want one per monitor", queries)
	}
	if allocs := testing.AllocsPerRun(100, func() { c.interval(1) }); allocs != 0 {
		t.Fatalf("cached lookup allocs/run = %v, want 0", allocs)
	}
	c.invalidate()
	c.interval(1)
	if queries[1] != 2 {
		t.Fatalf("query after invalidate = %d, want 2", queries[1])
	}
}

func TestParseDWMTimingSnapshotQPCVBlank(t *testing.T) {
	var buf [dwmTimingInfoSize]byte
	if snap, ok := parseDWMTimingSnapshot(&buf, 10_000_000); ok || snap.QPCVBlank != 0 {
		t.Fatalf("invalid cbSize parsed as (%+v, %v)", snap, ok)
	}
	if snap, ok := parseDWMTimingSnapshot(nil, 10_000_000); ok || snap.QPCVBlank != 0 {
		t.Fatalf("nil buffer parsed as (%+v, %v)", snap, ok)
	}

	// Valid refresh and qpcVBlank.
	initDWMTimingBuffer(&buf)
	binary.LittleEndian.PutUint64(buf[dwmTimingQPCRefreshOff:dwmTimingQPCRefreshOff+8], 166667)
	binary.LittleEndian.PutUint64(buf[dwmTimingQPCVBlankOff:dwmTimingQPCVBlankOff+8], 987654321)
	snap, ok := parseDWMTimingSnapshot(&buf, 10_000_000)
	if !ok || snap.QPCVBlank != 987654321 || snap.RefreshInterval != 16666700*time.Nanosecond || snap.QPCFreq != 10_000_000 {
		t.Fatalf("valid snapshot = (%+v, %v)", snap, ok)
	}

	// qpcVBlank == 0 and > math.MaxInt64 map to 0 while preserving refresh interval.
	for _, rawVB := range []uint64{0, math.MaxInt64 + 1} {
		initDWMTimingBuffer(&buf)
		binary.LittleEndian.PutUint64(buf[dwmTimingQPCRefreshOff:dwmTimingQPCRefreshOff+8], 83333)
		binary.LittleEndian.PutUint64(buf[dwmTimingQPCVBlankOff:dwmTimingQPCVBlankOff+8], rawVB)
		snap, ok = parseDWMTimingSnapshot(&buf, 10_000_000)
		if !ok || snap.QPCVBlank != 0 || snap.RefreshInterval != 8333300*time.Nanosecond {
			t.Fatalf("rawVB=%#x snapshot = (%+v, %v)", rawVB, snap, ok)
		}
	}

	// Valid qpcVBlank with unusable refresh rate still succeeds for snapshot callers,
	// while parseDWMTimingBuffer continues returning false.
	initDWMTimingBuffer(&buf)
	binary.LittleEndian.PutUint64(buf[dwmTimingQPCVBlankOff:dwmTimingQPCVBlankOff+8], 424242)
	snap, ok = parseDWMTimingSnapshot(&buf, 10_000_000)
	if !ok || snap.QPCVBlank != 424242 || snap.RefreshInterval != 0 {
		t.Fatalf("vblank-only snapshot = (%+v, %v)", snap, ok)
	}
	if d, ok := parseDWMTimingBuffer(&buf, 10_000_000); ok || d != 0 {
		t.Fatalf("parseDWMTimingBuffer accepted vblank-only buffer: (%v, %v)", d, ok)
	}
}

func TestQPCTicksToDurationBoundaries(t *testing.T) {
	if d, ok := qpcTicksToDuration(10, 0); ok || d != 0 {
		t.Fatalf("zero freq = (%v, %v), want (0, false)", d, ok)
	}
	if d, ok := qpcTicksToDuration(0, 10_000_000); !ok || d != 0 {
		t.Fatalf("zero delta = (%v, %v), want (0, true)", d, ok)
	}
	if d, ok := qpcTicksToDuration(10_000_000, 10_000_000); !ok || d != time.Second {
		t.Fatalf("+1s = (%v, %v)", d, ok)
	}
	if d, ok := qpcTicksToDuration(-10_000_000, 10_000_000); !ok || d != -time.Second {
		t.Fatalf("-1s = (%v, %v)", d, ok)
	}
	// Exact math.MinInt64 at 1 GHz maps cleanly to time.Duration(math.MinInt64).
	if d, ok := qpcTicksToDuration(math.MinInt64, uint64(time.Second)); !ok || d != time.Duration(math.MinInt64) {
		t.Fatalf("MinInt64 at 1GHz = (%v, %v)", d, ok)
	}
	// Overflow cases fail closed (both mulDiv overflow and Duration range overflow).
	if d, ok := qpcTicksToDuration(math.MaxInt64, 1); ok || d != 0 {
		t.Fatalf("positive mulDiv overflow = (%v, %v), want false", d, ok)
	}
	if d, ok := qpcTicksToDuration(math.MinInt64, 1); ok || d != 0 {
		t.Fatalf("negative mulDiv overflow = (%v, %v), want false", d, ok)
	}
	if d, ok := qpcTicksToDuration(math.MaxInt64, 500_000_000); ok || d != 0 {
		t.Fatalf("positive duration overflow = (%v, %v), want false", d, ok)
	}
	if d, ok := qpcTicksToDuration(math.MinInt64, 500_000_000); ok || d != 0 {
		t.Fatalf("negative duration overflow = (%v, %v), want false", d, ok)
	}
	// Hits ns > uint64(math.MaxInt64)+1 after mulDiv succeeds.
	if d, ok := qpcTicksToDuration(math.MinInt64, 750_000_000); ok || d != 0 {
		t.Fatalf("negative duration range overflow (750MHz) = (%v, %v), want false", d, ok)
	}
}

func TestQPCClockAnchorRecalibrationAndFeedback(t *testing.T) {
	const freq uint64 = 10_000_000
	base := time.Unix(1000, 0)
	now := base
	qpc := int64(5_000_000_000)

	// Verify ConvertQPCDelta single-shot validation.
	if _, ok := ConvertQPCDelta(now, 0, qpc, freq); ok {
		t.Fatal("ConvertQPCDelta accepted qpcNow=0")
	}
	if _, ok := ConvertQPCDelta(now, qpc, qpc-11*int64(freq), freq); ok {
		t.Fatal("ConvertQPCDelta accepted delta < -10s")
	}
	if _, ok := ConvertQPCDelta(now, qpc, qpc+2*int64(freq), freq); ok {
		t.Fatal("ConvertQPCDelta accepted delta > +1s")
	}
	if got, ok := ConvertQPCDelta(now, qpc, qpc-int64(freq/100), freq); !ok || got.Sub(now) != -10*time.Millisecond {
		t.Fatalf("ConvertQPCDelta -10ms = (%v, %v)", got.Sub(now), ok)
	}

	// Build a clock whose 16 calibration calls pick the tightest RTT bracket (sample #7).
	step := 0
	sampleQPC := qpc
	sampleTime := base
	sampleOK := true
	var callNum int
	clk := NewQPCClock(
		func() time.Time {
			t := sampleTime
			// Even calls are t1, odd calls are t2.
			if callNum%2 == 1 {
				if step == 7 {
					t = sampleTime.Add(10 * time.Microsecond)
				} else {
					t = sampleTime.Add(5 * time.Millisecond)
				}
				step++
			}
			callNum++
			return t
		},
		func() (int64, bool) {
			return sampleQPC, sampleOK
		},
		func() (uint64, bool) {
			return freq, true
		},
	)

	syncQPC := qpc - 8*int64(freq/1000) // -8 ms
	got, ok := clk.Convert(base, syncQPC, qpc)
	if !ok {
		t.Fatal("initial QPCClock.Convert failed")
	}
	if diff := got.Sub(base.Add(-8 * time.Millisecond)); diff < -time.Millisecond || diff > time.Millisecond {
		t.Fatalf("initial Convert diff = %v, want near 0", diff)
	}

	// Out-of-range raw delta (syncQPC vs qpcNow) rejected cleanly.
	if _, ok := clk.Convert(base, qpc-12*int64(freq), qpc); ok {
		t.Fatal("expected rejection for rawDelta < -10s")
	}

	// Skew > 500 ms triggers automatic recalibration and succeeds within +-100us.
	sampleTime = base.Add(2 * time.Second)
	sampleQPC = qpc + 2*int64(freq) + 750*int64(freq/1000)
	step = 0
	callNum = 0
	wantSkew := sampleTime.Add(-time.Millisecond)
	if got, ok := clk.Convert(sampleTime, sampleQPC-int64(freq/1000), sampleQPC); !ok || got.Sub(wantSkew).Abs() > 100*time.Microsecond {
		t.Fatalf("recalibration after >500ms skew = (%v, %v), want within 100us of %v", got, ok, wantSkew)
	}

	// Anchor older than 1 hour refreshes automatically and stays accurate within +-100us.
	sampleTime = base.Add(2 * time.Hour)
	sampleQPC = qpc + int64(2*time.Hour/time.Second)*int64(freq)
	step = 0
	callNum = 0
	wantAge := sampleTime.Add(-time.Millisecond)
	if got, ok := clk.Convert(sampleTime, sampleQPC-int64(freq/1000), sampleQPC); !ok || got.Sub(wantAge).Abs() > 100*time.Microsecond {
		t.Fatalf("recalibration after >1h age = (%v, %v), want within 100us of %v", got, ok, wantAge)
	}

	// Consistent historical pair (H0-2h, Q0-2h) must succeed even after recalibrating
	// to the newer anchor (H0, Q0), without tripping hostElapsed > qpcRejectSkew.
	histTime := base
	histQPC := qpc
	wantHist := histTime.Add(-time.Millisecond)
	step = 0
	callNum = 0
	if got, ok := clk.Convert(histTime, histQPC-int64(freq/1000), histQPC); !ok || got.Sub(wantHist).Abs() > 100*time.Microsecond {
		t.Fatalf("consistent historical pair = (%v, %v), want within 100us of %v", got, ok, wantHist)
	}

	// Sample staying >10s skewed even after recalibration is honestly rejected.
	if _, ok := clk.Convert(sampleTime, sampleQPC-15*int64(freq), sampleQPC-15*int64(freq)); ok {
		t.Fatal("expected rejection when |skew| > 10s persists after recalibration")
	}

	// Concurrent callers witnessing the same stale anchor recalibrate only once.
	var freqCalls sync.WaitGroup
	var calCount int
	var calMu sync.Mutex
	gate := make(chan struct{})
	firstEntered := make(chan struct{})
	var firstOnce sync.Once
	raceClk := NewQPCClock(
		func() time.Time { return base },
		func() (int64, bool) { return qpc, true },
		func() (uint64, bool) {
			calMu.Lock()
			calCount++
			n := calCount
			calMu.Unlock()
			if n == 2 {
				firstOnce.Do(func() { close(firstEntered) })
				<-gate
			}
			return freq, true
		},
	)
	if _, ok := raceClk.Convert(base, qpc, qpc); !ok {
		t.Fatal("raceClk initial Convert failed")
	}
	staleAnchor := raceClk.anchor.Load()
	freqCalls.Add(4)
	go func() {
		defer freqCalls.Done()
		raceClk.recalibrate(staleAnchor, false)
	}()
	<-firstEntered
	for range 3 {
		go func() {
			defer freqCalls.Done()
			raceClk.recalibrate(staleAnchor, false)
		}()
	}
	time.Sleep(10 * time.Millisecond)
	close(gate)
	freqCalls.Wait()
	calMu.Lock()
	gotCal := calCount
	calMu.Unlock()
	if gotCal != 2 {
		t.Fatalf("concurrent recalibrate invoked sampleFreq %d times (1 initial + 1 race), want 2", gotCal)
	}

	// ConvertPresentFeedback honestly leaves PresentedAt zero on Disjoint/zero timestamps.
	timing := DWMTiming{RefreshInterval: 16666667 * time.Nanosecond, QPCVBlank: sampleQPC - 4*int64(freq/1000), QPCFreq: freq}
	fbDisjoint := clk.ConvertPresentFeedback(sampleTime, 42, sampleQPC, sampleQPC, true, timing)
	if fbDisjoint.FrameID != 42 || !fbDisjoint.PresentedAt.IsZero() || fbDisjoint.RefreshInterval != timing.RefreshInterval {
		t.Fatalf("disjoint feedback = %+v", fbDisjoint)
	}
	fbZero := clk.ConvertPresentFeedback(sampleTime, 43, 0, sampleQPC, false, timing)
	if !fbZero.PresentedAt.IsZero() {
		t.Fatalf("zero SyncQPC feedback fabricated timestamp: %+v", fbZero)
	}
	fbOK := clk.ConvertPresentFeedback(sampleTime, 44, sampleQPC-2*int64(freq/1000), sampleQPC, false, timing)
	if fbOK.PresentedAt.IsZero() || fbOK.FrameID != 44 {
		t.Fatalf("valid feedback failed: %+v", fbOK)
	}
	if vb, ok := clk.ConvertVBlank(sampleTime, timing); !ok || vb.IsZero() {
		t.Fatalf("ConvertVBlank failed: (%v, %v)", vb, ok)
	}
	if _, ok := clk.ConvertVBlank(sampleTime, DWMTiming{}); ok {
		t.Fatal("ConvertVBlank accepted zero QPCVBlank")
	}

	// Zero allocation on steady-state Convert / ConvertPresentFeedback.
	if testing.CoverMode() == "" {
		if allocs := testing.AllocsPerRun(100, func() {
			_ = clk.ConvertPresentFeedback(sampleTime, 45, sampleQPC-2*int64(freq/1000), sampleQPC, false, timing)
		}); allocs != 0 {
			t.Fatalf("ConvertPresentFeedback allocs/run = %v, want 0", allocs)
		}
	}
}
