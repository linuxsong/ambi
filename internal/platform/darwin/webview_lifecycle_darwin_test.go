//go:build darwin && !ios && arm64

package darwin

import (
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestWebViewStaleNavigation(t *testing.T) {
	h := &webHost{pending: "https://example.com/next", pendingNav: 2}
	h.settleNavigation(1)
	if h.pendingNav != 2 || h.pending == "" {
		t.Fatal("old commit cleared the next recovery target")
	}
}

func TestWebViewCanceledRequests(t *testing.T) {
	a := &app{}
	rec := &webTestHandler{}
	h := &webHost{w: &window{app: a, ready: true, h: rec}, view: 1, requests: map[uint64]webRequest{
		1: {kind: webRequestConfirm}, 2: {kind: webRequestFiles}, 3: {kind: webRequestAlert},
	}}
	h.postEvent(platform.WebViewEvent{Kind: platform.WebViewEventDialog, ReqID: 1})
	h.postEvent(platform.WebViewEvent{Kind: platform.WebViewEventFileChooser, ReqID: 2})
	h.postEvent(platform.WebViewEvent{Kind: platform.WebViewEventDialog, ReqID: 3})
	h.postEvent(platform.WebViewEvent{Kind: platform.WebViewEventEval, ReqID: 1})
	delete(h.requests, 1)
	delete(h.requests, 2)
	for _, run := range a.queue {
		run()
	}
	if len(rec.events) != 2 || rec.events[0].ReqID != 3 || rec.events[1].Kind != platform.WebViewEventEval {
		t.Fatalf("delivered events = %+v", rec.events)
	}
}
