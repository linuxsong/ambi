package ui

// LayoutDirection controls the inline direction of horizontal UI layout.
type LayoutDirection uint8

const (
	// LayoutDirectionAutomatic inherits the enclosing direction. At the
	// application level it follows the system's preferred languages.
	LayoutDirectionAutomatic LayoutDirection = iota
	// LayoutDirectionLeftToRight places the start edge on the left.
	LayoutDirectionLeftToRight
	// LayoutDirectionRightToLeft places the start edge on the right.
	LayoutDirectionRightToLeft
)

func (d LayoutDirection) resolve(inherited LayoutDirection) LayoutDirection {
	if d == LayoutDirectionRightToLeft || d == LayoutDirectionLeftToRight {
		return d
	}
	return inherited
}

// logicalHorizontalKey maps a horizontal arrow to the corresponding LTR
// arrow for controls that move along their logical order.
func (d LayoutDirection) logicalHorizontalKey(key KeyName) KeyName {
	if d == LayoutDirectionRightToLeft {
		switch key {
		case KeyLeft:
			return KeyRight
		case KeyRight:
			return KeyLeft
		}
	}
	return key
}

func (a *App) resolvedDirection() LayoutDirection {
	return a.direction.resolve(a.autoDirection)
}

func (w *windowRuntime) resolvedDirection() LayoutDirection {
	return w.direction.resolve(w.app.resolvedDirection())
}

// SetLayoutDirection sets the inherited direction of windows without an
// override. Automatic follows the first usable system language.
func (a *App) SetLayoutDirection(d LayoutDirection) {
	before := a.resolvedDirection()
	a.direction = d
	if before != a.resolvedDirection() {
		a.eachRuntime(func(w *windowRuntime) {
			if w.direction == LayoutDirectionAutomatic {
				w.markDirty()
			}
		})
	}
}

// SetLayoutDirection sets the window's layout direction. Automatic restores
// the application direction. The change takes effect in the next frame.
func (w *Window) SetLayoutDirection(d LayoutDirection) {
	before := w.rt.resolvedDirection()
	w.rt.direction = d
	if before != w.rt.resolvedDirection() {
		w.rt.markDirty()
	}
}

// LayoutDirection returns the resolved layout direction at this view or
// component during construction, or at the event target during dispatch.
func (cx *Cx) LayoutDirection() LayoutDirection {
	cx.recordSkipDep(skipDepDirection)
	if cx.direction != LayoutDirectionAutomatic {
		cx.readDirection = true
		return cx.direction
	}
	if f := cx.w.presented; f != nil {
		return f.root.ts.layoutDirection
	}
	return cx.w.resolvedDirection()
}

func (w *windowRuntime) nodeContext(n *node) *Cx {
	return w.targetContext(n.owner, n)
}

func (w *windowRuntime) nodeTheme(target *node) *Theme {
	p := w.presented
	root := p.effectiveRootTheme(w.app.theme)
	if target == nil || p == nil || len(p.themeScopes) == 0 {
		return root
	}
	var committed *node
	switch {
	case target.slot != nil && p.hasNode(target):
		committed = target
	case target.slot != nil && !p.work && target.slot.alt == target:
		committed = target.slot.cur
	case target.slot == nil && target.id != "":
		committed = p.byID.get(target.id)
	}
	if committed != nil {
		return p.effectiveTheme(committed, root)
	}
	return root
}

// A bubbling action retains its target even when an ancestor owns the handler.
func (w *windowRuntime) targetContext(view View, target *node) *Cx {
	var dir LayoutDirection
	if target != nil {
		dir = target.ts.layoutDirection
	}
	return &Cx{w: w, view: view, direction: dir, th: w.nodeTheme(target)}
}

func (w *windowRuntime) hostContext(st *hostState) *Cx {
	if f := w.presented; f != nil {
		if n := f.byID.get(st.id); n != nil {
			return w.nodeContext(n)
		}
	}
	return &Cx{w: w, view: st.owner, th: w.presented.effectiveRootTheme(w.app.theme)}
}
