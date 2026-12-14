//go:build darwin && !ios && arm64

package darwin

import (
	"errors"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestWebHostCreationFailure(t *testing.T) {
	spec := platform.HostSpec{ID: "web", Kind: platform.HostWebView, Config: platform.WebViewConfig{Script: "a"}}
	otherKind := platform.HostSpec{ID: spec.ID, Config: spec.Config}
	changed := spec
	changed.Config = platform.WebViewConfig{Script: "b"}
	for _, tc := range []struct {
		name   string
		middle []platform.HostSpec
		last   platform.HostSpec
		retry  bool
	}{
		{"unchanged", []platform.HostSpec{spec}, spec, false},
		{"removed and recreated", nil, spec, true},
		{"kind changed", []platform.HostSpec{otherKind}, spec, true},
		{"config changed", []platform.HostSpec{spec}, changed, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler := &webTestHandler{}
			w := &window{app: &app{}, ready: true, h: handler}
			first, second := errors.New("first"), errors.New("second")
			attempts := 0
			fail := func(s platform.HostSpec) (*webHost, error) {
				attempts++
				if attempts == 1 {
					return nil, first
				}
				if s.Config != tc.last.Config {
					t.Fatalf("creation retried with stale config: %v", s.Config)
				}
				return nil, second
			}
			w.syncWebHosts([]platform.HostSpec{spec}, fail)
			w.syncWebHosts(tc.middle, fail)
			w.syncWebHosts([]platform.HostSpec{tc.last}, fail)
			wantAttempts, wantErr := 1, first
			if tc.retry {
				wantAttempts, wantErr = 2, second
			}
			if attempts != wantAttempts || len(w.app.queue) != attempts || len(handler.events) != 0 {
				t.Fatalf("attempts=%d queued=%d events=%v, want %d deferred failures", attempts, len(w.app.queue), handler.events, wantAttempts)
			}
			for _, post := range w.app.queue {
				post()
			}
			if len(handler.events) != 1 || handler.events[0].Kind != platform.WebViewEventLoad || handler.events[0].Err != wantErr {
				t.Fatalf("events=%v, want only the %v failure", handler.events, wantErr)
			}
			w.syncWebHosts([]platform.HostSpec{tc.last}, fail)
			if attempts != wantAttempts {
				t.Fatal("unchanged failure retried after delivery")
			}
		})
	}
}
