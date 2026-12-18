package images

import (
	"fmt"
	"image/png"
	"math"
	"strconv"
	"time"

	"github.com/linuxsong/ambi/ui"
)

const (
	width          = 800
	height         = 600
	rows           = 1000
	rowHeight      = 72
	stepInterval   = 100 * time.Millisecond
	scrollDistance = 2 * rowHeight
)

var rowKeys = func() [rows]string {
	var keys [rows]string
	for i := range keys {
		keys[i] = strconv.Itoa(i)
	}
	return keys
}()

type rowModel struct{}

func (rowModel) Len() int         { return rows }
func (rowModel) Key(i int) string { return rowKeys[i] }
func (rowModel) Item(i int) int   { return i }

type imageList struct {
	corpus *corpus
	pixels []*ui.ImageData // hot-list control, with the same images predecoded

	start    func(*ui.Cx)
	fail     func(error)
	warm     func()
	warmSeen [hotImages]bool
	warmFrom float32
	viewport float32
	maxY     float32
	y        float32
	dir      float32

	loads     uint64 // successful terminal callbacks, including cache hits
	failures  uint64
	latencies latencyStats
	sent      time.Time
	targetY   float32
	requests  uint64
}

func newImageList(seed uint64, count int, predecoded bool) (*imageList, error) {
	c, err := newCorpus(seed, count)
	if err != nil {
		return nil, err
	}
	v := &imageList{corpus: c}
	if predecoded {
		v.pixels = make([]*ui.ImageData, len(c.names))
		for i, name := range c.names {
			file, err := c.files.Open(name)
			if err != nil {
				return nil, err
			}
			img, err := png.Decode(file)
			file.Close()
			if err != nil {
				return nil, fmt.Errorf("predecode %s: %w", name, err)
			}
			v.pixels[i] = ui.NewImage(img)
		}
	}
	return v, nil
}

func (v *imageList) Render(*ui.Cx) ui.Element {
	return ui.List("images", rowModel{}, v.row).RowHeight(rowHeight).Grow(1).
		ScrollbarVisibility(ui.ScrollbarVisibilityHidden).OnScroll(v.scrolled)
}

func (v *imageList) row(_ *ui.Cx, index, _ int) ui.Element {
	i := index % len(v.corpus.names)
	name := v.corpus.names[i]
	var picture *ui.ImageElement
	if v.pixels != nil {
		picture = ui.Image(v.pixels[i])
	} else {
		picture = ui.ImageFromSource(ui.ImageResource(v.corpus.files, name)).
			Placeholder(ui.Div().Grow(1).Background(ui.RGB(0x263349))).
			OnLoad(func(cx *ui.Cx, _ ui.ImageLoad) {
				v.loads++
				if v.warm != nil {
					v.warmSeen[i] = true
					v.warmStep(cx)
				}
			}).
			OnError(func(_ *ui.Cx, err error) {
				v.failures++
				v.fail(fmt.Errorf("image list: %s: %w", name, err))
			})
	}
	return ui.Div().Row().AlignItems(ui.Center).Gap(12).
		Child(picture.ID("image").Width(64).Height(64).Fit(ui.FitContain).Label(name)).
		Child(ui.Text(name))
}

func (v *imageList) scrolled(cx *ui.Cx, info ui.ScrollInfo) {
	v.maxY, v.y, v.viewport = info.MaxY, info.Y, info.ViewportHeight
	if v.start != nil {
		start := v.start
		v.start = nil
		start(cx)
		return
	}
	if v.warm != nil {
		v.warmStep(cx)
		return
	}
	if !v.sent.IsZero() && v.y == v.targetY {
		v.latencies.add(time.Since(v.sent))
		v.sent = time.Time{}
	}
}

func (v *imageList) beginWarmup(cx *ui.Cx, done func()) {
	v.warm, v.dir, v.warmFrom = done, 1, -1
	v.warmStep(cx)
}

// Sweep overlapping viewports. Wait for the visible sources at each step
// so a fast headless sweep cannot cancel every decode before it completes.
func (v *imageList) warmStep(cx *ui.Cx) {
	if v.dir < 0 {
		if v.y == 0 {
			done := v.warm
			v.warm = nil
			v.dir = 1
			done()
		}
		return
	}
	if v.y == v.warmFrom {
		return
	}
	if v.pixels == nil {
		end := min(rows, int(math.Ceil(float64((v.y+v.viewport)/rowHeight))))
		for row := int(v.y / rowHeight); row < end; row++ {
			if !v.warmSeen[row%len(v.corpus.names)] {
				return
			}
		}
	}
	v.warmFrom = v.y
	if v.y >= v.maxY {
		v.dir = -1
		cx.ScrollTo("images", 0, ui.ScrollOptions{})
	} else {
		cx.ScrollTo("images", v.y+4*rowHeight, ui.ScrollOptions{})
	}
}

func (v *imageList) step(cx *ui.Cx, sent time.Time) {
	if v.y <= 0 {
		if v.requests != 0 && len(v.corpus.names) == coldImages {
			fmt.Printf("images: phase=cycle-start at=%s request=%d\n", sent.Format(time.RFC3339Nano), v.requests)
		}
		v.dir = 1
	} else if v.y >= v.maxY {
		v.dir = -1
	}
	v.targetY = max(0, min(v.maxY, v.y+v.dir*scrollDistance))
	v.sent = sent
	v.requests++
	cx.ScrollTo("images", v.targetY, ui.ScrollOptions{})
}

// latencyStats uses an exact maximum and 0.1 ms buckets for quantiles. Values
// beyond 100 ms share one bucket, bounding memory for an untimed run.
type latencyStats struct {
	bins  [1001]uint64
	count uint64
	max   time.Duration
}

func (s *latencyStats) add(d time.Duration) {
	index := min(len(s.bins)-1, int(d/(100*time.Microsecond)))
	s.bins[index]++
	s.count++
	s.max = max(s.max, d)
}

func (s *latencyStats) percentile(p uint64) string {
	if s.count == 0 {
		return "-"
	}
	rank := (s.count*p + 99) / 100
	for i, n := range &s.bins {
		if rank <= n {
			if i == len(s.bins)-1 {
				return ">=100ms"
			}
			return (time.Duration(i) * 100 * time.Microsecond).String()
		}
		rank -= n
	}
	panic("image load: invalid latency rank")
}

func (s *latencyStats) summary() string {
	return fmt.Sprintf("count=%d p50=%s p95=%s p99=%s max=%s", s.count,
		s.percentile(50), s.percentile(95), s.percentile(99), s.max.Round(time.Microsecond))
}
