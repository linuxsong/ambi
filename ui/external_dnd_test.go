package ui

import (
	"bytes"
	"fmt"
	"image/png"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestExternalDropTargetAndFormats(t *testing.T) {
	var log []string
	var lastOp DropOperation
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Padding(10).Gap(8).
			Child(Div().ID("outer").Width(240).Height(160).Padding(12).
				DragOverStyle(func(s *Style) { s.Background(RGB(0x112233)) }).
				OnExternalDrop(DataFormatFiles, func(cx *Cx, e ExternalDropEvent) bool {
					lastOp = e.Operation
					var names []string
					for _, f := range e.Data.Files {
						names = append(names, f.Path())
					}
					log = append(log, fmt.Sprintf("outer-files:%s@%.0f,%.0f", strings.Join(names, ","), e.X, e.Y))
					return true
				}).
				Child(Div().ID("inner").Width(120).Height(60).
					DragOverStyle(func(s *Style) { s.Background(RGB(0x445566)) }).
					OnExternalDrop(DataFormatURLs, func(cx *Cx, e ExternalDropEvent) bool {
						log = append(log, "inner-urls:"+strings.Join(e.Data.URLs, ","))
						return true
					}))).
			Child(Div().ID("plain").Width(240).Height(40))
	})

	h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 260, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	// Hovering over inner with Files skips inner (accepts URLs only) and highlights outer.
	innerCenter, err := h.center("root/outer/inner")
	if err != nil {
		t.Fatal(err)
	}
	op := h.DragExternalAt(innerCenter.X, innerCenter.Y, DataFormatFiles, DropCopy)
	if op != DropCopy {
		t.Fatalf("DragExternalAt(Files on inner) = %v, want DropCopy", op)
	}
	var outerBg, innerBg Color
	h.do(func() {
		outerBg = h.w.presented.effectiveStyle(h.w.presented.byID.get("root/outer")).bg
		innerBg = h.w.presented.effectiveStyle(h.w.presented.byID.get("root/outer/inner")).bg
	})
	if outerBg != RGB(0x112233) || innerBg == RGB(0x445566) {
		t.Fatalf("DragOverStyle mismatch: outer=%v inner=%v", outerBg, innerBg)
	}

	// Hovering over inner with Files|URLs (Linux text/uri-list) highlights inner,
	// but dropping actual Files resolves to outer (DataFormatFiles).
	op = h.DragExternalAt(innerCenter.X, innerCenter.Y, DataFormatFiles|DataFormatURLs, DropCopy)
	if op != DropCopy {
		t.Fatalf("DragExternalAt(Files|URLs on inner) = %v, want DropCopy", op)
	}
	h.do(func() {
		innerBg = h.w.presented.effectiveStyle(h.w.presented.byID.get("root/outer/inner")).bg
	})
	if innerBg != RGB(0x445566) {
		t.Fatalf("inner DragOverStyle not applied for URLs|Files: %v", innerBg)
	}

	op = h.DropExternalAt(innerCenter.X, innerCenter.Y, FilesPackage(LocalFile("/tmp/report.md")))
	if op != DropCopy {
		t.Fatalf("DropExternalAt(Files) = %v, want DropCopy", op)
	}
	if len(log) != 1 || !strings.HasPrefix(log[0], "outer-files:"+filepath.FromSlash("/tmp/report.md")+"@") {
		t.Fatalf("drop log = %v", log)
	}
	h.do(func() {
		outerBg = h.w.presented.effectiveStyle(h.w.presented.byID.get("root/outer")).bg
		innerBg = h.w.presented.effectiveStyle(h.w.presented.byID.get("root/outer/inner")).bg
	})
	if outerBg == RGB(0x112233) || innerBg == RGB(0x445566) {
		t.Fatalf("DragOverStyle lingered after drop: outer=%v inner=%v", outerBg, innerBg)
	}

	// Unsupported format or non-target returns DropNone.
	plainCenter, err := h.center("root/plain")
	if err != nil {
		t.Fatal(err)
	}
	if op := h.DragExternalAt(plainCenter.X, plainCenter.Y, DataFormatFiles, DropCopy); op != DropNone {
		t.Fatalf("DragExternalAt over plain = %v, want DropNone", op)
	}
	if op := h.DragExternalAt(innerCenter.X, innerCenter.Y, DataFormatText, DropCopy); op != DropNone {
		t.Fatalf("DragExternalAt(Text) = %v, want DropNone", op)
	}
	if op := h.DropExternalAt(innerCenter.X, innerCenter.Y, TextPackage("ignored")); op != DropNone {
		t.Fatalf("DropExternalAt(Text) = %v, want DropNone", op)
	}

	// Move-only file drags are rejected during hover without applying DragOverStyle.
	if op := h.DragExternalAt(innerCenter.X, innerCenter.Y, DataFormatFiles, DropMove); op != DropNone {
		t.Fatalf("DragExternalAt(Move-only Files) = %v, want DropNone", op)
	}
	h.do(func() {
		outerBg = h.w.presented.effectiveStyle(h.w.presented.byID.get("root/outer")).bg
		innerBg = h.w.presented.effectiveStyle(h.w.presented.byID.get("root/outer/inner")).bg
	})
	if outerBg == RGB(0x112233) || innerBg == RGB(0x445566) {
		t.Fatalf("Move-only hover applied DragOverStyle: outer=%v inner=%v", outerBg, innerBg)
	}

	// Headless.DropFiles uses FileHandle natively and rejects non-drop targets.
	log = nil
	lastOp = DropNone
	if err := h.DropFiles("root/outer", LocalFile("/tmp/one.txt"), LocalFile("/tmp/two.txt")); err != nil {
		t.Fatalf("DropFiles(outer) failed: %v", err)
	}
	if lastOp != DropCopy {
		t.Fatalf("OnExternalDrop e.Operation = %v, want DropCopy", lastOp)
	}
	if len(log) != 1 || !strings.HasPrefix(log[0], "outer-files:"+filepath.FromSlash("/tmp/one.txt")+","+filepath.FromSlash("/tmp/two.txt")+"@") {
		t.Fatalf("DropFiles log = %v", log)
	}
	if err := h.DropFiles("root/plain", LocalFile("/tmp/one.txt")); err == nil {
		t.Fatal("DropFiles(plain) unexpectedly succeeded")
	}
	noErrors(t, h)
}

func TestExternalDragOverNegotiationAndLeave(t *testing.T) {
	var events []string
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Padding(10).Gap(10).
			Child(Div().ID("a").Width(200).Height(80).
				OnExternalDragOver(func(cx *Cx, e ExternalDropEvent) DropOperation {
					if e.Leave {
						events = append(events, "a:leave")
						return DropNone
					}
					if e.Operation != DropNone {
						events = append(events, "unexpected-hover-op")
					}
					if e.Y < e.Height/2 {
						events = append(events, fmt.Sprintf("a:top:%.0f", e.Y))
						return DropMove
					}
					events = append(events, fmt.Sprintf("a:bot:%.0f", e.Y))
					return DropCopy
				}).
				OnExternalDrop(DataFormatText, func(cx *Cx, e ExternalDropEvent) bool {
					events = append(events, fmt.Sprintf("a:drop:%v", e.Operation))
					return true
				})).
			Child(Div().ID("b").Width(200).Height(40).
				OnExternalDrop(DataFormatFiles, func(cx *Cx, e ExternalDropEvent) bool {
					events = append(events, "b:drop")
					return true
				}))
	})

	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 220, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	aTop := Point{X: 50, Y: 20}
	aBot := Point{X: 50, Y: 70}
	bMid, err := h.center("root/b")
	if err != nil {
		t.Fatal(err)
	}

	// On top half of a, callback asks for DropMove, masked to DropNone when source allows only DropCopy.
	if op := h.DragExternalAt(aTop.X, aTop.Y, DataFormatText, DropCopy); op != DropNone {
		t.Fatalf("masked DragExternalAt = %v, want DropNone", op)
	}
	// Dropping when OnExternalDragOver returned DropNone must not call onDrop.
	if op := h.DropExternalAt(aTop.X, aTop.Y, TextPackage("ignored")); op != DropNone {
		t.Fatalf("DropExternalAt rejected op = %v, want DropNone", op)
	}

	// Re-enter top with DropMove|DropCopy -> DropMove (non-file explicit callback),
	// move to bottom -> DropCopy, switch to b with DropLink/DropMove -> rejected (default Copy-only),
	// then Copy on b -> accepted.
	if op := h.DragExternalAt(aTop.X, aTop.Y, DataFormatText, DropMove|DropCopy); op != DropMove {
		t.Fatalf("aTop op = %v, want DropMove", op)
	}
	if op := h.DragExternalAt(aBot.X, aBot.Y, DataFormatText, DropMove|DropCopy); op != DropCopy {
		t.Fatalf("aBot op = %v, want DropCopy", op)
	}
	if op := h.DragExternalAt(bMid.X, bMid.Y, DataFormatFiles, DropLink); op != DropNone {
		t.Fatalf("bMid default op with DropLink = %v, want DropNone", op)
	}
	if op := h.DragExternalAt(bMid.X, bMid.Y, DataFormatFiles, DropMove); op != DropNone {
		t.Fatalf("bMid default op with DropMove = %v, want DropNone", op)
	}
	if op := h.DragExternalAt(bMid.X, bMid.Y, DataFormatFiles, DropCopy|DropMove); op != DropCopy {
		t.Fatalf("bMid default op with DropCopy|DropMove = %v, want DropCopy", op)
	}
	h.LeaveExternalDrag()

	// Enter a again and drop on bottom -> leaves a, then calls a:drop with Operation=DropCopy.
	if op := h.DragExternalAt(aBot.X, aBot.Y, DataFormatText, DropCopy); op != DropCopy {
		t.Fatalf("re-enter aBot = %v, want DropCopy", op)
	}
	if op := h.DropExternalAt(aBot.X, aBot.Y, TextPackage("ok")); op != DropCopy {
		t.Fatalf("drop on aBot = %v, want DropCopy", op)
	}

	want := "a:top:10,a:leave,a:top:10,a:bot:60,a:leave,a:bot:60,a:leave,a:drop:2"
	if got := strings.Join(events, ","); got != want {
		t.Fatalf("events\n got %s\nwant %s", got, want)
	}
}

func TestExternalDropGuardsAndMutualExclusion(t *testing.T) {
	t.Run("missing ID error", func(t *testing.T) {
		v := newView(func(*Cx) Element {
			return Div().OnExternalDrop(DataFormatFiles, func(*Cx, ExternalDropEvent) bool { return true })
		})
		h := NewHeadless(v, HeadlessOptions{})
		defer h.Close()
		errs := h.Errors()
		if len(errs) == 0 || !strings.Contains(errs[0].Error(), "needs an ID") {
			t.Fatalf("errors = %v, want needs an ID", errs)
		}
	})

	t.Run("presentational child error", func(t *testing.T) {
		v := newView(func(*Cx) Element {
			p := Div().ID("pres")
			p.presentational = true
			return p.Child(Div().ID("drop").OnExternalDrop(DataFormatFiles, func(*Cx, ExternalDropEvent) bool { return true }))
		})
		h := NewHeadless(v, HeadlessOptions{})
		defer h.Close()
		errs := h.Errors()
		if len(errs) == 0 || !strings.Contains(errs[0].Error(), "takes input") {
			t.Fatalf("errors = %v, want takes input", errs)
		}
	})

	t.Run("Draggable and ExternalDraggable mutual exclusion hook", func(t *testing.T) {
		v := newView(func(*Cx) Element {
			d := Div().ID("both").Draggable("item")
			d.ensureExtDnD().hasDragSource = true
			return d
		})
		h := NewHeadless(v, HeadlessOptions{})
		defer h.Close()
		errs := h.Errors()
		if len(errs) == 0 || !strings.Contains(errs[0].Error(), "cannot combine Draggable and ExternalDraggable") {
			t.Fatalf("errors = %v, want Draggable/ExternalDraggable conflict", errs)
		}
	})

	t.Run("disabled and modal blocked", func(t *testing.T) {
		drops := 0
		modalOpen := false
		v := newView(func(*Cx) Element {
			root := Div().ID("root").Column().
				Child(Div().ID("disabled").Width(100).Height(50).Disabled(true).
					OnExternalDrop(DataFormatFiles, func(*Cx, ExternalDropEvent) bool { drops++; return true })).
				Child(Div().ID("target").Width(100).Height(50).
					OnExternalDrop(DataFormatFiles, func(*Cx, ExternalDropEvent) bool { drops++; return true }))
			if modalOpen {
				root.Child(Dialog("dlg").Title("Modal").Confirm("OK", nil))
			}
			return root
		})
		h := NewHeadless(v, HeadlessOptions{Width: 240, Height: 200})
		defer h.Close()

		dp, _ := h.center("root/disabled")
		if op := h.DragExternalAt(dp.X, dp.Y, DataFormatFiles, DropCopy); op != DropNone {
			t.Fatalf("disabled target op = %v, want DropNone", op)
		}
		tp, _ := h.center("root/target")
		if op := h.DragExternalAt(tp.X, tp.Y, DataFormatFiles, DropCopy); op != DropCopy {
			t.Fatalf("enabled target op = %v, want DropCopy", op)
		}
		h.LeaveExternalDrag()

		update(h, v, func() { modalOpen = true })
		if op := h.DragExternalAt(tp.X, tp.Y, DataFormatFiles, DropCopy); op != DropNone {
			t.Fatalf("modal-blocked target op = %v, want DropNone", op)
		}
		if drops != 0 {
			t.Fatalf("unexpected drops = %d", drops)
		}
	})
}

func TestExternalDropAutoScrollCancelsInternalAndPlatformHandler(t *testing.T) {
	var drops []string
	var internalDrops int
	v := newView(func(*Cx) Element {
		col := Div().ID("col").Column().Width(200).Height(100).OverflowYScroll()
		for i := range 20 {
			name := fmt.Sprintf("r%d", i)
			col.Child(Div().ID(name).Height(30).Shrink(0).
				Draggable(name).
				OnDrop(func(*Cx, DropEvent) { internalDrops++ }).
				OnExternalDrop(DataFormatFiles, func(cx *Cx, e ExternalDropEvent) bool {
					drops = append(drops, fmt.Sprintf("%s:%s", name, e.Data.Files[0].Path()))
					return true
				}))
		}
		return Div().ID("root").Child(col)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 260, Height: 200, ManualClock: true})
	defer h.Close()
	noErrors(t, h)

	// Start an internal drag, then enter with an external drag: internal drag must cancel cleanly.
	if err := h.StartDrag("root/col/r0"); err != nil {
		t.Fatal(err)
	}
	b, err := h.bounds("root/col")
	if err != nil {
		t.Fatal(err)
	}
	edge := Point{X: b.X + 50, Y: b.Y + b.Height - 2}
	var op platform.DragOperation
	h.do(func() {
		op = (*platformHandler)(h.w).ExternalDrag(nil, platform.ExternalDragEvent{
			Kind:    platform.ExternalDragMove,
			X:       edge.X,
			Y:       edge.Y,
			Formats: platform.ClipboardFiles,
			Allowed: platform.DragCopy,
		})
	})
	if op != platform.DragCopy {
		t.Fatalf("platformHandler ExternalDragMove = %v, want DragCopy", op)
	}
	var internalStillActive bool
	h.do(func() {
		if st := h.w.states["root/col/r0"]; st != nil && st.dragging {
			internalStillActive = true
		}
	})
	if internalStillActive {
		t.Fatal("internal dragging state remained active after external drag entered")
	}

	for range 8 {
		h.Advance(50 * time.Millisecond)
	}
	var scrollY float32
	h.do(func() { scrollY = h.w.states["root/col"].scroll.Y })
	if scrollY <= 50 {
		t.Fatalf("external drag did not auto-scroll container: scrollY=%v", scrollY)
	}

	h.do(func() {
		op = (*platformHandler)(h.w).ExternalDrag(nil, platform.ExternalDragEvent{
			Kind:    platform.ExternalDragDrop,
			X:       edge.X,
			Y:       edge.Y,
			Formats: platform.ClipboardFiles,
			Allowed: platform.DragCopy,
			Data:    platform.ClipboardData{Files: []string{"/tmp/scrolled.txt"}},
		})
	})
	if op != platform.DragCopy {
		t.Fatalf("platformHandler ExternalDragDrop = %v, want DragCopy", op)
	}
	if internalDrops != 0 {
		t.Fatalf("internalDrops = %d, want 0", internalDrops)
	}
	if len(drops) != 1 || strings.HasPrefix(drops[0], "r0:") || !strings.HasSuffix(drops[0], ":"+filepath.FromSlash("/tmp/scrolled.txt")) {
		t.Fatalf("drops after auto-scroll = %v, want scrolled row > r0", drops)
	}
}

func TestExternalDropRejectionAndCopyPriority(t *testing.T) {
	acceptDrop := false
	hoverCalls := 0
	var seenOps []DropOperation
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Padding(10).Gap(8).
			Child(Div().ID("files").Width(200).Height(50).
				DragOverStyle(func(s *Style) { s.Background(RGB(0x112233)) }).
				OnExternalDragOver(func(cx *Cx, e ExternalDropEvent) DropOperation {
					hoverCalls++
					// Even if callback returns Move|Copy, files restrict to Copy-only.
					return DropMove | DropCopy
				}).
				OnExternalDrop(DataFormatFiles, func(cx *Cx, e ExternalDropEvent) bool {
					seenOps = append(seenOps, e.Operation)
					return acceptDrop
				})).
			Child(Div().ID("text").Width(200).Height(50).
				OnExternalDragOver(func(cx *Cx, e ExternalDropEvent) DropOperation {
					return DropMove | DropCopy
				}).
				OnExternalDrop(DataFormatText, func(cx *Cx, e ExternalDropEvent) bool {
					seenOps = append(seenOps, e.Operation)
					return true
				}))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 260, Height: 180, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	fp, _ := h.center("root/files")
	// Move-only file hover does not invoke OnExternalDragOver or accept drop.
	if op := h.DragExternalAt(fp.X, fp.Y, DataFormatFiles, DropMove); op != DropNone {
		t.Fatalf("Move-only file hover = %v, want DropNone", op)
	}
	if hoverCalls != 0 {
		t.Fatalf("OnExternalDragOver called %d times on Move-only file drag, want 0", hoverCalls)
	}
	if op := h.DropExternalAt(fp.X, fp.Y, FilesPackage(LocalFile("/tmp/reject.txt"))); op != DropNone {
		t.Fatalf("Move-only file drop = %v, want DropNone", op)
	}

	// Copy|Move negotiates Copy, but returning false from OnExternalDrop yields DropNone.
	if op := h.DragExternalAt(fp.X, fp.Y, DataFormatFiles, DropCopy|DropMove); op != DropCopy {
		t.Fatalf("Copy|Move file hover = %v, want DropCopy", op)
	}
	if op := h.DropExternalAt(fp.X, fp.Y, FilesPackage(LocalFile("/tmp/fail.txt"))); op != DropNone {
		t.Fatalf("rejected DropExternalAt = %v, want DropNone", op)
	}
	if err := h.DropFiles("root/files", LocalFile("/tmp/fail.txt")); err == nil {
		t.Fatal("DropFiles succeeded when OnExternalDrop returned false")
	}

	var platOp platform.DragOperation
	h.do(func() {
		platOp = (*platformHandler)(h.w).ExternalDrag(nil, platform.ExternalDragEvent{
			Kind:    platform.ExternalDragDrop,
			X:       fp.X,
			Y:       fp.Y,
			Formats: platform.ClipboardFiles,
			Allowed: platform.DragCopy | platform.DragMove,
			Data:    platform.ClipboardData{Files: []string{"/tmp/fail.txt"}},
		})
	})
	if platOp != platform.DragNone {
		t.Fatalf("platformHandler ExternalDragDrop on rejected drop = %v, want DragNone", platOp)
	}

	// Returning true commits DropCopy.
	acceptDrop = true
	if err := h.DropFiles("root/files", LocalFile("/tmp/ok.txt")); err != nil {
		t.Fatalf("DropFiles accepted failed: %v", err)
	}

	// Non-file target returning DropMove|DropCopy resolves non-destructive DropCopy first.
	tp, _ := h.center("root/text")
	if op := h.DragExternalAt(tp.X, tp.Y, DataFormatText, DropCopy|DropMove); op != DropCopy {
		t.Fatalf("text hover DropCopy|DropMove = %v, want DropCopy", op)
	}
	if op := h.DropExternalAt(tp.X, tp.Y, TextPackage("hello")); op != DropCopy {
		t.Fatalf("text drop = %v, want DropCopy", op)
	}
	if len(seenOps) != 5 || seenOps[len(seenOps)-1] != DropCopy || seenOps[len(seenOps)-2] != DropCopy {
		t.Fatalf("seenOps = %v", seenOps)
	}
}

func TestExternalDropRichFormatsAndLimits(t *testing.T) {
	var gotRich ExternalDropEvent
	var gotCustom ExternalDropEvent
	var richDrops, customDrops int
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Padding(10).Gap(8).
			Child(Div().ID("rich").Width(220).Height(60).
				OnExternalDragOver(func(cx *Cx, e ExternalDropEvent) DropOperation {
					return e.Allowed
				}).
				OnExternalDrop(DataFormatHTML|DataFormatImage|DataFormatURLs, func(cx *Cx, e ExternalDropEvent) bool {
					richDrops++
					gotRich = e
					return true
				})).
			Child(Div().ID("custom").Width(220).Height(60).
				OnExternalDrop(DataFormatCustom, func(cx *Cx, e ExternalDropEvent) bool {
					customDrops++
					gotCustom = e
					return true
				}))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 260, Height: 200, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	rp, _ := h.center("root/rich")
	cp, _ := h.center("root/custom")

	// Multi-format platform drop decodes PNG bytes and filters out unselected Text/Custom/Files.
	var pngBuf bytes.Buffer
	srcImg := testImage(3, 2)
	if err := png.Encode(&pngBuf, srcImg); err != nil {
		t.Fatal(err)
	}
	var platOp platform.DragOperation
	h.do(func() {
		platOp = (*platformHandler)(h.w).ExternalDrag(nil, platform.ExternalDragEvent{
			Kind:    platform.ExternalDragDrop,
			X:       rp.X,
			Y:       rp.Y,
			Formats: platform.ClipboardText | platform.ClipboardHTML | platform.ClipboardImage | platform.ClipboardURLs | platform.ClipboardCustom,
			Allowed: platform.DragMove | platform.DragLink,
			Data: platform.ClipboardData{
				Text:       "plain",
				HTML:       "<b>rich</b>",
				ImageBytes: pngBuf.Bytes(),
				ImageType:  "image/png",
				URLs:       []string{"https://example.org"},
				Custom:     map[string][]byte{"application/x-node": []byte("payload")},
			},
		})
	})
	if platOp != platform.DragLink || richDrops != 1 {
		t.Fatalf("rich platform drop = (op=%v, count=%d), want (DragLink, 1)", platOp, richDrops)
	}
	if gotRich.Data.HTML != "<b>rich</b>" || gotRich.Data.Text != "" || len(gotRich.Data.Custom) != 0 ||
		!reflect.DeepEqual(gotRich.Data.URLs, []string{"https://example.org"}) {
		t.Fatalf("filtered rich drop payload = %+v", gotRich.Data)
	}
	sameImage(t, gotRich.Data.Image, srcImg)

	// Custom-only external drag hover and drop via Headless.
	if op := h.DragExternalAt(cp.X, cp.Y, DataFormatCustom, DropCopy); op != DropCopy {
		t.Fatalf("DragExternalAt(Custom) = %v, want DropCopy", op)
	}
	if op := h.DropExternalAt(cp.X, cp.Y, DataPackage{
		Text:   "ignored",
		Custom: map[string][]byte{"com.example.node": []byte("abc")},
	}); op != DropCopy || customDrops != 1 || string(gotCustom.Data.Custom["com.example.node"]) != "abc" || gotCustom.Data.Text != "" {
		t.Fatalf("DropExternalAt(Custom) = (op=%v, count=%d, data=%+v)", op, customDrops, gotCustom.Data)
	}

	// Oversized HTML or invalid custom key drops are rejected cleanly.
	if op := h.DropExternalAt(rp.X, rp.Y, HTMLPackage(strings.Repeat("h", platform.MaxDataPackageBytes+1), "")); op != DropNone {
		t.Fatalf("oversized HTML drop = %v, want DropNone", op)
	}
	if op := h.DropExternalAt(cp.X, cp.Y, DataPackage{Custom: map[string][]byte{"bad key": []byte("1")}}); op != DropNone {
		t.Fatalf("invalid custom key drop = %v, want DropNone", op)
	}
	if op := h.DropExternalAt(cp.X, cp.Y, DataPackage{Custom: map[string][]byte{"application/x-big": make([]byte, platform.MaxDataPackageBytes+1)}}); op != DropNone {
		t.Fatalf("oversized Custom drop = %v, want DropNone", op)
	}
	if richDrops != 1 || customDrops != 1 {
		t.Fatalf("rejected drops fired handlers: rich=%d custom=%d", richDrops, customDrops)
	}

	// Mixed Files + Text + invalid-Custom package targeting Text-only child permits DropMove
	// without being aborted by the unselected Files or invalid Custom payload.
	var textDrops int
	var gotText ExternalDropEvent
	vMixed := newView(func(cx *Cx) Element {
		return Div().ID("root").Width(200).Height(100).
			Child(Div().ID("textonly").Width(200).Height(100).
				OnExternalDragOver(func(cx *Cx, e ExternalDropEvent) DropOperation {
					return e.Allowed
				}).
				OnExternalDrop(DataFormatText, func(cx *Cx, e ExternalDropEvent) bool {
					textDrops++
					gotText = e
					return true
				}))
	})
	hm := NewHeadless(vMixed, HeadlessOptions{Width: 200, Height: 100, verifyIncremental: true})
	defer hm.Close()
	tp, _ := hm.center("root/textonly")
	mixedHover := hm.DragExternalAt(tp.X, tp.Y, DataFormatFiles|DataFormatText|DataFormatCustom, DropMove)
	if mixedHover != DropMove {
		t.Fatalf("mixed Files+Text hover on Text target = %v, want DropMove", mixedHover)
	}
	mixedDrop := hm.DropExternalAt(tp.X, tp.Y, DataPackage{
		Text:   "allowed text",
		Files:  []FileHandle{LocalFile("/tmp/unused-mixed-file.txt")},
		Custom: map[string][]byte{"bad key": []byte("ignored")},
	})
	if mixedDrop != DropMove || textDrops != 1 || gotText.Data.Text != "allowed text" {
		t.Fatalf("mixed Files+Text drop = (op=%v, count=%d, data=%+v)", mixedDrop, textDrops, gotText.Data)
	}

	// External 0-byte custom representation accompanying Text must not abort a Text+Custom target.
	var customTextDrops int
	var gotCustomText ExternalDropEvent
	vBoth := newView(func(cx *Cx) Element {
		return Div().ID("root").Width(200).Height(100).
			Child(Div().ID("both").Width(200).Height(100).
				OnExternalDrop(DataFormatText|DataFormatCustom, func(cx *Cx, e ExternalDropEvent) bool {
					customTextDrops++
					gotCustomText = e
					return true
				}))
	})
	hb := NewHeadless(vBoth, HeadlessOptions{Width: 200, Height: 100, verifyIncremental: true})
	defer hb.Close()
	bp, _ := hb.center("root/both")
	_ = hb.DragExternalAt(bp.X, bp.Y, DataFormatText|DataFormatCustom, DropCopy)
	if op := hb.DropExternalAt(bp.X, bp.Y, DataPackage{
		Text:   "text survives 0-byte custom",
		Custom: map[string][]byte{"application/x-zero": {}},
	}); op != DropCopy || customTextDrops != 1 || gotCustomText.Data.Text != "text survives 0-byte custom" || len(gotCustomText.Data.Custom) != 0 {
		t.Fatalf("0-byte custom drop = (op=%v, count=%d, data=%+v)", op, customTextDrops, gotCustomText.Data)
	}

	// Dropping ONLY a 0-byte custom payload leaves an empty package and is rejected with DropNone.
	_ = hb.DragExternalAt(bp.X, bp.Y, DataFormatCustom, DropCopy)
	if op := hb.DropExternalAt(bp.X, bp.Y, DataPackage{
		Custom: map[string][]byte{"application/x-zero-only": {}},
	}); op != DropNone || customTextDrops != 1 {
		t.Fatalf("0-byte custom-only drop = (op=%v, count=%d), want (DropNone, 1)", op, customTextDrops)
	}
}

type dndCloseFileHandle struct {
	fakeFileHandle
	path   string
	closed int
}

func (f *dndCloseFileHandle) Path() string { return f.path }
func (f *dndCloseFileHandle) Close() error {
	f.closed++
	return nil
}

func TestExternalDropVisibilityGPUFatalAndReentrancy(t *testing.T) {
	var leaves, drops, overCalls int
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Width(200).Height(120).
			Child(Div().ID("target").Width(200).Height(120).
				OnExternalDragOver(func(cx *Cx, e ExternalDropEvent) DropOperation {
					if e.Leave {
						leaves++
						return DropNone
					}
					overCalls++
					return DropCopy
				}).
				OnExternalDrop(DataFormatFiles|DataFormatText, func(cx *Cx, e ExternalDropEvent) bool {
					drops++
					return true
				}))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 120, verifyIncremental: true})
	defer h.Close()
	pt, err := h.center("root/target")
	if err != nil {
		t.Fatal(err)
	}

	// 1. Window.Hide() cancels active hover (Leave: true) and blocks subsequent drags/drops.
	if op := h.DragExternalAt(pt.X, pt.Y, DataFormatFiles, DropCopy); op != DropCopy || overCalls != 1 || leaves != 0 {
		t.Fatalf("initial hover = (op=%v, over=%d, leaves=%d)", op, overCalls, leaves)
	}
	h.Run(func(*App) {
		h.Window().Hide()
	})
	if leaves != 1 {
		t.Fatalf("Window.Hide() leave count = %d, want 1", leaves)
	}
	if op := h.DragExternalAt(pt.X, pt.Y, DataFormatFiles, DropCopy); op != DropNone || overCalls != 1 {
		t.Fatalf("hidden DragExternalAt = (op=%v, over=%d), want (DropNone, 1)", op, overCalls)
	}
	hiddenFile := &dndCloseFileHandle{path: "/tmp/hidden.txt"}
	if op := h.DropExternalAt(pt.X, pt.Y, DataPackage{Files: []FileHandle{hiddenFile}}); op != DropNone || drops != 0 || hiddenFile.closed != 1 {
		t.Fatalf("hidden DropExternalAt = (op=%v, drops=%d, closed=%d), want (DropNone, 0, 1)", op, drops, hiddenFile.closed)
	}

	// 2. gpuStateFatal blocks DragExternalAt and DropExternalAt cleanly.
	hg := NewHeadless(v, HeadlessOptions{Width: 200, Height: 120, verifyIncremental: true})
	defer hg.Close()
	hg.do(func() {
		hg.app.gpuState = gpuStateFatal
	})
	if op := hg.DragExternalAt(pt.X, pt.Y, DataFormatText, DropCopy); op != DropNone || overCalls != 1 {
		t.Fatalf("gpuStateFatal DragExternalAt = (op=%v, over=%d), want (DropNone, 1)", op, overCalls)
	}
	fatalFile := &dndCloseFileHandle{path: "/tmp/fatal.txt"}
	if op := hg.DropExternalAt(pt.X, pt.Y, DataPackage{Files: []FileHandle{fatalFile}}); op != DropNone || drops != 0 || fatalFile.closed != 1 {
		t.Fatalf("gpuStateFatal DropExternalAt = (op=%v, drops=%d, closed=%d), want (DropNone, 0, 1)", op, drops, fatalFile.closed)
	}

	// 3. Reentrancy inside OnExternalDragOver(Leave: true) during DropExternalAt opening a modal
	//    dialog must abort OnExternalDrop, return DropNone, and close handles exactly once.
	var modalDrops, textOnlyDrops, modalLeaves, textOnlyLeaves int
	var openModalOnLeave bool
	vModalDrop := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Width(200).Height(200).
			Child(Div().ID("files").Width(200).Height(100).
				OnExternalDragOver(func(cx *Cx, e ExternalDropEvent) DropOperation {
					if e.Leave {
						modalLeaves++
						if openModalOnLeave {
							openModalOnLeave = false
							cx.App().OpenWindow(WindowOptions{
								Title:  "Modal",
								Parent: cx.Window(),
								Kind:   WindowKindDialog,
								Modal:  WindowModalityWindow,
							}, emptyView())
						}
						return DropNone
					}
					return DropCopy
				}).
				OnExternalDrop(DataFormatFiles|DataFormatText, func(cx *Cx, e ExternalDropEvent) bool {
					modalDrops++
					return true
				})).
			Child(Div().ID("textonly").Width(200).Height(100).
				OnExternalDragOver(func(cx *Cx, e ExternalDropEvent) DropOperation {
					if e.Leave {
						textOnlyLeaves++
						if openModalOnLeave {
							openModalOnLeave = false
							cx.App().OpenWindow(WindowOptions{
								Title:  "ModalText",
								Parent: cx.Window(),
								Kind:   WindowKindDialog,
								Modal:  WindowModalityWindow,
							}, emptyView())
						}
						return DropNone
					}
					return DropCopy
				}).
				OnExternalDrop(DataFormatText, func(cx *Cx, e ExternalDropEvent) bool {
					textOnlyDrops++
					return true
				}))
	})
	hm := NewHeadless(vModalDrop, HeadlessOptions{Width: 200, Height: 200, verifyIncremental: true})
	defer hm.Close()
	fp, _ := hm.center("root/files")
	_ = hm.DragExternalAt(fp.X, fp.Y, DataFormatFiles|DataFormatText, DropCopy)
	openModalOnLeave = true
	acceptedFile := &dndCloseFileHandle{path: "/tmp/reenter-accepted.txt"}
	if op := hm.DropExternalAt(fp.X, fp.Y, DataPackage{Files: []FileHandle{acceptedFile}, Text: "blocked"}); op != DropNone || modalDrops != 0 || modalLeaves != 1 || acceptedFile.closed != 1 || !hm.Blocked() {
		t.Fatalf("modal Leave reentry DropExternalAt(files) = (op=%v, drops=%d, leaves=%d, closed=%d, blocked=%v)",
			op, modalDrops, modalLeaves, acceptedFile.closed, hm.Blocked())
	}

	// Non-accepted Files closed once before Leave:true opens modal -> no double close.
	hm2 := NewHeadless(vModalDrop, HeadlessOptions{Width: 200, Height: 200, verifyIncremental: true})
	defer hm2.Close()
	tp, _ := hm2.center("root/textonly")
	_ = hm2.DragExternalAt(tp.X, tp.Y, DataFormatFiles|DataFormatText, DropCopy)
	openModalOnLeave = true
	unacceptedFile := &dndCloseFileHandle{path: "/tmp/reenter-unaccepted.txt"}
	if op := hm2.DropExternalAt(tp.X, tp.Y, DataPackage{Files: []FileHandle{unacceptedFile}, Text: "blocked"}); op != DropNone || textOnlyDrops != 0 || textOnlyLeaves != 1 || unacceptedFile.closed != 1 || !hm2.Blocked() {
		t.Fatalf("modal Leave reentry DropExternalAt(textonly) = (op=%v, drops=%d, leaves=%d, closed=%d, blocked=%v)",
			op, textOnlyDrops, textOnlyLeaves, unacceptedFile.closed, hm2.Blocked())
	}

	// 4. Reentrancy inside DragExternalAt: target switch Leave:true hiding window aborts new target hover,
	//    fires Leave:true strictly once, and leaves no DragOver state on root/b;
	//    onDragOver(Leave:false) hiding window returns DropNone and clears dnd state.
	var secondTargetHovered, hideOnSwitch, hideOnMove bool
	var aLeaves int
	vSwitch := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Width(200).Height(200).
			Child(Div().ID("a").Width(200).Height(100).
				OnExternalDragOver(func(cx *Cx, e ExternalDropEvent) DropOperation {
					if e.Leave {
						aLeaves++
						if hideOnSwitch {
							hideOnSwitch = false
							cx.Window().Hide()
						}
						return DropNone
					}
					if hideOnMove {
						hideOnMove = false
						cx.Window().Hide()
					}
					return DropCopy
				}).
				OnExternalDrop(DataFormatText, func(*Cx, ExternalDropEvent) bool { return true })).
			Child(Div().ID("b").Width(200).Height(100).
				OnExternalDragOver(func(*Cx, ExternalDropEvent) DropOperation {
					secondTargetHovered = true
					return DropCopy
				}).
				OnExternalDrop(DataFormatText, func(*Cx, ExternalDropEvent) bool { return true }))
	})
	hs := NewHeadless(vSwitch, HeadlessOptions{Width: 200, Height: 200, verifyIncremental: true})
	defer hs.Close()
	ap, _ := hs.center("root/a")
	bp2, _ := hs.center("root/b")
	if op := hs.DragExternalAt(ap.X, ap.Y, DataFormatText, DropCopy); op != DropCopy {
		t.Fatalf("hover root/a = %v, want DropCopy", op)
	}
	hideOnSwitch = true
	opSwitch := hs.DragExternalAt(bp2.X, bp2.Y, DataFormatText, DropCopy)
	var bDragOver bool
	hs.do(func() {
		if st := hs.w.states["root/b"]; st != nil {
			bDragOver = st.dragOver
		}
	})
	if opSwitch != DropNone || secondTargetHovered || aLeaves != 1 || bDragOver {
		t.Fatalf("hide on target switch Leave = (op=%v, secondTargetHovered=%v, aLeaves=%d, bDragOver=%v), want (DropNone, false, 1, false)",
			opSwitch, secondTargetHovered, aLeaves, bDragOver)
	}

	hs2 := NewHeadless(vSwitch, HeadlessOptions{Width: 200, Height: 200, verifyIncremental: true})
	defer hs2.Close()
	hideOnMove = true
	if op := hs2.DragExternalAt(ap.X, ap.Y, DataFormatText, DropCopy); op != DropNone {
		t.Fatalf("hide inside onDragOver(Leave:false) = %v, want DropNone", op)
	}
	var dndCleared bool
	hs2.do(func() { dndCleared = hs2.w.interact.dnd == nil })
	if !dndCleared || aLeaves != 2 {
		t.Fatalf("after DragExternalAt Hide() reentry: dndCleared=%v aLeaves=%d, want (true, 2)", dndCleared, aLeaves)
	}
}

func TestExternalDndStationaryDropAfterPolicyUpdate(t *testing.T) {
	op := DropCopy
	var drops, over, leaves int
	v := newView(func(*Cx) Element {
		policy := op
		return Div().ID("target").Size(100).
			OnExternalDragOver(func(_ *Cx, e ExternalDropEvent) DropOperation {
				if e.Leave {
					leaves++
				} else {
					over++
				}
				return policy
			}).
			OnExternalDrop(DataFormatText, func(*Cx, ExternalDropEvent) bool {
				drops++
				return true
			})
	})
	h := headless(t, v)
	if got := h.DragExternalAt(20, 20, DataFormatText, DropCopy); got != DropCopy {
		t.Fatal("initial hover rejected")
	}
	update(h, v, func() { op = DropNone })
	got := h.DropExternalAt(20, 20, TextPackage("reject"))
	if got != DropNone || drops != 0 || over != 2 || leaves != 1 {
		t.Fatalf("drop = %v, drops = %d, over = %d, leaves = %d", got, drops, over, leaves)
	}
	noErrors(t, h)
}

func TestExternalDndSwitchTargetRequestFrameCloseBeforeNewTarget(t *testing.T) {
	var seq []string
	var bOvers int
	armClose := false
	var win *Window
	plat := &pcTestPlatform{
		onRequestFrame: func() {
			if armClose {
				armClose = false
				win.Close()
			}
		},
	}
	app := newApp(plat, pcTestFonts(t))
	app.SetQuitOnLastWindowClosed(false)
	defer app.shutdown()

	win = app.OpenWindow(WindowOptions{
		Width:    220,
		Height:   200,
		OnClosed: func() { seq = append(seq, "onClosed") },
	}, newView(func(*Cx) Element {
		return Div().ID("root").Column().Size(220).Child(
			Div().ID("a").Width(200).Height(90).
				DragOverStyle(func(s *Style) { s.Background(RGB(0x112233)) }).
				OnExternalDragOver(func(_ *Cx, e ExternalDropEvent) DropOperation {
					if e.Leave {
						seq = append(seq, "leave:a")
						return DropNone
					}
					seq = append(seq, "over:a")
					return DropCopy
				}).
				OnExternalDrop(DataFormatText, func(*Cx, ExternalDropEvent) bool { return true }),
			Div().ID("b").Width(200).Height(90).
				DragOverStyle(func(s *Style) { s.Background(RGB(0x445566)) }).
				OnExternalDragOver(func(_ *Cx, e ExternalDropEvent) DropOperation {
					bOvers++
					seq = append(seq, "over:b")
					return DropCopy
				}).
				OnExternalDrop(DataFormatText, func(*Cx, ExternalDropEvent) bool { return true }),
		)
	}))
	win.rt.produceFrame(true)

	aPt := win.rt.presentedNode("root/a").bounds.Center()
	bPt := win.rt.presentedNode("root/b").bounds.Center()
	if op := win.rt.externalDragMove(aPt, DataFormatText, DropCopy); op != DropCopy {
		t.Fatalf("initial external drag move over a = %v, want DropCopy", op)
	}
	win.rt.produceFrame(true)

	seq = nil
	armClose = true
	op := win.rt.externalDragMove(bPt, DataFormatText, DropCopy)
	want := []string{"leave:a", "onClosed"}
	if op != DropNone || !slices.Equal(seq, want) || bOvers != 0 {
		t.Fatalf("external switch close = (op=%v seq=%v bOvers=%d), want (DropNone %v 0)", op, seq, bOvers, want)
	}
	if bSt := win.rt.states["root/b"]; bSt != nil && bSt.dragOver {
		t.Fatal("target b marked dragOver=true after switch close")
	}
}

func TestExternalDndReentrantSessionSwapNotCanceled(t *testing.T) {
	var h *Headless
	var bLeaves, bOvers int
	swapOnALeave := false
	swapOnAOver := false

	v := newView(func(*Cx) Element {
		return Div().ID("root").Column().Size(220).Child(
			Div().ID("a").Width(200).Height(90).
				OnExternalDragOver(func(_ *Cx, e ExternalDropEvent) DropOperation {
					if e.Leave && swapOnALeave {
						swapOnALeave = false
						h.w.interact.dnd = &dndState{external: true, active: true, over: "root/c"}
						h.w.state("root/c").setDragOver(true)
						return DropNone
					}
					if !e.Leave && swapOnAOver {
						swapOnAOver = false
						h.w.interact.dnd = &dndState{external: true, active: true, over: "root/c"}
						h.w.state("root/c").setDragOver(true)
						return DropCopy
					}
					return DropCopy
				}).
				OnExternalDrop(DataFormatText, func(*Cx, ExternalDropEvent) bool { return true }),
			Div().ID("b").Width(200).Height(90).
				OnExternalDragOver(func(_ *Cx, e ExternalDropEvent) DropOperation {
					if e.Leave {
						bLeaves++
						return DropNone
					}
					bOvers++
					return DropCopy
				}).
				OnExternalDrop(DataFormatText, func(*Cx, ExternalDropEvent) bool { return true }),
			Div().ID("c").Width(200).Height(40).
				OnExternalDragOver(func(_ *Cx, e ExternalDropEvent) DropOperation {
					if e.Leave {
						bLeaves++
						return DropNone
					}
					return DropCopy
				}).
				OnExternalDrop(DataFormatText, func(*Cx, ExternalDropEvent) bool { return true }),
		)
	})
	h = headless(t, v)
	ap, _ := h.center("root/a")
	bp, _ := h.center("root/b")

	// 1. Swapping dnd session inside target-switch Leave must not cancel replacement session.
	if op := h.DragExternalAt(ap.X, ap.Y, DataFormatText, DropCopy); op != DropCopy {
		t.Fatalf("hover a = %v", op)
	}
	swapOnALeave = true
	op1 := h.DragExternalAt(bp.X, bp.Y, DataFormatText, DropCopy)
	h.do(func() {
		if op1 != DropNone || h.w.interact.dnd == nil || h.w.interact.dnd.over != "root/c" || bLeaves != 0 || bOvers != 0 {
			t.Fatalf("Leave session swap clobbered replacement: op=%v dnd=%+v leaves=%d overs=%d",
				op1, h.w.interact.dnd, bLeaves, bOvers)
		}
		h.w.interact.dnd = nil
	})

	// 2. Swapping dnd session inside OnExternalDragOver(Leave:false) during Drop must not cancel replacement session.
	swapOnAOver = true
	op2 := h.DropExternalAt(ap.X, ap.Y, TextPackage("hello"))
	h.do(func() {
		if op2 != DropNone || h.w.interact.dnd == nil || h.w.interact.dnd.over != "root/c" || bLeaves != 0 {
			t.Fatalf("Drop hover swap clobbered replacement: op=%v dnd=%+v leaves=%d",
				op2, h.w.interact.dnd, bLeaves)
		}
	})
	noErrors(t, h)
}

func TestExternalDndTakeoverAndFrameSwapGuards(t *testing.T) {
	t.Run("ArmDragCancelReentrantExternalDragNotClobbered", func(t *testing.T) {
		var h *Headless
		swapToExternalOnLeave := false
		cLeaves := 0
		h = headless(t, newView(func(*Cx) Element {
			return Div().ID("root").Column().Size(240).Child(
				Div().ID("src1").Width(200).Height(50).Draggable("d1"),
				Div().ID("a").Width(200).Height(60).
					OnDragOver(func(_ *Cx, e DropEvent) {
						if e.Leave && swapToExternalOnLeave {
							swapToExternalOnLeave = false
							cPt := h.w.presentedNode("root/c").bounds.Center()
							h.w.externalDragMove(cPt, DataFormatText, DropCopy)
						}
					}).
					OnDrop(func(*Cx, DropEvent) {}),
				Div().ID("src2").Width(200).Height(50).Draggable("d2"),
				Div().ID("c").Width(200).Height(60).
					OnExternalDragOver(func(_ *Cx, e ExternalDropEvent) DropOperation {
						if e.Leave {
							cLeaves++
							return DropNone
						}
						return DropCopy
					}).
					OnExternalDrop(DataFormatText, func(*Cx, ExternalDropEvent) bool { return true }),
			)
		}))
		src1, _ := h.center("root/src1")
		ap, _ := h.center("root/a")
		src2, _ := h.center("root/src2")

		h.PressAt(src1.X, src1.Y)
		h.MoveAt(ap.X, ap.Y)
		swapToExternalOnLeave = true
		// New press on src2 without an intervening move cancels internal drag inside armDrag,
		// whose Leave starts an external drag on c.
		h.do(func() {
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: src2.X, Y: src2.Y, Clicks: 1})
			if h.w.interact.dnd == nil || !h.w.interact.dnd.external || h.w.interact.dnd.over != "root/c" || cLeaves != 0 {
				t.Fatalf("armDrag overwrote reentrant external drag: dnd=%+v cLeaves=%d", h.w.interact.dnd, cLeaves)
			}
		})
		noErrors(t, h)
	})

	t.Run("ExternalDragMoveSessionCancelReentrantExternalDragNotClobbered", func(t *testing.T) {
		var h *Headless
		swapToExternalOnLeave := false
		bOvers, cLeaves := 0, 0
		h = headless(t, newView(func(*Cx) Element {
			return Div().ID("root").Column().Size(240).Child(
				Div().ID("src").Width(200).Height(50).Draggable("d1"),
				Div().ID("a").Width(200).Height(60).
					OnDragOver(func(_ *Cx, e DropEvent) {
						if e.Leave && swapToExternalOnLeave {
							swapToExternalOnLeave = false
							cPt := h.w.presentedNode("root/c").bounds.Center()
							h.w.externalDragMove(cPt, DataFormatText, DropCopy)
						}
					}).
					OnDrop(func(*Cx, DropEvent) {}),
				Div().ID("b").Width(200).Height(60).
					OnExternalDragOver(func(*Cx, ExternalDropEvent) DropOperation {
						bOvers++
						return DropCopy
					}).
					OnExternalDrop(DataFormatText, func(*Cx, ExternalDropEvent) bool { return true }),
				Div().ID("c").Width(200).Height(60).
					OnExternalDragOver(func(_ *Cx, e ExternalDropEvent) DropOperation {
						if e.Leave {
							cLeaves++
							return DropNone
						}
						return DropCopy
					}).
					OnExternalDrop(DataFormatText, func(*Cx, ExternalDropEvent) bool { return true }),
			)
		}))
		src, _ := h.center("root/src")
		ap, _ := h.center("root/a")
		bp, _ := h.center("root/b")

		h.PressAt(src.X, src.Y)
		h.MoveAt(ap.X, ap.Y)
		swapToExternalOnLeave = true
		op := h.DragExternalAt(bp.X, bp.Y, DataFormatText, DropCopy)
		h.do(func() {
			if op != DropNone || h.w.interact.dnd == nil || !h.w.interact.dnd.external || h.w.interact.dnd.over != "root/c" || bOvers != 0 || cLeaves != 0 {
				t.Fatalf("externalDragMoveSession adopted reentrant external drag: op=%v dnd=%+v bOvers=%d cLeaves=%d",
					op, h.w.interact.dnd, bOvers, cLeaves)
			}
		})
		noErrors(t, h)
	})

	t.Run("ExternalDragHoverLeaveFrameSwapSkipsNewTargetOver", func(t *testing.T) {
		var h *Headless
		rebuilt := false
		bOvers := 0
		h = headless(t, newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Size(240).Child(
				Div().ID("a").Width(200).Height(90).
					DragOverStyle(func(s *Style) { s.Background(RGB(0x112233)) }).
					OnExternalDragOver(func(cx *Cx, e ExternalDropEvent) DropOperation {
						if e.Leave && !rebuilt {
							rebuilt = true
							cx.Notify()
							h.w.produceFrame(true)
							return DropNone
						}
						return DropCopy
					}).
					OnExternalDrop(DataFormatText, func(*Cx, ExternalDropEvent) bool { return true }),
				Div().ID("b").Width(200).Height(90).
					DragOverStyle(func(s *Style) { s.Background(RGB(0x445566)) }).
					OnExternalDragOver(func(*Cx, ExternalDropEvent) DropOperation {
						bOvers++
						return DropCopy
					}).
					OnExternalDrop(DataFormatText, func(*Cx, ExternalDropEvent) bool { return true }),
			)
		}))
		ap, _ := h.center("root/a")
		bp, _ := h.center("root/b")

		if op := h.DragExternalAt(ap.X, ap.Y, DataFormatText, DropCopy); op != DropCopy {
			t.Fatalf("initial over a = %v, want DropCopy", op)
		}
		op := h.DragExternalAt(bp.X, bp.Y, DataFormatText, DropCopy)
		h.do(func() {
			if !rebuilt || op != DropNone || bOvers != 0 || h.w.interact.dnd == nil || h.w.interact.dnd.over != "" {
				t.Fatalf("hover dispatched OnDragOver to b after frame swap in Leave: rebuilt=%v op=%v bOvers=%d dnd=%+v",
					rebuilt, op, bOvers, h.w.interact.dnd)
			}
			if st := h.w.states["root/b"]; st != nil && st.dragOver {
				t.Fatal("root/b left dragOver=true when setDragOver exited on frame swap")
			}
		})
		noErrors(t, h)
	})

	t.Run("DropExternalAtFrameSwapFilesToTextRejectsDropAndClosesFileOnce", func(t *testing.T) {
		var h *Headless
		textOnly := false
		oldLeaves, oldDrops, newTextDrops := 0, 0, 0
		h = headless(t, newView(func(cx *Cx) Element {
			tDiv := Div().ID("target").Width(200).Height(120)
			if !textOnly {
				tDiv.OnExternalDragOver(func(cx *Cx, e ExternalDropEvent) DropOperation {
					if e.Leave {
						oldLeaves++
						textOnly = true
						cx.Notify()
						h.w.produceFrame(true)
						return DropNone
					}
					return DropCopy
				}).OnExternalDrop(DataFormatFiles|DataFormatText, func(*Cx, ExternalDropEvent) bool {
					oldDrops++
					return true
				})
			} else {
				tDiv.OnExternalDragOver(func(*Cx, ExternalDropEvent) DropOperation {
					return DropCopy
				}).OnExternalDrop(DataFormatText, func(*Cx, ExternalDropEvent) bool {
					newTextDrops++
					return true
				})
			}
			return Div().ID("root").Column().Size(220).Child(tDiv)
		}))
		pt, _ := h.center("root/target")
		if op := h.DragExternalAt(pt.X, pt.Y, DataFormatFiles|DataFormatText, DropCopy); op != DropCopy {
			t.Fatalf("hover target = %v, want DropCopy", op)
		}
		f := &dndCloseFileHandle{path: "/tmp/swap-files-to-text.txt"}
		op := h.DropExternalAt(pt.X, pt.Y, DataPackage{Files: []FileHandle{f}, Text: "fallback-text"})
		if op != DropNone || !textOnly || oldLeaves != 1 || oldDrops != 0 || newTextDrops != 0 || f.closed != 1 {
			t.Fatalf("Files->Text replacement during Drop = (op=%v textOnly=%v leaves=%d oldDrops=%d newTextDrops=%d closed=%d)",
				op, textOnly, oldLeaves, oldDrops, newTextDrops, f.closed)
		}
		noErrors(t, h)
	})
}
