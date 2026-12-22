package core

import (
	"errors"
	"fmt"
	"os"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/text"
)

const (
	defaultHeadlessWidth  float32 = 640
	defaultHeadlessHeight float32 = 480
	defaultHeadlessScale  float32 = 1.0
)

// Window owns a retained node tree, four-stage frame pipeline, and exported scene.
type Window struct {
	app       *App
	pipeline  *framePipeline
	fonts     *text.FontSystem
	theme     *Theme
	layoutDir LayoutDirection
	closed    bool
}

func (w *Window) onAppThemeChanged() {
	if w == nil || w.closed || w.pipeline == nil {
		return
	}
	if w.theme != nil {
		return
	}
	w.pipeline.tree.themeDep.notifyChanged()
	if root := w.pipeline.tree.rootNode(); root != nil {
		w.pipeline.tree.markSubtreeDirtyInh(root, inhTheme)
	}
	w.pipeline.render.visualStale = true
}

func (w *Window) onAppLayoutDirectionChanged() {
	if w == nil || w.closed || w.pipeline == nil {
		return
	}
	if w.layoutDir != LayoutDirectionAutomatic {
		return
	}
	if root := w.pipeline.tree.rootNode(); root != nil {
		w.pipeline.tree.markDirty(root, dirtyStyle|dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
	}
	w.pipeline.render.visualStale = true
}

func (w *Window) inspectNode(id NodeID) (corebridge.InspectInfo, error) {
	if w == nil || w.pipeline == nil {
		return corebridge.InspectInfo{}, errors.New("core: window is closed")
	}
	n := w.pipeline.tree.resolve(id)
	if n == nil {
		return corebridge.InspectInfo{}, fmt.Errorf("core: node %d not found", id)
	}
	return w.buildInspectInfo(n), nil
}

func (w *Window) buildInspectInfo(n *RenderNode) corebridge.InspectInfo {
	tree := w.pipeline.tree
	path := tree.canonicalPathForNode(n)
	dispID := n.explicitID()
	if d, ok := tree.ids.disambigByID[n.id]; ok {
		dispID = d
	}
	geomNode := n
	if n.isTransparentHost() {
		if vis := firstVisualChild(n); vis != nil {
			geomNode = vis
		}
	}
	rs, isResolved := geomNode.effectiveResolvedStyle()
	th := w.effectiveThemeForNode(geomNode)
	info := corebridge.InspectInfo{
		NodeID:      uint64(n.id),
		ExplicitID:  dispID,
		Key:         n.explicitKey(),
		Path:        path,
		Role:        string(defaultSemanticRole(geomNode.kind)),
		Hidden:      n.flags&flagHidden != 0,
		Disabled:    n.flags&flagDisabled != 0,
		Private:     n.flags&flagPrivate != 0,
		Bounds:      toBridgeRect(n.bounds),
		ClipRect:    toBridgeRect(n.clipRect),
		VisibleRect: toBridgeRect(n.bounds.Intersect(n.clipRect)),
		Style:       buildInspectStyle(geomNode, rs, isResolved, th),
		ChildCount:  len(n.children),
	}
	if geomNode.kind == kindText && geomNode.cold != nil && geomNode.cold.text != nil {
		info.Text = buildInspectText(geomNode.cold.text)
	}
	return info
}

func firstVisualChild(n *RenderNode) *RenderNode {
	for cur := n; cur != nil; {
		if !cur.isTransparentHost() {
			return cur
		}
		if len(cur.children) == 0 {
			return nil
		}
		cur = cur.children[0]
	}
	return nil
}

func (w *Window) effectiveThemeForNode(n *RenderNode) *Theme {
	for cur := n; cur != nil; cur = cur.parentPtr {
		if cur.cold != nil && cur.cold.theme != nil && cur.cold.theme.hasTheme {
			return cur.cold.theme.themePtr
		}
	}
	return w.pipeline.effectiveTheme()
}

func buildInspectStyle(n *RenderNode, rs *resolvedStyle, isResolved bool, th *Theme) corebridge.InspectStyle {
	out := corebridge.InspectStyle{
		Opacity:          n.opacity,
		EffectiveOpacity: effectiveNodeOpacity(n),
	}
	if rs == nil {
		return out
	}
	if rs.set[0]&(sBg|sDefaultBg) != 0 {
		if isResolved {
			out.Background = toBridgeColor(rs.bg)
		} else {
			out.Background = toBridgeColor(rs.resolveBg(th))
		}
	}
	if rs.set[0]&sBorderC != 0 {
		if isResolved {
			out.BorderColor = toBridgeColor(rs.borderC)
		} else {
			out.BorderColor = toBridgeColor(rs.resolveBorderColor(th))
		}
	}
	out.BorderWidths = rs.borderW
	out.CornerRadii = resolvedRadii(rs, n.effectiveLayoutDir())
	out.OverflowX = mapBridgeOverflow(rs.overflowX)
	out.OverflowY = mapBridgeOverflow(rs.overflowY)
	out.Direction = mapBridgeDirection(rs.direction)
	out.GapX = rs.gapX
	out.GapY = rs.gapY
	out.FlexGrow = rs.grow
	out.FlexShrink = rs.shrink
	out.Elevation = uint8(rs.elevationValue())
	out.Cursor = uint8(rs.cursor)
	return out
}

func buildInspectText(tc *textCold) *corebridge.InspectText {
	out := &corebridge.InspectText{
		Content:    tc.content,
		Redacted:   tc.redacted,
		LineHeight: tc.lineHeight,
		FontSize:   tc.fontSize,
	}
	if tc.redacted {
		out.Content = ""
	}
	if tc.para != nil {
		out.Lines = len(tc.para.Lines)
		out.Truncated = tc.para.Truncated
		if out.LineHeight == 0 && tc.lastScale > 0 {
			out.LineHeight = tc.para.LineHeight / tc.lastScale
		}
	}
	return out
}

func effectiveNodeOpacity(n *RenderNode) float32 {
	op := float32(1)
	for cur := n; cur != nil; cur = cur.parentPtr {
		op *= cur.opacity
	}
	return op
}

func mapBridgeOverflow(m overflowMode) uint8 {
	switch m {
	case overflowHidden:
		return corebridge.OverflowHidden
	case overflowScroll:
		return corebridge.OverflowScroll
	default:
		return corebridge.OverflowVisible
	}
}

func mapBridgeDirection(d flexDirection) uint8 {
	switch d {
	case dirColumn:
		return corebridge.DirectionColumn
	case dirRowReverse:
		return corebridge.DirectionRowReverse
	case dirColumnReverse:
		return corebridge.DirectionColumnReverse
	case dirGrid:
		return corebridge.DirectionGrid
	default:
		return corebridge.DirectionRow
	}
}

func toBridgeRect(r Rect) corebridge.Rect {
	return corebridge.Rect{X: r.X, Y: r.Y, Width: r.Width, Height: r.Height}
}

func toBridgeColor(c ResolvedColor) corebridge.ColorRGBA {
	return corebridge.ColorRGBA{R: c.R, G: c.G, B: c.B, A: c.A}
}

// headlessCore is the single-threaded synchronous headless driver backing both
// package core tests and dev.Headless via internal/corebridge.
type headlessCore struct {
	app         *App
	ownsApp     bool
	win         *Window
	closed      bool
	manualClock bool
}

func normalizeHeadlessDim(v, fallback float32) float32 {
	if !(v > 0) || !isFinite(v) {
		return fallback
	}
	return v
}

func newHeadlessCore(cfg corebridge.HeadlessConfig) *headlessCore {
	w := normalizeHeadlessDim(cfg.Width, defaultHeadlessWidth)
	h := normalizeHeadlessDim(cfg.Height, defaultHeadlessHeight)
	scale := normalizeHeadlessDim(cfg.Scale, defaultHeadlessScale)

	var app *App
	ownsApp := false
	if cfg.App == nil {
		app = NewApp()
		ownsApp = true
	} else {
		typed, ok := cfg.App.(*App)
		if !ok || typed == nil {
			panic("core: HeadlessConfig.App must be a *core.App")
		}
		app = typed
	}

	var rootEl Element
	if cfg.Root != nil {
		typed, ok := cfg.Root.(Element)
		if !ok {
			panic("core: HeadlessConfig.Root must implement core.Element")
		}
		rootEl = typed
	}

	verifyInc := cfg.VerifyIncremental
	if !cfg.VerifyIncrementalSet {
		verifyInc = os.Getenv("AMBI_VERIFY_INCREMENTAL") == "1"
	}

	fonts, err := text.NewFontSystem(text.Options{System: false})
	if err != nil {
		panic(fmt.Errorf("core: failed to initialize embedded font system: %w", err))
	}

	win := &Window{
		app:       app,
		fonts:     fonts,
		layoutDir: mapConfigDirection(cfg.Direction),
	}
	pipe := newFramePipeline(app, win, fonts, w, h, scale, cfg.AllowDuplicateIDs, verifyInc)
	pipe.rootEl = rootEl
	win.pipeline = pipe

	app.windows = append(app.windows, win)
	app.notifyWindowAdded(win)

	hc := &headlessCore{
		app:         app,
		ownsApp:     ownsApp,
		win:         win,
		manualClock: cfg.ManualClock,
	}
	hc.Frame()
	return hc
}

func mapConfigDirection(d uint8) LayoutDirection {
	switch d {
	case corebridge.LayoutDirectionLeftToRight:
		return LayoutDirectionLeftToRight
	case corebridge.LayoutDirectionRightToLeft:
		return LayoutDirectionRightToLeft
	default:
		return LayoutDirectionAutomatic
	}
}

func (hc *headlessCore) Close() {
	if hc == nil || hc.closed {
		return
	}
	hc.closed = true
	if hc.win != nil && !hc.win.closed {
		hc.win.closed = true
		if root := hc.win.pipeline.tree.rootNode(); root != nil {
			var unmountSlots, discardSlots []*componentSlot
			collectSubtreeSlotsPostOrder(root, &unmountSlots, &discardSlots)
			for _, slot := range discardSlots {
				slot.discard()
			}
			for _, slot := range unmountSlots {
				slot.commitUnmount()
			}
			hc.win.pipeline.tree.detachLayoutSubtree(root)
		}
		if hc.win.fonts != nil {
			hc.win.fonts.Close()
			hc.win.fonts = nil
		}
		hc.app.removeWindow(hc.win)
		hc.app.notifyWindowRemoved(hc.win)
	}
	if hc.ownsApp && hc.app != nil {
		hc.app.closeApp()
	}
}

func (hc *headlessCore) App() any {
	if hc == nil {
		return nil
	}
	return hc.app
}

func (hc *headlessCore) Window() any {
	if hc == nil {
		return nil
	}
	return hc.win
}

func (hc *headlessCore) Run(fn func(app any)) {
	if hc == nil || hc.closed {
		return
	}
	if fn != nil {
		fn(hc.app)
	}
	hc.app.drainExternalPosts()
	hc.app.drainPost()
	hc.win.pipeline.runFrame(false)
}

func (hc *headlessCore) Frame() {
	if hc == nil || hc.closed {
		return
	}
	hc.app.drainExternalPosts()
	hc.win.pipeline.runFrame(false)
}

func (hc *headlessCore) Resize(width, height, scale float32) {
	if hc == nil || hc.closed {
		return
	}
	rb := &hc.win.pipeline.render
	changed := false
	if width > 0 && isFinite(width) && width != rb.width {
		rb.width = width
		changed = true
	}
	if height > 0 && isFinite(height) && height != rb.height {
		rb.height = height
		changed = true
	}
	if scale > 0 && isFinite(scale) && scale != rb.scale {
		rb.scale = scale
		hc.win.pipeline.tree.scale = scale
		changed = true
	}
	if !changed {
		return
	}
	if root := hc.win.pipeline.tree.rootNode(); root != nil {
		hc.win.pipeline.tree.markDirty(root, dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
	}
	rb.visualStale = true
	hc.Frame()
}

func (hc *headlessCore) Errors() []error {
	if hc == nil || hc.win == nil || hc.win.pipeline == nil {
		return nil
	}
	tree := hc.win.pipeline.tree
	if tree.ids.dirty {
		tree.rebuildIDIndex()
	}
	n := len(tree.nodeErrors) + len(tree.ids.dupErrors)
	if n == 0 {
		return nil
	}
	out := make([]error, 0, n)
	out = append(out, tree.nodeErrors...)
	out = append(out, tree.ids.dupErrors...)
	return out
}

func (hc *headlessCore) EnableManualClock() {
	if hc != nil {
		hc.manualClock = true
	}
}

func (hc *headlessCore) Inspect(id string) (corebridge.InspectInfo, error) {
	if hc == nil || hc.closed || hc.win == nil {
		return corebridge.InspectInfo{}, errors.New("core: headless window is closed")
	}
	nid, err := hc.win.pipeline.tree.lookupByID(id)
	if err != nil {
		return corebridge.InspectInfo{}, err
	}
	return hc.win.inspectNode(nid)
}

func (hc *headlessCore) InspectPath(path string) (corebridge.InspectInfo, error) {
	if hc == nil || hc.closed || hc.win == nil {
		return corebridge.InspectInfo{}, errors.New("core: headless window is closed")
	}
	nid, err := hc.win.pipeline.tree.lookupByPath(path)
	if err != nil {
		return corebridge.InspectInfo{}, err
	}
	return hc.win.inspectNode(nid)
}

func (hc *headlessCore) Counters() corebridge.FrameCounters {
	if hc == nil || hc.win == nil || hc.win.pipeline == nil {
		return corebridge.FrameCounters{}
	}
	return hc.win.pipeline.counters
}

func (hc *headlessCore) VerifyIncremental() error {
	if hc == nil || hc.closed || hc.win == nil || hc.win.pipeline == nil {
		return nil
	}
	p := hc.win.pipeline
	if p.verifyIncremental {
		return p.lastVerifyErr
	}
	pre := p.capturePreFrameOracle()
	return p.verifyFrameAgainstOracle(pre)
}

var _ corebridge.HeadlessHandle = (*headlessCore)(nil)
