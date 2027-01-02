package web

import (
	"bytes"
	"errors"
	"image"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

type fakePendingImage struct {
	done      chan struct{}
	closeOnce sync.Once
	png       []byte
	cancels   atomic.Int32
}

func newFakePendingImage(ready bool, png []byte) *fakePendingImage {
	f := &fakePendingImage{done: make(chan struct{}), png: png}
	if ready {
		f.closeDone()
	}
	return f
}

func (f *fakePendingImage) closeDone() {
	f.closeOnce.Do(func() {
		close(f.done)
	})
}

func (f *fakePendingImage) Done() <-chan struct{} { return f.done }
func (f *fakePendingImage) PNG() []byte           { <-f.done; return f.png }
func (f *fakePendingImage) Image() image.Image    { return nil }
func (f *fakePendingImage) Cancel() {
	f.cancels.Add(1)
	f.closeDone()
}

func TestClipboardStateLosslessFIFOSeatsAndUnsupported(t *testing.T) {
	s := newWebClipboardState()

	// Reject URLs and Files synchronously with ErrUnsupported.
	if _, err := s.prepareWrite(platform.ClipboardData{URLs: []string{"https://example.com"}}, false); !errors.Is(err, platform.ErrUnsupported) {
		t.Fatalf("URLs write err = %v, want ErrUnsupported", err)
	}
	if _, err := s.prepareWrite(platform.ClipboardData{Files: []string{"/tmp/a"}}, false); !errors.Is(err, platform.ErrUnsupported) {
		t.Fatalf("Files write err = %v, want ErrUnsupported", err)
	}
	// Reject oversized custom/text via ValidateClipboardData.
	if _, err := s.prepareWrite(platform.ClipboardData{Custom: map[string][]byte{"application/x-empty": {}}}, false); err == nil {
		t.Fatal("empty custom payload should fail validation")
	}

	// Fill 31 inFlight slots + 1 staging slot (=32 total). Seat 32 is reserved by
	// staging, so a 33rd write or clear MUST fail with ErrUnavailable without
	// canceling the active staging image (P1-4).
	var gens []uint64
	for range 31 {
		disp, err := s.prepareWrite(platform.ClipboardData{Text: "w"}, true)
		if err != nil || !disp.sendNow {
			t.Fatalf("prepareWrite failed: disp=%+v err=%v", disp, err)
		}
		gens = append(gens, disp.gen)
	}
	pending := newFakePendingImage(false, []byte{1, 2, 3})
	stDisp, err := s.prepareWrite(platform.ClipboardData{Image: pending}, false)
	if err != nil || stDisp.waitImg != pending || s.staging == nil {
		t.Fatalf("staging 32nd seat failed: disp=%+v err=%v", stDisp, err)
	}
	if _, err := s.prepareWrite(platform.ClipboardData{Text: "overflow33"}, true); !errors.Is(err, platform.ErrUnavailable) {
		t.Fatalf("33rd write while staging active err = %v, want ErrUnavailable", err)
	}
	if _, err := s.prepareClear(); !errors.Is(err, platform.ErrUnavailable) {
		t.Fatalf("33rd clear while staging active err = %v, want ErrUnavailable", err)
	}
	if pending.cancels.Load() != 0 || s.staging == nil {
		t.Fatalf("33rd rejection disturbed active staging: cancels=%d staging=%v", pending.cancels.Load(), s.staging)
	}
	// Settle one inFlight slot to free seat 32, then replace staging with a sync write.
	_, _, wr0, ok0 := s.applyResult(webClipResult{kind: clipResWrite, writeGen: gens[0], ok: true, writtenMask: platform.ClipboardText})
	if !ok0 || wr0.result.Err != nil || wr0.result.Kind != platform.ClipboardWriteSet || wr0.result.Formats != platform.ClipboardText {
		t.Fatalf("W1 settle unexpected: ok=%t wr=%+v", ok0, wr0)
	}
	disp32, err := s.prepareWrite(platform.ClipboardData{Text: "final32"}, true)
	if err != nil || !disp32.sendNow || len(s.inFlight) != 31 || pending.cancels.Load() != 1 {
		t.Fatalf("sync replace after freeing seat failed: err=%v len=%d cancels=%d", err, len(s.inFlight), pending.cancels.Load())
	}
	if _, err := s.prepareWrite(platform.ClipboardData{Text: "fill32"}, true); err != nil {
		t.Fatalf("fill32 failed: %v", err)
	}
	if _, err := s.prepareWrite(platform.ClipboardData{Text: "overflow-full"}, true); !errors.Is(err, platform.ErrUnavailable) {
		t.Fatalf("33rd write on full inFlight err = %v, want ErrUnavailable", err)
	}
	if _, err := s.prepareClear(); !errors.Is(err, platform.ErrUnavailable) {
		t.Fatalf("33rd clear on full inFlight err = %v, want ErrUnavailable", err)
	}

	// Verify W2(fail) preserves W1 confirmed (gens[0] already confirmed above).
	if !s.ownsClipboard() || s.formats() != platform.ClipboardText {
		t.Fatalf("W1(ok) did not confirm ownership: owns=%t fmt=%d", s.ownsClipboard(), s.formats())
	}
	_, _, wr1, ok1 := s.applyResult(webClipResult{kind: clipResWrite, writeGen: gens[1], ok: false})
	if !ok1 || wr1.result.Kind != platform.ClipboardWriteSet || !errors.Is(wr1.result.Err, platform.ErrUnavailable) {
		t.Fatalf("W2(fail) settle unexpected: ok=%t wr=%+v", ok1, wr1)
	}
	_, _, _, _ = s.applyResult(webClipResult{}) // unknown result kind ignored
	if txt, ok := s.readConfirmedText(); !ok || txt != "w" {
		t.Fatalf("W2(fail) clobbered W1 confirmed: (%q, %t)", txt, ok)
	}
	// Unknown gen ignored.
	if _, ok := s.settleWriteResult(999999, true, platform.ClipboardText, ClipErrNone); ok {
		t.Fatal("unknown gen should return ok=false")
	}

	// Focus loss never clears confirmed ownership.
	if reads, aborted := s.onFocusLost(); len(reads) != 0 || aborted {
		t.Fatalf("unexpected released reads/aborted: reads=%+v aborted=%t", reads, aborted)
	}
	if !s.ownsClipboard() {
		t.Fatal("onFocusLost cleared confirmed ownership")
	}

	// Drain remaining writes, verify Clear(ok) -> Write(fail) keeps unowned.
	s.inFlight = nil
	clearGen, err := s.prepareClear()
	if err != nil {
		t.Fatal(err)
	}
	failGen, err := s.prepareWrite(platform.ClipboardData{Text: "after-clear", HTML: "<b>x</b>"}, true)
	if err != nil {
		t.Fatal(err)
	}
	wrClear, okClear := s.settleWriteResult(clearGen, true, 0, ClipErrNone)
	if !okClear || wrClear.result.Kind != platform.ClipboardWriteClear || wrClear.result.Err != nil {
		t.Fatalf("Clear(ok) settle unexpected: ok=%t wr=%+v", okClear, wrClear)
	}
	if s.ownsClipboard() || s.formats() != 0 {
		t.Fatalf("Clear(ok) left owned: owns=%t fmt=%d", s.ownsClipboard(), s.formats())
	}
	wrFail, okFail := s.settleWriteResult(failGen.gen, false, 0, ClipErrDataTooLarge)
	if !okFail || wrFail.result.Kind != platform.ClipboardWriteSet || !errors.Is(wrFail.result.Err, platform.ErrDataTooLarge) {
		t.Fatalf("Write(fail) settle unexpected: ok=%t wr=%+v", okFail, wrFail)
	}
	if s.ownsClipboard() {
		t.Fatal("Write(fail) after Clear(ok) restored ownership")
	}

	// Partial writtenMask strips unconfirmed fields cleanly.
	part, err := s.prepareWrite(platform.ClipboardData{
		Text:   "hi",
		HTML:   "<b>hi</b>",
		Image:  newFakePendingImage(true, []byte{9, 8}),
		Custom: map[string][]byte{"application/x-ok": {1}},
	}, true)
	if err != nil || !part.sendNow {
		t.Fatalf("partial write prepare failed: %v", err)
	}
	wrPart, okPart := s.settleWriteResult(part.gen, true, platform.ClipboardText, ClipErrNone)
	if !okPart || wrPart.result.Err != nil || wrPart.result.Formats != platform.ClipboardText {
		t.Fatalf("partial write settle unexpected: ok=%t wr=%+v", okPart, wrPart)
	}
	if s.formats() != platform.ClipboardText || s.confirmed.html != "" || s.confirmed.pngBytes != nil || s.confirmed.custom != nil {
		t.Fatalf("partial writtenMask kept unconfirmed formats: %+v", s.confirmed)
	}
	// Zero writtenMask does not promote ownership and reports ErrUnsupported.
	zeroMask, _ := s.prepareWrite(platform.ClipboardData{Text: "no"}, true)
	_, _ = s.settleWriteResult(clearGen, true, 0, ClipErrNone) // already popped
	wrZero, okZero := s.settleWriteResult(zeroMask.gen, true, 0, ClipErrNone)
	if !okZero || !errors.Is(wrZero.result.Err, platform.ErrUnsupported) {
		t.Fatalf("zero writtenMask settle unexpected: ok=%t wr=%+v", okZero, wrZero)
	}
	if s.confirmed.text != "hi" {
		t.Fatalf("zero writtenMask altered confirmed: %+v", s.confirmed)
	}
}

func TestClipboardStatePlanDPendingImageScenarios(t *testing.T) {
	s := newWebClipboardState()

	// 1. Ready oversized pure image returns ErrDataTooLarge; with Text downgrades to Text-only.
	huge := make([]byte, platform.MaxClipboardImageBytes+1)
	if _, err := s.prepareWrite(platform.ClipboardData{Image: newFakePendingImage(true, huge)}, false); !errors.Is(err, platform.ErrDataTooLarge) {
		t.Fatalf("ready huge pure image err = %v, want ErrDataTooLarge", err)
	}
	downgraded, err := s.prepareWrite(platform.ClipboardData{Text: "keep", Image: newFakePendingImage(true, huge)}, true)
	if err != nil || !downgraded.sendNow || len(downgraded.snap.pngBytes) != 0 || downgraded.snap.text != "keep" {
		t.Fatalf("ready huge image+text downgrade failed: disp=%+v err=%v", downgraded, err)
	}
	// Ready canceled pure image fails synchronously with ErrUnavailable and does NOT disturb active staging.
	liveStaging := newFakePendingImage(false, []byte{4, 5})
	if _, err := s.prepareWrite(platform.ClipboardData{Image: liveStaging}, false); err != nil {
		t.Fatal(err)
	}
	canceledDisp, err := s.prepareWrite(platform.ClipboardData{Image: newFakePendingImage(true, nil)}, false)
	if !errors.Is(err, platform.ErrUnavailable) || canceledDisp.sendNow || canceledDisp.waitImg != nil {
		t.Fatalf("ready canceled pure image should return ErrUnavailable: %+v err=%v", canceledDisp, err)
	}
	if liveStaging.cancels.Load() != 0 || s.staging == nil || s.staging.img != liveStaging {
		t.Fatalf("ready canceled pure image disturbed active staging: cancels=%d staging=%v", liveStaging.cancels.Load(), s.staging)
	}
	_, _ = s.onFocusLost()

	// 2. Async PendingImage completes without replacement or blur -> single combined write + release deferredReads.
	imgOK := newFakePendingImage(false, []byte{1, 2, 3, 4})
	st, err := s.prepareWrite(platform.ClipboardData{Text: "combo", Image: imgOK}, true)
	if err != nil || st.waitImg != imgOK {
		t.Fatalf("async staging failed: %+v err=%v", st, err)
	}
	rd := s.prepareRead(platform.ClipboardText|platform.ClipboardImage, func(platform.ClipboardData, error) {})
	if !rd.deferred {
		t.Fatalf("read during active staging must defer: %+v", rd)
	}
	settle := s.settleStagingEncode(st.gen, []byte{1, 2, 3, 4})
	if !settle.sendWrite || settle.writeGen != st.gen || !bytes.Equal(settle.writeSnap.pngBytes, []byte{1, 2, 3, 4}) || len(settle.releaseReads) != 1 {
		t.Fatalf("unexpected settle: %+v", settle)
	}
	if _, ok := s.settleReadResult(webClipResult{kind: clipResRead, reqID: settle.releaseReads[0].id}); !ok {
		t.Fatal("released read from step 2 was not registered in readReqs")
	}
	// Duplicate settle is idempotent.
	dup := s.settleStagingEncode(st.gen, []byte{9})
	if dup.sendWrite || len(dup.releaseReads) != 0 || dup.scheduleDelivery {
		t.Fatalf("duplicate settle not idempotent: %+v", dup)
	}

	// 3. Same PendingImage instance reused across replacement must NOT self-cancel via hasImageRef.
	shared := newFakePendingImage(false, []byte{7})
	stA, _ := s.prepareWrite(platform.ClipboardData{Image: shared}, false)
	stB, _ := s.prepareWrite(platform.ClipboardData{Text: "b", Image: shared}, true)
	if shared.cancels.Load() != 0 {
		t.Fatalf("reused PendingImage was self-canceled: %d", shared.cancels.Load())
	}
	// Encoding finishes for stB with canceled PNG -> sends Text-only.
	sText := s.settleStagingEncode(stB.gen, nil)
	if !sText.sendWrite || sText.writeSnap.text != "b" || len(sText.writeSnap.pngBytes) != 0 {
		t.Fatalf("canceled image+text did not send Text-only: %+v", sText)
	}
	if s.settleStagingEncode(stA.gen, []byte{7}).sendWrite {
		t.Fatal("stale replaced stA emitted write")
	}

	// 4. Pure async image canceled/oversized sends NO write and reports writeErr.
	pureCancel := newFakePendingImage(false, nil)
	stC, _ := s.prepareWrite(platform.ClipboardData{Image: pureCancel}, false)
	if res := s.settleStagingEncode(stC.gen, nil); res.sendWrite || !errors.Is(res.writeErr, platform.ErrUnavailable) {
		t.Fatalf("pure canceled async image settle unexpected: %+v", res)
	}
	pureOversized := newFakePendingImage(false, huge)
	stBig, _ := s.prepareWrite(platform.ClipboardData{Image: pureOversized}, false)
	if res := s.settleStagingEncode(stBig.gen, huge); res.sendWrite || !errors.Is(res.writeErr, platform.ErrDataTooLarge) {
		t.Fatalf("pure oversized async image settle unexpected: %+v", res)
	}

	// 5. Focus loss cancels staging via hasImageRef, reports abortedStaging=true, and releases deferredReads.
	blurImg := newFakePendingImage(false, []byte{5})
	stBlur, _ := s.prepareWrite(platform.ClipboardData{Image: blurImg}, false)
	rdBlur := s.prepareRead(platform.ClipboardText, func(platform.ClipboardData, error) {})
	if !rdBlur.deferred {
		t.Fatal("expected deferred read before blur")
	}
	released, abortedStaging := s.onFocusLost()
	if !abortedStaging || blurImg.cancels.Load() != 1 || len(released) != 1 || s.staging != nil {
		t.Fatalf("blur did not cancel staging and release read: aborted=%t cancels=%d released=%d", abortedStaging, blurImg.cancels.Load(), len(released))
	}
	if _, ok := s.settleReadResult(webClipResult{kind: clipResRead, reqID: released[0].id}); !ok {
		t.Fatal("released deferred read was not registered in readReqs")
	}
	if res := s.settleStagingEncode(stBlur.gen, []byte{5}); res.sendWrite {
		t.Fatal("blurred staging emitted write")
	}

	// 6. Replacement with deferredReads moves old staging to retired (does not cancel until retired finishes).
	retImg := newFakePendingImage(false, []byte{8, 8})
	stRet, _ := s.prepareWrite(platform.ClipboardData{Text: "old", Image: retImg}, true)
	var gotRetired platform.ClipboardData
	var gotRetErr error
	s.prepareRead(platform.ClipboardText|platform.ClipboardImage, func(d platform.ClipboardData, err error) {
		gotRetired = d
		gotRetErr = err
	})
	if _, err := s.prepareWrite(platform.ClipboardData{Text: "new"}, true); err != nil {
		t.Fatal(err)
	}
	if retImg.cancels.Load() != 0 || len(s.retired) != 1 {
		t.Fatalf("retired staging canceled prematurely: cancels=%d retired=%d", retImg.cancels.Load(), len(s.retired))
	}
	retSettle := s.settleStagingEncode(stRet.gen, []byte{8, 8})
	if retSettle.sendWrite || !retSettle.scheduleDelivery || retImg.cancels.Load() != 1 {
		t.Fatalf("retired settlement mismatch: send=%t sched=%t cancels=%d", retSettle.sendWrite, retSettle.scheduleDelivery, retImg.cancels.Load())
	}
	dRet, ok := s.popPendingDelivery()
	if !ok {
		t.Fatal("missing lazy pending delivery for retired read")
	}
	gotRetired, gotRetErr = materializeDelivery(dRet, false)
	if gotRetErr != nil || gotRetired.Text != "old" || !bytes.Equal(gotRetired.ImageBytes, []byte{8, 8}) {
		t.Fatalf("retired deferred read got (%+v, %v)", gotRetired, gotRetErr)
	}

	// 7. Retired pure image exceeding 64 MiB reports ErrDataTooLarge to image reader.
	retHuge := newFakePendingImage(false, huge)
	stRetHuge, _ := s.prepareWrite(platform.ClipboardData{Image: retHuge}, false)
	s.prepareRead(platform.ClipboardImage, func(platform.ClipboardData, error) {})
	_, _ = s.prepareWrite(platform.ClipboardData{Text: "replace"}, true)
	hugeSettle := s.settleStagingEncode(stRetHuge.gen, huge)
	dHuge, ok := s.popPendingDelivery()
	if !hugeSettle.scheduleDelivery || !ok {
		t.Fatalf("retired huge image missing pending delivery: %+v", hugeSettle)
	}
	if _, err := materializeDelivery(dHuge, false); !errors.Is(err, platform.ErrDataTooLarge) {
		t.Fatalf("retired huge image err = %v, want ErrDataTooLarge", err)
	}

	// 8. Retired 64-way image read shares one read-only PNG slice without pre-cloning 64 copies.
	if got := s.totalPendingReads(); got != 0 {
		t.Fatalf("totalPendingReads before step 8 = %d, want 0", got)
	}
	sharedPNG := []byte{1, 2, 3, 4, 5, 6}
	ret64 := newFakePendingImage(false, sharedPNG)
	stRet64, err := s.prepareWrite(platform.ClipboardData{Image: ret64}, false)
	if err != nil {
		t.Fatalf("prepareWrite(ret64) err = %v", err)
	}
	for i := range maxClipReads {
		d := s.prepareRead(platform.ClipboardImage, func(platform.ClipboardData, error) {})
		if !d.deferred || d.scheduleDelivery {
			t.Fatalf("ret64 read[%d] dispatch = %+v, want deferred", i, d)
		}
	}
	if _, err := s.prepareWrite(platform.ClipboardData{Text: "replace64"}, true); err != nil {
		t.Fatalf("prepareWrite(replace64) err = %v", err)
	}
	s.settleStagingEncode(stRet64.gen, sharedPNG)
	if len(s.pendingDeliveries) != maxClipReads {
		t.Fatalf("pendingDeliveries len = %d, want %d", len(s.pendingDeliveries), maxClipReads)
	}
	if len(s.pendingDeliveries[0].sharedPNG) == 0 || len(s.pendingDeliveries[maxClipReads-1].sharedPNG) == 0 {
		t.Fatalf("retired pendingDeliveries missing sharedPNG: first=%d last=%d", len(s.pendingDeliveries[0].sharedPNG), len(s.pendingDeliveries[maxClipReads-1].sharedPNG))
	}
	if &s.pendingDeliveries[0].sharedPNG[0] != &s.pendingDeliveries[maxClipReads-1].sharedPNG[0] {
		t.Fatal("retired pendingDeliveries pre-cloned PNG instead of sharing one slice")
	}
	// Quitting before delivery skips cloning and returns ErrCanceled.
	if _, err := materializeDelivery(s.pendingDeliveries[0], true); !errors.Is(err, platform.ErrCanceled) {
		t.Fatalf("materializeDelivery(quitting=true) err = %v, want ErrCanceled", err)
	}
	s.pendingDeliveries = nil
}

func TestClipboardStateReadsOverloadTeardownAndPasteGate(t *testing.T) {
	s := newWebClipboardState()

	// Empty want enqueues lazy pending delivery instead of detached closure.
	dispEmpty := s.prepareRead(0, func(platform.ClipboardData, error) {})
	if !dispEmpty.scheduleDelivery {
		t.Fatal("empty want should schedule lazy pending delivery")
	}
	dEmpty, ok := s.popPendingDelivery()
	if !ok {
		t.Fatal("missing empty want pending delivery")
	}
	if _, err := materializeDelivery(dEmpty, false); err != nil {
		t.Fatalf("empty want materialize err = %v, want nil", err)
	}

	// Fill 64 read slots; 65th enqueues ErrUnavailable into pendingDeliveries.
	ids := make([]uint64, 0, maxClipReads)
	for range maxClipReads {
		d := s.prepareRead(platform.ClipboardText, func(platform.ClipboardData, error) {})
		if d.scheduleDelivery || d.deferred {
			t.Fatalf("unexpected read dispatch: %+v", d)
		}
		ids = append(ids, d.id)
	}
	d65 := s.prepareRead(platform.ClipboardText, func(platform.ClipboardData, error) {})
	if !d65.scheduleDelivery {
		t.Fatal("65th read should fail via pendingDeliveries")
	}
	d65Item, ok := s.popPendingDelivery()
	if !ok {
		t.Fatal("missing 65th pending delivery")
	}
	if _, err65 := materializeDelivery(d65Item, false); !errors.Is(err65, platform.ErrUnavailable) {
		t.Fatalf("65th read err = %v, want ErrUnavailable", err65)
	}

	// Valid read settlement with HTML + Custom + valid image + unsupported MIME/error code handling + unknown ID ignored.
	resOK, found, _, _ := s.applyResult(webClipResult{
		kind:       clipResRead,
		reqID:      ids[0],
		errCode:    ClipErrNone,
		text:       "hello",
		html:       "<b>hi</b>",
		imageType:  "image/png",
		imageBytes: []byte{1},
		custom:     map[string][]byte{"application/x-ok": {2}},
	})
	if !found || resOK.err != nil || resOK.data.Text != "hello" || !resOK.data.HasText {
		t.Fatalf("settleReadResult ok failed: found=%t res=%+v", found, resOK)
	}
	dAll := s.prepareRead(platform.ClipboardHTML|platform.ClipboardCustom|platform.ClipboardImage, func(platform.ClipboardData, error) {})
	resAll, _ := s.settleReadResult(webClipResult{
		kind:       clipResRead,
		reqID:      dAll.id,
		errCode:    ClipErrNone,
		html:       "<i>ok</i>",
		imageType:  "image/png",
		imageBytes: []byte{3},
		custom:     map[string][]byte{"application/x-a": {4}},
	})
	if resAll.err != nil || resAll.data.HTML != "<i>ok</i>" || len(resAll.data.Custom["application/x-a"]) != 1 || len(resAll.data.ImageBytes) != 1 {
		t.Fatalf("settleReadResult HTML/Custom/Image failed: %+v", resAll)
	}
	dBadCustom := s.prepareRead(platform.ClipboardCustom, func(platform.ClipboardData, error) {})
	resBadCustom, _ := s.settleReadResult(webClipResult{
		kind:    clipResRead,
		reqID:   dBadCustom.id,
		errCode: ClipErrNone,
		custom:  map[string][]byte{"text/plain": {1}},
	})
	if resBadCustom.err == nil {
		t.Fatal("reserved custom key should fail ValidateReadableClipboardData")
	}
	resErr, _ := s.settleReadResult(webClipResult{kind: clipResRead, reqID: ids[1], errCode: ClipErrDataTooLarge})
	if !errors.Is(resErr.err, platform.ErrDataTooLarge) {
		t.Fatalf("ClipErrDataTooLarge mapped to %v", resErr.err)
	}
	// Request wanting image receives ErrDataTooLarge when MIME is not allowed.
	dImg := s.prepareRead(platform.ClipboardImage, func(platform.ClipboardData, error) {})
	resBadMIME, _ := s.settleReadResult(webClipResult{kind: clipResRead, reqID: dImg.id, errCode: ClipErrNone, imageType: "image/webp", imageBytes: []byte{1}})
	if !errors.Is(resBadMIME.err, platform.ErrDataTooLarge) {
		t.Fatalf("bad MIME err = %v, want ErrDataTooLarge", resBadMIME.err)
	}
	if _, ok := s.settleReadResult(webClipResult{kind: clipResRead, reqID: 99999}); ok {
		t.Fatal("unknown reqID should return ok=false")
	}

	// Clip result queue overload (count cap AND byte cap) degrades to placeholder instead of dropping reqID/writeGen.
	s.pushClipResultLocked(webClipResult{kind: clipResRead, reqID: 555, estBytes: maxClipResultQueueBytes + 1})
	byteOver, _ := s.popClipResultLocked()
	if !byteOver.placeholder || byteOver.errCode != ClipErrDataTooLarge {
		t.Fatalf("byte-cap overload did not downgrade to placeholder: %+v", byteOver)
	}
	for i := range maxClipResultQueue {
		s.pushClipResultLocked(webClipResult{kind: clipResRead, reqID: uint64(i + 1), estBytes: 1024})
	}
	s.pushClipResultLocked(webClipResult{kind: clipResRead, reqID: 777, estBytes: 1024})
	s.pushClipResultLocked(webClipResult{kind: clipResWrite, writeGen: 888, ok: true, estBytes: 1024})
	if s.normalClipResultCount != maxClipResultQueue || len(s.clipResults) != maxClipResultQueue+2 {
		t.Fatalf("overload accounting mismatch: normal=%d total=%d", s.normalClipResultCount, len(s.clipResults))
	}
	var lastRead, lastWrite webClipResult
	for {
		r, ok := s.popClipResultLocked()
		if !ok {
			break
		}
		if r.reqID == 777 {
			lastRead = r
		}
		if r.writeGen == 888 {
			lastWrite = r
		}
	}
	if !lastRead.placeholder || lastRead.errCode != ClipErrDataTooLarge || !lastWrite.placeholder || lastWrite.ok {
		t.Fatalf("overload placeholders invalid: read=%+v write=%+v", lastRead, lastWrite)
	}

	// Paste dual-quota accounting.
	if !s.canEnqueuePasteLocked(100) {
		t.Fatal("empty paste queue rejected 100B")
	}
	for range maxPasteQueueCount {
		s.notePasteEnqueuedLocked(1024)
	}
	if s.canEnqueuePasteLocked(1) {
		t.Fatal("5th paste should be rejected")
	}
	s.notePasteDequeuedLocked(1024)
	if !s.canEnqueuePasteLocked(maxPasteQueueBytes - 3*1024) {
		t.Fatal("exact remaining byte budget rejected")
	}
	if s.canEnqueuePasteLocked(maxPasteQueueBytes - 3*1024 + 1) {
		t.Fatal("over byte budget paste accepted")
	}
	s.clearQueuesLocked()

	// Teardown cancels staging + retired PendingImage and returns all unresolved reads.
	tImg := newFakePendingImage(false, []byte{1})
	_, _ = s.prepareWrite(platform.ClipboardData{Image: tImg}, false)
	s.prepareRead(platform.ClipboardText, func(platform.ClipboardData, error) {})
	rImg := newFakePendingImage(false, []byte{2})
	_, _ = s.prepareWrite(platform.ClipboardData{Image: rImg}, false)
	s.prepareRead(platform.ClipboardImage, func(platform.ClipboardData, error) {})
	canceled := s.beginTeardown()
	if tImg.cancels.Load() != 1 || rImg.cancels.Load() != 1 {
		t.Fatalf("teardown did not cancel pending images: t=%d r=%d", tImg.cancels.Load(), rImg.cancels.Load())
	}
	if len(canceled) != maxClipReads {
		t.Fatalf("teardown canceled %d reads, want %d", len(canceled), maxClipReads)
	}
	select {
	case <-s.quitCh:
	default:
		t.Fatal("teardown did not close quitCh")
	}

	// Paste validation & target authorization matrix (including Secure sync-only).
	if _, ok := validatePasteMsg(webPasteMsg{}); ok {
		t.Fatal("empty paste should fail validation")
	}
	if _, ok := validatePasteMsg(webPasteMsg{imageType: "image/webp", imageBytes: []byte{1}}); ok {
		t.Fatal("unsupported image MIME should fail validation")
	}
	if pd, ok := validatePasteMsg(webPasteMsg{text: "hi", imageType: "image/png", imageBytes: []byte{1, 2}}); !ok || pd.Text != "hi" || pd.ImageType != "image/png" {
		t.Fatalf("valid paste rejected: %+v ok=%t", pd, ok)
	}
	if !s.acceptPasteTarget(webPasteMsg{sessionGen: 0, policyGen: 0, async: false}, textModeSecure, 0, 3, false, 0, nil) {
		t.Fatal("Secure mode must accept synchronous non-image paste")
	}
	if s.acceptPasteTarget(webPasteMsg{sessionGen: 0, policyGen: 0, async: true}, textModeSecure, 0, 3, false, 0, nil) {
		t.Fatal("Secure mode must reject async late paste")
	}
	if s.acceptPasteTarget(webPasteMsg{sessionGen: 0, policyGen: 0, async: false, imageBytes: []byte{1}}, textModeSecure, 0, 3, false, 0, nil) {
		t.Fatal("Secure mode must reject sync paste carrying imageBytes")
	}
	if s.acceptPasteTarget(webPasteMsg{sessionGen: 0, policyGen: 0, async: false}, textModeSecure, 0, 3, false, 0, func() bool { return false }) {
		t.Fatal("Secure mode must reject when stillValid is false")
	}
	if !s.acceptPasteTarget(webPasteMsg{sessionGen: 0, policyGen: 0, async: true}, textModeOff, 0, 1, false, 0, nil) {
		t.Fatal("textModeOff must accept sessionGen=0 paste")
	}
	if s.acceptPasteTarget(webPasteMsg{sessionGen: 0, policyGen: 0}, textModeIME, 7, 2, false, 0, nil) {
		t.Fatal("textModeIME must reject sessionGen=0 paste")
	}
	if s.acceptPasteTarget(webPasteMsg{sessionGen: 2, policyGen: 0}, textModeIME, 0, 2, false, 0, nil) {
		t.Fatal("textModeIME must reject paste with session == 0")
	}
	if s.acceptPasteTarget(webPasteMsg{sessionGen: 2, policyGen: 0}, textModeIME, 7, 2, true, 0, nil) {
		t.Fatal("textModeIME must reject paste while composing")
	}
	if s.acceptPasteTarget(webPasteMsg{sessionGen: 2, policyGen: 0}, textModeIME, 7, 2, false, 1, nil) {
		t.Fatal("stale policyGen must be rejected")
	}
	if !s.acceptPasteTarget(webPasteMsg{sessionGen: 2, policyGen: 0}, textModeIME, 7, 2, false, 0, func() bool { return true }) {
		t.Fatal("valid IME paste rejected")
	}
	if s.acceptPasteTarget(webPasteMsg{sessionGen: 2, policyGen: 0}, textModeIME, 7, 2, false, 0, func() bool { return false }) {
		t.Fatal("stillValid=false must reject paste")
	}

	// Verify dispatch error code mapping completeness.
	if !errors.Is(clipErrorFromCode(ClipErrUnsupported), platform.ErrUnsupported) ||
		!errors.Is(clipErrorFromCode(ClipErrUnavailable), platform.ErrUnavailable) ||
		clipErrorFromCode(ClipErrNone) != nil {
		t.Fatal("clipErrorFromCode mismatch")
	}
}

func TestClipboardStateAsyncWriteResultsAndHasText(t *testing.T) {
	s := newWebClipboardState()
	s.writeHandler = func(platform.ClipboardWriteResult) {}

	// Empty text with HasText=true flows through write -> confirmed -> toClipboardData.
	disp, err := s.prepareWrite(platform.ClipboardData{Text: "", HasText: true}, true)
	if err != nil || !disp.sendNow || !disp.snap.hasText {
		t.Fatalf("prepareWrite empty HasText=true failed: disp=%+v err=%v", disp, err)
	}
	wr, ok := s.settleWriteResult(disp.gen, true, platform.ClipboardText, ClipErrNone)
	if !ok || wr.result.Kind != platform.ClipboardWriteSet || wr.result.Formats != platform.ClipboardText || wr.result.Err != nil {
		t.Fatalf("settle empty text unexpected: ok=%t wr=%+v", ok, wr)
	}
	gotCD := s.confirmed.toClipboardData(platform.ClipboardText, nil)
	if !gotCD.HasText || gotCD.Text != "" {
		t.Fatalf("toClipboardData(empty text) = %+v, want HasText=true Text=\"\"", gotCD)
	}

	// Failed clear preserves confirmed ownership and reports ClipboardWriteClear error.
	clearFailGen, err := s.prepareClear()
	if err != nil {
		t.Fatal(err)
	}
	wrClearFail, okClearFail := s.settleWriteResult(clearFailGen, false, 0, ClipErrUnavailable)
	if !okClearFail || wrClearFail.result.Kind != platform.ClipboardWriteClear || !errors.Is(wrClearFail.result.Err, platform.ErrUnavailable) {
		t.Fatalf("failed clear settle unexpected: ok=%t wr=%+v", okClearFail, wrClearFail)
	}
	if !s.ownsClipboard() || s.formats() != platform.ClipboardText {
		t.Fatalf("failed clear altered confirmed state: owns=%t fmt=%d", s.ownsClipboard(), s.formats())
	}

	// Set with ok=true, writtenMask=0, explicit errCode propagates mapped errCode.
	zeroWithErr, err := s.prepareWrite(platform.ClipboardData{Text: "x", HasText: true}, true)
	if err != nil {
		t.Fatal(err)
	}
	wrZeroErr, okZeroErr := s.settleWriteResult(zeroWithErr.gen, true, 0, ClipErrDataTooLarge)
	if !okZeroErr || !errors.Is(wrZeroErr.result.Err, platform.ErrDataTooLarge) {
		t.Fatalf("zero mask with errCode unexpected: ok=%t wr=%+v", okZeroErr, wrZeroErr)
	}

	// settleReadResult preserves empty HasText=true.
	rd := s.prepareRead(platform.ClipboardText, func(platform.ClipboardData, error) {})
	rr, okRead := s.settleReadResult(webClipResult{kind: clipResRead, reqID: rd.id, errCode: ClipErrNone, hasText: true, text: ""})
	if !okRead || rr.err != nil || !rr.data.HasText || rr.data.Text != "" {
		t.Fatalf("settleReadResult(empty HasText=true) = (%+v, %t)", rr, okRead)
	}

	// validatePasteMsg accepts empty HasText=true and preserves HasText.
	pd, okPaste := validatePasteMsg(webPasteMsg{hasText: true, text: ""})
	if !okPaste || !pd.HasText || pd.Text != "" {
		t.Fatalf("validatePasteMsg(empty HasText=true) = (%+v, %t)", pd, okPaste)
	}

	// beginTeardown clears writeHandler.
	s.beginTeardown()
	if s.writeHandler != nil {
		t.Fatal("beginTeardown did not clear writeHandler")
	}
}

func TestClipboardAbortOnFatalZeroCallbacks(t *testing.T) {
	s := newWebClipboardState()
	img := newFakePendingImage(false, nil)
	if _, err := s.prepareWrite(platform.ClipboardData{Image: img}, false); err != nil {
		t.Fatalf("prepareWrite(pending image): %v", err)
	}
	readCalled := false
	s.prepareRead(platform.ClipboardText, func(platform.ClipboardData, error) {
		readCalled = true
	})
	s.writeHandler = func(platform.ClipboardWriteResult) {
		t.Fatal("abortOnFatal must not invoke writeHandler")
	}

	s.abortOnFatal()

	select {
	case <-s.quitCh:
	default:
		t.Fatal("abortOnFatal did not close quitCh")
	}
	if img.cancels.Load() != 0 {
		t.Fatalf("abortOnFatal canceled pending image %d times, want 0", img.cancels.Load())
	}
	if readCalled {
		t.Fatal("abortOnFatal must not invoke read callback")
	}
	if s.staging != nil || len(s.retired) != 0 || len(s.readReqs) != 0 || len(s.pendingDeliveries) != 0 ||
		len(s.inFlight) != 0 || s.confirmed != nil || s.ownership != clipUnowned || s.writeHandler != nil {
		t.Fatalf("abortOnFatal left residual clipboard state: staging=%v retired=%d reads=%d deliveries=%d inFlight=%d confirmed=%v own=%v handler=%v",
			s.staging != nil, len(s.retired), len(s.readReqs), len(s.pendingDeliveries), len(s.inFlight), s.confirmed != nil, s.ownership, s.writeHandler != nil)
	}
}

func TestWebClipboardSensitiveLocalState(t *testing.T) {
	s := newWebClipboardState()
	disp, err := s.prepareWrite(platform.ClipboardData{
		Text:      "secret-token",
		HasText:   true,
		Sensitive: true,
	}, true)
	if err != nil || !disp.sendNow || !disp.snap.sensitive {
		t.Fatalf("prepareWrite(Sensitive=true) = (disp=%+v, err=%v)", disp, err)
	}
	wr, ok := s.settleWriteResult(disp.gen, true, platform.ClipboardText, ClipErrNone)
	if !ok || wr.result.Err != nil || wr.result.Formats != platform.ClipboardText {
		t.Fatalf("settleWriteResult(Sensitive=true) = (wr=%+v, ok=%t)", wr, ok)
	}
	if !s.ownsClipboard() || s.confirmed == nil || !s.confirmed.sensitive {
		t.Fatalf("confirmed local state did not preserve Sensitive=true: owns=%t confirmed=%+v", s.ownsClipboard(), s.confirmed)
	}
	out := s.confirmed.toClipboardData(platform.ClipboardText, nil)
	if !out.Sensitive || !out.HasText || out.Text != "secret-token" {
		t.Fatalf("toClipboardData = %+v, want Sensitive=true text=secret-token", out)
	}
}
