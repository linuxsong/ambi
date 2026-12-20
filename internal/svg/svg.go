package svg

import (
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"image"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/linuxsong/ambi/internal/paint"
	"github.com/linuxsong/ambi/internal/scene"
)

// Default parsing safety bounds for static SVG vector icons (ADR-068 §4.4.3).
const (
	DefaultMaxBytes        = 512 << 10 // 512 KiB
	DefaultMaxElements     = 4096
	DefaultMaxDepth        = 32
	DefaultMaxPathCommands = 8192
	maxDashArrayItems      = 256

	// defaultMaxClipRasterSteps caps per-rasterization clip mask evaluation
	// steps as a defense-in-depth bound when Options limits are relaxed.
	defaultMaxClipRasterSteps = 8192

	// defaultMaxClipMemoBytes caps total cached clip mask pixel bytes retained
	// during a single rasterization to prevent unbounded memory growth.
	defaultMaxClipMemoBytes = 16 << 20
)

var (
	ErrTooLarge     = errors.New("svg: input exceeds byte limit")
	ErrUnsafeXML    = errors.New("svg: unsafe XML declaration")
	ErrElementLimit = errors.New("svg: element count exceeds limit")
	ErrDepthLimit   = errors.New("svg: nesting depth exceeds limit")
	ErrPathLimit    = errors.New("svg: path command count exceeds limit")
	ErrInvalidSVG   = errors.New("svg: invalid SVG syntax or geometry")
)

// Options configures structural limits when parsing untrusted SVG bytes.
// Zero fields use the corresponding DefaultMax* value.
type Options struct {
	MaxBytes        int
	MaxElements     int
	MaxDepth        int
	MaxPathCommands int
}

func (o Options) withDefaults() Options {
	if o.MaxBytes <= 0 {
		o.MaxBytes = DefaultMaxBytes
	}
	if o.MaxElements <= 0 {
		o.MaxElements = DefaultMaxElements
	}
	if o.MaxDepth <= 0 {
		o.MaxDepth = DefaultMaxDepth
	}
	if o.MaxPathCommands <= 0 {
		o.MaxPathCommands = DefaultMaxPathCommands
	}
	return o
}

// Vector is an immutable compiled representation of a static SVG subset.
type Vector struct {
	Width            float32
	Height           float32
	ViewBox          [4]float64
	HasViewBox       bool
	Align            aspectAlign
	Slice            bool
	UsesCurrentColor bool
	root             renderNode
}

type aspectAlign uint8

const (
	alignXMidYMid aspectAlign = iota
	alignNone
	alignXMinYMin
	alignXMidYMin
	alignXMaxYMin
	alignXMinYMid
	alignXMaxYMid
	alignXMinYMax
	alignXMidYMax
	alignXMaxYMax
)

type svgStyle struct {
	hasColor         bool
	color            scene.Color
	opacity          float64
	fill             paintSpec
	fillOpacity      float64
	fillRule         paint.FillRule
	clipRule         paint.FillRule
	stroke           paintSpec
	strokeWidth      float64
	strokeOpacity    float64
	strokeCap        paint.Cap
	strokeJoin       paint.Join
	strokeMiterLimit float64
	strokeDash       []float64
	strokeDashOffset float64
	hidden           bool
	overflowClip     bool
}

func defaultSVGStyle() svgStyle {
	return svgStyle{
		color:            scene.Color{A: 1},
		opacity:          1,
		fill:             defaultFillPaint,
		fillOpacity:      1,
		fillRule:         paint.FillNonZero,
		clipRule:         paint.FillNonZero,
		stroke:           paintSpec{kind: paintNone},
		strokeWidth:      1,
		strokeOpacity:    1,
		strokeCap:        paint.CapButt,
		strokeJoin:       paint.JoinMiter,
		strokeMiterLimit: paint.MiterLimit,
		overflowClip:     false,
	}
}

type renderNode struct {
	opacity  float64
	children []*renderNode
	leaf     *shapeLeaf
	clip     *compiledClip
}

type shapeLeaf struct {
	geom             geometry
	mat              matrix
	hasFill          bool
	fillSpec         paintSpec
	fillOpacity      float64
	fillRule         paint.FillRule
	hasStroke        bool
	strokeSpec       paintSpec
	strokeOpacity    float64
	strokeWidth      float64
	strokeCap        paint.Cap
	strokeJoin       paint.Join
	strokeMiterLimit float64
	strokeDash       []float64
	strokeDashOffset float64
}

type clipShape struct {
	geom     geometry
	mat      matrix
	fillRule paint.FillRule
}

// compiledClip represents a union of shapes and child groups intersected with an
// optional parent clip: ((union(shapes) | union(groups)) & parent).
// shared is true only for clips produced from <clipPath> definitions that may
// be reused across nodes; one-shot clips such as viewportClipRect leave
// shared false and never enter the per-rasterization mask memo.
type compiledClip struct {
	shapes []clipShape
	groups []*compiledClip
	parent *compiledClip
	shared bool
}

func (c *compiledClip) isEmpty() bool {
	return c == nil || (len(c.shapes) == 0 && len(c.groups) == 0)
}

func (c *compiledClip) appendFrom(other *compiledClip) {
	if other == nil {
		return
	}
	c.shapes = append(c.shapes, other.shapes...)
	c.groups = append(c.groups, other.groups...)
}

type xmlElem struct {
	tag       string
	id        string
	classAttr string
	attrs     map[string]string
	inlineCSS string
	href      string
	xlinkHref string
	parent    *xmlElem
	children  []*xmlElem

	cachedDash        []float64
	cachedDashDiag    float64
	attrsResolved     bool
	cachedClipRule    paint.FillRule
	hasCachedClipRule bool
	hasCachedPath     bool
	cachedGeom        geometry
	cachedCmds        int
}

type svgAST struct {
	root            *xmlElem
	idMap           map[string]*xmlElem
	styleTexts      []string
	rawElementCount int
}

// Parse parses data using the default SVG icon safety limits.
func Parse(data []byte) (*Vector, error) {
	return ParseWithOptions(data, Options{})
}

// ParseWithOptions parses data enforcing the bounds specified in opts.
func ParseWithOptions(data []byte, opts Options) (vec *Vector, err error) {
	defer func() {
		if r := recover(); r != nil {
			vec = nil
			err = fmt.Errorf("%w: internal parser panic: %v", ErrInvalidSVG, r)
		}
	}()

	opts = opts.withDefaults()
	if len(data) > opts.MaxBytes {
		return nil, fmt.Errorf("%w: %d bytes > %d", ErrTooLarge, len(data), opts.MaxBytes)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, fmt.Errorf("%w: empty SVG input", ErrInvalidSVG)
	}

	ast, err := parseXMLAST(data, opts)
	if err != nil {
		return nil, err
	}
	return compileAST(ast, opts)
}

func parseXMLAST(data []byte, opts Options) (*svgAST, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = true
	dec.Entity = map[string]string{}

	type parseFrame struct {
		elem       *xmlElem
		skipSubtre bool
		inStyle    bool
		styleBuf   strings.Builder
	}

	ast := &svgAST{
		idMap: make(map[string]*xmlElem),
	}
	var stack []parseFrame

	for {
		tok, tokErr := dec.Token()
		if tokErr == io.EOF {
			break
		}
		if tokErr != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidSVG, tokErr)
		}

		switch t := tok.(type) {
		case xml.Directive:
			_ = t
			return nil, fmt.Errorf("%w: XML directive is forbidden", ErrUnsafeXML)

		case xml.CharData:
			if len(stack) > 0 && stack[len(stack)-1].inStyle {
				stack[len(stack)-1].styleBuf.Write(t)
			}

		case xml.StartElement:
			ast.rawElementCount++
			if ast.rawElementCount > opts.MaxElements {
				return nil, fmt.Errorf("%w: exceeded %d elements", ErrElementLimit, opts.MaxElements)
			}
			depth := len(stack) + 1
			if depth > opts.MaxDepth {
				return nil, fmt.Errorf("%w: exceeded depth %d", ErrDepthLimit, opts.MaxDepth)
			}

			local := strings.ToLower(t.Name.Local)
			if len(stack) == 0 {
				if local != "svg" {
					return nil, fmt.Errorf("%w: root element must be <svg>, got <%s>", ErrInvalidSVG, t.Name.Local)
				}
				el := buildXMLElem(local, t.Attr)
				if el.id != "" && ast.idMap[el.id] == nil {
					ast.idMap[el.id] = el
				}
				ast.root = el
				stack = append(stack, parseFrame{elem: el})
				continue
			}

			parent := &stack[len(stack)-1]
			if parent.skipSubtre || parent.inStyle || isSkippedMetadataTag(local) {
				stack = append(stack, parseFrame{skipSubtre: true})
				continue
			}

			if local == "style" {
				collectStyle := true
				for _, a := range t.Attr {
					if strings.EqualFold(a.Name.Local, "type") {
						tp := strings.ToLower(strings.TrimSpace(a.Value))
						if tp != "" && tp != "text/css" {
							collectStyle = false
						}
					}
				}
				stack = append(stack, parseFrame{
					skipSubtre: !collectStyle,
					inStyle:    collectStyle,
				})
				continue
			}

			el := buildXMLElem(local, t.Attr)
			if el.id != "" && ast.idMap[el.id] == nil {
				ast.idMap[el.id] = el
			}
			el.parent = parent.elem
			parent.elem.children = append(parent.elem.children, el)
			stack = append(stack, parseFrame{elem: el})

		case xml.EndElement:
			if len(stack) > 0 {
				top := &stack[len(stack)-1]
				if top.inStyle {
					if txt := top.styleBuf.String(); strings.TrimSpace(txt) != "" {
						ast.styleTexts = append(ast.styleTexts, txt)
					}
				}
				stack = stack[:len(stack)-1]
			}
		}
	}

	if ast.root == nil {
		return nil, fmt.Errorf("%w: missing root <svg>", ErrInvalidSVG)
	}
	return ast, nil
}

func buildXMLElem(tag string, xmlAttrs []xml.Attr) *xmlElem {
	el := &xmlElem{
		tag:   tag,
		attrs: make(map[string]string, len(xmlAttrs)),
	}
	for _, a := range xmlAttrs {
		k := strings.ToLower(a.Name.Local)
		switch {
		case k == "id":
			el.id = a.Value
		case k == "class":
			el.classAttr = a.Value
		case k == "style":
			el.inlineCSS = a.Value
		case k == "xlink:href" || (k == "href" && a.Name.Space != ""):
			el.xlinkHref = a.Value
		case k == "href":
			el.href = a.Value
		default:
			el.attrs[k] = a.Value
		}
	}
	return el
}

func isSkippedMetadataTag(local string) bool {
	switch local {
	case "title", "desc", "metadata", "script", "foreignobject",
		"mask", "pattern", "lineargradient", "radialgradient", "filter", "view":
		return true
	default:
		return false
	}
}

func isDefinitionContainerTag(local string) bool {
	switch local {
	case "defs", "symbol", "clippath", "style":
		return true
	default:
		return false
	}
}

func isReusableTag(local string) bool {
	switch local {
	case "g", "svg", "symbol", "use", "path", "rect", "circle", "ellipse", "line", "polyline", "polygon":
		return true
	default:
		return false
	}
}

type compiledClipCacheKey struct {
	clipID    string
	clipUnits string
	baseMat   matrix
	parentMat matrix
	extVPW    float64
	extVPH    float64
}

type compiledClipCacheEntry struct {
	clip          *compiledClip
	empty         bool
	childElems    int
	childPathCmds int
	maxRelDepth   int
	useIDs        []string
}

type clipCompileRecorder struct {
	entryDepth    int
	startElems    int
	startPathCmds int
	maxDepth      int
	useIDs        []string
}

type compileCtx struct {
	opts          Options
	ast           *svgAST
	css           *cssIndex
	vec           *Vector
	viewportW     float64
	viewportH     float64
	elementCount  int
	pathCmds      int
	useStack      []string
	clipStack     []string
	clipCache     map[compiledClipCacheKey]compiledClipCacheEntry
	clipRecorders []*clipCompileRecorder
}

func (c *compileCtx) recordDepth(depth int) {
	for _, rec := range c.clipRecorders {
		if depth > rec.maxDepth {
			rec.maxDepth = depth
		}
	}
}

func (c *compileCtx) recordUseID(id string) {
	if id == "" || len(c.clipRecorders) == 0 {
		return
	}
	for _, rec := range c.clipRecorders {
		if !slices.Contains(rec.useIDs, id) {
			rec.useIDs = append(rec.useIDs, id)
		}
	}
}

func (c *compileCtx) firstCyclicUseID(ids []string) (string, bool) {
	if len(ids) == 0 || len(c.useStack) == 0 {
		return "", false
	}
	for _, id := range ids {
		if slices.Contains(c.useStack, id) {
			return id, true
		}
	}
	return "", false
}

func (c *compileCtx) incElement() error {
	c.elementCount++
	if c.elementCount > c.opts.MaxElements {
		return fmt.Errorf("%w: exceeded %d elements", ErrElementLimit, c.opts.MaxElements)
	}
	return nil
}

func (c *compileCtx) addPathCmds(n int) error {
	c.pathCmds += n
	if c.pathCmds > c.opts.MaxPathCommands {
		return fmt.Errorf("%w: exceeded %d commands", ErrPathLimit, c.opts.MaxPathCommands)
	}
	return nil
}

func (c *compileCtx) checkDepth(depth int) error {
	if depth > c.opts.MaxDepth {
		return fmt.Errorf("%w: exceeded depth %d", ErrDepthLimit, c.opts.MaxDepth)
	}
	c.recordDepth(depth)
	return nil
}

func (c *compileCtx) pushViewport(w, h float64) (float64, float64) {
	ow, oh := c.viewportW, c.viewportH
	c.viewportW, c.viewportH = w, h
	return ow, oh
}

func (c *compileCtx) restoreViewport(w, h float64) {
	c.viewportW, c.viewportH = w, h
}

func viewportDiagSize(w, h float64) float64 {
	if w == h {
		return w
	}
	return math.Hypot(w, h) / math.Sqrt2
}

func (c *compileCtx) viewportDiag() float64 {
	return viewportDiagSize(c.viewportW, c.viewportH)
}

func isViewportElement(tag string) bool {
	return tag == "svg" || tag == "symbol"
}

func (c *compileCtx) resolveElemAttrs(el *xmlElem) map[string]string {
	// Only the local cascade is fixed. Inheritance and lengths depend on the use site.
	if el.attrsResolved {
		return el.attrs
	}
	attrs := el.attrs
	impSet := c.css.apply(attrs, el.tag, el.id, el.classAttr)
	if el.inlineCSS != "" {
		decls, _ := parseCSSDeclarations(stripCSSComments(el.inlineCSS), 0, false)
		for _, d := range decls {
			if d.important || !impSet[d.prop] {
				attrs[d.prop] = d.val
			}
		}
	}
	el.attrsResolved = true
	return attrs
}

func compileAST(ast *svgAST, opts Options) (*Vector, error) {
	var rules []cssRule
	count := 0
	for _, txt := range ast.styleTexts {
		parsed, nextCount, err := parseStyleSheet(txt, count)
		if err != nil {
			return nil, err
		}
		rules = append(rules, parsed...)
		count = nextCount
	}

	ctx := &compileCtx{
		opts:         opts,
		ast:          ast,
		css:          buildCSSIndex(rules),
		elementCount: ast.rawElementCount,
	}

	rootAttrs := ctx.resolveElemAttrs(ast.root)
	v, rootNode, baseStyle, baseMat, vpW, vpH, dispNone, err := parseRootSVG(ast.root, rootAttrs)
	if err != nil {
		return nil, err
	}
	ctx.vec = v
	ctx.viewportW = vpW
	ctx.viewportH = vpH
	v.root = *rootNode
	if dispNone {
		return v, nil
	}

	// Prevent self-referential <use> targeting the root <svg> if it has an id.
	if ast.root.id != "" {
		ctx.useStack = append(ctx.useStack, ast.root.id)
	}

	for _, child := range ast.root.children {
		if isDefinitionContainerTag(child.tag) {
			continue
		}
		if err := ctx.compileElement(child, &v.root, baseStyle, baseMat, 2, false); err != nil {
			return nil, err
		}
	}

	if clipRef, ok := rootAttrs["clip-path"]; ok {
		clip, empty, err := ctx.resolveClipAttr(clipRef, baseMat, 2, func() (float64, float64, float64, float64, bool) {
			return subtreeLocalBounds(&v.root, baseMat)
		})
		if err != nil {
			return nil, err
		}
		if empty {
			v.root.children = nil
		} else {
			v.root.clip = clip
		}
	}

	return v, nil
}

func (c *compileCtx) compileElement(el *xmlElem, parentNode *renderNode, parentStyle svgStyle, parentMat matrix, depth int, countElem bool) error {
	if err := c.checkDepth(depth); err != nil {
		return err
	}
	if countElem {
		if err := c.incElement(); err != nil {
			return err
		}
	}

	attrs := c.resolveElemAttrs(el)
	st, mat, nodeOp, dispNone, err := el.deriveElementStyle(attrs, parentStyle, parentMat, c.viewportDiag())
	if err != nil {
		return err
	}
	if dispNone {
		return nil
	}

	switch el.tag {
	case "g", "svg":
		var vp viewportMapping
		isNestedSVG := el.tag == "svg"
		childMat := mat
		childVPW, childVPH := c.viewportW, c.viewportH
		if isNestedSVG {
			var ok bool
			vp, ok, err = c.viewportMatrix(el.tag, attrs, nil, mat)
			if err != nil {
				return err
			}
			if !ok {
				return nil
			}
			childMat = vp.childMat
			childVPW, childVPH = vp.childVPW, vp.childVPH
		}
		grp := &renderNode{opacity: nodeOp}
		origVPW, origVPH := c.pushViewport(childVPW, childVPH)
		for _, child := range el.children {
			if isDefinitionContainerTag(child.tag) {
				continue
			}
			if err := c.compileElement(child, grp, st, childMat, depth+1, countElem); err != nil {
				c.restoreViewport(origVPW, origVPH)
				return err
			}
		}
		c.restoreViewport(origVPW, origVPH)
		var clip *compiledClip
		if clipRef, ok := attrs["clip-path"]; ok {
			var empty bool
			clip, empty, err = c.resolveClipAttr(clipRef, mat, depth+1, func() (float64, float64, float64, float64, bool) {
				return subtreeLocalBounds(grp, mat)
			})
			if err != nil {
				return err
			}
			if empty {
				return nil
			}
		}
		if isNestedSVG && len(grp.children) > 0 && st.overflowClip {
			clip = viewportClipRect(vp.vpMat, vp.vpW, vp.vpH, clip)
		}
		grp.clip = clip
		parentNode.children = append(parentNode.children, grp)
		return nil

	case "use":
		return c.compileUse(el, attrs, parentNode, st, mat, nodeOp, depth)

	case "path", "rect", "circle", "ellipse", "line", "polyline", "polygon":
		if st.hidden || nodeOp <= 0 {
			return nil
		}
		leaf, err := c.buildElemShapeLeaf(el, attrs, st, mat)
		if err != nil {
			return err
		}
		if leaf == nil {
			return nil
		}
		var clip *compiledClip
		if clipRef, ok := attrs["clip-path"]; ok {
			var empty bool
			clip, empty, err = c.resolveClipAttr(clipRef, mat, depth+1, func() (float64, float64, float64, float64, bool) {
				minX, minY, maxX, maxY, ok := leaf.geom.tightBounds(identityMatrix())
				if !ok {
					return 0, 0, 0, 0, false
				}
				return minX, minY, maxX - minX, maxY - minY, true
			})
			if err != nil {
				return err
			}
			if empty {
				return nil
			}
		}
		if (leaf.hasFill && leaf.fillSpec.kind == paintCurrentColor) ||
			(leaf.hasStroke && leaf.strokeSpec.kind == paintCurrentColor) {
			c.vec.UsesCurrentColor = true
		}
		parentNode.children = append(parentNode.children, &renderNode{
			opacity: nodeOp,
			leaf:    leaf,
			clip:    clip,
		})
		return nil

	default:
		return nil
	}
}

type viewportMapping struct {
	vpMat    matrix
	childMat matrix
	vpW      float64
	vpH      float64
	childVPW float64
	childVPH float64
}

func (c *compileCtx) viewportMatrix(tag string, attrs, useAttrs map[string]string, mat matrix) (viewportMapping, bool, error) {
	label := "symbol viewBox"
	if tag == "svg" {
		// The target's own position is in addition to the <use> translation.
		x, err := optLengthRef(attrs, "x", 0, c.viewportW)
		if err != nil {
			return viewportMapping{}, false, err
		}
		y, err := optLengthRef(attrs, "y", 0, c.viewportH)
		if err != nil {
			return viewportMapping{}, false, err
		}
		mat = mat.mul(matrix{1, 0, 0, 1, x, y})
		label = "viewBox"
	}
	w, err := resolveUseDimension(useAttrs, attrs, "width", c.viewportW)
	if err != nil {
		return viewportMapping{}, false, err
	}
	h, err := resolveUseDimension(useAttrs, attrs, "height", c.viewportH)
	if err != nil {
		return viewportMapping{}, false, err
	}
	return applyViewportViewBox(attrs, mat, w, h, label)
}

func applyViewportViewBox(attrs map[string]string, vpMat matrix, w, h float64, errLabel string) (viewportMapping, bool, error) {
	vbStr, hasVB := attrs["viewbox"]
	if !hasVB {
		if !(w > 0 && h > 0) {
			return viewportMapping{}, false, nil
		}
		return viewportMapping{
			vpMat:    vpMat,
			childMat: vpMat,
			vpW:      w,
			vpH:      h,
			childVPW: w,
			childVPH: h,
		}, true, nil
	}
	nums, err := parseFloatList(vbStr)
	if err != nil || len(nums) != 4 || nums[2] < 0 || nums[3] < 0 {
		return viewportMapping{}, false, fmt.Errorf("%w: invalid %s %q", ErrInvalidSVG, errLabel, vbStr)
	}
	if nums[2] == 0 || nums[3] == 0 || !(w > 0 && h > 0) {
		return viewportMapping{}, false, nil
	}
	align, slice := alignXMidYMid, false
	if par, ok := attrs["preserveaspectratio"]; ok {
		align, slice, err = parsePreserveAspectRatio(par)
		if err != nil {
			return viewportMapping{}, false, err
		}
	}
	vbMat, ok := computeViewBoxMatrix(nums[0], nums[1], nums[2], nums[3], 0, 0, w, h, align, slice, false)
	if !ok {
		return viewportMapping{}, false, nil
	}
	return viewportMapping{
		vpMat:    vpMat,
		childMat: vpMat.mul(vbMat),
		vpW:      w,
		vpH:      h,
		childVPW: nums[2],
		childVPH: nums[3],
	}, true, nil
}

func viewportClipRect(vpMat matrix, w, h float64, outer *compiledClip) *compiledClip {
	if !(w > 0 && h > 0) {
		return outer
	}
	return &compiledClip{
		shapes: []clipShape{{
			geom:     buildRectGeometry(0, 0, w, h, 0, 0),
			mat:      vpMat,
			fillRule: paint.FillNonZero,
		}},
		parent: outer,
	}
}

func parseOverflowClip(raw string) (clip bool, isInherit bool, ok bool) {
	s := strings.TrimSpace(raw)
	switch {
	case asciiEqualFold(s, "visible"), asciiEqualFold(s, "auto"):
		return false, false, true
	case asciiEqualFold(s, "hidden"), asciiEqualFold(s, "scroll"), asciiEqualFold(s, "clip"):
		return true, false, true
	case asciiEqualFold(s, "inherit"):
		return false, true, true
	default:
		return false, false, false
	}
}

func (c *compileCtx) resolveUseHref(el *xmlElem) (string, bool, error) {
	raw := el.href
	if raw == "" {
		raw = el.xlinkHref
	}
	return parseLocalHashRef(raw)
}

func (c *compileCtx) pushUseID(id string) error {
	for _, active := range c.useStack {
		if active == id {
			return fmt.Errorf("%w: cyclic <use> reference #%s", ErrInvalidSVG, id)
		}
	}
	c.useStack = append(c.useStack, id)
	c.recordUseID(id)
	return nil
}

func (c *compileCtx) popUseID() {
	if len(c.useStack) > 0 {
		c.useStack = c.useStack[:len(c.useStack)-1]
	}
}

func (c *compileCtx) compileUse(el *xmlElem, attrs map[string]string, parentNode *renderNode, useStyle svgStyle, useMat matrix, useOp float64, depth int) error {
	refID, ok, err := c.resolveUseHref(el)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	target := c.ast.idMap[refID]
	if target == nil || !isReusableTag(target.tag) {
		return nil
	}
	if err := c.pushUseID(refID); err != nil {
		return err
	}
	defer c.popUseID()

	x, err := optLengthRef(attrs, "x", 0, c.viewportW)
	if err != nil {
		return err
	}
	y, err := optLengthRef(attrs, "y", 0, c.viewportH)
	if err != nil {
		return err
	}
	instMat := useMat
	if x != 0 || y != 0 {
		instMat = instMat.mul(matrix{1, 0, 0, 1, x, y})
	}

	useGrp := &renderNode{opacity: useOp}
	if isViewportElement(target.tag) {
		if err := c.compileViewportUse(target, attrs, useGrp, useStyle, instMat, depth+1); err != nil {
			return err
		}
	} else {
		if err := c.compileElement(target, useGrp, useStyle, instMat, depth+1, true); err != nil {
			return err
		}
	}

	if clipRef, hasClip := attrs["clip-path"]; hasClip {
		clip, empty, err := c.resolveClipAttr(clipRef, instMat, depth+1, func() (float64, float64, float64, float64, bool) {
			return subtreeLocalBounds(useGrp, instMat)
		})
		if err != nil {
			return err
		}
		if empty {
			return nil
		}
		useGrp.clip = clip
	}

	if len(useGrp.children) > 0 || useGrp.leaf != nil {
		if useGrp.opacity == 1 && useGrp.clip == nil && len(useGrp.children) == 1 {
			parentNode.children = append(parentNode.children, useGrp.children[0])
		} else {
			parentNode.children = append(parentNode.children, useGrp)
		}
	}
	return nil
}

func (c *compileCtx) compileViewportUse(target *xmlElem, useAttrs map[string]string, parentNode *renderNode, useStyle svgStyle, instMat matrix, depth int) error {
	if err := c.checkDepth(depth); err != nil {
		return err
	}
	if err := c.incElement(); err != nil {
		return err
	}
	attrs := c.resolveElemAttrs(target)
	st, mat, nodeOp, dispNone, err := target.deriveElementStyle(attrs, useStyle, instMat, c.viewportDiag())
	if err != nil {
		return err
	}
	if dispNone {
		return nil
	}

	vp, ok, err := c.viewportMatrix(target.tag, attrs, useAttrs, mat)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}

	grp := &renderNode{opacity: nodeOp}
	origVPW, origVPH := c.pushViewport(vp.childVPW, vp.childVPH)
	for _, child := range target.children {
		if isDefinitionContainerTag(child.tag) {
			continue
		}
		if err := c.compileElement(child, grp, st, vp.childMat, depth+1, true); err != nil {
			c.restoreViewport(origVPW, origVPH)
			return err
		}
	}
	c.restoreViewport(origVPW, origVPH)
	var clip *compiledClip
	if clipRef, ok := attrs["clip-path"]; ok {
		var empty bool
		clip, empty, err = c.resolveClipAttr(clipRef, mat, depth+1, func() (float64, float64, float64, float64, bool) {
			return subtreeLocalBounds(grp, mat)
		})
		if err != nil {
			return err
		}
		if empty {
			return nil
		}
	}
	if len(grp.children) > 0 {
		if st.overflowClip {
			clip = viewportClipRect(vp.vpMat, vp.vpW, vp.vpH, clip)
		}
		grp.clip = clip
		parentNode.children = append(parentNode.children, grp)
	}
	return nil
}

func resolveUseDimension(useAttrs, attrs map[string]string, key string, viewport float64) (float64, error) {
	if raw, ok := useAttrs[key]; ok && !asciiEqualFold(strings.TrimSpace(raw), "auto") {
		v, err := parseLength(raw, viewport)
		if err != nil || v >= 0 {
			return v, err
		}
		// A negative instance dimension is invalid and does not override the target.
	}
	if raw, ok := attrs[key]; ok && !asciiEqualFold(strings.TrimSpace(raw), "auto") {
		return parseLength(raw, viewport)
	}
	return viewport, nil
}

// Clip paths inherit clip-rule from their definition tree, independently of
// the referencing element's style and transform. Resolve each ancestor once.
func (c *compileCtx) definitionClipRule(el *xmlElem) paint.FillRule {
	if el == nil {
		return paint.FillNonZero
	}
	if !el.hasCachedClipRule {
		el.cachedClipRule = clipRule(c.resolveElemAttrs(el)["clip-rule"], c.definitionClipRule(el.parent))
		el.hasCachedClipRule = true
	}
	return el.cachedClipRule
}

func (c *compileCtx) resolveClipAttr(raw string, elemMat matrix, depth int, bboxFn func() (float64, float64, float64, float64, bool)) (*compiledClip, bool, error) {
	s := strings.TrimSpace(raw)
	if s == "" || asciiEqualFold(s, "none") || asciiEqualFold(s, "inherit") {
		return nil, false, nil
	}
	clipID, ok, err := parseURLFragment(s)
	if err != nil {
		return nil, false, err
	}
	if !ok {
		return nil, false, nil
	}
	clipEl := c.ast.idMap[clipID]
	if clipEl == nil || clipEl.tag != "clippath" {
		return nil, false, nil
	}
	for _, active := range c.clipStack {
		if active == clipID {
			return nil, false, fmt.Errorf("%w: cyclic <clipPath> reference #%s", ErrInvalidSVG, clipID)
		}
	}
	if err := c.checkDepth(depth); err != nil {
		return nil, false, err
	}
	if err := c.incElement(); err != nil {
		return nil, false, err
	}
	c.clipStack = append(c.clipStack, clipID)
	defer func() {
		c.clipStack = c.clipStack[:len(c.clipStack)-1]
	}()

	clipAttrs := c.resolveElemAttrs(clipEl)
	parentStyle := defaultSVGStyle()
	parentStyle.clipRule = c.definitionClipRule(clipEl.parent)
	clipSt, clipTransformMat, _, clipDispNone, err := clipEl.deriveElementStyle(clipAttrs, parentStyle, elemMat, c.viewportDiag())
	if err != nil {
		return nil, false, err
	}
	if clipDispNone {
		return nil, true, nil
	}

	units := strings.TrimSpace(clipAttrs["clippathunits"])
	clipBaseMat := clipTransformMat
	origVPW, origVPH := c.viewportW, c.viewportH
	switch units {
	case "", "userSpaceOnUse":
	case "objectBoundingBox":
		bx, by, bw, bh, hasBBox := bboxFn()
		if !hasBBox || !(bw > 0 && bh > 0) {
			return nil, true, nil
		}
		bboxMat := matrix{bw, 0, 0, bh, bx, by}
		clipBaseMat = clipTransformMat.mul(bboxMat)
		c.viewportW, c.viewportH = 1, 1
	default:
		return nil, false, fmt.Errorf("%w: invalid clipPathUnits %q", ErrInvalidSVG, units)
	}

	cacheKey := compiledClipCacheKey{
		clipID:    clipID,
		clipUnits: units,
		baseMat:   canonicalMatrix(clipBaseMat),
		parentMat: canonicalMatrix(clipTransformMat),
		extVPW:    origVPW,
		extVPH:    origVPH,
	}
	if c.clipCache != nil {
		if cached, hit := c.clipCache[cacheKey]; hit {
			if depth+cached.maxRelDepth <= c.opts.MaxDepth &&
				c.elementCount+cached.childElems <= c.opts.MaxElements &&
				c.pathCmds+cached.childPathCmds <= c.opts.MaxPathCommands {
				if cycID, cyclic := c.firstCyclicUseID(cached.useIDs); cyclic {
					c.restoreViewport(origVPW, origVPH)
					return nil, false, fmt.Errorf("%w: cyclic <use> reference #%s", ErrInvalidSVG, cycID)
				}
				c.restoreViewport(origVPW, origVPH)
				c.elementCount += cached.childElems
				c.pathCmds += cached.childPathCmds
				c.recordDepth(depth + cached.maxRelDepth)
				for _, uid := range cached.useIDs {
					c.recordUseID(uid)
				}
				return cached.clip, cached.empty, nil
			}
		}
	}

	rec := &clipCompileRecorder{
		entryDepth:    depth,
		startElems:    c.elementCount,
		startPathCmds: c.pathCmds,
		maxDepth:      depth,
	}
	c.clipRecorders = append(c.clipRecorders, rec)
	defer func() {
		c.clipRecorders = c.clipRecorders[:len(c.clipRecorders)-1]
	}()

	out := &compiledClip{shared: true}
	for _, child := range clipEl.children {
		if err := c.collectClipChild(child, out, clipSt, clipBaseMat, depth+1); err != nil {
			c.restoreViewport(origVPW, origVPH)
			return nil, false, err
		}
	}
	c.restoreViewport(origVPW, origVPH)

	if parentRef, ok := clipAttrs["clip-path"]; ok {
		parentClip, parentEmpty, err := c.resolveClipAttr(parentRef, clipTransformMat, depth+1, func() (float64, float64, float64, float64, bool) {
			return compiledClipLocalBounds(out, clipTransformMat)
		})
		if err != nil {
			return nil, false, err
		}
		if parentEmpty || out.isEmpty() {
			c.storeClipCache(cacheKey, nil, true, rec)
			return nil, true, nil
		}
		out.parent = parentClip
	}
	if out.isEmpty() {
		c.storeClipCache(cacheKey, nil, true, rec)
		return nil, true, nil
	}
	c.storeClipCache(cacheKey, out, false, rec)
	return out, false, nil
}

func (c *compileCtx) storeClipCache(key compiledClipCacheKey, clip *compiledClip, empty bool, rec *clipCompileRecorder) {
	if c.clipCache == nil {
		c.clipCache = make(map[compiledClipCacheKey]compiledClipCacheEntry)
	}
	c.clipCache[key] = compiledClipCacheEntry{
		clip:          clip,
		empty:         empty,
		childElems:    c.elementCount - rec.startElems,
		childPathCmds: c.pathCmds - rec.startPathCmds,
		maxRelDepth:   rec.maxDepth - rec.entryDepth,
		useIDs:        rec.useIDs,
	}
}

func (c *compileCtx) collectClipChild(el *xmlElem, out *compiledClip, parentStyle svgStyle, parentMat matrix, depth int) error {
	if err := c.checkDepth(depth); err != nil {
		return err
	}
	if err := c.incElement(); err != nil {
		return err
	}

	attrs := c.resolveElemAttrs(el)
	st, mat, _, dispNone, err := el.deriveElementStyle(attrs, parentStyle, parentMat, c.viewportDiag())
	if err != nil {
		return err
	}
	// CSS Masking Level 1: display:none excludes clipping geometry, whereas
	// opacity does not discard the clipping silhouette.
	if dispNone {
		return nil
	}

	switch el.tag {
	case "g":
		targetOut := out
		_, hasClip := attrs["clip-path"]
		if hasClip {
			targetOut = &compiledClip{}
		}
		for _, child := range el.children {
			if err := c.collectClipChild(child, targetOut, st, mat, depth+1); err != nil {
				return err
			}
		}
		if hasClip {
			return c.finishClipGroup(attrs, out, targetOut, mat, depth+1)
		}
		return nil

	case "use":
		refID, ok, err := c.resolveUseHref(el)
		if err != nil {
			return err
		}
		if !ok {
			return nil
		}
		target := c.ast.idMap[refID]
		if target == nil || !isReusableTag(target.tag) {
			return nil
		}
		if err := c.pushUseID(refID); err != nil {
			return err
		}
		defer c.popUseID()

		x, err := optLengthRef(attrs, "x", 0, c.viewportW)
		if err != nil {
			return err
		}
		y, err := optLengthRef(attrs, "y", 0, c.viewportH)
		if err != nil {
			return err
		}
		instMat := mat
		if x != 0 || y != 0 {
			instMat = instMat.mul(matrix{1, 0, 0, 1, x, y})
		}
		targetOut := out
		_, hasClip := attrs["clip-path"]
		if hasClip {
			targetOut = &compiledClip{}
		}
		if isViewportElement(target.tag) {
			if err := c.collectClipViewportUse(target, attrs, targetOut, st, instMat, depth+1); err != nil {
				return err
			}
		} else {
			if err := c.collectClipChild(target, targetOut, st, instMat, depth+1); err != nil {
				return err
			}
		}
		if hasClip {
			return c.finishClipGroup(attrs, out, targetOut, instMat, depth+1)
		}
		return nil

	case "path", "rect", "circle", "ellipse", "polyline", "polygon":
		if st.hidden {
			return nil
		}
		geom, _, err := c.buildElemGeometry(el, attrs)
		if err != nil {
			return err
		}
		if geom.empty() {
			return nil
		}
		var subClip *compiledClip
		if clipRef, ok := attrs["clip-path"]; ok {
			var empty bool
			subClip, empty, err = c.resolveClipAttr(clipRef, mat, depth+1, func() (float64, float64, float64, float64, bool) {
				minX, minY, maxX, maxY, ok := geom.tightBounds(identityMatrix())
				if !ok {
					return 0, 0, 0, 0, false
				}
				return minX, minY, maxX - minX, maxY - minY, true
			})
			if err != nil {
				return err
			}
			if empty {
				return nil
			}
		}
		cs := clipShape{
			geom:     geom,
			mat:      mat,
			fillRule: st.clipRule,
		}
		if subClip != nil {
			out.groups = append(out.groups, &compiledClip{
				shapes: []clipShape{cs},
				parent: subClip,
			})
		} else {
			out.shapes = append(out.shapes, cs)
		}
		return nil

	default:
		return nil
	}
}

func (c *compileCtx) collectClipViewportUse(target *xmlElem, useAttrs map[string]string, out *compiledClip, st svgStyle, instMat matrix, depth int) error {
	if err := c.checkDepth(depth); err != nil {
		return err
	}
	if err := c.incElement(); err != nil {
		return err
	}
	attrs := c.resolveElemAttrs(target)
	targetStyle, mat, _, dispNone, err := target.deriveElementStyle(attrs, st, instMat, c.viewportDiag())
	if err != nil {
		return err
	}
	if dispNone {
		return nil
	}
	vp, ok, err := c.viewportMatrix(target.tag, attrs, useAttrs, mat)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	clipOverflow := targetStyle.overflowClip
	_, hasClip := attrs["clip-path"]
	targetOut := out
	if clipOverflow || hasClip {
		targetOut = &compiledClip{}
	}
	origVPW, origVPH := c.pushViewport(vp.childVPW, vp.childVPH)
	for _, child := range target.children {
		if isDefinitionContainerTag(child.tag) {
			continue
		}
		if err := c.collectClipChild(child, targetOut, targetStyle, vp.childMat, depth+1); err != nil {
			c.restoreViewport(origVPW, origVPH)
			return err
		}
	}
	c.restoreViewport(origVPW, origVPH)
	if !clipOverflow && !hasClip {
		return nil
	}
	var clip *compiledClip
	if hasClip {
		var empty bool
		clip, empty, err = c.resolveClipAttr(attrs["clip-path"], mat, depth+1, func() (float64, float64, float64, float64, bool) {
			return compiledClipLocalBounds(targetOut, mat)
		})
		if err != nil {
			return err
		}
		if empty {
			return nil
		}
	}
	if targetOut.isEmpty() {
		return nil
	}
	if clipOverflow {
		clip = viewportClipRect(vp.vpMat, vp.vpW, vp.vpH, clip)
	}
	if clip == nil {
		out.appendFrom(targetOut)
		return nil
	}
	targetOut.parent = clip
	out.groups = append(out.groups, targetOut)
	return nil
}

func (c *compileCtx) finishClipGroup(attrs map[string]string, out, grpOut *compiledClip, localMat matrix, clipDepth int) error {
	subClip, empty, err := c.resolveClipAttr(attrs["clip-path"], localMat, clipDepth, func() (float64, float64, float64, float64, bool) {
		return compiledClipLocalBounds(grpOut, localMat)
	})
	if err != nil {
		return err
	}
	if empty || grpOut.isEmpty() {
		return nil
	}
	if subClip == nil {
		out.appendFrom(grpOut)
		return nil
	}
	grpOut.parent = subClip
	out.groups = append(out.groups, grpOut)
	return nil
}

type boundsAccumulator struct {
	minX, minY, maxX, maxY float64
	has                    bool
}

func (b *boundsAccumulator) add(x0, y0, x1, y1 float64) {
	if !b.has {
		b.minX, b.minY, b.maxX, b.maxY = x0, y0, x1, y1
		b.has = true
		return
	}
	b.minX = min(b.minX, x0)
	b.minY = min(b.minY, y0)
	b.maxX = max(b.maxX, x1)
	b.maxY = max(b.maxY, y1)
}

func (b boundsAccumulator) rect() (float64, float64, float64, float64, bool) {
	if !b.has {
		return 0, 0, 0, 0, false
	}
	return b.minX, b.minY, b.maxX - b.minX, b.maxY - b.minY, true
}

func compiledClipLocalBounds(clip *compiledClip, baseMat matrix) (float64, float64, float64, float64, bool) {
	if clip.isEmpty() {
		return 0, 0, 0, 0, false
	}
	inv, ok := baseMat.invert()
	if !ok {
		return 0, 0, 0, 0, false
	}
	var acc boundsAccumulator
	var walk func(node *compiledClip)
	walk = func(node *compiledClip) {
		if node == nil {
			return
		}
		for i := range node.shapes {
			rel := inv.mul(node.shapes[i].mat)
			if lx0, ly0, lx1, ly1, ok := node.shapes[i].geom.tightBounds(rel); ok {
				acc.add(lx0, ly0, lx1, ly1)
			}
		}
		for _, grp := range node.groups {
			walk(grp)
		}
	}
	walk(clip)
	return acc.rect()
}

func subtreeLocalBounds(n *renderNode, baseMat matrix) (float64, float64, float64, float64, bool) {
	inv, ok := baseMat.invert()
	if !ok {
		return 0, 0, 0, 0, false
	}
	var acc boundsAccumulator
	var walk func(node *renderNode)
	walk = func(node *renderNode) {
		if node == nil || node.opacity <= 0 {
			return
		}
		if node.leaf != nil {
			rel := inv.mul(node.leaf.mat)
			if lx0, ly0, lx1, ly1, ok := node.leaf.geom.tightBounds(rel); ok {
				acc.add(lx0, ly0, lx1, ly1)
			}
		}
		for _, ch := range node.children {
			walk(ch)
		}
	}
	walk(n)
	return acc.rect()
}

func parseRootSVG(root *xmlElem, attrs map[string]string) (*Vector, *renderNode, svgStyle, matrix, float64, float64, bool, error) {
	v := &Vector{Align: alignXMidYMid}
	if wStr, ok := attrs["width"]; ok {
		w, err := parseLength(wStr, 0)
		if err == nil && w >= 0 {
			v.Width = float32(w)
		} else if err != nil && !strings.HasSuffix(strings.TrimSpace(wStr), "%") {
			return nil, nil, svgStyle{}, matrix{}, 0, 0, false, err
		}
	}
	if hStr, ok := attrs["height"]; ok {
		h, err := parseLength(hStr, 0)
		if err == nil && h >= 0 {
			v.Height = float32(h)
		} else if err != nil && !strings.HasSuffix(strings.TrimSpace(hStr), "%") {
			return nil, nil, svgStyle{}, matrix{}, 0, 0, false, err
		}
	}
	if vbStr, ok := attrs["viewbox"]; ok {
		nums, err := parseFloatList(vbStr)
		if err != nil || len(nums) != 4 || nums[2] < 0 || nums[3] < 0 {
			return nil, nil, svgStyle{}, matrix{}, 0, 0, false, fmt.Errorf("%w: invalid viewBox %q", ErrInvalidSVG, vbStr)
		}
		v.HasViewBox = true
		v.ViewBox = [4]float64(nums)
	}
	if par, ok := attrs["preserveaspectratio"]; ok {
		align, slice, err := parsePreserveAspectRatio(par)
		if err != nil {
			return nil, nil, svgStyle{}, matrix{}, 0, 0, false, err
		}
		v.Align = align
		v.Slice = slice
	}

	var vpW, vpH float64
	if v.HasViewBox {
		vpW, vpH = v.ViewBox[2], v.ViewBox[3]
	} else {
		nw, nh := v.NaturalSize()
		vpW, vpH = float64(nw), float64(nh)
	}
	st, mat, nodeOp, dispNone, err := root.deriveElementStyle(attrs, defaultSVGStyle(), identityMatrix(), viewportDiagSize(vpW, vpH))
	if err != nil {
		return nil, nil, svgStyle{}, matrix{}, 0, 0, false, err
	}
	node := &renderNode{opacity: nodeOp}
	return v, node, st, mat, vpW, vpH, dispNone, nil
}

func parsePreserveAspectRatio(s string) (aspectAlign, bool, error) {
	fields := strings.Fields(strings.TrimSpace(s))
	if len(fields) == 0 {
		return alignXMidYMid, false, nil
	}
	if fields[0] == "defer" {
		fields = fields[1:]
	}
	if len(fields) == 0 || len(fields) > 2 {
		return 0, false, fmt.Errorf("%w: invalid preserveAspectRatio %q", ErrInvalidSVG, s)
	}
	var align aspectAlign
	switch fields[0] {
	case "none":
		align = alignNone
	case "xMinYMin":
		align = alignXMinYMin
	case "xMidYMin":
		align = alignXMidYMin
	case "xMaxYMin":
		align = alignXMaxYMin
	case "xMinYMid":
		align = alignXMinYMid
	case "xMidYMid":
		align = alignXMidYMid
	case "xMaxYMid":
		align = alignXMaxYMid
	case "xMinYMax":
		align = alignXMinYMax
	case "xMidYMax":
		align = alignXMidYMax
	case "xMaxYMax":
		align = alignXMaxYMax
	default:
		return 0, false, fmt.Errorf("%w: unsupported preserveAspectRatio align %q", ErrInvalidSVG, fields[0])
	}
	slice := false
	if len(fields) == 2 {
		switch fields[1] {
		case "meet":
			slice = false
		case "slice":
			slice = true
		default:
			return 0, false, fmt.Errorf("%w: unsupported preserveAspectRatio mode %q", ErrInvalidSVG, fields[1])
		}
	}
	return align, slice, nil
}

func isCSSInherit(raw string) bool {
	return asciiEqualFold(strings.TrimSpace(raw), "inherit")
}

func clipRule(raw string, inherited paint.FillRule) paint.FillRule {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "nonzero":
		return paint.FillNonZero
	case "evenodd":
		return paint.FillEvenOdd
	}
	return inherited
}

func (el *xmlElem) deriveElementStyle(attrs map[string]string, parent svgStyle, parentMat matrix, refDiag float64) (svgStyle, matrix, float64, bool, error) {
	st := parent
	mat := parentMat
	if strings.EqualFold(strings.TrimSpace(attrs["display"]), "none") {
		return st, mat, 0, true, nil
	}
	if vis, ok := attrs["visibility"]; ok {
		switch strings.ToLower(strings.TrimSpace(vis)) {
		case "visible":
			st.hidden = false
		case "hidden", "collapse":
			st.hidden = true
		}
	}
	// CSS overflow is non-inherited: viewport-establishing elements (<svg>,
	// <symbol>) default to hidden per SVG 1.1 §14.3.3 UA stylesheet while other
	// elements default to visible; only explicit "inherit" preserves parent's
	// computed overflowClip.
	st.overflowClip = isViewportElement(el.tag)
	if ovStr, ok := attrs["overflow"]; ok {
		if clip, isInherit, valid := parseOverflowClip(ovStr); valid {
			if isInherit {
				st.overflowClip = parent.overflowClip
			} else {
				st.overflowClip = clip
			}
		}
	}
	if tr, ok := attrs["transform"]; ok && strings.TrimSpace(tr) != "" {
		op, err := parseTransform(tr)
		if err != nil {
			return st, mat, 0, false, err
		}
		mat = mat.mul(op)
	}
	nodeOpacity := 1.0
	if opStr, ok := attrs["opacity"]; ok {
		if isCSSInherit(opStr) {
			nodeOpacity = parent.opacity
		} else {
			op, err := parseOpacity(opStr)
			if err != nil {
				return st, mat, 0, false, err
			}
			nodeOpacity = op
		}
	}
	st.opacity = nodeOpacity
	if colStr, ok := attrs["color"]; ok {
		p, err := parsePaint(colStr)
		if err != nil && err != errInheritPaint {
			return st, mat, 0, false, err
		}
		if err == nil && p.kind == paintColor {
			st.hasColor = true
			st.color = p.color
		}
	}
	if fStr, ok := attrs["fill"]; ok {
		p, err := parsePaint(fStr)
		if err != nil && err != errInheritPaint {
			return st, mat, 0, false, err
		}
		if err == nil {
			st.fill = p
		}
	}
	if foStr, ok := attrs["fill-opacity"]; ok && !isCSSInherit(foStr) {
		fo, err := parseOpacity(foStr)
		if err != nil {
			return st, mat, 0, false, err
		}
		st.fillOpacity = fo
	}
	if frStr, ok := attrs["fill-rule"]; ok {
		switch strings.ToLower(strings.TrimSpace(frStr)) {
		case "nonzero":
			st.fillRule = paint.FillNonZero
		case "evenodd":
			st.fillRule = paint.FillEvenOdd
		}
	}
	st.clipRule = clipRule(attrs["clip-rule"], parent.clipRule)
	if sStr, ok := attrs["stroke"]; ok {
		p, err := parsePaint(sStr)
		if err != nil && err != errInheritPaint {
			return st, mat, 0, false, err
		}
		if err == nil {
			st.stroke = p
		}
	}
	if swStr, ok := attrs["stroke-width"]; ok && !isCSSInherit(swStr) {
		sw, err := parseLength(swStr, refDiag)
		if err != nil {
			return st, mat, 0, false, err
		}
		if sw < 0 {
			st.strokeWidth = 0
		} else {
			st.strokeWidth = sw
		}
	}
	if soStr, ok := attrs["stroke-opacity"]; ok && !isCSSInherit(soStr) {
		so, err := parseOpacity(soStr)
		if err != nil {
			return st, mat, 0, false, err
		}
		st.strokeOpacity = so
	}
	if lcStr, ok := attrs["stroke-linecap"]; ok {
		switch strings.ToLower(strings.TrimSpace(lcStr)) {
		case "butt":
			st.strokeCap = paint.CapButt
		case "round":
			st.strokeCap = paint.CapRound
		case "square":
			st.strokeCap = paint.CapSquare
		}
	}
	if ljStr, ok := attrs["stroke-linejoin"]; ok {
		switch strings.ToLower(strings.TrimSpace(ljStr)) {
		case "miter":
			st.strokeJoin = paint.JoinMiter
		case "round":
			st.strokeJoin = paint.JoinRound
		case "bevel":
			st.strokeJoin = paint.JoinBevel
		}
	}
	if mlStr, ok := attrs["stroke-miterlimit"]; ok && !isCSSInherit(mlStr) {
		ml, err := parseSingleFloat(mlStr)
		if err != nil {
			return st, mat, 0, false, err
		}
		if ml < 1 {
			ml = 1
		}
		st.strokeMiterLimit = ml
	}
	if daStr, ok := attrs["stroke-dasharray"]; ok {
		da := strings.TrimSpace(daStr)
		if asciiEqualFold(da, "none") {
			st.strokeDash = nil
		} else if da != "" && !asciiEqualFold(da, "inherit") {
			dash, err := el.dashArray(da, refDiag)
			if err != nil {
				return st, mat, 0, false, err
			}
			st.strokeDash = dash
		}
	}
	if doStr, ok := attrs["stroke-dashoffset"]; ok && !isCSSInherit(doStr) {
		do, err := parseLength(doStr, refDiag)
		if err != nil {
			return st, mat, 0, false, err
		}
		st.strokeDashOffset = do
	}
	return st, mat, nodeOpacity, false, nil
}

func (el *xmlElem) dashArray(raw string, refDiag float64) ([]float64, error) {
	// Percentages resolve against the viewport of this instance.
	if el.cachedDash != nil && (el.cachedDashDiag == refDiag || !strings.Contains(raw, "%")) {
		return el.cachedDash, nil
	}
	var list []float64
	for token := range strings.FieldsFuncSeq(raw, func(r rune) bool {
		return r == ',' || r < 128 && isCSSSpace(byte(r))
	}) {
		if len(list) >= maxDashArrayItems {
			return nil, fmt.Errorf("%w: stroke-dasharray exceeds %d items", ErrInvalidSVG, maxDashArrayItems)
		}
		d, err := parseLength(strings.ToLower(token), refDiag)
		if err != nil {
			return nil, err
		}
		list = append(list, d)
	}
	el.cachedDash, el.cachedDashDiag = list, refDiag
	return list, nil
}

func (c *compileCtx) buildElemGeometry(el *xmlElem, attrs map[string]string) (geometry, bool, error) {
	var geom geometry
	canFill := true

	switch el.tag {
	case "path", "polyline", "polygon":
		if !el.hasCachedPath {
			rem := c.opts.MaxPathCommands - c.pathCmds
			var err error
			if el.tag == "path" {
				el.cachedGeom, el.cachedCmds, err = parsePathDataCount(attrs["d"], rem)
			} else {
				el.cachedGeom, el.cachedCmds, err = parsePointList(strings.TrimSpace(attrs["points"]), el.tag == "polygon", rem)
			}
			if err != nil {
				return geometry{}, false, err
			}
			el.hasCachedPath = true
		}
		if err := c.addPathCmds(el.cachedCmds); err != nil {
			return geometry{}, false, err
		}
		geom = el.cachedGeom
	case "rect":
		x, err := optLengthRef(attrs, "x", 0, c.viewportW)
		if err != nil {
			return geometry{}, false, err
		}
		y, err := optLengthRef(attrs, "y", 0, c.viewportH)
		if err != nil {
			return geometry{}, false, err
		}
		w, err := optLengthRef(attrs, "width", 0, c.viewportW)
		if err != nil {
			return geometry{}, false, err
		}
		h, err := optLengthRef(attrs, "height", 0, c.viewportH)
		if err != nil {
			return geometry{}, false, err
		}
		rx, err := optLengthRef(attrs, "rx", -1, c.viewportW)
		if err != nil {
			return geometry{}, false, err
		}
		ry, err := optLengthRef(attrs, "ry", -1, c.viewportH)
		if err != nil {
			return geometry{}, false, err
		}
		// Only an omitted or invalid radius borrows the other axis.
		if rx < 0 {
			rx = ry
		}
		if ry < 0 {
			ry = rx
		}
		geom = buildRectGeometry(x, y, w, h, rx, ry)
	case "circle":
		cx, err := optLengthRef(attrs, "cx", 0, c.viewportW)
		if err != nil {
			return geometry{}, false, err
		}
		cy, err := optLengthRef(attrs, "cy", 0, c.viewportH)
		if err != nil {
			return geometry{}, false, err
		}
		r, err := optLengthRef(attrs, "r", 0, c.viewportDiag())
		if err != nil {
			return geometry{}, false, err
		}
		geom = buildEllipseGeometry(cx, cy, r, r)
	case "ellipse":
		cx, err := optLengthRef(attrs, "cx", 0, c.viewportW)
		if err != nil {
			return geometry{}, false, err
		}
		cy, err := optLengthRef(attrs, "cy", 0, c.viewportH)
		if err != nil {
			return geometry{}, false, err
		}
		rx, err := optLengthRef(attrs, "rx", 0, c.viewportW)
		if err != nil {
			return geometry{}, false, err
		}
		ry, err := optLengthRef(attrs, "ry", 0, c.viewportH)
		if err != nil {
			return geometry{}, false, err
		}
		geom = buildEllipseGeometry(cx, cy, rx, ry)
	case "line":
		canFill = false
		x1, err := optLengthRef(attrs, "x1", 0, c.viewportW)
		if err != nil {
			return geometry{}, false, err
		}
		y1, err := optLengthRef(attrs, "y1", 0, c.viewportH)
		if err != nil {
			return geometry{}, false, err
		}
		x2, err := optLengthRef(attrs, "x2", 0, c.viewportW)
		if err != nil {
			return geometry{}, false, err
		}
		y2, err := optLengthRef(attrs, "y2", 0, c.viewportH)
		if err != nil {
			return geometry{}, false, err
		}
		geom.moveTo(x1, y1)
		geom.lineTo(x2, y2)
	}
	return geom, canFill, nil
}

func (c *compileCtx) buildElemShapeLeaf(el *xmlElem, attrs map[string]string, st svgStyle, mat matrix) (*shapeLeaf, error) {
	geom, canFill, err := c.buildElemGeometry(el, attrs)
	if err != nil {
		return nil, err
	}
	if geom.empty() {
		return nil, nil
	}

	resolvePaint := func(spec paintSpec) paintSpec {
		if spec.kind == paintCurrentColor && st.hasColor {
			return paintSpec{kind: paintColor, color: st.color}
		}
		return spec
	}

	leaf := &shapeLeaf{geom: geom, mat: mat}
	if canFill && st.fill.kind != paintNone {
		spec := resolvePaint(st.fill)
		alpha := effectivePaintAlpha(spec, st.fillOpacity)
		if alpha > 0 {
			leaf.hasFill = true
			leaf.fillSpec = spec
			leaf.fillOpacity = alpha
			leaf.fillRule = st.fillRule
		}
	}
	if st.stroke.kind != paintNone && st.strokeWidth > 0 {
		spec := resolvePaint(st.stroke)
		alpha := effectivePaintAlpha(spec, st.strokeOpacity)
		if alpha > 0 {
			leaf.hasStroke = true
			leaf.strokeSpec = spec
			leaf.strokeOpacity = alpha
			leaf.strokeWidth = st.strokeWidth
			leaf.strokeCap = st.strokeCap
			leaf.strokeJoin = st.strokeJoin
			leaf.strokeMiterLimit = st.strokeMiterLimit
			leaf.strokeDash = st.strokeDash
			leaf.strokeDashOffset = st.strokeDashOffset
		}
	}
	if !leaf.hasFill && !leaf.hasStroke {
		return nil, nil
	}
	return leaf, nil
}

func effectivePaintAlpha(p paintSpec, propOpacity float64) float64 {
	switch p.kind {
	case paintColor:
		return float64(p.color.A) * propOpacity
	case paintCurrentColor:
		return propOpacity
	default:
		return 0
	}
}

func parseOpacity(s string) (float64, error) {
	v, err := parseSingleFloat(s)
	if err != nil {
		return 0, err
	}
	return max(0, min(1, v)), nil
}

func parseSingleFloat(s string) (float64, error) {
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || !finite64(v) {
		return 0, fmt.Errorf("%w: invalid float %q", ErrInvalidSVG, s)
	}
	return v, nil
}

func optLengthRef(attrs map[string]string, key string, def, ref float64) (float64, error) {
	raw, ok := attrs[key]
	if !ok {
		return def, nil
	}
	return parseLength(raw, ref)
}

func parseLength(raw string, ref float64) (float64, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, fmt.Errorf("%w: empty length", ErrInvalidSVG)
	}
	scale := 1.0
	switch {
	case strings.HasSuffix(s, "px"):
		s = strings.TrimSuffix(s, "px")
	case strings.HasSuffix(s, "pt"):
		s = strings.TrimSuffix(s, "pt")
		scale = 96.0 / 72.0
	case strings.HasSuffix(s, "pc"):
		s = strings.TrimSuffix(s, "pc")
		scale = 16.0
	case strings.HasSuffix(s, "in"):
		s = strings.TrimSuffix(s, "in")
		scale = 96.0
	case strings.HasSuffix(s, "cm"):
		s = strings.TrimSuffix(s, "cm")
		scale = 96.0 / 2.54
	case strings.HasSuffix(s, "mm"):
		s = strings.TrimSuffix(s, "mm")
		scale = 96.0 / 25.4
	case strings.HasSuffix(s, "em"):
		s = strings.TrimSuffix(s, "em")
		scale = 16.0
	case strings.HasSuffix(s, "ex"):
		s = strings.TrimSuffix(s, "ex")
		scale = 8.0
	case strings.HasSuffix(s, "%"):
		s = strings.TrimSuffix(s, "%")
		scale = ref / 100.0
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || !finite64(v) || !finite64(v*scale) {
		return 0, fmt.Errorf("%w: invalid length %q", ErrInvalidSVG, raw)
	}
	return v * scale, nil
}

// NaturalSize returns the SVG's natural logical width and height.
func (v *Vector) NaturalSize() (float32, float32) {
	if v == nil {
		return 0, 0
	}
	w, h := v.Width, v.Height
	if v.HasViewBox {
		vbW, vbH := v.ViewBox[2], v.ViewBox[3]
		switch {
		case w <= 0 && h <= 0:
			w, h = float32(vbW), float32(vbH)
		case w > 0 && h <= 0:
			if vbW > 0 && vbH > 0 {
				h = float32(float64(w) * vbH / vbW)
			} else {
				h = float32(vbH)
			}
		case h > 0 && w <= 0:
			if vbW > 0 && vbH > 0 {
				w = float32(float64(h) * vbW / vbH)
			} else {
				w = float32(vbW)
			}
		}
	}
	if w <= 0 && h > 0 {
		w = h
	}
	if h <= 0 && w > 0 {
		h = w
	}
	if !(w > 0 && h > 0) || !finite64(float64(w)) || !finite64(float64(h)) {
		return 24, 24
	}
	return w, h
}

// IsEmpty reports whether v contains any drawable geometry.
func (v *Vector) IsEmpty() bool {
	if v == nil {
		return true
	}
	return !hasDrawable(&v.root)
}

func hasDrawable(n *renderNode) bool {
	if n.opacity <= 0 {
		return false
	}
	if n.leaf != nil {
		return true
	}
	for _, c := range n.children {
		if hasDrawable(c) {
			return true
		}
	}
	return false
}

// ViewBoxTransform computes the 2D affine matrix mapping SVG root space to the
// target rectangle (dstX, dstY, dstW, dstH), applying optional horizontal RTL
// mirroring around the box's vertical centerline.
func (v *Vector) ViewBoxTransform(dstX, dstY, dstW, dstH float64, mirrored bool) (matrix, bool) {
	if v == nil || !(dstW > 0 && dstH > 0) {
		return matrix{}, false
	}
	var vbX, vbY, vbW, vbH float64
	if v.HasViewBox {
		vbX, vbY, vbW, vbH = v.ViewBox[0], v.ViewBox[1], v.ViewBox[2], v.ViewBox[3]
	} else {
		nw, nh := v.NaturalSize()
		vbW, vbH = float64(nw), float64(nh)
	}
	return computeViewBoxMatrix(vbX, vbY, vbW, vbH, dstX, dstY, dstW, dstH, v.Align, v.Slice, mirrored)
}

func computeViewBoxMatrix(vbX, vbY, vbW, vbH, dstX, dstY, dstW, dstH float64, align aspectAlign, slice, mirrored bool) (matrix, bool) {
	if !(vbW > 0 && vbH > 0 && dstW > 0 && dstH > 0) {
		return matrix{}, false
	}
	var m matrix
	if align == alignNone {
		sx, sy := dstW/vbW, dstH/vbH
		m = matrix{sx, 0, 0, sy, dstX - vbX*sx, dstY - vbY*sy}
	} else {
		sx, sy := dstW/vbW, dstH/vbH
		scale := min(sx, sy)
		if slice {
			scale = max(sx, sy)
		}
		ax, ay := alignFactorsFor(align)
		tx := dstX + (dstW-vbW*scale)*ax - vbX*scale
		ty := dstY + (dstH-vbH*scale)*ay - vbY*scale
		m = matrix{scale, 0, 0, scale, tx, ty}
	}
	if mirrored {
		flip := matrix{-1, 0, 0, 1, 2*dstX + dstW, 0}
		m = flip.mul(m)
	}
	return m, true
}

func alignFactorsFor(align aspectAlign) (float64, float64) {
	switch align {
	case alignXMinYMin:
		return 0, 0
	case alignXMidYMin:
		return 0.5, 0
	case alignXMaxYMin:
		return 1, 0
	case alignXMinYMid:
		return 0, 0.5
	case alignXMaxYMid:
		return 1, 0.5
	case alignXMinYMax:
		return 0, 1
	case alignXMidYMax:
		return 0.5, 1
	case alignXMaxYMax:
		return 1, 1
	default:
		return 0.5, 0.5
	}
}

// RasterizeTemplate rasterizes v into a monochrome R8 coverage mask of size
// physW×physH. Returns nil if dimensions are non-positive or exceed paint.MaxSize.
func (v *Vector) RasterizeTemplate(physW, physH int, mirrored bool) *image.Alpha {
	return v.RasterizeTemplateRegion(physW, physH, mirrored, image.Rect(0, 0, physW, physH))
}

type templateRenderCtx struct {
	clipCtx *clipRasterCtx
	budget  offscreenBudget
}

func (tc *templateRenderCtx) allocOffscreen(sub image.Rectangle) (*image.Alpha, int, bool) {
	if sub.Empty() {
		return nil, 0, false
	}
	need, ok := tc.budget.reserve(sub.Dx(), sub.Dy(), 1)
	if !ok {
		return nil, 0, false
	}
	return image.NewAlpha(sub), need, true
}

func (tc *templateRenderCtx) freeOffscreen(bytes int) {
	tc.budget.release(bytes)
}

// RasterizeTemplateRegion rasterizes only the sub-rectangle region of a
// physW×physH monochrome template layout into a mask of size
// (region.Dx(), region.Dy()) with bounds (0, 0)-(region.Dx(), region.Dy()).
func (v *Vector) RasterizeTemplateRegion(physW, physH int, mirrored bool, region image.Rectangle) *image.Alpha {
	dst, _ := v.rasterizeTemplateRegionWithStats(physW, physH, mirrored, region, defaultMaxOffscreenBytes)
	return dst
}

func (v *Vector) rasterizeTemplateRegionWithStats(physW, physH int, mirrored bool, region image.Rectangle, maxOffscreenBytes int) (*image.Alpha, offscreenRasterStats) {
	var stats offscreenRasterStats
	if v == nil || physW <= 0 || physH <= 0 || physW > paint.MaxSize || physH > paint.MaxSize {
		return nil, stats
	}
	region = region.Intersect(image.Rect(0, 0, physW, physH))
	if region.Empty() || region.Dx() > paint.MaxSize || region.Dy() > paint.MaxSize {
		return nil, stats
	}
	vpMat, ok := v.ViewBoxTransform(0, 0, float64(physW), float64(physH), mirrored)
	if !ok {
		return image.NewAlpha(image.Rect(0, 0, region.Dx(), region.Dy())), stats
	}
	// Keep geometry in full-image coordinates. Only the returned mask's
	// pixel indices are relative to the requested region.
	w, h := region.Dx(), region.Dy()
	dst := image.NewAlpha(region)

	estBpp := estOffscreenBytesPerPixel(&v.root, 1.0, 1, nil)
	if shouldTileOffscreenBytes(estBpp, w, h, maxOffscreenBytes) {
		stats.tiled = true
		for ty := 0; ty < h; ty += offscreenTileSize {
			ty1 := min(h, ty+offscreenTileSize)
			for tx := 0; tx < w; tx += offscreenTileSize {
				tx1 := min(w, tx+offscreenTileSize)
				tile := subAlpha(dst, image.Rect(tx, ty, tx1, ty1).Add(region.Min))
				tc := templateRenderCtx{budget: offscreenBudget{limit: maxOffscreenBytes}}
				renderGroupTemplate(tile, &v.root, vpMat, 1.0, &tc)
				tc.clipCtx.releaseAllMemo()
				if tc.budget.peak > stats.peakOffscreen {
					stats.peakOffscreen = tc.budget.peak
				}
				if tc.budget.exceeded {
					stats.budgetExceeded = true
				}
			}
		}
		dst.Rect = region.Sub(region.Min)
		return dst, stats
	}

	tc := templateRenderCtx{budget: offscreenBudget{limit: maxOffscreenBytes}}
	renderGroupTemplate(dst, &v.root, vpMat, 1.0, &tc)
	tc.clipCtx.releaseAllMemo()
	stats.peakOffscreen = tc.budget.peak
	stats.budgetExceeded = tc.budget.exceeded
	dst.Rect = region.Sub(region.Min)
	return dst, stats
}

func renderGroupTemplate(dst *image.Alpha, n *renderNode, viewMat matrix, opacity float64, tc *templateRenderCtx) {
	effOpacity := opacity * n.opacity
	if effOpacity <= 0 || dst.Rect.Empty() {
		return
	}
	if n.leaf != nil {
		if n.clip != nil {
			renderClippedNode(dst, n, viewMat, effOpacity, tc)
			return
		}
		// Like RGBA, compose the two paints before applying element or
		// inherited group opacity. Clipped leaves are already isolated.
		if effOpacity < 1 && n.leaf.hasFill && n.leaf.hasStroke {
			sub := leafTransformedBounds(n.leaf, viewMat, dst.Rect)
			if sub.Empty() {
				return
			}
			tmp, bytes, ok := tc.allocOffscreen(sub)
			if !ok {
				renderLeafTemplate(dst, n.leaf, viewMat, effOpacity)
				return
			}
			renderLeafTemplate(tmp, n.leaf, viewMat, 1)
			blendAlphaMask(subAlpha(dst, sub), tmp, effOpacity)
			tc.freeOffscreen(bytes)
			return
		}
		renderLeafTemplate(dst, n.leaf, viewMat, effOpacity)
		return
	}
	if len(n.children) == 0 {
		return
	}
	if n.clip != nil {
		renderClippedNode(dst, n, viewMat, effOpacity, tc)
		return
	}
	// Isolate group opacity when multiple sibling/descendant leaves may overlap.
	if n.opacity < 1 && hasMultipleDrawables(n) {
		sub := nodeTransformedBounds(n, viewMat, dst.Rect)
		if sub.Empty() {
			return
		}
		tmp, bytes, ok := tc.allocOffscreen(sub)
		if !ok {
			for _, c := range n.children {
				renderGroupTemplate(dst, c, viewMat, effOpacity, tc)
			}
			return
		}
		for _, c := range n.children {
			renderGroupTemplate(tmp, c, viewMat, 1.0, tc)
		}
		blendAlphaMask(subAlpha(dst, sub), tmp, effOpacity)
		tc.freeOffscreen(bytes)
		return
	}
	for _, c := range n.children {
		renderGroupTemplate(dst, c, viewMat, effOpacity, tc)
	}
}

func hasMultipleDrawables(n *renderNode) bool {
	count := 0
	var walk func(*renderNode) bool
	walk = func(node *renderNode) bool {
		if node == nil || node.opacity <= 0 {
			return false
		}
		if node.leaf != nil {
			count++
			return count > 1
		}
		for _, ch := range node.children {
			if walk(ch) {
				return true
			}
		}
		return false
	}
	return walk(n)
}

type clipMaskCacheKey struct {
	clip    *compiledClip
	viewMat matrix
	rect    image.Rectangle
}

type clipMaskMemoEntry struct {
	mask  *image.Alpha
	bytes int // non-zero only when charged to rc.budget and owned by memo
}

type clipRasterCtx struct {
	memo            map[clipMaskCacheKey]clipMaskMemoEntry
	memoBytes       int
	maxMemoBytes    int
	steps           int
	maxSteps        int
	budget          *offscreenBudget
	budgetExhausted bool
}

func newClipRasterCtx(maxSteps int) *clipRasterCtx {
	return newClipRasterCtxWithBudget(maxSteps, defaultMaxClipMemoBytes, nil)
}

func newClipRasterCtxWithLimits(maxSteps, maxMemoBytes int) *clipRasterCtx {
	return newClipRasterCtxWithBudget(maxSteps, maxMemoBytes, nil)
}

func newClipRasterCtxWithBudget(maxSteps, maxMemoBytes int, budget *offscreenBudget) *clipRasterCtx {
	if maxSteps <= 0 {
		maxSteps = defaultMaxClipRasterSteps
	}
	if maxMemoBytes <= 0 {
		maxMemoBytes = defaultMaxClipMemoBytes
	}
	if budget != nil && budget.limit > 0 && budget.limit < maxMemoBytes {
		maxMemoBytes = budget.limit
	}
	return &clipRasterCtx{
		memo:         make(map[clipMaskCacheKey]clipMaskMemoEntry),
		maxMemoBytes: maxMemoBytes,
		maxSteps:     maxSteps,
		budget:       budget,
	}
}

func (rc *clipRasterCtx) reserveMask(rect image.Rectangle) (int, bool) {
	if rc.budget == nil {
		return 0, true
	}
	return rc.budget.reserve(rect.Dx(), rect.Dy(), 1)
}

func (rc *clipRasterCtx) releaseMask(bytes int) {
	if rc.budget != nil && bytes > 0 {
		rc.budget.release(bytes)
	}
}

func (rc *clipRasterCtx) releaseAllMemo() {
	if rc == nil || len(rc.memo) == 0 {
		return
	}
	for k, entry := range rc.memo {
		rc.releaseMask(entry.bytes)
		delete(rc.memo, k)
	}
	rc.memoBytes = 0
}

func (rc *clipRasterCtx) storeMemo(key clipMaskCacheKey, mask *image.Alpha) {
	rc.storeMemoOwned(key, mask, 0)
}

func (rc *clipRasterCtx) storeMemoOwned(key clipMaskCacheKey, mask *image.Alpha, ownedBytes int) bool {
	if rc.memo == nil {
		return false
	}
	if _, exists := rc.memo[key]; exists {
		return false
	}
	if mask != nil {
		maskBytes := len(mask.Pix)
		if rc.maxMemoBytes <= 0 || maskBytes > rc.maxMemoBytes-rc.memoBytes {
			return false
		}
		rc.memoBytes += maskBytes
	}
	rc.memo[key] = clipMaskMemoEntry{mask: mask, bytes: ownedBytes}
	return true
}

func (rc *clipRasterCtx) consumeStep() bool {
	if rc.budgetExhausted {
		return false
	}
	rc.steps++
	if rc.steps > rc.maxSteps {
		rc.budgetExhausted = true
		return false
	}
	return true
}

func canonicalMatrix(m matrix) matrix {
	for i := range m {
		if m[i] == 0 {
			m[i] = 0
		}
	}
	return m
}

func matrixFinite(m matrix) bool {
	for _, v := range m {
		if !finite64(v) {
			return false
		}
	}
	return true
}

func cloneAlphaMask(src *image.Alpha) *image.Alpha {
	if src == nil {
		return nil
	}
	dst := image.NewAlpha(src.Rect)
	copy(dst.Pix, src.Pix)
	return dst
}

func renderClippedNode(dst *image.Alpha, n *renderNode, viewMat matrix, effOpacity float64, tc *templateRenderCtx) {
	sub := nodeTransformedBounds(n, viewMat, dst.Rect)
	if sub.Empty() {
		return
	}
	tmp, bytes, ok := tc.allocOffscreen(sub)
	if !ok {
		return
	}
	if tc.clipCtx == nil {
		tc.clipCtx = newClipRasterCtxWithBudget(defaultMaxClipRasterSteps, defaultMaxClipMemoBytes, &tc.budget)
	}
	clipMask, clipOwned, _ := tc.clipCtx.renderClipMaskOwned(n.clip, viewMat, sub)
	if clipMask == nil {
		tc.freeOffscreen(bytes)
		return
	}
	if n.leaf != nil {
		renderLeafTemplate(tmp, n.leaf, viewMat, 1.0)
	} else {
		for _, c := range n.children {
			renderGroupTemplate(tmp, c, viewMat, 1.0, tc)
		}
	}
	intersectAlphaMasks(tmp, clipMask)
	tc.clipCtx.releaseMask(clipOwned)
	blendAlphaMask(subAlpha(dst, sub), tmp, effOpacity)
	tc.freeOffscreen(bytes)
}

// renderClipMask evaluates clip into an immutable coverage mask over rect under
// viewMat, memoizing shared compiledClip DAG nodes and enforcing rc.maxSteps.
// Callers must treat the returned *image.Alpha as read-only.
func (rc *clipRasterCtx) renderClipMask(clip *compiledClip, viewMat matrix, rect image.Rectangle) *image.Alpha {
	mask, _, _ := rc.renderClipMaskOwned(clip, viewMat, rect)
	return mask
}

func (rc *clipRasterCtx) renderClipShapes(clip *compiledClip, viewMat matrix, rect image.Rectangle) (mask *image.Alpha, ownedBytes int, stopped bool) {
	for i := range clip.shapes {
		if !rc.consumeStep() {
			rc.releaseMask(ownedBytes)
			return nil, 0, true
		}
		cs := &clip.shapes[i]
		m := viewMat.mul(cs.mat)
		if m.isSingular() || !shapeOverlapsRect(&cs.geom, m, 1, 1, rect) {
			continue
		}
		p := cs.geom.toPaintPath(m, false)
		fl, ok := paint.Flatten(p, paint.Transform{Scale: 1}, 0.25)
		if !ok || len(fl) == 0 {
			continue
		}
		sh := paint.FillShapeWithRule(fl, cs.fillRule)
		if sh.Polygons() == 0 {
			continue
		}
		if mask == nil {
			b, ok := rc.reserveMask(rect)
			if !ok {
				return nil, 0, true
			}
			mask = paint.Coverage(sh, rect)
			if mask == nil {
				rc.releaseMask(b)
				continue
			}
			ownedBytes = b
			continue
		}
		paint.BlendCoverage(mask, sh, rect, 1.0)
	}
	return mask, ownedBytes, false
}

func (rc *clipRasterCtx) renderClipGroups(
	clip *compiledClip, viewMat matrix, rect image.Rectangle,
	mask *image.Alpha, ownedBytes int,
) (outMask *image.Alpha, outOwned int, singleRO *image.Alpha, singleOwned int, stopped bool) {
	for _, grp := range clip.groups {
		subMask, subOwned, subStopped := rc.renderClipMaskOwned(grp, viewMat, rect)
		if subStopped {
			rc.releaseMask(subOwned)
			rc.releaseMask(singleOwned)
			rc.releaseMask(ownedBytes)
			return nil, 0, nil, 0, true
		}
		if subMask == nil {
			continue
		}
		if mask == nil && singleRO == nil {
			singleRO, singleOwned = subMask, subOwned
			continue
		}
		if mask == nil {
			b, ok := rc.reserveMask(rect)
			if !ok {
				rc.releaseMask(subOwned)
				rc.releaseMask(singleOwned)
				return nil, 0, nil, 0, true
			}
			mask = cloneAlphaMask(singleRO)
			ownedBytes = b
			rc.releaseMask(singleOwned)
			singleRO, singleOwned = nil, 0
		}
		blendAlphaMask(mask, subMask, 1.0)
		rc.releaseMask(subOwned)
	}
	return mask, ownedBytes, singleRO, singleOwned, false
}

// renderClipMaskOwned evaluates clip while accounting transient and memoized
// masks against rc.budget. ownedBytes is non-zero when the caller must release
// the returned mask back to rc.budget after use.
func (rc *clipRasterCtx) renderClipMaskOwned(clip *compiledClip, viewMat matrix, rect image.Rectangle) (*image.Alpha, int, bool) {
	if clip.isEmpty() || rc.budgetExhausted || !matrixFinite(viewMat) {
		return nil, 0, rc.budgetExhausted
	}
	if !rc.consumeStep() {
		return nil, 0, true
	}
	var key clipMaskCacheKey
	if clip.shared {
		key = clipMaskCacheKey{
			clip:    clip,
			viewMat: canonicalMatrix(viewMat),
			rect:    rect,
		}
		if cached, ok := rc.memo[key]; ok {
			return cached.mask, 0, false
		}
	}

	mask, maskBytes, stopped := rc.renderClipShapes(clip, viewMat, rect)
	if stopped {
		return nil, 0, true
	}
	mask, maskBytes, singleRO, singleOwned, stopped := rc.renderClipGroups(clip, viewMat, rect, mask, maskBytes)
	if stopped {
		return nil, 0, true
	}

	var result *image.Alpha
	var resultOwned int
	switch {
	case mask != nil:
		result, resultOwned = mask, maskBytes
	case singleRO != nil && clip.parent != nil:
		if singleOwned > 0 {
			result, resultOwned = singleRO, singleOwned
		} else {
			b, ok := rc.reserveMask(rect)
			if !ok {
				return nil, 0, true
			}
			result, resultOwned = cloneAlphaMask(singleRO), b
		}
	case singleRO != nil:
		result, resultOwned = singleRO, singleOwned
	default:
		if clip.shared {
			rc.storeMemoOwned(key, nil, 0)
		}
		return nil, 0, false
	}

	if clip.parent != nil {
		parentMask, parentOwned, parentStopped := rc.renderClipMaskOwned(clip.parent, viewMat, rect)
		if parentStopped {
			rc.releaseMask(parentOwned)
			rc.releaseMask(resultOwned)
			return nil, 0, true
		}
		if parentMask == nil {
			rc.releaseMask(resultOwned)
			if clip.shared {
				rc.storeMemoOwned(key, nil, 0)
			}
			return nil, 0, false
		}
		intersectAlphaMasks(result, parentMask)
		rc.releaseMask(parentOwned)
	}

	if clip.shared && rc.storeMemoOwned(key, result, resultOwned) {
		return result, 0, false
	}
	return result, resultOwned, false
}

func intersectAlphaMasks(dst, clip *image.Alpha) {
	w, h := dst.Rect.Dx(), dst.Rect.Dy()
	for y := range h {
		drow := dst.Pix[y*dst.Stride : y*dst.Stride+w]
		crow := clip.Pix[y*clip.Stride : y*clip.Stride+w]
		for x := 0; x < w; x++ {
			if x&7 == 0 && x+8 <= w && binary.LittleEndian.Uint64(drow[x:]) == 0 {
				x += 7
				continue
			}
			d := uint32(drow[x])
			if d == 0 {
				continue
			}
			c := uint32(crow[x])
			if c == 0 {
				drow[x] = 0
				continue
			}
			if c == 255 {
				continue
			}
			drow[x] = uint8((d*c + 127) / 255)
		}
	}
}

func renderLeafTemplate(dst *image.Alpha, leaf *shapeLeaf, viewMat matrix, groupOpacity float64) {
	m := viewMat.mul(leaf.mat)
	if m.isSingular() {
		return
	}
	localRect := dst.Rect
	if leaf.hasFill {
		op := groupOpacity * leaf.fillOpacity
		if op > 0 && shapeOverlapsRect(&leaf.geom, m, 1, 1, localRect) {
			p := leaf.geom.toPaintPath(m, false)
			if cs, ok := paint.Flatten(p, paint.Transform{Scale: 1}, 0.25); ok && len(cs) > 0 {
				sh := paint.FillShapeWithRule(cs, leaf.fillRule)
				if sh.Polygons() > 0 {
					paint.BlendCoverage(dst, sh, localRect, op)
				}
			}
		}
	}
	if leaf.hasStroke {
		op := groupOpacity * leaf.strokeOpacity
		if op > 0 {
			if sh := strokeShape(&leaf.geom, leaf, m, localRect); sh != nil && sh.Polygons() > 0 {
				paint.BlendCoverage(dst, sh, localRect, op)
			}
		}
	}
}

func shapeOverlapsRect(g *geometry, m matrix, padX, padY float64, r image.Rectangle) bool {
	minX, minY, maxX, maxY, ok := g.transformedBounds(m, padX, padY)
	if !ok {
		return false
	}
	return maxX >= float64(r.Min.X) && minX <= float64(r.Max.X) &&
		maxY >= float64(r.Min.Y) && minY <= float64(r.Max.Y)
}

func strokeShape(g *geometry, leaf *shapeLeaf, m matrix, localRect image.Rectangle) *paint.Shape {
	st := paint.StrokeStyle{
		Width:      leaf.strokeWidth,
		Cap:        leaf.strokeCap,
		Join:       leaf.strokeJoin,
		DashOffset: leaf.strokeDashOffset,
		MiterLimit: leaf.strokeMiterLimit,
	}
	// A similarity without rotated square caps can stroke in device units.
	// Otherwise stroke in user space so stretch, shear and square caps stay
	// faithful, then map vertices back.
	rotateCaps := st.Cap == paint.CapSquare && (m[1] != 0 || m[2] != 0)
	local, device := identityMatrix(), m
	inUser := true
	if scale, uniform := m.uniformScale(); uniform && !rotateCaps {
		local, device = m, identityMatrix()
		inUser = false
		st.Width *= scale
		st.DashOffset *= scale
		if len(leaf.strokeDash) > 0 {
			st.Dash = make([]float64, len(leaf.strokeDash))
			for i, d := range leaf.strokeDash {
				st.Dash[i] = d * scale
			}
		}
	} else {
		st.Dash = leaf.strokeDash
	}
	outset, ok := st.Outset()
	rx, ry := device.linearRadii()
	if !ok || !shapeOverlapsRect(g, m, outset*rx+1, outset*ry+1, localRect) {
		return nil
	}

	// Subtract a stable origin before narrowing to paint.Path. Restore it
	// only after the stroker has computed directions, joins and caps.
	x, y := g.args[0], g.args[1]
	local[4], local[5] = 0, 0
	device[4], device[5] = m.apply(x, y)
	p := g.relativePath(local, true, x, y)
	op := paint.Operation{
		Path:              p,
		Transform:         device.paintTransform(),
		Stroke:            &st,
		StrokeInUserSpace: inUser,
		Tolerance:         0.25,
	}
	sh, _ := op.Shape()
	return sh
}

func blendAlphaMask(dst, src *image.Alpha, opacity float64) {
	op255 := uint32(max(0, min(255, opacity*255+0.5)))
	if op255 == 0 {
		return
	}
	w, h := dst.Rect.Dx(), dst.Rect.Dy()
	for y := range h {
		drow := dst.Pix[y*dst.Stride : y*dst.Stride+w]
		srow := src.Pix[y*src.Stride : y*src.Stride+w]
		for x := 0; x < w; x++ {
			if x&7 == 0 && x+8 <= w && binary.LittleEndian.Uint64(srow[x:]) == 0 {
				x += 7
				continue
			}
			m := uint32(srow[x])
			if m == 0 {
				continue
			}
			if op255 < 255 {
				m = (m*op255 + 127) / 255
				if m == 0 {
					continue
				}
			}
			if m == 255 || drow[x] == 0 {
				drow[x] = uint8(m)
				continue
			}
			d := uint32(drow[x])
			drow[x] = uint8(m + (d*(255-m)+127)/255)
		}
	}
}
