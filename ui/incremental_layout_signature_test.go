package ui

import (
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/layout"
	"github.com/linuxsong/ambi/internal/text"
	"golang.org/x/image/font/gofont/gomonobold"
	"golang.org/x/image/font/gofont/goregular"
)

// Use two faces with very different advances in the same family (ADR-110 §2).
const signatureFamily = "SignatureTest"

func signatureHeadless(t *testing.T, root View, verify bool) *Headless {
	t.Helper()
	h := NewHeadless(root, HeadlessOptions{Width: 360, Height: 640, ManualClock: true, verifyIncremental: verify})
	t.Cleanup(h.Close)
	for _, src := range [][]byte{goregular.TTF, gomonobold.TTF} {
		face := renameTTFFamily(t, src, signatureFamily)
		var err error
		h.Run(func(a *App) { _, err = a.RegisterFont(face) })
		if err != nil {
			t.Fatal(err)
		}
	}
	h.Settle()
	noErrors(t, h)
	return h
}

type signatureGeometry struct {
	origin   layout.Point[float32]
	size     layout.Size[float32]
	rounded  layout.Layout // Includes scrollable overflow.
	bounds   Rect
	baseline float32
	lines    int
}

type signatureSample struct {
	n                   *node
	sig                 measureSignature // Save by value: the slot itself is shared between frames.
	geometry            signatureGeometry
	version, generation uint64
}

func readSignature(t *testing.T, h *Headless, id string) (s signatureSample) {
	t.Helper()
	noErrors(t, h)
	s.geometry.baseline = baselineOfNode(t, h, id)
	h.do(func() {
		n, tree := h.w.presented.byID.get(id), h.w.tree
		s.n, s.sig = n, n.slot.sig
		s.version, s.generation = h.w.layoutVersion, tree.Generation()
		g := &s.geometry
		var ok bool
		g.origin, ok = tree.UnroundedOrigin(n.lid)
		if !ok {
			t.Errorf("%s: missing unrounded origin", id)
		}
		g.size, g.rounded, g.bounds = tree.UnroundedSize(n.lid), tree.Layout(n.lid), n.bounds
		if n.multilineField() {
			g.lines = h.w.states[id].area.blocks.LineCount()
		} else {
			g.lines = len(n.para.Lines)
		}
	})
	return s
}

// Exercise the real invalidation path on an isolated slot. Replacing one
// non-nil leaf with another preserves caches. Compare with a warm compute
// because ambi_layoutcheck can remeasure even a cache hit.
func assertPaintReuse(t *testing.T, h *Headless, before measureSignature, current *node) {
	t.Helper()
	h.do(func() {
		tree := layout.NewTree()
		calls := 0
		probe := layout.MeasureFunc(func(layout.Size[float32], layout.Size[layout.AvailableSpace]) layout.Size[float32] {
			calls++
			return layout.Size[float32]{Width: 20, Height: 20}
		})
		n := *current
		n.lid = tree.NewLeaf(toLayoutStyle(&n.style, n.ts.layoutDirection), probe)
		n.slot = &nodeSlot{tree: tree, lid: n.lid, sig: before, cur: &n}
		b := &builder{w: h.w, f: h.w.presented, fonts: h.w.app.fonts, tree: tree, scale: h.w.scale}
		compute := func() int {
			calls = 0
			avail := layout.Size[layout.AvailableSpace]{Width: layout.MaxContent(), Height: layout.MaxContent()}
			if err := b.computeLayout(n.lid, avail); err != nil {
				t.Error(err)
			}
			return calls
		}
		if compute() == 0 {
			t.Error("cold layout did not measure the probe")
		}
		warm := compute()
		b.refreshLayout(&n, true)
		tree.SetLeaf(n.lid, probe)
		if got := compute(); got != warm {
			t.Errorf("%s paint change: %d measurements, warm layout took %d", n.id, got, warm)
		}
	})
}

// Compare each transition in both directions against a fresh tree in
// exactly the same window and font environment.
func changeSignature(t *testing.T, h *Headless, root View, id string, paintOnly bool, change func()) signatureSample {
	t.Helper()
	old := readSignature(t, h, id)
	update(h, root, change)
	got := readSignature(t, h, id)
	if got.version != old.version || got.n.lid != old.n.lid || got.n.slot != old.n.slot {
		t.Fatalf("%s: incremental update replaced the layout binding", id)
	}
	if got.sig.equal(old.sig) != paintOnly {
		t.Fatalf("%s: signature equality = %t, paint-only = %t", id, got.sig.equal(old.sig), paintOnly)
	}
	if paintOnly {
		h.do(func() {
			if old.geometry != got.geometry || h.w.tree.ChangedSince(got.n.lid, old.generation) {
				t.Errorf("%s: paint change altered layout", id)
			}
		})
		assertPaintReuse(t, h, old.sig, got.n)
	}
	update(h, root, func() { h.w.layoutStale = true })
	want := readSignature(t, h, id)
	if want.version == got.version || !got.sig.equal(want.sig) || got.geometry != want.geometry {
		t.Fatalf("%s: incremental %+v, fresh %+v", id, got.geometry, want.geometry)
	}
	if old.n.bounds != old.geometry.bounds || got.n.bounds != got.geometry.bounds {
		t.Fatalf("%s: previous frame bounds mutated", id)
	}
	return got
}

func TestIncrementalEditorDecorationMeasurement(t *testing.T) {
	value := strings.Repeat("ii ", 10)
	var decorations []Decoration
	var h *Headless
	var lastGen uint64
	calls := 0
	decorate := func(text string) []Decoration {
		if text != value || lastGen == h.w.gen {
			t.Errorf("unexpected or repeated decoration input %q for frame %d", text, h.w.gen)
		}
		calls++
		lastGen = h.w.gen
		return decorations
	}
	root := newView(func(*Cx) Element {
		e := Editor("editor", value).Rows(1).MaxRows(3).Width(180).FontSize(14).FontFamily(FontFamilies(signatureFamily, FontSansSerif))
		side := float32(1)
		if decorations != nil {
			e.Decorations(decorate)
			side++
		}
		// Adding or removing the callback also triggers a second build pass.
		watch := Div().ID("watch").Size(side).OnSizeChange(func(*Cx, Size) {})
		return Div().Column().AlignItems(Start).Child(e, watch)
	})
	h = signatureHeadless(t, root, true)
	plain := readSignature(t, h, "editor")
	change := func(ds []Decoration, paintOnly bool) signatureSample {
		t.Helper()
		got := changeSignature(t, h, root, "editor", paintOnly, func() {
			calls, decorations = 0, ds
		})
		want := 0
		if ds != nil {
			want = 2 // One incremental frame and one fresh frame.
		}
		if calls != want {
			t.Fatalf("decoration calls = %d, want %d", calls, want)
		}
		return got
	}
	full := Decorate(0, len(value)).Bold()
	bold := change([]Decoration{full}, false)
	t.Logf("Editor heights %g -> %g, lines %d -> %d", plain.geometry.bounds.Height, bold.geometry.bounds.Height, plain.geometry.lines, bold.geometry.lines)
	if bold.geometry.bounds.Height <= plain.geometry.bounds.Height || bold.geometry.lines <= plain.geometry.lines {
		t.Fatalf("bold did not wrap: plain %+v, bold %+v", plain.geometry, bold.geometry)
	}
	change([]Decoration{full.TextColor(RGB(0xff0000))}, true)
	// Overlapping input with the same resolved runs must also hit the cache.
	change([]Decoration{Decorate(0, len(value)).Italic(), full}, false)
	change([]Decoration{full.Italic().Underline()}, true)
	partial := Decorate(1, len(value)).Bold().Italic()
	change([]Decoration{partial}, false)
	// A paint-only segment can stand in for the implicit plain prefix.
	change([]Decoration{Decorate(0, 1).TextColor(RGB(0xff0000)), partial}, true)
	if restored := change([]Decoration{full}, false); !restored.sig.equal(bold.sig) || restored.geometry != bold.geometry {
		t.Fatal("restoring the same callback output did not restore bold layout")
	}
	if restored := change(nil, false); !restored.sig.equal(plain.sig) || restored.geometry != plain.geometry {
		t.Fatal("removing decorations did not restore plain layout")
	}
}

func TestIncrementalHiddenEditorDecorations(t *testing.T) {
	for _, tc := range []struct {
		name     string
		ancestor bool
	}{
		{"self", false}, {"ancestor", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			value := strings.Repeat("i", 25)
			hidden, bold := true, false
			calls := 0
			root := newView(func(*Cx) Element {
				e := Editor("editor", value).Rows(1).MaxRows(3).Width(120).FontSize(16).Hidden(hidden && !tc.ancestor)
				e.Decorations(func(text string) []Decoration {
					calls++
					if hidden {
						// A hidden editor must not even validate this range.
						return []Decoration{Decorate(0, len(text)+1)}
					}
					if bold {
						return []Decoration{Decorate(0, len(text)).Bold()}
					}
					return nil
				})
				parent := Div().Column().AlignItems(Start).Hidden(hidden && tc.ancestor).Child(e)
				return Div().Column().AlignItems(Start).Child(parent)
			})
			h := NewHeadless(root, HeadlessOptions{verifyIncremental: true})
			defer h.Close()
			noErrors(t, h)
			h.do(func() {
				if calls != 0 || len(h.w.decoIDs) != 0 {
					t.Errorf("initially hidden: %d calls, %d decoration caches", calls, len(h.w.decoIDs))
				}
			})

			reveal := func() float32 {
				t.Helper()
				update(h, root, func() { hidden, calls = false, 0 })
				noErrors(t, h)
				var height float32
				h.do(func() {
					height = h.w.presented.byID.get("editor").bounds.Height
					if calls != 1 {
						t.Errorf("visible: %d calls, want 1", calls)
					}
				})
				return height
			}
			plain := reveal()
			update(h, root, func() { hidden, bold, calls = true, true, 0 })
			noErrors(t, h)
			h.do(func() {
				if calls != 0 {
					t.Errorf("hidden after display: %d calls, want 0", calls)
				}
			})
			if got := reveal(); plain <= 0 || got <= plain {
				t.Fatalf("height after reveal: plain %g, bold %g", plain, got)
			}
		})
	}
}

func TestIncrementalRichPaddingBoundary(t *testing.T) {
	t.Run("bundled", func(t *testing.T) {
		checkRichPaddingBoundary(t, strings.Repeat("i", 700), true)
	})
	t.Run("mixedWidths", func(t *testing.T) {
		checkRichPaddingBoundary(t, strings.Repeat("ii ", 233)+"i", false)
	})
}

func checkRichPaddingBoundary(t *testing.T, s string, bundled bool) {
	// With optional padding words both encodings ended in
	// 700, 700, 0, 0, 0, 0, 1 despite distinct runs and line breaks.
	a := []TextSpan{Span("x").PaddingX(math.Float32frombits(700)), Span(s).Italic()}
	b := []TextSpan{Span("x"), Span(s).Bold().PaddingX(math.Float32frombits(1))}
	spans := a
	root := newView(func(*Cx) Element {
		rich := Rich(spans...).ID("rich")
		if bundled {
			return Div().Column().AlignItems(Start).Child(rich.FontSize(16).Width(320).OverflowWrap(OverflowWrapAnywhere).Shrink(0))
		}
		// Keep the preceding editor from the original reproduction. Its
		// fractional height also exercises cumulative pixel rounding.
		ed := Editor("ed", strings.Repeat("ii ", 10)).Width(180).Rows(1).MaxRows(3)
		if spans[1].weight != 0 {
			ed.Decorations(func(value string) []Decoration {
				return []Decoration{Decorate(0, len(value)).Bold()}
			})
		}
		return Div().Column().FontFamily(FontFamilies(signatureFamily, FontSansSerif)).FontSize(14).Child(ed, rich.Width(200))
	})
	h := signatureHeadless(t, root, true)
	initial := readSignature(t, h, "rich")
	next := changeSignature(t, h, root, "rich", false, func() { spans = b })
	t.Logf("Rich heights %g -> %g, lines %d -> %d", initial.geometry.bounds.Height, next.geometry.bounds.Height, initial.geometry.lines, next.geometry.lines)
	if next.geometry.bounds.Height == initial.geometry.bounds.Height || next.geometry.lines == initial.geometry.lines {
		t.Fatalf("distinct padding encodings did not change wrapping: %+v -> %+v", initial.geometry, next.geometry)
	}
	if !bundled && (next.geometry.lines <= initial.geometry.lines || next.geometry.bounds.Height <= initial.geometry.bounds.Height) {
		t.Fatal("bold text should wrap to more lines")
	}
	changeSignature(t, h, root, "rich", true, func() {
		spans = []TextSpan{b[0], b[1].TextColor(RGB(0xff0000))}
	})
	changeSignature(t, h, root, "rich", true, func() {
		spans = []TextSpan{b[0], spans[1].PaddingY(4)}
	})
	restored := changeSignature(t, h, root, "rich", false, func() { spans = a })
	// Reuse the retired caller buffer. Saved signatures must own their runs.
	h.do(func() { copy(b, a) })
	if !initial.sig.equal(restored.sig) || initial.geometry != restored.geometry || next.sig.equal(initial.sig) {
		t.Fatal("original runs did not restore measurement")
	}
	if len(initial.n.para.Lines) != initial.geometry.lines || len(next.n.para.Lines) != next.geometry.lines {
		t.Fatal("an earlier paragraph was mutated")
	}
}

func TestIncrementalEditorFailedCandidateAndIME(t *testing.T) {
	// A paint-only replay uses the presented tree, which has no failing Canvas.
	// Keep the oracle off across the intentional abort (D3485).
	t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
	const id = "editor"
	value := strings.Repeat("ii ", 10)
	bold, reject := false, false
	calls := 0
	decorate := func(s string) []Decoration {
		calls++
		if s != value {
			t.Errorf("decorations received %q, want committed %q", s, value)
		}
		if bold {
			return []Decoration{Decorate(0, len(s)).Bold()}
		}
		return nil
	}
	root := newView(func(*Cx) Element {
		col := Div().Column().AlignItems(Start).Child(
			Editor(id, value).Rows(1).MaxRows(3).Width(180).FontSize(14).
				FontFamily(FontFamilies(signatureFamily, FontSansSerif)).Decorations(decorate),
			Button("hover", "Hover").Transition(0).HoverStyle(func(s *Style) { s.Background(RGB(0xeeeeee)) }),
		)
		if reject {
			col.Child(Rich(Span("failed").Bold()).ID("candidate"), Canvas(func(*Painter) { panic("reject bold candidate") }).Size(20))
		}
		return col
	})
	h := signatureHeadless(t, root, false)
	h.Focus(id)
	plain := readSignature(t, h, id)
	handler := (*platformHandler)(h.w)
	pre := strings.Repeat("much more text ", 6)
	h.do(func() {
		calls = 0
		handler.SelectText(len(value), len(value))
		handler.Preedit(pre, len(pre))
	})
	shown := readSignature(t, h, id)
	if !shown.sig.equal(plain.sig) || shown.geometry.bounds != plain.geometry.bounds || shown.geometry.lines <= plain.geometry.lines || calls != 1 {
		t.Fatalf("IME changed committed layout or did not wrap: plain %+v, shown %+v, calls %d", plain.geometry, shown.geometry, calls)
	}
	h.do(func() { handler.Preedit("", 0) })
	presented := readSignature(t, h, id)
	update(h, root, func() { bold, reject, calls = true, true, 0 })
	if errs := h.Errors(); len(errs) != 1 || !strings.Contains(errs[0].Error(), "reject bold candidate") {
		t.Fatalf("expected only the candidate panic, got %v", errs)
	}
	h.mu.Lock()
	h.errs = nil
	h.mu.Unlock()
	h.do(func() {
		if h.w.tree.Len() != 0 || h.w.layerTree != nil && h.w.layerTree.Len() != 0 {
			t.Error("candidate layout leaves still retained")
		}
		if c := h.w.states[id].area; c != nil && (c.plainRuns != nil || c.blocks != nil) {
			t.Error("failed editor measurement still retained")
		}
		if n := h.w.presented.byID.get(id); n != presented.n || n.slot.cur != presented.n || n.bounds != presented.geometry.bounds || n.slot.sig.runs != nil || calls != 1 {
			t.Errorf("failed candidate changed the presented node or called decorations %d times", calls)
		}
	})
	// Do not query TextLines first: it can restore the presented blocks
	// and hide a repaint that incorrectly reused the failed candidate.
	if err := h.Hover("hover"); err != nil {
		t.Fatal(err)
	}
	assertStateRepaint(t, h, true)
	h.do(func() {
		if c := h.w.states[id].area; c == nil || c.blocks == nil || len(c.runs) != 0 || c.blocks.LineCount() != plain.geometry.lines {
			t.Errorf("paint-only recovery retained candidate runs or wrapping")
		}
		snap, ok := handler.TextLines(id)
		if !ok || snap.Text != value || snap.LineCount() != plain.geometry.lines || calls != 1 {
			t.Errorf("failed candidate leaked: text %q, lines %d, calls %d", snap.Text, snap.LineCount(), calls)
		}
	})
	update(h, root, func() { reject, calls = false, 0 })
	recovered := readSignature(t, h, id)
	if recovered.sig.equal(plain.sig) || recovered.geometry.bounds.Height <= plain.geometry.bounds.Height || recovered.geometry.lines <= plain.geometry.lines || calls != 1 {
		t.Fatalf("bold recovery: %+v, calls %d", recovered.geometry, calls)
	}
}

func TestMeasurementSignatureRuns(t *testing.T) {
	// Every run field affects the input to LayoutRuns. Vary each in the
	// second run so that equality cannot stop at the first boundary.
	input := []text.Run{{End: 1}, {End: 2}}
	sig := measureSignature{runs: &input}
	clone := append([]text.Run(nil), input...)
	if !sig.equal(measureSignature{runs: &clone}) || sig.equal(measureSignature{}) {
		t.Fatal("run equality must depend on the full contents")
	}
	short := clone[:1]
	if sig.equal(measureSignature{runs: &short}) {
		t.Fatal("run count ignored")
	}
	variants := []text.Run{
		{End: 3}, {End: 2, Weight: 700}, {End: 2, Mono: true}, {End: 2, Italic: true},
		{End: 2, Size: 14}, {End: 2, Lang: "en"}, {End: 2, Family: "sans-serif"},
		{End: 2, PadStart: 1}, {End: 2, PadEnd: 1},
	}
	if len(variants) != reflect.TypeOf(text.Run{}).NumField() {
		t.Fatal("review measurement equality for new text.Run fields")
	}
	for _, run := range variants {
		clone[1] = run
		if sig.equal(measureSignature{runs: &clone}) {
			t.Errorf("changed run ignored: %+v", run)
		}
	}
	t.Logf("signature %d B, slot %d B, run header %d B, run %d B", unsafe.Sizeof(sig), unsafe.Sizeof(nodeSlot{}), unsafe.Sizeof(input), unsafe.Sizeof(input[0]))
}

func TestIncrementalRichCallerBuffer(t *testing.T) {
	// Even a perfect measurement key cannot help if the enclosing memo
	// sees two descriptions pointing into the same mutable span buffer.
	const id = "m/r"
	plain := Span(strings.Repeat("i", 700)).Italic()
	buf := []TextSpan{Span("x"), plain}
	root := newView(func(*Cx) Element {
		return Div().ID("m").Column().AlignItems(Start).Child(
			Rich(buf...).ID("r").FontSize(16).Width(320).OverflowWrap(OverflowWrapAnywhere).Shrink(0))
	})
	h := NewHeadless(root, HeadlessOptions{verifyIncremental: true})
	defer h.Close()
	old := readSignature(t, h, id)
	got := changeSignature(t, h, root, id, false, func() { buf[1] = Span(plain.text).Bold() })
	if !sameSpan(&old.n.spans[1], &plain) || got.geometry.lines == old.geometry.lines {
		t.Fatal("caller buffer changed the old frame or reused its line breaks")
	}
	changeSignature(t, h, root, id, false, func() { buf[1] = plain })
}

func TestIncrementalEditorDecorationDemand(t *testing.T) {
	for _, earlyReject := range []bool{true, false} {
		calls, width := 0, float32(80)
		root := newView(func(*Cx) Element {
			ed := Editor("e", "x").Width(180).Rows(1).MaxRows(3).Decorations(func(s string) []Decoration {
				calls++
				if width == 80 {
					return []Decoration{Decorate(0, len(s)+1).Bold()}
				}
				return []Decoration{Decorate(0, len(s)).Bold()}
			})
			if earlyReject {
				return Div().Column().Child(ed, Div().ID("dup"), Div().ID("dup"))
			}
			return Toolbar("tb").Width(width).MinWidth(width).MaxWidth(width).Child(
				ToolbarItem(ed).Overflow(MenuItem{ID: "m", Title: "X"}))
		})
		h := NewHeadless(root, HeadlessOptions{verifyIncremental: true})
		t.Cleanup(h.Close)
		if calls != 0 {
			t.Fatalf("early reject %v: %d calls before demand", earlyReject, calls)
		}
		if earlyReject {
			if errs := h.Errors(); len(errs) != 1 || !strings.Contains(errs[0].Error(), "duplicate element ID") {
				t.Fatalf("unexpected build errors: %v", errs)
			}
			continue
		}
		noErrors(t, h)
		h.do(func() {
			n := h.w.presented.byID.get("tb/e")
			if n == nil || !n.collapsed || n.slot.sig.runs != nil {
				t.Error("editor must start collapsed with no row measurement")
			}
		})
		update(h, root, func() { width = 320 })
		noErrors(t, h)
		h.do(func() {
			n := h.w.presented.byID.get("tb/e")
			if n == nil || n.collapsed || calls != 1 {
				t.Errorf("revealed editor: %d calls, want one", calls)
			}
		})
	}
}

// An old row answer must not make an otherwise unmeasured, collapsed
// editor run user code. Expansion must not reuse the old answer either.
func TestIncrementalEditorToolbarDemand(t *testing.T) {
	if layoutCheckEnabled {
		t.Skip("ambi_layoutcheck forces eager auto-min differential measurements that invoke collapsed leaf callbacks")
	}
	for _, tc := range []struct {
		name                          string
		wrapped, change, layers, auto bool
	}{
		{name: "direct"}, {name: "change", change: true},
		{name: "wrapped", wrapped: true}, {name: "wrappedChange", wrapped: true, change: true},
		{name: "layers", layers: true}, {name: "intrinsicWidth", auto: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const id = "tb/e"
			value := strings.Repeat("ii ", 10)
			width, calls, step := float32(320), 0, 0
			bold := false
			root := newView(func(*Cx) Element {
				e := Editor("e", value).Rows(1).MaxRows(3).FontSize(14).FontFamily(FontFamilies(signatureFamily, FontSansSerif)).
					Decorations(func(s string) []Decoration {
						calls++
						if width == 80 && !tc.auto {
							return []Decoration{Decorate(0, len(s)+1)}
						}
						if bold {
							return []Decoration{Decorate(0, len(s)).Bold()}
						}
						return nil
					})
				if !tc.auto {
					e.Width(180)
				}
				var item Element = e
				if tc.wrapped {
					item = Div().Width(180).Column().Child(e)
				}
				tb := Toolbar("tb").Width(width).MinWidth(width).MaxWidth(width).Child(
					ToolbarItem(item).Overflow(MenuItem{ID: "m", Title: "X"}))
				col := Div().Column().AlignItems(Start).Child(Text(strings.Repeat("x", step)))
				if tc.layers {
					return col.Child(Anchored(Div().Column().Child(tb)).Position(1, 1),
						Anchored(Div().ID("second").Size(10)).Position(220, 120))
				}
				return col.Child(tb)
			})
			h := signatureHeadless(t, root, true)
			var plain float32
			h.do(func() { plain = h.w.presented.byID.get(id).bounds.Height })
			for _, w := range []float32{80, 80, 320, 320} {
				update(h, root, func() {
					step++
					calls, width, bold = 0, w, w == 320
					if step == 1 && tc.change {
						value += "i"
					}
					if step == 4 {
						h.w.layoutStale = true
					}
				})
				noErrors(t, h)
				h.do(func() {
					n := h.w.presented.byID.get(id)
					// Auto width can require a measurement before partition.
					want := 1
					if w == 80 && !tc.auto {
						want = 0
					}
					if n.collapsed != (w == 80) || calls != want || (n.slot.sig.runs != nil) != (want != 0) {
						t.Errorf("step %d: collapsed=%v, calls=%d, measured=%v; want %d calls", step, n.collapsed, calls, n.slot.sig.runs != nil, want)
					}
					if w == 320 {
						if step == 3 {
							if !tc.auto && n.bounds.Height <= plain {
								t.Errorf("bold height %v did not exceed %v", n.bounds.Height, plain)
							}
							plain = n.bounds.Height
						} else if n.bounds.Height != plain {
							t.Errorf("reopened height %v, fresh %v", plain, n.bounds.Height)
						}
					}
				})
			}
		})
	}
}

func TestIncrementalEditorDiscardAcrossPasses(t *testing.T) {
	t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
	for _, mode := range []string{"early", "hidden", "fixed", "plain", "removed"} {
		t.Run(mode, func(t *testing.T) {
			const id = "ed"
			second, fail := false, false
			value, side, calls := "shown", float32(5), 0
			var root *viewFunc
			root = newView(func(*Cx) Element {
				if second && mode == "early" {
					return Fail(errors.New("reject candidate"))
				}
				e := Editor(id, value).Rows(1).MaxRows(3).Width(180)
				if second && mode == "hidden" {
					e.Hidden(true)
				}
				if second && mode == "fixed" {
					e.MaxRows(1)
				}
				if mode != "plain" && !(mode == "removed" && fail) {
					e.Decorations(func(s string) []Decoration {
						calls++
						if fail {
							return []Decoration{Decorate(0, len(s)).Bold()}
						}
						return nil
					})
				}
				watch := Div().ID("watch").Size(side).OnSizeChange(func(cx *Cx, _ Size) {
					if fail && !second {
						second = true
						cx.w.invalidate(root)
					}
				})
				col := Div().Column().AlignItems(Start).Child(e, watch, Button("hover", "Hover").Transition(0).HoverStyle(func(s *Style) { s.Background(RGB(0xeeeeee)) }))
				if fail {
					col.Child(Canvas(func(*Painter) { panic("reject candidate") }).Size(10))
				}
				return col
			})
			h := signatureHeadless(t, root, false)
			shown := readSignature(t, h, id)
			multi := mode != "plain" && mode != "removed"
			update(h, root, func() {
				calls, fail, value = 0, true, "candidate payload"
				if multi {
					side = 10
				}
			})
			wantErrs := 1
			if multi {
				wantErrs = 2
			}
			errs := h.Errors()
			if len(errs) != wantErrs {
				t.Fatalf("expected %d rejection(s), got %v", wantErrs, errs)
			}
			for _, err := range errs {
				if !strings.Contains(err.Error(), "reject candidate") {
					t.Fatalf("expected rejection error, got %v", errs)
				}
			}
			h.mu.Lock()
			h.errs = nil
			h.mu.Unlock()
			h.do(func() {
				wantCalls := 0
				if multi {
					wantCalls = 1
					if mode == "fixed" {
						// Replay-scheduled retry runs directly with MaxRows(1) (fixed rows), calling Decorations a second time.
						wantCalls = 2
					}
				}
				if second != multi || calls != wantCalls {
					t.Errorf("second=%v calls=%d, wantCalls=%d, multi=%v", second, calls, wantCalls, multi)
				}
				st := h.w.states[id]
				// Frame 2 of fixed mode starts non-adaptive (MaxRows(1)) and paints before Canvas panics, leaving candidateRows=false as covered by TestUnfocusedTextLines / TestFailedCandidateEditorDecorationIsolated.
				if mode != "fixed" {
					if c := st.area; c != nil && (c.blocks != nil || c.rowsText != "" || c.rowsSegs != nil || c.plainRuns != nil || c.segs != nil) {
						t.Error("candidate layout survived failure")
					}
					if c := st.deco; c != nil && (c.text != c.presentedText || !decosEqual(c.segs, c.presentedSegs)) {
						t.Error("candidate decorations survived failure")
					}
				} else if c := st.deco; c != nil && (c.gen == h.w.gen || c.presentedText != "shown" || len(c.presentedSegs) != 0) {
					t.Errorf("fixed mode candidate deco broke presented isolation: gen=%d/%d presented=%q segs=%v", c.gen, h.w.gen, c.presentedText, c.presentedSegs)
				}
				if shown.n.slot.cur != shown.n || h.w.presented.byID.get(id) != shown.n {
					t.Error("presented editor replaced")
				}
			})
			if err := h.Hover("hover"); err != nil {
				t.Fatal(err)
			}
			assertStateRepaint(t, h, true)
			h.do(func() {
				if c := h.w.states[id].area; c == nil || c.blocks == nil || c.blocks.Text() != "shown" || c.blocks.LineCount() != shown.geometry.lines || len(c.runs) != 0 {
					t.Error("repaint lost presented text")
				}
			})
			update(h, root, func() { fail, second = false, false })
			noErrors(t, h)
			h.do(func() {
				if h.w.presented.byID.get(id).value != value {
					t.Error("next attempt did not commit")
				}
			})
		})
	}
}

func TestIncrementalLayoutToolbarPolicyReset(t *testing.T) {
	for _, mode := range []string{"none", "div"} {
		t.Run(mode, func(t *testing.T) {
			menu, width := true, float32(180)
			root := newView(func(*Cx) Element {
				item := Div().ID("item").Width(width).Height(20).Shrink(0)
				if !menu && mode == "div" {
					return Div().ID("tb").Row().Width(80).Child(item)
				}
				tb := Toolbar("tb").Width(80).MinWidth(80).MaxWidth(80)
				if !menu {
					return tb.OverflowMode(ToolbarOverflowNone).Child(item)
				}
				return tb.OverflowMode(ToolbarOverflowMenu).Child(
					ToolbarItem(item).Overflow(MenuItem{ID: "m", Title: "More"}))
			})
			h := NewHeadless(root, HeadlessOptions{verifyIncremental: true})
			defer h.Close()
			noErrors(t, h)
			var id layout.NodeID
			h.do(func() {
				n := h.w.presented.byID.get("tb/item")
				id = n.lid
				if !n.collapsed {
					t.Error("menu did not collapse the item")
				}
			})
			update(h, root, func() { menu = false })
			noErrors(t, h)
			h.do(func() {
				w := h.w
				n := w.presented.byID.get("tb/item")
				if n.lid != id || n.collapsed || n.bounds.Width != width {
					t.Errorf("expected the same item to expand, got %d, collapsed=%v, width=%g", n.lid, n.collapsed, n.bounds.Width)
				}
				// Reapplying the fixed policy must be a no-op. A stale kind
				// would invalidate the item and prevent immediate reuse.
				w.tree.SetToolbarItem(id, layout.ToolbarItemFixed, 0)
				avail := layout.Size[layout.AvailableSpace]{Width: layout.Definite(w.width), Height: layout.Definite(w.height)}
				if !w.tree.PrepareLeafReuse(id, w.presented.root.lid, avail, layout.Options{RoundingScale: w.scale}, true) {
					t.Error("item retained a dynamic toolbar policy")
				}
			})
			update(h, root, func() { width = 48 })
			noErrors(t, h)
			h.do(func() {
				if n := h.w.presented.byID.get("tb/item"); n.collapsed || n.bounds.Width != width {
					t.Errorf("width change lost after policy reset: %v", n.bounds)
				}
			})
		})
	}
}

func TestIncrementalEditorToolbarDemandEmptyToText(t *testing.T) {
	value, width, calls := "", float32(320), 0
	root := newView(func(*Cx) Element {
		e := Editor("e", value).Rows(1).MaxRows(3).Width(180).Decorations(func(string) []Decoration {
			calls++
			return nil
		})
		return Toolbar("tb").Width(width).MinWidth(width).MaxWidth(width).Child(
			ToolbarItem(e).Overflow(MenuItem{ID: "m", Title: "More"}))
	})
	h := NewHeadless(root, HeadlessOptions{verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	update(h, root, func() {
		if n := h.w.presented.byID.get("tb/e"); n.collapsed || n.value != "" {
			t.Error("expected a visible empty editor")
		}
		value, width, calls = "text", 80, 0
	})
	noErrors(t, h)
	h.do(func() {
		n := h.w.presented.byID.get("tb/e")
		if !n.collapsed || n.value != value || calls != 0 || n.slot.sig.runs != nil {
			t.Errorf("collapsed=%v value=%q calls=%d measured=%v", n.collapsed, n.value, calls, n.slot.sig.runs != nil)
		}
	})
}

func TestIncrementalEditorDiscardAcrossPassesFirstFrame(t *testing.T) {
	t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
	fail := true
	root := newView(func(*Cx) Element {
		if !fail {
			return Div().ID("ok")
		}
		return Div().Column().Child(Editor("ed", "candidate").Rows(1).MaxRows(3).Width(180),
			Canvas(func(*Painter) { panic("reject first frame") }).Size(10))
	})
	h := NewHeadless(root, HeadlessOptions{})
	defer h.Close()
	if errs := h.Errors(); len(errs) != 1 || !strings.Contains(errs[0].Error(), "reject first frame") {
		t.Fatalf("expected first frame rejection, got %v", errs)
	}
	h.mu.Lock()
	h.errs = nil
	h.mu.Unlock()
	update(h, root, func() {
		st := h.w.states["ed"]
		if st == nil || st.area == nil || !reflect.ValueOf(*st.area).IsZero() {
			t.Error("expected a cleared first-frame row cache")
		}
		fail = false
	})
	noErrors(t, h)
	h.do(func() {
		if h.w.presented.byID.get("ok") == nil || h.w.states["ed"] != nil || len(h.w.areaIDs) != 0 {
			t.Errorf("failed editor survived commit: state=%v areaIDs=%v", h.w.states["ed"], h.w.areaIDs)
		}
		b := builder{w: h.w}
		b.fieldLeaf(&node{nodeBuild: &nodeBuild{kind: kindTextField, value: "text",
			tf: &textFieldSpec{multiline: true, rows: 1, editor: &editorSpec{maxRows: 3}}}})
		if _, ok := h.w.states[""]; ok {
			t.Error("unnamed synthetic field created an empty state key")
		}
	})
}

func TestIncrementalEditorToolbarDemandCollapsedBaseline(t *testing.T) {
	value := strings.Repeat("ii ", 10)
	ready, bold, calls := false, false, 0
	decorate := func(s string) []Decoration {
		calls++
		if bold {
			return []Decoration{Decorate(0, len(s)).Bold()}
		}
		return nil
	}
	root := newView(func(*Cx) Element {
		if !ready {
			return Div()
		}
		family := FontFamilies(signatureFamily, FontSansSerif)
		ed := Editor("ed", value).Width(180).Rows(1).MaxRows(3).FontFamily(family).FontSize(14).Decorations(decorate)
		grid := Grid(ed).Width(180).Height(80).GridColumns(TrackFixed(180)).GridRows(TrackFixed(80)).AlignItems(End)
		peer := Editor("peer", "x").Width(100).Rows(3).Height(66).FontFamily(family).FontSize(14)
		row := Row(grid, peer).ID("row").Width(280).AlignItems(Baseline)
		return Toolbar("tb").Vertical().Width(280).Height(104).MinHeight(104).MaxHeight(104).Child(
			ToolbarItem(row).Overflow(MenuItem{ID: "m", Title: "More"}))
	})
	h := signatureHeadless(t, root, true)
	// Mount only after the two deterministic font faces are registered.
	update(h, root, func() { ready = true })
	noErrors(t, h)
	h.do(func() {
		row, ed := h.w.presented.byID.get("tb/row"), h.w.presented.byID.get("tb/row/ed")
		if !row.collapsed || !ed.collapsed || ed.slot.sig.runs == nil || calls != 1 {
			t.Errorf("plain row collapsed=%v editor collapsed=%v measured=%v calls=%d", row.collapsed, ed.collapsed, ed.slot.sig.runs != nil, calls)
		}
	})
	// Only the callback result changes. Wrapping lowers the bottom-aligned
	// editor's baseline, reducing the total height of the baseline group.
	update(h, root, func() { bold, calls = true, 0 })
	noErrors(t, h)
	h.do(func() {
		row, ed := h.w.presented.byID.get("tb/row"), h.w.presented.byID.get("tb/row/ed")
		if row.collapsed || ed.collapsed || row.bounds.Height != 96 || ed.bounds.Height != 50 || calls != 1 {
			t.Errorf("bold row=%v editor=%v calls=%d, want expanded 96px row and 50px editor", row.bounds, ed.bounds, calls)
		}
	})
}
