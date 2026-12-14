package ui

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"
)

// topology is the topology-graph load of the zoomable-viewport draft
// (appendix A table 2): 120 service nodes of 240×104 in 8 layers and 170
// edges (a fifth dashed) with arrowheads and three-line labels, about
// 4970×9320 logical pixels. testdata/topology.json holds fixed
// coordinates, so the benchmarks need no layout engine: the layout
// ambi-diagram 4d54a8f computed (elk-go) for the graph its probe
// generates. Routes are cubic: start, then control, control, end triples.
type topology struct {
	Width, Height float32
	IDs           []string
	Nodes         [][4]float32
	Edges         []topoEdge
}

type topoEdge struct {
	From, To int
	Route    []float32
	Dashed   bool
	Label    [4]float32
	Text     []string
}

func newTopology(tb testing.TB) *topology {
	b, err := os.ReadFile(filepath.Join("testdata", "topology.json"))
	if err != nil {
		tb.Fatal(err)
	}
	g := &topology{}
	if err := json.Unmarshal(b, g); err != nil {
		tb.Fatal(err)
	}
	return g
}

// topoView is a clipping viewport onto the graph. The graph is a separate
// view, so panning re-renders only the viewport, as in ambi-diagram.
type topoView struct {
	g       *topology
	x, y    float32 // viewport position in the (zoomed) graph
	zoom    float32 // lengths are multiplied by it, text is left out when it is not 1
	mapped  bool    // zoom with a ContentTransform instead, keeping the text
	active  int     // node whose edges are highlighted, -1 for none
	alpha   float32 // of the normal edge color
	content topoContent
}

type topoContent struct{ v *topoView }

func newTopoView(g *topology) *topoView {
	v := &topoView{g: g, zoom: 1, active: -1, alpha: 0.6}
	v.content.v = v
	return v
}

func (v *topoView) Render(cx *Cx) Element {
	if v.mapped {
		return Div().WidthFull().HeightFull().OverflowHidden().
			ContentTransform(Transform{Scale: v.zoom, X: -v.x, Y: -v.y}).Child(
			Div().Absolute().Left(0).Top(0).Width(v.g.Width).Height(v.g.Height).Child(Embed(&v.content)))
	}
	return Div().WidthFull().HeightFull().OverflowHidden().Child(
		Div().Absolute().Left(-v.x).Top(-v.y).Width(v.g.Width * v.zoom).Height(v.g.Height * v.zoom).
			Child(Embed(&v.content)))
}

// scale is the zoom the content applies itself.
func (v *topoView) scale() float32 {
	if v.mapped {
		return 1
	}
	return v.zoom
}

// state is 1 for edges of the active node, -1 for the others while a node
// is active, else 0.
func (v *topoView) state(e *topoEdge) int {
	switch {
	case v.active < 0:
		return 0
	case e.From == v.active || e.To == v.active:
		return 1
	}
	return -1
}

func (c *topoContent) Render(cx *Cx) Element {
	v, g, k := c.v, c.v.g, c.v.scale()
	text := k == 1
	root := Div().Width(g.Width * k).Height(g.Height * k)
	root.Child(Canvas(func(p *Painter) {
		// Like ambi-diagram: dimmed edges first, highlighted ones last.
		for _, pass := range [3]int{-1, 0, 1} {
			for i := range g.Edges {
				if e := &g.Edges[i]; v.state(e) == pass {
					v.paintEdge(p, e, pass)
				}
			}
		}
	}).Absolute().Left(0).Top(0).Width(g.Width * k).Height(g.Height * k))
	if text {
		labels := Div().Absolute().Left(0).Top(0).Width(g.Width).Height(g.Height)
		for i := range g.Edges {
			e := &g.Edges[i]
			color := RGB(0x6b7280)
			if v.state(e) < 0 {
				color = color.WithAlpha(0.3)
			}
			l := e.Label
			box := Div().Absolute().Left(l[0]).Top(l[1]).Width(l[2]).Height(l[3]).
				Column().Gap(4).Padding(4).Background(White).Radius(4)
			for _, s := range e.Text {
				box.Child(Text(s).FontSize(11).LineHeight(14.0 / 11).TextColor(color).Height(14).MaxLines(1))
			}
			labels.Child(box)
		}
		root.Child(labels)
	}
	nodes := Div().Absolute().Left(0).Top(0).Width(g.Width * k).Height(g.Height * k)
	for i, r := range g.Nodes {
		card := Div().ID(g.IDs[i]).Absolute().Left(r[0]*k).Top(r[1]*k).Width(r[2]*k).Height(r[3]*k).
			Padding(10*k).Background(White).Border(k, RGB(0xd1d5db)).Radius(6 * k)
		if i == v.active {
			card.BorderColor(RGB(0x2563eb))
		}
		if text {
			card.Child(Text(g.IDs[i]).Truncate())
		}
		nodes.Child(card)
	}
	return root.Child(nodes)
}

// paintEdge strokes an edge, stopping at the base of the arrowhead it
// fills at the end, as ambi-diagram does.
func (v *topoView) paintEdge(p *Painter, e *topoEdge, state int) {
	const arrow = 8
	k := v.scale()
	color, width := RGB(0x6b7280).WithAlpha(v.alpha), float32(1.2)
	switch state {
	case 1:
		color, width = RGB(0x2563eb), 2
	case -1:
		color = RGB(0x6b7280).WithAlpha(0.15)
	}
	r, n := e.Route, len(e.Route)
	ex, ey := r[n-2], r[n-1]
	dx, dy := ex-r[n-4], ey-r[n-3]
	l := float32(math.Hypot(float64(dx), float64(dy)))
	if l < 0.01 {
		dx, dy, l = 1, 0, 1
	}
	dx, dy = dx/l, dy/l
	path := NewPath().MoveTo(r[0]*k, r[1]*k)
	for i := 2; i+5 < n; i += 6 {
		x2, y2, x3, y3 := r[i+2], r[i+3], r[i+4], r[i+5]
		if i+6 == n {
			x2, y2, x3, y3 = x2-dx*arrow, y2-dy*arrow, x3-dx*arrow, y3-dy*arrow
		}
		path.CubicTo(r[i]*k, r[i+1]*k, x2*k, y2*k, x3*k, y3*k)
	}
	s := Stroke{Width: width * k, Join: JoinRound}
	if e.Dashed {
		s.Dash = []float32{5 * k, 4 * k}
	}
	p.StrokePath(path, s, color)
	bx, by := ex-dx*arrow, ey-dy*arrow
	nx, ny := -dy*arrow/2, dx*arrow/2
	p.FillPath(NewPath().MoveTo(ex*k, ey*k).LineTo((bx+nx)*k, (by+ny)*k).LineTo((bx-nx)*k, (by-ny)*k).Close(), color)
}

// benchTopology runs one frame per iteration on a 1600×1000 window at
// scale 2 with the viewport in the middle of the graph; step changes the
// view before each frame and returns the view to re-render (the viewport,
// or the content when the graph changes). It reports path rasterizations
// per frame.
func benchTopology(b *testing.B, step func(v *topoView, i int) View) {
	v := newTopoView(newTopology(b))
	v.x, v.y = topoCenter(v)
	h := NewHeadless(v, HeadlessOptions{Width: 1600, Height: 1000, Scale: 2})
	defer h.Close()
	if errs := h.Errors(); len(errs) > 0 {
		b.Fatal(errs)
	}
	r0 := rasters(h)
	b.ReportAllocs()
	i := 0
	for b.Loop() {
		h.do(func() {
			h.w.invalidate(step(v, i))
			h.w.produceFrame(true)
		})
		i++
	}
	b.ReportMetric(float64(rasters(h)-r0)/float64(b.N), "rasters/op")
}

// topoCenter is the middle-of-graph viewport position.
func topoCenter(v *topoView) (float32, float32) { return v.g.Width/2 - 800, v.g.Height/2 - 500 }

// BenchmarkTopologyRebuild re-renders the graph with the same data.
func BenchmarkTopologyRebuild(b *testing.B) {
	benchTopology(b, func(v *topoView, i int) View { return &v.content })
}

// BenchmarkTopologyPan drags the viewport 7×3 logical pixels per frame
// along a circle of radius 1200 in the middle of the graph, so the edges
// the viewport cuts change every frame.
func BenchmarkTopologyPan(b *testing.B) {
	benchTopology(b, func(v *topoView, i int) View {
		cx, cy := topoCenter(v)
		a := float64(i) * math.Hypot(7, 3) / 1200
		v.x = cx + float32(math.Round(1200*(math.Cos(a)-1)))
		v.y = cy + float32(math.Round(1200*math.Sin(a)))
		return v
	})
}

// BenchmarkTopologyPanPixel drags the viewport one physical pixel per
// frame.
func BenchmarkTopologyPanPixel(b *testing.B) {
	benchTopology(b, func(v *topoView, i int) View {
		cx, cy := topoCenter(v)
		v.x, v.y = cx+float32(i%4000)*0.5, cy
		return v
	})
}

// BenchmarkTopologyPanEmpty pans in the empty top left corner: no edge is
// in the viewport.
func BenchmarkTopologyPanEmpty(b *testing.B) {
	benchTopology(b, func(v *topoView, i int) View {
		v.x, v.y = float32(i%40+5), float32(i%40+5)
		return v
	})
}

// topoActive are nodes in the middle viewport.
var topoActive = []int{24, 48, 74, 28} // s3_3, s4_3, s4_29, s3_7

// BenchmarkTopologyActivate highlights the edges of four nodes in the
// viewport in turn, dimming the others.
func BenchmarkTopologyActivate(b *testing.B) {
	benchTopology(b, func(v *topoView, i int) View {
		v.active = topoActive[i%len(topoActive)]
		return &v.content
	})
}

// BenchmarkTopologyRecolor changes the color of every edge each frame, as
// a fade does.
func BenchmarkTopologyRecolor(b *testing.B) {
	benchTopology(b, func(v *topoView, i int) View {
		v.alpha = 0.3 + float32(i%2000)/4000
		return &v.content
	})
}

// BenchmarkTopologyZoom scales the graph, edges and node boxes without
// text, around the viewport center to a new factor between 0.75 and 1.25
// every frame (appendix A table 1, "edges and node boxes").
func BenchmarkTopologyZoom(b *testing.B) {
	benchTopology(b, func(v *topoView, i int) View {
		cx, cy := topoCenter(v)
		_, f := math.Modf(float64(i+1) * 0.6180339887)
		k := float32(0.75 + 0.5*f)
		v.x, v.y = (cx+800)*k-800, (cy+500)*k-500
		v.zoom = k
		return &v.content
	})
}

// BenchmarkTopologyZoomMapped is BenchmarkTopologyZoom with a
// ContentTransform on the viewport (draft 4.3.2): the graph keeps its text
// and is neither rebuilt nor laid out again.
func BenchmarkTopologyZoomMapped(b *testing.B) {
	benchTopology(b, func(v *topoView, i int) View {
		cx, cy := topoCenter(v)
		_, f := math.Modf(float64(i+1) * 0.6180339887)
		k := float32(0.75 + 0.5*f)
		v.mapped, v.zoom = true, k
		v.x, v.y = (cx+800)*k-800, (cy+500)*k-500
		return v
	})
}

// BenchmarkTopologyZoomMappedOut is BenchmarkTopologyZoomMapped zoomed
// out to between 0.15 and 0.35, the whole graph's width, where most edges
// are in the viewport (the text is still drawn as glyphs).
func BenchmarkTopologyZoomMappedOut(b *testing.B) {
	benchTopology(b, func(v *topoView, i int) View {
		_, f := math.Modf(float64(i+1) * 0.6180339887)
		k := float32(0.15 + 0.2*f)
		v.mapped, v.zoom = true, k
		v.x, v.y = (v.g.Width*k-1600)/2, (v.g.Height*k-1000)/2
		return v
	})
}

// TestTopologyActiveNodesVisible keeps BenchmarkTopologyActivate's nodes
// in the middle viewport.
func TestTopologyActiveNodesVisible(t *testing.T) {
	g := newTopology(t)
	v := newTopoView(g)
	cx, cy := topoCenter(v)
	for _, n := range topoActive {
		r := g.Nodes[n]
		if r[0]+r[2] < cx || r[0] > cx+1600 || r[1]+r[3] < cy || r[1] > cy+1000 {
			t.Errorf("node %s at %v outside the viewport at (%v, %v)", g.IDs[n], r, cx, cy)
		}
	}
	if len(g.Nodes) != 120 || len(g.Edges) != 170 {
		t.Errorf("%d nodes, %d edges", len(g.Nodes), len(g.Edges))
	}
	for _, e := range g.Edges {
		if len(e.Route) < 8 || (len(e.Route)-2)%6 != 0 {
			t.Fatalf("route of %d coordinates is not cubic", len(e.Route))
		}
	}
}

// TestTopologyColorFramesDoNotRasterize asserts the stage 3 gate on the
// benchmark scene: once each highlighted edge width was shown, activating
// nodes and fading every edge rasterize no tile (D158).
func TestTopologyColorFramesDoNotRasterize(t *testing.T) {
	v := newTopoView(newTopology(t))
	v.x, v.y = topoCenter(v)
	h := NewHeadless(v, HeadlessOptions{Width: 1600, Height: 1000, Scale: 2})
	defer h.Close()
	frame := func() {
		h.do(func() {
			h.w.invalidate(&v.content)
			h.w.produceFrame(true)
		})
	}
	// Highlighted edges are wider, so the first frame of each rasterizes.
	for _, n := range topoActive {
		v.active = n
		frame()
	}
	r0 := rasters(h)
	if r0 == 0 {
		t.Fatal("the scene rasterized nothing")
	}
	for i := range 2 * len(topoActive) {
		v.active = topoActive[i%len(topoActive)]
		frame()
	}
	v.active = -1
	for i := range 4 {
		v.alpha = 0.3 + 0.1*float32(i)
		frame()
	}
	if n := rasters(h) - r0; n != 0 {
		t.Errorf("%d tiles rasterized by frames that change only colors", n)
	}
	if errs := h.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
}
