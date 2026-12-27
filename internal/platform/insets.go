package platform

// EdgeInsets holds logical pixel insets along the four window edges.
type EdgeInsets struct {
	Top, Right, Bottom, Left float32
}

// WindowInsets holds logical pixel display safe area and soft-keyboard/IME
// occlusion insets.
type WindowInsets struct {
	SafeArea EdgeInsets
	Keyboard EdgeInsets
}

// WindowInsetsSource is optionally implemented by Window backends that report
// display safe areas and soft-keyboard occlusion. Native OS wiring lives in M1.7.
type WindowInsetsSource interface {
	WindowInsets() WindowInsets
}

// InsetsHandler is optionally implemented by Handler values to receive window
// inset updates on the UI thread.
type InsetsHandler interface {
	InsetsChanged(insets WindowInsets)
}
