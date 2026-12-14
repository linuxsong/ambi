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
