//go:build !ambi_metrics

package gpu

import (
	"reflect"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/gpu/webgputest"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

type offBuildBinderSpy struct {
	calls   int
	cancels int
}

func (b *offBuildBinderSpy) PrepareAcquire(uint64) { b.calls++ }
func (b *offBuildBinderSpy) CancelAcquire(uint64)  { b.cancels++ }

func hasStructFieldNamed(t reflect.Type, name string) bool {
	for i := range t.NumField() {
		f := t.Field(i)
		if f.Name == name {
			return true
		}
		if f.Anonymous && f.Type.Kind() == reflect.Struct && hasStructFieldNamed(f.Type, name) {
			return true
		}
	}
	return false
}

func TestDefaultBuildSurfaceHasNoPresentationDiagnosticState(t *testing.T) {
	if unsafe.Sizeof(surfacePresentationMetrics{}) != 0 || unsafe.Sizeof(renderPresentationGuard{}) != 0 {
		t.Fatalf("expected zero-sized diagnostic types in !ambi_metrics, got metrics=%d guard=%d",
			unsafe.Sizeof(surfacePresentationMetrics{}), unsafe.Sizeof(renderPresentationGuard{}))
	}
	surfType := reflect.TypeOf(Surface{})
	if hasStructFieldNamed(surfType, "nextFrame") {
		t.Fatal("default !ambi_metrics Surface must not contain nextFrame diagnostic field")
	}
	if hasStructFieldNamed(surfType, "activePresented") {
		t.Fatal("default !ambi_metrics Surface must not contain activePresented diagnostic field")
	}
	if _, ok := reflect.TypeOf((*Surface)(nil)).MethodByName("SetNextFrame"); ok {
		t.Fatal("default !ambi_metrics *Surface must not declare SetNextFrame")
	}

	// Verify Surface.Render ignores target.Binder completely under !ambi_metrics.
	dev := webgputest.New()
	ctx, err := NewContext(dev)
	if err != nil {
		t.Fatalf("NewContext: %v", err)
	}
	defer ctx.Close()

	spy := &offBuildBinderSpy{}
	s, err := ctx.NewSurface(platform.SurfaceTarget{Binder: spy})
	if err != nil {
		t.Fatalf("NewSurface: %v", err)
	}
	defer s.Close()
	if err := s.Configure(160, 120); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	var sc scene.Scene
	if err := s.Render(&sc, nil); err != nil {
		t.Fatalf("Render: %v", err)
	}
	if spy.calls != 0 || spy.cancels != 0 {
		t.Fatalf("default !ambi_metrics Render invoked Binder: calls=%d cancels=%d", spy.calls, spy.cancels)
	}
}
