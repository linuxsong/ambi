//go:build linux && !android && (amd64 || arm64)

package atspi

import (
	"errors"
	"image"
	"math"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/godbus/dbus/v5"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/axplan"
	"github.com/linuxsong/ambi/internal/platform/linuxdesktop"
)

type textTestField struct {
	text         string
	anchor       int
	caret        int
	selecting    bool
	secure       bool
	markStart    int
	markEnd      int
	focused      bool
	axTextTarget bool
	maskedLen    int
	lines        []platform.TextLine
	source       *platform.TextLineSource
	useSource    bool
	returnOK     bool
}

type textTestHandler struct {
	platform.Handler
	mu               sync.Mutex
	fields           map[string]*textTestField
	focusedID        string
	useFocusHandler  bool
	onTextLines      func(id string)
	onUnfocusedLines func(id string)
	onAXTextTarget   func(id string)
	onTextState      func()
	onFocusCheck     func(id string)
	onReplace        func(start, end int, text string)
	onSelect         func(start, end int)
	onSetValue       func(id, val string)
	ops              []string
}

func newTextTestHandler() *textTestHandler {
	return &textTestHandler{
		fields: make(map[string]*textTestField),
	}
}

func (h *textTestHandler) TextInputFocused(id string) bool {
	h.mu.Lock()
	cb := h.onFocusCheck
	var focused bool
	if !h.useFocusHandler {
		if f := h.fields[id]; f != nil {
			focused = f.focused
		}
	} else {
		focused = h.focusedID == id
	}
	h.mu.Unlock()
	if cb != nil {
		cb(id)
	}
	return focused
}

func (h *textTestHandler) AXTextTarget(id string) bool {
	h.mu.Lock()
	cb := h.onAXTextTarget
	f := h.fields[id]
	ok := f != nil && f.axTextTarget && f.markStart < 0
	h.mu.Unlock()
	if cb != nil {
		cb(id)
	}
	return ok
}

func (h *textTestHandler) TextState() (platform.TextState, bool) {
	h.mu.Lock()
	cb := h.onTextState
	f := h.fields[h.focusedID]
	if f == nil {
		h.mu.Unlock()
		if cb != nil {
			cb()
		}
		return platform.TextState{}, false
	}
	s, e := min(f.anchor, f.caret), max(f.anchor, f.caret)
	if s < 0 {
		s, e = 0, 0
	}
	st := platform.TextState{
		Text:      f.text,
		SelStart:  s,
		SelEnd:    e,
		MarkStart: f.markStart,
		MarkEnd:   f.markEnd,
		// Per platform.go:1320, SelectionReversed is only defined during composition.
		SelectionReversed: f.markStart >= 0 && f.anchor > f.caret,
	}
	h.mu.Unlock()
	if cb != nil {
		cb()
	}
	return st, true
}

func (h *textTestHandler) TextLines(id string) (platform.AccessibleText, bool) {
	h.mu.Lock()
	cb := h.onTextLines
	f := h.fields[id]
	if f == nil || !f.returnOK {
		h.mu.Unlock()
		if cb != nil {
			cb(id)
		}
		return platform.AccessibleText{}, false
	}
	at := platform.AccessibleText{
		ID:        id,
		Text:      f.text,
		Anchor:    f.anchor,
		Caret:     f.caret,
		Selecting: f.selecting,
	}
	if f.useSource {
		at.Source = f.source
	} else {
		at.Lines = slices.Clone(f.lines)
	}
	h.mu.Unlock()
	if cb != nil {
		cb(id)
	}
	return at, true
}

func (h *textTestHandler) UnfocusedTextLines(id string, previous platform.UnfocusedText) (platform.UnfocusedText, bool) {
	h.mu.Lock()
	cb := h.onUnfocusedLines
	f := h.fields[id]
	if f == nil || !f.returnOK {
		h.mu.Unlock()
		if cb != nil {
			cb(id)
		}
		return platform.UnfocusedText{}, false
	}
	if f.secure {
		out := platform.UnfocusedText{MaskedLength: f.maskedLen}
		h.mu.Unlock()
		if cb != nil {
			cb(id)
		}
		return out, true
	}
	src := f.source
	if !f.useSource && len(f.lines) > 0 {
		cp := slices.Clone(f.lines)
		src = &platform.TextLineSource{Count: len(cp), At: func(i int) platform.TextLine { return cp[i] }}
	}
	out := platform.UnfocusedText{Text: f.text, Source: src, Layout: previous.Layout}
	h.mu.Unlock()
	if cb != nil {
		cb(id)
	}
	return out, true
}

func (h *textTestHandler) ReplaceText(start, end int, text string) {
	h.mu.Lock()
	cb := h.onReplace
	f := h.fields[h.focusedID]
	if f != nil && start >= 0 && end >= start && end <= len(f.text) {
		f.text = f.text[:start] + text + f.text[end:]
		newPos := start + len(text)
		f.anchor, f.caret = newPos, newPos
		if len(f.lines) == 1 && !f.useSource {
			f.lines[0] = makeSimpleLine(f.text, f.lines[0].X, f.lines[0].Y, f.lines[0].Height, f.lines[0].RightToLeft)
		} else if f.useSource {
			l := makeSimpleLine(f.text, 10, 20, 20, false)
			f.source = &platform.TextLineSource{Count: 1, At: func(int) platform.TextLine { return l }}
		}
	}
	h.ops = append(h.ops, "replace:"+text)
	h.mu.Unlock()
	if cb != nil {
		cb(start, end, text)
	}
}

func (h *textTestHandler) SelectText(start, end int) {
	h.mu.Lock()
	cb := h.onSelect
	f := h.fields[h.focusedID]
	if f != nil {
		f.anchor, f.caret = start, end
	}
	h.ops = append(h.ops, "select:"+itoaInt(start)+":"+itoaInt(end))
	h.mu.Unlock()
	if cb != nil {
		cb(start, end)
	}
}

func (h *textTestHandler) AXSetValue(id, value string) {
	h.mu.Lock()
	cb := h.onSetValue
	if f := h.fields[id]; f != nil {
		f.text = value
	}
	h.ops = append(h.ops, "setvalue:"+id+"="+value)
	h.mu.Unlock()
	if cb != nil {
		cb(id, value)
	}
}

func itoaInt(v int) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func makeSimpleLine(text string, x, y, h float32, rtl bool) platform.TextLine {
	const adv float32 = 10
	var clusters []int
	var xs []float32
	var ws []float32
	var words []int
	curX := x
	idx := 0
	prevSpace := true
	for i, r := range text {
		sz := utf8.RuneLen(r)
		clusters = append(clusters, sz)
		w := adv
		if r == '\n' {
			w = 0
		}
		if rtl {
			xs = append(xs, x+float32(len(text)-i-sz)*adv)
		} else {
			xs = append(xs, curX)
		}
		ws = append(ws, w)
		if r == ' ' || r == '\n' {
			prevSpace = true
		} else if prevSpace {
			words = append(words, idx)
			prevSpace = false
		}
		curX += w
		idx++
	}
	return platform.TextLine{
		ID:           1,
		Start:        0,
		End:          len(text),
		X:            x,
		Y:            y,
		Width:        max(curX-x, 1),
		Height:       h,
		RightToLeft:  rtl,
		Clusters:     clusters,
		WordStarts:   words,
		ClusterX:     xs,
		ClusterWidth: ws,
	}
}

func startTextTestServer(t *testing.T, root *platform.AXNode, h platform.Handler) (busName string, mgr *busManager, w *WindowAdapter, client *dbus.Conn, posted chan func()) {
	t.Helper()
	addr := startIsolatedBus(t)
	regConn := dialPrivateBus(t, addr)
	if err := regConn.Export(&fakeSocketRegistry{}, appRootPath, socketIface); err != nil {
		t.Fatal(err)
	}
	regOwner := regConn.Names()[0]
	statusBus := &fakeStatusBus{}
	mgr = newBusManager(busManagerConfig{
		observeStatus: statusBus.observe,
		backoffFn:     func(int) time.Duration { return 20 * time.Millisecond },
		onExternal:    func() {},
	})
	posted = make(chan func(), 128)
	w = newWindowAdapter(mgr, h, 1, func(fn func()) { posted <- fn }, nil)
	w.SetFocused(true)
	w.SetRoot(root)

	statusBus.push(linuxdesktop.ATSPIStatus{
		SessionReady: true, IsEnabled: true, BusAddress: addr, RegistryReady: true, RegistryOwner: regOwner, ListenerCount: 1,
	})
	drainPosted := func() {
		for {
			select {
			case fn := <-posted:
				fn()
			default:
				return
			}
		}
	}
	waitUntil(t, "text test window active", func() bool {
		drainPosted()
		active, _, _ := mgr.windowTarget(w.winID)
		return active
	})
	w.Update()
	waitUntil(t, "text test bus name assigned", func() bool {
		drainPosted()
		mgr.mu.Lock()
		defer mgr.mu.Unlock()
		return mgr.session != nil && mgr.session.router != nil && mgr.session.router.busNameString() != ""
	})
	mgr.mu.Lock()
	busName = mgr.session.router.busNameString()
	mgr.mu.Unlock()
	client = dialPrivateBus(t, addr)
	return busName, mgr, w, client, posted
}

func nodePathByRawID(t *testing.T, mgr *busManager, winEpoch uint64, rawID string) dbus.ObjectPath {
	t.Helper()
	snap := mgr.snapshot.Load()
	if snap == nil {
		t.Fatal("missing bus snapshot")
	}
	ws := snap.windows[winEpoch]
	if ws == nil {
		t.Fatalf("missing winSnapshot for epoch %d", winEpoch)
	}
	for id, n := range ws.nodes {
		if n.accessibleID == rawID {
			return formatNodePath(winEpoch, id)
		}
	}
	t.Fatalf("node %q not found in snapshot", rawID)
	return ""
}

func callAsync(t *testing.T, posted chan func(), fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	for {
		select {
		case job := <-posted:
			job()
		case <-done:
			return
		}
	}
}

func TestTextCheckpointsGraphemesAndCorruption(t *testing.T) {
	// Long multi-checkpoint string mixing ASCII, CJK, and 4-byte emoji.
	var sb strings.Builder
	for i := range 80 {
		if i%3 == 0 {
			sb.WriteString("a你🌱")
		} else {
			sb.WriteString("bc")
		}
	}
	long := sb.String()
	in := textBuildInput{fieldRect: fieldRectDefault(), fieldWinRect: rectI32{0, 0, 400, 40}, scale: 1, canWholeWrite: true, canLocalEdit: true, canSelectText: true}
	pt := buildStaticPubText(long, in)
	if len(pt.checkpoints) < 3 {
		t.Fatalf("expected >= 3 checkpoints, got %d", len(pt.checkpoints))
	}
	runes := []rune(long)
	if pt.runeCount != len(runes) {
		t.Fatalf("runeCount = %d, want %d", pt.runeCount, len(runes))
	}
	for i := range runes {
		b := pt.runeToByte(i)
		if got := pt.byteToRune(b); got != i {
			t.Fatalf("roundtrip rune %d -> byte %d -> rune %d", i, b, got)
		}
	}
	if pt.textSlice(0, -1) != "" || pt.textSlice(5, 2) != "" || pt.textSlice(2, 5) != string(runes[2:5]) {
		t.Fatalf("unexpected textSlice behavior")
	}

	// Combining grapheme cluster "e\u0301" shares cluster box while CHAR splits scalars.
	grapheme := "e\u0301z"
	at := platform.AccessibleText{
		ID:     "g",
		Text:   grapheme,
		Anchor: 0,
		Caret:  len(grapheme),
		Lines: []platform.TextLine{{
			ID: 1, Start: 0, End: len(grapheme), X: 10, Y: 10, Width: 40, Height: 20,
			Clusters: []int{3, 1}, WordStarts: []int{0}, ClusterX: []float32{10, 22}, ClusterWidth: []float32{12, 10},
		}},
	}
	gpt, _ := buildPubText(in, at, true, nil)
	s0, st0, en0 := gpt.stringAtOffset(0, TextGranularityChar)
	s1, st1, en1 := gpt.stringAtOffset(1, TextGranularityChar)
	if s0 != "e" || st0 != 0 || en0 != 1 || s1 != "\u0301" || st1 != 1 || en1 != 2 {
		t.Fatalf("CHAR must split scalars: (%q,%d,%d) (%q,%d,%d)", s0, st0, en0, s1, st1, en1)
	}
	b0 := gpt.charExtents(0, CoordWindow)
	b1 := gpt.charExtents(1, CoordWindow)
	if b0 != b1 || b0.w != 12 {
		t.Fatalf("grapheme scalars must share cluster box: b0=%+v b1=%+v", b0, b1)
	}

	// Corrupted TextLine degrades cleanly without panicking or leaking secure text.
	corruptCases := []platform.AccessibleText{
		{ID: "c1", Text: "abc"}, // zero lines for non-empty text
		{ID: "c2", Text: "abc", Lines: []platform.TextLine{{Start: 0, End: 2, Clusters: []int{2}}}},
		{ID: "c3", Text: "你", Lines: []platform.TextLine{{Start: 0, End: 3, Clusters: []int{2, 1}}}},
		{ID: "c4", Text: string([]byte{0xff, 0xfe})},
	}
	for _, cc := range corruptCases {
		cp, _ := buildPubText(in, cc, true, nil)
		if cp.hasGeometry || len(cp.lines) != 0 {
			t.Fatalf("corrupt case %s should degrade without line geometry: %+v", cc.ID, cp)
		}
		secIn := in
		secIn.secure = true
		sp, _ := buildPubText(secIn, cc, true, nil)
		if sp.text != "" || sp.hasDocHash || sp.canSelectText {
			t.Fatalf("corrupt secure case %s leaked state: %+v", cc.ID, sp)
		}
	}
}

func fieldRectDefault() axplan.Rect {
	return axplan.Rect{X: 0, Y: 0, W: 400, H: 40}
}

func TestTextSecureZeroPlaintextAndBoundaryCollapse(t *testing.T) {
	in := textBuildInput{
		rawID: "pw", secure: true, fieldRect: fieldRectDefault(),
		fieldWinRect: rectI32{0, 0, 200, 40}, scale: 1, canSelectText: true,
	}
	raw := "你🌱"
	at := platform.AccessibleText{
		ID: "pw", Text: raw, Anchor: 0, Caret: len(raw),
		Lines: []platform.TextLine{{
			ID: 1, Start: 0, End: len(raw), X: 0, Y: 0, Width: 60, Height: 20,
			Clusters: []int{3, 4}, WordStarts: []int{0, 1}, ClusterX: []float32{0, 20}, ClusterWidth: []float32{20, 20},
		}},
	}
	pt, st := buildPubText(in, at, true, nil)
	if pt.text != "" || st.rawText != "" {
		t.Fatalf("secure pubText/state must not retain plaintext: %q / %q", pt.text, st.rawText)
	}
	if pt.runeCount != 2 || pt.origByteLen != 7 || !pt.hasDocHash {
		t.Fatalf("unexpected secure metadata: %+v", pt)
	}
	if pt.textSlice(0, -1) != "" || pt.textSlice(0, 2) != "••" || pt.charAtOffset(1) != passwordBulletRune {
		t.Fatalf("secure masking wrong: slice=%q char=%d", pt.textSlice(0, 2), pt.charAtOffset(1))
	}
	if s, a, b := pt.textAtBoundary(0, TextBoundaryWordStart, 0); s != "••" || a != 0 || b != 2 {
		t.Fatalf("secure WORD_START must collapse: (%q,%d,%d)", s, a, b)
	}
	if s, a, b := pt.stringAtOffset(0, TextGranularitySentence); s != "••" || a != 0 || b != 2 {
		t.Fatalf("secure SENTENCE must collapse: (%q,%d,%d)", s, a, b)
	}
	if s, a, b := pt.stringAtOffset(1, TextGranularityChar); s != "•" || a != 1 || b != 2 {
		t.Fatalf("secure CHAR wrong: (%q,%d,%d)", s, a, b)
	}
	if off, ok := pt.offsetToOrigByte(1); !ok || off != 3 {
		t.Fatalf("offsetToOrigByte(1) = (%d,%v), want (3,true)", off, ok)
	}
	if origByteToCluster(pt.clusterBytes, 4) != 1 || origByteToCluster(pt.clusterBytes, 7) != 2 {
		t.Fatalf("origByteToCluster mismatch")
	}
	if !matchesTextDocument(platform.TextState{Text: raw}, writeRequest{secure: true, origByteLen: 7, docHash: pt.docHash}) {
		t.Fatal("matchesTextDocument failed on identical password")
	}
	if matchesTextDocument(platform.TextState{Text: "我🌱"}, writeRequest{secure: true, origByteLen: 7, docHash: pt.docHash}) {
		t.Fatal("matchesTextDocument accepted drifted password with same byte length")
	}

	// Empty focused password keeps hasDocHash=true for caret offset 0.
	emptyPT, _ := buildPubText(in, platform.AccessibleText{ID: "pw", Text: "", Anchor: 0, Caret: 0}, true, nil)
	if !emptyPT.hasDocHash || !emptyPT.canSelectText {
		t.Fatalf("empty secure field should keep hasDocHash and canSelectText: %+v", emptyPT)
	}

	// Unfocused password has no clusterBytes/docHash.
	ufPT, _ := buildUnfocusedSecurePubText(in, 3, nil)
	if ufPT.hasDocHash || ufPT.clusterBytes != nil || ufPT.runeCount != 3 || ufPT.canSelectText {
		t.Fatalf("unfocused secure field metadata wrong: %+v", ufPT)
	}
}

func TestTextBoundariesAndGranularities(t *testing.T) {
	text := "hello world.\nbye! \"ok\"\n"
	in := textBuildInput{fieldRect: fieldRectDefault(), fieldWinRect: rectI32{0, 0, 400, 80}, scale: 1}
	nl := strings.IndexByte(text, '\n') + 1
	l0 := platform.TextLine{ID: 1, Start: 0, End: nl, X: 0, Y: 0, Width: 200, Height: 20, Clusters: ones(nl), WordStarts: []int{0, 6}}
	// Field-wide WordStarts policy: empty WordStarts on a line (e.g. wrapped continuation) stays empty.
	l1 := platform.TextLine{ID: 2, Start: nl, End: len(text), X: 0, Y: 20, Width: 200, Height: 20, Clusters: ones(len(text) - nl)}
	l2 := platform.TextLine{ID: 3, Start: len(text), End: len(text), X: 0, Y: 40, Width: 0, Height: 20}
	pt, _ := buildPubText(in, platform.AccessibleText{ID: "t", Text: text, Anchor: 0, Caret: 0, Lines: []platform.TextLine{l0, l1, l2}}, true, nil)

	if s, a, b := pt.textAtBoundary(0, TextBoundaryWordStart, 0); s != "hello " || a != 0 || b != 6 {
		t.Fatalf("WORD_START at 0 = (%q,%d,%d)", s, a, b)
	}
	if s, a, b := pt.textAtBoundary(6, TextBoundaryWordStart, -1); s != "hello " || a != 0 || b != 6 {
		t.Fatalf("WORD_START before 6 = (%q,%d,%d)", s, a, b)
	}
	nl32 := int32(nl)
	if s, a, b := pt.textAtBoundary(0, TextBoundaryWordStart, 1); s != "world.\nbye! \"ok\"\n" || a != 6 || b != int32(len(text)) {
		t.Fatalf("WORD_START after 0 (field-wide WordStarts) = (%q,%d,%d)", s, a, b)
	}
	// When all lines provide WordStarts, multi-line boundaries stay exact with O(C) cursor scan.
	l1Full := platform.TextLine{ID: 2, Start: nl, End: len(text), X: 0, Y: 20, Width: 200, Height: 20, Clusters: ones(len(text) - nl), WordStarts: []int{0, 6}}
	ptFull, _ := buildPubText(in, platform.AccessibleText{ID: "t", Text: text, Anchor: 0, Caret: 0, Lines: []platform.TextLine{l0, l1Full, l2}}, true, nil)
	if s, a, b := ptFull.textAtBoundary(0, TextBoundaryWordStart, 1); s != "world.\n" || a != 6 || b != nl32 {
		t.Fatalf("WORD_START after 0 (all lines provided) = (%q,%d,%d)", s, a, b)
	}
	if s, a, b := pt.textAtBoundary(0, TextBoundaryWordEnd, 0); s != "hello" || a != 0 || b != 5 {
		t.Fatalf("WORD_END at 0 = (%q,%d,%d)", s, a, b)
	}
	if s, a, b := pt.textAtBoundary(0, TextBoundarySentenceStart, 0); s != "hello world.\n" || a != 0 || b != nl32 {
		t.Fatalf("SENTENCE_START at 0 = (%q,%d,%d)", s, a, b)
	}
	if s, a, b := pt.textAtBoundary(0, TextBoundarySentenceEnd, 0); s != "hello world." || a != 0 || b != nl32-1 {
		t.Fatalf("SENTENCE_END at 0 = (%q,%d,%d)", s, a, b)
	}
	if s, a, b := pt.textAtBoundary(0, TextBoundaryLineStart, 0); s != "hello world.\n" || a != 0 || b != nl32 {
		t.Fatalf("LINE_START at 0 = (%q,%d,%d)", s, a, b)
	}
	if s, a, b := pt.textAtBoundary(0, TextBoundaryLineEnd, 0); s != "hello world." || a != 0 || b != nl32-1 {
		t.Fatalf("LINE_END at 0 = (%q,%d,%d)", s, a, b)
	}
	if s, a, b := pt.stringAtOffset(pt.runeCount, TextGranularityLine); s != "" || a != int32(pt.runeCount) || b != int32(pt.runeCount) {
		t.Fatalf("trailing empty line = (%q,%d,%d)", s, a, b)
	}
	if s, a, b := pt.stringAtOffset(pt.runeCount, TextGranularityChar); s != "" || a != int32(pt.runeCount) || b != int32(pt.runeCount) {
		t.Fatalf("CHAR at runeCount = (%q,%d,%d)", s, a, b)
	}
	if s, a, b := pt.stringAtOffset(0, TextGranularityParagraph); s != "hello world.\n" || a != 0 || b != nl32 {
		t.Fatalf("PARAGRAPH at 0 = (%q,%d,%d)", s, a, b)
	}
	if s, a, b := pt.textAtBoundary(0, TextBoundaryChar, -1); s != "" || a != 0 || b != 0 {
		t.Fatalf("before 0 = (%q,%d,%d)", s, a, b)
	}
	if s, a, b := pt.textAtBoundary(pt.runeCount, TextBoundaryChar, 0); s != "" || a != int32(pt.runeCount) || b != int32(pt.runeCount) {
		t.Fatalf("CHAR at runeCount = (%q,%d,%d), want empty", s, a, b)
	}
	if s, a, b := pt.textAtBoundary(pt.runeCount, TextBoundaryChar, -1); s != "\n" || a != int32(pt.runeCount-1) || b != int32(pt.runeCount) {
		t.Fatalf("CHAR before runeCount = (%q,%d,%d)", s, a, b)
	}
	if s, a, b := pt.textAtBoundary(pt.runeCount, TextBoundaryChar, 1); s != "" || a != int32(pt.runeCount) || b != int32(pt.runeCount) {
		t.Fatalf("after end = (%q,%d,%d)", s, a, b)
	}
	if s, a, b := pt.textAtBoundary(-1, TextBoundaryChar, 0); s != "" || a != 0 || b != 0 {
		t.Fatalf("OOB negative = (%q,%d,%d)", s, a, b)
	}

	// Fallback word starts when WordStarts is absent or invalid.
	fb := fallbackWordStarts("hi,  you!")
	if !reflect.DeepEqual(fb, []int{0, 2, 5, 8}) {
		t.Fatalf("fallbackWordStarts = %v", fb)
	}
	if got := fallbackWordStarts("e\u0301x hi\u0301 there"); !reflect.DeepEqual(got, []int{0, 4, 8}) {
		t.Fatalf("combining mark fallbackWordStarts = %v, want [0 4 8]", got)
	}
	badWS := []platform.TextLine{{Start: 0, End: 3, Clusters: []int{1, 1, 1}, WordStarts: []int{2, 1}}}
	if _, ok := extractWordStartsFromLines(buildStaticPubText("abc", in), badWS); ok {
		t.Fatal("invalid non-increasing WordStarts must be rejected")
	}
}

func ones(n int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = 1
	}
	return out
}

func TestTextGeometryCoordsRTLAndBoundedRanges(t *testing.T) {
	in := textBuildInput{
		fieldRect: axplan.Rect{X: 10, Y: 20, W: 100, H: 40},
		hasClip:   true, clipRect: axplan.Rect{X: 0, Y: 0, W: 120, H: 60},
		gfDX: 5, gfDY: -10, scale: 2,
		// True transformed field rect: (10+5)*2=30, (20-10)*2=20, 100*2=200, 40*2=80.
		fieldWinRect:  rectI32{x: 30, y: 20, w: 200, h: 80},
		screenOriginX: 100, screenOriginY: 200,
		parentOriginX: 10, parentOriginY: 8,
	}
	rtlLine := platform.TextLine{
		ID: 1, Start: 0, End: 3, X: 10, Y: 20, Width: 80, Height: 20, RightToLeft: true,
		Clusters: []int{1, 1, 1}, ClusterX: []float32{60, 40, 20}, ClusterWidth: []float32{20, 20, 0},
	}
	pt, _ := buildPubText(in, platform.AccessibleText{ID: "r", Text: "ab\n", Anchor: 0, Caret: 0, Lines: []platform.TextLine{rtlLine}}, true, nil)
	// Cluster 0 ('a'): [60,80]+dx(5)=[65,85], *2=[130,170]; Cluster 1 ('b'): [90,130]; Cluster 2 ('\n'): x=50,w=0.
	winBox := pt.charExtents(0, CoordWindow)
	scrBox := pt.charExtents(0, CoordScreen)
	parBox := pt.charExtents(0, CoordParent)
	if winBox != (rectI32{x: 130, y: 20, w: 40, h: 40}) {
		t.Fatalf("winBox = %+v", winBox)
	}
	if scrBox != (rectI32{x: 230, y: 220, w: 40, h: 40}) || parBox != (rectI32{x: 120, y: 12, w: 40, h: 40}) {
		t.Fatalf("scrBox=%+v parBox=%+v", scrBox, parBox)
	}
	// Zero-width newline cluster keeps w=0, h>0.
	zw := pt.charExtents(2, CoordWindow)
	if zw.w != 0 || zw.h != 40 || zw.x != 50 {
		t.Fatalf("zero-width cluster box = %+v", zw)
	}
	rng := pt.rangeExtents(0, 2, CoordWindow)
	if rng != (rectI32{x: 90, y: 20, w: 80, h: 40}) {
		t.Fatalf("rangeExtents = %+v", rng)
	}
	if pt.offsetAtPoint(140, 30, CoordWindow) != 0 {
		t.Fatalf("hit cluster 0 failed")
	}
	if pt.offsetAtPoint(240, 230, CoordScreen) != 0 || pt.offsetAtPoint(130, 22, CoordParent) != 0 {
		t.Fatalf("screen/parent offsetAtPoint failed")
	}
	// RTL: inside field (x=31) and left of all clusters (minX=50) maps to endRune (3); right maps to startRune (0).
	if got := pt.offsetAtPoint(31, 30, CoordWindow); got != 3 {
		t.Fatalf("RTL left-edge offset = %d, want 3", got)
	}
	if got := pt.offsetAtPoint(200, 30, CoordWindow); got != 0 {
		t.Fatalf("RTL right-edge offset = %d, want 0", got)
	}
	if pt.offsetAtPoint(29, 30, CoordWindow) != -1 {
		t.Fatal("outside field must return -1")
	}
	// BoundedRanges clip modes 0=NONE, 1=MIN, 2=MAX, 3=BOTH.
	brNone := pt.boundedRanges(140, 20, 20, 40, CoordWindow, 0, 0)
	if len(brNone) != 1 || brNone[0].Content != "a" {
		t.Fatalf("clip NONE = %+v", brNone)
	}
	brMin := pt.boundedRanges(140, 20, 40, 40, CoordWindow, 1, 0)
	if len(brMin) != 0 {
		t.Fatalf("clip MIN should exclude cluster starting at 130 < 140: %+v", brMin)
	}
	brMax := pt.boundedRanges(120, 20, 40, 40, CoordWindow, 2, 0)
	if len(brMax) != 1 || brMax[0].Content != "b" {
		t.Fatalf("clip MAX should exclude 'a' ([130,170)) and keep 'b' ([90,130)): %+v", brMax)
	}
	brBoth := pt.boundedRanges(90, 20, 80, 40, CoordWindow, 3, 3)
	if len(brBoth) != 1 || brBoth[0].Start != 0 || brBoth[0].End != 2 || brBoth[0].Content != "ab" {
		t.Fatalf("clip BOTH = %+v", brBoth)
	}
	if got := pt.boundedRanges(0, 0, 0, 10, CoordWindow, 0, 0); len(got) != 0 {
		t.Fatalf("empty width boundedRanges = %+v", got)
	}

	// NaN/Inf cluster coordinates are rejected cleanly.
	vis := axplan.Rect{X: 0, Y: 0, W: 100, H: 40}
	if _, ok := buildClusterWinRect(float32(math.NaN()), 10, vis, 0, 0, 1); ok {
		t.Fatal("NaN cluster X must be rejected")
	}
	if _, ok := buildClusterWinRect(10, float32(math.Inf(1)), vis, 0, 0, 1); ok {
		t.Fatal("Inf cluster W must be rejected")
	}
	if _, ok := buildClusterWinRect(float32(math.Inf(-1)), 0, vis, 0, 0, 1); ok {
		t.Fatal("-Inf zero-width cluster X must be rejected")
	}
	if r := roundClusterRectI32(rectF{x1: math.NaN(), y1: 0, x2: 10, y2: 10}); r != (rectI32{}) {
		t.Fatalf("NaN roundClusterRectI32 = %+v", r)
	}
}

func TestTextUpdateReuseSelectingAndReentrancy(t *testing.T) {
	h := newTextTestHandler()
	src := &platform.TextLineSource{Count: 1, At: func(int) platform.TextLine {
		return makeSimpleLine("abc", 10, 10, 20, false)
	}}
	h.fields["tf"] = &textTestField{text: "abc", anchor: 0, caret: 2, source: src, useSource: true, returnOK: true, axTextTarget: true, markStart: -1}
	h.fields["pw"] = &textTestField{secure: true, maskedLen: 2, returnOK: true}
	h.focusedID = "tf"

	root := &platform.AXNode{
		ID: "win", Role: "window", Label: "W", W: 400, H: 200, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "tf", Role: "textfield", Label: "T", X: 10, Y: 10, W: 200, H: 30, Focused: true, Checked: -1, Actions: []string{"focus", "set_value"}},
			{ID: "pw", Role: "textfield", Label: "P", Secure: true, X: 10, Y: 50, W: 200, H: 30, Checked: -1, Actions: []string{"focus", "set_value"}},
			{ID: "", Role: "textfield", Label: "Anon", X: 10, Y: 90, W: 200, H: 30, Checked: -1},
		},
	}
	_, mgr, w, _, _ := startTextTestServer(t, root, h)
	defer w.Close()

	// Unchanged Update() reuses exact *pubText pointer.
	snap1 := mgr.snapshot.Load().windows[w.winEpoch]
	var tfPtr1, pwPtr1 *pubText
	for _, n := range snap1.nodes {
		if n.accessibleID == "tf" {
			tfPtr1 = n.text
		}
		if n.accessibleID == "pw" {
			pwPtr1 = n.text
		}
	}
	w.Update()
	snap2 := mgr.snapshot.Load().windows[w.winEpoch]
	var tfPtr2, pwPtr2 *pubText
	for _, n := range snap2.nodes {
		if n.accessibleID == "tf" {
			tfPtr2 = n.text
		}
		if n.accessibleID == "pw" {
			pwPtr2 = n.text
		}
	}
	if tfPtr1 != tfPtr2 || pwPtr1 != pwPtr2 {
		t.Fatal("unchanged !dirty Update() must reuse exact *pubText pointers")
	}

	// Password MaskedLength updates even without SetRoot (!dirty).
	h.mu.Lock()
	h.fields["pw"].maskedLen = 3
	h.fields["tf"].selecting = true
	h.fields["tf"].anchor = 1
	h.fields["tf"].caret = 3
	h.mu.Unlock()
	w.Update()
	snap3 := mgr.snapshot.Load().windows[w.winEpoch]
	for _, n := range snap3.nodes {
		if n.accessibleID == "pw" && n.text.runeCount != 3 {
			t.Fatalf("password masked count = %d, want 3", n.text.runeCount)
		}
		if n.accessibleID == "tf" && (n.text.anchorRune != 0 || n.text.caretRune != 2) {
			t.Fatalf("Selecting=true must keep prior selection, got (%d,%d)", n.text.anchorRune, n.text.caretRune)
		}
	}

	// Reentrant SetRoot inside TextLines discards stale build without committing.
	reenteredRoot := &platform.AXNode{ID: "win", Role: "window", Label: "New", W: 400, H: 200, Checked: -1}
	h.mu.Lock()
	h.onTextLines = func(id string) {
		if id == "tf" {
			h.onTextLines = nil
			w.SetRoot(reenteredRoot)
		}
	}
	h.mu.Unlock()
	w.Update()
	snap4 := mgr.snapshot.Load().windows[w.winEpoch]
	if snap4.nodes[snap4.rootID].name != "W" {
		t.Fatalf("reentrant SetRoot during TextLines should abort stale commit")
	}
	w.Update()
	snap5 := mgr.snapshot.Load().windows[w.winEpoch]
	if snap5.nodes[snap5.rootID].name != "New" {
		t.Fatalf("subsequent Update should commit new root, got %q", snap5.nodes[snap5.rootID].name)
	}
}

func TestTextAndEditableTextDBusWireAndWrites(t *testing.T) {
	h := newTextTestHandler()
	h.fields["tf"] = &textTestField{
		text: "hello 你🌱z", anchor: 0, caret: 0, markStart: -1, focused: true, axTextTarget: true, returnOK: true,
		lines: []platform.TextLine{makeSimpleLine("hello 你🌱z", 10, 55, 20, false)},
	}
	h.fields["ro"] = &textTestField{text: "readonly", anchor: -1, caret: -1, markStart: -1, returnOK: true}
	h.fields["pw"] = &textTestField{
		text: "你🌱", anchor: 0, caret: 0, markStart: -1, secure: true, focused: true, axTextTarget: true, returnOK: true,
		lines: []platform.TextLine{{ID: 1, Start: 0, End: 7, X: 10, Y: 130, Width: 40, Height: 20, Clusters: []int{3, 4}, ClusterX: []float32{10, 30}, ClusterWidth: []float32{20, 20}}},
	}
	h.focusedID = "tf"

	root := &platform.AXNode{
		ID: "win", Role: "window", Label: "Win", W: 500, H: 300, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "lbl", Role: "statictext", Label: "Static", X: 10, Y: 0, W: 100, H: 20, Checked: -1},
			{ID: "date", Role: "datefield", Label: "Date", Value: "2026-12-29", X: 10, Y: 25, W: 120, H: 25, Checked: -1, Actions: []string{"set_value"}},
			{ID: "tf", Role: "textfield", Label: "Input", X: 10, Y: 55, W: 300, H: 30, Focused: true, Checked: -1, Actions: []string{"focus", "set_value"}},
			{ID: "ro", Role: "textfield", Label: "RO", ReadOnly: true, X: 10, Y: 90, W: 200, H: 30, Checked: -1, Actions: []string{"focus"}},
			{ID: "pw", Role: "textfield", Label: "PW", Secure: true, X: 10, Y: 130, W: 200, H: 30, Checked: -1, Actions: []string{"focus", "set_value"}},
		},
	}
	busName, mgr, w, client, posted := startTextTestServer(t, root, h)
	defer w.Close()

	lblObj := client.Object(busName, nodePathByRawID(t, mgr, w.winEpoch, "lbl"))
	dateObj := client.Object(busName, nodePathByRawID(t, mgr, w.winEpoch, "date"))
	tfObj := client.Object(busName, nodePathByRawID(t, mgr, w.winEpoch, "tf"))
	roObj := client.Object(busName, nodePathByRawID(t, mgr, w.winEpoch, "ro"))
	pwObj := client.Object(busName, nodePathByRawID(t, mgr, w.winEpoch, "pw"))

	// Interfaces and read-only properties.
	var lblIfaces, dateIfaces, roIfaces []string
	_ = lblObj.Call(accessibleIface+".GetInterfaces", 0).Store(&lblIfaces)
	_ = dateObj.Call(accessibleIface+".GetInterfaces", 0).Store(&dateIfaces)
	_ = roObj.Call(accessibleIface+".GetInterfaces", 0).Store(&roIfaces)
	if !slices.Contains(lblIfaces, textIface) || slices.Contains(lblIfaces, editableTextIface) {
		t.Fatalf("statictext ifaces = %v", lblIfaces)
	}
	if !slices.Contains(dateIfaces, textIface) || !slices.Contains(dateIfaces, editableTextIface) {
		t.Fatalf("datefield ifaces = %v", dateIfaces)
	}
	if !slices.Contains(roIfaces, editableTextIface) {
		t.Fatalf("read-only textfield must retain EditableText: %v", roIfaces)
	}

	// Properties.Set returns PropertyReadOnly for all 4 Text/EditableText properties.
	for _, tc := range []struct{ iface, prop string }{
		{textIface, "version"}, {textIface, "CharacterCount"}, {textIface, "CaretOffset"}, {editableTextIface, "version"},
	} {
		err := tfObj.Call(propsIface+".Set", 0, tc.iface, tc.prop, dbus.MakeVariant(int32(0))).Err
		var dbusErr dbus.Error
		if !errors.As(err, &dbusErr) || dbusErr.Name != errPropertyReadOnly {
			t.Fatalf("Set %s.%s err = %#v, want %s", tc.iface, tc.prop, err, errPropertyReadOnly)
		}
	}

	// Unqualified GetAttributes goes to Accessible; explicit Text.GetAttributes goes to Text.
	var accAttrs map[string]string
	if err := tfObj.Call(".GetAttributes", 0).Store(&accAttrs); err != nil {
		t.Fatalf("unqualified GetAttributes err = %v", err)
	}
	var txtAttrs map[string]string
	var aStart, aEnd int32
	if err := tfObj.Call(textIface+".GetAttributes", 0, int32(0)).Store(&txtAttrs, &aStart, &aEnd); err != nil || aStart != 0 || aEnd != 9 {
		t.Fatalf("Text.GetAttributes = (%v,%d,%d,%v)", txtAttrs, aStart, aEnd, err)
	}

	// Text properties on statictext (CaretOffset == -1) and tf (CaretOffset == 0).
	var lblCaret dbus.Variant
	if err := lblObj.Call(propsIface+".Get", 0, textIface, "CaretOffset").Store(&lblCaret); err != nil || lblCaret.Value() != int32(-1) {
		t.Fatalf("statictext CaretOffset = (%v,%v)", lblCaret.Value(), err)
	}
	var allProps map[string]dbus.Variant
	if err := tfObj.Call(propsIface+".GetAll", 0, textIface).Store(&allProps); err != nil || len(allProps) != 3 {
		t.Fatalf("Text GetAll = (%v,%v)", allProps, err)
	}
	var edProps map[string]dbus.Variant
	if err := tfObj.Call(propsIface+".GetAll", 0, editableTextIface).Store(&edProps); err != nil || edProps["version"].Value() != uint32(1) {
		t.Fatalf("EditableText GetAll = (%v,%v)", edProps, err)
	}
	var edVer, tfCount dbus.Variant
	if err := tfObj.Call(propsIface+".Get", 0, editableTextIface, "version").Store(&edVer); err != nil || edVer.Value() != uint32(1) {
		t.Fatalf("EditableText.version = (%v,%v)", edVer.Value(), err)
	}
	if err := tfObj.Call(propsIface+".Get", 0, textIface, "CharacterCount").Store(&tfCount); err != nil || tfCount.Value() != int32(9) {
		t.Fatalf("Text.CharacterCount = (%v,%v)", tfCount.Value(), err)
	}
	for _, tc := range []struct{ iface, prop string }{
		{textIface, "NoSuchProp"}, {editableTextIface, "NoSuchProp"},
	} {
		err := tfObj.Call(propsIface+".Get", 0, tc.iface, tc.prop).Err
		var dbusErr dbus.Error
		if !errors.As(err, &dbusErr) || dbusErr.Name != errUnknownProperty {
			t.Fatalf("Get %s.%s err = %#v, want %s", tc.iface, tc.prop, err, errUnknownProperty)
		}
	}

	// D4640 unfocused SetTextContents succeeds on datefield (and refreshTextAfterWrite handles dirty SetRoot).
	h.mu.Lock()
	h.onSetValue = func(id, val string) {
		if id == "date" {
			root.Children[1].ValueText = "Dec 30, 2026"
			w.SetRoot(root)
		}
	}
	h.mu.Unlock()
	var ok bool
	callAsync(t, posted, func() {
		if err := dateObj.Call(editableTextIface+".SetTextContents", 0, "2026-12-30").Store(&ok); err != nil || !ok {
			t.Fatalf("datefield SetTextContents = (%v,%v)", ok, err)
		}
		if err := dateObj.Call(editableTextIface+".InsertText", 0, int32(0), "x", int32(-1)).Store(&ok); err != nil || ok {
			t.Fatalf("datefield InsertText should return false, got (%v,%v)", ok, err)
		}
		if err := roObj.Call(editableTextIface+".SetTextContents", 0, "nope").Store(&ok); err != nil || ok {
			t.Fatalf("readonly SetTextContents should return false, got (%v,%v)", ok, err)
		}
		if err := pwObj.Call(editableTextIface+".SetTextContents", 0, "nope").Store(&ok); err != nil || ok {
			t.Fatalf("secure SetTextContents should return false, got (%v,%v)", ok, err)
		}
	})
	var dtText string
	if err := dateObj.Call(textIface+".GetText", 0, int32(0), int32(-1)).Store(&dtText); err != nil || dtText != "Dec 30, 2026" {
		t.Fatalf("datefield ValueText after dirty SetRoot = (%q,%v)", dtText, err)
	}
	h.mu.Lock()
	h.onSetValue = nil
	h.mu.Unlock()

	// Consecutive DeleteText -> InsertText succeeds without docText drift.
	callAsync(t, posted, func() {
		if err := tfObj.Call(editableTextIface+".DeleteText", 0, int32(0), int32(5)).Store(&ok); err != nil || !ok {
			t.Fatalf("DeleteText = (%v,%v)", ok, err)
		}
		if err := tfObj.Call(editableTextIface+".DeleteText", 0, int32(0), int32(0)).Store(&ok); err != nil || !ok {
			t.Fatalf("empty DeleteText = (%v,%v)", ok, err)
		}
		// Reject invalid UTF-8 byte-split length=2 on "你🌱z".
		if err := tfObj.Call(editableTextIface+".InsertText", 0, int32(0), "你🌱z", int32(2)).Store(&ok); err != nil || ok {
			t.Fatalf("UTF-8 split InsertText should return false, got (%v,%v)", ok, err)
		}
		// Valid UTF-8 byte-boundary length=3 inserts only "你".
		if err := tfObj.Call(editableTextIface+".InsertText", 0, int32(0), "你🌱z", int32(3)).Store(&ok); err != nil || !ok {
			t.Fatalf("InsertText byte-length 3 = (%v,%v)", ok, err)
		}
	})
	if got := h.fields["tf"].text; got != "你 你🌱z" {
		t.Fatalf("after Delete->Insert text = %q, want %q", got, "你 你🌱z")
	}

	// Composition rejects SetTextContents and InsertText.
	h.mu.Lock()
	h.fields["tf"].markStart, h.fields["tf"].markEnd = 0, 1
	h.mu.Unlock()
	callAsync(t, posted, func() {
		if err := tfObj.Call(editableTextIface+".SetTextContents", 0, "comp").Store(&ok); err != nil || ok {
			t.Fatalf("composing SetTextContents should fail, got (%v,%v)", ok, err)
		}
		if err := tfObj.Call(editableTextIface+".InsertText", 0, int32(0), "x", int32(-1)).Store(&ok); err != nil || ok {
			t.Fatalf("composing InsertText should fail, got (%v,%v)", ok, err)
		}
	})
	h.mu.Lock()
	h.fields["tf"].markStart, h.fields["tf"].markEnd = -1, -1
	h.mu.Unlock()

	// CopyText is void (0 return args); CutText and PasteText return false.
	copyCall := tfObj.Call(editableTextIface+".CopyText", 0, int32(0), int32(2))
	if copyCall.Err != nil || len(copyCall.Body) != 0 {
		t.Fatalf("CopyText must be void: body=%v err=%v", copyCall.Body, copyCall.Err)
	}
	if err := tfObj.Call(editableTextIface+".CutText", 0, int32(0), int32(2)).Store(&ok); err != nil || ok {
		t.Fatalf("CutText = (%v,%v)", ok, err)
	}
	if err := tfObj.Call(editableTextIface+".PasteText", 0, int32(0)).Store(&ok); err != nil || ok {
		t.Fatalf("PasteText = (%v,%v)", ok, err)
	}

	// Selection writes: reverse selection, RemoveSelection, OOB rejected (not clamped).
	callAsync(t, posted, func() {
		if err := tfObj.Call(textIface+".SetCaretOffset", 0, int32(999)).Store(&ok); err != nil || ok {
			t.Fatalf("OOB SetCaretOffset should return false, got (%v,%v)", ok, err)
		}
		if err := tfObj.Call(textIface+".SetSelection", 0, int32(0), int32(4), int32(1)).Store(&ok); err != nil || !ok {
			t.Fatalf("reverse SetSelection = (%v,%v)", ok, err)
		}
		if err := tfObj.Call(textIface+".RemoveSelection", 0, int32(0)).Store(&ok); err != nil || !ok {
			t.Fatalf("RemoveSelection = (%v,%v)", ok, err)
		}
		if err := tfObj.Call(textIface+".AddSelection", 0, int32(0), int32(2)).Store(&ok); err != nil || !ok {
			t.Fatalf("AddSelection = (%v,%v)", ok, err)
		}
	})

	// InvalidArgs on bad enum/coord/clipType.
	for _, bad := range []struct {
		name string
		err  error
	}{
		{"boundaryType>6", tfObj.Call(textIface+".GetTextAtOffset", 0, int32(0), uint32(7)).Err},
		{"granularity>4", tfObj.Call(textIface+".GetStringAtOffset", 0, int32(0), uint32(5)).Err},
		{"xClip>3", tfObj.Call(textIface+".GetBoundedRanges", 0, int32(0), int32(0), int32(10), int32(10), uint32(0), uint32(4), uint32(0)).Err},
	} {
		var dbusErr dbus.Error
		if !errors.As(bad.err, &dbusErr) || dbusErr.Name != errInvalidArgs {
			t.Fatalf("%s err = %#v, want %s", bad.name, bad.err, errInvalidArgs)
		}
	}
	if err := tfObj.Call(textIface+".ScrollSubstringTo", 0, int32(0), int32(1), uint32(6)).Store(&ok); err != nil || ok {
		t.Fatalf("ScrollSubstringTo = (%v,%v)", ok, err)
	}
	var brWire []boundedRangeWire
	if err := tfObj.Call(textIface+".GetBoundedRanges", 0, int32(10), int32(55), int32(25), int32(20), uint32(CoordWindow), uint32(0), uint32(0)).Store(&brWire); err != nil || len(brWire) != 1 || brWire[0].Start != 0 || brWire[0].End != 3 || brWire[0].Content != "你 你" {
		t.Fatalf("GetBoundedRanges wire = (%+v,%v)", brWire, err)
	}
	if err := tfObj.Call(textIface+".ScrollSubstringToPoint", 0, int32(0), int32(1), uint32(0), int32(0), int32(0)).Store(&ok); err != nil || ok {
		t.Fatalf("ScrollSubstringToPoint = (%v,%v)", ok, err)
	}
	var defAttrs map[string]string
	if err := tfObj.Call(textIface+".GetDefaultAttributes", 0).Store(&defAttrs); err != nil || len(defAttrs) != 0 {
		t.Fatalf("GetDefaultAttributes = (%v,%v)", defAttrs, err)
	}
	if err := tfObj.Call(textIface+".GetDefaultAttributeSet", 0).Store(&defAttrs); err != nil || len(defAttrs) != 0 {
		t.Fatalf("GetDefaultAttributeSet = (%v,%v)", defAttrs, err)
	}
	var attrVal string
	if err := tfObj.Call(textIface+".GetAttributeValue", 0, int32(0), "weight").Store(&attrVal); err != nil || attrVal != "" {
		t.Fatalf("GetAttributeValue = (%q,%v)", attrVal, err)
	}
	if err := tfObj.Call(textIface+".GetAttributeRun", 0, int32(0), true).Store(&txtAttrs, &aStart, &aEnd); err != nil || aStart != 0 {
		t.Fatalf("GetAttributeRun = (%v,%d,%d,%v)", txtAttrs, aStart, aEnd, err)
	}

	// Verify password caret/selection write uses original UTF-8 byte offsets,
	// reuse of focused secure *pubText, and TOCTOU rejection on drifted docHash.
	pwLine := h.fields["pw"].lines[0]
	pwSrc := &platform.TextLineSource{Count: 1, At: func(int) platform.TextLine { return pwLine }}
	h.mu.Lock()
	h.fields["pw"].source = pwSrc
	h.fields["pw"].useSource = true
	h.focusedID = "pw"
	root.Children[2].Focused = false
	root.Children[4].Focused = true
	h.mu.Unlock()
	w.SetRoot(root)
	w.Update()
	pwSnap1 := mgr.snapshot.Load().windows[w.winEpoch]
	var pwPtr1 *pubText
	for _, n := range pwSnap1.nodes {
		if n.accessibleID == "pw" {
			pwPtr1 = n.text
		}
	}
	w.Update()
	pwSnap2 := mgr.snapshot.Load().windows[w.winEpoch]
	for _, n := range pwSnap2.nodes {
		if n.accessibleID == "pw" && n.text != pwPtr1 {
			t.Fatal("unchanged focused secure field should reuse *pubText")
		}
	}
	callAsync(t, posted, func() {
		if err := pwObj.Call(textIface+".SetSelection", 0, int32(0), int32(0), int32(2)).Store(&ok); err != nil || !ok {
			t.Fatalf("password SetSelection = (%v,%v)", ok, err)
		}
		if err := pwObj.Call(textIface+".SetSelection", 0, int32(1), int32(0), int32(1)).Store(&ok); err != nil || ok {
			t.Fatalf("non-zero selectionNum must return false, got (%v,%v)", ok, err)
		}
		if err := pwObj.Call(editableTextIface+".InsertText", 0, int32(0), "x", int32(-2)).Store(&ok); err != nil || ok {
			t.Fatalf("InsertText length<-1 must return false, got (%v,%v)", ok, err)
		}
	})
	if h.fields["pw"].anchor != 0 || h.fields["pw"].caret != 7 {
		t.Fatalf("password selection mapped to (%d,%d), want (0,7)", h.fields["pw"].anchor, h.fields["pw"].caret)
	}
	// Drift raw password without calling Update -> UI-thread keyedDocHash check rejects SetCaretOffset.
	h.mu.Lock()
	h.fields["pw"].text = "我🌱"
	h.mu.Unlock()
	callAsync(t, posted, func() {
		if err := pwObj.Call(textIface+".SetCaretOffset", 0, int32(1)).Store(&ok); err != nil || ok {
			t.Fatalf("drifted password SetCaretOffset should fail TOCTOU, got (%v,%v)", ok, err)
		}
	})
	// Zero-width-only line returns line.startRune; point between lines inside field returns -1.
	zwLine := pubTextLine{
		startRune: 2, endRune: 3, winRect: rectI32{x: 10, y: 20, w: 100, h: 20},
		clusters: []pubClusterBox{{startRune: 2, endRune: 3, winRect: rectI32{x: 10, y: 20, w: 0, h: 20}}},
	}
	zwPT := &pubText{hasGeometry: true, fieldWinRect: rectI32{x: 0, y: 0, w: 200, h: 100}, lines: []pubTextLine{zwLine}}
	if got := zwPT.offsetAtPoint(50, 25, CoordWindow); got != 2 {
		t.Fatalf("zero-width line offset = %d, want 2", got)
	}
	if got := zwPT.offsetAtPoint(50, 80, CoordWindow); got != -1 {
		t.Fatalf("point outside lines = %d, want -1", got)
	}
}

func TestTextR1Regressions(t *testing.T) {
	in := textBuildInput{fieldRect: fieldRectDefault(), fieldWinRect: rectI32{0, 0, 400, 40}, scale: 1, canWholeWrite: true, canLocalEdit: true, canSelectText: true}

	// P1-2: Static text supports WORD boundaries and rejects invalid UTF-8 edit/select flags.
	staticPT := buildStaticPubText("Hello world", in)
	if s, a, b := staticPT.stringAtOffset(0, TextGranularityWord); s != "Hello " || a != 0 || b != 6 {
		t.Fatalf("static WORD at 0 = (%q,%d,%d)", s, a, b)
	}
	badUTF8PT := buildStaticPubText(string([]byte{0xff}), in)
	if badUTF8PT.canLocalEdit || badUTF8PT.canSelectText {
		t.Fatalf("invalid UTF-8 static pubText must disable local edit/select: %+v", badUTF8PT)
	}

	// P1-3: Non-CHAR Before(runeCount) without trailing empty line skips the final span.
	twoWords := buildStaticPubText("hello world", in)
	if s, a, b := twoWords.textAtBoundary(twoWords.runeCount, TextBoundaryWordStart, -1); s != "hello " || a != 0 || b != 6 {
		t.Fatalf("WORD_START before end = (%q,%d,%d), want (\"hello \",0,6)", s, a, b)
	}
	oneWord := buildStaticPubText("solo", in)
	if s, a, b := oneWord.textAtBoundary(oneWord.runeCount, TextBoundaryWordStart, -1); s != "" || a != 0 || b != 0 {
		t.Fatalf("single-word WORD_START before end = (%q,%d,%d), want empty", s, a, b)
	}

	// P1-4: Missing text handlers and Secure simple roles stay Secure with zero write rights.
	secDate := &platform.AXNode{ID: "sd", Role: "datefield", Value: "secret", Secure: true}
	secSimple := buildSimpleTextPub(secDate, in)
	if !secSimple.secure || secSimple.text != "" || secSimple.canWholeWrite || secSimple.canLocalEdit || secSimple.canSelectText {
		t.Fatalf("secure simple text leaked state: %+v", secSimple)
	}
	noHandlerNode := &pubNode{}
	secTarget := []textTarget{{pubNode: noHandlerNode, input: textBuildInput{rawID: "pw", secure: true, fieldRect: fieldRectDefault(), canWholeWrite: true, canLocalEdit: true, canSelectText: true}}}
	populateTextSnapshots(secTarget, nil, nil, nil)
	if !noHandlerNode.text.secure || noHandlerNode.text.text != "" || noHandlerNode.text.canSelectText {
		t.Fatalf("no-handler secure field leaked state: %+v", noHandlerNode.text)
	}

	// P1-5: Malformed TextLineSource never panics or OOMs.
	for _, tc := range []struct {
		name string
		src  *platform.TextLineSource
	}{
		{"negative", &platform.TextLineSource{Count: -1}},
		{"nilAt", &platform.TextLineSource{Count: 1}},
		{"huge", &platform.TextLineSource{Count: 1 << 30, At: func(int) platform.TextLine { return platform.TextLine{} }}},
	} {
		if _, ok := validateTextLines(platform.AccessibleText{ID: "x", Text: "a", Source: tc.src}); ok {
			t.Fatalf("malformed source %s should be rejected", tc.name)
		}
	}
	if _, ok := validateTextLines(platform.AccessibleText{ID: "x", Text: "a", Lines: []platform.TextLine{{Start: 0, End: 0}, {Start: 0, End: 0}}}); ok {
		t.Fatal("zero-length line in non-empty text should be rejected")
	}

	// P2-2: buildLineSpans appends trailing empty line when last line ends with '\n'.
	nlPT := &pubText{text: "ab\n", runeCount: 3, checkpoints: []int{0}, lines: []pubTextLine{{startRune: 0, endRune: 3}}}
	if spans := nlPT.buildLineSpans(); len(spans) != 2 || spans[1] != (textSpan{start: 3, end: 3}) {
		t.Fatalf("buildLineSpans trailing empty = %+v", spans)
	}

	// P2-4: CJK sentences split without whitespace; ASCII version string stays intact.
	cjk := buildStaticPubText("你好。世界！再见？下一句", in)
	if s, a, b := cjk.stringAtOffset(0, TextGranularitySentence); s != "你好。" || a != 0 || b != 3 {
		t.Fatalf("CJK sentence 0 = (%q,%d,%d)", s, a, b)
	}
	if s, a, b := cjk.textAtBoundary(0, TextBoundarySentenceStart, 1); s != "世界！" || a != 3 || b != 6 {
		t.Fatalf("CJK sentence 1 = (%q,%d,%d)", s, a, b)
	}
	cjkQuote := buildStaticPubText("你好。”下一句", in)
	if s, a, b := cjkQuote.stringAtOffset(0, TextGranularitySentence); s != "你好。”" || a != 0 || b != 4 {
		t.Fatalf("CJK quoted sentence = (%q,%d,%d)", s, a, b)
	}
	ver := buildStaticPubText("v1.2 release", in)
	if s, a, b := ver.stringAtOffset(0, TextGranularitySentence); s != "v1.2 release" || a != 0 || b != int32(ver.runeCount) {
		t.Fatalf("ASCII version split wrongly = (%q,%d,%d)", s, a, b)
	}

	// buildCheckpoints boundaries at 64, 65, and 128 runes.
	cp64, rc64 := buildCheckpoints(strings.Repeat("a", 64))
	cp65, rc65 := buildCheckpoints(strings.Repeat("a", 65))
	cp128, rc128 := buildCheckpoints(strings.Repeat("a", 128))
	if rc64 != 64 || len(cp64) != 1 || rc65 != 65 || len(cp65) != 2 || rc128 != 128 || len(cp128) != 2 {
		t.Fatalf("checkpoint boundaries wrong: 64=%v 65=%v 128=%v", cp64, cp65, cp128)
	}

	// P1-1: Reentrant SetWindowBounds / SetFocused / same-pointer SetRoot, callback panic keeping dirty,
	// and Close() stopping subsequent field callbacks immediately.
	h := newTextTestHandler()
	h.fields["tf"] = &textTestField{
		text: "abc", anchor: 0, caret: 2, markStart: -1, focused: true, axTextTarget: true, returnOK: true,
		lines: []platform.TextLine{makeSimpleLine("abc", 10, 10, 20, false)},
	}
	h.fields["tf2"] = &textTestField{text: "def", anchor: -1, caret: -1, markStart: -1, returnOK: true}
	h.focusedID = "tf"
	root := &platform.AXNode{
		ID: "win", Role: "window", Label: "W", W: 400, H: 200, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "tf", Role: "textfield", Label: "T1", X: 10, Y: 10, W: 200, H: 30, Focused: true, Checked: -1, Actions: []string{"focus", "set_value"}},
			{ID: "tf2", Role: "textfield", Label: "T2", X: 10, Y: 50, W: 200, H: 30, Checked: -1, Actions: []string{"focus", "set_value"}},
		},
	}
	busName, mgr, w, client, posted := startTextTestServer(t, root, h)
	tfObj := client.Object(busName, nodePathByRawID(t, mgr, w.winEpoch, "tf"))

	// Same-pointer SetRoot inside TextLines aborts stale publish and leaves dirty=true.
	h.mu.Lock()
	h.onTextLines = func(string) {
		h.onTextLines = nil
		w.SetRoot(root)
	}
	h.mu.Unlock()
	w.SetRoot(root)
	w.Update()
	if !w.dirty {
		t.Fatal("same-pointer reentrant SetRoot must leave dirty=true")
	}
	w.Update()
	if w.dirty {
		t.Fatal("follow-up Update must commit and clear dirty")
	}

	// SetWindowBounds and SetFocused during !dirty refresh abort outer stale cache writeback.
	h.mu.Lock()
	h.onTextLines = func(string) {
		h.onTextLines = nil
		w.SetWindowBounds(image.Rect(5, 5, 405, 205), image.Rect(5, 5, 405, 205))
	}
	h.mu.Unlock()
	w.Update()
	if !w.hasBounds || w.inner.Min.X != 5 {
		t.Fatal("SetWindowBounds during refresh did not apply")
	}
	h.mu.Lock()
	h.onTextLines = func(string) {
		h.onTextLines = nil
		w.SetFocused(false)
	}
	h.mu.Unlock()
	w.Update()
	if w.focused {
		t.Fatal("SetFocused during refresh did not apply")
	}

	// Panic inside TextLines keeps dirty=true so the next Update publishes.
	h.mu.Lock()
	h.onTextLines = func(string) {
		h.onTextLines = nil
		panic("boom")
	}
	h.mu.Unlock()
	w.SetRoot(root)
	func() {
		defer func() { _ = recover() }()
		w.Update()
	}()
	if !w.dirty {
		t.Fatal("callback panic must preserve dirty=true")
	}
	w.Update()
	if w.dirty {
		t.Fatal("post-panic Update must succeed")
	}

	// P1-4 + P2-5: executeTextWriteSlot rejects node.Secure mismatch; RemoveSelection checks live state.
	var ok bool
	h.mu.Lock()
	h.fields["tf"].anchor, h.fields["tf"].caret = 1, 1
	h.mu.Unlock()
	// Snapshot still thinks [0,2) is selected; live TextState is collapsed -> RemoveSelection returns false.
	callAsync(t, posted, func() {
		if err := tfObj.Call(textIface+".RemoveSelection", 0, int32(0)).Store(&ok); err != nil || ok {
			t.Fatalf("live-collapsed RemoveSelection = (%v,%v), want (false,nil)", ok, err)
		}
	})
	// Reversed live selection folds to SelStart.
	h.mu.Lock()
	h.fields["tf"].anchor, h.fields["tf"].caret = 3, 1
	h.mu.Unlock()
	callAsync(t, posted, func() {
		if err := tfObj.Call(textIface+".RemoveSelection", 0, int32(0)).Store(&ok); err != nil || !ok {
			t.Fatalf("reversed RemoveSelection = (%v,%v), want (true,nil)", ok, err)
		}
	})
	if h.fields["tf"].anchor != 1 || h.fields["tf"].caret != 1 {
		t.Fatalf("reversed RemoveSelection folded to (%d,%d), want (1,1)", h.fields["tf"].anchor, h.fields["tf"].caret)
	}
	// Early-exit invalid queued write releases readSeq so subsequent valid write runs.
	callAsync(t, posted, func() {
		if err := tfObj.Call(editableTextIface+".InsertText", 0, int32(999), "x", int32(-1)).Store(&ok); err != nil || ok {
			t.Fatalf("OOB InsertText = (%v,%v), want (false,nil)", ok, err)
		}
		if err := tfObj.Call(textIface+".SetCaretOffset", 0, int32(2)).Store(&ok); err != nil || !ok {
			t.Fatalf("post-rejected SetCaretOffset = (%v,%v), want (true,nil)", ok, err)
		}
	})
	// Secure mismatch check in executeTextWriteSlot.
	q := newEpochWriteQueue(1, w.winEpoch)
	_, slot, _ := q.reserve()
	q.submit(slot.seq, writeRequest{kind: writeSetCaretOffset, actionNodeID: "tf", secure: true, pubEpoch: w.pubEpoch, winEpoch: w.winEpoch})
	claimed := q.drainReady()
	w.executeTextWriteSlot(q, claimed, root.Children[0])
	if res := <-claimed.resultCh; res.status != outcomeFalse {
		t.Fatalf("secure mismatch must settle false, got %+v", res)
	}

	// Close() inside first field callback stops remaining callbacks immediately.
	calls := 0
	h.mu.Lock()
	h.onTextLines = func(string) {
		calls++
		w.Close()
	}
	h.onUnfocusedLines = func(string) {
		calls++
		w.Close()
	}
	h.mu.Unlock()
	w.Update()
	if calls != 1 {
		t.Fatalf("Close inside first text callback invoked %d callbacks, want 1", calls)
	}
}

type noFocusHandler struct {
	platform.Handler
	markStart int
	setCalls  int
}

func (h *noFocusHandler) TextState() (platform.TextState, bool) {
	return platform.TextState{Text: "abc", MarkStart: h.markStart, MarkEnd: 1}, true
}

func (h *noFocusHandler) AXSetValue(string, string) {
	h.setCalls++
}

func TestTextR2Regressions(t *testing.T) {
	in := textBuildInput{fieldRect: fieldRectDefault(), fieldWinRect: rectI32{0, 0, 400, 40}, scale: 1}

	// P2: double trailing empty line rejected; CJK chained punctuation and ellipsis split cleanly.
	doubleTrail := platform.AccessibleText{
		ID: "dt", Text: "ab\n",
		Lines: []platform.TextLine{
			{Start: 0, End: 3, Clusters: ones(3)},
			{Start: 3, End: 3},
			{Start: 3, End: 3},
		},
	}
	if _, ok := validateTextLines(doubleTrail); ok {
		t.Fatal("double trailing empty line must be rejected")
	}
	for _, tc := range []struct {
		text  string
		want0 string
		want1 string
	}{
		{"你好！？下一句", "你好！？", "下一句"},
		{"你好……下一句", "你好……", "下一句"},
		{"v1.2 release", "v1.2 release", ""},
	} {
		pt := buildStaticPubText(tc.text, in)
		s0, _, _ := pt.stringAtOffset(0, TextGranularitySentence)
		s1, _, _ := pt.textAtBoundary(0, TextBoundarySentenceStart, 1)
		if s0 != tc.want0 || s1 != tc.want1 {
			t.Fatalf("sentence split %q = (%q, %q), want (%q, %q)", tc.text, s0, s1, tc.want0, tc.want1)
		}
	}

	// P1-1: SetFocused / SetWindowBounds set dirty=true before publishCurrentTree so
	// callback panic or reentrant Update() keeps dirty=true until committed.
	h := newTextTestHandler()
	h.fields["tf"] = &textTestField{
		text: "abc", anchor: 0, caret: 2, markStart: -1, focused: true, axTextTarget: true, returnOK: true,
		lines: []platform.TextLine{makeSimpleLine("abc", 10, 10, 20, false)},
	}
	h.focusedID = "tf"
	root := &platform.AXNode{
		ID: "win", Role: "window", Label: "W", W: 400, H: 200, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "tf", Role: "textfield", Label: "T1", X: 10, Y: 10, W: 200, H: 30, Focused: true, Checked: -1, Actions: []string{"focus", "set_value"}},
		},
	}
	busName, mgr, w, client, posted := startTextTestServer(t, root, h)
	tfObj := client.Object(busName, nodePathByRawID(t, mgr, w.winEpoch, "tf"))

	h.mu.Lock()
	h.onTextLines = func(string) {
		h.onTextLines = nil
		panic("bounds boom")
	}
	h.mu.Unlock()
	func() {
		defer func() { _ = recover() }()
		w.SetWindowBounds(image.Rect(2, 2, 402, 202), image.Rect(2, 2, 402, 202))
	}()
	if !w.dirty {
		t.Fatal("SetWindowBounds panic must preserve dirty=true")
	}
	w.Update()
	if w.dirty {
		t.Fatal("Update after SetWindowBounds panic must clear dirty")
	}

	h.mu.Lock()
	h.onTextLines = func(string) {
		h.onTextLines = nil
		w.Update()
	}
	h.mu.Unlock()
	w.SetFocused(false)
	if w.dirty {
		t.Fatal("reentrant Update inside SetFocused should commit cleanly")
	}

	// P1-2: TextLines returning false after SetRoot or Close must NOT call UnfocusedTextLines.
	ufCalls := 0
	h.mu.Lock()
	h.fields["tf"].returnOK = false
	h.onUnfocusedLines = func(string) { ufCalls++ }
	h.onTextLines = func(string) {
		h.onTextLines = nil
		w.SetRoot(root)
	}
	h.mu.Unlock()
	w.SetRoot(root)
	w.Update()
	if ufCalls != 0 {
		t.Fatalf("SetRoot inside TextLines must suppress UnfocusedTextLines, got %d", ufCalls)
	}
	h.mu.Lock()
	h.fields["tf"].returnOK = true
	h.onUnfocusedLines = nil
	h.mu.Unlock()
	w.Update()

	// P1-3: Reentrant mutation inside TextInputFocused/TextState/AXTextTarget/TextLines aborts writes.
	mutateCases := []struct {
		name   string
		hook   string
		method string
		args   []any
		mutate func()
	}{
		{"SetTextContents_focus_readonly", "focus", editableTextIface + ".SetTextContents", []any{"x"}, func() {
			ro := *root
			c := *root.Children[0]
			c.ReadOnly = true
			ro.Children = []*platform.AXNode{&c}
			w.SetRoot(&ro)
		}},
		{"InsertText_axtarget_disabled", "axtarget", editableTextIface + ".InsertText", []any{int32(0), "z", int32(-1)}, func() {
			ro := *root
			c := *root.Children[0]
			c.Disabled = true
			ro.Children = []*platform.AXNode{&c}
			w.SetRoot(&ro)
		}},
		{"EmptyDelete_textstate_secure", "textstate", editableTextIface + ".DeleteText", []any{int32(0), int32(0)}, func() {
			ro := *root
			c := *root.Children[0]
			c.Secure = true
			ro.Children = []*platform.AXNode{&c}
			w.SetRoot(&ro)
		}},
		{"RemoveSelection_textlines_removed", "textlines", textIface + ".RemoveSelection", []any{int32(0)}, func() {
			ro := *root
			ro.Children = nil
			w.SetRoot(&ro)
		}},
		{"SetCaret_textstate_aba", "textstate", textIface + ".SetCaretOffset", []any{int32(1)}, func() {
			w.byKey[nodeKey{hasRawID: true, rawID: "tf"}] = nodeEntry{id: 999999, incarnation: 999999}
		}},
	}
	for _, tc := range mutateCases {
		outbound := 0
		h.mu.Lock()
		h.fields["tf"].anchor, h.fields["tf"].caret = 0, 2
		h.onFocusCheck = nil
		h.onAXTextTarget = nil
		h.onTextState = nil
		h.onTextLines = nil
		h.onReplace = func(int, int, string) { outbound++ }
		h.onSelect = func(int, int) { outbound++ }
		h.onSetValue = func(string, string) { outbound++ }
		fired := false
		trigger := func() {
			if !fired {
				fired = true
				tc.mutate()
			}
		}
		switch tc.hook {
		case "focus":
			h.onFocusCheck = func(string) { trigger() }
		case "axtarget":
			h.onAXTextTarget = func(string) { trigger() }
		case "textstate":
			h.onTextState = trigger
		case "textlines":
			h.onTextLines = func(string) { trigger() }
		}
		h.mu.Unlock()
		var ok bool
		callAsync(t, posted, func() {
			if err := tfObj.Call(tc.method, 0, tc.args...).Store(&ok); err != nil || ok {
				t.Fatalf("%s = (%v,%v), want (false,nil)", tc.name, ok, err)
			}
		})
		if outbound != 0 {
			t.Fatalf("%s executed %d outbound writes after reentrant mutation", tc.name, outbound)
		}
		// Restore clean snapshot for next subcase.
		h.mu.Lock()
		h.onFocusCheck = nil
		h.onAXTextTarget = nil
		h.onTextState = nil
		h.onTextLines = nil
		h.onReplace = nil
		h.onSelect = nil
		h.onSetValue = nil
		h.mu.Unlock()
		w.byKey = nil
		w.SetRoot(root)
		w.Update()
		tfObj = client.Object(busName, nodePathByRawID(t, mgr, w.winEpoch, "tf"))
	}

	// DE-1 A1: RemoveSelection reads live directed Caret from TextLines (ignoring non-composing SelectionReversed=false).
	h.mu.Lock()
	h.fields["tf"].anchor, h.fields["tf"].caret = 3, 1
	h.mu.Unlock()
	var ok bool
	callAsync(t, posted, func() {
		if err := tfObj.Call(textIface+".RemoveSelection", 0, int32(0)).Store(&ok); err != nil || !ok {
			t.Fatalf("DE-1 RemoveSelection = (%v,%v), want (true,nil)", ok, err)
		}
	})
	if h.fields["tf"].anchor != 1 || h.fields["tf"].caret != 1 {
		t.Fatalf("DE-1 RemoveSelection folded to (%d,%d), want live.Caret (1,1)", h.fields["tf"].anchor, h.fields["tf"].caret)
	}
	// Fallback to st.SelEnd when TextLines returns false.
	h.mu.Lock()
	h.fields["tf"].anchor, h.fields["tf"].caret = 0, 2
	h.mu.Unlock()
	w.Update()
	h.mu.Lock()
	h.fields["tf"].anchor, h.fields["tf"].caret = 3, 1
	h.fields["tf"].returnOK = false
	h.mu.Unlock()
	callAsync(t, posted, func() {
		if err := tfObj.Call(textIface+".RemoveSelection", 0, int32(0)).Store(&ok); err != nil || !ok {
			t.Fatalf("DE-1 fallback RemoveSelection = (%v,%v), want (true,nil)", ok, err)
		}
	})
	if h.fields["tf"].anchor != 3 || h.fields["tf"].caret != 3 {
		t.Fatalf("DE-1 fallback folded to (%d,%d), want st.SelEnd (3,3)", h.fields["tf"].anchor, h.fields["tf"].caret)
	}

	// P1-2 (Close branch): Close inside TextLines returning false suppresses UnfocusedTextLines.
	ufCalls = 0
	h.mu.Lock()
	h.onUnfocusedLines = func(string) { ufCalls++ }
	h.onTextLines = func(string) {
		h.onTextLines = nil
		w.Close()
	}
	h.mu.Unlock()
	w.SetRoot(root)
	w.Update()
	if ufCalls != 0 {
		t.Fatalf("Close inside TextLines must suppress UnfocusedTextLines, got %d", ufCalls)
	}

	// P1-4: Staged SetRoot before Update() without TextInputFocusHandler uses live node.Focused.
	nfh := &noFocusHandler{markStart: 0}
	mgr2 := newBusManager(busManagerConfig{onExternal: func() {}})
	w2 := newWindowAdapter(mgr2, nfh, 1, func(func()) {}, nil)
	defer w2.Close()
	w2.active = true
	w2.winEpoch = 1
	w2.pubEpoch = 1
	w2.root = root
	w2.byKey = map[nodeKey]nodeEntry{{hasRawID: true, rawID: "tf"}: {id: 1, incarnation: 1}}
	w2.focusedFieldID = "" // stale before Update()
	q2 := newEpochWriteQueue(1, 1)
	_, slFocused, _ := q2.reserve()
	q2.submit(slFocused.seq, writeRequest{kind: writeSetTextContents, actionNodeID: "tf", valueStr: "x", nodeID: 1, incarnation: 1, pubEpoch: 1, winEpoch: 1, fp: captureFingerprint(root.Children[0])})
	clFocused := q2.drainReady()
	w2.executeWriteSlot(q2, clFocused)
	if res := <-clFocused.resultCh; res.status != outcomeFalse || nfh.setCalls != 0 {
		t.Fatalf("staged focused composing field must reject SetTextContents: res=%+v calls=%d", res, nfh.setCalls)
	}
	unfocusedRoot := &platform.AXNode{
		ID: "win", Role: "window", Label: "W", W: 400, H: 200, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "tf", Role: "textfield", Label: "T1", X: 10, Y: 10, W: 200, H: 30, Focused: false, Checked: -1, Actions: []string{"focus", "set_value"}},
		},
	}
	w2.root = unfocusedRoot
	w2.focusedFieldID = "tf" // stale before Update()
	_, slUnfocused, _ := q2.reserve()
	q2.submit(slUnfocused.seq, writeRequest{kind: writeSetTextContents, actionNodeID: "tf", valueStr: "ok", nodeID: 1, incarnation: 1, pubEpoch: 1, winEpoch: 1, fp: captureFingerprint(unfocusedRoot.Children[0])})
	clUnfocused := q2.drainReady()
	w2.executeWriteSlot(q2, clUnfocused)
	if res := <-clUnfocused.resultCh; res.status != outcomeTrue || nfh.setCalls != 1 {
		t.Fatalf("staged unfocused field must allow SetTextContents: res=%+v calls=%d", res, nfh.setCalls)
	}
}
