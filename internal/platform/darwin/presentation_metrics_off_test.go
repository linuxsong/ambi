//go:build darwin && !ios && arm64 && !ambi_metrics

package darwin

import (
	"testing"

	"github.com/ebitengine/purego/objc"
)

func TestDefaultBuildEnablesAmbiMetalLayerAndBinder(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatalf("loadRuntime: %v", err)
	}
	if err := registerClasses(); err != nil {
		t.Fatalf("registerClasses: %v", err)
	}
	if got := objc.GetClass("AmbiMetalLayer"); got == 0 {
		t.Fatal("default build must register AmbiMetalLayer")
	}
	if probeActive() {
		t.Fatal("default build must keep present probe disabled")
	}
	var layer, panelLayer objc.ID
	withPool(func() {
		layer = createWindowMetalLayer(nil)
		if layer == 0 {
			t.Fatal("createWindowMetalLayer returned 0")
		}
		if !sendBool(layer, "isMemberOfClass:", objc.ID(clsMetalLayer)) {
			t.Fatal("expected AmbiMetalLayer instance for regular window in default build")
		}
		panelLayer = createWindowMetalLayer(&trayPanel{})
		if panelLayer == 0 {
			t.Fatal("createWindowMetalLayer(panel) returned 0")
		}
		if !sendBool(panelLayer, "isMemberOfClass:", class("CAMetalLayer")) {
			t.Fatal("expected plain CAMetalLayer instance for tray panel")
		}
	})
	w := &window{layer: layer}
	w.registerPresentation()
	defer w.unregisterPresentation()
	if got := w.Target().Binder; got == nil {
		t.Fatal("default build Target().Binder = nil, want non-nil")
	}
	panelWin := &window{layer: panelLayer, panel: &trayPanel{}}
	panelWin.registerPresentation()
	defer panelWin.unregisterPresentation()
	if got := panelWin.Target().Binder; got != nil {
		t.Fatalf("tray panel Target().Binder = %#v, want nil", got)
	}
}
