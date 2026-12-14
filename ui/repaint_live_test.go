package ui

import (
	"image"
	"image/color"
	"slices"
	"testing"
	"time"
)

func liveRepaintPixels(width, height int, red uint8) *image.RGBA {
	pixels := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		for x := range width {
			pixels.SetRGBA(x, y, color.RGBA{R: red, A: 255})
		}
	}
	return pixels
}

func TestRepaintLiveTextFields(t *testing.T) {
	for _, tc := range []struct {
		name  string
		field func(*Value[string]) Element
	}{
		{"field", func(value *Value[string]) Element { return TextField("field", "").Bind(value).Width(200) }},
		{"area", func(value *Value[string]) Element { return TextArea("field", "").Bind(value).Width(200) }},
		{"editor", func(value *Value[string]) Element { return Editor("field", "").Bind(value).Width(200).MaxRows(3) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var value Value[string]
			value.Set("before")
			root := newView(func(cx *Cx) Element {
				return Div().ID("root").Column().AlignItems(Start).Child(
					Button("button", "Hover").Transition(0), tc.field(&value))
			})
			h := NewHeadless(root, HeadlessOptions{verifyIncremental: true})
			defer h.Close()
			h.do(func() {
				f := h.w.presented
				if len(f.paintLiveSources) != 0 {
					t.Errorf("text field registered paint-live source: %+v", f.paintLiveSources)
				}
				if n := f.byID.get("root/field"); n.sub&subLive != 0 {
					t.Errorf("text field unexpectedly set subLive")
				}
			})
			if err := h.Hover("root/button"); err != nil {
				t.Fatal(err)
			}
			assertStateRepaint(t, h, true)
			var before repaintFrameSnapshot
			h.do(func() {
				before = snapshotRepaintFrame(h.w.presented)
				value.Set("updated externally")
				h.w.state("root/button").setPressed(true)
				h.w.markPaintState("root/button")
			})
			assertStateRepaint(t, h, false)
			h.do(func() {
				if h.w.presented.byID.get("root/field").value != "updated externally" {
					t.Error("bound text field did not capture the Value.Set update")
				}
				assertRepaintSnapshot(t, before)
			})
			if got := h.Find("root/field").Value; got != "updated externally" {
				t.Fatalf("semantic value = %q, want %q", got, "updated externally")
			}
		})
	}
}

func TestRepaintLiveImages(t *testing.T) {
	for _, tc := range []struct {
		name          string
		width, height int
	}{
		{"same-size-new-pixels", 20, 30},
		{"changed-natural-size", 45, 15},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := NewImage(liveRepaintPixels(20, 30, 10))
			picture := newView(func(cx *Cx) Element { return Image(data).ID("image") })
			root := newView(func(cx *Cx) Element {
				return Div().ID("root").Column().AlignItems(Start).Child(
					Button("button", "Hover").Transition(0), Embed(picture))
			})
			h := NewHeadless(root, HeadlessOptions{verifyIncremental: true})
			defer h.Close()
			noErrors(t, h)
			// The next full frame reuses the image's view. Collection must
			// register live sources from copied nodes as well as newly built ones.
			h.do(func() { h.w.markDirty() })
			if err := h.Hover("root/button"); err != nil {
				t.Fatal(err)
			}
			assertStateRepaint(t, h, true)
			var before repaintFrameSnapshot
			h.do(func() {
				before = snapshotRepaintFrame(h.w.presented)
				data.Update(liveRepaintPixels(tc.width, tc.height, 200))
				h.w.state("root/button").setPressed(true)
				h.w.markPaintState("root/button")
			})
			assertStateRepaint(t, h, false)
			h.do(func() {
				f := h.w.presented
				n := f.byID.get("root/image")
				if n.bounds.Width != float32(tc.width) || n.bounds.Height != float32(tc.height) {
					t.Errorf("image retained old dimensions: %+v", n.bounds)
				}
				if len(f.scene.Images) != 1 || f.scene.Images[0].Key != data.key || f.scene.Images[0].Version != data.version || f.scene.Images[0].Src != data.rgba {
					t.Error("image update did not reach this frame's display list")
				}
				old := before.copy.scene.Images[0]
				if old.Key != data.key || old.Version >= data.version || old.Src.RGBAAt(0, 0).R != 10 {
					t.Errorf("old frame did not retain its image identity, version and pixels: %+v", old)
				}
				if f.semHash != before.copy.semHash {
					t.Error("pixel replacement changed semantic content")
				}
				if (f.axHash == before.copy.axHash) != (tc.width == 20 && tc.height == 30) {
					t.Error("accessibility bounds hash does not match the size change")
				}
				assertRepaintSnapshot(t, before)
			})
		})
	}
}

func TestRepaintLiveSourcesBeforeIndicatorSkip(t *testing.T) {
	for _, source := range []string{"same-size-image", "resized-image"} {
		t.Run(source, func(t *testing.T) {
			var value Value[string]
			value.Set("before")
			data := NewImage(liveRepaintPixels(20, 30, 10))
			root := newView(func(cx *Cx) Element {
				return Div().ID("root").Column().AlignItems(Start).Child(
					Spinner(), TextField("field", "").Bind(&value).Width(200), Image(data).ID("image"))
			})
			h := NewHeadless(root, HeadlessOptions{ManualClock: true, verifyIncremental: true})
			defer h.Close()
			noErrors(t, h)
			var generation uint64
			h.do(func() {
				if f := h.w.presented; len(f.paintLiveSources) != 1 || f.paintLiveSources[0].n.kind != kindImage {
					t.Errorf("paintLiveSources = %+v, want only kindImage", f.paintLiveSources)
				}
				generation = h.w.gen
				if h.w.indicatorsChanged(h.w.presented) {
					t.Error("fixture's spinner phase unexpectedly changed")
				}
				h.w.stepAnimation()
			})
			h.do(func() {
				if h.w.gen != generation {
					t.Error("unchanged sources defeated D202 frame skipping")
				}
				switch source {
				case "same-size-image":
					data.Update(liveRepaintPixels(20, 30, 200))
				case "resized-image":
					data.Update(liveRepaintPixels(45, 15, 200))
				}
				// Keep the clock fixed: the source guard must run before the
				// unchanged indicator phase could suppress this frame.
				h.w.stepAnimation()
			})
			assertStateRepaint(t, h, false)
			h.do(func() {
				f := h.w.presented
				if h.w.gen <= generation || f.byID.get("root/field").value != "before" ||
					len(f.scene.Images) != 1 || f.scene.Images[0].Key != data.key || f.scene.Images[0].Version != data.version {
					t.Error("D202 hid a live source change")
				}
				width, height := data.Size()
				if n := f.byID.get("root/image"); n.bounds.Width != float32(width) || n.bounds.Height != float32(height) {
					t.Error("D200 reused old image geometry")
				}
			})
		})
	}
}

func TestRepaintFocusedFieldBackground(t *testing.T) {
	value := "field"
	color := RGB(0x335577)
	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().AlignItems(Start).Child(
			Button("button", "Hover").Transition(0),
			TextField("field", value).OnChange(func(_ *Cx, s string) { value = s }).Width(200).HoverStyle(func(s *Style) { s.Background(color) }))
	})
	h := NewHeadless(root, HeadlessOptions{verifyIncremental: true})
	defer h.Close()
	plat := &fakeWindow{}
	h.do(func() { h.w.plat = plat })
	h.Focus("root/field")
	if err := h.Hover("root/button"); err != nil {
		t.Fatal(err)
	}
	assertStateRepaint(t, h, true)
	if err := h.Hover("root/field"); err != nil {
		t.Fatal(err)
	}
	assertStateRepaint(t, h, true)
	h.do(func() {
		f := h.w.presented
		n := f.byID.get("root/field")
		got := n.style.bg
		if s, ok := f.paintOverrides[n]; ok {
			got = s.bg
		}
		if got != color {
			t.Errorf("focused field background = %v, want %v", got, color)
		}
	})
}

func TestRepaintLiveFailurePreservesFrame(t *testing.T) {
	var value Value[string]
	value.Set("before")
	data := NewImage(liveRepaintPixels(20, 30, 10))
	fail := false
	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().AlignItems(Start).Child(
			Button("button", "Hover").Transition(0).HoverStyle(func(s *Style) {
				if fail {
					panic("failed live-source fallback")
				}
				s.Background(RGB(0x335577))
			}), TextField("field", "").Bind(&value).Width(200), Image(data).ID("image"))
	})
	h := NewHeadless(root, HeadlessOptions{verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	var before repaintFrameSnapshot
	var oldPixels []byte
	h.do(func() {
		before = snapshotRepaintFrame(h.w.presented)
		oldPixels = slices.Clone(before.original.scene.Images[0].Src.Pix)
		value.Set("new value")
		data.Update(liveRepaintPixels(45, 15, 200))
		fail = true
		h.w.state("root/button").setHovered(true)
		h.w.markPaintState("root/button")
	})
	if len(h.Errors()) != 1 {
		t.Fatalf("failed frame errors: %v", h.Errors())
	}
	h.do(func() {
		if h.w.presented != before.original || h.w.presented.byID.get("root/field").value != "before" {
			t.Error("failed frame replaced the presented binding snapshot")
		}
		if !slices.Equal(h.w.presented.scene.Images[0].Src.Pix, oldPixels) {
			t.Error("image replacement changed the retained scene's pixels")
		}
		assertRepaintSnapshot(t, before)
	})
}

func TestRepaintLiveImageChangedByStyle(t *testing.T) {
	data := NewImage(liveRepaintPixels(20, 30, 10))
	calls := 0
	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().AlignItems(Start).Child(
			Button("button", "Hover").Transition(0).HoverStyle(func(s *Style) {
				calls++
				data.Update(liveRepaintPixels(45, 15, 200))
				s.Background(RGB(0x335577))
			}), Image(data).ID("image"))
	})
	h := NewHeadless(root, HeadlessOptions{verifyIncremental: true})
	defer h.Close()
	if err := h.Hover("root/button"); err != nil {
		t.Fatal(err)
	}
	assertStateRepaint(t, h, false)
	h.do(func() {
		n := h.w.presented.byID.get("root/image")
		if calls != 1 || n.bounds.Width != 45 || n.bounds.Height != 15 {
			t.Fatalf("fallback repeated the callback or missed its live image change: calls=%d bounds=%v", calls, n.bounds)
		}
	})
}

func TestRepaintLiveImageInPassThroughLayer(t *testing.T) {
	data := NewImage(liveRepaintPixels(20, 30, 10))
	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().AlignItems(Start).Child(
			Button("button", "Hover").Transition(0),
			Anchored(Div().ID("layer").Child(Image(data).ID("image"))).Position(100, 100).PassThrough())
	})
	h := NewHeadless(root, HeadlessOptions{verifyIncremental: true})
	defer h.Close()
	if err := h.Hover("root/button"); err != nil {
		t.Fatal(err)
	}
	assertStateRepaint(t, h, true)
	h.do(func() {
		data.Update(liveRepaintPixels(45, 15, 200))
		h.w.state("root/button").setPressed(true)
		h.w.markPaintState("root/button")
	})
	assertStateRepaint(t, h, false)
	h.do(func() {
		f := h.w.presented
		if len(f.scene.Images) != 1 || f.scene.Images[0].Key != data.key || f.scene.Images[0].Version != data.version {
			t.Error("pass-through layer retained stale image data")
		}
	})
}

func TestRepaintFieldBackgroundTransition(t *testing.T) {
	value := "field"
	target := RGB(0x335577)
	root := newView(func(cx *Cx) Element {
		return TextField("field", value).OnChange(func(_ *Cx, s string) { value = s }).Width(200).Transition(160 * time.Millisecond).
			HoverStyle(func(s *Style) { s.Background(target) })
	})
	h := NewHeadless(root, HeadlessOptions{ManualClock: true, verifyIncremental: true})
	defer h.Close()
	plat := &fakeWindow{}
	// A fake platform has no refresh pacing. Drive one production frame per
	// clock step, then discard its request for the next native refresh so the
	// headless pump cannot spin at the frozen manual clock.
	drive := func(change func(*windowRuntime)) {
		h.do(func() {
			w := h.w
			w.plat = plat
			change(w)
			w.produceFrame(true)
			w.plat = nil
			w.needsFrame, w.paintOnly, w.repaint, w.animOnly = false, false, false, false
			w.paintIDs = nil
		})
	}
	bgOf := func(f *frame) Color {
		n := f.byID.get("field")
		if s, ok := f.paintOverrides[n]; ok {
			return s.bg
		}
		return n.style.bg
	}
	drive(func(w *windowRuntime) { w.setFocus("field", true) })
	var initial Color
	h.do(func() { initial = bgOf(h.w.presented) })
	drive(func(w *windowRuntime) {
		w.state("field").setHovered(true)
		w.markPaintState("field")
	})
	assertStateRepaint(t, h, true)
	var prev Color
	h.do(func() { prev = bgOf(h.w.presented) })
	for _, elapsed := range []time.Duration{40 * time.Millisecond, 200 * time.Millisecond} {
		drive(func(w *windowRuntime) {
			*w.app.clock = w.app.clock.Add(elapsed)
			w.stepAnimation()
		})
		assertStateRepaint(t, h, true)
		h.do(func() {
			got := bgOf(h.w.presented)
			if got == prev && got == initial {
				t.Error("field background animation did not advance")
			}
			prev = got
		})
	}
	h.do(func() {
		if got := bgOf(h.w.presented); got != target {
			t.Errorf("field background transition = %v, want %v", got, target)
		}
	})
}
