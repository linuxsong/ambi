//go:build js && wasm

package web

import (
	"errors"
	"image"
	"sync"
	"sync/atomic"
	"syscall/js"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

type wasmPendingImage struct {
	done      chan struct{}
	closeOnce sync.Once
	png       []byte
	cancels   atomic.Int32
}

func newWasmPendingImage(ready bool, png []byte) *wasmPendingImage {
	f := &wasmPendingImage{done: make(chan struct{}), png: png}
	if ready {
		f.closeDone()
	}
	return f
}

func (f *wasmPendingImage) closeDone() {
	f.closeOnce.Do(func() {
		close(f.done)
	})
}

func (f *wasmPendingImage) Done() <-chan struct{} { return f.done }
func (f *wasmPendingImage) PNG() []byte           { <-f.done; return f.png }
func (f *wasmPendingImage) Image() image.Image    { return nil }
func (f *wasmPendingImage) Cancel() {
	f.cancels.Add(1)
	f.closeDone()
}

func TestWebClipboardJSValidationAndFocusLostQuitGuard(t *testing.T) {
	// Nil receiver guard for SetClipboardWriteHandler.
	var nilPlat *Platform
	nilPlat.SetClipboardWriteHandler(func(platform.ClipboardWriteResult) {})

	mh := newMockHost(map[string]any{
		"width": 640, "height": 480, "scale": 1, "physWidth": 640, "physHeight": 480, "focused": true, "docVisible": true,
	})
	defer mh.release()

	p := newWithHost(mh.obj)
	h := &recordingHandler{}
	var results []platform.ClipboardWriteResult

	err := p.Run(func() {
		if _, err := p.NewWindow(platform.WindowOptions{}, h); err != nil {
			t.Fatal(err)
		}

		// Register AsyncClipboard write handler.
		var _ platform.AsyncClipboard = p
		p.SetClipboardWriteHandler(func(res platform.ClipboardWriteResult) {
			results = append(results, res)
		})

		// 1. WriteClipboardData with empty HasText=true sends hasText=true to host.
		if err := p.WriteClipboardData(platform.ClipboardData{Text: "", HasText: true}); err != nil {
			t.Fatalf("WriteClipboardData(empty HasText) = %v", err)
		}
		if len(mh.clipWrites) != 1 || !mh.clipWrites[0].Get("hasText").Bool() || mh.clipWrites[0].Get("text").String() != "" {
			t.Fatalf("clipWrites[0] unexpected: len=%d", len(mh.clipWrites))
		}
		// Settle write 1 successfully via JS callback.
		mh.onClip.Invoke(js.ValueOf(map[string]any{
			"type":        "clipboardWriteResult",
			"writeGen":    1,
			"ok":          true,
			"writtenMask": int(platform.ClipboardText),
			"errCode":     0,
		}))
		for p.dispatchOnce() {
		}
		if len(results) != 1 || results[0].Kind != platform.ClipboardWriteSet || results[0].Formats != platform.ClipboardText || results[0].Err != nil {
			t.Fatalf("write 1 result = %+v", results)
		}

		// 2. enqueueJSWriteResult validation:
		//    a) code > 255 clamps to ClipErrUnavailable
		//    b) !maskOK forces ok=false and errCode=ClipErrUnavailable and MUST NOT be overwritten by errCode=0
		//    c) ok=false with errCode=0 falls back to ClipErrUnavailable
		if err := p.WriteClipboardText("a"); err != nil {
			t.Fatal(err)
		}
		if err := p.WriteClipboardText("b"); err != nil {
			t.Fatal(err)
		}
		if err := p.WriteClipboardText("c"); err != nil {
			t.Fatal(err)
		}
		mh.onClip.Invoke(js.ValueOf(map[string]any{
			"type":        "clipboardWriteResult",
			"writeGen":    2,
			"ok":          false,
			"writtenMask": 0,
			"errCode":     999, // > 255 clamps to ClipErrUnavailable
		}))
		mh.onClip.Invoke(js.ValueOf(map[string]any{
			"type":        "clipboardWriteResult",
			"writeGen":    3,
			"ok":          true,
			"writtenMask": "invalid-mask", // !maskOK -> forced errCode=ClipErrUnavailable despite errCode=0
			"errCode":     0,
		}))
		mh.onClip.Invoke(js.ValueOf(map[string]any{
			"type":        "clipboardWriteResult",
			"writeGen":    4,
			"ok":          false,
			"writtenMask": 0,
			"errCode":     0, // !ok && errCode==0 -> ClipErrUnavailable
		}))
		for p.dispatchOnce() {
		}
		if len(results) != 4 {
			t.Fatalf("results len = %d, want 4: %+v", len(results), results)
		}
		for i := 1; i <= 3; i++ {
			if results[i].Kind != platform.ClipboardWriteSet || !errors.Is(results[i].Err, platform.ErrUnavailable) {
				t.Fatalf("results[%d] = %+v, want ErrUnavailable", i, results[i])
			}
		}

		// 3. enqueueJSPaste: valid empty HasText=true passes; invalid non-bool hasText dropped.
		beforePastes := len(h.pastes)
		mh.onClip.Invoke(js.ValueOf(map[string]any{
			"type":       "paste",
			"seq":        1,
			"sessionGen": 0,
			"policyGen":  0,
			"async":      false,
			"hasText":    "not-a-bool",
			"text":       "ignored",
		}))
		mh.onClip.Invoke(js.ValueOf(map[string]any{
			"type":       "paste",
			"seq":        2,
			"sessionGen": 0,
			"policyGen":  0,
			"async":      false,
			"hasText":    true,
			"text":       "",
		}))
		for p.dispatchOnce() {
		}
		if len(h.pastes) != beforePastes+1 {
			t.Fatalf("pastes len = %d, want %d", len(h.pastes), beforePastes+1)
		}
		gotPaste := h.pastes[len(h.pastes)-1]
		if !gotPaste.HasText || gotPaste.Text != "" {
			t.Fatalf("empty HasText paste = %+v, want HasText=true Text=\"\"", gotPaste)
		}

		// 4. enqueueJSReadResult: empty HasText=true succeeds; invalid non-bool hasText resolves with ErrUnavailable placeholder;
		//    errCode > 255 clamps to ClipErrUnavailable.
		var read1Data platform.ClipboardData
		var read1Err, read2Err, read3Err error
		var read1Called, read2Called, read3Called bool
		p.ReadClipboardData(platform.ClipboardText, func(d platform.ClipboardData, err error) {
			read1Called = true
			read1Data = d
			read1Err = err
		})
		p.ReadClipboardData(platform.ClipboardText, func(_ platform.ClipboardData, err error) {
			read2Called = true
			read2Err = err
		})
		p.ReadClipboardData(platform.ClipboardText, func(_ platform.ClipboardData, err error) {
			read3Called = true
			read3Err = err
		})
		if len(mh.clipReads) < 3 {
			t.Fatalf("expected 3 clipReads, got %d", len(mh.clipReads))
		}
		mh.onClip.Invoke(js.ValueOf(map[string]any{
			"type":    "clipboardReadResult",
			"reqID":   int(mh.clipReads[0][0]),
			"errCode": 0,
			"hasText": true,
			"text":    "",
		}))
		mh.onClip.Invoke(js.ValueOf(map[string]any{
			"type":    "clipboardReadResult",
			"reqID":   int(mh.clipReads[1][0]),
			"errCode": 0,
			"hasText": 42, // invalid type -> placeholder ErrUnavailable (reqID never leaked)
			"text":    "x",
		}))
		mh.onClip.Invoke(js.ValueOf(map[string]any{
			"type":    "clipboardReadResult",
			"reqID":   int(mh.clipReads[2][0]),
			"errCode": 999, // > 255 clamps to ClipErrUnavailable
		}))
		for p.dispatchOnce() {
		}
		if !read1Called || read1Err != nil || !read1Data.HasText || read1Data.Text != "" {
			t.Fatalf("read1 = (called=%t data=%+v err=%v)", read1Called, read1Data, read1Err)
		}
		if !read2Called || !errors.Is(read2Err, platform.ErrUnavailable) {
			t.Fatalf("read2 = (called=%t err=%v), want ErrUnavailable", read2Called, read2Err)
		}
		if !read3Called || !errors.Is(read3Err, platform.ErrUnavailable) {
			t.Fatalf("read3 = (called=%t err=%v), want ErrUnavailable", read3Called, read3Err)
		}

		// 5. applyEncodeSettlement reports writeErr to writeHandler (canceled pure image & oversized pure image).
		beforeEnc := len(results)
		p.applyEncodeSettlement(clipEncodeSettlement{writeErr: platform.ErrDataTooLarge})
		if len(results) != beforeEnc+1 || !errors.Is(results[beforeEnc].Err, platform.ErrDataTooLarge) {
			t.Fatalf("applyEncodeSettlement writeErr not notified: %+v", results[beforeEnc:])
		}

		// 6. Focus loss while staging active notifies writeHandler; calling p.Quit() inside handler hits MsgFocus quit guard.
		imgFocus := newWasmPendingImage(false, []byte{1, 2})
		if err := p.WriteClipboardData(platform.ClipboardData{Image: imgFocus}); err != nil {
			t.Fatal(err)
		}
		focusQuitCalled := 0
		p.SetClipboardWriteHandler(func(res platform.ClipboardWriteResult) {
			focusQuitCalled++
			if !errors.Is(res.Err, platform.ErrUnavailable) {
				t.Errorf("focus lost staging err = %v, want ErrUnavailable", res.Err)
			}
			p.Quit()
		})
		p.applyControlMessage(ControlMessage{Type: MsgFocus, Focused: false})
		if focusQuitCalled != 1 || !p.quitRequested.Load() {
			t.Fatalf("MsgFocus quit guard check failed: called=%d quit=%t", focusQuitCalled, p.quitRequested.Load())
		}
	})
	if err != nil {
		t.Fatal(err)
	}

	// 7. Separate Run to verify setDocVisible(false) quit guard after handleClipFocusLost() triggers p.Quit().
	mh2 := newMockHost(map[string]any{
		"width": 640, "height": 480, "scale": 1, "physWidth": 640, "physHeight": 480, "focused": true, "docVisible": true,
	})
	defer mh2.release()
	p2 := newWithHost(mh2.obj)
	h2 := &recordingHandler{}
	err = p2.Run(func() {
		if _, err := p2.NewWindow(platform.WindowOptions{}, h2); err != nil {
			t.Fatal(err)
		}
		imgVis := newWasmPendingImage(false, []byte{3, 4})
		if err := p2.WriteClipboardData(platform.ClipboardData{Image: imgVis}); err != nil {
			t.Fatal(err)
		}
		visQuitCalled := 0
		p2.SetClipboardWriteHandler(func(res platform.ClipboardWriteResult) {
			visQuitCalled++
			if !errors.Is(res.Err, platform.ErrUnavailable) {
				t.Errorf("visibility lost staging err = %v, want ErrUnavailable", res.Err)
			}
			p2.Quit()
		})
		p2.setDocVisible(false)
		if visQuitCalled != 1 || !p2.quitRequested.Load() {
			t.Fatalf("setDocVisible quit guard check failed: called=%d quit=%t", visQuitCalled, p2.quitRequested.Load())
		}
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestWebClipboardSensitiveBestEffortHint(t *testing.T) {
	mh := newMockHost(map[string]any{
		"width": 640, "height": 480, "scale": 1, "physWidth": 640, "physHeight": 480, "focused": true, "docVisible": true,
	})
	defer mh.release()

	p := newWithHost(mh.obj)
	h := &recordingHandler{}
	var results []platform.ClipboardWriteResult

	err := p.Run(func() {
		if _, err := p.NewWindow(platform.WindowOptions{}, h); err != nil {
			t.Fatal(err)
		}
		p.SetClipboardWriteHandler(func(res platform.ClipboardWriteResult) {
			results = append(results, res)
		})
		if err := p.WriteClipboardData(platform.ClipboardData{
			Text:      "wasm-secret",
			HasText:   true,
			Sensitive: true,
		}); err != nil {
			t.Fatalf("WriteClipboardData(Sensitive=true) = %v, want nil (best-effort hint on Web)", err)
		}
		if len(mh.clipWrites) != 1 || !mh.clipWrites[0].Get("hasText").Bool() || mh.clipWrites[0].Get("text").String() != "wasm-secret" {
			t.Fatalf("unexpected JS clipboard write payload: len=%d", len(mh.clipWrites))
		}
		mh.onClip.Invoke(js.ValueOf(map[string]any{
			"type":        "clipboardWriteResult",
			"writeGen":    1,
			"ok":          true,
			"writtenMask": int(platform.ClipboardText),
			"errCode":     0,
		}))
		for p.dispatchOnce() {
		}
		if len(results) != 1 || results[0].Err != nil || results[0].Formats != platform.ClipboardText {
			t.Fatalf("unexpected write result: %+v", results)
		}
		if !p.OwnsClipboard() || p.clip.confirmed == nil || !p.clip.confirmed.sensitive {
			t.Fatalf("Web local clipboard snapshot must retain Sensitive=true: owns=%t confirmed=%+v", p.OwnsClipboard(), p.clip.confirmed)
		}
		if txt, ok := p.ReadClipboard(); !ok || txt != "wasm-secret" {
			t.Fatalf("ReadClipboard = (%q, %t), want (wasm-secret, true)", txt, ok)
		}
		p.Quit()
	})
	if err != nil {
		t.Fatal(err)
	}
}
