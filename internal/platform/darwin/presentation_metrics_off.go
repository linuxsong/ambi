//go:build darwin && !ios && arm64 && !ambi_metrics

package darwin

import (
	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

type appPresentationState struct{}

type windowPresentationState struct{}

func initPresentationRuntime(uintptr) {}

func registerMetalPresentationClass(func(name, super string, methods []objc.MethodDef) objc.Class) {
}

func createWindowMetalLayer(*trayPanel) objc.ID {
	return send(class("CAMetalLayer"), "layer")
}

func (*app) initPresentationFeedback() {}

func (*app) finishPresentationFeedback() {}

func pinDiagnosticScreen(objc.ID) {}

func (*window) registerPresentation() {}

func (*window) unregisterPresentation() {}

func (*window) presentationBinder() platform.PresentationBinder { return nil }

// Compile-time references keeping zero-sized build-tag stub types and fields alive.
var _ = func(a *app, w *window) {
	_ = a.appPresentationState
	_ = w.windowPresentationState
}
