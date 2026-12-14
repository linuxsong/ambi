//go:build darwin && !ios && arm64

package main

import (
	"bufio"
	"bytes"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/runlooptrace"
)

// AppKit runs on the main thread.
func init() { runtime.LockOSThread() }

type nsPoint struct{ X, Y float64 }
type nsSize struct{ Width, Height float64 }
type nsRect struct {
	Origin nsPoint
	Size   nsSize
}
type mtlClearColor struct{ Red, Green, Blue, Alpha float64 }

var (
	caCurrentMediaTime    func() float64
	msgF64                func(objc.ID, objc.SEL) float64
	mtlCreateSystemDevice func() objc.ID
	memcpy                func(dst unsafe.Pointer, src uintptr, n uintptr)
	// NSRunLoopCommonModes itself: a display link added for an equal
	// string made at run time never ticks, though a timer does (D3523).
	nsRunLoopCommonModes objc.ID

	selTimestamp = objc.RegisterName("timestamp")
	selPhase     = objc.RegisterName("phase")
	selMomentum  = objc.RegisterName("momentumPhase")
	selDeltaY    = objc.RegisterName("scrollingDeltaY")
	selSetPaused = objc.RegisterName("setPaused:")
)

// probe is touched on the main thread only.
var probe struct {
	mode     string
	coalesce bool // -coalesce
	work     time.Duration
	out      string
	fps      int64
	samples  []sample
	link     objc.ID
	paused   bool
	pending  bool // a scroll arrived since the last display link tick
	frames   int  // ticks that had a scroll to draw
	metal    *metalTarget
	drawErr  error // the first failed Metal frame
	done     bool
}

func main() {
	mode := flag.String("mode", "idle", "idle: record only; link: run a display link while scrolling, as ambi does; work: link plus -work busy time per frame; metal: work plus a Metal frame presented through a CAMetalLayer, as ambi presents")
	work := flag.Duration("work", time.Millisecond, "busy time per frame in work mode")
	duration := flag.Duration("duration", 0, `stop after this long; 0 stops at the end of stdin, where a "measure" line drops the samples so far`)
	out := flag.String("out", "", "directory for samples.csv and summary.txt")
	title := flag.String("title", "appkit-wait", "window title")
	width := flag.Float64("width", 480, "content width in points")
	height := flag.Float64("height", 360, "content height in points")
	summarizeOnly := flag.Bool("summarize", false, "summarize the samples.csv files named as arguments, labeled -mode, instead of opening a window")
	traceFile := flag.String("trace", "", "record the main run loop's activity, the sendEvent: and scrollWheel: calls and the display link ticks into this file (internal/runlooptrace)")
	summarizeTrace := flag.Bool("summarize-trace", false, "summarize the run-loop traces named as arguments over their measured window instead of opening a window")
	phases := flag.String("phases", "", "with -summarize-trace: a load's phases.txt whose measure and measure-end phases bound the window; without it the window starts at the trace's last mark")
	coalesce := flag.Bool("coalesce", true, "leave AppKit's event coalescing on; -coalesce=false turns it off at startup through NSEvent.mouseCoalescingEnabled (D3523)")
	flag.Parse()
	if *summarizeTrace {
		for _, path := range flag.Args() {
			if err := summarizeTraceFile(os.Stdout, path, *phases); err != nil {
				fmt.Fprintf(os.Stderr, "appkit-wait: %s: %v\n", path, err)
				os.Exit(1)
			}
		}
		return
	}
	if *summarizeOnly {
		var runs [][]sample
		for _, path := range flag.Args() {
			f, err := os.Open(path)
			if err != nil {
				fmt.Fprintln(os.Stderr, "appkit-wait:", err)
				os.Exit(1)
			}
			s, err := readSamples(f)
			f.Close()
			if err != nil {
				fmt.Fprintf(os.Stderr, "appkit-wait: %s: %v\n", path, err)
				os.Exit(1)
			}
			runs = append(runs, s)
		}
		summarize(os.Stdout, *mode, runs...)
		return
	}
	switch *mode {
	case "idle", "link":
		*work = 0
	case "work", "metal":
	default:
		fmt.Fprintf(os.Stderr, "appkit-wait: unknown -mode %q\n", *mode)
		os.Exit(2)
	}
	probe.mode, probe.coalesce, probe.work, probe.out = *mode, *coalesce, *work, *out
	if err := load(); err != nil {
		fmt.Fprintln(os.Stderr, "appkit-wait:", err)
		os.Exit(1)
	}
	controller, view, err := registerClasses()
	if err != nil {
		fmt.Fprintln(os.Stderr, "appkit-wait:", err)
		os.Exit(1)
	}

	pool := send(class("NSAutoreleasePool"), "new")
	app := send(class("NSApplication"), "sharedApplication")
	send(app, "setActivationPolicy:", int64(0)) // regular
	if !*coalesce {
		// After sharedApplication, which turns coalescing on.
		send(class("NSEvent"), "setMouseCoalescingEnabled:", false)
	}
	win := send(send(class("NSWindow"), "alloc"), "initWithContentRect:styleMask:backing:defer:",
		nsRect{Size: nsSize{Width: *width, Height: *height}}, uint64(1|2|4|8), uint64(2), false)
	send(win, "setTitle:", nsString(*title))
	send(win, "setReleasedWhenClosed:", false)
	v := send(send(view, "alloc"), "initWithFrame:", nsRect{Size: nsSize{Width: *width, Height: *height}})
	send(v, "setWantsLayer:", true)
	send(win, "setContentView:", v)
	send(win, "makeFirstResponder:", v)
	send(win, "center")
	send(app, "setDelegate:", controller)
	send(win, "setDelegate:", controller)
	if probe.mode == "metal" {
		if probe.metal, err = newMetalTarget(*width, *height, msgF64(win, objc.RegisterName("backingScaleFactor"))); err != nil {
			fmt.Fprintln(os.Stderr, "appkit-wait:", err)
			os.Exit(1)
		}
		probe.metal.mount(send(v, "layer"))
	}
	send(win, "makeKeyAndOrderFront:", objc.ID(0))
	send(app, "activateIgnoringOtherApps:", true)
	if *traceFile != "" {
		if err := runlooptrace.Start(*traceFile); err != nil {
			fmt.Fprintln(os.Stderr, "appkit-wait:", err)
			os.Exit(1)
		}
		if err := runlooptrace.InterceptSendEvent(app); err != nil {
			fmt.Fprintln(os.Stderr, "appkit-wait:", err)
			os.Exit(1)
		}
	}
	probe.fps = int64(send(send(class("NSScreen"), "mainScreen"), "maximumFramesPerSecond"))
	if probe.mode != "idle" {
		// The view's display link, paused until a scroll needs a frame, as
		// ambi's window does (internal/platform/darwin, setupFrames).
		if !objc.Send[bool](v, objc.RegisterName("respondsToSelector:"), objc.RegisterName("displayLinkWithTarget:selector:")) {
			fmt.Fprintln(os.Stderr, "appkit-wait: -mode", probe.mode, "needs NSView display links (macOS 14 or later)")
			os.Exit(1)
		}
		probe.link = send(send(v, "displayLinkWithTarget:selector:", controller, objc.RegisterName("tick:")), "retain")
		send(probe.link, "addToRunLoop:forMode:", send(class("NSRunLoop"), "mainRunLoop"), nsRunLoopCommonModes)
		probe.link.Send(selSetPaused, true)
		probe.paused = true
	}
	onMain := func(name string, wait bool) {
		controller.Send(objc.RegisterName("performSelectorOnMainThread:withObject:waitUntilDone:"),
			objc.RegisterName(name), objc.ID(0), wait)
	}
	if *duration > 0 {
		time.AfterFunc(*duration, func() { onMain("finish:", false) })
	} else {
		// A "measure" line drops what was recorded so far, which leaves a
		// driver's warm-up out as the loads leave theirs out; the end of
		// stdin stops the probe.
		go func() {
			sc := bufio.NewScanner(os.Stdin)
			for sc.Scan() {
				if sc.Text() == "measure" {
					onMain("reset:", true)
				}
			}
			onMain("finish:", false)
		}()
	}
	send(pool, "drain")
	send(app, "run")
}

func load() error {
	if _, err := purego.Dlopen("/System/Library/Frameworks/AppKit.framework/AppKit", purego.RTLD_NOW|purego.RTLD_GLOBAL); err != nil {
		return err
	}
	qc, err := purego.Dlopen("/System/Library/Frameworks/QuartzCore.framework/QuartzCore", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return err
	}
	purego.RegisterLibFunc(&caCurrentMediaTime, qc, "CACurrentMediaTime")
	lib, err := purego.Dlopen("/usr/lib/libobjc.A.dylib", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return err
	}
	msgSend, err := purego.Dlsym(lib, "objc_msgSend")
	if err != nil {
		return err
	}
	purego.RegisterFunc(&msgF64, msgSend)
	metal, err := purego.Dlopen("/System/Library/Frameworks/Metal.framework/Metal", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return err
	}
	purego.RegisterLibFunc(&mtlCreateSystemDevice, metal, "MTLCreateSystemDefaultDevice")
	libc, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return err
	}
	purego.RegisterLibFunc(&memcpy, libc, "memcpy")
	foundation, err := purego.Dlopen("/System/Library/Frameworks/Foundation.framework/Foundation", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return err
	}
	addr, err := purego.Dlsym(foundation, "NSRunLoopCommonModes")
	if err != nil {
		return err
	}
	// Copy the NSString pointer out through memcpy so that no uintptr
	// becomes an unsafe.Pointer on the Go side.
	memcpy(unsafe.Pointer(&nsRunLoopCommonModes), addr, unsafe.Sizeof(nsRunLoopCommonModes))
	if nsRunLoopCommonModes == 0 {
		return errors.New("NSRunLoopCommonModes is nil")
	}
	return nil
}

func registerClasses() (controller, view objc.ID, err error) {
	methods := []objc.MethodDef{
		{Cmd: objc.RegisterName("acceptsFirstResponder"), Fn: func(objc.ID, objc.SEL) bool { return true }},
		{Cmd: objc.RegisterName("scrollWheel:"), Fn: scrollWheel},
	}
	if probe.mode == "metal" {
		// A plain CALayer backs the view, with the CAMetalLayer as its
		// child, as in ambi's window (internal/platform/darwin, D1737).
		methods = append(methods, objc.MethodDef{Cmd: objc.RegisterName("makeBackingLayer"), Fn: func(objc.ID, objc.SEL) objc.ID {
			return send(class("CALayer"), "layer")
		}})
	}
	vc, err := objc.RegisterClass("AppKitWaitView", objc.GetClass("NSView"), nil, nil, methods)
	if err != nil {
		return 0, 0, err
	}
	cc, err := objc.RegisterClass("AppKitWaitController", objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{
		{Cmd: objc.RegisterName("applicationDidFinishLaunching:"), Fn: func(objc.ID, objc.SEL, objc.ID) {
			fmt.Println("ready")
		}},
		{Cmd: objc.RegisterName("windowWillClose:"), Fn: func(objc.ID, objc.SEL, objc.ID) { finish() }},
		{Cmd: objc.RegisterName("finish:"), Fn: func(objc.ID, objc.SEL, objc.ID) { finish() }},
		{Cmd: objc.RegisterName("reset:"), Fn: func(objc.ID, objc.SEL, objc.ID) {
			probe.samples, probe.frames = probe.samples[:0], 0
			if !probe.coalesce {
				// The first ApplicationActivated event turns coalescing back
				// on; nothing turns it off again, so report's read-back at
				// the end covers the whole measured window.
				send(class("NSEvent"), "setMouseCoalescingEnabled:", false)
			}
			runlooptrace.Add(runlooptrace.Mark, 0, 0)
		}},
		{Cmd: objc.RegisterName("tick:"), Fn: tick},
	})
	if err != nil {
		return 0, 0, err
	}
	return send(objc.ID(cc), "new"), objc.ID(vc), nil
}

// scrollWheel records the event's wait the way ambi's window does
// (eventTime in internal/platform/darwin): its age against
// CACurrentMediaTime on entry.
func scrollWheel(_ objc.ID, _ objc.SEL, event objc.ID) {
	at := caCurrentMediaTime()
	runlooptrace.Event(runlooptrace.Scroll, event)
	defer runlooptrace.Add(runlooptrace.Handled, 0, 0)
	probe.samples = append(probe.samples, sample{
		at:       at,
		event:    msgF64(event, selTimestamp),
		phase:    uint64(event.Send(selPhase)),
		momentum: uint64(event.Send(selMomentum)),
		dy:       msgF64(event, selDeltaY),
	})
	if probe.link == 0 {
		return
	}
	probe.pending = true
	if probe.paused {
		probe.paused = false
		probe.link.Send(selSetPaused, false)
	}
}

// tick draws a frame when a scroll arrived since the last one and pauses the
// link otherwise, as ambi pauses it after a frame with no new request.
func tick(objc.ID, objc.SEL, objc.ID) {
	runlooptrace.Add(runlooptrace.Tick, 0, 0)
	defer runlooptrace.Add(runlooptrace.TickEnd, 0, 0)
	if !probe.pending {
		probe.paused = true
		probe.link.Send(selSetPaused, true)
		return
	}
	probe.pending = false
	probe.frames++
	for start := time.Now(); time.Since(start) < probe.work; {
	}
	if probe.metal != nil {
		if err := probe.metal.draw(probe.frames); err != nil && probe.drawErr == nil {
			probe.drawErr = err
		}
	}
}

// metalTarget presents frames through a CAMetalLayer the way ambi's
// wgpu-native surface does on macOS: FIFO, the default three drawables,
// the frame's commands in one command buffer and the present in another.
type metalTarget struct {
	device, queue, layer objc.ID
	last                 objc.ID // the last present command buffer, retained
}

func newMetalTarget(width, height, scale float64) (*metalTarget, error) {
	device := mtlCreateSystemDevice()
	if device == 0 {
		return nil, errors.New("no Metal device")
	}
	m := &metalTarget{device: device, queue: send(device, "newCommandQueue")}
	m.layer = send(send(class("CAMetalLayer"), "layer"), "retain")
	send(m.layer, "setDevice:", device)
	send(m.layer, "setPixelFormat:", uint64(80)) // MTLPixelFormatBGRA8Unorm
	send(m.layer, "setFramebufferOnly:", true)
	send(m.layer, "setOpaque:", true)
	send(m.layer, "setContentsScale:", scale)
	send(m.layer, "setFrame:", nsRect{Size: nsSize{Width: width, Height: height}})
	send(m.layer, "setDrawableSize:", nsSize{Width: width * scale, Height: height * scale})
	return m, nil
}

// mount adds the layer under the view's other content, as ambi's window
// does.
func (m *metalTarget) mount(viewLayer objc.ID) {
	send(m.layer, "setContentsGravity:", nsString("topLeft"))
	send(m.layer, "setZPosition:", float64(-1))
	send(viewLayer, "insertSublayer:atIndex:", m.layer, uint32(0))
}

// draw clears the next drawable to a color that changes with n and
// presents it.
func (m *metalTarget) draw(n int) error {
	pool := send(class("NSAutoreleasePool"), "new")
	defer send(pool, "drain")
	drawable := send(m.layer, "nextDrawable")
	if drawable == 0 {
		return errors.New("nextDrawable returned nil")
	}
	pass := send(class("MTLRenderPassDescriptor"), "renderPassDescriptor")
	color := send(send(pass, "colorAttachments"), "objectAtIndexedSubscript:", uint64(0))
	send(color, "setTexture:", send(drawable, "texture"))
	send(color, "setLoadAction:", uint64(2))  // MTLLoadActionClear
	send(color, "setStoreAction:", uint64(1)) // MTLStoreActionStore
	send(color, "setClearColor:", mtlClearColor{Red: 0.1, Green: float64(n%60) / 60, Blue: 0.3, Alpha: 1})
	commands := send(m.queue, "commandBuffer")
	send(send(commands, "renderCommandEncoderWithDescriptor:", pass), "endEncoding")
	send(commands, "commit")
	present := send(m.queue, "commandBuffer")
	send(present, "presentDrawable:", drawable)
	send(present, "commit")
	if m.last != 0 {
		send(m.last, "release")
	}
	m.last = send(present, "retain")
	return nil
}

func finish() {
	if probe.done {
		return
	}
	probe.done = true
	if err := runlooptrace.Stop(); err != nil {
		fmt.Fprintln(os.Stderr, "appkit-wait:", err)
		os.Exit(1)
	}
	if err := report(); err != nil {
		fmt.Fprintln(os.Stderr, "appkit-wait:", err)
		os.Exit(1)
	}
	if noFrames() {
		os.Exit(1)
	}
	os.Exit(0)
}

// noFrames reports a run whose display link never drew a scroll: its
// figures are those of idle mode, not of the mode asked for.
func noFrames() bool {
	return probe.mode != "idle" && len(probe.samples) > 0 && probe.frames == 0
}

// report writes the summary to stdout and, with -out, the summary and the
// samples to files.
func report() error {
	var b bytes.Buffer
	coalescing := objc.Send[bool](class("NSEvent"), objc.RegisterName("isMouseCoalescingEnabled"))
	fmt.Fprintf(&b, "appkit-wait: screen maximumFramesPerSecond=%d frames=%d work=%v coalescing=%v\n", probe.fps, probe.frames, probe.work, coalescing)
	if noFrames() {
		fmt.Fprintf(&b, "appkit-wait: the display link drew no frame for %d scroll events; the -mode %s figures are invalid\n", len(probe.samples), probe.mode)
	}
	if probe.drawErr != nil {
		fmt.Fprintf(&b, "appkit-wait: Metal frame failed: %v\n", probe.drawErr)
	}
	summarize(&b, probe.mode, probe.samples)
	if _, err := os.Stdout.Write(b.Bytes()); err != nil {
		return err
	}
	if probe.out == "" {
		return nil
	}
	if err := os.MkdirAll(probe.out, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(probe.out, "summary.txt"), b.Bytes(), 0o644); err != nil {
		return err
	}
	var c bytes.Buffer
	writeSamples(&c, probe.samples)
	return os.WriteFile(filepath.Join(probe.out, "samples.csv"), c.Bytes(), 0o644)
}

func send(id objc.ID, name string, args ...any) objc.ID {
	return id.Send(objc.RegisterName(name), args...)
}

func class(name string) objc.ID { return objc.ID(objc.GetClass(name)) }

// nsString returns an autoreleased NSString.
func nsString(s string) objc.ID {
	return send(class("NSString"), "stringWithUTF8String:", s+"\x00")
}
