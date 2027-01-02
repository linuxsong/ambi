package core

import (
	"fmt"
	"image"
	"math"
	"slices"
	"time"

	"github.com/linuxsong/ambi/internal/paint"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

const (
	inlineTransformDepth = 8
	maxTransformDepth    = 256
	flattenTolerance     = 0.25
	ellipseKappa         = 4.0 * (math.Sqrt2 - 1.0) / 3.0
	maxSafeQuadCoord     = 1 << 20
	maxSafeCircleRadius  = 1 << 22
	maxSafeCircleCenter  = 1 << 23
	canvasMaxFontSize    = 4096
)

// CanvasElement describes a leaf custom-drawing element produced by Canvas.
type CanvasElement struct {
	paintFn   func(*Painter)
	style     styleChain
	paint     *PaintBindings
	ref       *Ref
	id        string
	scopeID   string
	key       string
	globalKey GlobalKey
	interact  *divInteract
	hasKey    bool
	private   bool
	disabled  bool
	focusable bool
}

func (*CanvasElement) isElement() {}

func (c *CanvasElement) isNilElem() bool { return c == nil }

// Canvas constructs a leaf custom-drawing element painted by paintFn during Phase 4a.
func Canvas(paintFn func(p *Painter)) *CanvasElement {
	return &CanvasElement{paintFn: paintFn}
}

// Style appends immutable styles left-to-right onto c, skipping zero styles.
func (c *CanvasElement) Style(styles ...Style) *CanvasElement {
	if c == nil {
		return nil
	}
	for _, s := range styles {
		c.style.appendStyle(s)
	}
	return c
}

// Paint attaches dynamic paint-only bindings; an empty PaintBindings clears them.
func (c *CanvasElement) Paint(b PaintBindings) *CanvasElement {
	if c == nil {
		return nil
	}
	if b.isEmpty() {
		c.paint = nil
		return c
	}
	cp := b
	c.paint = &cp
	return c
}

// ID sets the explicit external node ID of this canvas element.
func (c *CanvasElement) ID(id string) *CanvasElement {
	if c == nil {
		return nil
	}
	c.id = id
	return c
}

// ScopeID establishes a descendant semantic path namespace on this canvas element.
func (c *CanvasElement) ScopeID(scope string) *CanvasElement {
	if c == nil {
		return nil
	}
	c.scopeID = scope
	return c
}

// Key sets the explicit reconciliation key (allowing '/') of this canvas element.
func (c *CanvasElement) Key(key string) *CanvasElement {
	if c == nil {
		return nil
	}
	c.key = key
	c.hasKey = true
	return c
}

// GlobalKey sets the cross-parent migration key of this canvas element.
func (c *CanvasElement) GlobalKey(key GlobalKey) *CanvasElement {
	if c == nil {
		return nil
	}
	c.globalKey = key
	return c
}

// Ref binds r to the reconciled NodeID of this canvas element.
func (c *CanvasElement) Ref(r *Ref) *CanvasElement {
	if c == nil {
		return nil
	}
	c.ref = r
	return c
}

// Private marks this canvas element as privacy-sensitive.
func (c *CanvasElement) Private() *CanvasElement {
	if c == nil {
		return nil
	}
	c.private = true
	return c
}

// Disabled sets whether this canvas element is explicitly disabled.
func (c *CanvasElement) Disabled(disabled bool) *CanvasElement {
	if c == nil {
		return nil
	}
	c.disabled = disabled
	return c
}

// Focusable sets whether this canvas element opts into keyboard focus.
func (c *CanvasElement) Focusable(v bool) *CanvasElement {
	if c == nil {
		return nil
	}
	c.focusable = v
	return c
}

func (c *CanvasElement) ensureInteract() *divInteract {
	if c.interact == nil {
		c.interact = &divInteract{}
	}
	return c.interact
}

func (c *CanvasElement) pruneInteract() {
	if c.interact.isEmpty() {
		c.interact = nil
	}
}

// OnClick sets the primary click callback for this canvas element; passing nil clears it.
func (c *CanvasElement) OnClick(fn func(cx *Cx)) *CanvasElement {
	if c == nil {
		return nil
	}
	if fn == nil && c.interact == nil {
		return c
	}
	c.ensureInteract().onClick = fn
	if fn == nil {
		c.pruneInteract()
	}
	return c
}

// OnDoubleClick sets the primary double-click callback for this canvas element; passing nil clears it.
func (c *CanvasElement) OnDoubleClick(fn func(cx *Cx)) *CanvasElement {
	if c == nil {
		return nil
	}
	if fn == nil && c.interact == nil {
		return c
	}
	c.ensureInteract().onDoubleClick = fn
	if fn == nil {
		c.pruneInteract()
	}
	return c
}

// OnPointer sets the pointer event callback for this canvas element; passing nil clears it.
func (c *CanvasElement) OnPointer(fn PointerHandler) *CanvasElement {
	if c == nil {
		return nil
	}
	if fn == nil && c.interact == nil {
		return c
	}
	c.ensureInteract().onPointer = fn
	if fn == nil {
		c.pruneInteract()
	}
	return c
}

// OnDrag sets the semantic drag callback for this canvas element; passing nil clears it.
func (c *CanvasElement) OnDrag(fn DragHandler) *CanvasElement {
	if c == nil {
		return nil
	}
	if fn == nil && c.interact == nil {
		return c
	}
	c.ensureInteract().onDrag = fn
	if fn == nil {
		c.pruneInteract()
	}
	return c
}

// OnContextMenu sets the context-menu callback for this canvas element; passing nil clears it.
func (c *CanvasElement) OnContextMenu(fn ContextMenuHandler) *CanvasElement {
	if c == nil {
		return nil
	}
	if fn == nil && c.interact == nil {
		return c
	}
	c.ensureInteract().onContextMenu = fn
	if fn == nil {
		c.pruneInteract()
	}
	return c
}

// OnKeyDown sets the key-down callback for this canvas element; passing nil clears it.
func (c *CanvasElement) OnKeyDown(fn KeyHandler) *CanvasElement {
	if c == nil {
		return nil
	}
	if fn == nil && c.interact == nil {
		return c
	}
	c.ensureInteract().onKeyDown = fn
	if fn == nil {
		c.pruneInteract()
	}
	return c
}

// Action attaches a single trigger ActionCall to this canvas element; passing nil or
// an unnamed ActionCall clears it.
func (c *CanvasElement) Action(call ActionCall) *CanvasElement {
	if c == nil {
		return nil
	}
	if isEmptyActionCall(call) {
		if c.interact != nil {
			c.interact.actionCall = nil
			c.pruneInteract()
		}
		return c
	}
	c.ensureInteract().actionCall = call
	return c
}

// On appends a valid action handler to this canvas element in declaration order.
func (c *CanvasElement) On(h ActionHandler) *CanvasElement {
	if c == nil || !h.valid() {
		return c
	}
	di := c.ensureInteract()
	di.actionHandlers = append(di.actionHandlers, h)
	return c
}

// Path is a mutable vector path consumed by Painter.FillPath, FillPathEvenOdd, and StrokePath.
type Path struct {
	p paint.Path
}

// NewPath returns an empty Path.
func NewPath() *Path { return &Path{} }

// MoveTo starts a new subpath at (x, y).
func (p *Path) MoveTo(x, y float32) *Path {
	p.p.MoveTo(x, y)
	return p
}

// LineTo adds a straight segment to (x, y).
func (p *Path) LineTo(x, y float32) *Path {
	p.p.LineTo(x, y)
	return p
}

// QuadTo adds a quadratic Bézier segment with control point (cx, cy).
func (p *Path) QuadTo(cx, cy, x, y float32) *Path {
	p.p.QuadTo(cx, cy, x, y)
	return p
}

// CubicTo adds a cubic Bézier segment with control points (c1x, c1y) and (c2x, c2y).
func (p *Path) CubicTo(c1x, c1y, c2x, c2y, x, y float32) *Path {
	p.p.CubicTo(c1x, c1y, c2x, c2y, x, y)
	return p
}

// Arc adds a circular arc around (cx, cy) with radius r from startAngle to endAngle (radians).
func (p *Path) Arc(cx, cy, r, startAngle, endAngle float32) *Path {
	p.p.Arc(cx, cy, r, startAngle, endAngle)
	return p
}

// Close closes the current subpath with a straight segment to its start.
func (p *Path) Close() *Path {
	p.p.Close()
	return p
}

// LineCap selects the endpoint shape for stroked open paths and dashes.
type LineCap uint8

const (
	// CapButt terminates strokes flush at the endpoint (default).
	CapButt LineCap = iota
	// CapRound adds a semicircle around each endpoint.
	CapRound
	// CapSquare extends half the stroke width past each endpoint.
	CapSquare
)

// LineJoin selects the corner shape where two stroked segments meet.
type LineJoin uint8

const (
	// JoinMiter extends outer edges to a point up to the miter limit (default).
	JoinMiter LineJoin = iota
	// JoinRound connects outer edges with a circular arc.
	JoinRound
	// JoinBevel cuts the corner straight across.
	JoinBevel
)

// Stroke configures stroke geometry for Painter.Stroke* calls.
type Stroke struct {
	// Width in logical pixels; 0 normalizes to 1, negative or non-finite skips drawing.
	Width float32
	Cap   LineCap
	Join  LineJoin
	Dash  []float32
}

// Brush is a fill or stroke paint source for Painter (Color or Gradient).
type Brush interface {
	brush()
}

func (Color) brush()    {}
func (Gradient) brush() {}

// GradientStop defines a color at Offset in [0, 1] along a Gradient.
type GradientStop struct {
	Offset float32
	Color  Color
}

// Stop returns a GradientStop at offset with color.
func Stop(offset float32, color Color) GradientStop {
	return GradientStop{Offset: offset, Color: color}
}

// Gradient is a linear or radial brush for Painter.Fill* and Painter.Stroke*.
type Gradient struct {
	x0, y0, x1, y1 float32
	cx, cy, radius float32
	radial         bool
	stops          []GradientStop
}

// LinearGradient constructs a linear gradient from (x0, y0) to (x1, y1) in element coordinates.
func LinearGradient(x0, y0, x1, y1 float32, stops ...GradientStop) Gradient {
	return Gradient{x0: x0, y0: y0, x1: x1, y1: y1, stops: stops}
}

// RadialGradient constructs a radial gradient centered at (cx, cy) with radius in element coordinates.
func RadialGradient(cx, cy, radius float32, stops ...GradientStop) Gradient {
	return Gradient{cx: cx, cy: cy, radius: radius, radial: true, stops: stops}
}

// ImageFilter selects texel filtering when Painter.DrawImage or
// Painter.DrawImageBuffer samples pixels.
type ImageFilter uint8

const (
	// FilterLinear uses bilinear filtering clamped to Source (default).
	FilterLinear ImageFilter = iota
	// FilterNearest uses nearest-neighbor sampling.
	FilterNearest
)

// DrawImageOptions configures Painter.DrawImage and Painter.DrawImageBuffer.
type DrawImageOptions struct {
	// Source selects a sub-rectangle in source image pixel coordinates; zero samples the whole image.
	Source Rect
	// Filter selects texel filtering; zero is FilterLinear.
	Filter ImageFilter
}

// TextBaseline selects which vertical reference of text Painter.DrawText places at y.
// Zero value is BaselineAlphabetic (ADR-006).
type TextBaseline uint8

const (
	// BaselineAlphabetic places the first line's baseline at y (default).
	BaselineAlphabetic TextBaseline = iota
	// BaselineTop places the top of the first line box at y.
	BaselineTop
	// BaselineMiddle places the vertical midpoint of the paragraph at y.
	BaselineMiddle
	// BaselineBottom places the bottom of the last line box at y.
	BaselineBottom
)

// TextStyle configures Painter.DrawText and Painter.MeasureText.
type TextStyle struct {
	Role     TextRole
	Size     float32
	Color    Color
	Bold     bool
	Mono     bool
	Family   FontFamily
	Align    Align
	Baseline TextBaseline
}

type affine2D struct {
	a, b, c, d, tx, ty float64
	invalid            bool
}

type canvasTextStyle struct {
	fontSize  float32
	weight    Weight
	color     ResolvedColor
	lang      langID
	family    familyID
	layoutDir LayoutDirection
}

func canvasTextStyleEqual(a, b canvasTextStyle) bool {
	return float32Equal(a.fontSize, b.fontSize) &&
		a.weight == b.weight &&
		resolvedColorEqual(a.color, b.color) &&
		a.lang == b.lang &&
		a.family == b.family &&
		a.layoutDir == b.layoutDir
}

func resolvedColorEqual(a, b ResolvedColor) bool {
	return float32Equal(a.R, b.R) && float32Equal(a.G, b.G) && float32Equal(a.B, b.B) && float32Equal(a.A, b.A)
}

func rectEqualF32(a, b Rect) bool {
	return float32Equal(a.X, b.X) && float32Equal(a.Y, b.Y) && float32Equal(a.Width, b.Width) && float32Equal(a.Height, b.Height)
}

type canvasPaintInputSig struct {
	bounds    Rect
	clip      scene.Rect
	xf        scene.Transform
	textStyle canvasTextStyle
	scale     float32
	theme     Theme
	hasTheme  bool
}

func (a canvasPaintInputSig) equals(b canvasPaintInputSig) bool {
	return rectEqualF32(a.bounds, b.bounds) &&
		sceneRectEqual(a.clip, b.clip) &&
		sceneTransformEqual(a.xf, b.xf) &&
		canvasTextStyleEqual(a.textStyle, b.textStyle) &&
		float32Equal(a.scale, b.scale) &&
		a.hasTheme == b.hasTheme &&
		(!a.hasTheme || a.theme == b.theme)
}

type canvasRecordedOpKind uint8

const (
	canvasOpQuad canvasRecordedOpKind = iota + 1
	canvasOpImage
	canvasOpMask
	canvasOpGradMask
	canvasOpGlyphs
	canvasOpPushClip
	canvasOpPopClip
	canvasOpPushLayer
	canvasOpPopLayer
	canvasOpSetTransform
)

type canvasRecordedOp struct {
	kind       canvasRecordedOpKind
	quad       scene.Quad
	img        scene.Image
	mask       scene.Mask
	gradMask   scene.GradMask
	glyphStart int
	glyphLen   int
	clipRect   scene.Rect
	layer      scene.Layer
	transform  scene.Transform
}

type recordedImageVer struct {
	buf *ImageBuffer
	key uint64
	ver uint64
}

type canvasSceneRecording struct {
	inputSig    canvasPaintInputSig
	ops         []canvasRecordedOp
	glyphs      []scene.Glyph
	deps        []depRecord
	images      []recordedImageVer
	now         time.Time
	delayWakeAt time.Time
	motionMode  platform.MotionMode
	motionEpoch motionEpochState
	stillMoving bool
	panicVal    any
}

type oracleCanvasQueue struct {
	items []*canvasSceneRecording
	pos   int
}

type pendingCanvasRec struct {
	path string
	rec  *canvasSceneRecording
}

type pendingCheckPanic struct {
	nodeID NodeID
	err    error
}

type oracleCanvasRecordingDisabledError struct {
	path string
}

func (e oracleCanvasRecordingDisabledError) Error() string {
	return fmt.Sprintf("core: VerifyIncremental requires WithVerifyIncremental(true) when visible Canvas %q is present", e.path)
}

type canvasCold struct {
	paintFn      func(*Painter)
	sub          *nodeSubscriber
	painter      Painter
	textStyle    canvasTextStyle
	hasTextStyle bool
}

// Painter draws on a Canvas element during Phase 4a. Coordinates are logical
// pixels with the origin at the element's top-left border-box corner.
// Painter implements ReadContext and FrameClock only while its paint callback is active.
type Painter struct {
	pipe           *framePipeline
	sc             *scene.Scene
	win            *Window
	tree           *treeStore
	app            *App
	node           *RenderNode
	readTarget     *readRecorder
	theme          *Theme
	rec            *canvasSceneRecording
	now            time.Time
	motionModeVal  platform.MotionMode
	motionEpochVal motionEpochState
	opacity        float32
	scale          float32
	origX          float64
	origY          float64
	ctm            affine2D
	stackInline    [inlineTransformDepth]affine2D
	stackOverflow  []affine2D
	stackLen       int
	clipPolys      [][]paint.Pt
}

var (
	_ Element      = (*CanvasElement)(nil)
	_ nilCheckable = (*CanvasElement)(nil)
	_ ReadContext  = (*Painter)(nil)
	_ FrameClock   = (*Painter)(nil)
)

func (p *Painter) live() bool {
	return p != nil && p.pipe != nil && p.sc != nil && p.node != nil
}

func (p *Painter) ready() bool {
	return p.live() && !p.ctm.invalid
}

func (p *Painter) recordRead(dep depNode) {
	if !p.live() || p.readTarget == nil || p.app.isVerifyReadOnly() {
		return
	}
	p.readTarget.record(dep)
}

func (p *Painter) hasAnimationClock() bool {
	if !p.live() {
		return false
	}
	return p.pipe.hasAnimationClock()
}

func (p *Painter) frameTime() time.Time {
	if !p.live() {
		return time.Time{}
	}
	if p.rec != nil && p.canRecordAnimClock() {
		p.rec.now = p.now
	}
	return p.now
}

func (p *Painter) canRecordAnimClock() bool {
	return p != nil && p.live() && p.readTarget != nil && p.app != nil && !p.app.isVerifyReadOnly()
}

func (p *Painter) stillMoving() {
	if !p.canRecordAnimClock() {
		return
	}
	p.readTarget.stillMoving = true
	if p.rec != nil {
		p.rec.now = p.now
	}
}

func (p *Painter) wakeAt(at time.Time) {
	if !p.canRecordAnimClock() || at.IsZero() {
		return
	}
	p.readTarget.recordWakeAt(at)
	if p.rec != nil {
		p.rec.delayWakeAt = minNonZeroTime(p.rec.delayWakeAt, at)
	}
}

func (p *Painter) motionMode() platform.MotionMode {
	if !p.live() {
		return platform.MotionFull
	}
	return p.motionModeVal
}

func (p *Painter) motionEpoch() motionEpochState {
	if !p.live() {
		return motionEpochState{}
	}
	return p.motionEpochVal
}

// Size returns the element's logical border-box size, or Size{} when p is not
// live or its current transform is invalid.
func (p *Painter) Size() Size {
	if !p.ready() {
		return Size{}
	}
	return Size{Width: p.node.bounds.Width, Height: p.node.bounds.Height}
}

// Bounds returns the element's local-origin logical border box (0, 0, w, h),
// or Rect{} when p is not live or its current transform is invalid.
func (p *Painter) Bounds() Rect {
	if !p.ready() {
		return Rect{}
	}
	return Rect{Width: p.node.bounds.Width, Height: p.node.bounds.Height}
}

// TextColor returns the canvas element's resolved inherited text color,
// or the zero ResolvedColor when p is not live or its current transform is invalid.
func (p *Painter) TextColor() ResolvedColor {
	if !p.ready() {
		return ResolvedColor{}
	}
	return p.canvasInheritedTextStyle().color
}

// LayoutDirection returns the canvas element's resolved inherited layout direction,
// or LayoutDirectionLeftToRight when p is not live or its current transform is invalid.
func (p *Painter) LayoutDirection() LayoutDirection {
	if !p.ready() {
		return LayoutDirectionLeftToRight
	}
	return p.canvasInheritedTextStyle().layoutDir
}

// PixelScale returns the rotation-invariant physical pixel scale factors along
// the current transform's local X and Y axes, or (0, 0) when not live, invalid,
// or non-positive/non-finite.
func (p *Painter) PixelScale() (sx, sy float32) {
	if !p.ready() || !(p.scale > 0) || !isFinite(p.scale) {
		return 0, 0
	}
	m := p.ctm
	s := float64(p.scale)
	px := math.Hypot(m.a, m.c) * s
	py := math.Hypot(m.b, m.d) * s
	if !finite64(px, py) || !(px > 0 && py > 0) {
		return 0, 0
	}
	fx, fy := float32(px), float32(py)
	if !allFinite32(fx, fy) || !(fx > 0 && fy > 0) {
		return 0, 0
	}
	return fx, fy
}

// Save pushes the current 2D transform onto the transform stack.
func (p *Painter) Save() {
	if !p.live() {
		return
	}
	if p.stackLen < len(p.stackInline) {
		p.stackInline[p.stackLen] = p.ctm
		p.stackLen++
		return
	}
	if p.stackLen >= maxTransformDepth {
		if p.stackLen < math.MaxInt {
			p.stackLen++
		}
		return
	}
	p.stackOverflow = append(p.stackOverflow, p.ctm)
	p.stackLen++
}

// Restore pops the most recently saved 2D transform. Calling Restore on an
// empty stack is a safe no-op.
func (p *Painter) Restore() {
	if !p.live() || p.stackLen == 0 {
		return
	}
	p.stackLen--
	if p.stackLen < len(p.stackInline) {
		p.ctm = p.stackInline[p.stackLen]
		return
	}
	if p.stackLen >= maxTransformDepth {
		return
	}
	idx := p.stackLen - len(p.stackInline)
	p.ctm = p.stackOverflow[idx]
	p.stackOverflow = p.stackOverflow[:idx]
}

func (p *Painter) mulAffine(a2, b2, c2, d2, tx2, ty2 float64) {
	m := &p.ctm
	if m.invalid {
		return
	}
	na := m.a*a2 + m.b*c2
	nb := m.a*b2 + m.b*d2
	nc := m.c*a2 + m.d*c2
	nd := m.c*b2 + m.d*d2
	ntx := m.a*tx2 + m.b*ty2 + m.tx
	nty := m.c*tx2 + m.d*ty2 + m.ty
	if !finite64(na, nb, nc, nd, ntx, nty) {
		m.invalid = true
		return
	}
	m.a, m.b, m.c, m.d, m.tx, m.ty = na, nb, nc, nd, ntx, nty
}

// Translate moves the local origin by (dx, dy). Non-finite arguments mark the
// current transform invalid until Restore.
func (p *Painter) Translate(dx, dy float32) {
	if !p.live() {
		return
	}
	if !allFinite32(dx, dy) {
		p.ctm.invalid = true
		return
	}
	p.mulAffine(1, 0, 0, 1, float64(dx), float64(dy))
}

// Scale scales subsequent drawing by (sx, sy) about the current origin.
// Non-finite arguments mark the current transform invalid until Restore.
func (p *Painter) Scale(sx, sy float32) {
	if !p.live() {
		return
	}
	if !allFinite32(sx, sy) {
		p.ctm.invalid = true
		return
	}
	p.mulAffine(float64(sx), 0, 0, float64(sy), 0, 0)
}

// Rotate rotates subsequent drawing clockwise (y down) by radians about the
// current origin. Non-finite arguments mark the current transform invalid until Restore.
func (p *Painter) Rotate(radians float32) {
	if !p.live() {
		return
	}
	if !allFinite32(radians) {
		p.ctm.invalid = true
		return
	}
	sn, cs := math.Sincos(float64(radians))
	p.mulAffine(cs, -sn, sn, cs, 0, 0)
}

func (p *Painter) ctmUniformScale() (scale, tx, ty float64, ok bool) {
	m := p.ctm
	if !m.invalid && m.b == 0 && m.c == 0 && m.a == m.d && m.a > 0 {
		return m.a, m.tx, m.ty, true
	}
	return 0, 0, 0, false
}

func (p *Painter) canUseQuad() bool {
	if len(p.clipPolys) > 0 {
		return false
	}
	_, _, _, ok := p.ctmUniformScale()
	return ok
}

func (p *Painter) physRect(x, y, w, h float32) scene.Rect {
	s := float64(p.scale)
	return scene.Rect{
		X: float32(p.origX + float64(x)*s),
		Y: float32(p.origY + float64(y)*s),
		W: float32(float64(w) * s),
		H: float32(float64(h) * s),
	}
}

func (p *Painter) resolveSceneColor(c Color, opacity float32) scene.Color {
	rc := c.Resolve(p.theme)
	return scene.Color{R: rc.R, G: rc.G, B: rc.B, A: rc.A * opacity}
}

func (p *Painter) emitQuad(q scene.Quad) {
	if p.rec != nil {
		p.rec.ops = append(p.rec.ops, canvasRecordedOp{kind: canvasOpQuad, quad: q})
	}
	p.sc.AddQuad(q)
}

func (p *Painter) emitImage(img scene.Image) {
	if p.rec != nil {
		p.rec.ops = append(p.rec.ops, canvasRecordedOp{kind: canvasOpImage, img: img})
	}
	p.sc.AddImage(img)
}

func (p *Painter) emitMask(m scene.Mask) {
	if p.rec != nil {
		p.rec.ops = append(p.rec.ops, canvasRecordedOp{kind: canvasOpMask, mask: m})
	}
	p.sc.AddMask(m)
}

func (p *Painter) emitGradMask(gm scene.GradMask) {
	if p.rec != nil {
		p.rec.ops = append(p.rec.ops, canvasRecordedOp{kind: canvasOpGradMask, gradMask: gm})
	}
	p.sc.AddGradMask(gm)
}

// emitGlyphs copies gs into the recording's independent glyph buffer before
// calling sc.AddGlyphs so GlyphBufferN reuse or local transforms never alias.
func (p *Painter) emitGlyphs(gs []scene.Glyph) {
	if len(gs) == 0 {
		return
	}
	if p.rec != nil {
		start := len(p.rec.glyphs)
		p.rec.glyphs = append(p.rec.glyphs, gs...)
		p.rec.ops = append(p.rec.ops, canvasRecordedOp{
			kind:       canvasOpGlyphs,
			glyphStart: start,
			glyphLen:   len(gs),
		})
	}
	p.sc.AddGlyphs(gs)
}

func (p *Painter) pushCanvasClip(r scene.Rect) {
	if p.rec != nil {
		p.rec.ops = append(p.rec.ops, canvasRecordedOp{kind: canvasOpPushClip, clipRect: r})
	}
	p.sc.PushClip(r)
}

func (p *Painter) popCanvasClip() {
	if p.rec != nil {
		p.rec.ops = append(p.rec.ops, canvasRecordedOp{kind: canvasOpPopClip})
	}
	p.sc.PopClip()
}

func (p *Painter) pushCanvasLayer(l scene.Layer) {
	if p.rec != nil {
		p.rec.ops = append(p.rec.ops, canvasRecordedOp{kind: canvasOpPushLayer, layer: l})
	}
	p.sc.PushLayer(l)
}

func (p *Painter) popCanvasLayer() {
	if p.rec != nil {
		p.rec.ops = append(p.rec.ops, canvasRecordedOp{kind: canvasOpPopLayer})
	}
	p.sc.PopLayer()
}

func (p *Painter) setCanvasTransform(xf scene.Transform) {
	if p.rec != nil {
		p.rec.ops = append(p.rec.ops, canvasRecordedOp{kind: canvasOpSetTransform, transform: xf})
	}
	p.sc.SetTransform(xf)
}

func (p *Painter) reportError(err error) {
	if err == nil {
		return
	}
	if p.win != nil {
		p.win.reportWindowError(err)
		return
	}
	if p.tree != nil && p.tree.app != nil {
		p.tree.app.recordAppError(err)
	}
}

func (p *framePipeline) ensurePathCache() *pathCache {
	if p.paths == nil {
		p.paths = newPathCache()
		if !p.verifyOnly && p.canvasPaintTxActive {
			p.paths.beginFrame()
		}
	}
	return p.paths
}

func (p *Painter) ensurePathCache() *pathCache {
	return p.pipe.ensurePathCache()
}

func finite64(vs ...float64) bool {
	for _, v := range vs {
		if v != v || math.IsInf(v, 0) {
			return false
		}
	}
	return true
}

func allFinite32(vs ...float32) bool {
	for _, v := range vs {
		if v != v || math.IsInf(float64(v), 0) {
			return false
		}
	}
	return true
}

func effectiveStrokeWidth(w float32) (float32, bool) {
	if !allFinite32(w) || w < 0 {
		return 0, false
	}
	if w == 0 {
		return 1, true
	}
	return w, true
}

func rectPath(w, h float32) *Path {
	return NewPath().MoveTo(0, 0).LineTo(w, 0).LineTo(w, h).LineTo(0, h).Close()
}

func clampCornerRadius(w, h, r float32, scale float64) (float32, float64) {
	r64 := min(float64(r), float64(w)*0.5, float64(h)*0.5)
	if !(r64 > 0 && r64*scale > 1e-6) {
		return 0, 0
	}
	return float32(r64), r64
}

func roundedRectPath(w, h, rr float32) *Path {
	r64 := min(float64(rr), float64(w)*0.5, float64(h)*0.5)
	if !(r64 > 0) {
		return rectPath(w, h)
	}
	k := r64 * ellipseKappa
	cx1, cy1 := max(r64, float64(w)-r64), max(r64, float64(h)-r64)
	l0, lx1, ly1 := float32(r64), float32(cx1), float32(cy1)
	k0, kx1, ky1 := float32(r64-k), float32(cx1+k), float32(cy1+k)
	tl := l0 > 0 && k0 > 0 && k0 < l0
	rxOK := lx1 < w && kx1 > lx1 && kx1 < w
	byOK := ly1 < h && ky1 > ly1 && ky1 < h
	tr, br, bl := tl && rxOK, rxOK && byOK, tl && byOK
	if !tl && !br {
		return rectPath(w, h)
	}
	sx := float32(0)
	if tl {
		sx = l0
	}
	px, py := sx, float32(0)
	p := NewPath().MoveTo(sx, 0)
	corner := func(ok bool, ax, ay, c1x, c1y, c2x, c2y, bx, by, vx, vy float32, last bool) {
		ix, iy := vx, vy
		if ok {
			ix, iy = ax, ay
		}
		if (ix != px || iy != py) && (!last || ok) {
			p.LineTo(ix, iy)
		}
		if ok {
			p.CubicTo(c1x, c1y, c2x, c2y, bx, by)
			px, py = bx, by
		} else {
			px, py = vx, vy
		}
	}
	corner(tr, lx1, 0, kx1, 0, w, k0, w, l0, w, 0, false)
	corner(br, w, ly1, w, ky1, kx1, h, lx1, h, w, h, false)
	corner(bl, l0, h, k0, h, 0, ky1, 0, ly1, 0, h, false)
	corner(tl, 0, l0, 0, k0, k0, 0, l0, 0, 0, 0, true)
	return p.Close()
}

func circlePath(r float32) *Path {
	return NewPath().Arc(0, 0, r, 0, 2*math.Pi).Close()
}

func ellipsePath(rx, ry float32) *Path {
	kx := float32(float64(rx) * ellipseKappa)
	ky := float32(float64(ry) * ellipseKappa)
	return NewPath().
		MoveTo(rx, 0).
		CubicTo(rx, ky, kx, ry, 0, ry).
		CubicTo(-kx, ry, -rx, ky, -rx, 0).
		CubicTo(-rx, -ky, -kx, -ry, 0, -ry).
		CubicTo(kx, -ry, rx, -ky, rx, 0).
		Close()
}

func ovalPath(rx, ry float32) *Path {
	if rx == ry {
		return circlePath(rx)
	}
	return ellipsePath(rx, ry)
}

func (p *Painter) addQuad(ox, oy, ow, oh, padX, padY, orad, bw float64, fill, border scene.Color) bool {
	cs, tx, ty, ok := p.ctmUniformScale()
	if !ok || !finite64(ox, oy, ow, oh, padX, padY, orad, bw) || !(ow > 0 && oh > 0) || padX < 0 || padY < 0 || bw < 0 {
		return false
	}
	ax, ay := ox*cs+tx, oy*cs+ty
	cxLog, cyLog := ax+(ow*0.5-padX)*cs, ay+(oh*0.5-padY)*cs
	ox, oy = ax-padX*cs, ay-padY*cs
	ow, oh, orad, bw = ow*cs, oh*cs, orad*cs, bw*cs
	if !finite64(ox, oy, ow, oh, cxLog, cyLog, orad, bw) || !(ow > 0 && oh > 0) {
		return false
	}
	orad = max(0, min(orad, ow/2, oh/2))
	fx, fy, fw, fh, fr, fbw := float32(ox), float32(oy), float32(ow), float32(oh), float32(orad), float32(bw)
	if !allFinite32(fx, fy, fw, fh, fr, fbw) || !(fw > 0 && fh > 0) {
		return false
	}
	bounds := p.physRect(fx, fy, fw, fh)
	rad, physBW := max(0, min(fr, fw/2, fh/2))*p.scale, fbw*p.scale
	if fw == fh && orad == ow/2 {
		rad = bounds.W * 0.5
	}
	if !allFinite32(bounds.X, bounds.Y, bounds.W, bounds.H, rad, physBW) || !(bounds.W > 0 && bounds.H > 0) || (bw > 0 && !(physBW > 0)) {
		return false
	}
	if !p.quadPrecisionSafe(bounds, rad, physBW, ox, oy, ow, oh, cxLog, cyLog, orad, bw) {
		return false
	}
	p.emitQuad(scene.Quad{
		Bounds:      bounds,
		Fill:        fill,
		BorderColor: border,
		BorderWidth: physBW,
		Radii:       scene.UniformRadii(rad),
	})
	return true
}

func (p *Painter) quadPrecisionSafe(bounds scene.Rect, rad, physBW float32, ox, oy, ow, oh, cxLog, cyLog, orad, bw float64) bool {
	s := float64(p.scale)
	ex0, ey0 := p.origX+ox*s, p.origY+oy*s
	ex1, ey1 := ex0+ow*s, ey0+oh*s
	if !finite64(ex0, ey0, ex1, ey1) || !allFinite32(bounds.X+bounds.W, bounds.Y+bounds.H) {
		return false
	}
	if bounds.W == bounds.H && rad == bounds.W*0.5 && rad > 0 {
		cxPhys, cyPhys := p.origX+cxLog*s, p.origY+cyLog*s
		oradPhys, bwPhys := orad*s, bw*s
		if !finite64(cxPhys, cyPhys, oradPhys, bwPhys) ||
			!(oradPhys-bwPhys*0.5 <= maxSafeCircleRadius && oradPhys <= maxSafeCircleCenter) ||
			math.Abs(cxPhys) > maxSafeCircleCenter || math.Abs(cyPhys) > maxSafeCircleCenter ||
			math.Abs(float64(float32(float64(bounds.X)+float64(bounds.W)*0.5))-cxPhys) >= 0.25 ||
			math.Abs(float64(float32(float64(bounds.Y)+float64(bounds.H)*0.5))-cyPhys) >= 0.25 ||
			math.Abs(float64(rad)-oradPhys) >= 0.25 ||
			(bwPhys > 0 && math.Abs(float64(physBW)-bwPhys) >= 0.25) {
			return false
		}
	} else if math.Abs(float64(bounds.X)) > maxSafeQuadCoord || math.Abs(float64(bounds.Y)) > maxSafeQuadCoord ||
		float64(bounds.W) > maxSafeQuadCoord || float64(bounds.H) > maxSafeQuadCoord ||
		math.Abs(float64(bounds.X+bounds.W)) > maxSafeQuadCoord || math.Abs(float64(bounds.Y+bounds.H)) > maxSafeQuadCoord {
		return false
	}
	if math.Abs(float64(bounds.X)-ex0) >= 0.5 || math.Abs(float64(bounds.Y)-ey0) >= 0.5 ||
		math.Abs(float64(bounds.X+bounds.W)-ex1) >= 0.5 || math.Abs(float64(bounds.Y+bounds.H)-ey1) >= 0.5 {
		return false
	}
	physClip := p.sc.CurrentClip()
	exactIntersects := !physClip.Empty() &&
		ex1 > float64(physClip.X) && ex0 < float64(physClip.X)+float64(physClip.W) &&
		ey1 > float64(physClip.Y) && ey0 < float64(physClip.Y)+float64(physClip.H)
	return exactIntersects == !bounds.Intersect(physClip).Empty()
}

// FillRect fills the rectangle (x, y, w, h) with brush.
func (p *Painter) FillRect(x, y, w, h float32, brush Brush) {
	switch b := brush.(type) {
	case Color:
		p.fillRectColor(x, y, w, h, b)
	case *Color:
		if b != nil {
			p.fillRectColor(x, y, w, h, *b)
		}
	case Gradient:
		p.fillRectGradient(x, y, w, h, b)
	case *Gradient:
		if b != nil {
			p.fillRectGradient(x, y, w, h, *b)
		}
	}
}

func (p *Painter) fillRectColor(x, y, w, h float32, c Color) {
	if !p.ready() || !allFinite32(x, y, w, h) || !(w > 0 && h > 0) {
		return
	}
	scCol := p.resolveSceneColor(c, p.opacity)
	if !(scCol.A > 0) {
		return
	}
	if p.canUseQuad() && p.addQuad(float64(x), float64(y), float64(w), float64(h), 0, 0, 0, 0, scCol, scene.Color{}) {
		return
	}
	p.fillColor(rectPath(w, h), c, paint.FillNonZero, float64(x), float64(y))
}

func (p *Painter) fillRectGradient(x, y, w, h float32, g Gradient) {
	if !p.ready() || !allFinite32(x, y, w, h) || !(w > 0 && h > 0) {
		return
	}
	p.fillGradient(rectPath(w, h), g, paint.FillNonZero, float64(x), float64(y))
}

// FillRoundedRect fills the rectangle (x, y, w, h) with corner radius r using brush.
func (p *Painter) FillRoundedRect(x, y, w, h, r float32, brush Brush) {
	switch b := brush.(type) {
	case Color:
		p.fillRoundedRectColor(x, y, w, h, r, b)
	case *Color:
		if b != nil {
			p.fillRoundedRectColor(x, y, w, h, r, *b)
		}
	case Gradient:
		p.fillRoundedRectGradient(x, y, w, h, r, b)
	case *Gradient:
		if b != nil {
			p.fillRoundedRectGradient(x, y, w, h, r, *b)
		}
	}
}

func (p *Painter) fillRoundedRectColor(x, y, w, h, r float32, c Color) {
	if !p.ready() || !allFinite32(x, y, w, h, r) || !(w > 0 && h > 0) {
		return
	}
	scCol := p.resolveSceneColor(c, p.opacity)
	if !(scCol.A > 0) {
		return
	}
	r, r64 := clampCornerRadius(w, h, r, p.transform().MaxScale())
	if p.canUseQuad() && p.addQuad(float64(x), float64(y), float64(w), float64(h), 0, 0, r64, 0, scCol, scene.Color{}) {
		return
	}
	p.fillColor(roundedRectPath(w, h, r), c, paint.FillNonZero, float64(x), float64(y))
}

func (p *Painter) fillRoundedRectGradient(x, y, w, h, r float32, g Gradient) {
	if !p.ready() || !allFinite32(x, y, w, h, r) || !(w > 0 && h > 0) {
		return
	}
	r, _ = clampCornerRadius(w, h, r, p.transform().MaxScale())
	p.fillGradient(roundedRectPath(w, h, r), g, paint.FillNonZero, float64(x), float64(y))
}

// FillCircle fills a disc of radius r centered at (cx, cy) with brush.
func (p *Painter) FillCircle(cx, cy, r float32, brush Brush) {
	switch b := brush.(type) {
	case Color:
		p.fillCircleColor(cx, cy, r, b)
	case *Color:
		if b != nil {
			p.fillCircleColor(cx, cy, r, *b)
		}
	case Gradient:
		p.fillCircleGradient(cx, cy, r, b)
	case *Gradient:
		if b != nil {
			p.fillCircleGradient(cx, cy, r, *b)
		}
	}
}

func (p *Painter) fillCircleColor(cx, cy, r float32, c Color) {
	if !p.ready() || !allFinite32(cx, cy, r) || !(r > 0) {
		return
	}
	scCol := p.resolveSceneColor(c, p.opacity)
	if !(scCol.A > 0) {
		return
	}
	if p.canUseQuad() && p.addQuad(float64(cx), float64(cy), 2*float64(r), 2*float64(r), float64(r), float64(r), float64(r), 0, scCol, scene.Color{}) {
		return
	}
	p.fillColor(circlePath(r), c, paint.FillNonZero, float64(cx), float64(cy))
}

func (p *Painter) fillCircleGradient(cx, cy, r float32, g Gradient) {
	if !p.ready() || !allFinite32(cx, cy, r) || !(r > 0) {
		return
	}
	p.fillGradient(circlePath(r), g, paint.FillNonZero, float64(cx), float64(cy))
}

// FillEllipse fills an ellipse centered at (cx, cy) with radii (rx, ry) using brush.
func (p *Painter) FillEllipse(cx, cy, rx, ry float32, brush Brush) {
	switch b := brush.(type) {
	case Color:
		p.fillEllipseColor(cx, cy, rx, ry, b)
	case *Color:
		if b != nil {
			p.fillEllipseColor(cx, cy, rx, ry, *b)
		}
	case Gradient:
		p.fillEllipseGradient(cx, cy, rx, ry, b)
	case *Gradient:
		if b != nil {
			p.fillEllipseGradient(cx, cy, rx, ry, *b)
		}
	}
}

func (p *Painter) canDrawEllipse(cx, cy, rx, ry float32) bool {
	return p.ready() && allFinite32(cx, cy, rx, ry) && rx > 0 && ry > 0
}

func (p *Painter) fillEllipseColor(cx, cy, rx, ry float32, c Color) {
	if !p.canDrawEllipse(cx, cy, rx, ry) {
		return
	}
	if rx == ry {
		p.fillCircleColor(cx, cy, rx, c)
		return
	}
	p.fillColor(ellipsePath(rx, ry), c, paint.FillNonZero, float64(cx), float64(cy))
}

func (p *Painter) fillEllipseGradient(cx, cy, rx, ry float32, g Gradient) {
	if !p.canDrawEllipse(cx, cy, rx, ry) {
		return
	}
	if rx == ry {
		p.fillCircleGradient(cx, cy, rx, g)
		return
	}
	p.fillGradient(ellipsePath(rx, ry), g, paint.FillNonZero, float64(cx), float64(cy))
}

// FillPath fills path with brush using the nonzero winding rule.
func (p *Painter) FillPath(path *Path, brush Brush) {
	switch b := brush.(type) {
	case Color:
		p.fillColor(path, b, paint.FillNonZero, 0, 0)
	case *Color:
		if b != nil {
			p.fillColor(path, *b, paint.FillNonZero, 0, 0)
		}
	case Gradient:
		p.fillGradient(path, b, paint.FillNonZero, 0, 0)
	case *Gradient:
		if b != nil {
			p.fillGradient(path, *b, paint.FillNonZero, 0, 0)
		}
	}
}

// FillPathEvenOdd fills path with brush using the even-odd winding rule.
func (p *Painter) FillPathEvenOdd(path *Path, brush Brush) {
	switch b := brush.(type) {
	case Color:
		p.fillColor(path, b, paint.FillEvenOdd, 0, 0)
	case *Color:
		if b != nil {
			p.fillColor(path, *b, paint.FillEvenOdd, 0, 0)
		}
	case Gradient:
		p.fillGradient(path, b, paint.FillEvenOdd, 0, 0)
	case *Gradient:
		if b != nil {
			p.fillGradient(path, *b, paint.FillEvenOdd, 0, 0)
		}
	}
}

func (p *Painter) addStrokeQuadBox(ox, oy, anchorPad, rw, rh, r64 float64, s Stroke, w float32, col scene.Color) bool {
	if len(s.Dash) != 0 || len(p.clipPolys) != 0 {
		return false
	}
	cs, _, _, ok := p.ctmUniformScale()
	if !ok {
		return false
	}
	fw := float64(w)
	physScale := cs * float64(p.scale)
	inner := (min(rw, rh) - fw) * physScale
	if inner > 0 && inner < 1 {
		return false
	}
	hw := fw * 0.5
	orad := r64 + hw
	if r64 == 0 && s.Join != JoinRound {
		orad = 0
	}
	pad := anchorPad + hw
	if inner <= 0 {
		return p.addQuad(ox, oy, rw+fw, rh+fw, pad, pad, orad, 0, col, scene.Color{})
	}
	return p.addQuad(ox, oy, rw+fw, rh+fw, pad, pad, orad, fw, scene.Color{}, col)
}

func (p *Painter) collapsedClosedOvalOuterRadius(rx, ry, w float32, s Stroke, t paint.Transform) (float32, bool) {
	dashSum := 0.0
	for _, d := range s.Dash {
		v := float64(d)
		if !(v >= 0) || math.IsInf(v, 0) {
			dashSum = 0
			break
		}
		dashSum += v
	}
	maxR := max(float64(rx), float64(ry))
	if dashSum > 0 || !t.Finite() || !(float64(w) >= 2*maxR) {
		return 0, false
	}
	diam := 2 * maxR * t.MaxScale()
	outerR := float32(maxR + float64(w)*0.5)
	if !(diam <= 1e-6) || !allFinite32(outerR) || !(outerR > 0) {
		return 0, false
	}
	return outerR, true
}

// StrokeRect strokes the outline of rectangle (x, y, w, h) centered on its edges.
func (p *Painter) StrokeRect(x, y, w, h float32, stroke Stroke, brush Brush) {
	switch b := brush.(type) {
	case Color:
		p.strokeRectColor(x, y, w, h, stroke, b)
	case *Color:
		if b != nil {
			p.strokeRectColor(x, y, w, h, stroke, *b)
		}
	case Gradient:
		p.strokeRectGradient(x, y, w, h, stroke, b)
	case *Gradient:
		if b != nil {
			p.strokeRectGradient(x, y, w, h, stroke, *b)
		}
	}
}

func (p *Painter) strokeRectColor(x, y, rw, rh float32, s Stroke, c Color) {
	if !p.ready() || !allFinite32(x, y, rw, rh) || !(rw > 0 && rh > 0) {
		return
	}
	scCol := p.resolveSceneColor(c, p.opacity)
	if !(scCol.A > 0) {
		return
	}
	w, ok := effectiveStrokeWidth(s.Width)
	if !ok {
		return
	}
	if (s.Join == JoinMiter || s.Join == JoinRound) && p.addStrokeQuadBox(float64(x), float64(y), 0, float64(rw), float64(rh), 0, s, w, scCol) {
		return
	}
	p.strokePathColor(rectPath(rw, rh), s, c, float64(x), float64(y))
}

func (p *Painter) strokeRectGradient(x, y, rw, rh float32, s Stroke, g Gradient) {
	if !p.ready() || !allFinite32(x, y, rw, rh) || !(rw > 0 && rh > 0) {
		return
	}
	if _, ok := effectiveStrokeWidth(s.Width); !ok {
		return
	}
	p.strokePathGradient(rectPath(rw, rh), s, g, float64(x), float64(y))
}

// StrokeRoundedRect strokes the outline of rounded rectangle (x, y, w, h, r) centered on its edges.
func (p *Painter) StrokeRoundedRect(x, y, w, h, r float32, stroke Stroke, brush Brush) {
	switch b := brush.(type) {
	case Color:
		p.strokeRoundedRectColor(x, y, w, h, r, stroke, b)
	case *Color:
		if b != nil {
			p.strokeRoundedRectColor(x, y, w, h, r, stroke, *b)
		}
	case Gradient:
		p.strokeRoundedRectGradient(x, y, w, h, r, stroke, b)
	case *Gradient:
		if b != nil {
			p.strokeRoundedRectGradient(x, y, w, h, r, stroke, *b)
		}
	}
}

func (p *Painter) strokeRoundedRectColor(x, y, rw, rh, r float32, s Stroke, c Color) {
	if !p.ready() || !allFinite32(x, y, rw, rh, r) || !(rw > 0 && rh > 0) {
		return
	}
	scCol := p.resolveSceneColor(c, p.opacity)
	if !(scCol.A > 0) {
		return
	}
	r, r64 := clampCornerRadius(rw, rh, r, p.transform().MaxScale())
	if !(r64 > 0) {
		p.strokeRectColor(x, y, rw, rh, s, c)
		return
	}
	w, ok := effectiveStrokeWidth(s.Width)
	if !ok {
		return
	}
	if p.addStrokeQuadBox(float64(x), float64(y), 0, float64(rw), float64(rh), r64, s, w, scCol) {
		return
	}
	s.Join = JoinRound
	p.strokePathColor(roundedRectPath(rw, rh, r), s, c, float64(x), float64(y))
}

func (p *Painter) strokeRoundedRectGradient(x, y, rw, rh, r float32, s Stroke, g Gradient) {
	if !p.ready() || !allFinite32(x, y, rw, rh, r) || !(rw > 0 && rh > 0) {
		return
	}
	if _, ok := effectiveStrokeWidth(s.Width); !ok {
		return
	}
	if r, _ = clampCornerRadius(rw, rh, r, p.transform().MaxScale()); r > 0 {
		s.Join = JoinRound
	}
	p.strokePathGradient(roundedRectPath(rw, rh, r), s, g, float64(x), float64(y))
}

// StrokeCircle strokes a circle centered at (cx, cy) with radius r.
func (p *Painter) StrokeCircle(cx, cy, r float32, stroke Stroke, brush Brush) {
	switch b := brush.(type) {
	case Color:
		p.strokeEllipseColor(cx, cy, r, r, stroke, b)
	case *Color:
		if b != nil {
			p.strokeEllipseColor(cx, cy, r, r, stroke, *b)
		}
	case Gradient:
		p.strokeEllipseGradient(cx, cy, r, r, stroke, b)
	case *Gradient:
		if b != nil {
			p.strokeEllipseGradient(cx, cy, r, r, stroke, *b)
		}
	}
}

// StrokeEllipse strokes an ellipse centered at (cx, cy) with radii (rx, ry).
func (p *Painter) StrokeEllipse(cx, cy, rx, ry float32, stroke Stroke, brush Brush) {
	switch b := brush.(type) {
	case Color:
		p.strokeEllipseColor(cx, cy, rx, ry, stroke, b)
	case *Color:
		if b != nil {
			p.strokeEllipseColor(cx, cy, rx, ry, stroke, *b)
		}
	case Gradient:
		p.strokeEllipseGradient(cx, cy, rx, ry, stroke, b)
	case *Gradient:
		if b != nil {
			p.strokeEllipseGradient(cx, cy, rx, ry, stroke, *b)
		}
	}
}

func (p *Painter) strokeEllipseColor(cx, cy, rx, ry float32, s Stroke, c Color) {
	if !p.canDrawEllipse(cx, cy, rx, ry) {
		return
	}
	scCol := p.resolveSceneColor(c, p.opacity)
	if !(scCol.A > 0) {
		return
	}
	w, ok := effectiveStrokeWidth(s.Width)
	if !ok {
		return
	}
	if rx == ry && p.addStrokeQuadBox(float64(cx), float64(cy), float64(rx), 2*float64(rx), 2*float64(rx), float64(rx), s, w, scCol) {
		return
	}
	if outerR, ok := p.collapsedClosedOvalOuterRadius(rx, ry, w, s, p.transform()); ok {
		p.fillColor(circlePath(outerR), c, paint.FillNonZero, float64(cx), float64(cy))
		return
	}
	s.Join = JoinRound
	p.strokePathColor(ovalPath(rx, ry), s, c, float64(cx), float64(cy))
}

func (p *Painter) strokeEllipseGradient(cx, cy, rx, ry float32, s Stroke, g Gradient) {
	if !p.canDrawEllipse(cx, cy, rx, ry) {
		return
	}
	w, ok := effectiveStrokeWidth(s.Width)
	if !ok {
		return
	}
	if outerR, ok := p.collapsedClosedOvalOuterRadius(rx, ry, w, s, p.transform()); ok {
		p.fillGradient(circlePath(outerR), g, paint.FillNonZero, float64(cx), float64(cy))
		return
	}
	s.Join = JoinRound
	p.strokePathGradient(ovalPath(rx, ry), s, g, float64(cx), float64(cy))
}

// StrokeLine strokes a line from (x0, y0) to (x1, y1).
func (p *Painter) StrokeLine(x0, y0, x1, y1 float32, stroke Stroke, brush Brush) {
	switch b := brush.(type) {
	case Color:
		p.strokeLineColor(x0, y0, x1, y1, stroke, b)
	case *Color:
		if b != nil {
			p.strokeLineColor(x0, y0, x1, y1, stroke, *b)
		}
	case Gradient:
		p.strokeLineGradient(x0, y0, x1, y1, stroke, b)
	case *Gradient:
		if b != nil {
			p.strokeLineGradient(x0, y0, x1, y1, stroke, *b)
		}
	}
}

func (p *Painter) strokeLineColor(x0, y0, x1, y1 float32, s Stroke, c Color) {
	if !p.ready() || !allFinite32(x0, y0, x1, y1) {
		return
	}
	scCol := p.resolveSceneColor(c, p.opacity)
	if !(scCol.A > 0) {
		return
	}
	w, ok := effectiveStrokeWidth(s.Width)
	if !ok {
		return
	}
	if p.canUseQuad() && len(s.Dash) == 0 && (x0 == x1 || y0 == y1) && !(x0 == x1 && y0 == y1) {
		fw := float64(w)
		hw := fw * 0.5
		ext, r := 0.0, 0.0
		switch s.Cap {
		case CapButt:
		case CapSquare:
			ext = hw
		case CapRound:
			ext, r = hw, hw
		}
		var quadOK bool
		if x0 == x1 {
			top := min(float64(y0), float64(y1))
			quadOK = p.addQuad(float64(x0), top, fw, math.Abs(float64(y1)-float64(y0))+2*ext, hw, ext, r, 0, scCol, scene.Color{})
		} else {
			left := min(float64(x0), float64(x1))
			quadOK = p.addQuad(left, float64(y0), math.Abs(float64(x1)-float64(x0))+2*ext, fw, ext, hw, r, 0, scCol, scene.Color{})
		}
		if quadOK {
			return
		}
	}
	p.strokePathColor(NewPath().MoveTo(x0, y0).LineTo(x1, y1), s, c, 0, 0)
}

func (p *Painter) strokeLineGradient(x0, y0, x1, y1 float32, s Stroke, g Gradient) {
	if !p.ready() || !allFinite32(x0, y0, x1, y1) {
		return
	}
	if _, ok := effectiveStrokeWidth(s.Width); !ok {
		return
	}
	p.strokePathGradient(NewPath().MoveTo(x0, y0).LineTo(x1, y1), s, g, 0, 0)
}

// StrokePath strokes path with stroke and brush.
func (p *Painter) StrokePath(path *Path, stroke Stroke, brush Brush) {
	switch b := brush.(type) {
	case Color:
		p.strokePathColor(path, stroke, b, 0, 0)
	case *Color:
		if b != nil {
			p.strokePathColor(path, stroke, *b, 0, 0)
		}
	case Gradient:
		p.strokePathGradient(path, stroke, b, 0, 0)
	case *Gradient:
		if b != nil {
			p.strokePathGradient(path, stroke, *b, 0, 0)
		}
	}
}

func (p *Painter) fillColor(path *Path, c Color, rule paint.FillRule, ox, oy float64) {
	if !p.ready() || path == nil {
		return
	}
	scCol := p.resolveSceneColor(c, 1)
	if !(scCol.A > 0) {
		return
	}
	p.draw(&paint.Operation{
		Path:      &path.p,
		Transform: p.transformAt(ox, oy),
		FillRule:  rule,
		Paint:     paint.Paint{Color: scCol},
		Tolerance: flattenTolerance,
	})
}

func (p *Painter) makePaintGradient(g Gradient, t paint.Transform) (*paint.Gradient, bool) {
	if len(g.stops) == 0 || !t.Finite() {
		return nil, false
	}
	var pg *paint.Gradient
	a, b, sc, d, _, _ := t.Matrix()
	if g.radial {
		if !allFinite32(g.cx, g.cy, g.radius) || !(g.radius > 0) {
			return nil, false
		}
		c := t.Apply(float64(g.cx), float64(g.cy))
		pg = &paint.Gradient{
			X0:        c.X,
			Y0:        c.Y,
			Radius:    float64(g.radius),
			Radial:    true,
			HasMatrix: true,
			A:         a, B: b, C: sc, D: d,
		}
	} else {
		if !allFinite32(g.x0, g.y0, g.x1, g.y1) {
			return nil, false
		}
		p0 := t.Apply(float64(g.x0), float64(g.y0))
		p1 := t.Apply(float64(g.x1), float64(g.y1))
		pg = &paint.Gradient{
			X0: p0.X, Y0: p0.Y, X1: p1.X, Y1: p1.Y,
			UX: float64(g.x1) - float64(g.x0), UY: float64(g.y1) - float64(g.y0),
			HasMatrix: true, HasUserDir: true,
			A: a, B: b, C: sc, D: d,
		}
	}
	pg.Stops = make([]paint.Stop, len(g.stops))
	for i, s := range g.stops {
		pg.Stops[i] = paint.Stop{Offset: float64(s.Offset), Color: p.resolveSceneColor(s.Color, 1)}
	}
	return pg, true
}

func (p *Painter) fillGradient(path *Path, g Gradient, rule paint.FillRule, ox, oy float64) {
	if !p.ready() || path == nil {
		return
	}
	t := p.transform()
	pg, ok := p.makePaintGradient(g, t)
	if !ok {
		return
	}
	p.draw(&paint.Operation{
		Path:      &path.p,
		Transform: p.transformAt(ox, oy),
		FillRule:  rule,
		Paint:     paint.Paint{Gradient: pg},
		Tolerance: flattenTolerance,
	})
}

func (p *Painter) strokeSpaceScale(s Stroke, t paint.Transform) (float64, bool) {
	rotateCaps := s.Cap == CapSquare && (p.ctm.b != 0 || p.ctm.c != 0)
	if simScale, ok := t.IsConformal(); ok && !rotateCaps {
		return simScale, false
	}
	return 0, true
}

func (p *Painter) makePaintStroke(s Stroke, t paint.Transform) (paint.StrokeStyle, bool, bool) {
	w, ok := effectiveStrokeWidth(s.Width)
	if !ok || !t.Finite() {
		return paint.StrokeStyle{}, false, false
	}
	simScale, inUser := p.strokeSpaceScale(s, t)
	scale := 1.0
	if !inUser {
		scale = simScale
	}
	st := paint.StrokeStyle{
		Width: float64(w) * scale,
		Cap:   paint.Cap(s.Cap),
		Join:  paint.Join(s.Join),
	}
	if len(s.Dash) > 0 {
		st.Dash = make([]float64, len(s.Dash))
		for i, d := range s.Dash {
			st.Dash[i] = float64(d) * scale
		}
	}
	return st, inUser, true
}

func (p *Painter) strokePathColor(path *Path, s Stroke, c Color, ox, oy float64) {
	if !p.ready() || path == nil {
		return
	}
	scCol := p.resolveSceneColor(c, 1)
	if !(scCol.A > 0) {
		return
	}
	t := p.transform()
	st, inUser, ok := p.makePaintStroke(s, t)
	if !ok {
		return
	}
	p.draw(&paint.Operation{
		Path:              &path.p,
		Transform:         p.transformAt(ox, oy),
		Stroke:            &st,
		StrokeInUserSpace: inUser,
		Paint:             paint.Paint{Color: scCol},
		Tolerance:         flattenTolerance,
	})
}

func (p *Painter) strokePathGradient(path *Path, s Stroke, g Gradient, ox, oy float64) {
	if !p.ready() || path == nil {
		return
	}
	t := p.transform()
	st, inUser, ok := p.makePaintStroke(s, t)
	if !ok {
		return
	}
	pg, ok := p.makePaintGradient(g, t)
	if !ok {
		return
	}
	p.draw(&paint.Operation{
		Path:              &path.p,
		Transform:         p.transformAt(ox, oy),
		Stroke:            &st,
		StrokeInUserSpace: inUser,
		Paint:             paint.Paint{Gradient: pg},
		Tolerance:         flattenTolerance,
	})
}

func (p *Painter) transform() paint.Transform {
	return p.transformAt(0, 0)
}

func (p *Painter) transformAt(ox, oy float64) paint.Transform {
	ds := float64(p.scale)
	m := p.ctm
	tx := m.a*ox + m.b*oy + m.tx
	ty := m.c*ox + m.d*oy + m.ty
	return paint.AffineTransform(ds*m.a, ds*m.b, ds*m.c, ds*m.d, p.origX+ds*tx, p.origY+ds*ty)
}

func (p *Painter) draw(o *paint.Operation) {
	if len(p.clipPolys) > 0 {
		o.ClipPolys = slices.Clone(p.clipPolys)
	}
	lo, hi, ok := o.Bounds()
	if !ok {
		return
	}
	if xf := p.sc.Transform(); xf != scene.Identity {
		p.setCanvasTransform(scene.Identity)
		defer p.setCanvasTransform(xf)
	}
	vis := paint.BoxRegion(lo, hi, p.sc.CurrentClip())
	if vis.Empty() {
		return
	}
	c := p.ensurePathCache()
	if o.Paint.Gradient == nil {
		p.drawTiles(c, o, lo, hi, vis, o.Paint.Color)
		return
	}
	plan := paint.LinearGradientTilePlan(o.Paint.Gradient)
	switch plan.Kind {
	case paint.LinearGradientTileFallback:
	case paint.LinearGradientTileSkip:
		return
	case paint.LinearGradientTileSolid:
		if !(p.opacity > 0) || !(plan.Solid.A > 0) {
			return
		}
		p.drawTiles(c, o, lo, hi, vis, plan.Solid)
		return
	case paint.LinearGradientTileLinear:
		if !(p.opacity > 0) {
			return
		}
		if _, ok := paint.TileRegion(lo, hi); ok {
			p.drawLinearGradientTiles(c, o, lo, hi, vis, plan)
			return
		}
	}
	p.drawGradientImage(c, o, vis)
}

func (p *Painter) drawGradientImage(c *pathCache, o *paint.Operation, vis image.Rectangle) {
	if vis.Dx() > paint.MaxSize || vis.Dy() > paint.MaxSize {
		return
	}
	key := pathKeyBit | gradientImageKey(o, vis)&(pathKeyBit-1)
	e := c.get(key)
	if e == nil {
		s, ok := o.Shape()
		if !ok {
			return
		}
		c.outlines++
		t := paint.Region(s, scene.Rect{
			X: float32(vis.Min.X),
			Y: float32(vis.Min.Y),
			W: float32(vis.Dx()),
			H: float32(vis.Dy()),
		})
		var img *image.RGBA
		if !t.Empty() {
			if img = paint.RasterizeClipped(s, t, o.Paint, o.ClipPolys); img != nil {
				c.rasters++
				c.gradientRasters++
				if !p.pipe.verifyOnly {
					p.pipe.counters.PathRasterizations++
				}
			}
		}
		e = c.put(&pathEntry{key: key, img: img, off: t.Min.Sub(vis.Min)})
	}
	if e.img == nil {
		return
	}
	at := vis.Min.Add(e.off)
	p.emitImage(scene.Image{
		Bounds:  scene.Rect{X: float32(at.X), Y: float32(at.Y), W: float32(e.img.Rect.Dx()), H: float32(e.img.Rect.Dy())},
		Src:     e.img,
		Key:     key,
		Opacity: p.opacity,
	})
}

func shiftClipPolys(polys [][]paint.Pt, dx, dy float64) [][]paint.Pt {
	out := make([][]paint.Pt, len(polys))
	for i, poly := range polys {
		cp := make([]paint.Pt, len(poly))
		for j, pt := range poly {
			cp[j] = paint.Pt{X: pt.X + dx, Y: pt.Y + dy}
		}
		out[i] = cp
	}
	return out
}

func rebuildTilesGeometry(o *paint.Operation, shift image.Point) (*paint.Shape, [][]paint.Pt, bool) {
	op := *o
	op.Transform.DX -= float64(shift.X)
	op.Transform.DY -= float64(shift.Y)
	s, ok := op.Shape()
	if !ok {
		return nil, nil, false
	}
	clips := o.ClipPolys
	if len(clips) > 0 && shift != (image.Point{}) {
		clips = shiftClipPolys(clips, -float64(shift.X), -float64(shift.Y))
	}
	return s, clips, true
}

func (p *Painter) drawTilesWith(c *pathCache, o *paint.Operation, lo, hi paint.Pt, vis image.Rectangle, emit func(key uint64, i int, at image.Point, m *image.Alpha)) {
	anchor, ok := paint.TileRegion(lo, hi)
	if !ok {
		anchor = vis
	}
	key := pathKeyBit | o.CoverageKey(anchor)&(pathKeyBit-1)
	e := c.get(key)
	if e == nil {
		s, ok := o.Shape()
		if !ok {
			return
		}
		c.outlines++
		e = c.put(&pathEntry{key: key, tiles: paint.NewTilesClipped(s, anchor, o.ClipPolys)})
	}
	d := anchor.Min.Sub(e.tiles.Region().Min)
	n, rebuilt := e.tiles.DrawOrRebuild(vis.Sub(d), func() (*paint.Shape, [][]paint.Pt, bool) {
		return rebuildTilesGeometry(o, d)
	}, func(i int, at image.Point, m *image.Alpha) {
		emit(key, i, at.Add(d), m)
	})
	if rebuilt {
		c.outlines++
		c.gridRebuilds++
	}
	if n > 0 || rebuilt {
		if n > 0 {
			c.rasters += n
			c.tileRasters += n
			if !p.pipe.verifyOnly {
				p.pipe.counters.PathRasterizations += uint64(n)
			}
		}
		c.touchGrid(e)
		c.resize(e)
	}
}

func (p *Painter) drawTiles(c *pathCache, o *paint.Operation, lo, hi paint.Pt, vis image.Rectangle, col scene.Color) {
	col.A *= p.opacity
	p.drawTilesWith(c, o, lo, hi, vis, func(key uint64, i int, at image.Point, m *image.Alpha) {
		p.emitMask(scene.Mask{
			X:     float32(at.X),
			Y:     float32(at.Y),
			Src:   m,
			Key:   paint.TileKey(key, i),
			Color: col,
		})
	})
}

func (p *Painter) drawLinearGradientTiles(c *pathCache, o *paint.Operation, lo, hi paint.Pt, vis image.Rectangle, plan paint.LinearGradientPlan) {
	baseT := plan.BaseOffset / plan.Span
	p.drawTilesWith(c, o, lo, hi, vis, func(key uint64, i int, at image.Point, m *image.Alpha) {
		w, h := m.Rect.Dx(), m.Rect.Dy()
		if w <= 0 || h <= 0 {
			return
		}
		t00 := (float64(at.X)-plan.X0)*plan.GX + (float64(at.Y)-plan.Y0)*plan.GY - baseT
		dxMin, dxMax := 0.5*plan.GX, (float64(w)-0.5)*plan.GX
		if dxMin > dxMax {
			dxMin, dxMax = dxMax, dxMin
		}
		dyMin, dyMax := 0.5*plan.GY, (float64(h)-0.5)*plan.GY
		if dyMin > dyMax {
			dyMin, dyMax = dyMax, dyMin
		}
		tMin := t00 + dxMin + dyMin
		tMax := t00 + dxMax + dyMax
		gm := scene.GradMask{
			X:       float32(at.X),
			Y:       float32(at.Y),
			Src:     m,
			Key:     paint.TileKey(key, i),
			Opacity: p.opacity,
			C0:      plan.C0,
			C1:      plan.C1,
		}
		switch {
		case tMax <= 0:
			if !(plan.C0.A > 0) {
				return
			}
			gm.T0 = 0
		case tMin >= 1:
			if !(plan.C1.A > 0) {
				return
			}
			gm.T0 = 1
		default:
			gm.T0, gm.GX, gm.GY = float32(t00), float32(plan.GX), float32(plan.GY)
		}
		p.emitGradMask(gm)
	})
}

// ClipRect restricts drawing inside draw to (x, y, w, h) in the current transform.
func (p *Painter) ClipRect(x, y, w, h float32, draw func()) {
	if !p.ready() || draw == nil || !allFinite32(x, y, w, h) {
		return
	}
	rw, rh := max(0, float64(w)), max(0, float64(h))
	m := p.ctm
	x0, y0 := float64(x), float64(y)
	x1, y1 := x0+rw, y0+rh
	corners := [4][2]float64{{x0, y0}, {x1, y0}, {x1, y1}, {x0, y1}}
	minX, minY := math.Inf(1), math.Inf(1)
	maxX, maxY := math.Inf(-1), math.Inf(-1)
	for _, c := range corners {
		ex := m.a*c[0] + m.b*c[1] + m.tx
		ey := m.c*c[0] + m.d*c[1] + m.ty
		minX, minY = min(minX, ex), min(minY, ey)
		maxX, maxY = max(maxX, ex), max(maxY, ey)
	}
	if !finite64(minX, minY, maxX, maxY) {
		return
	}
	p.pushCanvasClip(p.physRect(float32(minX), float32(minY), float32(maxX-minX), float32(maxY-minY)))
	defer p.popCanvasClip()
	if m.b != 0 || m.c != 0 {
		t := p.transform()
		if !t.Finite() {
			return
		}
		poly := []paint.Pt{
			t.Apply(x0, y0),
			t.Apply(x1, y0),
			t.Apply(x1, y1),
			t.Apply(x0, y1),
		}
		p.clipPolys = append(p.clipPolys, poly)
		defer func() { p.clipPolys = p.clipPolys[:len(p.clipPolys)-1] }()
	}
	draw()
}

func (p *Painter) canvasInheritedTextStyle() canvasTextStyle {
	if p.node != nil && p.node.cold != nil && p.node.cold.canvas != nil && p.node.cold.canvas.hasTextStyle {
		return p.node.cold.canvas.textStyle
	}
	th := p.theme
	return canvasTextStyle{
		fontSize:  resolveThemeFontSize(th),
		weight:    Regular,
		color:     ColorText.Resolve(th),
		layoutDir: LayoutDirectionLeftToRight,
	}
}

func (p *Painter) layoutText(s string, st TextStyle) (*text.Paragraph, float32) {
	if p.pipe == nil || p.pipe.fonts == nil {
		return nil, 0
	}
	ts := p.canvasInheritedTextStyle()
	size := ts.fontSize
	if !(size > 0) || !isFinite(size) {
		size = resolveThemeFontSize(p.theme)
	}
	wt := ts.weight
	if wt == 0 {
		wt = Regular
	}
	var lh float32
	if st.Role != TextRoleInherit {
		roleSize, roleLH, roleWeight := p.theme.ResolveTextRole(st.Role)
		if isFinite(roleSize) && roleSize > 0 {
			size = roleSize
			wt = roleWeight
			lh = roleLH
		}
	}
	if st.Size > 0 && isFinite(st.Size) {
		size = st.Size
	}
	if st.Bold {
		wt = Bold
	}
	fam := ts.family
	if st.Family != (FontFamily{}) {
		fam = st.Family.id
	} else if st.Mono {
		fam = monoFamilyID()
	}
	ps := size * p.scale
	if !(ps > 0) || !isFinite(ps) {
		ps = 0
	} else if ps > canvasMaxFontSize {
		ps = canvasMaxFontSize
	}
	opt := text.LayoutOptions{}
	if lh > 0 && ps > 0 {
		opt.LineHeight = lh * ps
	}
	var langStr string
	if ts.lang != 0 {
		langStr = ts.lang.String()
	}
	var famStr string
	if fam != 0 {
		famStr = fam.String()
	}
	para := p.pipe.fonts.Layout(s, text.Style{
		Size:                ps,
		Weight:              text.Weight(wt),
		Mono:                fam == monoFamilyID() && monoFamilyID() != 0,
		Scale:               p.scale,
		Lang:                langStr,
		Family:              famStr,
		FallbackRightToLeft: ts.layoutDir == LayoutDirectionRightToLeft,
	}, opt)
	return para, ps
}

// MeasureText returns the logical width and height of s rendered with style.
func (p *Painter) MeasureText(s string, style TextStyle) (w, h float32) {
	if !p.live() || !(p.scale > 0) {
		return 0, 0
	}
	para, _ := p.layoutText(s, style)
	if para == nil {
		return 0, 0
	}
	return para.Width / p.scale, para.Height / p.scale
}

// DrawText draws text at (x, y) placed according to style.Align and style.Baseline.
func (p *Painter) DrawText(x, y float32, s string, style TextStyle) {
	if !p.ready() || s == "" || !allFinite32(x, y) {
		return
	}
	var col ResolvedColor
	if style.Color == (Color{}) {
		col = p.canvasInheritedTextStyle().color
	} else {
		col = style.Color.Resolve(p.theme)
	}
	if !(col.A > 0) {
		return
	}
	m := p.ctm
	if len(p.clipPolys) == 0 && m.b == 0 && m.c == 0 && m.a == m.d && m.a > 0 {
		p.textSimple(x, y, s, style, col, float32(m.a), 0, false)
		return
	}
	sx := math.Hypot(m.a, m.c)
	sy := math.Hypot(m.b, m.d)
	if !(sx > 0 && sy > 0) {
		return
	}
	eps := 1e-6 * max(1, sx)
	if len(p.clipPolys) == 0 && math.Abs(m.a-m.d) <= eps && math.Abs(m.b+m.c) <= eps {
		p.textSimple(x, y, s, style, col, float32(sx), float32(math.Atan2(m.c, m.a)), true)
		return
	}
	p.textAffineClipped(x, y, s, style, col)
}

func textTopOffset(para *text.Paragraph, baseline TextBaseline) float64 {
	switch baseline {
	case BaselineAlphabetic:
		return -float64(para.Baseline)
	case BaselineMiddle:
		return -float64(para.Height) / 2
	case BaselineBottom:
		return -float64(para.Height)
	default:
		return 0
	}
}

func textAlignOffset(align Align, lineWidth float32) float64 {
	switch align {
	case Center:
		return -float64(lineWidth) / 2
	case End:
		return -float64(lineWidth)
	default:
		return 0
	}
}

func (p *Painter) textSimple(x, y float32, s string, st TextStyle, col ResolvedColor, textScale, rot float32, rotated bool) {
	m := p.ctm
	lx := float32(m.a*float64(x) + m.b*float64(y) + m.tx)
	ly := float32(m.c*float64(x) + m.d*float64(y) + m.ty)
	if !allFinite32(lx, ly) {
		return
	}
	para, baseSize := p.layoutText(s, st)
	if para == nil {
		return
	}
	px := float32(p.origX + float64(lx)*float64(p.scale))
	py := float32(p.origY + float64(ly)*float64(p.scale))
	if !allFinite32(px, py) {
		return
	}
	if rotated {
		p.pushCanvasLayer(scene.Layer{
			Opacity:  1,
			Scale:    1,
			Rotation: rot,
			Origin:   scene.Point{X: px, Y: py},
		})
		defer p.popCanvasLayer()
	}
	top := py + textScale*float32(textTopOffset(para, st.Baseline))
	scCol := scene.Color{R: col.R, G: col.G, B: col.B, A: col.A * p.opacity}
	for i := range para.Lines {
		line := &para.Lines[i]
		lineX := px + textScale*float32(textAlignOffset(st.Align, line.Width))
		p.emitTextLine(line, lineX, top+textScale*line.Baseline, baseSize, textScale, scCol)
	}
}

func (p *Painter) emitTextLine(line *text.Line, x, baseline, baseSize, k float32, col scene.Color) {
	if len(line.Glyphs) == 0 {
		return
	}
	clip := p.sc.CurrentClip()
	margin := 2 * k * max(baseSize, line.Ascent+line.Descent)
	if clip.Empty() || baseline+margin < clip.Y || baseline-margin > clip.Y+clip.H {
		return
	}
	fonts := p.pipe.fonts
	gs := p.sc.GlyphBufferN(len(line.Glyphs))
	for i, g := range line.Glyphs {
		gx := x + k*g.X
		if gx+margin < clip.X || gx-margin > clip.X+clip.W {
			continue
		}
		gSize := baseSize
		if g.Size > 0 {
			gSize = g.Size
		}
		gSize *= k
		gy := baseline + k*g.Y
		if p.tryEmitColorGlyph(fonts, g, gx, gy, gSize, col, &gs) {
			continue
		}
		if len(gs) == cap(gs) {
			if len(gs) > 0 {
				p.emitGlyphs(gs)
			}
			gs = p.sc.GlyphBufferN(len(line.Glyphs) - i)
		}
		gs = append(gs, scene.Glyph{
			Key:   scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: gSize},
			X:     gx,
			Y:     gy,
			Color: col,
		})
	}
	if len(gs) > 0 {
		p.emitGlyphs(gs)
	}
}

func (p *Painter) tryEmitColorGlyph(fonts *text.FontSystem, g text.Glyph, gx, gy, gSize float32, col scene.Color, pending *[]scene.Glyph) bool {
	switch fonts.ColorFormat(g.Face) {
	case text.ColorBitmap:
		cg, ok := fonts.ColorGlyph(g.Face, g.ID, gSize)
		if !ok {
			return false
		}
		if len(*pending) > 0 {
			p.emitGlyphs(*pending)
			*pending = nil
		}
		p.emitImage(scene.Image{
			Bounds:  scene.Rect{X: gx + cg.X, Y: gy + cg.Y, W: cg.W, H: cg.H},
			Src:     cg.Image,
			Key:     cg.Key,
			Opacity: col.A,
		})
		return true
	case text.ColorLayers:
		layers := fonts.GlyphLayers(g.Face, g.ID)
		if len(layers) == 0 {
			return false
		}
		if len(*pending) > 0 {
			p.emitGlyphs(*pending)
			*pending = nil
		}
		layerBuf := p.sc.GlyphBufferN(len(layers))
		for _, layer := range layers {
			layerBuf = append(layerBuf, scene.Glyph{
				Key:   scene.GlyphKey{Face: g.Face, Glyph: uint32(layer.Glyph), Size: gSize},
				X:     gx,
				Y:     gy,
				Color: layer.Color(col),
			})
		}
		p.emitGlyphs(layerBuf)
		return true
	default:
		return false
	}
}

func (p *Painter) textAffineClipped(x, y float32, s string, st TextStyle, col ResolvedColor) {
	para, baseSize := p.layoutText(s, st)
	if para == nil || len(para.Lines) == 0 {
		return
	}
	t := p.transform()
	if !t.Finite() || !(p.scale > 0) {
		return
	}
	sc := float64(p.scale)
	ta, tb, tc, td, _, _ := t.Matrix()
	ag, bg, cg, dg := ta/sc, tb/sc, tc/sc, td/sc
	sx, sy := math.Hypot(ag, cg), math.Hypot(bg, dg)
	det := ag*dg - bg*cg
	if !(sx > 0 && sy > 0) || !finite64(ag, bg, cg, dg) || math.Abs(det) <= 1e-12*max(1, sx*sy) {
		return
	}
	anchor := t.Apply(float64(x), float64(y))
	if !finite64(anchor.X, anchor.Y) {
		return
	}
	topOff := textTopOffset(para, st.Baseline)
	lo, hi, ok := affineTextBounds(para, baseSize, st, topOff, anchor, ag, bg, cg, dg, p.clipPolys)
	if !ok {
		return
	}
	vis := paint.BoxRegion(lo, hi, p.sc.CurrentClip())
	if vis.Empty() || vis.Dx() > paint.MaxSize || vis.Dy() > paint.MaxSize {
		return
	}
	c := p.ensurePathCache()
	scCol := scene.Color{R: col.R, G: col.G, B: col.B, A: col.A}
	key := pathKeyBit | affineTextKey(vis, anchor, ag, bg, cg, dg, baseSize, st, scCol, para, p.clipPolys)&(pathKeyBit-1)
	e := c.get(key)
	if e == nil {
		sprites := p.collectAffineTextSprites(para, baseSize, st, topOff, anchor, ag, bg, cg, dg, max(sx, sy), scCol)
		img, origin := paint.RasterizeSpritesClipped(sprites, vis, p.clipPolys)
		if img != nil {
			c.rasters++
			if !p.pipe.verifyOnly {
				p.pipe.counters.PathRasterizations++
			}
		}
		e = c.put(&pathEntry{key: key, img: img, off: origin.Sub(vis.Min)})
	}
	if e.img == nil {
		return
	}
	at := vis.Min.Add(e.off)
	p.emitImage(scene.Image{
		Bounds:  scene.Rect{X: float32(at.X), Y: float32(at.Y), W: float32(e.img.Rect.Dx()), H: float32(e.img.Rect.Dy())},
		Src:     e.img,
		Key:     key,
		Opacity: p.opacity,
	})
}

func affineTextBounds(
	para *text.Paragraph, baseSize float32, st TextStyle, topOff float64,
	anchor paint.Pt, ag, bg, cg, dg float64, clipPolys [][]paint.Pt,
) (paint.Pt, paint.Pt, bool) {
	uMin, vMin := math.Inf(1), math.Inf(1)
	uMax, vMax := math.Inf(-1), math.Inf(-1)
	hasGlyphs := false
	for i := range para.Lines {
		line := &para.Lines[i]
		if len(line.Glyphs) == 0 {
			continue
		}
		hasGlyphs = true
		lineXOff := textAlignOffset(st.Align, line.Width)
		lineYOff := topOff + float64(line.Baseline)
		maxSz := float64(baseSize)
		for _, g := range line.Glyphs {
			if g.Size > 0 {
				maxSz = max(maxSz, float64(g.Size))
			}
		}
		m := 2 * max(maxSz, float64(line.Ascent+line.Descent))
		gLeft := min(float64(line.GlyphLeft), float64(line.InkLeft))
		gRight := max(float64(line.GlyphRight), float64(line.InkRight))
		uMin, uMax = min(uMin, lineXOff+gLeft-m), max(uMax, lineXOff+gRight+m)
		vMin, vMax = min(vMin, lineYOff-m), max(vMax, lineYOff+m)
	}
	if !hasGlyphs || !finite64(uMin, vMin, uMax, vMax) {
		return paint.Pt{}, paint.Pt{}, false
	}
	lo := paint.Pt{X: math.Inf(1), Y: math.Inf(1)}
	hi := paint.Pt{X: math.Inf(-1), Y: math.Inf(-1)}
	for _, corner := range [4][2]float64{{uMin, vMin}, {uMax, vMin}, {uMax, vMax}, {uMin, vMax}} {
		px := anchor.X + ag*corner[0] + bg*corner[1]
		py := anchor.Y + cg*corner[0] + dg*corner[1]
		lo.X, lo.Y = min(lo.X, px), min(lo.Y, py)
		hi.X, hi.Y = max(hi.X, px), max(hi.Y, py)
	}
	lo.X--
	lo.Y--
	hi.X++
	hi.Y++
	if !finite64(lo.X, lo.Y, hi.X, hi.Y) {
		return paint.Pt{}, paint.Pt{}, false
	}
	if len(clipPolys) > 0 {
		return paint.ClipBounds(clipPolys, lo, hi)
	}
	return lo, hi, true
}

func (p *Painter) collectAffineTextSprites(
	para *text.Paragraph, baseSize float32, st TextStyle, topOff float64,
	anchor paint.Pt, ag, bg, cg, dg, sMax float64, scCol scene.Color,
) []paint.AffineSprite {
	var sprites []paint.AffineSprite
	for i := range para.Lines {
		line := &para.Lines[i]
		if len(line.Glyphs) == 0 {
			continue
		}
		lineXOff := textAlignOffset(st.Align, line.Width)
		lineYOff := topOff + float64(line.Baseline)
		for _, g := range line.Glyphs {
			ux, uy := lineXOff+float64(g.X), lineYOff+float64(g.Y)
			gSize := baseSize
			if g.Size > 0 {
				gSize = g.Size
			}
			if !(gSize > 0) {
				continue
			}
			sprites = p.appendAffineTextGlyph(sprites, g, gSize, sMax, ux, uy, anchor, ag, bg, cg, dg, scCol)
		}
	}
	return sprites
}

func (p *Painter) appendAffineTextGlyph(
	sprites []paint.AffineSprite, g text.Glyph,
	gSize float32, sMax, ux, uy float64,
	anchor paint.Pt, ag, bg, cg, dg float64, scCol scene.Color,
) []paint.AffineSprite {
	fonts := p.pipe.fonts
	switch fonts.ColorFormat(g.Face) {
	case text.ColorBitmap:
		targetSize := float32(min(float64(gSize)*sMax, 512))
		cgm, ok := fonts.ColorGlyph(g.Face, g.ID, targetSize)
		if !ok || cgm.Image == nil {
			break
		}
		sUsed := float64(targetSize) / float64(gSize)
		bw, bh := cgm.Image.Rect.Dx(), cgm.Image.Rect.Dy()
		if sUsed > 0 && bw > 0 && bh > 0 && cgm.W > 0 && cgm.H > 0 {
			u0 := ux + float64(cgm.X)/sUsed
			v0 := uy + float64(cgm.Y)/sUsed
			su := (float64(cgm.W) / sUsed) / float64(bw)
			sv := (float64(cgm.H) / sUsed) / float64(bh)
			return append(sprites, paint.AffineSprite{
				RGBA:  cgm.Image,
				Color: scCol,
				A:     ag * su, B: bg * sv, C: cg * su, D: dg * sv,
				TX: anchor.X + ag*u0 + bg*v0,
				TY: anchor.Y + cg*u0 + dg*v0,
			})
		}
	case text.ColorLayers:
		if layers := fonts.GlyphLayers(g.Face, g.ID); len(layers) != 0 {
			for _, layer := range layers {
				sprites = p.appendAffineGlyphSprite(sprites, g.Face, uint32(layer.Glyph), gSize, sMax, ux, uy, anchor, ag, bg, cg, dg, layer.Color(scCol))
			}
			return sprites
		}
	case text.NoColor:
	}
	return p.appendAffineGlyphSprite(sprites, g.Face, g.ID, gSize, sMax, ux, uy, anchor, ag, bg, cg, dg, scCol)
}

func (p *Painter) appendAffineGlyphSprite(
	sprites []paint.AffineSprite,
	face, gid uint32,
	gSize float32, sMax, ux, uy float64,
	anchor paint.Pt,
	ag, bg, cg, dg float64,
	col scene.Color,
) []paint.AffineSprite {
	if !(col.A > 0) {
		return sprites
	}
	target := min(max(float64(gSize)*sMax, min(float64(gSize), 8)), 512)
	rasterSize := float32(math.Round(target*64) / 64)
	if !(rasterSize > 0) {
		return sprites
	}
	mask, offX, offY, ok := p.pipe.fonts.RasterizeGlyph(scene.GlyphKey{Face: face, Glyph: gid, Size: rasterSize})
	if !ok || mask == nil || mask.Rect.Dx() <= 0 || mask.Rect.Dy() <= 0 {
		return sprites
	}
	rScale := float64(rasterSize) / float64(gSize)
	invR := 1.0 / rScale
	u0 := ux + float64(offX)*invR
	v0 := uy + float64(offY)*invR
	return append(sprites, paint.AffineSprite{
		Alpha: mask,
		Color: col,
		A:     ag * invR, B: bg * invR, C: cg * invR, D: dg * invR,
		TX: anchor.X + ag*u0 + bg*v0,
		TY: anchor.Y + cg*u0 + dg*v0,
	})
}

func (p *Painter) parseDrawImageOptions(op string, opts []DrawImageOptions) (DrawImageOptions, bool) {
	if len(opts) > 1 {
		p.reportError(fmt.Errorf("core: %s: at most one DrawImageOptions may be passed (got %d): %w", op, len(opts), ErrInvalidInput))
		return DrawImageOptions{}, false
	}
	var opt DrawImageOptions
	if len(opts) == 1 {
		opt = opts[0]
	}
	if opt.Filter > FilterNearest {
		p.reportError(fmt.Errorf("core: %s: invalid ImageFilter %d: %w", op, opt.Filter, ErrInvalidInput))
		return DrawImageOptions{}, false
	}
	return opt, true
}

func (p *Painter) drawRGBA(rgba *image.RGBA, key, ver uint64, dst Rect, filter ImageFilter, srcOpt Rect) {
	if p.ctm.invalid || rgba == nil || !(p.opacity > 0) {
		return
	}
	imgW, imgH := rgba.Rect.Dx(), rgba.Rect.Dy()
	if imgW <= 0 || imgH <= 0 || !allFinite32(dst.X, dst.Y, dst.Width, dst.Height) || !(dst.Width > 0 && dst.Height > 0) {
		return
	}
	cx0, cy0, cx1, cy1, dx0, dy0, dw, dh, srcRect, ok := resolveImageDrawGeometry(imgW, imgH, dst, srcOpt)
	if !ok {
		return
	}
	if len(p.clipPolys) > 0 {
		p.drawImageClipped(rgba, key, ver, cx0, cy0, cx1, cy1, dx0, dy0, dw, dh, filter)
		return
	}
	m := p.ctm
	if m.b == 0 && m.c == 0 && m.a > 0 && m.d > 0 {
		p.drawImageAxisAligned(rgba, key, ver, dx0, dy0, dw, dh, srcRect, filter)
		return
	}
	p.drawImageAffine(rgba, key, ver, dx0, dy0, dw, dh, srcRect, filter)
}

// DrawImage draws an immutable ImageData mapped into dst under the current
// transform and clip. It performs no locking and registers no subscriptions.
func (p *Painter) DrawImage(img *ImageData, dst Rect, opts ...DrawImageOptions) {
	if !p.live() {
		return
	}
	opt, ok := p.parseDrawImageOptions("DrawImage", opts)
	if !ok || img == nil {
		return
	}
	p.drawRGBA(img.rgba, img.key, img.version, dst, opt.Filter, opt.Source)
}

// DrawImageBuffer draws a mutable ImageBuffer mapped into dst under the current
// transform and clip, subscribing this Canvas node to subsequent Update calls.
func (p *Painter) DrawImageBuffer(buf *ImageBuffer, dst Rect, opts ...DrawImageOptions) {
	if !p.live() {
		return
	}
	opt, ok := p.parseDrawImageOptions("DrawImageBuffer", opts)
	if !ok || buf == nil {
		return
	}
	rgba, key, ver := buf.snapshot()
	if !p.pipe.verifyOnly {
		p.pipe.canvasImages.record(p.node.id, buf, ver)
	}
	if p.rec != nil {
		p.rec.images = append(p.rec.images, recordedImageVer{buf: buf, key: key, ver: ver})
	}
	p.drawRGBA(rgba, key, ver, dst, opt.Filter, opt.Source)
}

func resolveImageDrawGeometry(imgW, imgH int, dst, optSource Rect) (cx0, cy0, cx1, cy1, dx0, dy0, dw, dh float64, srcRect scene.Rect, ok bool) {
	src := optSource
	fullSrc := src == (Rect{})
	if fullSrc {
		src = Rect{Width: float32(imgW), Height: float32(imgH)}
	} else if !allFinite32(src.X, src.Y, src.Width, src.Height) || !(src.Width > 0 && src.Height > 0) {
		return 0, 0, 0, 0, 0, 0, 0, 0, scene.Rect{}, false
	}
	sx0, sy0 := float64(src.X), float64(src.Y)
	sx1, sy1 := sx0+float64(src.Width), sy0+float64(src.Height)
	cx0, cy0 = max(sx0, 0), max(sy0, 0)
	cx1, cy1 = min(sx1, float64(imgW)), min(sy1, float64(imgH))
	if !(cx1 > cx0 && cy1 > cy0) {
		return 0, 0, 0, 0, 0, 0, 0, 0, scene.Rect{}, false
	}
	srcW, srcH := float64(src.Width), float64(src.Height)
	dx0 = float64(dst.X) + (cx0-sx0)/srcW*float64(dst.Width)
	dy0 = float64(dst.Y) + (cy0-sy0)/srcH*float64(dst.Height)
	dw = (cx1 - cx0) / srcW * float64(dst.Width)
	dh = (cy1 - cy0) / srcH * float64(dst.Height)
	if !finite64(dx0, dy0, dw, dh) || !(dw > 0 && dh > 0) {
		return 0, 0, 0, 0, 0, 0, 0, 0, scene.Rect{}, false
	}
	if !fullSrc {
		srcRect = scene.Rect{
			X: float32(cx0),
			Y: float32(cy0),
			W: float32(cx1 - cx0),
			H: float32(cy1 - cy0),
		}
		if !allFinite32(srcRect.X, srcRect.Y, srcRect.W, srcRect.H) || !(srcRect.W > 0 && srcRect.H > 0) {
			return 0, 0, 0, 0, 0, 0, 0, 0, scene.Rect{}, false
		}
	}
	return cx0, cy0, cx1, cy1, dx0, dy0, dw, dh, srcRect, true
}

func (p *Painter) drawImageAxisAligned(rgba *image.RGBA, key, ver uint64, dx0, dy0, dw, dh float64, srcRect scene.Rect, filter ImageFilter) {
	m := p.ctm
	fx := float32(dx0*m.a + m.tx)
	fy := float32(dy0*m.d + m.ty)
	fw := float32(dw * m.a)
	fh := float32(dh * m.d)
	if !allFinite32(fx, fy, fw, fh) || !(fw > 0 && fh > 0) {
		return
	}
	bounds := p.physRect(fx, fy, fw, fh)
	if !scene.ImageRectSafe(bounds) {
		return
	}
	p.emitImage(scene.Image{
		Bounds:  bounds,
		SrcRect: srcRect,
		Src:     rgba,
		Key:     key,
		Version: ver,
		Opacity: p.opacity,
		Filter:  scene.ImageFilter(filter),
	})
}

func (p *Painter) drawImageAffine(rgba *image.RGBA, key, ver uint64, dx0, dy0, dw, dh float64, srcRect scene.Rect, filter ImageFilter) {
	m := p.ctm
	det := m.a*m.d - m.b*m.c
	if !finite64(det) || det == 0 {
		return
	}
	t := p.transformAt(dx0, dy0)
	if !t.Finite() {
		return
	}
	ta, tb, tc, td, ttx, tty := t.Matrix()
	e1x, e1y := ta*dw, tc*dw
	e2x, e2y := tb*dh, td*dh
	outW, outH := math.Hypot(e1x, e1y), math.Hypot(e2x, e2y)
	if !finite64(ttx, tty, e1x, e1y, e2x, e2y, outW, outH) || !(outW > 0 && outH > 0) {
		return
	}
	bounds := scene.Rect{X: float32(ttx), Y: float32(tty), W: float32(outW), H: float32(outH)}
	aff := [4]float32{
		float32(e1x / outW), float32(e2x / outH),
		float32(e1y / outW), float32(e2y / outH),
	}
	if !scene.ImageAffineSafe(bounds, aff) {
		return
	}
	p.emitImage(scene.Image{
		Bounds:    bounds,
		SrcRect:   srcRect,
		Src:       rgba,
		Key:       key,
		Version:   ver,
		Affine:    aff,
		Opacity:   p.opacity,
		Filter:    scene.ImageFilter(filter),
		HasAffine: true,
	})
}

func (p *Painter) drawImageClipped(
	rgba *image.RGBA, key, ver uint64,
	cx0, cy0, cx1, cy1 float64,
	dx0, dy0, dw, dh float64,
	filter ImageFilter,
) {
	t := p.transformAt(dx0, dy0)
	if !t.Finite() {
		return
	}
	ta, tb, tc, td, ttx, tty := t.Matrix()
	lo := paint.Pt{X: math.Inf(1), Y: math.Inf(1)}
	hi := paint.Pt{X: math.Inf(-1), Y: math.Inf(-1)}
	for _, corner := range [4][2]float64{{0, 0}, {dw, 0}, {dw, dh}, {0, dh}} {
		px := ttx + ta*corner[0] + tb*corner[1]
		py := tty + tc*corner[0] + td*corner[1]
		lo.X, lo.Y = min(lo.X, px), min(lo.Y, py)
		hi.X, hi.Y = max(hi.X, px), max(hi.Y, py)
	}
	lo.X--
	lo.Y--
	hi.X++
	hi.Y++
	if !finite64(lo.X, lo.Y, hi.X, hi.Y) {
		return
	}
	var ok bool
	lo, hi, ok = paint.ClipBounds(p.clipPolys, lo, hi)
	if !ok {
		return
	}
	vis := paint.BoxRegion(lo, hi, p.sc.CurrentClip())
	if vis.Empty() || vis.Dx() > paint.MaxSize || vis.Dy() > paint.MaxSize {
		return
	}
	uxScale := dw / (cx1 - cx0)
	uyScale := dh / (cy1 - cy0)
	a, b := ta*uxScale, tb*uyScale
	c, d := tc*uxScale, td*uyScale
	tx := ttx - (a*cx0 + b*cy0)
	ty := tty - (c*cx0 + d*cy0)
	if !finite64(a, b, c, d, tx, ty) {
		return
	}
	cache := p.ensurePathCache()
	cacheKey := pathKeyBit | affineImageKey(vis, ttx, tty, a, b, c, d, key, ver, cx0, cy0, cx1, cy1, filter, p.clipPolys)&(pathKeyBit-1)
	e := cache.get(cacheKey)
	if e == nil {
		sprites := []paint.AffineSprite{{
			RGBA:          rgba,
			Color:         scene.Color{A: 1},
			A:             a,
			B:             b,
			C:             c,
			D:             d,
			TX:            tx,
			TY:            ty,
			Source:        scene.Rect{X: float32(cx0), Y: float32(cy0), W: float32(cx1 - cx0), H: float32(cy1 - cy0)},
			ClampToSource: true,
			Nearest:       filter == FilterNearest,
		}}
		out, origin := paint.RasterizeSpritesClipped(sprites, vis, p.clipPolys)
		if out != nil {
			cache.rasters++
			if !p.pipe.verifyOnly {
				p.pipe.counters.PathRasterizations++
			}
		}
		e = cache.put(&pathEntry{key: cacheKey, img: out, off: origin.Sub(vis.Min)})
	}
	if e.img == nil {
		return
	}
	at := vis.Min.Add(e.off)
	p.emitImage(scene.Image{
		Bounds:  scene.Rect{X: float32(at.X), Y: float32(at.Y), W: float32(e.img.Rect.Dx()), H: float32(e.img.Rect.Dy())},
		Src:     e.img,
		Key:     cacheKey,
		Opacity: p.opacity,
	})
}

func canvasWouldPaint(n *RenderNode) bool {
	return n != nil &&
		n.kind == kindCanvas &&
		n.flags&(flagDead|flagHidden|flagRedacted) == 0 &&
		n.cold != nil &&
		n.cold.canvas != nil &&
		n.cold.canvas.paintFn != nil &&
		!n.bounds.Empty()
}

func canvasVisibleInClip(n *RenderNode) bool {
	clip := n.clipRect
	if es, er, active := nodeVisualEffect(n); active {
		clip = unmapRectByEffect(n, es, er, clip)
	}
	return !n.bounds.Intersect(clip).Empty()
}

func (p *framePipeline) paintCanvasNode(sc *scene.Scene, n *RenderNode, th *Theme, _ Rect, scale float32) {
	if n.flags&flagRedacted != 0 {
		if !p.verifyOnly && n.cold != nil && n.cold.canvas != nil && n.cold.canvas.sub != nil {
			n.cold.canvas.sub.clearDeps()
		}
		return
	}
	if !canvasWouldPaint(n) {
		return
	}
	prevXF := sc.Transform()
	if toSceneRect(n.bounds).Intersect(sc.CurrentClip()).Empty() {
		return
	}
	sc.PushClip(toSceneRect(n.bounds))
	sc.SetTransform(scene.Identity)
	defer func() {
		sc.SetTransform(prevXF)
		sc.PopClip()
	}()

	cc := n.cold.canvas
	effScale := prevXF.Scale
	if !(effScale > 0) || !isFinite(effScale) {
		effScale = normalizeScale(scale)
	}

	if !p.verifyOnly && p.pendingCheckPanic != nil && p.pendingCheckPanic.nodeID == n.id {
		err := p.pendingCheckPanic.err
		p.pendingCheckPanic = nil
		if p.verifyIncremental && p.oracle != nil && p.oracle.tape != nil && !p.oracle.tape.replayOnly {
			sig := makeCanvasPaintInputSig(n, sc.CurrentClip(), prevXF, cc.textStyle, effScale, th)
			p.oracle.tape.recordCanvas(canonicalPathOfNode(n), &canvasSceneRecording{
				inputSig: sig,
				panicVal: err,
			})
		}
		panic(err)
	}

	if p.verifyOnly {
		sig := makeCanvasPaintInputSig(n, sc.CurrentClip(), prevXF, cc.textStyle, effScale, th)
		p.replayCanvasRecording(sc, n, canonicalPathOfNode(n), sig)
		return
	}

	p.executeCanvasPaint(sc, n, cc, th, prevXF, effScale)
}

func makeCanvasPaintInputSig(n *RenderNode, clip scene.Rect, xf scene.Transform, ts canvasTextStyle, scale float32, th *Theme) canvasPaintInputSig {
	var themeVal Theme
	hasTheme := th != nil
	if hasTheme {
		themeVal = *th
	}
	return canvasPaintInputSig{
		bounds:    n.bounds,
		clip:      clip,
		xf:        xf,
		textStyle: ts,
		scale:     scale,
		theme:     themeVal,
		hasTheme:  hasTheme,
	}
}

func (p *framePipeline) executeCanvasPaint(
	sc *scene.Scene,
	n *RenderNode,
	cc *canvasCold,
	th *Theme,
	prevXF scene.Transform,
	effScale float32,
) {
	if cc.sub == nil {
		cc.sub = &nodeSubscriber{
			tree:   p.tree,
			nodeID: n.id,
			kind:   subCanvas,
			state:  computedDirty,
		}
	}
	rec := cc.sub.beginRecord()
	var sceneRec *canvasSceneRecording
	var nodePath string
	curMode := p.effectiveMotionMode()
	curEpoch := p.effectiveMotionEpoch()
	if p.verifyIncremental && p.oracle != nil && p.oracle.tape != nil && !p.oracle.tape.replayOnly {
		sig := makeCanvasPaintInputSig(n, sc.CurrentClip(), prevXF, cc.textStyle, effScale, th)
		sceneRec = &canvasSceneRecording{
			inputSig:    sig,
			now:         p.now,
			motionMode:  curMode,
			motionEpoch: curEpoch,
		}
		nodePath = canonicalPathOfNode(n)
	}

	painter := &cc.painter
	painter.pipe = p
	painter.sc = sc
	painter.win = p.win
	painter.tree = p.tree
	painter.app = p.tree.app
	painter.node = n
	painter.readTarget = rec
	painter.theme = th
	painter.rec = sceneRec
	painter.now = p.now
	painter.motionModeVal = curMode
	painter.motionEpochVal = curEpoch
	painter.opacity = 1
	painter.scale = effScale
	painter.origX = float64(n.bounds.X)*float64(effScale) + float64(prevXF.X)
	painter.origY = float64(n.bounds.Y)*float64(effScale) + float64(prevXF.Y)
	painter.ctm = affine2D{a: 1, d: 1}
	painter.stackLen = 0
	painter.stackOverflow = painter.stackOverflow[:0]
	painter.clipPolys = painter.clipPolys[:0]

	completed := false
	defer func() {
		painter.resetAfterPaint()
		if completed {
			return
		}
		cc.sub.abortRecord()
		if r := recover(); r != nil {
			if !isUncatchablePanic(r) && sceneRec != nil {
				sceneRec.panicVal = r
				p.oracle.tape.recordCanvas(nodePath, sceneRec)
			}
			panic(r)
		}
	}()

	cc.paintFn(painter)
	completed = true

	p.pendingCanvasSubLog = append(p.pendingCanvasSubLog, cc.sub)
	p.pendingDrawnCanvasLog = append(p.pendingDrawnCanvasLog, n.id)
	if rec.stillMoving {
		p.pendingCanvasAnimLog = append(p.pendingCanvasAnimLog, n.id)
	}
	if !rec.delayWakeAt.IsZero() {
		p.pendingCanvasDelayLog = append(p.pendingCanvasDelayLog, canvasDelayEntry{id: n.id, at: rec.delayWakeAt})
	}
	if sceneRec != nil {
		if len(rec.reads) > 0 {
			sceneRec.deps = slices.Clone(rec.reads)
		}
		sceneRec.stillMoving = rec.stillMoving
		sceneRec.delayWakeAt = rec.delayWakeAt
		p.oracle.tape.recordCanvas(nodePath, sceneRec)
		p.pendingCanvasRecordings = append(p.pendingCanvasRecordings, pendingCanvasRec{
			path: nodePath,
			rec:  sceneRec,
		})
	}
}

func (p *Painter) resetAfterPaint() {
	p.pipe = nil
	p.sc = nil
	p.win = nil
	p.tree = nil
	p.app = nil
	p.node = nil
	p.readTarget = nil
	p.theme = nil
	p.rec = nil
	p.now = time.Time{}
	p.motionModeVal = 0
	p.motionEpochVal = motionEpochState{}
	p.opacity = 0
	p.scale = 0
	p.origX = 0
	p.origY = 0
	p.ctm = affine2D{}
	p.stackLen = 0
	clear(p.stackOverflow)
	p.stackOverflow = p.stackOverflow[:0]
	clear(p.clipPolys)
	p.clipPolys = p.clipPolys[:0]
}

func (p *framePipeline) replayCanvasRecording(sc *scene.Scene, n *RenderNode, path string, sig canvasPaintInputSig) {
	if p.oracle == nil || !p.oracle.canvasRecordingEnabled {
		panic(oracleCanvasRecordingDisabledError{path: path})
	}
	var rec *canvasSceneRecording
	fromCommitted := p.oracle.tape == nil || !p.oracle.tape.canvasDidPaint
	if !fromCommitted {
		var ok bool
		rec, ok = p.oracle.tape.consumeCanvas(path)
		if !ok {
			panic(mismatchf("missing recorded canvas execution for %q", path))
		}
	} else {
		var ok bool
		rec, ok = p.oracle.committedCanvas[path]
		if !ok {
			panic(mismatchf("missing committed canvas recording for %q", path))
		}
		if p.oracle.committedUsed == nil {
			p.oracle.committedUsed = make(map[string]struct{}, len(p.oracle.committedCanvas))
		}
		p.oracle.committedUsed[path] = struct{}{}
	}
	if !rec.inputSig.equals(sig) {
		panic(mismatchf("canvas %q input signature mismatch", path))
	}
	if fromCommitted {
		p.verifyCommittedCanvasDynamicInputs(path, rec)
	}
	if rec.panicVal != nil {
		panic(rec.panicVal)
	}
	replayCanvasOps(sc, rec)
	if rec.stillMoving {
		p.pendingCanvasAnimLog = append(p.pendingCanvasAnimLog, n.id)
	}
	if !rec.delayWakeAt.IsZero() {
		p.pendingCanvasDelayLog = append(p.pendingCanvasDelayLog, canvasDelayEntry{id: n.id, at: rec.delayWakeAt})
	}
}

func (p *framePipeline) verifyCommittedCanvasDynamicInputs(path string, rec *canvasSceneRecording) {
	vrc := p.oracle.vrc
	for _, dep := range rec.deps {
		curVer := dep.dep.depPeekVersionReadOnly(vrc)
		if curVer != dep.version {
			panic(mismatchf("committed canvas %q reactive dependency version drifted: recorded=%d current=%d", path, dep.version, curVer))
		}
	}
	for _, imgRec := range rec.images {
		deliveredVer, ok := p.oracle.deliveredImageVer(imgRec.buf)
		if (imgRec.key != 0 && !ok) || deliveredVer > imgRec.ver {
			panic(mismatchf("committed canvas %q ImageBuffer drifted: recorded=(%d,%d) delivered=%d present=%v", path, imgRec.key, imgRec.ver, deliveredVer, ok))
		}
	}
	if rec.stillMoving && !p.now.Equal(rec.now) {
		panic(mismatchf("committed canvas %q frame clock drifted: recorded=%v current=%v", path, rec.now, p.now))
	}
	if !rec.delayWakeAt.IsZero() && !p.now.Before(rec.delayWakeAt) {
		panic(mismatchf("committed canvas %q delay wake reached: wakeAt=%v current=%v", path, rec.delayWakeAt, p.now))
	}
	if rec.stillMoving || !rec.delayWakeAt.IsZero() {
		if rec.motionMode != p.effectiveMotionMode() {
			panic(mismatchf("committed canvas %q motion mode drifted: recorded=%v current=%v", path, rec.motionMode, p.effectiveMotionMode()))
		}
		if rec.motionEpoch != p.effectiveMotionEpoch() {
			panic(mismatchf("committed canvas %q motion epoch drifted: recorded=%+v current=%+v", path, rec.motionEpoch, p.effectiveMotionEpoch()))
		}
	}
}

func replayCanvasOps(sc *scene.Scene, rec *canvasSceneRecording) {
	for i := range rec.ops {
		op := &rec.ops[i]
		switch op.kind {
		case canvasOpQuad:
			sc.AddQuad(op.quad)
		case canvasOpImage:
			sc.AddImage(op.img)
		case canvasOpMask:
			sc.AddMask(op.mask)
		case canvasOpGradMask:
			sc.AddGradMask(op.gradMask)
		case canvasOpGlyphs:
			sc.AddGlyphs(rec.glyphs[op.glyphStart : op.glyphStart+op.glyphLen])
		case canvasOpPushClip:
			sc.PushClip(op.clipRect)
		case canvasOpPopClip:
			sc.PopClip()
		case canvasOpPushLayer:
			sc.PushLayer(op.layer)
		case canvasOpPopLayer:
			sc.PopLayer()
		case canvasOpSetTransform:
			sc.SetTransform(op.transform)
		}
	}
}
