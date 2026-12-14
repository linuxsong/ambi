package ui

import "github.com/linuxsong/ambi/internal/platform"

// headlessTitleBar reports simulated metrics and records requests without
// changing window state. Its fields are used only on the headless UI thread.
type headlessTitleBar struct {
	area                         platform.TitleBarArea
	left, right                  []platform.WindowControl
	controlStyle                 platform.WindowControlStyle
	border, maximized            bool
	mirrorDirection, rightToLeft bool
	moves, minimizes, toggles    int
	gestures                     []headlessTitleBarGesture
}

type headlessTitleBarGesture struct {
	kind platform.TitleBarGesture
	x, y float32
}

func (t *headlessTitleBar) SetTitleBarDirection(rightToLeft bool) {
	t.rightToLeft = t.mirrorDirection && rightToLeft
}

func (t *headlessTitleBar) TitleBarArea() platform.TitleBarArea {
	area := t.area
	if t.rightToLeft {
		area.LeftInset, area.RightInset = area.RightInset, area.LeftInset
	}
	return area
}

func (t *headlessTitleBar) DrawnControls() (left, right []platform.WindowControl, style platform.WindowControlStyle) {
	if t.rightToLeft {
		return t.right, t.left, t.controlStyle
	}
	return t.left, t.right, t.controlStyle
}

func (t *headlessTitleBar) Maximized() bool { return t.maximized }

func (t *headlessTitleBar) WindowDecoration() platform.WindowDecoration {
	return platform.WindowDecoration{Border: t.border && !t.maximized}
}
func (*headlessTitleBar) NativeControlBounds() (left, right platform.Rect) {
	return platform.Rect{}, platform.Rect{}
}

func (t *headlessTitleBar) BeginMove() { t.moves++ }
func (t *headlessTitleBar) TitleBarGesture(kind platform.TitleBarGesture, x, y float32) {
	t.gestures = append(t.gestures, headlessTitleBarGesture{kind, x, y})
}

func (*headlessTitleBar) PlaceControls(left, right platform.Rect) {}

func (w *windowRuntime) headlessTitleBar() *headlessTitleBar {
	if w.titleBar == nil {
		w.titleBar = &titleBarState{window: &headlessTitleBar{}}
	}
	return w.titleBar.window.(*headlessTitleBar)
}
