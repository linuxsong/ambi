//go:build darwin && !ios && arm64 && !ambi_metrics

package darwin

import (
	"testing"

	"github.com/ebitengine/purego/objc"
)

func TestDefaultBuildOmitsAmbiMetalLayerAndBinder(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatalf("loadRuntime: %v", err)
	}
	if err := registerClasses(); err != nil {
		t.Fatalf("registerClasses: %v", err)
	}
	if got := objc.GetClass("AmbiMetalLayer"); got != 0 {
		t.Fatalf("default !ambi_metrics build registered AmbiMetalLayer (%#x), want 0", got)
	}
	var layer objc.ID
	withPool(func() {
		layer = createWindowMetalLayer(nil)
		if layer == 0 {
			t.Fatal("createWindowMetalLayer returned 0")
		}
		if sendBool(layer, "isMemberOfClass:", class("CAMetalLayer")) == false {
			t.Fatalf("expected native CAMetalLayer instance in !ambi_metrics build")
		}
	})
	w := &window{layer: layer}
	w.registerPresentation()
	defer w.unregisterPresentation()
	if got := w.Target().Binder; got != nil {
		t.Fatalf("default !ambi_metrics Target().Binder = %#v, want nil", got)
	}
}
