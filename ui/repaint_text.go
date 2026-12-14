package ui

// paintTextColor records a changed declaration, not a computed inherited
// color. An unset declaration must inherit even if the full build set one.
type paintTextColor struct {
	color Color
	set   bool
}

// Layers can start a new inheritance context. Save the incoming color before
// the root applies its own style; editor completions use an independent theme
// context. Only full builds allocate this small boundary index.
type textColorLayer struct {
	base      Color
	inherited bool
}

func (f *frame) declaredTextColor(n *node) (Color, bool) {
	if f.paintDyn != nil && f.paintDyn.textColors != nil {
		if c, ok := f.paintDyn.textColors[n]; ok {
			return c, true
		}
	}
	if c, ok := f.paintTextColors[n]; ok {
		return c.color, c.set
	}
	return n.style.textColor, n.style.set[0]&sTextColor != 0
}

// effectiveTextColor leaves nodeBuild and shared paragraph geometry immutable.
// Ordinary frames keep the precomputed color; a text-color repaint or dynamic
// text-color binding resolves declarations along the existing parent chain,
// without copying descendants.
func (f *frame) effectiveTextColor(n *node) Color {
	if len(f.paintTextColors) == 0 && !f.hasDynTextColors() {
		return n.ts.color
	}
	for {
		if c, set := f.declaredTextColor(n); set {
			return c
		}
		if boundary, ok := f.textColorLayers[n]; ok {
			// The build-time snapshot predates paint bindings. An inherited
			// layer still takes its dynamic color from the logical anchor.
			if boundary.inherited && f.hasDynTextColors() {
				if p := f.parent(n); p != nil {
					n = p
					continue
				}
			}
			return boundary.base
		}
		if th, ok := f.themeScopes[n.nodeBuild]; ok {
			return th.Text
		}
		p := f.parent(n)
		if p == nil {
			return n.ts.color
		}
		n = p
	}
}

// prepareTextColors runs before committing transition state. The overlay is
// bounded by paintOverrides and contains only changed source declarations.
// Inherited layer boundaries still need a full build when affected; unrelated
// layers do not prevent a color repaint.
func (w *windowRuntime) prepareTextColors(prev, next *frame) bool {
	next.paintTextColors = nil
	for n, s := range next.paintOverrides {
		if s.set[0]&sTextColor == n.style.set[0]&sTextColor && s.textColor == n.style.textColor {
			continue
		}
		if next.paintTextColors == nil {
			next.paintTextColors = make(map[*node]paintTextColor)
		}
		next.paintTextColors[n] = paintTextColor{color: s.textColor, set: s.set[0]&sTextColor != 0}
	}
	if len(prev.paintTextColors) == 0 && len(next.paintTextColors) == 0 {
		return true
	}
	for root, boundary := range next.textColorLayers {
		if !boundary.inherited {
			continue
		}
		if _, set := next.declaredTextColor(root); set {
			continue
		}
		// Compare with the full build's incoming color, not the previous
		// overlay: removing a local declaration can expose an older change.
		if next.parent(root) != nil && next.effectiveTextColor(next.parent(root)) != boundary.base {
			if frameMetricsEnabled {
				w.metricFallback(fallbackTextColor)
			}
			return false
		}
	}
	return true
}
