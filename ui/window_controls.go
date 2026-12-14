package ui

import (
	"math"
	"slices"
	"strconv"

	"github.com/linuxsong/ambi/internal/layout"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

type windowControlsEl uint8

func (b *builder) buildWindowContent(win *node, el Element, ts textStyle) *node {
	w := b.w
	if w.titleBar == nil || w.titleBar.standardHeight == 0 {
		return b.buildViewOutput(w.root, el, win, "", ts, false)
	}
	b.f.standardTitleBar = true
	win.style.PaddingTop(w.titleBar.standardHeight)
	// Give the application its own containing block. Absolute children
	// would otherwise position against the drawable's top instead of the
	// first row beneath the title bar.
	content := b.newNode(nodeBuild{kind: kindDiv, owner: w.root, ts: ts, checked: -1}, win)
	b.slotOf(content)
	content.style.Column().SizeFull().AlignItems(Stretch).OverflowHidden()
	var children []layout.NodeID
	if child := b.buildViewOutput(w.root, el, content, "", ts, false); child != nil {
		content.children = []*node{child}
		children = []layout.NodeID{child.lid}
	}
	content.lid = b.layoutNode(content, toLayoutStyle(&content.style, content.ts.layoutDirection), nil, children...)
	return content
}

const (
	leftWindowControls windowControlsEl = iota + 1
	rightWindowControls
	windowControlsScope = "window-controls"
)

func (windowControlsEl) isElement() {}

// WindowControlsLeft places the controls at the physical left side of an
// overlay title bar. Use it with WindowOptions.PlaceWindowControls. On
// macOS it reserves space for the system buttons (on the right in RTL)
// and moves them to the reserved space within the title bar band. On Windows
// it draws the buttons when the window is right-to-left. On X11 the desktop
// layout can place buttons on either side. Include both elements when the
// controls can change sides. The element takes no space on sides without
// controls, in macOS full screen, or on platforms with a standard title
// bar or system-fixed control positions.
// Include at most one element for this side in a window.
func WindowControlsLeft() Element { return leftWindowControls }

// WindowControlsRight places the controls at the physical right side of an
// overlay title bar. On Windows it draws the buttons when the window is
// left-to-right. See WindowControlsLeft for placement and sizing behavior.
func WindowControlsRight() Element { return rightWindowControls }

func (side windowControlsEl) id() string {
	if side == leftWindowControls {
		return "window-controls-left"
	}
	return "window-controls-right"
}

func (b *builder) buildPlacedWindowControls(side windowControlsEl, parent *node, owner View, ts textStyle) *node {
	w := b.w
	if !w.placeWindowControls {
		if w.verifyIncremental {
			b.errorf("%s requires WindowOptions.PlaceWindowControls", side.id())
		}
		return nil
	}
	if w.verifyIncremental {
		b.noViewReuse()
		bit := uint8(1 << (side - leftWindowControls))
		if b.windowControlElements&bit != 0 {
			b.errorf("multiple %s elements in one window", side.id())
			return nil
		}
		b.windowControlElements |= bit
	}
	t := w.titleBar
	if t == nil || t.report.Height <= 0 {
		return nil
	}
	// Placed controls have window-wide IDs. Build them each pass so two
	// placements cannot be hidden from the duplicate check by a kept view.
	b.noViewReuse()
	if n := b.ids[side.id()]; n != nil && n.controlGroup == side {
		return nil
	}
	return b.buildWindowControlGroup(side, parent, owner, "", ts)
}

// buildWindowControlGroup is shared by app-placed controls and the default
// layer. The platform selects the physical end and keeps the button order
// logical. The row mirrors that order using the window direction.
func (b *builder) buildWindowControlGroup(side windowControlsEl, parent *node, owner View, scope string, ts textStyle) *node {
	t := b.w.titleBar
	index := side - leftWindowControls
	buttons := t.drawn[index]
	native := t.native[index]
	var d *DivElement
	switch {
	case len(buttons) > 0:
		d = Div().LayoutDirection(b.w.resolvedDirection()).Row().
			Width(float32(len(buttons)) * t.controlStyle.ButtonWidth()).Height(t.height()).Shrink(0)
		var occurrences [platform.WindowControlClose + 1]int
		for _, control := range buttons {
			button := b.captionButton(control)
			occurrences[control]++
			if count := occurrences[control]; count > 1 {
				// GTK allows repeated controls within one group.
				button.ID(button.id + "-" + strconv.Itoa(count))
			}
			d.Child(button)
		}
	case b.w.placeWindowControls && native.Width > 0 && native.Height > 0:
		d = Div().Width(native.Width).Height(native.Height).Shrink(0)
		d.attrs().exposure = semanticHidden
	default:
		return nil
	}
	n := b.buildDiv(d.ID(side.id()), parent, owner, scope, ts, false)
	if n != nil {
		n.controlGroup = side
		for i, c := range n.children {
			c.windowControl = buttons[i]
			if t.controlStyle == platform.WindowControlStyleGNOME {
				c.decoration = decorationGNOMECaptionButton
			}
		}
	}
	return n
}

// captionIcon fills its button so centering uses the laid-out button edges.
// Giving the symbol a separate 10 epx layout box would round those edges twice.
type captionIcon text.Icon

func (captionIcon) isElement() {}

func (b *builder) buildCaptionIcon(icon captionIcon, parent *node, owner View, ts textStyle) *node {
	n := b.newNode(nodeBuild{kind: kindCaptionIcon, icon: uint32(icon), owner: owner, ts: ts,
		hidden: parent.hidden, disabled: parent.disabled, checked: -1}, parent)
	b.setPrivate(n, false)
	n.style.WidthFull().HeightFull()
	n.lid = b.layoutNode(n, toLayoutStyle(&n.style, n.ts.layoutDirection), nil)
	return n
}

func (b *builder) paintCaptionIcon(sc *scene.Scene, n *node, opacity float32) {
	// Snap in device space, including static scale and translation effects.
	// The Windows rule follows PaintSymbol in Chromium's windows_caption_button.cc.
	transform := sc.Transform()
	button := transform.Rect(b.phys(n.bounds))
	key := text.CaptionGlyphKey(text.Icon(n.icon), n.zoom*b.scale*transform.Scale)
	x := float32(math.Floor(float64(button.X + (button.W-key.Size)/2)))
	y := float32(math.Floor(float64(button.Y + (button.H-key.Size)/2)))
	box := scene.Rect{X: x, Y: y, W: key.Size, H: key.Size}
	sc.SetTransform(scene.Identity)
	defer sc.SetTransform(transform)
	if box.Intersect(sc.CurrentClip()).Empty() {
		return
	}
	sc.AddGlyph(scene.Glyph{Key: key, X: x, Y: y, Color: toSceneColor(b.effectiveTextColor(n), opacity)})
}

type captionAppearance struct {
	minimize, maximize, restore, close text.Icon
	closeHover                         Color
}

func captionAppearanceFor(style platform.WindowControlStyle) captionAppearance {
	switch style {
	case platform.WindowControlStyleGNOME:
		return captionAppearance{text.IconGNOMEMinimize, text.IconGNOMEMaximize,
			text.IconGNOMERestore, text.IconGNOMEClose, Transparent}
	case platform.WindowControlStyleWindows10:
		return captionAppearance{text.IconWindows10Minimize, text.IconWindows10Maximize,
			text.IconWindows10Restore, text.IconWindows10Close, RGB(0xe81123)}
	default:
		return captionAppearance{text.IconWindows11Minimize, text.IconWindows11Maximize,
			text.IconWindows11Restore, text.IconWindows11Close, RGB(0xc42b1c)}
	}
}

func (b *builder) captionButton(control platform.WindowControl) *DivElement {
	t := b.w.titleBar
	appearance := captionAppearanceFor(t.controlStyle)
	str := b.appStrings()
	var id, label string
	var icon text.Icon
	switch control {
	case platform.WindowControlMinimize:
		id, label, icon = "minimize", str.WindowMinimize, appearance.minimize
	case platform.WindowControlMaximize:
		id, label, icon = "maximize", str.WindowMaximize, appearance.maximize
		if t.zoomed {
			label, icon = str.WindowRestore, appearance.restore
		}
	case platform.WindowControlClose:
		id, label, icon = "close", str.WindowClose, appearance.close
	}
	color := b.th.Text
	button := Div().ID(id).Role(RoleButton).Label(label).
		Width(t.controlStyle.ButtonWidth()).Height(t.height()).Shrink(0).
		AlignItems(Center).JustifyContent(Center).
		OnClick(func(cx *Cx) { cx.w.runWindowControl(control) }).
		Child(captionIcon(icon))
	hc := b.w != nil && b.w.app != nil && (b.w.app.sysPrefs.HighContrast || b.w.app.sysPrefs.ForcedColors)
	if t.controlStyle == platform.WindowControlStyleGNOME {
		// libadwaita's _header-bar.scss and _buttons.scss give the circle
		// three currentColor opacities and dim the entire group on backdrop.
		if !b.w.winActive.value {
			if hc {
				color = b.th.TextMuted
			} else {
				color.A *= 0.5
			}
		}
		if hc {
			button.Background(b.th.Surface).Border(1, b.th.BorderStrong).
				HoverStyle(func(s *Style) { s.Background(b.th.AccentFill).TextColor(b.th.AccentText) }).
				ActiveStyle(func(s *Style) { s.Background(b.th.AccentActive).TextColor(b.th.AccentText) })
		} else {
			button.Background(color.WithAlpha(color.A * 0.10)).
				HoverStyle(func(s *Style) { s.Background(color.WithAlpha(color.A * 0.15)) }).
				ActiveStyle(func(s *Style) { s.Background(color.WithAlpha(color.A * 0.30)) })
		}
	} else if hc {
		pal := b.w.app.hcColors
		normalBg, normalFg, borderCol := b.th.Surface, b.th.Text, b.th.BorderStrong
		hiBg, hiFg := b.th.AccentFill, b.th.AccentText
		if pal.Active {
			normalBg = Color{R: pal.ButtonFace[0], G: pal.ButtonFace[1], B: pal.ButtonFace[2], A: 1}
			normalFg = Color{R: pal.ButtonText[0], G: pal.ButtonText[1], B: pal.ButtonText[2], A: 1}
			borderCol = normalFg
			hiBg = Color{R: pal.Highlight[0], G: pal.Highlight[1], B: pal.Highlight[2], A: 1}
			hiFg = Color{R: pal.HighlightText[0], G: pal.HighlightText[1], B: pal.HighlightText[2], A: 1}
		}
		color = normalFg
		if !b.w.winActive.value && !pal.Active {
			color = b.th.TextMuted
		}
		button.Background(normalBg).Border(1, borderCol).
			HoverStyle(func(s *Style) { s.Background(hiBg).TextColor(hiFg) }).
			ActiveStyle(func(s *Style) { s.Background(hiBg).TextColor(hiFg) })
	} else {
		if !b.w.winActive.value {
			color.A *= 0.48
		}
		hover := func(s *Style) { s.Background(RGBA(0x808080, 0.22)) }
		if control == platform.WindowControlClose {
			red := appearance.closeHover
			hover = func(s *Style) { s.Background(red).TextColor(White) }
		}
		button.HoverStyle(hover)
	}
	button.TextColor(color)
	button.selectRow = control != platform.WindowControlClose // closing can end the window or application
	return button
}

func (b *builder) paintGNOMECaptionBackground(sc *scene.Scene, n *node, style *Style, opacity float32) {
	r := b.phys(n.bounds)
	diameter := min(platform.GNOMECaptionButtonDiameter*n.zoom*b.scale, r.W, r.H)
	sc.AddQuad(scene.Quad{
		Bounds: scene.Rect{X: r.X + (r.W-diameter)/2, Y: r.Y + (r.H-diameter)/2, W: diameter, H: diameter},
		Fill:   toSceneColor(style.bg, opacity),
		Radii:  scene.UniformRadii(diameter / 2),
	})
}

func (w *windowRuntime) runWindowControl(control platform.WindowControl) {
	if w.closed {
		return
	}
	if blocker, byFP := w.modalBlock(); blocker != nil || byFP {
		w.bounceModalBlock(blocker, byFP)
		return
	}
	switch control {
	case platform.WindowControlMinimize:
		w.handle.Minimize()
	case platform.WindowControlMaximize:
		// A press can outlive the frame that exposed the button.
		if w.winState.value != WindowStateFullScreen {
			w.handle.ToggleMaximize()
		}
	case platform.WindowControlClose:
		if (*platformHandler)(w).CloseRequested() {
			w.handle.Close()
		}
	}
}

var windowBorderLayer = AnchoredElement{passThrough: true}

func (b *builder) buildWindowControlLayer(win *node) error {
	w := b.w
	t := w.titleBar
	if t == nil {
		return nil
	}
	drawControls := t.standardHeight > 0 || !w.placeWindowControls && t.report.Height > 0 && len(t.drawn[0])+len(t.drawn[1]) > 0
	if !drawControls && !t.decoration.Border {
		return nil
	}
	// Dialogs are anchored layers with a scrim around their modal scope.
	// Insert after the topmost such layer and below floating popups.
	at := min(1, len(win.children))
	for i := len(win.children) - 1; i >= at; i-- {
		n := win.children[i]
		b.f.summarize(n, b.summaryStates())
		if lastModal(n) != nil {
			at = i + 1
			break
		}
	}
	if drawControls {
		if w.layerTree == nil {
			w.layerTree = layout.NewTree()
		}
		main := b.tree
		defer func() { b.tree = main }()
		b.tree = w.layerTree
		if t.standardHeight > 0 {
			if err := b.buildStandardTitleBarLayer(win, at); err != nil {
				return err
			}
			at++
		}
		for _, side := range [...]windowControlsEl{leftWindowControls, rightWindowControls} {
			if b.w.verifying() {
				b.tree.Reset()
			}
			n := b.buildWindowControlGroup(side, win, w.root, windowControlsScope, win.ts)
			if n == nil {
				continue
			}
			if err := b.placeTitleBarLayer(win, n, at, side == rightWindowControls); err != nil {
				return err
			}
			at++
		}
	}
	if t.decoration.Border {
		// This paint-only leaf has no layout, input or semantic identity.
		n := b.newNode(nodeBuild{kind: kindDiv, owner: w.root, ts: win.ts, checked: -1}, win)
		n.layer, n.decoration = &windowBorderLayer, decorationWindowBorder
		n.bounds, n.clip, n.zoom = win.bounds, win.clip, 1
		win.children = slices.Insert(win.children, at, n)
	}
	return nil
}

func (b *builder) buildStandardTitleBarLayer(win *node, at int) error {
	w := b.w
	t := w.titleBar
	if w.verifying() {
		b.tree.Reset()
	}
	left := float32(len(t.drawn[0]))*t.controlStyle.ButtonWidth() + 12
	right := float32(len(t.drawn[1]))*t.controlStyle.ButtonWidth() + 12
	availW := w.width - left - right
	appTS := float32(1)
	if w.app != nil {
		appTS = w.app.effectiveTextScale()
	}
	bar := Div().ID("title-bar").Row().AlignItems(Center).Width(w.width).Height(t.standardHeight).
		Background(b.th.Surface).PaddingLeft(left).PaddingRight(right)
	fontSize, weight, lineHeight, showTitle := titleBarClampedTextParams(
		b.fonts, w.title, b.th, t.controlStyle, appTS, b.scale, t.standardHeight, availW,
	)
	if showTitle {
		title := Text(w.title).ID("title").Truncate().MinWidth(0).FontSize(fontSize).TextScaleFixed(true)
		if t.controlStyle == platform.WindowControlStyleGNOME {
			if weight == Bold {
				title.Bold()
			} else if weight != Regular {
				title.FontWeight(weight)
			}
			if lineHeight > 0 {
				title.LineHeight(lineHeight)
			}
		}
		bar.Child(title)
	}
	n := b.buildDiv(bar, win, w.root, windowControlsScope, win.ts, false)
	if err := b.placeTitleBarLayer(win, n, at, false); err != nil {
		return err
	}
	if t.controlStyle == platform.WindowControlStyleGNOME && len(n.children) > 0 {
		// Like AdwHeaderBar's loose centering, keep the title centered
		// unless it needs to shift to fit between the groups.
		label := n.children[0]
		x := clampf((w.width-label.bounds.Width)/2, left, max(left, w.width-right-label.bounds.Width))
		label.bounds.X = float32(math.Round(float64(x*b.scale))) / b.scale
	}
	return nil
}

func titleBarClampedTextParams(fonts *text.FontSystem, title string, th *Theme, controlStyle platform.WindowControlStyle, appTextScale, winScale, standardHeight, availW float32) (fontSize float32, weight Weight, lineHeight float32, showTitle bool) {
	baseSize := resolveThemeFontSize(th)
	weight = Regular
	if controlStyle == platform.WindowControlStyleGNOME {
		weight = Bold
		if roleSize, _, roleLH, ok := resolveTextRole(TextRoleBodyStrong, th); ok {
			baseSize = roleSize
			lineHeight = roleLH
		}
	}
	e := appTextScale
	if !(e > 0) || math.IsNaN(float64(e)) || math.IsInf(float64(e), 0) {
		e = 1
	}
	fontSize = min(baseSize*min(e, float32(1.5)), float32(21))
	bandTop := float32(4)
	bandBot := standardHeight - 4
	if bandBot <= bandTop {
		return fontSize, weight, lineHeight, false
	}
	if title == "" {
		return fontSize, weight, lineHeight, true
	}
	if availW <= 0 {
		return fontSize, weight, lineHeight, false
	}
	if fonts == nil {
		return fontSize, weight, lineHeight, true
	}
	if !(winScale > 0) {
		winScale = 1
	}
	var family string
	if th != nil {
		family = th.FontFamily.id.String()
	}
	makeStyle := func(sz float32, maxW float32, ellipsis bool) (text.Style, text.LayoutOptions) {
		st := text.Style{Size: sz * winScale, Weight: text.Weight(weight), Scale: winScale, Family: family}
		opt := text.LayoutOptions{MaxWidth: maxW * winScale, MaxLines: 1, Ellipsis: ellipsis}
		if lineHeight > 0 {
			opt.LineHeight = lineHeight * sz * winScale
		}
		return st, opt
	}
	roundLayout := func(v float32) float32 {
		return float32(math.Floor(float64(v*winScale+0.5))) / winScale
	}
	evalTitle := func(sz float32) (*text.Paragraph, bool) {
		st, opt := makeStyle(sz, availW, true)
		p := fonts.Layout(title, st, opt)
		if p == nil || len(p.Lines) == 0 {
			return p, true
		}
		_, boxH := textBoxSize(p, opt, winScale)
		boxTop := (standardHeight - boxH) / 2
		snappedTop := roundLayout(boxTop)
		snappedBot := roundLayout(boxTop + boxH)
		if snappedTop < bandTop || snappedBot > bandBot {
			return p, false
		}
		line := &p.Lines[0]
		penY := snappedTop*winScale + line.Baseline
		inkTop, inkBot, hasInk := titleLineVerticalInk(fonts, line, st.Size, penY, winScale)
		if !hasInk {
			return p, true
		}
		return p, inkTop >= bandTop && inkBot <= bandBot
	}
	const minTitleFontSize float32 = 6
	if fontSize < minTitleFontSize {
		return fontSize, weight, lineHeight, false
	}
	p, ok := evalTitle(fontSize)
	for range 32 {
		if ok || fontSize-0.5 < minTitleFontSize {
			break
		}
		fontSize -= 0.5
		p, ok = evalTitle(fontSize)
	}
	if !ok || p == nil || len(p.Lines) == 0 || len(p.Lines[0].Glyphs) == 0 {
		return fontSize, weight, lineHeight, false
	}
	return fontSize, weight, lineHeight, true
}

func titleLineVerticalInk(fonts *text.FontSystem, line *text.Line, baseSizePx, penY, winScale float32) (top, bot float32, ok bool) {
	if fonts == nil || line == nil || !(winScale > 0) {
		return 0, 0, false
	}
	cover := func(t, b float32) {
		if !ok {
			top, bot, ok = t, b, true
			return
		}
		if t < top {
			top = t
		}
		if b > bot {
			bot = b
		}
	}
	coverKey := func(key scene.GlyphKey, gy float32) {
		mask, _, offY, rok := fonts.RasterizeGlyph(key)
		if !rok || mask == nil {
			return
		}
		snappedY := float32(math.Floor(float64(gy) + 0.5))
		mb := mask.Bounds()
		for y := mb.Min.Y; y < mb.Max.Y; y++ {
			row := (y - mb.Min.Y) * mask.Stride
			for x := 0; x < mb.Dx(); x++ {
				if mask.Pix[row+x] > 0 {
					py := offY + y - mb.Min.Y
					cover((snappedY+float32(py))/winScale, (snappedY+float32(py+1))/winScale)
					break
				}
			}
		}
	}
	for _, g := range line.Glyphs {
		gSize := baseSizePx
		if g.Size > 0 {
			gSize = g.Size
		}
		switch fonts.ColorFormat(g.Face) {
		case text.ColorBitmap:
			if cg, cok := fonts.ColorGlyph(g.Face, g.ID, gSize); cok {
				cover((penY+g.Y+cg.Y)/winScale, (penY+g.Y+cg.Y+cg.H)/winScale)
				continue
			}
		case text.ColorLayers:
			if layers := fonts.GlyphLayers(g.Face, g.ID); len(layers) > 0 {
				for _, layer := range layers {
					coverKey(scene.GlyphKey{Face: g.Face, Glyph: uint32(layer.Glyph), Size: gSize}, penY+g.Y)
				}
				continue
			}
		}
		coverKey(scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: gSize}, penY+g.Y)
	}
	return top, bot, ok
}

func (b *builder) placeTitleBarLayer(win, n *node, at int, right bool) error {
	if frameMetricsEnabled {
		b.w.metricCount(metricComputes, 1)
	}
	avail := layout.Size[layout.AvailableSpace]{Width: layout.MaxContent(), Height: layout.MaxContent()}
	if err := b.computeLayout(n.lid, avail); err != nil {
		return err
	}
	l := b.tree.Layout(n.lid)
	var x float32
	if right {
		x = b.w.width - l.Size.Width
	}
	b.place(n, Point{x - l.Location.X, -l.Location.Y}, 1, Rect{0, 0, b.w.width, b.w.height})
	win.children = slices.Insert(win.children, at, n)
	return nil
}

func (b *builder) checkWindowControls() {
	w := b.w
	t := w.titleBar
	if !w.verifyIncremental || !w.placeWindowControls || t == nil || t.report.Height <= 0 {
		return
	}
	for _, side := range [...]windowControlsEl{leftWindowControls, rightWindowControls} {
		i := side - leftWindowControls
		if len(t.drawn[i]) != 0 || t.native[i].Width > 0 {
			if b.f.placedWindowControls(side) == nil {
				b.errorf("PlaceWindowControls is set but %s is missing", side.id())
			}
		}
	}
}

func (f *frame) placedWindowControls(side windowControlsEl) *node {
	n := f.byID.get(side.id())
	if n != nil && n.controlGroup == side && !n.hidden {
		return n
	}
	return nil
}

func (w *windowRuntime) syncTitleBarControls() {
	t := w.titleBar
	f := w.presented
	if t == nil || !w.placeWindowControls || t.report.Height <= 0 || f == nil || f.titleBarHeight <= 0 {
		return
	}
	var placed [2]platform.Rect
	for _, side := range [...]windowControlsEl{leftWindowControls, rightWindowControls} {
		i := side - leftWindowControls
		if t.native[i].Width > 0 {
			if n := f.placedWindowControls(side); n != nil {
				if g := f.window(n); g.shows(n.bounds) {
					placed[i] = toPlatformRect(g.rect(n.bounds))
				}
			}
		}
	}
	if placed != t.placed {
		t.placed = placed
		t.window.PlaceControls(placed[0], placed[1])
	}
}

// windowControlButton resolves a hit on the icon or button itself.
func (f *frame) windowControlButton(hit *node) *node {
	if f.titleBarHeight <= 0 {
		return nil
	}
	for n := hit; n != nil; n = f.parent(n) {
		if n.windowControl != 0 {
			return n
		}
		if n.layer != nil || n.kind == kindWebView {
			break
		}
	}
	return nil
}

// hitPlacedWindowControls lets shell buttons under a modal scrim still
// receive pointer events. Active modal content and popups take precedence.
func (f *frame) hitPlacedWindowControls(p Point, timer metricsHitTimer) *node {
	if f.titleBarHeight > 0 && f.modal != nil {
		for _, side := range [...]windowControlsEl{rightWindowControls, leftWindowControls} {
			if n := f.placedWindowControls(side); n != nil {
				if hit := hitIn(n, p, timer); f.windowControlButton(hit) != nil {
					return hit
				}
			}
		}
	}
	return nil
}
