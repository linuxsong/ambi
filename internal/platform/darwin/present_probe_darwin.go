//go:build darwin && !ios && arm64 && ambi_metrics

package darwin

import (
	"bufio"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

// ADR-080 section 10 diagnostics of the measurement build (cmd/present-diag
// sets these):
//
//   - AMBI_PRESENT_PROBE=<file.csv> records, for every drawable an
//     AmbiMetalLayer acquires, the acquire start and end, the drawable's
//     present call and its presentedTime, taken through the probe's own
//     presented handler and clock conversion, next to the feedback ambi
//     delivered for the same frame. profile-summary -probe compares them.
//     The probe also holds a latency-critical activity so App Nap and timer
//     coalescing do not throttle an unattended run (the in-process
//     equivalent of launchd's ProcessType=Interactive).
//   - AMBI_PRESENT_SCREEN=builtin|main|external|<index> opens windows
//     centred on that screen instead of the focused one.
const (
	presentProbeEnv  = "AMBI_PRESENT_PROBE"
	presentScreenEnv = "AMBI_PRESENT_SCREEN"

	nsActivityUserInitiated   = 0x00FFFFFF
	nsActivityLatencyCritical = 0xFF00000000
)

// presentProbe is non-nil while AMBI_PRESENT_PROBE is set. It is written
// once on the main thread before any window exists.
var presentProbe *presentProbeState

type presentProbeRow struct {
	frameID           uint64
	acquireStart      time.Time
	acquireEnd        time.Time
	present           time.Time
	presentedRaw      float64
	presentedSeen     bool
	probePresented    time.Time
	readGap           time.Duration // between the Go clock reads around the media clock read
	feedbackSeen      bool
	feedbackPresented time.Time
	feedbackDiscarded bool
	drawable          uintptr
	presentSeen       bool
}

type presentProbeState struct {
	path   string
	origin time.Time
	block  objc.Block

	mu         sync.Mutex
	rows       []presentProbeRow
	byDrawable map[uintptr]int // latest row of a drawable
	byFrame    map[uint64]int

	swizzleOnce sync.Once
	presentIMP  uintptr // the drawable class's original -present; 0 if not hooked; guarded by mu

	screen   string
	activity objc.ID
}

func initPresentProbe() {
	if path := os.Getenv(presentProbeEnv); path != "" {
		presentProbe = newPresentProbe(path)
	}
}

func probeActive() bool { return presentProbe != nil }

func probeAcquireStart() time.Time {
	if presentProbe == nil {
		return time.Time{}
	}
	return time.Now()
}

func probeAcquired(frameID uint64, drawable objc.ID, start time.Time) {
	if presentProbe != nil && drawable != 0 {
		presentProbe.acquired(frameID, drawable, start, time.Now())
	}
}

func probeFeedback(fb platform.PresentationFeedback) {
	if presentProbe != nil {
		presentProbe.feedback(fb)
	}
}

func newPresentProbe(path string) *presentProbeState {
	p := &presentProbeState{
		path:       path,
		origin:     time.Now(),
		rows:       make([]presentProbeRow, 0, 4096),
		byDrawable: make(map[uintptr]int),
		byFrame:    make(map[uint64]int),
	}
	p.block = newGuardedBlock(func(_ objc.Block, drawable objc.ID) { p.presented(drawable) })
	withPool(func() {
		info := send(class("NSProcessInfo"), "processInfo")
		token := send(info, "beginActivityWithOptions:reason:",
			uint64(nsActivityUserInitiated|nsActivityLatencyCritical), nsString("ambi present-diag"))
		p.activity = send(token, "retain")
	})
	return p
}

// acquired runs on the render thread inside AmbiMetalLayer's nextDrawable.
func (p *presentProbeState) acquired(frameID uint64, drawable objc.ID, start, end time.Time) {
	p.swizzleOnce.Do(func() { p.hookPresent(drawable) })
	p.mu.Lock()
	i := len(p.rows)
	p.rows = append(p.rows, presentProbeRow{frameID: frameID, drawable: uintptr(drawable), acquireStart: start, acquireEnd: end})
	p.byDrawable[uintptr(drawable)] = i
	if frameID != 0 {
		p.byFrame[frameID] = i
	}
	p.mu.Unlock()
	msgAddPresentedHandler(drawable, selAddPresentedHandler, p.block)
}

// hookPresent replaces -present on the drawable's class so the probe sees
// when Metal presents it (presentDrawable: calls it once the command buffer
// is scheduled), then calls the original.
func (p *presentProbeState) hookPresent(drawable objc.ID) {
	lib, err := purego.Dlopen(pathObjC, purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return
	}
	var (
		objectGetClass          func(objc.ID) uintptr
		classGetInstanceMethod  func(uintptr, objc.SEL) uintptr
		methodGetImplementation func(uintptr) uintptr
		methodSetImplementation func(uintptr, uintptr) uintptr
	)
	purego.RegisterLibFunc(&objectGetClass, lib, "object_getClass")
	purego.RegisterLibFunc(&classGetInstanceMethod, lib, "class_getInstanceMethod")
	purego.RegisterLibFunc(&methodGetImplementation, lib, "method_getImplementation")
	purego.RegisterLibFunc(&methodSetImplementation, lib, "method_setImplementation")
	m := classGetInstanceMethod(objectGetClass(drawable), sel("present"))
	if m == 0 {
		return
	}
	// Read the original before installing the hook: another thread may call
	// -present as soon as it is installed.
	orig := methodGetImplementation(m)
	if orig == 0 {
		return
	}
	p.mu.Lock()
	p.presentIMP = orig
	p.mu.Unlock()
	methodSetImplementation(m, uintptr(objc.NewIMP(guardPresentSwizzle(func(self objc.ID, cmd objc.SEL) {
		p.presentCalled(self, time.Now())
		purego.SyscallN(orig, uintptr(self), uintptr(cmd))
	}))))
}

func (p *presentProbeState) presentCalled(drawable objc.ID, at time.Time) {
	p.mu.Lock()
	if i, ok := p.byDrawable[uintptr(drawable)]; ok && !p.rows[i].presentSeen {
		p.rows[i].present, p.rows[i].presentSeen = at, true
	}
	p.mu.Unlock()
}

// probeClockReads is how many back-to-back (Go clock, media clock) read
// pairs the probe takes per callback. It keeps the pair with the smallest
// gap: a thread preempted between the reads skews the conversion by up to
// half the gap.
const probeClockReads = 3

// readClocks returns a CACurrentMediaTime sample, the midpoint of the two
// Go clock readings around it and their gap, from the tightest of
// probeClockReads pairs.
func readClocks() (host time.Time, media float64, gap time.Duration) {
	gap = time.Duration(math.MaxInt64)
	for range probeClockReads {
		t1 := time.Now()
		var m float64
		if caCurrentMediaTime != nil {
			m = caCurrentMediaTime()
		}
		if d := time.Since(t1); d < gap {
			host, media, gap = t1.Add(d/2), m, d
		}
	}
	return host, media, gap
}

// presented runs on a Metal callback thread. It converts presentedTime with
// its own clock reads per callback, not ambi's anchored converter.
func (p *presentProbeState) presented(drawable objc.ID) {
	var raw float64
	if drawable != 0 && msgBoolSEL(drawable, selRespondsToSelector, selPresentedTime) {
		raw = msgF64(drawable, selPresentedTime)
	}
	host, media, gap := readClocks()
	at, ok := presentedTimestamp(host, media, raw)
	p.mu.Lock()
	if i, found := p.byDrawable[uintptr(drawable)]; found && !p.rows[i].presentedSeen {
		r := &p.rows[i]
		r.presentedSeen, r.presentedRaw, r.readGap = true, raw, gap
		if ok {
			r.probePresented = at
		}
	}
	p.mu.Unlock()
}

// feedback runs on the main thread with the feedback ambi dispatches.
func (p *presentProbeState) feedback(fb platform.PresentationFeedback) {
	p.mu.Lock()
	if i, ok := p.byFrame[fb.FrameID]; ok {
		r := &p.rows[i]
		r.feedbackSeen, r.feedbackPresented, r.feedbackDiscarded = true, fb.PresentedAt, fb.Discarded
	}
	p.mu.Unlock()
}

// write saves the rows when the event loop ends; drawables still in flight
// keep empty present and presented cells.
func (p *presentProbeState) write() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	f, err := os.Create(p.path)
	if err != nil {
		return err
	}
	b := bufio.NewWriter(f)
	b.WriteString("frame_id,acquire_start_us,acquire_end_us,present_us,presented_raw_s,probe_presented_us,probe_read_gap_ns,feedback_presented_us,feedback_discarded\n")
	us := func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return strconv.FormatFloat(float64(t.Sub(p.origin))/float64(time.Microsecond), 'f', 3, 64)
	}
	for _, r := range p.rows {
		raw, gap := "", ""
		if r.presentedSeen {
			raw = strconv.FormatFloat(r.presentedRaw, 'f', 9, 64)
			gap = strconv.FormatInt(int64(r.readGap), 10)
		}
		discarded := ""
		if r.feedbackSeen {
			discarded = "0"
			if r.feedbackDiscarded {
				discarded = "1"
			}
		}
		fmt.Fprintf(b, "%d,%s,%s,%s,%s,%s,%s,%s,%s\n", r.frameID, us(r.acquireStart), us(r.acquireEnd), us(r.present),
			raw, us(r.probePresented), gap, us(r.feedbackPresented), discarded)
	}
	err = b.Flush()
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	activity, hooked := "none", "0"
	if p.activity != 0 {
		activity = "latency-critical"
	}
	if p.presentIMP != 0 {
		hooked = "1"
	}
	info := "screen=" + p.screen + "\nactivity=" + activity + "\npresent_hooked=" + hooked + "\n"
	if werr := os.WriteFile(strings.TrimSuffix(p.path, ".csv")+".txt", []byte(info), 0o644); err == nil {
		err = werr
	}
	return err
}

func finishPresentProbe() {
	if p := presentProbe; p != nil {
		if err := p.write(); err != nil {
			fmt.Fprintf(os.Stderr, "darwin: %s: %v\n", presentProbeEnv, err)
		}
	}
}

// pinDiagnosticScreen centres a new window on the screen AMBI_PRESENT_SCREEN
// names. It records the outcome for the probe's sidecar file.
func pinDiagnosticScreen(nsWin objc.ID) {
	spec := os.Getenv(presentScreenEnv)
	if spec == "" {
		return
	}
	desc := "unpinned " + spec
	defer func() {
		if p := presentProbe; p != nil {
			p.mu.Lock()
			p.screen = desc
			p.mu.Unlock()
		}
		fmt.Fprintf(os.Stderr, "darwin: %s: %s\n", presentScreenEnv, desc)
	}()
	screen, builtin := diagnosticScreen(spec)
	if screen == 0 {
		return
	}
	vf := msgRect(screen, sel("visibleFrame"))
	fr := msgRect(nsWin, sel("frame"))
	origin := nsPoint{
		X: vf.Origin.X + math.Max(0, (vf.Size.W-fr.Size.W)/2),
		Y: vf.Origin.Y + math.Max(0, (vf.Size.H-fr.Size.H)/2),
	}
	msgSetFrame(nsWin, sel("setFrame:display:"), nsRect{Origin: origin, Size: fr.Size}, false)
	desc = fmt.Sprintf("%s builtin=%t max_fps=%d", goString(send(screen, "localizedName")), builtin,
		int64(send(screen, "maximumFramesPerSecond")))
	if send(nsWin, "screen") != screen {
		desc = "unpinned " + spec + " (window landed on another screen)"
	}
}

func diagnosticScreen(spec string) (objc.ID, bool) {
	var isBuiltin func(uint32) uint32
	if cg, err := purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", purego.RTLD_NOW|purego.RTLD_GLOBAL); err == nil {
		purego.RegisterLibFunc(&isBuiltin, cg, "CGDisplayIsBuiltin")
	}
	builtinScreen := func(s objc.ID) bool {
		if isBuiltin == nil {
			return false
		}
		num := send(send(s, "deviceDescription"), "objectForKey:", nsString("NSScreenNumber"))
		return num != 0 && isBuiltin(uint32(send(num, "unsignedIntValue"))) != 0
	}
	if spec == "main" {
		s := send(class("NSScreen"), "mainScreen")
		return s, s != 0 && builtinScreen(s)
	}
	screens := send(class("NSScreen"), "screens")
	n := int(send(screens, "count"))
	if i, err := strconv.Atoi(spec); err == nil {
		if i < 0 || i >= n {
			return 0, false
		}
		s := send(screens, "objectAtIndex:", uint64(i))
		return s, builtinScreen(s)
	}
	for i := range n {
		s := send(screens, "objectAtIndex:", uint64(i))
		if b := builtinScreen(s); (spec == "builtin") == b && (spec == "builtin" || spec == "external") {
			return s, b
		}
	}
	return 0, false
}
