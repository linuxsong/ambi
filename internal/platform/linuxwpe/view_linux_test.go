//go:build linux && !android && (amd64 || arm64)

package linuxwpe

import (
	"slices"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestWebViewScriptDialog(t *testing.T) {
	handler := &testWindowHandler{}
	wh := NewManager(nil).NewWindowHosts(WindowCallbacks{
		Handler: func() platform.Handler { return handler },
	})
	kind := webkitScriptDialogBeforeUnloadConfirm
	var confirmed int
	rt := &Runtime{
		webkitScriptDialogGetType: func(uintptr) uint32 { return kind },
		webkitScriptDialogConfirmSet: func(d uintptr, ok int32) {
			if d != 1 || ok != 1 {
				t.Fatalf("confirm(%d, %d), want (1, 1)", d, ok)
			}
			confirmed++
		},
	}
	h := &webViewHost{wh: wh, rt: rt, wv: 1}
	if !h.onScriptDialog(1) || confirmed != 1 || len(h.requests) != 0 || len(handler.events) != 0 {
		t.Fatalf("beforeunload: confirmed=%d requests=%v events=%+v", confirmed, h.requests, handler.events)
	}

	kind = webkitScriptDialogConfirm
	rt.webkitScriptDialogGetMessage = func(uintptr) uintptr { return 0 }
	rt.webkitScriptDialogRef = func(d uintptr) uintptr { return d }
	rt.webkitWebViewGetURI = func(uintptr) uintptr {
		t.Fatal("a dialog with no frame information must not use the top-level URL")
		return 0
	}
	if !h.onScriptDialog(2) || confirmed != 1 || len(handler.events) != 1 {
		t.Fatalf("confirm: confirmed=%d events=%+v", confirmed, handler.events)
	}
	ev := handler.events[0]
	if ev.Kind != platform.WebViewEventDialog || ev.Dialog != platform.WebViewDialogConfirm ||
		ev.MainFrame || ev.Origin != "null" || h.requests[ev.ReqID].obj != 2 {
		t.Fatalf("confirm event = %+v, requests=%v", ev, h.requests)
	}
}

func TestWebViewHiddenSkipsBufferReadback(t *testing.T) {
	var visibility []int32
	reads := 0
	h := &webViewHost{wpeView: 1, rt: &Runtime{
		wpeViewSetVisible:       func(_ uintptr, v int32) { visibility = append(visibility, v) },
		wpeBufferGetWidth:       func(uintptr) int32 { reads++; return 0 },
		wpeBufferGetHeight:      func(uintptr) int32 { return 1 },
		wpeBufferImportToPixels: func(uintptr, **GError) uintptr { return 0 },
		gBytesGetData:           func(uintptr, *uintptr) uintptr { return 0 },
	}}
	spec := platform.HostSpec{Mode: platform.HostLive, Rect: platform.Rect{W: 100, H: 80}, Focus: true}
	for _, hidden := range []bool{false, true, true, false} {
		spec.WindowHidden = hidden
		h.sync(spec, 1)
		if h.visible == hidden || h.focused == hidden {
			t.Fatalf("hidden=%v: visible=%v focused=%v", hidden, h.visible, h.focused)
		}
		h.onBufferRendered(1)
	}
	if reads != 2 || !slices.Equal(visibility, []int32{1, 0, 1}) {
		t.Fatalf("buffer reads=%d visibility=%v", reads, visibility)
	}
}
