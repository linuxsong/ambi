//go:build windows && (amd64 || arm64) && ambi_metrics

package win32

import (
	"sync/atomic"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestUIAStage0MetricsExternalEventObserver(t *testing.T) {
	// Not parallel: mutates process-wide external event observer.
	var axCount atomic.Int64
	platform.RegisterExternalEventObserver(func(kind platform.ExternalEventKind) {
		if kind == platform.ExternalEventAccessibility {
			axCount.Add(1)
		}
	})
	t.Cleanup(func() {
		platform.RegisterExternalEventObserver(nil)
	})

	base, err := newUIANodeCOM(uiaAllEnabledNodeMask, &uiaSpikeNode{})
	if err != nil {
		t.Fatal(err)
	}
	if n := comObject(base).call(unknownAddRef); n != 2 {
		uiaNodeReleaseBase(base)
		t.Fatalf("AddRef = %d, want 2", n)
	}
	uiaNodeReleaseBase(base)
	uiaNodeReleaseBase(base)

	if axCount.Load() == 0 {
		t.Fatal("ExternalEventAccessibility observer was not notified on COM inbound call")
	}
	uiaAssertPoolsEmpty(t)
}
