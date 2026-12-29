package x11

import (
	"encoding/binary"
	"math"
	"reflect"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func testXDNDAtoms() xdndAtoms {
	return xdndAtoms{
		xdndAware:         1,
		xdndSelection:     2,
		xdndEnter:         3,
		xdndPosition:      4,
		xdndLeave:         5,
		xdndDrop:          6,
		xdndStatus:        7,
		xdndFinished:      8,
		xdndActionCopy:    9,
		xdndActionMove:    10,
		xdndActionLink:    11,
		xdndActionAsk:     12,
		xdndActionPrivate: 13,
		xdndTypeList:      14,
		textURIList:       15,
		gnomeCopiedFiles:  16,
		utf8String:        17,
		textPlainUTF8:     18,
		textPlain:         19,
		textHTML:          20,
		textHTMLUTF8:      24,
		imagePNG:          21,
		imageBMP:          22,
		imageJPEG:         23,
	}
}

type fakeXDNDTransport struct {
	typeList      map[uint64][]uint64
	atomNames     map[uint64]string
	atomLookups   int
	originX       int32
	originY       int32
	scale         float32
	files         []string
	dropData      platform.ClipboardData
	dropErr       error
	lastTimestamp uint64
	statuses      []struct {
		source uint64
		accept bool
		op     platform.DragOperation
	}
	finished []struct {
		source   uint64
		accepted bool
		op       platform.DragOperation
	}
}

func (f *fakeXDNDTransport) readTypeList(source uint64) []uint64 {
	return f.typeList[source]
}

func (f *fakeXDNDTransport) atomName(atom uint64) string {
	f.atomLookups++
	return f.atomNames[atom]
}

func (f *fakeXDNDTransport) translateToLogical(rx, ry int32) (float32, float32, bool) {
	s := f.scale
	if s <= 0 {
		s = 1
	}
	return float32(rx-f.originX) / s, float32(ry-f.originY) / s, true
}

func (f *fakeXDNDTransport) sendStatus(source uint64, accept bool, op platform.DragOperation) {
	f.statuses = append(f.statuses, struct {
		source uint64
		accept bool
		op     platform.DragOperation
	}{source, accept, op})
}

func (f *fakeXDNDTransport) sendFinished(source uint64, accepted bool, op platform.DragOperation) {
	f.finished = append(f.finished, struct {
		source   uint64
		accepted bool
		op       platform.DragOperation
	}{source, accepted, op})
}

func (f *fakeXDNDTransport) readDroppedData(req xdndDropRequest, ts uint64) (platform.ClipboardData, error) {
	f.lastTimestamp = ts
	if f.dropErr != nil {
		return platform.ClipboardData{}, f.dropErr
	}
	d := f.dropData
	if (req.hasURIList || req.hasGnome) && len(d.Files) == 0 {
		d.Files = f.files
	}
	return d, nil
}

type stubExtDragHandler struct {
	events []platform.ExternalDragEvent
	reply  func(platform.ExternalDragEvent) platform.DragOperation
}

func (h *stubExtDragHandler) ExternalDrag(_ platform.Window, e platform.ExternalDragEvent) platform.DragOperation {
	h.events = append(h.events, e)
	if h.reply != nil {
		return h.reply(e)
	}
	return platform.DragNone
}

func TestXDNDPureHelpers(t *testing.T) {
	if got := x11ParentWindowString(0); got != "" {
		t.Fatalf("x11ParentWindowString(0) = %q", got)
	}
	if got := x11ParentWindowString(0x2a); got != "x11:2a" {
		t.Fatalf("x11ParentWindowString(0x2a) = %q", got)
	}

	// Negative root coordinates (e.g. monitor placed left/above primary).
	nx, ny := int16(-120), int16(-40)
	packed := int64(uint32(uint16(nx))<<16 | uint32(uint16(ny)))
	rx, ry := xdndDecodePackedPoint(packed)
	if rx != -120 || ry != -40 {
		t.Fatalf("xdndDecodePackedPoint = (%d, %d), want (-120, -40)", rx, ry)
	}

	raw := make([]byte, 24)
	binary.LittleEndian.PutUint64(raw[0:8], 15)
	binary.LittleEndian.PutUint64(raw[8:16], 0)
	binary.LittleEndian.PutUint64(raw[16:24], 99)
	if atoms := xdndParseAtomList(raw); !reflect.DeepEqual(atoms, []uint64{15, 99}) {
		t.Fatalf("xdndParseAtomList = %v", atoms)
	}

	a := testXDNDAtoms()
	if got := xdndActionFromAtom(&a, a.xdndActionAsk); got != (platform.DragCopy | platform.DragMove | platform.DragLink) {
		t.Fatalf("xdndActionAsk = %v", got)
	}
	if got := xdndActionFromAtom(&a, 999); got != platform.DragNone {
		t.Fatalf("unknown action atom = %v, want DragNone", got)
	}
	if got := xdndActionToAtom(&a, platform.DragLink); got != a.xdndActionLink {
		t.Fatalf("xdndActionToAtom(Link) = %d", got)
	}
	if got := xdndActionToAtom(&a, platform.DragCopy|platform.DragMove|platform.DragLink); got != a.xdndActionCopy {
		t.Fatalf("xdndActionToAtom(Copy|Move|Link) = %d, want %d", got, a.xdndActionCopy)
	}
	if got := xdndConstrainOperation(platform.DragCopy|platform.DragMove|platform.DragLink, platform.DragCopy|platform.DragMove|platform.DragLink); got != platform.DragCopy {
		t.Fatalf("xdndConstrainOperation priority = %v, want DragCopy", got)
	}
	if got := xdndConstrainOperation(platform.DragLink|platform.DragMove, platform.DragLink|platform.DragMove); got != platform.DragLink {
		t.Fatalf("xdndConstrainOperation(Link|Move) = %v, want DragLink", got)
	}
	if got := xdndConstrainFileOperation(platform.DragMove, platform.DragMove); got != platform.DragNone {
		t.Fatalf("xdndConstrainFileOperation(Move-only) = %v, want DragNone", got)
	}
	if got := xdndConstrainFileOperation(platform.DragCopy|platform.DragMove, platform.DragCopy|platform.DragMove); got != platform.DragCopy {
		t.Fatalf("xdndConstrainFileOperation(Copy|Move) = %v, want DragCopy", got)
	}
}

func TestXDNDStateMachine(t *testing.T) {
	a := testXDNDAtoms()
	var st xdndDragState
	tr := &fakeXDNDTransport{
		typeList: map[uint64][]uint64{
			1001: {901, 902, 903, a.textURIList},
		},
		originX: 100,
		originY: 200,
		scale:   2,
		files:   []string{"/tmp/hello world.txt"},
	}
	h := &stubExtDragHandler{
		reply: func(e platform.ExternalDragEvent) platform.DragOperation {
			if e.Formats&platform.ClipboardFiles != 0 && e.X > 0 && e.Y > 0 {
				return platform.DragCopy
			}
			return platform.DragNone
		},
	}

	// 1. XdndEnter with >3 atoms (bit 0 = 1) reads XdndTypeList and tracks version 5.
	st.handleMessage(nil, h, &a, a.xdndEnter, [5]int64{1001, (5 << 24) | 1, 901, 902, 903}, tr)
	if !st.active || st.formats != (platform.ClipboardFiles|platform.ClipboardURLs) || !st.hasURIList || st.version != 5 {
		t.Fatalf("after XdndEnter: %+v", st)
	}

	// 2. XdndPosition translates screen coords via scale and answers XdndStatus(accept=true).
	packed := int64(uint32(uint16(180))<<16 | uint32(uint16(260))) // client (80, 60) -> logical (40, 30)
	st.handleMessage(nil, h, &a, a.xdndPosition, [5]int64{1001, 0, packed, 42, int64(a.xdndActionCopy)}, tr)
	if len(tr.statuses) != 1 || !tr.statuses[0].accept || tr.statuses[0].op != platform.DragCopy {
		t.Fatalf("XdndStatus = %+v", tr.statuses)
	}
	if math.Abs(float64(h.events[0].X-40)) > 0.01 || math.Abs(float64(h.events[0].Y-30)) > 0.01 {
		t.Fatalf("Move logical coords = (%v, %v), want (40, 30)", h.events[0].X, h.events[0].Y)
	}

	// 3. XdndLeave clears state and notifies ExternalDragLeave.
	st.handleMessage(nil, h, &a, a.xdndLeave, [5]int64{1001}, tr)
	if st.active || len(h.events) != 2 || h.events[1].Kind != platform.ExternalDragLeave {
		t.Fatalf("after XdndLeave: st=%+v events=%+v", st, h.events)
	}

	// 4. Unexpected XdndDrop when inactive still replies XdndFinished(accepted=false).
	st.handleMessage(nil, h, &a, a.xdndDrop, [5]int64{1001, 0, 50}, tr)
	if len(tr.finished) != 1 || tr.finished[0].accepted {
		t.Fatalf("inactive XdndDrop finished = %+v", tr.finished)
	}

	// 5. Complete sequence with inline gnome-copied-files type.
	h.events = nil
	tr.statuses = nil
	tr.finished = nil
	st.handleMessage(nil, h, &a, a.xdndEnter, [5]int64{1002, 5 << 24, int64(a.gnomeCopiedFiles)}, tr)
	st.handleMessage(nil, h, &a, a.xdndPosition, [5]int64{1002, 0, packed, 60, int64(a.xdndActionMove)}, tr)
	// handler returns DragCopy while source only asked Move -> constrained to DragNone.
	if len(tr.statuses) != 1 || tr.statuses[0].accept {
		t.Fatalf("Move-only mismatch status = %+v, want rejected", tr.statuses)
	}
	// Allow Copy on next position then Drop.
	st.handleMessage(nil, h, &a, a.xdndPosition, [5]int64{1002, 0, packed, 61, int64(a.xdndActionAsk)}, tr)
	st.handleMessage(nil, h, &a, a.xdndDrop, [5]int64{1002, 0, 62}, tr)
	if len(tr.finished) != 1 || !tr.finished[0].accepted || tr.finished[0].op != platform.DragCopy {
		t.Fatalf("Drop finished = %+v", tr.finished)
	}
	if got := h.events[len(h.events)-1]; got.Kind != platform.ExternalDragDrop || !reflect.DeepEqual(got.Data.Files, tr.files) {
		t.Fatalf("Drop event = %+v", got)
	}

	// 6. Move-only file offer is rejected even if handler returns DragMove, and Drop rejection sends XdndFinished(accepted=false).
	h.events = nil
	tr.statuses = nil
	tr.finished = nil
	origReply := h.reply
	h.reply = func(e platform.ExternalDragEvent) platform.DragOperation {
		if e.Kind == platform.ExternalDragMove {
			return platform.DragMove
		}
		return platform.DragNone
	}
	st.handleMessage(nil, h, &a, a.xdndEnter, [5]int64{1003, 5 << 24, int64(a.textURIList)}, tr)
	st.handleMessage(nil, h, &a, a.xdndPosition, [5]int64{1003, 0, packed, 70, int64(a.xdndActionMove)}, tr)
	if len(tr.statuses) != 1 || tr.statuses[0].accept || tr.statuses[0].op != platform.DragNone {
		t.Fatalf("Move-only file status = %+v, want rejected", tr.statuses)
	}
	st.handleMessage(nil, h, &a, a.xdndDrop, [5]int64{1003, 0, 71}, tr)
	if len(tr.finished) != 1 || tr.finished[0].accepted || tr.finished[0].op != platform.DragNone {
		t.Fatalf("Move-only file drop finished = %+v, want rejected", tr.finished)
	}

	// Copy allowed, but Drop handler rejects (e.g. failed to open/read file).
	tr.statuses = nil
	tr.finished = nil
	h.reply = func(e platform.ExternalDragEvent) platform.DragOperation {
		if e.Kind == platform.ExternalDragMove {
			return platform.DragCopy
		}
		return platform.DragNone
	}
	st.handleMessage(nil, h, &a, a.xdndEnter, [5]int64{1004, 5 << 24, int64(a.textURIList)}, tr)
	st.handleMessage(nil, h, &a, a.xdndPosition, [5]int64{1004, 0, packed, 72, int64(a.xdndActionCopy)}, tr)
	st.handleMessage(nil, h, &a, a.xdndDrop, [5]int64{1004, 0, 73}, tr)
	if len(tr.finished) != 1 || tr.finished[0].accepted || tr.finished[0].op != platform.DragNone {
		t.Fatalf("rejected Drop finished = %+v, want accepted=false", tr.finished)
	}
	h.reply = origReply

	// 7. Leave triggered by window Hide/Close mid-drag.
	h.events = nil
	st.handleMessage(nil, h, &a, a.xdndEnter, [5]int64{1002, 5 << 24, int64(a.textURIList)}, tr)
	st.leave(nil, h)
	if st.active || len(h.events) != 1 || h.events[0].Kind != platform.ExternalDragLeave {
		t.Fatalf("forced leave = (%+v, %+v)", st, h.events)
	}

	// 8. Multi-format Text + HTML + Image + Custom permits DragMove and delivers all formats,
	//    while drop read errors (e.g. ErrDataTooLarge) emit ExternalDragLeave and XdndFinished(accepted=false).
	h.events = nil
	tr.statuses = nil
	tr.finished = nil
	const customAtom = 500
	tr.typeList[2001] = []uint64{a.utf8String, a.textHTML, a.imageBMP, a.imagePNG, customAtom}
	tr.atomNames = map[uint64]string{customAtom: "application/x-ambi-xdnd"}
	tr.dropData = platform.ClipboardData{
		Text:       "hello",
		HTML:       "<i>hello</i>",
		ImageBytes: []byte{1, 2, 3},
		ImageType:  "image/png",
		Custom:     map[string][]byte{"application/x-ambi-xdnd": {7, 8}},
	}
	h.reply = func(e platform.ExternalDragEvent) platform.DragOperation {
		if e.Kind == platform.ExternalDragLeave {
			return platform.DragNone
		}
		if e.Allowed&platform.DragMove != 0 {
			return platform.DragMove
		}
		return platform.DragCopy
	}
	st.handleMessage(nil, h, &a, a.xdndEnter, [5]int64{2001, (5 << 24) | 1}, tr)
	wantRich := platform.ClipboardText | platform.ClipboardHTML | platform.ClipboardImage | platform.ClipboardCustom
	if !st.active || st.formats != wantRich || st.imageTarget != a.imagePNG {
		t.Fatalf("multi-format enter = %+v", st)
	}
	st.handleMessage(nil, h, &a, a.xdndPosition, [5]int64{2001, 0, packed, 80, int64(a.xdndActionMove)}, tr)
	if len(tr.statuses) != 1 || !tr.statuses[0].accept || tr.statuses[0].op != platform.DragMove {
		t.Fatalf("multi-format Move status = %+v", tr.statuses)
	}
	st.handleMessage(nil, h, &a, a.xdndDrop, [5]int64{2001, 0, 81}, tr)
	if len(tr.finished) != 1 || !tr.finished[0].accepted || tr.finished[0].op != platform.DragMove {
		t.Fatalf("multi-format Drop finished = %+v", tr.finished)
	}
	gotDrop := h.events[len(h.events)-1].Data
	if gotDrop.Text != "hello" || gotDrop.HTML != "<i>hello</i>" || gotDrop.ImageType != "image/png" ||
		len(gotDrop.Custom) != 1 || gotDrop.Custom["application/x-ambi-xdnd"][0] != 7 {
		t.Fatalf("multi-format Drop data = %+v", gotDrop)
	}

	h.events = nil
	tr.finished = nil
	tr.dropErr = platform.ErrDataTooLarge
	st.handleMessage(nil, h, &a, a.xdndEnter, [5]int64{2001, (5 << 24) | 1}, tr)
	st.handleMessage(nil, h, &a, a.xdndDrop, [5]int64{2001, 0, 82}, tr)
	if len(tr.finished) != 1 || tr.finished[0].accepted || len(h.events) != 1 || h.events[0].Kind != platform.ExternalDragLeave {
		t.Fatalf("oversized XDND drop = (finished=%+v events=%+v)", tr.finished, h.events)
	}

	// 9. Mixed Files+Text permits DragMove, hasGnome suppresses URLs bit, v0 Drop clears timestamp,
	//    empty XdndTypeList falls back to inline atoms, and text/html;charset=utf-8 is accepted.
	h.events = nil
	tr.statuses = nil
	tr.finished = nil
	tr.dropErr = nil
	tr.dropData = platform.ClipboardData{
		Text:  "mixed-x11-text",
		HTML:  "<p>utf8</p>",
		Files: []string{"/tmp/mixed.txt"},
	}
	st.handleMessage(nil, h, &a, a.xdndEnter, [5]int64{3001, (0 << 24) | 1, int64(a.textURIList), int64(a.gnomeCopiedFiles), int64(a.utf8String)}, tr)
	if !st.active || st.formats != (platform.ClipboardFiles|platform.ClipboardText) {
		t.Fatalf("inline fallback + hasGnome formats = %b", st.formats)
	}
	st.handleMessage(nil, h, &a, a.xdndPosition, [5]int64{3001, 0, packed, 90, int64(a.xdndActionMove)}, tr)
	if len(tr.statuses) != 1 || !tr.statuses[0].accept || tr.statuses[0].op != platform.DragMove {
		t.Fatalf("mixed Files+Text Move status = %+v", tr.statuses)
	}
	st.handleMessage(nil, h, &a, a.xdndDrop, [5]int64{3001, 0, 9999}, tr)
	if tr.lastTimestamp != 0 {
		t.Fatalf("v0 XdndDrop timestamp = %d, want 0 (CurrentTime)", tr.lastTimestamp)
	}
	if len(tr.finished) != 1 || !tr.finished[0].accepted || tr.finished[0].op != platform.DragMove {
		t.Fatalf("mixed Files+Text Drop finished = %+v", tr.finished)
	}
	st.handleMessage(nil, h, &a, a.xdndEnter, [5]int64{3002, 5 << 24, int64(a.textHTMLUTF8)}, tr)
	if st.formats != platform.ClipboardHTML || st.htmlTarget != a.textHTMLUTF8 {
		t.Fatalf("text/html;charset=utf-8 enter = %+v", st)
	}
	st.leave(nil, h)

	// 10. Mixed Files + URLs without standalone Text permits DragMove, and atomName lookups cap at 256.
	h.events = nil
	tr.statuses = nil
	tr.finished = nil
	tr.dropData = platform.ClipboardData{
		Files: []string{"/tmp/shared.pdf"},
		URLs:  []string{"https://ambi.invalid/item"},
	}
	st.handleMessage(nil, h, &a, a.xdndEnter, [5]int64{3003, 5 << 24, int64(a.textURIList)}, tr)
	st.handleMessage(nil, h, &a, a.xdndPosition, [5]int64{3003, 0, packed, 91, int64(a.xdndActionMove)}, tr)
	st.handleMessage(nil, h, &a, a.xdndDrop, [5]int64{3003, 0, 92}, tr)
	if len(tr.finished) != 1 || !tr.finished[0].accepted || tr.finished[0].op != platform.DragMove {
		t.Fatalf("mixed Files+URLs Drop finished = %+v, want DragMove", tr.finished)
	}

	manyAtoms := make([]uint64, 320)
	tr.atomNames = make(map[uint64]string, len(manyAtoms))
	for i := range manyAtoms {
		atom := uint64(4000 + i)
		manyAtoms[i] = atom
		tr.atomNames[atom] = "_NET_SYNTHETIC"
	}
	tr.typeList[3004] = manyAtoms
	tr.atomLookups = 0
	st.handleMessage(nil, h, &a, a.xdndEnter, [5]int64{3004, (5 << 24) | 1}, tr)
	if tr.atomLookups > 256 {
		t.Fatalf("atomLookups = %d, want <= 256", tr.atomLookups)
	}
	st.leave(nil, h)
}

func TestX11ConstrainOperationZeroAllowedReturnsNone(t *testing.T) {
	if got := xdndConstrainOperation(platform.DragCopy|platform.DragMove|platform.DragLink, 0); got != platform.DragNone {
		t.Fatalf("xdndConstrainOperation(..., 0) = %v, want DragNone", got)
	}
	if got := xdndConstrainFileOperation(platform.DragCopy, 0); got != platform.DragNone {
		t.Fatalf("xdndConstrainFileOperation(Copy, 0) = %v, want DragNone", got)
	}
}

func TestX11UnknownActionKeepsAllowedSetExplicitNone(t *testing.T) {
	atoms := testXDNDAtoms()
	var state xdndDragState
	transport := &fakeXDNDTransport{
		scale:    1,
		dropData: platform.ClipboardData{Text: "payload", HasText: true},
	}
	handler := &stubExtDragHandler{
		reply: func(ev platform.ExternalDragEvent) platform.DragOperation {
			if ev.Kind == platform.ExternalDragLeave {
				return platform.DragNone
			}
			return platform.DragCopy
		},
	}
	packed := int64(uint32(uint16(10))<<16 | uint32(uint16(20)))
	state.handleMessage(nil, handler, &atoms, atoms.xdndEnter, [5]int64{4001, 5 << 24, int64(atoms.utf8String)}, transport)
	state.handleMessage(nil, handler, &atoms, atoms.xdndPosition, [5]int64{4001, 0, packed, 11, 99999}, transport)
	state.handleMessage(nil, handler, &atoms, atoms.xdndDrop, [5]int64{4001, 0, 12}, transport)
	if len(handler.events) != 2 {
		t.Fatalf("expected 2 events (Move, Drop), got %d: %+v", len(handler.events), handler.events)
	}
	for idx, ev := range handler.events {
		if !ev.AllowedSet || ev.Allowed != platform.DragNone {
			t.Fatalf("event[%d] = %+v, want AllowedSet=true Allowed=DragNone", idx, ev)
		}
	}
	if len(transport.statuses) != 1 || transport.statuses[0].accept || transport.statuses[0].op != platform.DragNone {
		t.Fatalf("statuses = %+v, want rejected DragNone", transport.statuses)
	}
	if len(transport.finished) != 1 || transport.finished[0].accepted || transport.finished[0].op != platform.DragNone {
		t.Fatalf("finished = %+v, want rejected DragNone", transport.finished)
	}
}

func TestX11DropHasTextEmptyStringDominance(t *testing.T) {
	atoms := testXDNDAtoms()
	var state xdndDragState
	transport := &fakeXDNDTransport{
		scale: 1,
		dropData: platform.ClipboardData{
			Text:    "",
			HasText: true,
			Files:   []string{"/a"},
		},
	}
	handler := &stubExtDragHandler{
		reply: func(ev platform.ExternalDragEvent) platform.DragOperation {
			if ev.Kind == platform.ExternalDragLeave {
				return platform.DragNone
			}
			return platform.DragMove
		},
	}
	packed := int64(uint32(uint16(15))<<16 | uint32(uint16(25)))
	state.handleMessage(nil, handler, &atoms, atoms.xdndEnter, [5]int64{4002, 5 << 24, int64(atoms.textURIList), int64(atoms.utf8String)}, transport)
	state.handleMessage(nil, handler, &atoms, atoms.xdndPosition, [5]int64{4002, 0, packed, 21, int64(atoms.xdndActionMove)}, transport)
	state.handleMessage(nil, handler, &atoms, atoms.xdndDrop, [5]int64{4002, 0, 22}, transport)
	if len(transport.finished) != 1 || !transport.finished[0].accepted || transport.finished[0].op != platform.DragMove {
		t.Fatalf("HasText=true empty string + Files drop finished = %+v, want accepted DragMove", transport.finished)
	}
	if len(handler.events) != 2 || !handler.events[1].AllowedSet || !handler.events[1].Data.HasText {
		t.Fatalf("drop events = %+v, want AllowedSet=true and Data.HasText=true", handler.events)
	}
}
