package ui

import (
	"image"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

type incrementalHostWindow struct {
	fakeWindow
	snapshot      platform.HostImage
	snapshotCalls int
	syncs         int
	commands      int
}

func (*incrementalHostWindow) SupportsHost(kind platform.HostKind) bool {
	return kind == platform.HostWebView
}

func (w *incrementalHostWindow) HostSnapshot(string) platform.HostImage {
	w.snapshotCalls++
	return w.snapshot
}

func (w *incrementalHostWindow) SyncHosts([]platform.HostSpec) { w.syncs++ }
func (w *incrementalHostWindow) HostCommand(string, any) error {
	w.commands++
	return nil
}

func TestWebViewSnapshotRegionOracle(t *testing.T) {
	for _, tc := range []struct {
		name             string
		repaint, covered bool
	}{
		{"full-live", false, false}, {"full-snapshot", false, true},
		{"repaint-live", true, false}, {"repaint-snapshot", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := NewHeadless(newView(func(cx *Cx) Element {
				d := Div().ID("root").Column().Size(200).
					Child(WebView("wv").Width(160).Height(120))
				if tc.covered {
					d.Child(Anchored(Div().Size(30).Background(RGB(0x223344))).Position(10, 10))
				}
				return d
			}), HeadlessOptions{Width: 200, Height: 200, verifyIncremental: true})
			defer h.Close()
			noErrors(t, h)
			fw := &incrementalHostWindow{
				snapshot: platform.HostImage{Pixels: image.NewRGBA(image.Rect(0, 0, 40, 30))},
			}
			h.do(func() {
				h.w.plat = fw
				h.w.markDirty()
			})
			noErrors(t, h)
			if fw.snapshotCalls != 1 {
				t.Fatalf("baseline snapshot calls = %d, want 1", fw.snapshotCalls)
			}
			wantMode := platform.HostLive
			if tc.covered {
				wantMode = platform.HostSnapshot
			}
			if spec, _ := h.hostSpec("root/wv"); spec.Mode != wantMode {
				t.Fatalf("host mode = %v, want %v", spec.Mode, wantMode)
			}
			var retained repaintFrameSnapshot
			h.do(func() { retained = snapshotRepaintFrame(h.w.presented) })
			pixels := fw.snapshot.Pixels
			for _, input := range []platform.HostImage{
				{Pixels: pixels, Region: platform.Rect{X: 10, Y: 20, W: 40, H: 30}},
				{Region: platform.Rect{X: 10, Y: 20, W: 40, H: 30}},
				{Pixels: pixels},
				{Pixels: pixels, Region: platform.Rect{X: 7, Y: 9, W: 50, H: 35}},
			} {
				region := input.Region
				beforeCalls := fw.snapshotCalls
				var paintErr error
				h.do(func() {
					fw.snapshot = input
					if tc.repaint {
						// D200 uses the same oracle after painting shared nodes.
						var f *frame
						var accepted bool
						var fallback repaintFallback
						f, accepted, paintErr = h.w.repaintFrame(&fallback)
						if paintErr == nil && accepted {
							h.w.commit(f)
						} else if paintErr == nil && !accepted {
							f, paintErr = h.w.buildFrameWithFallback(fallback)
							if paintErr == nil {
								h.w.commit(f)
							}
						}
					} else {
						h.w.hostEvent("root/wv", platform.WebViewEvent{Kind: platform.WebViewEventSnapshot})
					}
				})
				if paintErr != nil {
					t.Fatal(paintErr)
				}
				noErrors(t, h)
				if got := fw.snapshotCalls - beforeCalls; got != 1 {
					t.Fatalf("region %+v: snapshot calls = %d, want 1", region, got)
				}
				h.do(func() {
					f := h.w.presented
					if input.Pixels == nil {
						if len(f.scene.Images) != 0 {
							t.Error("an empty snapshot kept the previous image")
						}
						if tc.covered != (len(f.scene.Glyphs) > 0) {
							t.Error("an empty snapshot did not preserve Live/placeholder behavior")
						}
						return
					}
					box := f.byID.get("root/wv").contentBox()
					want := scene.Rect{X: box.X, Y: box.Y, W: box.Width, H: box.Height}
					if !region.Empty() {
						want = scene.Rect{X: box.X + region.X, Y: box.Y + region.Y, W: region.W, H: region.H}
					}
					if len(f.scene.Images) != 1 || f.scene.Images[0].Bounds != want {
						t.Errorf("region %+v: images = %+v, want bounds %+v", region, f.scene.Images, want)
					}
				})
				assertRepaintSnapshot(t, retained)
			}
		})
	}
}

func TestWebViewIncrementalLiveHover(t *testing.T) {
	styleCalls := 0
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(
			Button("button", "Hover").Transition(0).HoverStyle(func(s *Style) {
				styleCalls++
				s.Background(RGB(0x335577))
			}), WebView("wv").Width(180).Height(120))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 240, Height: 220, verifyIncremental: true})
	defer h.Close()
	fw := &incrementalHostWindow{}
	h.do(func() {
		h.w.plat = fw
		h.w.lastHosts = nil
		h.w.markDirty()
	})
	noErrors(t, h)
	beforeSpecs := h.hostSpecs()
	if len(beforeSpecs) != 1 || beforeSpecs[0].Mode != platform.HostLive {
		t.Fatalf("initial host specs = %+v", beforeSpecs)
	}
	beforeSyncs, beforeCommands := fw.syncs, fw.commands
	var layouts, renders int
	var retained repaintFrameSnapshot
	h.do(func() {
		layouts, renders = h.w.layouts, h.w.renders
		retained = snapshotRepaintFrame(h.w.presented)
	})
	if err := h.Hover("root/button"); err != nil {
		t.Fatal(err)
	}
	assertStateRepaint(t, h, false)
	h.do(func() {
		if h.w.layouts <= layouts || h.w.renders != renders {
			t.Errorf("Live host hover did not rebuild cached elements: layouts %d->%d renders %d->%d", layouts, h.w.layouts, renders, h.w.renders)
		}
	})
	if got := h.hostSpecs(); !slices.Equal(got, beforeSpecs) {
		t.Errorf("hover changed host specs: %+v -> %+v", beforeSpecs, got)
	}
	if styleCalls != 1 || fw.syncs != beforeSyncs || fw.commands != beforeCommands {
		t.Errorf("hover repeated effects: styles=%d syncs=%d->%d commands=%d->%d", styleCalls, beforeSyncs, fw.syncs, beforeCommands, fw.commands)
	}
	assertRepaintSnapshot(t, retained)
}

func TestWebViewIncrementalTooltip(t *testing.T) {
	h := NewHeadless(newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(
			Button("help", "Help").Width(100).Height(30).Transition(0).Tooltip("Tooltip over the native host"),
			WebView("wv").Width(220).Height(140))
	}), HeadlessOptions{Width: 260, Height: 240, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	live, _ := h.hostSpec("root/wv")
	if live.Mode != platform.HostLive {
		t.Fatalf("initial mode = %v", live.Mode)
	}
	if err := h.Hover("root/help"); err != nil {
		t.Fatal(err)
	}
	h.do(func() {
		// Exercise the real tooltip builder without waiting for its wall clock timer.
		h.w.tipGen++
		h.w.setTooltip("root/help")
		h.w.markDirty()
	})
	assertStateRepaint(t, h, false)
	shown, _ := h.hostSpec("root/wv")
	if shown.Mode != platform.HostSnapshot || shown.Occlude.Empty() || shown.Rect != live.Rect || shown.Clip != live.Clip || shown.Order != live.Order {
		t.Fatalf("tooltip host spec = %+v, initial %+v", shown, live)
	}
	h.do(func() {
		f := h.w.presented
		point := fromPlatformRect(shown.Occlude).Center()
		if n := f.hitTest(point); n == nil || n.id != "root/wv" {
			t.Errorf("tooltip intercepted host hit at %+v: %v", point, n)
		}
		h.w.hideTooltip()
	})
	assertStateRepaint(t, h, false)
	if hidden, _ := h.hostSpec("root/wv"); hidden != live {
		t.Errorf("closing tooltip did not restore Live host spec: %+v != %+v", hidden, live)
	}
}

func TestWebViewSnapshotMenuHoverFullFallback(t *testing.T) {
	h := NewHeadless(newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(
			Button("more", "More").Transition(0).Menu(
				MenuItem{ID: "first", Title: "First"}, MenuItem{ID: "second", Title: "Second"}),
			WebView("wv").Width(220).Height(180))
	}), HeadlessOptions{Width: 280, Height: 280, verifyIncremental: true})
	defer h.Close()
	h.do(func() { h.w.setHeadlessHostSnapshot("root/wv", image.NewRGBA(image.Rect(0, 0, 220, 180))) })
	if err := h.Click("root/more"); err != nil {
		t.Fatal(err)
	}
	noErrors(t, h)
	before := h.hostSpecs()
	if len(before) != 1 || before[0].Mode != platform.HostSnapshot || before[0].Occlude.Empty() {
		t.Fatalf("open menu host specs = %+v", before)
	}
	var images []scene.Image
	var retained repaintFrameSnapshot
	h.do(func() {
		images = slices.Clone(h.w.presented.scene.Images)
		retained = snapshotRepaintFrame(h.w.presented)
	})
	syncs := h.hostSyncCount()
	for _, id := range []string{"root/more/menu/first", "root/more/menu/second", "root/more/menu/first"} {
		var layouts int
		h.do(func() { layouts = h.w.layouts })
		if err := h.Hover(id); err != nil {
			t.Fatal(err)
		}
		assertStateRepaint(t, h, false)
		h.do(func() {
			if h.w.layouts <= layouts {
				t.Errorf("Snapshot menu hover skipped the required full build")
			}
			if len(images) != 1 || !slices.Equal(h.w.presented.scene.Images, images) {
				t.Error("Snapshot image, texture key, or geometry changed during menu hover")
			}
			assertRepaintSnapshot(t, retained)
		})
		if got := h.hostSpecs(); !slices.Equal(got, before) || h.hostSyncCount() != syncs {
			t.Errorf("menu hover changed host geometry or synchronization: %+v -> %+v", before, got)
		}
	}
}

func TestWebViewRenderCacheRebuildsHostSubtree(t *testing.T) {
	hostRenders, siblingRenders := 0, 0
	label := "before"
	// Count production renders only. Notify verification also renders twins
	// and rechecks reused views without updating the render cache.
	host := newView(func(cx *Cx) Element {
		if !cx.w.rechecking {
			hostRenders++
		}
		return Div().ID("host").Child(WebView("wv").Width(180).Height(120).URL("https://example.invalid"))
	})
	sibling := newView(func(cx *Cx) Element {
		if !cx.w.rechecking {
			siblingRenders++
		}
		return Text(label).ID("label")
	})
	h := NewHeadless(newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(Embed(host), Embed(sibling))
	}), HeadlessOptions{Width: 260, Height: 240, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	beforeSpecs, beforeCommands, beforeSyncs := h.hostSpecs(), h.hostCommands("root/host/wv"), h.hostSyncCount()
	var oldNode *node
	var oldHost *hostState
	var retained repaintFrameSnapshot
	h.do(func() {
		oldNode, oldHost = h.w.presented.byID.get("root/host/wv"), h.w.hosts["root/host/wv"]
		retained = snapshotRepaintFrame(h.w.presented)
	})
	update(h, sibling, func() { label = "after sibling notification" })
	assertStateRepaint(t, h, false)
	if hostRenders != 1 || siblingRenders != 2 {
		t.Errorf("Render calls: host=%d sibling=%d, want 1 and 2", hostRenders, siblingRenders)
	}
	h.do(func() {
		current := h.w.presented.byID.get("root/host/wv")
		if current == oldNode || current.nodeBuild == oldNode.nodeBuild {
			t.Error("WebView subtree reused construction data despite noViewReuse")
		}
		if h.w.hosts["root/host/wv"] != oldHost {
			t.Error("sibling notification replaced the native host instance")
		}
	})
	if !slices.Equal(h.hostSpecs(), beforeSpecs) || !reflect.DeepEqual(h.hostCommands("root/host/wv"), beforeCommands) || h.hostSyncCount() != beforeSyncs {
		t.Error("sibling notification changed host specs or repeated native host effects")
	}
	assertRepaintSnapshot(t, retained)
}

func TestIncrementalOracleComparesHostSpecs(t *testing.T) {
	h := NewHeadless(newView(func(cx *Cx) Element {
		return Div().ID("root").Child(WebView("wv").Width(160).Height(120))
	}), HeadlessOptions{verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	var original *frame
	h.do(func() { original = h.w.presented })
	for _, tc := range []struct {
		field  string
		mutate func(*platform.HostSpec)
	}{
		{"Rect.X", func(s *platform.HostSpec) { s.Rect.X++ }},
		{"Clip.W", func(s *platform.HostSpec) { s.Clip.W++ }},
		{"Mode", func(s *platform.HostSpec) { s.Mode = platform.HostSnapshot }},
		{"Order", func(s *platform.HostSpec) { s.Order++ }},
		{"Occlude.Y", func(s *platform.HostSpec) { s.Occlude.Y++ }},
	} {
		t.Run(tc.field, func(t *testing.T) {
			wrong := *original
			wrong.hostSpecs = slices.Clone(original.hostSpecs)
			tc.mutate(&wrong.hostSpecs[0])
			if err := compareFrames(&wrong, original); err == nil || !strings.Contains(err.Error(), "hostSpecs[0]."+tc.field) {
				t.Fatalf("HostSpec mismatch was not reported: %v", err)
			}
		})
	}
}

func TestWebViewCompositedIncrementalOracle(t *testing.T) {
	hostRenders, siblingRenders := 0, 0
	showOverlay, showModal := false, false
	label := "before"
	hostView := newView(func(cx *Cx) Element {
		hostRenders++
		return Div().ID("host").Child(
			WebView("wv").Width(180).Height(120).Radius(10).Opacity(0.9).URL("https://example.invalid"))
	})
	sibling := newView(func(cx *Cx) Element {
		siblingRenders++
		return Text(label).ID("label")
	})
	root := newView(func(cx *Cx) Element {
		d := Div().ID("root").Column().Size(280).
			Child(Button("btn", "Hover").Transition(0).HoverStyle(func(s *Style) { s.Background(RGB(0x335577)) })).
			Child(Embed(hostView), Embed(sibling))
		if showOverlay {
			d.Child(Anchored(Div().ID("pop").Size(60).Background(RGB(0x223344))).Position(20, 40))
		}
		if showModal {
			d.Child(Anchored(Div().ID("dlg").Modal().Size(100).Child(Button("ok", "OK"))).Position(40, 50))
		}
		return d
	})

	cw := newHeadlessCompositedWindow()
	bufs := [2]*image.RGBA{
		image.NewRGBA(image.Rect(0, 0, 180, 120)),
		image.NewRGBA(image.Rect(0, 0, 180, 120)),
	}
	h := NewHeadless(root, HeadlessOptions{
		Width: 280, Height: 280, verifyIncremental: true, verifyNotify: true, compositedHost: cw,
	})
	defer h.Close()
	noErrors(t, h)

	var retained repaintFrameSnapshot
	h.do(func() { retained = snapshotRepaintFrame(h.w.presented) })

	// Frame updates under verifyIncremental + verifyNotify call HostSnapshot once per frame
	// and never re-run view Render or trigger extra SyncHosts.
	beforeRenders := h.Renders()
	beforeSyncs := h.hostSyncCount()
	for i := range 3 {
		beforeCalls := cw.snapshotCalls
		h.emitHostFrame("root/host/wv", platform.HostImage{Pixels: bufs[i&1]})
		noErrors(t, h)
		if got := cw.snapshotCalls - beforeCalls; got != 1 {
			t.Fatalf("frame %d: snapshotCalls delta = %d, want 1", i, got)
		}
	}
	if h.Renders() != beforeRenders || h.hostSyncCount() != beforeSyncs {
		t.Fatalf("frame ticks re-rendered or re-synced: renders=%d->%d syncs=%d->%d",
			beforeRenders, h.Renders(), beforeSyncs, h.hostSyncCount())
	}

	// Overlay and modal keep composited host in HostLive with empty Occlude under oracle verification.
	update(h, root, func() { showOverlay = true })
	if spec, ok := h.hostSpec("root/host/wv"); !ok || spec.Mode != platform.HostLive || !spec.Occlude.Empty() {
		t.Fatalf("under overlay spec = %+v (ok=%v), want HostLive", spec, ok)
	}
	update(h, root, func() { showModal = true })
	if spec, ok := h.hostSpec("root/host/wv"); !ok || spec.Mode != platform.HostLive || !spec.Occlude.Empty() || spec.Focus {
		t.Fatalf("under modal spec = %+v (ok=%v), want HostLive unfocused", spec, ok)
	}
	update(h, root, func() { showOverlay, showModal = false, false })

	// Sibling view notification reuses hostView.Render while keeping the composited host instance.
	beforeSiblingRenders := h.Renders()
	update(h, sibling, func() { label = "after" })
	if h.Renders() != beforeSiblingRenders+1 || hostRenders == 0 || siblingRenders == 0 {
		t.Fatalf("sibling update renders: total=%d->%d hostCalls=%d siblingCalls=%d",
			beforeSiblingRenders, h.Renders(), hostRenders, siblingRenders)
	}
	assertRepaintSnapshot(t, retained)
	noErrors(t, h)
}
