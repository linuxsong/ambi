package core

import "github.com/linuxsong/ambi/internal/platform"

func mapPlatformModifiers(m platform.Modifiers) Modifiers {
	var out Modifiers
	if m&platform.ModShift != 0 {
		out |= ModifierShift
	}
	if m&platform.ModCtrl != 0 {
		out |= ModifierControl
	}
	if m&platform.ModAlt != 0 {
		out |= ModifierAlt
	}
	if m&platform.ModCmd != 0 {
		out |= ModifierCommand
	}
	return out
}

func mapPlatformPointerPhase(p platform.PointerPhase) (PointerPhase, bool) {
	switch p {
	case platform.PointerMove:
		return PointerMove, true
	case platform.PointerDown:
		return PointerDown, true
	case platform.PointerUp:
		return PointerUp, true
	case platform.PointerLeave:
		return PointerLeave, true
	case platform.PointerCancel:
		return PointerCancel, true
	default:
		return 0, false
	}
}

func mapPlatformPointerType(t platform.PointerType) PointerType {
	switch t {
	case platform.PointerTouch:
		return PointerTouch
	case platform.PointerPen:
		return PointerPen
	default:
		return PointerMouse
	}
}

func mapPlatformPointerButton(b platform.PointerButton) PointerButton {
	switch b {
	case platform.PointerButtonPrimary:
		return PointerButtonPrimary
	case platform.PointerButtonSecondary:
		return PointerButtonSecondary
	case platform.PointerButtonMiddle:
		return PointerButtonMiddle
	case platform.PointerButtonBack:
		return PointerButtonBack
	case platform.PointerButtonForward:
		return PointerButtonForward
	default:
		return PointerButtonNone
	}
}

func mapPlatformPointerButtons(m platform.PointerButtons) PointerButtons {
	var out PointerButtons
	if m&platform.PointerButtonsPrimary != 0 {
		out |= PointerButtonsPrimary
	}
	if m&platform.PointerButtonsSecondary != 0 {
		out |= PointerButtonsSecondary
	}
	if m&platform.PointerButtonsMiddle != 0 {
		out |= PointerButtonsMiddle
	}
	if m&platform.PointerButtonsBack != 0 {
		out |= PointerButtonsBack
	}
	if m&platform.PointerButtonsForward != 0 {
		out |= PointerButtonsForward
	}
	return out
}

func mapPlatformPointerEvent(e platform.PointerEvent) (PointerEvent, bool) {
	phase, ok := mapPlatformPointerPhase(e.Phase)
	if !ok {
		return PointerEvent{}, false
	}
	return PointerEvent{
		Phase:       phase,
		Type:        mapPlatformPointerType(e.Type),
		Primary:     e.Primary,
		Button:      mapPlatformPointerButton(e.Button),
		Buttons:     mapPlatformPointerButtons(e.Buttons),
		Eraser:      e.Eraser,
		Modifiers:   mapPlatformModifiers(e.Mods),
		PointerID:   PointerID(e.PointerID),
		Clicks:      e.Clicks,
		Position:    Point{X: e.X, Y: e.Y},
		Pressure:    e.Pressure,
		TiltX:       e.TiltX,
		TiltY:       e.TiltY,
		Twist:       e.Twist,
		ContactSize: Size{Width: e.ContactWidth, Height: e.ContactHeight},
	}, true
}

func (wh *realWindowHost) handlePointer(e platform.PointerEvent) {
	if !wh.canDispatchEvent() {
		return
	}
	idleProbeRecordExternal(idleExtPointer)
	ev, ok := mapPlatformPointerEvent(e)
	if !ok {
		return
	}
	saved := wh.win.metricPointerInputBegin(e)
	completed := false
	defer func() { wh.win.metricInputEnd(saved, completed) }()
	wh.runTx(func() {
		wh.win.sendPointer(ev)
	})
	completed = true
}

func (wh *realWindowHost) handleScroll(e platform.ScrollEvent) {
	if !wh.canDispatchEvent() {
		return
	}
	idleProbeRecordExternal(idleExtScroll)
	if e.Pinch || (e.DX == 0 && e.DY == 0) {
		return
	}
	saved := wh.win.metricScrollInputBegin(e)
	completed := false
	defer func() { wh.win.metricInputEnd(saved, completed) }()
	wh.runTx(func() {
		wh.win.sendWheel(WheelEvent{
			Position:  Point{X: e.X, Y: e.Y},
			Delta:     Point{X: e.DX, Y: e.DY},
			Modifiers: mapPlatformModifiers(e.Mods),
		})
	})
	completed = true
}

func (wh *realWindowHost) handleKey(e platform.KeyEvent) bool {
	if !wh.canDispatchEvent() {
		return false
	}
	idleProbeRecordExternal(idleExtKey)
	if !e.Down {
		return false
	}
	saved := wh.win.metricKeyInputBegin(e)
	completed := false
	defer func() { wh.win.metricInputEnd(saved, completed) }()
	var handled bool
	wh.runTx(func() {
		ke := KeyEvent{
			Key:       KeyName(e.Key),
			Text:      e.Text,
			Modifiers: mapPlatformModifiers(e.Mods),
			Repeat:    e.Repeat,
		}
		if !e.TextInputCandidate {
			handled = wh.win.sendKey(ke)
			return
		}
		handled = wh.win.sendKeyWithFallback(ke, e.Text, true)
	})
	completed = true
	return handled
}

func (wh *realWindowHost) handleText(s string) {
	if s == "" || !wh.canDispatchEvent() {
		return
	}
	idleProbeRecordExternal(idleExtKey)
	saved := wh.win.metricTextInputBegin()
	completed := false
	defer func() { wh.win.metricInputEnd(saved, completed) }()
	wh.runTx(func() {
		wh.win.sendText(s)
	})
	completed = true
}
