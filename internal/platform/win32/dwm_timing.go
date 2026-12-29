package win32

import (
	"encoding/binary"
	"math"
	"math/bits"
	"sync"
	"sync/atomic"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

const (
	// dwmTimingInfoSize is sizeof(DWM_TIMING_INFO) under #pragma pack(1).
	// Using a raw packed byte buffer rather than a Go struct prevents Go field
	// alignment padding from inflating cbSize and causing E_INVALIDARG.
	dwmTimingInfoSize        = 292
	dwmTimingCBSizeOffset    = 0
	dwmTimingRateNumOffset   = 4
	dwmTimingRateDenomOffset = 8
	dwmTimingQPCRefreshOff   = 12
	dwmTimingRateComposeOff  = 20
	dwmTimingQPCVBlankOff    = 28

	// devModeWSize and offsets match Win32 DEVMODEW (wingdi.h) unconditionally
	// across architectures without Go struct padding ambiguity.
	devModeWSize           = 220
	devModeWSizeOffset     = 68
	devModeWFieldsOffset   = 72
	devModeWDisplayFreqOff = 184
	dmFieldDisplayFreq     = 0x00400000
	enumCurrentSettings    = ^uint32(0) // (DWORD)-1

	minDWMRefreshInterval = 2 * time.Millisecond   // 500 Hz sanity ceiling
	maxDWMRefreshInterval = 100 * time.Millisecond // 10 Hz sanity floor

	qpcMinRawDelta     = -10 * time.Second
	qpcMaxRawDelta     = time.Second
	qpcRecalSkew       = 500 * time.Millisecond
	qpcRejectSkew      = 10 * time.Second
	qpcAnchorMaxAge    = time.Hour
	qpcAnchorSampleNum = 16
)

// DWMTiming holds a read-only snapshot parsed from Win32 DWM_TIMING_INFO.
type DWMTiming struct {
	RefreshInterval time.Duration
	QPCVBlank       int64
	QPCFreq         uint64
}

// dwmTimingQuery holds a reusable packed buffer so frameClock ticks allocate zero bytes.
type dwmTimingQuery struct {
	buf [dwmTimingInfoSize]byte
}

func initDWMTimingBuffer(buf *[dwmTimingInfoSize]byte) {
	*buf = [dwmTimingInfoSize]byte{}
	binary.LittleEndian.PutUint32(buf[dwmTimingCBSizeOffset:dwmTimingCBSizeOffset+4], dwmTimingInfoSize)
}

func initDevModeWBuffer(buf *[devModeWSize]byte) {
	*buf = [devModeWSize]byte{}
	binary.LittleEndian.PutUint16(buf[devModeWSizeOffset:devModeWSizeOffset+2], devModeWSize)
}

func parseDevModeWRefreshBuffer(buf *[devModeWSize]byte) (time.Duration, bool) {
	if buf == nil || binary.LittleEndian.Uint16(buf[devModeWSizeOffset:devModeWSizeOffset+2]) != devModeWSize {
		return 0, false
	}
	fields := binary.LittleEndian.Uint32(buf[devModeWFieldsOffset : devModeWFieldsOffset+4])
	freq := binary.LittleEndian.Uint32(buf[devModeWDisplayFreqOff : devModeWDisplayFreqOff+4])
	// Windows uses 0 or 1 in dmDisplayFrequency to signify "hardware default/unknown".
	if freq <= 1 || (fields != 0 && fields&dmFieldDisplayFreq == 0) {
		return 0, false
	}
	return validRefreshDuration(uint64(time.Second) / uint64(freq))
}

func mulDivUint64(value, mul, div uint64) (uint64, bool) {
	if value == 0 || mul == 0 || div == 0 {
		return 0, false
	}
	hi, lo := bits.Mul64(value, mul)
	lo, carry := bits.Add64(lo, div/2, 0)
	hi, carry2 := bits.Add64(hi, 0, carry)
	if carry2 != 0 || hi >= div {
		return 0, false
	}
	q, _ := bits.Div64(hi, lo, div)
	return q, true
}

func validRefreshDuration(ns uint64) (time.Duration, bool) {
	d := time.Duration(ns)
	if d < minDWMRefreshInterval || d > maxDWMRefreshInterval {
		return 0, false
	}
	return d, true
}

// parseDWMTimingSnapshot extracts the refresh period and qpcVBlank timestamp
// from a packed 292-byte DWM_TIMING_INFO buffer (ADR-021 §2.5, ADR-133 §4.5.2).
// It prefers qpcRefreshPeriod divided by qpcFreq and falls back to rateRefresh
// (numerator/denominator Hz). Non-positive or >MaxInt64 qpcVBlank values map
// to zero.
func parseDWMTimingSnapshot(buf *[dwmTimingInfoSize]byte, qpcFreq uint64) (DWMTiming, bool) {
	if buf == nil || binary.LittleEndian.Uint32(buf[dwmTimingCBSizeOffset:dwmTimingCBSizeOffset+4]) != dwmTimingInfoSize {
		return DWMTiming{}, false
	}
	out := DWMTiming{QPCFreq: qpcFreq}
	rawVBlank := binary.LittleEndian.Uint64(buf[dwmTimingQPCVBlankOff : dwmTimingQPCVBlankOff+8])
	if rawVBlank > 0 && rawVBlank <= math.MaxInt64 {
		out.QPCVBlank = int64(rawVBlank)
	}
	qpcPeriod := binary.LittleEndian.Uint64(buf[dwmTimingQPCRefreshOff : dwmTimingQPCRefreshOff+8])
	if qpcFreq > 0 && qpcPeriod > 0 {
		if ns, ok := mulDivUint64(qpcPeriod, uint64(time.Second), qpcFreq); ok {
			if d, valid := validRefreshDuration(ns); valid {
				out.RefreshInterval = d
				return out, true
			}
		}
	}
	num := binary.LittleEndian.Uint32(buf[dwmTimingRateNumOffset : dwmTimingRateNumOffset+4])
	den := binary.LittleEndian.Uint32(buf[dwmTimingRateDenomOffset : dwmTimingRateDenomOffset+4])
	if num > 0 && den > 0 {
		if ns, ok := mulDivUint64(uint64(den), uint64(time.Second), uint64(num)); ok {
			if d, valid := validRefreshDuration(ns); valid {
				out.RefreshInterval = d
				return out, true
			}
		}
	}
	if out.QPCVBlank > 0 {
		return out, true
	}
	return DWMTiming{}, false
}

// parseDWMTimingBuffer extracts the display refresh period from a packed
// 292-byte DWM_TIMING_INFO buffer (ADR-021 §2.5).
func parseDWMTimingBuffer(buf *[dwmTimingInfoSize]byte, qpcFreq uint64) (time.Duration, bool) {
	snap, ok := parseDWMTimingSnapshot(buf, qpcFreq)
	if !ok || snap.RefreshInterval <= 0 {
		return 0, false
	}
	return snap.RefreshInterval, true
}

// qpcTicksToDuration converts a signed QPC tick delta into time.Duration using
// 128-bit integer scaling so large QPC counts avoid float64 precision loss.
func qpcTicksToDuration(delta int64, freq uint64) (time.Duration, bool) {
	if freq == 0 {
		return 0, false
	}
	if delta == 0 {
		return 0, true
	}
	neg := delta < 0
	var abs uint64
	if neg {
		// Safe against math.MinInt64 without signed overflow.
		abs = uint64(-(delta + 1)) + 1
	} else {
		abs = uint64(delta)
	}
	ns, ok := mulDivUint64(abs, uint64(time.Second), freq)
	if !ok {
		return 0, false
	}
	if neg {
		if ns > uint64(math.MaxInt64)+1 {
			return 0, false
		}
		if ns == uint64(math.MaxInt64)+1 {
			return time.Duration(math.MinInt64), true
		}
		return -time.Duration(ns), true
	}
	if ns > math.MaxInt64 {
		return 0, false
	}
	return time.Duration(ns), true
}

// ConvertQPCDelta maps targetQPC into Go's monotonic time.Time domain from a
// single paired (hostNow, qpcNow) reading. Non-positive timestamps or deltas
// outside [-10s, +1s] are rejected.
func ConvertQPCDelta(hostNow time.Time, qpcNow, targetQPC int64, freq uint64) (time.Time, bool) {
	if qpcNow <= 0 || targetQPC <= 0 || freq == 0 {
		return time.Time{}, false
	}
	d, ok := qpcTicksToDuration(targetQPC-qpcNow, freq)
	if !ok || d < qpcMinRawDelta || d > qpcMaxRawDelta {
		return time.Time{}, false
	}
	return hostNow.Add(d), true
}

type qpcClockAnchor struct {
	host time.Time
	qpc  int64
	freq uint64
}

// QPCClock anchors Windows QueryPerformanceCounter timestamps to Go's monotonic
// time.Time domain using a 16-sample minimum-RTT bracket (symmetric to macOS
// mediaClockConverter). Hot-path reads are lock-free; skew above 500 ms or an
// anchor older than 1 hour triggers recalibration, and samples remaining beyond
// +-10 s after recalibration are honestly rejected.
type QPCClock struct {
	mu         sync.Mutex
	anchor     atomic.Pointer[qpcClockAnchor]
	sampleNow  func() time.Time
	sampleQPC  func() (int64, bool)
	sampleFreq func() (uint64, bool)
}

// NewQPCClock constructs a QPCClock backed by explicit clock samplers.
func NewQPCClock(sampleNow func() time.Time, sampleQPC func() (int64, bool), sampleFreq func() (uint64, bool)) *QPCClock {
	return &QPCClock{
		sampleNow:  sampleNow,
		sampleQPC:  sampleQPC,
		sampleFreq: sampleFreq,
	}
}

func (c *QPCClock) now() time.Time {
	if c.sampleNow != nil {
		return c.sampleNow()
	}
	return time.Now()
}

func (c *QPCClock) ensure() *qpcClockAnchor {
	if a := c.anchor.Load(); a != nil {
		return a
	}
	return c.recalibrate(nil, true)
}

func (c *QPCClock) recalibrate(prev *qpcClockAnchor, keepExisting bool) *qpcClockAnchor {
	if c.sampleQPC == nil || c.sampleFreq == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	// Reuse any newer anchor published by a racing goroutine to avoid redundant sampling.
	if cur := c.anchor.Load(); cur != nil && (keepExisting || cur != prev) {
		return cur
	}
	freq, ok := c.sampleFreq()
	if !ok || freq == 0 {
		return nil
	}
	var best *qpcClockAnchor
	bestSpan := time.Duration(math.MaxInt64)
	for range qpcAnchorSampleNum {
		t1 := c.now()
		q, qOK := c.sampleQPC()
		t2 := c.now()
		if !qOK || q <= 0 {
			continue
		}
		span := t2.Sub(t1)
		if span >= 0 && span < bestSpan {
			bestSpan = span
			best = &qpcClockAnchor{
				host: t1.Add(span / 2),
				qpc:  q,
				freq: freq,
			}
		}
	}
	if best != nil {
		c.anchor.Store(best)
	}
	return best
}

func anchorNeedsRecal(a *qpcClockAnchor, now time.Time, qpcNow int64) (skew time.Duration, recal bool) {
	hostElapsed := now.Sub(a.host)
	if hostElapsed > qpcAnchorMaxAge || hostElapsed < -qpcAnchorMaxAge {
		return 0, true
	}
	expectedDelta, ok := qpcTicksToDuration(qpcNow-a.qpc, a.freq)
	if !ok {
		return 0, true
	}
	skew = expectedDelta - hostElapsed
	if skew > qpcRecalSkew || skew < -qpcRecalSkew {
		return skew, true
	}
	return skew, false
}

func validRawQPCDelta(syncQPC, qpcNow int64, freq uint64) bool {
	d, ok := qpcTicksToDuration(syncQPC-qpcNow, freq)
	return ok && d >= qpcMinRawDelta && d <= qpcMaxRawDelta
}

// Convert maps syncQPC into Go's monotonic time.Time domain using the paired
// qpcNow sample for domain validation and anchor drift checks.
func (c *QPCClock) Convert(now time.Time, syncQPC, qpcNow int64) (time.Time, bool) {
	if c == nil || syncQPC <= 0 || qpcNow <= 0 {
		return time.Time{}, false
	}
	a := c.ensure()
	if a == nil || !validRawQPCDelta(syncQPC, qpcNow, a.freq) {
		return time.Time{}, false
	}
	if _, recal := anchorNeedsRecal(a, now, qpcNow); recal {
		a = c.recalibrate(a, false)
		if a == nil || !validRawQPCDelta(syncQPC, qpcNow, a.freq) {
			return time.Time{}, false
		}
		hostElapsed := now.Sub(a.host)
		expectedDelta, ok := qpcTicksToDuration(qpcNow-a.qpc, a.freq)
		if !ok {
			return time.Time{}, false
		}
		skew := expectedDelta - hostElapsed
		if skew > qpcRejectSkew || skew < -qpcRejectSkew {
			return time.Time{}, false
		}
	}
	syncDelta, ok := qpcTicksToDuration(syncQPC-a.qpc, a.freq)
	if !ok {
		return time.Time{}, false
	}
	return a.host.Add(syncDelta), true
}

// ConvertPresentFeedback turns raw DXGI presentation timing scalars into a
// platform.PresentationFeedback without importing d3d11native. Disjoint or
// invalid samples honestly leave PresentedAt zero.
func (c *QPCClock) ConvertPresentFeedback(
	now time.Time,
	submitID uint64,
	syncQPC, qpcNow int64,
	disjoint bool,
	timing DWMTiming,
) platform.PresentationFeedback {
	fb := platform.PresentationFeedback{
		FrameID:         submitID,
		RefreshInterval: timing.RefreshInterval,
	}
	if c == nil || disjoint || syncQPC <= 0 || qpcNow <= 0 {
		return fb
	}
	if presented, ok := c.Convert(now, syncQPC, qpcNow); ok {
		fb.PresentedAt = presented
	}
	return fb
}

// ConvertVBlank maps timing.QPCVBlank into Go's monotonic time.Time domain using
// a fresh QPC reading sampled in the same domain.
func (c *QPCClock) ConvertVBlank(now time.Time, timing DWMTiming) (time.Time, bool) {
	if c == nil || timing.QPCVBlank <= 0 || c.sampleQPC == nil {
		return time.Time{}, false
	}
	qpcNow, ok := c.sampleQPC()
	if !ok || qpcNow <= 0 {
		return time.Time{}, false
	}
	return c.Convert(now, timing.QPCVBlank, qpcNow)
}

// resolveFrameClockInterval resolves the active pacing interval after querying
// DWM timing. When DWM fails, it queries the current display mode refresh rate
// or falls back to safe 60 Hz frameInterval rather than holding onto a stale
// high-refresh rate (such as 120 Hz after switching or disabling DWM).
func resolveFrameClockInterval(dwmInterval time.Duration, dwmOK bool, fallbackQuery func() (time.Duration, bool)) time.Duration {
	if dwmOK && dwmInterval > 0 {
		return dwmInterval
	}
	if fallbackQuery != nil {
		if d, ok := fallbackQuery(); ok && d > 0 {
			return d
		}
	}
	return frameInterval
}

// monitorRefreshCache keeps each display's refresh interval across frame
// ticks, keyed by HMONITOR, so the display-mode query (which reaches the
// display driver) runs once per monitor instead of on every tick. The
// platform clears it on WM_DISPLAYCHANGE and WM_DPICHANGED; a window moving to
// another monitor looks up that monitor's entry. UI thread only.
type monitorRefreshCache struct {
	query   func(hmon uintptr) (time.Duration, bool)
	entries map[uintptr]monitorRefresh
}

type monitorRefresh struct {
	interval time.Duration
	ok       bool
}

func (c *monitorRefreshCache) interval(hmon uintptr) (time.Duration, bool) {
	if r, ok := c.entries[hmon]; ok {
		return r.interval, r.ok
	}
	var r monitorRefresh
	if c.query != nil {
		r.interval, r.ok = c.query(hmon)
	}
	if c.entries == nil {
		c.entries = make(map[uintptr]monitorRefresh)
	}
	c.entries[hmon] = r
	return r.interval, r.ok
}

func (c *monitorRefreshCache) invalidate() {
	clear(c.entries)
}

// frameAlarm coalesces requests under plat.mu. A zero deadline is immediate.
// Only the UI thread changes frameArmed, from the first request until the
// helper window receives the tick.
type frameAlarm struct {
	frameArmed bool
	due        time.Time
	frameWant  chan struct{}
}

func (a *frameAlarm) arm(due time.Time) {
	if a.frameWant == nil || (a.frameArmed && !due.Before(a.due)) {
		return
	}
	a.frameArmed, a.due = true, due
	select {
	case a.frameWant <- struct{}{}:
	default:
	}
}

// wait runs on the frame clock after DwmFlush returned without waiting.
// A faster window can advance the deadline while the timer is asleep.
func (a *frameAlarm) wait(mu *sync.Mutex, stop <-chan struct{}) bool {
	for {
		mu.Lock()
		d := time.Until(a.due)
		mu.Unlock()
		if d <= 0 {
			return true
		}
		t := time.NewTimer(d)
		select {
		case <-stop:
			t.Stop()
			return false
		case <-a.frameWant:
			t.Stop()
		case <-t.C:
			return true
		}
	}
}

func (a *frameAlarm) posted() {
	// Retire any earlier deadline that raced the timer or DwmFlush. No
	// request can advance the zero deadline while the message is in flight.
	a.due = time.Time{}
	select {
	case <-a.frameWant:
	default:
	}
}

// frameCadence belongs to one window. Real compositions always win over
// timer deadlines. Advance from the deadline to avoid accumulating jitter.
type frameCadence struct {
	frameRequested  bool
	nextFrame       time.Time
	lastFrameTarget time.Time
}

func (c *frameCadence) dispatch(tick time.Time, info platform.FrameInfo, timer, pumping bool, arm func(time.Time), deliver func(platform.FrameInfo)) {
	if timer && tick.Before(c.nextFrame) {
		arm(c.nextFrame)
		return
	}
	if timer {
		c.nextFrame = nextFrameDueFor(c.nextFrame, tick, info.Interval)
	} else {
		c.nextFrame = tick.Add(info.Interval)
	}
	if pumping {
		arm(c.nextFrame)
	}
	if c.frameRequested {
		c.frameRequested = false
		c.lastFrameTarget = info.Target
		deliver(info)
	}
}

// windowFrameInfo selects the effective refresh interval for a window:
// when a window sits on a display whose refresh rate differs significantly
// from the global DWM cadence (multi-monitor heterogeneous refresh), or when
// DWM timing is inactive, it prefers the window's own display mode interval so
// secondary displays are not pinned to a stale primary refresh rate.
func windowFrameInfo(tick time.Time, globalInterval, monitorInterval time.Duration, monitorOK, dwmActive bool, lastTarget time.Time, measureSignal bool) (platform.FrameInfo, time.Time) {
	iv := globalInterval
	if monitorOK && monitorInterval > 0 {
		if !dwmActive || iv <= 0 {
			iv = monitorInterval
		} else {
			diff := monitorInterval - iv
			if diff < 0 {
				diff = -diff
			}
			// Preserve high-precision fractional DWM rates (e.g. 59.94 Hz) when
			// matching the same nominal display, but honor heterogeneous monitors
			// (e.g. 60 Hz vs 120 Hz).
			if diff > iv/20 {
				iv = monitorInterval
			}
		}
	}
	if iv <= 0 {
		iv = frameInterval
	}
	target := clampMonotonicTarget(tick, iv, lastTarget)
	info := platform.FrameInfo{Target: target, Interval: iv}
	if measureSignal {
		info.Signal = tick
	}
	return info, target
}

func clampMonotonicTarget(tick time.Time, interval time.Duration, lastTarget time.Time) time.Time {
	if interval <= 0 {
		interval = frameInterval
	}
	target := tick.Add(interval)
	if !lastTarget.IsZero() && target.Before(lastTarget) {
		return lastTarget
	}
	return target
}
