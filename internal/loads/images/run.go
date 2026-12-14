package images

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/linuxsong/ambi/ui"
)

// Options configures a real-window run of one of the ADR-045 image loads.
type Options struct {
	Seed       uint64
	Duration   time.Duration // measured time; zero runs until the window closes
	Hot        bool
	Predecoded bool   // use ui.ImageData for the hot-list control
	Pair       string // empty for a list-only run, "png" or "tiff" for the large-image phase
	Fixtures   string // the directory created by WriteLargeFixtures
	OnIdle     func() // called on the UI thread when the idle phase starts; may be nil
}

// Run opens the load's windows. Its return value stops the replay and
// reports the observed operations and any phase failure; call it from App.OnQuit.
func Run(app *ui.App, opts Options) (func() (string, error), error) {
	count := coldImages
	if opts.Hot || opts.Pair != "" {
		count = hotImages
	}
	list, err := newImageList(opts.Seed, count, opts.Predecoded)
	if err != nil {
		return nil, err
	}
	return run(app, opts, list, 30*time.Second)
}

func run(app *ui.App, opts Options, list *imageList, warmupTimeout time.Duration) (func() (string, error), error) {
	d := &driver{app: app, opts: opts, list: list, stop: make(chan struct{}), current: "setup"}
	var largeWindow *ui.Window
	if opts.Pair != "" {
		pair, err := newLargePair(opts)
		if err != nil {
			return nil, err
		}
		d.pair = pair
		pair.fail = d.fail
		largeWindow = app.OpenWindow(ui.WindowOptions{Title: "Ambi load: large images", Width: 600, Height: 420, FixedSize: true}, pair)
		pair.window = largeWindow.ID()
	}
	d.list.start = d.start
	d.list.fail = d.fail
	window := app.OpenWindow(ui.WindowOptions{Title: "Ambi load: image list", Width: width, Height: height, FixedSize: true}, d.list)
	d.window = window.ID()
	if opts.Hot || d.pair != nil {
		// Bound even the wait for the first scroll callback. Duration only
		// covers measurement and may be zero for interactive runs.
		d.wait("warmup", warmupTimeout)
	}
	if largeWindow != nil {
		// Keep both windows visible even if the platform centers them.
		// Otherwise the larger list can fully occlude the texture upload.
		largeWindow.Activate()
	}
	return d.finish, nil
}

type driver struct {
	app     *ui.App
	opts    Options
	list    *imageList
	pair    *largePair
	window  string
	stop    chan struct{}
	timer   *time.Timer
	current string
	err     error
	active  bool // UI thread owns this flag
	before  phaseCounts
	after   phaseCounts
	missed  atomic.Uint64
}

type phaseCounts struct {
	reads, loads, failures, pairReads uint64
}

func (d *driver) counts() phaseCounts {
	v := d.list
	counts := phaseCounts{reads: v.corpus.files.opens.Load(), loads: v.loads, failures: v.failures}
	if d.pair != nil {
		counts.pairReads = d.pair.files.opens.Load()
	}
	return counts
}

func (d *driver) phase(name string) {
	if d.timer != nil {
		d.timer.Stop()
		d.timer = nil
	}
	d.current = name
	fmt.Printf("images: phase=%s at=%s list_window=%s\n", name, time.Now().Format(time.RFC3339Nano), d.window)
}

func (d *driver) wait(phase string, timeout time.Duration) {
	d.phase(phase)
	d.schedule(timeout, func() { d.fail(context.DeadlineExceeded) })
}

func (d *driver) schedule(delay time.Duration, next func()) {
	phase := d.current
	d.timer = time.AfterFunc(delay, func() {
		d.app.Post(func() {
			// Stopping a timer cannot retract a callback already posted.
			if d.current == phase {
				next()
			}
		})
	})
}

func (d *driver) fail(err error) {
	if d.err == nil {
		d.err = fmt.Errorf("images: phase=%s: %w", d.current, err)
		d.stopReplay()
		// An image callback can run during a frame while the application
		// is iterating windows. Defer closing them until that pass ends.
		d.app.Post(d.app.Quit)
	}
}

func (d *driver) start(cx *ui.Cx) {
	handle := cx.Handle()
	if d.opts.Hot || d.pair != nil {
		d.list.beginWarmup(cx, func() { d.warmed(handle) })
		return
	}
	d.begin(handle)
}

func (d *driver) warmed(handle *ui.Handle) {
	if d.pair == nil {
		d.begin(handle)
		return
	}
	// Let both initial jobs finish under concurrency before churning
	// the two slots, and verify the two formats reached the frame.
	d.samplePair("large-pair-initial", func() { d.begin(handle) })
}

func (d *driver) begin(handle *ui.Handle) {
	d.before = d.counts()
	d.phase("measure")
	d.active = true
	go d.feed(handle)
	if d.opts.Duration > 0 {
		d.schedule(d.opts.Duration, d.end)
	}
}

func (d *driver) feed(handle *ui.Handle) {
	ticker := time.NewTicker(stepInterval)
	defer ticker.Stop()
	var pending atomic.Bool
	for {
		select {
		case <-d.stop:
			return
		case when := <-ticker.C:
			// A blocked UI gets one pending operation, with its original
			// timestamp. Report pacing misses rather than queue a burst.
			if pending.Swap(true) {
				d.missed.Add(1)
				continue
			}
			handle.Update(func(cx *ui.Cx) {
				defer pending.Store(false)
				if !d.active {
					return
				}
				d.list.step(cx, when)
				if d.pair != nil {
					d.pair.handle.Update(func(*ui.Cx) {
						if d.active {
							d.pair.replace()
						}
					})
				}
			})
		}
	}
}

func (d *driver) end() {
	d.stopDrive()
	if d.pair != nil {
		d.samplePair("large-pair-final", d.drain)
	} else {
		d.drain()
	}
}

func (d *driver) samplePair(phase string, ready func()) {
	d.wait(phase, 15*time.Second)
	d.pair.ready = ready
	d.pair.handle.Update(func(*ui.Cx) {
		if d.current == phase {
			d.pair.replace()
		}
	})
}

func (d *driver) stopDrive() {
	d.active = false
	close(d.stop)
	d.after = d.counts()
	d.phase("measure-end")
}

func (d *driver) drain() {
	// Give the final thumbnail requests a bounded drain interval. Late
	// completions in the subsequent idle observation still count as frames.
	d.phase("drain")
	d.schedule(2*time.Second, d.idle)
}

func (d *driver) idle() {
	d.phase("idle")
	if d.opts.OnIdle != nil {
		d.opts.OnIdle()
	}
	d.schedule(10*time.Second, d.app.Quit)
}

func (d *driver) stopReplay() {
	if d.current == "warmup" || d.current == "large-pair-initial" {
		// Measurement never started. Preserve warmup reads without
		// attributing any of them to the measured interval.
		d.before = d.counts()
		d.after = d.before
	}
	if d.active {
		d.stopDrive()
	} else if d.timer != nil {
		d.timer.Stop()
		d.timer = nil
	}
	d.current = ""
	d.list.start, d.list.warm = nil, nil
	if d.pair != nil {
		d.pair.ready = nil
	}
}

func (d *driver) finish() (string, error) {
	d.stopReplay()
	v := d.list
	result := fmt.Sprintf("images: seed=%d, warmup reads=%d, measured reads=%d, measured load callbacks=%d, measured errors=%d, scroll requests=%d, missed ticks=%d\n"+
		"images: scroll input to commit %s",
		d.opts.Seed, d.before.reads, d.after.reads-d.before.reads, d.after.loads-d.before.loads,
		d.after.failures-d.before.failures, v.requests, d.missed.Load(), v.latencies.summary())
	if p := d.pair; p != nil {
		result += fmt.Sprintf("\nimages: large_window=%s format=%s measured reads=%d generation=%d load callbacks=%d errors=%d stale callbacks=%d",
			p.window, d.opts.Pair, d.after.pairReads-d.before.pairReads, p.version, p.loads, p.failures, p.stale)
	}
	return result, d.err
}

type largePair struct {
	files  *countedFS
	names  [2]string
	handle *ui.Handle
	window string

	version  uint64
	loaded   [2]bool
	ready    func()
	fail     func(error)
	loads    uint64
	failures uint64
	stale    uint64
}

func newLargePair(opts Options) (*largePair, error) {
	name := largePNG
	if opts.Pair == "tiff" {
		name = largeTIFF
	}
	p := &largePair{files: &countedFS{FS: os.DirFS(opts.Fixtures)}, names: [2]string{largeJPEG, name}}
	for _, name := range p.names {
		info, err := p.files.Stat(name)
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > inputLimit {
			return nil, fmt.Errorf("images: invalid fixture %s (%d bytes)", name, info.Size())
		}
	}
	return p, nil
}

func (p *largePair) replace() {
	p.version++
	p.loaded = [2]bool{}
}

func (p *largePair) Render(cx *ui.Cx) ui.Element {
	if p.handle == nil {
		p.handle = cx.Handle()
	}
	box := ui.Div().Row().Gap(8).Padding(10)
	version := p.version
	if version == 0 {
		return box
	}
	for i := range p.names {
		name := p.names[(int(version%2)+i)%2]
		source := ui.ImageResource(p.files, name).WithVersion(strconv.FormatUint(version, 10))
		box.Child(ui.ImageFromSource(source).ID("picture" + strconv.Itoa(i)).
			Width(280).Height(380).Fit(ui.FitContain).Label(name).
			Placeholder(ui.Div().Grow(1).Background(ui.RGB(0x263349))).
			OnLoad(func(_ *ui.Cx, load ui.ImageLoad) { p.loadedFrame(i, name, version, load) }).
			OnError(func(_ *ui.Cx, err error) {
				p.failures++
				p.fail(fmt.Errorf("large fixture %s: %w", name, err))
			}))
	}
	return box
}

func (p *largePair) loadedFrame(slot int, name string, version uint64, load ui.ImageLoad) {
	p.loads++
	if version != p.version {
		p.stale++
		return
	}
	wantWidth := 8000
	if name == largeJPEG {
		wantWidth = 6000
	}
	if load.PixelWidth != wantWidth || load.PixelHeight != 4000 {
		p.failures++
		p.fail(fmt.Errorf("%s decoded to %dx%d", name, load.PixelWidth, load.PixelHeight))
		return
	}
	p.loaded[slot] = true
	if p.loaded[0] && p.loaded[1] && p.ready != nil {
		done := p.ready
		p.ready = nil
		done()
	}
}
