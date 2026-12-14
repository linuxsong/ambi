//go:build linux && !android && (amd64 || arm64)

package linuxwpe

import (
	"runtime"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestWebViewReplacedLoadError(t *testing.T) {
	var posted []func()
	rec := &testWindowHandler{}
	mgr := NewManager(func(fn func()) { posted = append(posted, fn) })
	defer mgr.Close()
	mgr.probed, mgr.initErr = true, platform.ErrUnsupported
	wh := mgr.NewWindowHosts(WindowCallbacks{Handler: func() platform.Handler { return rec }})
	specs := []platform.HostSpec{{ID: "wv", Kind: platform.HostWebView}}
	wh.SyncHosts(specs)
	wh.SyncHosts(nil)
	mgr.initErr = platform.ErrUnavailable
	specs[0].Config = platform.WebViewConfig{Ephemeral: true}
	wh.SyncHosts(specs)
	for _, fn := range posted {
		fn()
	}
	if len(rec.events) != 1 || rec.events[0].Err != platform.ErrUnavailable {
		t.Fatalf("replacement received stale failure: %+v", rec.events)
	}
}

func TestWebViewCanceledRequests(t *testing.T) {
	var posted []func()
	rec := &testWindowHandler{}
	mgr := NewManager(func(fn func()) { posted = append(posted, fn) })
	wh := mgr.NewWindowHosts(WindowCallbacks{Handler: func() platform.Handler { return rec }})
	var dialogs, files int
	h := &webViewHost{wh: wh, rt: &Runtime{
		webkitScriptDialogClose: func(uintptr) { dialogs++ },
		webkitFileChooserCancel: func(uintptr) { files++ },
	}}
	for _, kind := range []webRequestKind{webRequestConfirm, webRequestFiles} {
		id := h.addRequest(kind, 1)
		event := platform.WebViewEventDialog
		if kind == webRequestFiles {
			event = platform.WebViewEventFileChooser
		}
		h.postEvent(platform.WebViewEvent{Kind: event, ReqID: id})
	}
	h.onProcessTerminated(0)
	for _, fn := range posted {
		fn()
	}
	if len(rec.events) != 1 || rec.events[0].Kind != platform.WebViewEventTerminated || dialogs != 1 || files != 1 {
		t.Fatalf("dialogs=%d files=%d events=%+v", dialogs, files, rec.events)
	}
}

func TestWebViewNavigationRecovery(t *testing.T) {
	const target = "https://example.com/next"
	uri := cStringBytes(target)
	h := &webViewHost{wh: &WindowHosts{}, wv: 1, rt: &Runtime{
		webkitWebViewLoadURI:    func(uintptr, string) {},
		webkitWebViewGetURI:     func(uintptr) uintptr { return uintptr(unsafe.Pointer(&uri[0])) },
		webkitNetworkErrorQuark: func() uint32 { return 42 },
	}}
	h.onLoadChanged(webkitLoadStarted)
	if err := h.navigate(target); err != nil {
		t.Fatal(err)
	}
	h.onLoadChanged(webkitLoadCommitted)
	if h.pending != target {
		t.Fatal("previous commit cleared pending navigation")
	}
	cancel := &GError{Domain: 42, Code: webkitNetworkErrorCancelled}
	h.onLoadFailed(webkitLoadStarted, uintptr(unsafe.Pointer(&uri[0])), uintptr(unsafe.Pointer(cancel)))
	h.onLoadFailed(webkitLoadStarted, 0, 0)
	if h.pending != target {
		t.Fatal("canceled or unidentified failure cleared recovery target")
	}
	h.onLoadChanged(webkitLoadStarted)
	h.onLoadChanged(webkitLoadCommitted)
	if h.pending != "" {
		t.Fatal("current commit did not clear pending navigation")
	}
	runtime.KeepAlive(uri)
	runtime.KeepAlive(cancel)
}
