package ui

import (
	"math"
	"slices"
)

// WithTheme evaluates build under theme for a zero- or single-root subtree.
//
// When theme is nil, WithTheme is a no-op and passes through the outer
// build context and inherited text style. Nested WithTheme scopes override
// outer ones (innermost wins).
//
// The build callback must return zero elements (nil) or a single root element;
// returning multiple transparent roots (such as ForEach directly) reports a
// build error.
func WithTheme(theme *Theme, build func(*Cx) Element) Element {
	return &themeScopeEl{theme: theme, build: build}
}

type themeScopeEl struct {
	theme        *Theme
	build        func(*Cx) Element
	fieldControl func(Element) Element
}

func (*themeScopeEl) isElement() {}

type themeScopeBoundary struct {
	build *nodeBuild
	theme *Theme
}

func normFloat32(v float32) float32 {
	if math.IsNaN(float64(v)) || v == 0 {
		return 0
	}
	return v
}

func normColor(c Color) Color {
	return Color{
		R: normFloat32(c.R),
		G: normFloat32(c.G),
		B: normFloat32(c.B),
		A: normFloat32(c.A),
	}
}

func normalizeThemeValue(t Theme) Theme {
	t.Background = normColor(t.Background)
	t.Surface = normColor(t.Surface)
	t.SurfaceHover = normColor(t.SurfaceHover)
	t.SurfaceActive = normColor(t.SurfaceActive)
	t.Border = normColor(t.Border)
	t.BorderStrong = normColor(t.BorderStrong)
	t.Text = normColor(t.Text)
	t.TextMuted = normColor(t.TextMuted)
	t.Accent = normColor(t.Accent)
	t.AccentFill = normColor(t.AccentFill)
	t.AccentHover = normColor(t.AccentHover)
	t.AccentActive = normColor(t.AccentActive)
	t.AccentText = normColor(t.AccentText)
	t.Danger = normColor(t.Danger)
	t.DangerFill = normColor(t.DangerFill)
	t.DangerHover = normColor(t.DangerHover)
	t.DangerActive = normColor(t.DangerActive)
	t.DangerText = normColor(t.DangerText)
	t.Success = normColor(t.Success)
	t.SuccessFill = normColor(t.SuccessFill)
	t.Warning = normColor(t.Warning)
	t.WarningFill = normColor(t.WarningFill)
	t.Focus = normColor(t.Focus)
	t.Selection = normColor(t.Selection)
	t.SelectionInactive = normColor(t.SelectionInactive)
	t.Scrim = normColor(t.Scrim)
	t.Knob = normColor(t.Knob)
	t.AccentFill = firstOpaque(t.AccentFill, t.Accent)
	t.DangerFill = firstOpaque(t.DangerFill, t.Danger)
	t.DangerHover = firstOpaque(t.DangerHover, t.DangerFill)
	t.DangerActive = firstOpaque(t.DangerActive, t.DangerFill)
	t.DangerText = firstOpaque(t.DangerText, t.AccentText, White)
	t.SuccessFill = firstOpaque(t.SuccessFill, t.Success)
	t.WarningFill = firstOpaque(t.WarningFill, t.Warning)
	t.FontSize = normFloat32(t.FontSize)
	t.RadiusSmall = normFloat32(t.RadiusSmall)
	t.Radius = normFloat32(t.Radius)
	t.RadiusLarge = normFloat32(t.RadiusLarge)
	t.RadiusExtraLarge = normFloat32(t.RadiusExtraLarge)
	t.ControlHeight = normFloat32(t.ControlHeight)
	return t
}

var (
	lightThemeSnap = normalizeThemeValue(*LightTheme())
	darkThemeSnap  = normalizeThemeValue(*DarkTheme())
)

// themesEqual compares two themes using pointer equality first and normalized
// by-value equality as the slow path.
func themesEqual(a, b *Theme) bool {
	if a == b {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return normalizeThemeValue(*a) == normalizeThemeValue(*b)
}

func (b *builder) findCachedTheme(candidate *Theme, pool bool) *Theme {
	if *candidate == lightThemeSnap {
		return &lightThemeSnap
	}
	if *candidate == darkThemeSnap {
		return &darkThemeSnap
	}
	if b.f != nil && b.f.rootTheme != nil && *b.f.rootTheme == *candidate {
		return b.f.rootTheme
	}
	for _, cached := range b.themePool {
		if *cached == *candidate {
			return cached
		}
	}
	if p := b.w.presented; p != nil {
		if p.rootTheme != nil && *p.rootTheme == *candidate {
			if pool && (b.f == nil || p.rootTheme != b.f.rootTheme) && !slices.Contains(b.themePool, p.rootTheme) {
				b.themePool = append(b.themePool, p.rootTheme)
			}
			return p.rootTheme
		}
		for i, cached := range p.themePool {
			if *cached == *candidate {
				if pool && i < 64 {
					b.presentedThemeMask |= uint64(1) << i
				} else if pool && !slices.Contains(b.themePool, cached) {
					b.themePool = append(b.themePool, cached)
				}
				return cached
			}
		}
	}
	return nil
}

// TODO(ADR-086/ADR-101): When SystemPreferences.ForcedColors and Theme.HighContrast
// land, apply forced-colors token overrides and explicit high-contrast precedence here.
func (b *builder) resolveTheme(raw *Theme, pool bool) *Theme {
	if raw == nil {
		if pool {
			return nil
		}
		return &lightThemeSnap
	}
	if th := b.findCachedTheme(raw, pool); th != nil {
		return th
	}
	var norm Theme
	if !pool && !b.w.verifying() && b.w.slots != nil && *raw == b.w.layoutEnv.theme {
		norm = b.w.layoutEnv.theme
	} else {
		norm = normalizeThemeValue(*raw)
	}
	if th := b.findCachedTheme(&norm, pool); th != nil {
		return th
	}
	snap := new(Theme)
	*snap = norm
	if pool {
		b.themePool = append(b.themePool, snap)
	}
	return snap
}

func (b *builder) resolveRootTheme(raw *Theme) *Theme   { return b.resolveTheme(raw, false) }
func (b *builder) resolveScopedTheme(raw *Theme) *Theme { return b.resolveTheme(raw, true) }

func (b *builder) finalizeThemePool() {
	p := b.w.presented
	if p != nil && len(b.themePool) == 0 && len(p.themePool) > 0 && len(p.themePool) <= 64 {
		mask := b.presentedThemeMask
		for _, th := range b.f.themeScopes {
			if i := slices.Index(p.themePool, th); i >= 0 {
				mask |= uint64(1) << i
			}
		}
		if mask == ^uint64(0)>>(64-len(p.themePool)) {
			b.f.themePool = p.themePool
			return
		}
	}
	if p != nil {
		for i, th := range p.themePool {
			if i < 64 && b.presentedThemeMask&(uint64(1)<<i) != 0 && !slices.Contains(b.themePool, th) {
				b.themePool = append(b.themePool, th)
			}
		}
	}
	for _, th := range b.f.themeScopes {
		if th != nil && th != b.f.rootTheme && th != &lightThemeSnap && th != &darkThemeSnap && !slices.Contains(b.themePool, th) {
			b.themePool = append(b.themePool, th)
		}
	}
	b.f.themePool = b.themePool
}

// hasNode reports whether n belongs to the node tree of f.
func (f *frame) hasNode(n *node) bool {
	if f == nil || n == nil {
		return false
	}
	if !f.work && n.slot != nil {
		return n.slot.cur == n && (n.id == "" || f.byID.get(n.id) == n)
	}
	for cur := n; f.root != nil && cur != nil; {
		if cur.slot != nil && f.version(cur.slot) != cur {
			return false
		}
		par := f.parent(cur)
		if cur.layer != nil {
			if !slices.Contains(f.root.children, cur) {
				return false
			}
			if par == nil {
				return true
			}
		} else if par == nil || !slices.Contains(par.children, cur) {
			return par == nil && cur == f.root
		}
		cur = par
	}
	return false
}

func (f *frame) effectiveRootTheme(fallback *Theme) *Theme {
	if f != nil && f.rootTheme != nil {
		return f.rootTheme
	}
	return fallback
}

func (f *frame) effectiveTheme(n *node, fallback *Theme) *Theme {
	if f == nil {
		return fallback
	}
	root := f.effectiveRootTheme(fallback)
	if len(f.themeScopes) == 0 {
		return root
	}
	for cur := n; cur != nil; cur = f.parent(cur) {
		if th, ok := f.themeScopes[cur.nodeBuild]; ok {
			return th
		}
	}
	return root
}

// setThemeScope records th as a scope boundary on nb if no inner boundary has
// already claimed nb (innermost wins). Must be called only on candidate/build frames.
func (f *frame) setThemeScope(nb *nodeBuild, th *Theme) {
	if nb == nil || th == nil || !f.work {
		return
	}
	if f.themeScopes == nil {
		f.themeScopes = make(map[*nodeBuild]*Theme)
	}
	if _, exists := f.themeScopes[nb]; !exists {
		f.themeScopes[nb] = th
	}
}

func (b *builder) recordThemeBoundary(nb *nodeBuild, th *Theme) {
	if nb == nil || th == nil || len(b.viewBuilds) == 0 {
		return
	}
	c := b.viewBuilds[len(b.viewBuilds)-1]
	// Record only the innermost boundary per nodeBuild so nested WithTheme
	// blocks on the same root preserve innermost-wins on replay.
	for _, existing := range c.themeBoundaries {
		if existing.build == nb {
			return
		}
	}
	c.themeBoundaries = append(c.themeBoundaries, themeScopeBoundary{build: nb, theme: th})
	for i := len(b.viewBuilds) - 1; i >= 0 && !b.viewBuilds[i].hasThemeScopes; i-- {
		b.viewBuilds[i].hasThemeScopes = true
	}
}

func (b *builder) restoreThemeScopes(c *viewBuildCache, skip []int) bool {
	return b.restoreThemeScopesWithSelf(c, skip, true)
}

func (b *builder) restoreStaticThemeScopes(c *viewBuildCache, skip []int) bool {
	return b.restoreThemeScopesWithSelf(c, skip, false)
}

func (b *builder) restoreThemeScopesWithSelf(c *viewBuildCache, skip []int, includeSelf bool) bool {
	if !c.hasThemeScopes {
		return false
	}
	restored := b.collectRestoredThemeScopes(c, skip, includeSelf)
	if restored {
		for i := len(b.viewBuilds) - 1; i >= 0 && !b.viewBuilds[i].hasThemeScopes; i-- {
			b.viewBuilds[i].hasThemeScopes = true
		}
	}
	return restored
}

func (b *builder) collectRestoredThemeScopes(c *viewBuildCache, skip []int, includeSelf bool) bool {
	restored := false
	// Replay inner views before enclosing boundaries so innermost-wins matches initial build order.
	for j, d := range c.views {
		if d.hasThemeScopes && !slices.Contains(skip, j) {
			if b.collectRestoredThemeScopes(d, nil, true) {
				restored = true
			}
		}
	}
	if includeSelf && b.applyViewThemeBoundaries(c) {
		restored = true
	}
	return restored
}

func (b *builder) applyViewThemeBoundaries(c *viewBuildCache) bool {
	if len(c.themeBoundaries) == 0 {
		return false
	}
	for _, entry := range c.themeBoundaries {
		b.f.setThemeScope(entry.build, entry.theme)
	}
	return true
}

func (f *frame) ensureNonInheritedTextColor(n *node, color Color) {
	if f.textColorLayers == nil {
		f.textColorLayers = make(map[*node]textColorLayer)
	}
	if _, exists := f.textColorLayers[n]; !exists {
		f.textColorLayers[n] = textColorLayer{base: color, inherited: false}
	}
}

func (b *builder) remapThemeBoundary(n *node, oldNB, newNB *nodeBuild) {
	if n == nil || oldNB == nil || newNB == nil || oldNB == newNB {
		return
	}
	var applied *Theme
	for i := len(b.viewBuilds) - 1; i >= 0; i-- {
		for k := range b.viewBuilds[i].themeBoundaries {
			if b.viewBuilds[i].themeBoundaries[k].build == oldNB {
				b.viewBuilds[i].themeBoundaries[k].build = newNB
				if applied == nil {
					applied = b.viewBuilds[i].themeBoundaries[k].theme
				}
			}
		}
	}
	if applied == nil && b.f != nil && len(b.f.themeScopes) > 0 {
		applied = b.f.themeScopes[oldNB]
	}
	if applied == nil || b.f == nil {
		return
	}
	b.f.setThemeScope(newNB, applied)
	if eff := b.f.themeScopes[newNB]; eff != nil {
		b.f.ensureNonInheritedTextColor(n, eff.Text)
	}
}

func (b *builder) evalThemeScope(e *themeScopeEl, owner View, scope string, dir LayoutDirection, th *Theme) Element {
	w := b.w
	if e.build == nil {
		b.errorf("WithTheme requires a non-nil build callback")
		return nil
	}
	cx := b.scopedCallbackContext(owner, scope, dir, th, true)
	rowsBefore := w.pendingRowReads(cx)
	out := verifyValue(w, "WithTheme:"+scope, func() Element { return e.build(cx) })
	if w.pendingRowReads(cx) != rowsBefore {
		b.noViewReuse()
	}
	// Also attach the current build's label when replaying a recorded result.
	if e.fieldControl != nil {
		out = e.fieldControl(out)
	}
	return out
}

func (b *builder) buildThemeScope(e *themeScopeEl, parent *node, owner View, scope string, ts textStyle, disabled bool) *node {
	prevLG, prevLI := b.enterLocalCallback()
	defer b.restoreLocalCallback(prevLG, prevLI)
	if !b.w.verifying() && b.localCallbackGen != 0 {
		prevEncOut := b.pushOutput(b.localCallbackGen)
		defer b.restoreOutput(prevEncOut)
	}
	if e.theme == nil {
		return b.build(b.evalThemeScope(e, owner, scope, ts.layoutDirection, b.th), parent, owner, scope, ts, disabled)
	}
	if e.build == nil {
		b.errorf("WithTheme requires a non-nil build callback")
		return nil
	}
	snap := verifyPureValue(b.w, "WithTheme snapshot:"+scope, func() *Theme {
		return b.resolveScopedTheme(e.theme)
	})
	prevTh, prevCtx, prevSkipThemeDeps := b.th, b.ctx, b.skipThemeDeps
	prevDynTextColor, prevDynColor := b.hasDynTextColor, b.dynTextColor

	b.th, b.ctx, b.skipThemeDeps = snap, b.withTheme(snap), nil
	b.hasDynTextColor, b.dynTextColor = false, Color{}
	defer func() {
		b.th, b.ctx, b.skipThemeDeps = prevTh, prevCtx, prevSkipThemeDeps
		b.hasDynTextColor, b.dynTextColor = prevDynTextColor, prevDynColor
	}()

	// Reset the 5 theme-derived text style fields while preserving layoutDirection, lang, and fixedTextScale.
	localTS := ts
	localTS.color, localTS.size, localTS.family, localTS.weight, localTS.lineHeight = snap.Text, snap.FontSize, snap.FontFamily.id, Regular, 0

	out := b.evalThemeScope(e, owner, scope, localTS.layoutDirection, snap)
	if _, isFE := out.(forEachElement); isFE {
		b.errorf("WithTheme %s cannot directly return ForEach in Stage 1b; wrap it in a single root container", atScope(scope))
		return nil
	}
	root := b.build(out, parent, owner, scope, localTS, disabled)
	if root != nil {
		b.f.setThemeScope(root.nodeBuild, snap)
		b.f.ensureNonInheritedTextColor(root, snap.Text)
		b.recordThemeBoundary(root.nodeBuild, snap)
	}
	return root
}

func (w *windowRuntime) pendingRowReads(cx *Cx) int {
	if cx == nil || w.values.rows == nil {
		return 0
	}
	if r := w.values.rows[valueReaderKey{cx.view, cx.valueComponent, cx.valuePhase}]; r != nil {
		return len(r.next)
	}
	return 0
}

// scopedCallbackContext returns a build-phase Cx carrying explicit scoped theme.
func (b *builder) scopedCallbackContext(owner View, scope string, dir LayoutDirection, th *Theme, trackDeps bool) *Cx {
	cx := &Cx{
		w:         b.w,
		view:      owner,
		scope:     scope,
		scoped:    scope != "",
		trackDeps: trackDeps,
		direction: dir,
		th:        th,
	}
	b.rowValueContext(cx)
	return cx
}

// buildNodeContext constructs a build-phase Cx for n using the builder's
// current active theme rather than w.presented.
func (b *builder) buildNodeContext(n *node) *Cx {
	if n == nil {
		return b.scopedCallbackContext(b.w.root, "", b.w.resolvedDirection(), b.th, false)
	}
	cx := b.scopedCallbackContext(n.owner, "", n.ts.layoutDirection, b.th, false)
	return cx
}

func (b *builder) effectiveContextTheme(ctx *buildContext) *Theme {
	if th := ctx.themeContext(); th != nil {
		return th
	}
	return b.f.effectiveRootTheme(b.th)
}
