package ui

import (
	"image"
	"image/color"
	"math"
	"strconv"
	"strings"
	"sync"
)

// RoleColorWell is the semantic role of a ColorField color well trigger.
const RoleColorWell Role = "colorwell"

// ColorInputFormat selects the text/numeric color input representation shown
// inside ColorPicker.
type ColorInputFormat uint8

const (
	// ColorFormatHex edits colors as #RRGGBB or #RRGGBBAA hex strings.
	ColorFormatHex ColorInputFormat = iota
	// ColorFormatRGB edits red, green, blue (and optional alpha) channels.
	ColorFormatRGB
	// ColorFormatHSL edits hue, saturation, lightness (and optional alpha) channels.
	ColorFormatHSL
	// ColorFormatHSV edits hue, saturation, value (and optional alpha) channels.
	ColorFormatHSV
)

func (f ColorInputFormat) label() string {
	switch f {
	case ColorFormatRGB:
		return "RGB"
	case ColorFormatHSL:
		return "HSL"
	case ColorFormatHSV:
		return "HSV"
	default:
		return "Hex"
	}
}

func (f ColorInputFormat) next() ColorInputFormat {
	return (f + 1) % 4
}

// ColorSwatch defines a preset color button for ColorPicker and ColorField.
type ColorSwatch struct {
	Color Color
	Label string // optional accessible name & tooltip
}

const (
	colorPickerDefaultWidth = 248
	colorAreaHeight         = 148
	colorThumbSize          = 14
	colorThumbPad           = colorThumbSize / 2
	colorBarHeight          = 20
	colorSVTextureSize      = 64
	colorHueTextureWidth    = 256
	colorAlphaMaxWidth      = 512
	colorAlphaMaxHeight     = 32
)

// ColorPickerElement is an inline color picker panel with a 2D
// saturation-value plane, hue bar, optional alpha checkerboard bar, preview,
// format inputs, and preset swatches. Create it with ColorPicker().
type ColorPickerElement struct {
	base
	value       Color
	onChange    func(cx *Cx, value Color)
	onChangeEnd func(cx *Cx, value Color)
	alpha       bool
	format      ColorInputFormat
	hasFormat   bool
	hideInputs  bool
	hidePreview bool
	swatches    []ColorSwatch
	readOnly    bool

	// Internal fields wired when ColorPicker is hosted inside a ColorField popover.
	shared      *colorPickerState
	origin      Color
	hasOrigin   bool
	originUnset bool
}

func (*ColorPickerElement) isElement() {}

// ColorPicker creates an inline color picker for value. Handle OnChange and
// render the updated Color; like Slider, the element does not mutate external
// state on its own. Alpha is disabled by default.
//
// In RTL layouts the 2D saturation-value plane keeps saturation increasing from
// left to right (white on the left, saturated color on the right) to match
// mainstream color tools; Left/Right keys always follow visual direction.
func ColorPicker(id string, value Color) *ColorPickerElement {
	return &ColorPickerElement{base: base{id: id}, value: value}
}

// OnChange runs fn with each color change while dragging or editing.
func (e *ColorPickerElement) OnChange(fn func(cx *Cx, value Color)) *ColorPickerElement {
	e.onChange = fn
	return e
}

// OnChangeEnd runs fn when a color change finishes (pointer release, key press,
// swatch selection, or committed input).
func (e *ColorPickerElement) OnChangeEnd(fn func(cx *Cx, value Color)) *ColorPickerElement {
	e.onChangeEnd = fn
	return e
}

// Alpha enables or disables the opacity channel and alpha bar (default false).
func (e *ColorPickerElement) Alpha(enabled bool) *ColorPickerElement {
	e.alpha = enabled
	return e
}

// Format sets the initial input format (Hex, RGB, HSL, or HSV).
func (e *ColorPickerElement) Format(format ColorInputFormat) *ColorPickerElement {
	e.format, e.hasFormat = format, true
	return e
}

// ShowInputs controls whether the format toggle and channel/hex inputs appear
// (default true).
func (e *ColorPickerElement) ShowInputs(show bool) *ColorPickerElement {
	e.hideInputs = !show
	return e
}

// ShowPreview controls whether the old/current color comparison preview appears
// (default true).
func (e *ColorPickerElement) ShowPreview(show bool) *ColorPickerElement {
	e.hidePreview = !show
	return e
}

// Swatches configures preset color buttons displayed below the inputs.
func (e *ColorPickerElement) Swatches(swatches ...ColorSwatch) *ColorPickerElement {
	e.swatches = swatches
	return e
}

// Label sets the semantic label of the color picker group.
func (e *ColorPickerElement) Label(label string) *ColorPickerElement {
	e.label, e.hasLabel = label, true
	return e
}

// ReadOnly keeps controls focusable and format toggleable without allowing
// color edits.
func (e *ColorPickerElement) ReadOnly(readOnly bool) *ColorPickerElement {
	e.readOnly = readOnly
	return e
}

// Disabled disables interaction with the color picker.
func (e *ColorPickerElement) Disabled(disabled bool) *ColorPickerElement {
	e.disabled = disabled
	return e
}

// ColorFieldElement is a compact color trigger that opens a ColorPicker inside a
// Popover. Create it with ColorField().
type ColorFieldElement struct {
	base
	value          Color
	onChange       func(cx *Cx, value Color)
	onChangeEnd    func(cx *Cx, value Color)
	alpha          bool
	unset          bool
	placeholder    string
	hasPlaceholder bool
	onClear        func(cx *Cx)
	compact        bool
	format         ColorInputFormat
	hasFormat      bool
	swatches       []ColorSwatch
	readOnly       bool
}

func (*ColorFieldElement) isElement() {}

// ColorField creates a color trigger field showing value and opening a
// ColorPicker inside a Popover. Alpha is disabled by default. Use Unset(true)
// with Placeholder and OnClear to represent an explicit unset color distinct
// from Transparent.
func ColorField(id string, value Color) *ColorFieldElement {
	return &ColorFieldElement{base: base{id: id}, value: value}
}

// OnChange runs fn with each color change while editing in the popup.
func (e *ColorFieldElement) OnChange(fn func(cx *Cx, value Color)) *ColorFieldElement {
	e.onChange = fn
	return e
}

// OnChangeEnd runs fn when a color change finishes or is committed via Agent
// set_value.
func (e *ColorFieldElement) OnChangeEnd(fn func(cx *Cx, value Color)) *ColorFieldElement {
	e.onChangeEnd = fn
	return e
}

// Alpha enables or disables the opacity channel (default false).
func (e *ColorFieldElement) Alpha(enabled bool) *ColorFieldElement {
	e.alpha = enabled
	return e
}

// Unset marks the field as having no selected color (distinct from
// Transparent), displaying a diagonal slash swatch and Placeholder.
func (e *ColorFieldElement) Unset(unset bool) *ColorFieldElement {
	e.unset = unset
	return e
}

// Placeholder sets the text displayed while Unset is true (default "None").
func (e *ColorFieldElement) Placeholder(text string) *ColorFieldElement {
	e.placeholder, e.hasPlaceholder = text, true
	return e
}

// OnClear sets a callback to clear the color, displaying clear buttons in the
// field and popover footer while !Unset, and enabling Agent set_value("").
func (e *ColorFieldElement) OnClear(fn func(cx *Cx)) *ColorFieldElement {
	e.onClear = fn
	return e
}

// Compact renders the trigger as a compact square color swatch suitable for
// toolbars (default false).
func (e *ColorFieldElement) Compact(compact bool) *ColorFieldElement {
	e.compact = compact
	return e
}

// Format sets the initial input format inside the popup ColorPicker.
func (e *ColorFieldElement) Format(format ColorInputFormat) *ColorFieldElement {
	e.format, e.hasFormat = format, true
	return e
}

// Swatches configures preset color buttons inside the popup ColorPicker.
func (e *ColorFieldElement) Swatches(swatches ...ColorSwatch) *ColorFieldElement {
	e.swatches = swatches
	return e
}

// Label sets the semantic label of the color well.
func (e *ColorFieldElement) Label(label string) *ColorFieldElement {
	e.label, e.hasLabel = label, true
	return e
}

// ReadOnly keeps the color well focusable without opening edits or accepting
// Agent set_value.
func (e *ColorFieldElement) ReadOnly(readOnly bool) *ColorFieldElement {
	e.readOnly = readOnly
	return e
}

// Disabled disables interaction with the color field.
func (e *ColorFieldElement) Disabled(disabled bool) *ColorFieldElement {
	e.disabled = disabled
	return e
}

// Invalid marks the color field as having failed validation.
func (e *ColorFieldElement) Invalid(invalid bool) *ColorFieldElement {
	e.setInvalid(invalid)
	return e
}

type colorPickerState struct {
	h, s, v, a      float32 // canonical HSVA preserved across V=0 / S=0 drags
	lastExternal    uint32  // packed RGBA8 of last synced external Color
	hasExternal     bool
	mode            ColorInputFormat
	hasMode         bool
	lastExtFormat   ColorInputFormat
	hexDraft        string
	hexInvalid      bool
	hexEditing      bool
	open            bool // ColorField popup open state
	openOrigin      Color
	openOriginUnset bool
	svImg           *ImageData
	svHueKey        int16 // quantized H*10 cached in svImg (-1 uninit)
	alphaImg        *ImageData
	alphaRGBKey     uint32
	alphaW          int
	alphaH          int
	alphaCell       int
	alphaRTL        bool
}

type colorAlphaTask struct {
	trackID string
	st      *colorPickerState
	key     string
	rgbKey  uint32
	rtl     bool
}

var (
	hueBarLTROnce   sync.Once
	hueBarLTRImg    *ImageData
	hueBarRTLOnce   sync.Once
	hueBarRTLImg    *ImageData
	checkerOnce     sync.Once
	checkerImg      *ImageData
	unsetSlashOnce  sync.Once
	unsetSlashCache *ImageData
)

func hueBarImage(rtl bool) *ImageData {
	if rtl {
		hueBarRTLOnce.Do(func() {
			hueBarRTLImg = NewImage(renderHueRGBA(true))
		})
		return hueBarRTLImg
	}
	hueBarLTROnce.Do(func() {
		hueBarLTRImg = NewImage(renderHueRGBA(false))
	})
	return hueBarLTRImg
}

func renderHueRGBA(rtl bool) *image.RGBA {
	rgba := image.NewRGBA(image.Rect(0, 0, colorHueTextureWidth, 1))
	for x := range colorHueTextureWidth {
		t := float32(x) / float32(colorHueTextureWidth-1)
		if rtl {
			t = 1 - t
		}
		c := HSV(t*360, 1, 1)
		rgba.SetRGBA(x, 0, color.RGBA{
			R: quantize8(c.R),
			G: quantize8(c.G),
			B: quantize8(c.B),
			A: 255,
		})
	}
	return rgba
}

func checkerboardSwatchImage() *ImageData {
	checkerOnce.Do(func() {
		const size, cell = 32, 8
		rgba := image.NewRGBA(image.Rect(0, 0, size, size))
		for y := range size {
			for x := range size {
				v := uint8(255)
				if ((x/cell)+(y/cell))%2 == 1 {
					v = 204
				}
				rgba.SetRGBA(x, y, color.RGBA{R: v, G: v, B: v, A: 255})
			}
		}
		checkerImg = NewImage(rgba)
	})
	return checkerImg
}

func unsetSlashImage() *ImageData {
	unsetSlashOnce.Do(func() {
		const size = 32
		rgba := image.NewRGBA(image.Rect(0, 0, size, size))
		// Supersampled anti-aliased diagonal slash from bottom-left to top-right.
		const halfWidth = 1.6
		const sub = 4
		for y := range size {
			for x := range size {
				cov := 0.0
				for sy := range sub {
					py := float64(y) + (float64(sy)+0.5)/sub
					for sx := range sub {
						px := float64(x) + (float64(sx)+0.5)/sub
						// Distance to line px + py = size - 1, clipped inside margin.
						if px < 3 || px > size-3 || py < 3 || py > size-3 {
							continue
						}
						dist := math.Abs(px+py-float64(size-1)) / math.Sqrt2
						if dist <= halfWidth {
							cov += 1
						}
					}
				}
				alpha := cov / (sub * sub)
				if alpha <= 0 {
					continue
				}
				// Premultiplied #dc2626 slash.
				a := uint8(math.Round(alpha * 255))
				rgba.SetRGBA(x, y, color.RGBA{
					R: uint8(math.Round(0.863 * alpha * 255)),
					G: uint8(math.Round(0.149 * alpha * 255)),
					B: uint8(math.Round(0.149 * alpha * 255)),
					A: a,
				})
			}
		}
		unsetSlashCache = NewImage(rgba)
	})
	return unsetSlashCache
}

func renderSVRGBA(hue float32) *image.RGBA {
	rgba := image.NewRGBA(image.Rect(0, 0, colorSVTextureSize, colorSVTextureSize))
	for y := range colorSVTextureSize {
		v := 1 - float32(y)/float32(colorSVTextureSize-1)
		for x := range colorSVTextureSize {
			s := float32(x) / float32(colorSVTextureSize-1)
			c := HSV(hue, s, v)
			rgba.SetRGBA(x, y, color.RGBA{
				R: quantize8(c.R),
				G: quantize8(c.G),
				B: quantize8(c.B),
				A: 255,
			})
		}
	}
	return rgba
}

func renderAlphaRGBA(w, h, cell int, rgb uint32, rtl bool) *image.RGBA {
	rgba := image.NewRGBA(image.Rect(0, 0, w, h))
	fr := float64((rgb>>16)&0xff) / 255
	fg := float64((rgb>>8)&0xff) / 255
	fb := float64(rgb&0xff) / 255
	denom := float64(max(1, w-1))
	for y := range h {
		cy := y / cell
		for x := range w {
			bg := 1.0
			if ((x/cell)+cy)%2 == 1 {
				bg = 204.0 / 255.0
			}
			t := float64(x) / denom
			if rtl {
				t = 1 - t
			}
			inv := 1 - t
			rgba.SetRGBA(x, y, color.RGBA{
				R: uint8(math.Round((bg*inv + fr*t) * 255)),
				G: uint8(math.Round((bg*inv + fg*t) * 255)),
				B: uint8(math.Round((bg*inv + fb*t) * 255)),
				A: 255,
			})
		}
	}
	return rgba
}

func (b *builder) resolveColorAlphaImages() {
	for _, task := range b.colorAlpha {
		track := b.f.byID.get(task.trackID)
		if track == nil || len(track.children) == 0 {
			continue
		}
		imgNode := track.children[0]
		if imgNode.kind != kindImage && len(imgNode.children) > 0 {
			imgNode = imgNode.children[0]
		}
		if imgNode.kind != kindImage {
			continue
		}
		box := imgNode.contentBox()
		pw := box.Width * b.scale * imgNode.zoom
		ph := box.Height * b.scale * imgNode.zoom
		if !(pw > 0) || !(ph > 0) {
			pw, ph = 64, 16
		}
		s := float32(1)
		if pw > colorAlphaMaxWidth {
			s = min(s, float32(colorAlphaMaxWidth)/pw)
		}
		if ph > colorAlphaMaxHeight {
			s = min(s, float32(colorAlphaMaxHeight)/ph)
		}
		wPx := max(16, int(math.Round(float64(pw*s))))
		hPx := max(8, int(math.Round(float64(ph*s))))
		cell := max(2, int(math.Round(float64(8*b.scale*imgNode.zoom*s))))
		st := task.st
		if st.alphaImg == nil || st.alphaImg.rgba == nil ||
			st.alphaW != wPx || st.alphaH != hPx || st.alphaCell != cell ||
			st.alphaRGBKey != task.rgbKey || st.alphaRTL != task.rtl {
			snap := verifyPureValue(b.w, task.key, func() ImageData {
				rgba := renderAlphaRGBA(wPx, hPx, cell, task.rgbKey, task.rtl)
				if st.alphaImg == nil {
					st.alphaImg = NewImage(rgba)
				} else {
					st.alphaImg.Update(rgba)
				}
				return *st.alphaImg
			})
			if st.alphaImg == nil {
				st.alphaImg = &ImageData{}
			}
			*st.alphaImg = snap
			st.alphaW, st.alphaH, st.alphaCell = wPx, hPx, cell
			st.alphaRGBKey, st.alphaRTL = task.rgbKey, task.rtl
		}
		imgNode.img = st.alphaImg
	}
}

func sanitizePickerColor(c Color, alphaEnabled bool) Color {
	out := Color{
		R: float32(clamp01f64(c.R)),
		G: float32(clamp01f64(c.G)),
		B: float32(clamp01f64(c.B)),
		A: float32(clamp01f64(c.A)),
	}
	if !alphaEnabled {
		out.A = 1
	}
	return out
}

func packRGB8(c Color) uint32 {
	return uint32(quantize8(c.R))<<16 | uint32(quantize8(c.G))<<8 | uint32(quantize8(c.B))
}

func packRGBA8(c Color) uint32 {
	return packRGB8(c)<<8 | uint32(quantize8(c.A))
}

func pickerColor(st *colorPickerState, alphaEnabled bool) Color {
	a := float32(1)
	if alphaEnabled {
		a = st.a
	}
	return HSVA(st.h, st.s, st.v, a)
}

func formatPickerHex(c Color, alphaEnabled bool) string {
	if alphaEnabled {
		return c.HexAlphaString()
	}
	return c.HexString()
}

func parseHexForPicker(s string, alphaEnabled, requireHash bool) (Color, bool) {
	s = strings.TrimSpace(s)
	if requireHash && !strings.HasPrefix(s, "#") {
		return Color{}, false
	}
	raw := strings.TrimPrefix(s, "#")
	if !isASCIIHex(raw) {
		return Color{}, false
	}
	c, err := ParseHex(s)
	if err != nil {
		return Color{}, false
	}
	if len(raw) == 8 && !alphaEnabled && quantize8(c.A) != 0xff {
		return Color{}, false
	}
	if !alphaEnabled {
		c.A = 1
	}
	return c, true
}

func syncColorPickerState(st *colorPickerState, value Color, alphaEnabled, hasFormat bool, format ColorInputFormat, focusedHex bool) {
	ext := sanitizePickerColor(value, alphaEnabled)
	extRGBA := packRGBA8(ext)
	if !st.hasExternal {
		st.h, st.s, st.v = ext.HSV()
		st.a = ext.A
		st.openOrigin = ext
		st.lastExternal = extRGBA
		st.hasExternal = true
		st.hexDraft = formatPickerHex(ext, alphaEnabled)
		st.hexInvalid = false
		st.hexEditing = false
		st.svHueKey = -1
	} else if extRGBA != st.lastExternal {
		nh, ns, nv := ext.HSV()
		// Preserve the previous hue across black/white/gray transitions.
		if ns > 0 && nv > 0 {
			st.h = nh
		}
		st.s, st.v, st.a = ns, nv, ext.A
		st.lastExternal = extRGBA
		st.hexDraft = formatPickerHex(ext, alphaEnabled)
		st.hexInvalid = false
		st.hexEditing = false
	}
	if format > ColorFormatHSV {
		format = ColorFormatHex
	}
	if !st.hasMode {
		if hasFormat {
			st.mode = format
			st.lastExtFormat = format
		} else {
			st.mode = ColorFormatHex
		}
		st.hasMode = true
	} else if hasFormat && format != st.lastExtFormat {
		st.mode = format
		st.lastExtFormat = format
	}
	if !focusedHex && !st.hexEditing && !st.hexInvalid {
		st.hexDraft = formatPickerHex(pickerColor(st, alphaEnabled), alphaEnabled)
	}
}

func applyColorToState(st *colorPickerState, c Color, alphaEnabled, keepHue bool) Color {
	c = sanitizePickerColor(c, alphaEnabled)
	nh, ns, nv := c.HSV()
	if !keepHue && ns > 0 && nv > 0 {
		st.h = nh
	}
	st.s, st.v, st.a = ns, nv, c.A
	st.lastExternal = packRGBA8(c)
	st.hasExternal = true
	st.hexDraft = formatPickerHex(c, alphaEnabled)
	st.hexInvalid = false
	st.hexEditing = false
	return c
}

func (e *ColorPickerElement) lowerControl(b *builder, _ View, scope string, direction LayoutDirection, disabled bool) *DivElement {
	if b.formReadOnly() && !e.readOnly {
		local := *e
		local.readOnly = true
		e = &local
	}
	th := b.th
	str := b.appStrings()
	full := joinID(scope, e.id)
	disabled = disabled || e.disabled
	root := &DivElement{base: e.base}
	root.Role(RoleGroup).Disabled(disabled)
	if !root.hasLabel {
		root.Label(str.ColorPicker)
	}
	m := b.controlMetrics(&e.style)
	def := &Style{}
	def.Column().Width(colorPickerDefaultWidth).Gap(8).AlignSelf(Start).TextColor(th.Text).applyControlBodyDefaults(m.fontSize)
	if e.shared == nil {
		def.Padding(12).Background(th.Surface).Border(1, th.Border).Radius(m.radius)
	}
	root.defaults = def
	if e.id == "" {
		b.errorf("ColorPicker needs an ID")
		return root
	}

	var st *colorPickerState
	if e.shared != nil {
		st = e.shared
	} else {
		storage := b.state(full)
		if existing, ok := storage.comp.(*colorPickerState); ok {
			st = existing
		} else {
			st = &colorPickerState{svHueKey: -1}
			storage.comp = st
		}
	}

	hexID := joinID(full, "hex")
	focusedHex := b.w.focus == hexID || onOrIn(b.w.focus, joinID(hexID, "menu"))
	syncColorPickerState(st, e.value, e.alpha, e.hasFormat, e.format, focusedHex)

	curColor := pickerColor(st, e.alpha)
	emitChange := func(cx *Cx, next Color, end bool) {
		if e.readOnly || disabled {
			return
		}
		if e.onChange != nil {
			e.onChange(cx, next)
		}
		if end && e.onChangeEnd != nil {
			e.onChangeEnd(cx, next)
		}
	}
	emitCurrent := func(cx *Cx, end bool) Color {
		next := pickerColor(st, e.alpha)
		st.lastExternal = packRGBA8(next)
		st.hasExternal = true
		st.hexDraft = formatPickerHex(next, e.alpha)
		st.hexInvalid = false
		st.hexEditing = false
		emitChange(cx, next, end)
		cx.w.markDirty()
		return next
	}

	// Update 64x64 SV texture only when quantized hue changes.
	hueKey := int16(math.Round(float64(st.h) * 10))
	if st.svImg == nil || st.svHueKey != hueKey {
		snap := verifyPureValue(b.w, "colorpicker sv:"+full, func() ImageData {
			rgba := renderSVRGBA(st.h)
			if st.svImg == nil {
				st.svImg = NewImage(rgba)
			} else {
				st.svImg.Update(rgba)
			}
			return *st.svImg
		})
		if st.svImg == nil {
			st.svImg = &ImageData{}
		}
		*st.svImg = snap
		st.svHueKey = hueKey
	}

	rtl := e.style.layoutDirection.resolve(direction) == LayoutDirectionRightToLeft
	root.Child(e.buildColorArea(th, str, st, curColor, disabled, emitCurrent))
	root.Child(e.buildColorHueBar(th, str, full, st, rtl, disabled, emitCurrent))
	if e.alpha {
		root.Child(e.buildColorAlphaBar(b, th, str, full, st, curColor, rtl, disabled, emitCurrent))
	}
	if !e.hidePreview {
		originColor := st.openOrigin
		if e.hasOrigin {
			originColor = sanitizePickerColor(e.origin, e.alpha)
		}
		root.Child(e.buildColorPreview(th, str, st, curColor, originColor, e.originUnset, disabled, emitChange))
	}
	if !e.hideInputs {
		root.Child(e.buildColorInputs(b, th, str, full, st, curColor, disabled, emitChange))
	}
	if len(e.swatches) > 0 {
		root.Child(e.buildColorSwatches(th, str, st, curColor, disabled, emitChange))
	}
	return root
}

func wrapColorImageFrame(th *Theme, img *ImageElement, padX, padY, radius float32) *DivElement {
	return Div().Absolute().Left(padX).Right(padX).Top(padY).Bottom(padY).
		Radius(radius).Border(1, th.Border).OverflowHidden().
		Child(img.Fit(FitFill).SizeFull())
}

func colorThumb(th *Theme, fill Color, focused bool) *DivElement {
	outer := Div().Size(colorThumbSize).Shrink(0).Radius(colorThumbSize/2).Background(White).Padding(2).
		Border(1, RGBA(0x000000, 0.45))
	if focused {
		outer.BorderColor(th.Focus)
	}
	outer.Child(Div().SizeFull().Radius((colorThumbSize - 4) / 2).Background(fill))
	return outer
}

func (e *ColorPickerElement) buildColorArea(
	th *Theme, str *Strings, st *colorPickerState, cur Color, disabled bool,
	emit func(*Cx, bool) Color,
) *DivElement {
	opaqueFill := HSV(st.h, st.s, st.v)
	sPct := int(math.Round(float64(st.s * 100)))
	vPct := int(math.Round(float64(st.v * 100)))
	valueText := str.ColorSaturationBrightness(sPct, vPct, formatPickerHex(cur, e.alpha))

	area := Div().ID("area").Role(RoleSlider).Label(str.ColorArea).
		Focusable().WidthFull().Height(colorAreaHeight).Cursor(CursorPointer)
	area.attrs().valueText = valueText
	area.attrs().semReadOnly = e.readOnly
	if disabled {
		area.Opacity(0.5).Cursor(CursorDefault)
	}
	if !e.readOnly && !disabled {
		// 2D SV area keeps default TouchNone when ADR-085 lands; guard against unexpected phases (e.g., future DragCancel rollback).
		area.OnDrag(func(cx *Cx, ev DragEvent) {
			if ev.Phase != DragStart && ev.Phase != DragMove && ev.Phase != DragEnd {
				return
			}
			if ev.Width > colorThumbSize && ev.Height > colorThumbSize {
				st.s = float32(clamp01f64((ev.LocalX - colorThumbPad) / (ev.Width - colorThumbSize)))
				st.v = float32(clamp01f64(1 - (ev.LocalY-colorThumbPad)/(ev.Height-colorThumbSize)))
				emit(cx, ev.Phase == DragEnd)
				return
			}
			if ev.Phase == DragEnd {
				emit(cx, true)
			}
		})
		area.OnKeyDown(func(cx *Cx, ev KeyEvent) bool {
			if ev.Mods != 0 && ev.Mods != ModShift {
				return false
			}
			step := float32(0.01)
			if ev.Mods == ModShift {
				step = 0.10
			}
			ns, nv := st.s, st.v
			switch ev.Key {
			case KeyLeft:
				ns = float32(clamp01f64(ns - step))
			case KeyRight:
				ns = float32(clamp01f64(ns + step))
			case KeyUp:
				nv = float32(clamp01f64(nv + step))
			case KeyDown:
				nv = float32(clamp01f64(nv - step))
			case KeyPageUp:
				if ev.Mods != 0 {
					return false
				}
				nv = float32(clamp01f64(nv + 0.10))
			case KeyPageDown:
				if ev.Mods != 0 {
					return false
				}
				nv = float32(clamp01f64(nv - 0.10))
			case KeyHome:
				if ev.Mods != 0 {
					return false
				}
				ns = 0
			case KeyEnd:
				if ev.Mods != 0 {
					return false
				}
				ns = 1
			default:
				return false
			}
			st.s, st.v = ns, nv
			emit(cx, true)
			return true
		})
	}

	// Inset the SV image by thumb radius so the 14px reticle stays strictly inside ownInk at all edges.
	img := wrapColorImageFrame(th, Image(st.svImg), colorThumbPad, colorThumbPad, th.RadiusSmall)
	overlay := Div().Absolute().Inset(0).LayoutDirection(LayoutDirectionLeftToRight).Column().Child(
		Div().Grow(1-st.v).Basis(0),
		Div().Row().Height(colorThumbSize).Shrink(0).Child(
			Div().Grow(st.s).Basis(0),
			colorThumb(th, opaqueFill, false),
			Div().Grow(1-st.s).Basis(0),
		),
		Div().Grow(st.v).Basis(0),
	)
	area.Child(img, overlay)
	return area
}

type colorBarSliderConfig struct {
	id        string
	label     string
	value     float32
	minVal    float32
	maxVal    float32
	stepSmall float32
	stepLarge float32
	homeVal   float32
	endVal    float32
	valueText string
	thumbFill Color
	rtl       bool
	disabled  bool
	readOnly  bool
	img       *ImageElement
	onValue   func(cx *Cx, v float32, end bool)
}

func buildColorBarSlider(th *Theme, cfg colorBarSliderConfig) *DivElement {
	frac := float32(0)
	if cfg.maxVal > cfg.minVal {
		frac = float32(clamp01f64((cfg.value - cfg.minVal) / (cfg.maxVal - cfg.minVal)))
	}
	bar := Div().ID(cfg.id).Role(RoleSlider).Label(cfg.label).
		Focusable().WidthFull().Height(colorBarHeight).Cursor(CursorPointer)
	a := bar.attrs()
	a.valueText = cfg.valueText
	a.semReadOnly = cfg.readOnly
	if cfg.disabled {
		bar.Opacity(0.5).Cursor(CursorDefault)
	}

	spec := &sliderSpec{
		value: cfg.value,
		min:   cfg.minVal,
		max:   cfg.maxVal,
		step:  cfg.stepSmall,
	}
	if cfg.readOnly || cfg.disabled {
		// Preserve min/max range for accessibility while blocking edits.
		a.valueActions = &valueActions{set: nil}
	} else {
		spec.set = func(cx *Cx, v float32, relative bool) {
			if relative {
				v = cfg.value + v*cfg.stepSmall
			}
			v = max(cfg.minVal, min(cfg.maxVal, v))
			cfg.onValue(cx, v, true)
		}
		// Horizontal slider bars should opt into TouchPanY when ADR-085 lands; guard unexpected phases (e.g., future DragCancel).
		bar.OnDrag(func(cx *Cx, ev DragEvent) {
			if ev.Phase != DragStart && ev.Phase != DragMove && ev.Phase != DragEnd {
				return
			}
			if span := ev.Width - colorThumbSize; span > 0 {
				localX := ev.LocalX
				if cfg.rtl {
					localX = ev.Width - localX
				}
				f := float32(clamp01f64((localX - colorThumbPad) / span))
				cfg.onValue(cx, cfg.minVal+f*(cfg.maxVal-cfg.minVal), ev.Phase == DragEnd)
				return
			}
			if ev.Phase == DragEnd {
				cfg.onValue(cx, cfg.value, true)
			}
		})
		bar.OnKeyDown(func(cx *Cx, ev KeyEvent) bool {
			if ev.Mods != 0 && ev.Mods != ModShift {
				return false
			}
			key := ev.Key
			if cfg.rtl {
				key = LayoutDirectionRightToLeft.logicalHorizontalKey(key)
			}
			step := cfg.stepSmall
			if ev.Mods == ModShift {
				step = cfg.stepLarge
			}
			var next float32
			switch key {
			case KeyLeft, KeyDown:
				next = max(cfg.minVal, cfg.value-step)
			case KeyRight, KeyUp:
				next = min(cfg.maxVal, cfg.value+step)
			case KeyPageDown:
				if ev.Mods != 0 {
					return false
				}
				next = max(cfg.minVal, cfg.value-cfg.stepLarge)
			case KeyPageUp:
				if ev.Mods != 0 {
					return false
				}
				next = min(cfg.maxVal, cfg.value+cfg.stepLarge)
			case KeyHome:
				if ev.Mods != 0 {
					return false
				}
				next = cfg.homeVal
			case KeyEnd:
				if ev.Mods != 0 {
					return false
				}
				next = cfg.endVal
			default:
				return false
			}
			cfg.onValue(cx, next, true)
			return true
		})
	}
	bar.slider = spec

	imgFrame := wrapColorImageFrame(th, cfg.img, colorThumbPad, 2, pillRadius)

	leftGrow, rightGrow := frac, 1-frac
	if cfg.rtl {
		leftGrow, rightGrow = rightGrow, leftGrow
	}
	// Grow factors already follow the physical gradient and pointer coordinates.
	overlay := Div().Absolute().Inset(0).LayoutDirection(LayoutDirectionLeftToRight).Row().AlignItems(Center).Child(
		Div().Grow(leftGrow).Basis(0),
		colorThumb(th, cfg.thumbFill, false),
		Div().Grow(rightGrow).Basis(0),
	)
	bar.Child(imgFrame, overlay)
	return bar
}

func (e *ColorPickerElement) buildColorHueBar(
	th *Theme, str *Strings, _ string, st *colorPickerState, rtl, disabled bool,
	emit func(*Cx, bool) Color,
) *DivElement {
	deg := int(math.Round(float64(st.h)))
	return buildColorBarSlider(th, colorBarSliderConfig{
		id:        "hue",
		label:     str.ColorHue,
		value:     st.h,
		minVal:    0,
		maxVal:    360,
		stepSmall: 1,
		stepLarge: 15,
		homeVal:   0,
		endVal:    359,
		valueText: str.Degrees(deg),
		thumbFill: HSV(st.h, 1, 1),
		rtl:       rtl,
		disabled:  disabled,
		readOnly:  e.readOnly,
		img:       Image(hueBarImage(rtl)),
		onValue: func(cx *Cx, v float32, end bool) {
			st.h = max(0, min(360, v))
			emit(cx, end)
		},
	})
}

func (e *ColorPickerElement) buildColorAlphaBar(
	b *builder, th *Theme, str *Strings, full string, st *colorPickerState, cur Color, rtl, disabled bool,
	emit func(*Cx, bool) Color,
) *DivElement {
	pct := float32(math.Round(float64(st.a * 100)))
	imgEl := Image(nil)
	b.colorAlpha = append(b.colorAlpha, colorAlphaTask{
		trackID: joinID(full, "alpha"),
		st:      st,
		key:     "colorpicker alpha:" + full,
		rgbKey:  packRGB8(cur),
		rtl:     rtl,
	})
	return buildColorBarSlider(th, colorBarSliderConfig{
		id:        "alpha",
		label:     str.ColorAlpha,
		value:     pct,
		minVal:    0,
		maxVal:    100,
		stepSmall: 1,
		stepLarge: 10,
		homeVal:   0,
		endVal:    100,
		valueText: strconv.Itoa(int(pct)) + "%",
		thumbFill: cur,
		rtl:       rtl,
		disabled:  disabled,
		readOnly:  e.readOnly,
		img:       imgEl,
		onValue: func(cx *Cx, v float32, end bool) {
			st.a = float32(clamp01f64(v / 100))
			emit(cx, end)
		},
	})
}

func (e *ColorPickerElement) buildColorPreview(
	th *Theme, str *Strings, st *colorPickerState, cur, origin Color, originUnset, disabled bool,
	emitChange func(*Cx, Color, bool),
) *DivElement {
	preview := Div().ID("preview").Row().AlignItems(Center).Height(24).WidthFull().
		Radius(th.Radius).Border(1, th.Border).OverflowHidden()
	makeHalf := func(id string, c Color, unset bool) *DivElement {
		box := Div().ID(id).Grow(1).Basis(0).HeightFull()
		if unset {
			box.Background(th.Surface).Child(Image(unsetSlashImage()).ID("slash").Fit(FitContain).SizeFull())
			return box
		}
		if c.A < 1 {
			box.Child(
				Image(checkerboardSwatchImage()).ID("checker").Fit(FitCover).SizeFull(),
				Div().ID("fill").Absolute().Inset(0).Background(c),
			)
		} else {
			box.Background(c)
		}
		return box
	}
	oldBox := makeHalf("origin", origin, originUnset)
	if !originUnset && !e.readOnly && !disabled {
		oldBox.Role(RoleButton).Label(str.ColorRestorePrevious).Cursor(CursorPointer).OnClick(func(cx *Cx) {
			next := applyColorToState(st, origin, e.alpha, false)
			emitChange(cx, next, true)
		})
	}
	preview.Child(oldBox, Div().Width(1).HeightFull().Background(th.Border), makeHalf("current", cur, false))
	return preview
}

func (e *ColorPickerElement) buildColorInputs(
	b *builder, th *Theme, str *Strings, full string, st *colorPickerState, cur Color, disabled bool,
	emitChange func(*Cx, Color, bool),
) *DivElement {
	box := Div().Column().WidthFull()
	formatBtn := Button("format", st.mode.label()).Label(str.ColorFormat(st.mode.label())).
		Disabled(disabled).PaddingX(8).Shrink(0).
		OnClick(func(cx *Cx) {
			st.mode = st.mode.next()
			st.hexDraft = formatPickerHex(pickerColor(st, e.alpha), e.alpha)
			st.hexInvalid = false
			st.hexEditing = false
			cx.w.markDirty()
		})

	if st.mode == ColorFormatHex {
		row := Div().Row().AlignItems(Center).Gap(6).WidthFull()
		canonical := formatPickerHex(cur, e.alpha)
		commitHex := func(cx *Cx) bool {
			if e.readOnly || disabled {
				return false
			}
			trimmed := strings.TrimSpace(st.hexDraft)
			if trimmed == canonical && !st.hexInvalid {
				st.hexEditing = false
				return false
			}
			parsed, ok := parseHexForPicker(trimmed, e.alpha, false)
			if !ok {
				if !st.hexInvalid {
					st.hexInvalid = true
					cx.w.markDirty()
					return true
				}
				return false
			}
			next := applyColorToState(st, parsed, e.alpha, false)
			emitChange(cx, next, true)
			cx.w.markDirty()
			return true
		}
		field := TextField("hex", st.hexDraft).Label(str.ColorHex).
			ReadOnly(e.readOnly).Disabled(disabled).Grow(1).MinWidth(0).
			OnChange(func(cx *Cx, v string) {
				st.hexDraft = v
				st.hexEditing = true
				cx.w.markDirty()
			}).
			OnSubmit(func(cx *Cx) {
				commitHex(cx)
			})
		if st.hexInvalid {
			field.BorderColor(th.Danger)
			field.attrs().invalid = true
		}
		div := field.lowerWithMetrics(th, field.value, nil, b.controlMetrics(&e.style), false)
		div.tf.dynamicValue = true
		div.tf.onBlur = commitHex
		div.tf.onKey = func(cx *Cx, ev KeyEvent) bool {
			if ev.Key == KeyEscape && ev.Mods == 0 &&
				(st.hexInvalid || (st.hexEditing && strings.TrimSpace(st.hexDraft) != canonical)) {
				st.hexDraft = canonical
				st.hexInvalid = false
				st.hexEditing = false
				if n := cx.w.presented.byID.get(joinID(full, "hex")); n != nil {
					cx.w.refreshField(n, causeEvent)
				}
				cx.w.markDirty()
				return true
			}
			return false
		}
		row.Child(formatBtn, div)
		box.Child(row, Div().Size(0).Child(Div().ID("empty").Size(0)))
		return box
	}

	channels := e.channelSpecs(str, st, cur)
	buildChannel := func(ch colorChannelSpec) *DivElement {
		nf := NumberField(ch.id, ch.val).Label(ch.label).Min(0).Max(ch.max).Step(1).Precision(0).
			ReadOnly(e.readOnly).Disabled(disabled).Grow(1).MinWidth(0).Width(0).
			OnChange(func(cx *Cx, v float64) {
				if e.readOnly || disabled {
					return
				}
				ch.apply(cx, float32(v))
			})
		return Div().Column().Gap(2).Grow(1).Basis(0).MinWidth(0).Child(
			Text(ch.short).FontSize(11).TextColor(th.TextMuted),
			nf,
		)
	}
	row1 := Div().Row().AlignItems(Center).Gap(6).WidthFull().Child(formatBtn)
	if len(channels) <= 3 {
		for _, ch := range channels {
			row1.Child(buildChannel(ch))
		}
		box.Child(row1, Div().Size(0).Child(Div().ID("empty").Size(0)))
		return box
	}
	// Four channels (with alpha) split cleanly into two balanced rows so every
	// NumberField keeps ample width for 3-digit values and steppers.
	row1.Child(buildChannel(channels[0]), buildChannel(channels[1]))
	row2 := Div().Row().AlignItems(Center).Gap(6).PaddingTop(6).WidthFull().Child(buildChannel(channels[2]), buildChannel(channels[3]))
	box.Child(row1, row2)
	return box
}

type colorChannelSpec struct {
	id, label, short string
	max, val         float64
	apply            func(cx *Cx, v float32)
}

func roundedInputHue(h float32) float64 {
	return normalizeHue(float32(math.Round(float64(h))))
}

func (e *ColorPickerElement) channelSpecs(str *Strings, st *colorPickerState, cur Color) []colorChannelSpec {
	var specs []colorChannelSpec
	switch st.mode {
	case ColorFormatRGB:
		r, g, b := float64(quantize8(cur.R)), float64(quantize8(cur.G)), float64(quantize8(cur.B))
		setRGB := func(cx *Cx, nr, ng, nb uint8) {
			next := Color{R: float32(nr) / 255, G: float32(ng) / 255, B: float32(nb) / 255, A: cur.A}
			next = applyColorToState(st, next, e.alpha, false)
			if e.onChange != nil {
				e.onChange(cx, next)
			}
			if e.onChangeEnd != nil {
				e.onChangeEnd(cx, next)
			}
		}
		specs = []colorChannelSpec{
			{"r", str.ColorRed, "R", 255, r, func(cx *Cx, v float32) { setRGB(cx, uint8(clamp01f64(v/255)*255), uint8(g), uint8(b)) }},
			{"g", str.ColorGreen, "G", 255, g, func(cx *Cx, v float32) { setRGB(cx, uint8(r), uint8(clamp01f64(v/255)*255), uint8(b)) }},
			{"b", str.ColorBlue, "B", 255, b, func(cx *Cx, v float32) { setRGB(cx, uint8(r), uint8(g), uint8(clamp01f64(v/255)*255)) }},
		}
	case ColorFormatHSL:
		lh, ls, ll := cur.HSL()
		if ls == 0 {
			lh = float32(normalizeHue(st.h))
		}
		hd := roundedInputHue(lh)
		sd := math.Round(float64(ls * 100))
		ld := math.Round(float64(ll * 100))
		setHSL := func(cx *Cx, nh, ns, nl float32) {
			st.h = float32(normalizeHue(nh))
			next := applyColorToState(st, HSLA(nh, ns, nl, cur.A), e.alpha, true)
			if e.onChange != nil {
				e.onChange(cx, next)
			}
			if e.onChangeEnd != nil {
				e.onChangeEnd(cx, next)
			}
		}
		specs = []colorChannelSpec{
			{"h", str.ColorHue, "H", 359, hd, func(cx *Cx, v float32) { setHSL(cx, v, ls, ll) }},
			{"s", str.ColorSaturation, "S", 100, sd, func(cx *Cx, v float32) { setHSL(cx, lh, v/100, ll) }},
			{"l", str.ColorLightness, "L", 100, ld, func(cx *Cx, v float32) { setHSL(cx, lh, ls, v/100) }},
		}
	case ColorFormatHSV:
		hd := roundedInputHue(st.h)
		sd := math.Round(float64(st.s * 100))
		vd := math.Round(float64(st.v * 100))
		setHSV := func(cx *Cx, nh, ns, nv float32) {
			st.h = float32(normalizeHue(nh))
			st.s = float32(clamp01f64(ns))
			st.v = float32(clamp01f64(nv))
			next := pickerColor(st, e.alpha)
			st.lastExternal = packRGBA8(next)
			st.hasExternal = true
			st.hexDraft = formatPickerHex(next, e.alpha)
			st.hexInvalid = false
			st.hexEditing = false
			if e.onChange != nil {
				e.onChange(cx, next)
			}
			if e.onChangeEnd != nil {
				e.onChangeEnd(cx, next)
			}
		}
		specs = []colorChannelSpec{
			{"h", str.ColorHue, "H", 359, hd, func(cx *Cx, v float32) { setHSV(cx, v, st.s, st.v) }},
			{"s", str.ColorSaturation, "S", 100, sd, func(cx *Cx, v float32) { setHSV(cx, st.h, v/100, st.v) }},
			{"v", str.ColorBrightness, "V", 100, vd, func(cx *Cx, v float32) { setHSV(cx, st.h, st.s, v/100) }},
		}
	}
	if e.alpha {
		ad := math.Round(float64(st.a * 100))
		specs = append(specs, colorChannelSpec{
			"a", str.ColorAlpha, "A", 100, ad, func(cx *Cx, v float32) {
				st.a = float32(clamp01f64(v / 100))
				next := pickerColor(st, true)
				st.lastExternal = packRGBA8(next)
				st.hasExternal = true
				st.hexDraft = formatPickerHex(next, true)
				st.hexInvalid = false
				st.hexEditing = false
				if e.onChange != nil {
					e.onChange(cx, next)
				}
				if e.onChangeEnd != nil {
					e.onChangeEnd(cx, next)
				}
			},
		})
	}
	return specs
}

func (e *ColorPickerElement) buildColorSwatches(
	th *Theme, str *Strings, st *colorPickerState, cur Color, disabled bool,
	emitChange func(*Cx, Color, bool),
) *DivElement {
	group := Div().ID("swatches").Role(RoleGroup).Label(str.ColorSwatches).Row().FlexWrap().Gap(6).WidthFull()
	curRGBA := packRGBA8(cur)
	for i, sw := range e.swatches {
		sw := sw
		sc := sanitizePickerColor(sw.Color, e.alpha)
		label := sw.Label
		if label == "" {
			label = formatPickerHex(sc, e.alpha)
		}
		selected := packRGBA8(sc) == curRGBA
		btn := Div().ID("swatch-"+strconv.Itoa(i)).Role(RoleButton).Label(label).Tooltip(label).
			Selected(selected).Focusable().Size(22).Radius(th.RadiusSmall).Shrink(0).
			Border(1, th.BorderStrong).OverflowHidden().Cursor(CursorPointer)
		if selected {
			btn.Border(2, th.Accent)
		}
		if disabled {
			btn.Opacity(0.5).Cursor(CursorDefault)
		}
		if sc.A < 1 {
			btn.Child(
				Image(checkerboardSwatchImage()).ID("checker").Fit(FitCover).SizeFull(),
				Div().ID("fill").Absolute().Inset(0).Background(sc),
			)
		} else {
			btn.Background(sc)
		}
		if !e.readOnly && !disabled {
			btn.OnClick(func(cx *Cx) {
				next := applyColorToState(st, sc, e.alpha, false)
				emitChange(cx, next, true)
			})
		}
		group.Child(btn)
	}
	return group
}

func (e *ColorFieldElement) lowerControl(b *builder, _ View, scope string, _ LayoutDirection, disabled bool) *DivElement {
	if b.formReadOnly() && !e.readOnly {
		local := *e
		local.readOnly = true
		e = &local
	}
	th := b.th
	str := b.appStrings()
	full := joinID(scope, e.id)
	disabled = disabled || e.disabled
	cur := sanitizePickerColor(e.value, e.alpha)
	placeholder := str.ColorNone
	if e.hasPlaceholder {
		placeholder = e.placeholder
	}

	invalid := e.isInvalid()
	border := invalidBorderColor(th, invalid)
	root := &DivElement{base: e.base, focusable: true}
	root.Role(RoleColorWell).Disabled(disabled)
	m := b.controlMetrics(&e.style)
	def := &Style{}
	if e.compact {
		def.Row().AlignItems(Center).JustifyContent(Center).Size(max(m.baseHeight-2, 22)).Padding(3).Shrink(0).
			Radius(m.radius).Border(1, border).Background(th.Surface).Cursor(CursorPointer)
	} else {
		def.Row().AlignItems(Center).Gap(m.gap+2).Height(m.minHeight).PaddingX(m.fieldPadX).
			Radius(m.radius).Border(1, border).Background(th.Surface).TextColor(th.Text).
			applyControlBodyDefaults(m.fontSize).MinWidth(120).Cursor(CursorPointer)
		root.flags |= divSingleLineTextControl
	}
	th.fastTransition(def)
	root.defaults = def
	root.defStates = inputFocusStates(th, invalid,
		[]func(*Style){func(s *Style) { s.Background(th.SurfaceHover) }},
		[]func(*Style){func(s *Style) { s.Opacity(0.5).Cursor(CursorDefault) }},
	)

	if e.id == "" {
		b.errorf("ColorField needs an ID")
		return root
	}

	storage := b.state(full)
	st, ok := storage.comp.(*colorPickerState)
	if !ok {
		st = &colorPickerState{svHueKey: -1}
		storage.comp = st
	}
	if e.readOnly || disabled {
		st.open = false
	}
	open := st.open && !e.readOnly && !disabled
	if !open {
		// Escape dismisses the popover before the Hex editor can cancel its draft.
		st.hexEditing, st.hexInvalid = false, false
		// Drop popup-only pixel textures when closed so idle fields keep minimal memory.
		st.svImg, st.svHueKey = nil, -1
		st.alphaImg, st.alphaW, st.alphaH = nil, 0, 0
	}
	syncColorPickerState(st, cur, e.alpha, e.hasFormat, e.format, false)

	a := root.ownAttrs()
	if e.unset {
		a.value = ""
		a.valueText = ""
		if placeholder != "" {
			a.valueText = placeholder
		}
	} else {
		hex := formatPickerHex(cur, e.alpha)
		a.value = hex
	}
	a.semReadOnly = e.readOnly

	if !e.readOnly && !disabled {
		root.Expanded(open)
		a.valueActions = &valueActions{
			set: func(cx *Cx, raw string) bool {
				if raw == "" {
					if e.onClear == nil {
						return false
					}
					st.open = false
					e.onClear(cx)
					cx.w.markDirty()
					return true
				}
				parsed, ok := parseHexForPicker(raw, e.alpha, true)
				if !ok {
					return false
				}
				next := applyColorToState(st, parsed, e.alpha, false)
				st.open = false
				if e.onChange != nil {
					e.onChange(cx, next)
				}
				if e.onChangeEnd != nil {
					e.onChangeEnd(cx, next)
				}
				cx.w.markDirty()
				return true
			},
		}
		togglePopup := func(cx *Cx) {
			if st.open {
				st.open = false
				if onOrIn(cx.w.focus, joinID(full, "popover")) {
					cx.w.setFocus(full, cx.w.focusVisible)
				}
			} else {
				st.open = true
				st.openOrigin = cur
				st.openOriginUnset = e.unset
			}
			cx.w.markDirty()
		}
		root.OnClick(togglePopup)
		root.OnKeyDown(func(cx *Cx, ev KeyEvent) bool {
			if ev.Key == KeyDown && ev.Mods == ModAlt {
				if !st.open {
					togglePopup(cx)
				}
				return true
			}
			return false
		})
	}

	// Build color swatch preview box.
	swatch := Div().ID("swatch").Radius(th.RadiusSmall).Border(1, th.BorderStrong).OverflowHidden()
	if e.compact {
		swatch.SizeFull()
	} else {
		swatch.Size(18).Shrink(0)
	}
	if e.unset {
		swatch.Background(th.Surface).Child(Image(unsetSlashImage()).ID("slash").Fit(FitContain).SizeFull())
	} else if cur.A < 1 {
		swatch.Child(
			Image(checkerboardSwatchImage()).ID("checker").Fit(FitCover).SizeFull(),
			Div().ID("fill").Absolute().Inset(0).Background(cur),
		)
	} else {
		swatch.Background(cur)
	}

	if e.compact {
		root.Child(swatch)
	} else {
		var labelEl Element
		if e.unset {
			labelEl = (&TextElement{base: base{id: "value"}, text: placeholder}).Truncate().TextColor(th.TextMuted).Grow(1).MinWidth(0)
		} else {
			labelEl = (&TextElement{base: base{id: "value"}, text: formatPickerHex(cur, e.alpha)}).Truncate().Grow(1).MinWidth(0)
		}
		root.Child(swatch, labelEl)
		if e.onClear != nil && !e.unset && !e.readOnly && !disabled {
			clearBtn := Div().ID("clear").Role(RoleButton).Label(str.ClearColor).
				Width(20).Height(20).Shrink(0).Radius(th.RadiusSmall).
				AlignItems(Center).JustifyContent(Center).Cursor(CursorPointer).
				HoverStyle(func(s *Style) { s.Background(th.SurfaceHover) }).
				ActiveStyle(func(s *Style) { s.Background(th.SurfaceActive) }).
				OnClick(func(cx *Cx) {
					st.open = false
					e.onClear(cx)
					if cx.w.focus != full && onOrIn(cx.w.focus, full) {
						cx.w.setFocus(full, cx.w.focusVisible)
					}
					cx.w.markDirty()
				}).
				Child(Icon(IconClose).FontSize(12).TextColor(th.TextMuted))
			root.Child(clearBtn)
		}
		root.Child(Icon(IconChevronDown).ID("chevron").FontSize(m.fontSize).TextColor(th.TextMuted).Shrink(0))
	}

	if open {
		popLabel := e.label
		if popLabel == "" {
			popLabel = str.ChooseColor
		}
		picker := ColorPicker("picker", cur).Alpha(e.alpha).Swatches(e.swatches...).
			OnChange(e.onChange).OnChangeEnd(e.onChangeEnd)
		picker.shared = st
		picker.origin, picker.hasOrigin, picker.originUnset = st.openOrigin, true, st.openOriginUnset
		if e.hasFormat {
			picker.Format(e.format)
		}
		content := Div().Column().Gap(8).Child(picker)
		if e.onClear != nil && !e.unset {
			content.Child(Div().Row().JustifyContent(End).Child(
				Button("clear", str.Clear).OnClick(func(cx *Cx) {
					st.open = false
					e.onClear(cx)
					cx.w.setFocus(full, cx.w.focusVisible)
					cx.w.markDirty()
				}),
			))
		}
		pop := Popover("popover").Label(popLabel).FocusOnOpen(true).
			FontSize(m.fontSize).FontWeight(Regular).LineHeight(0).
			OnDismiss(func(cx *Cx) {
				st.open = false
				cx.w.markDirty()
			}).
			Content(content)
		root.Child(pop)
	}
	return root
}
