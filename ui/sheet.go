package ui

// SheetEdge chooses which window edge a Sheet attaches to and slides from.
type SheetEdge uint8

const (
	// SheetEdgeStart attaches to the logical start edge (left in LTR, right in RTL).
	SheetEdgeStart SheetEdge = iota
	// SheetEdgeEnd attaches to the logical end edge (right in LTR, left in RTL).
	SheetEdgeEnd
	// SheetEdgeBottom attaches to the bottom edge.
	SheetEdgeBottom
	// SheetEdgeTop attaches to the top edge.
	SheetEdgeTop
)

type sheetPhysicalEdge uint8

const (
	sheetPhysicalNone sheetPhysicalEdge = iota
	sheetPhysicalLeft
	sheetPhysicalRight
	sheetPhysicalBottom
	sheetPhysicalTop
)

const (
	defaultSheetHorizontalSize float32 = 320
	defaultSheetVerticalSize   float32 = 360
	sheetModalEdgeMargin       float32 = 48
)

// SheetElement is a slide-over panel attached to one of the window's edges,
// supporting both modal (drawer / bottom sheet with scrim) and non-modal
// (inspector / auxiliary panel) modes. Create it with Sheet().
type SheetElement struct {
	base
	open                 bool
	edge                 SheetEdge
	modal                bool
	size, minSize        float32
	maxSize              float32
	hasSize              bool
	hasMinSize           bool
	hasMaxSize           bool
	title                string
	header               Element
	children             []Element
	footer               Element
	showCloseButton      bool
	hasShowCloseButton   bool
	dismissOnBackdrop    bool
	hasDismissOnBackdrop bool
	dismissOnEscape      bool
	focusOnOpen          bool
	trigger              *Ref
	onDismiss            func(cx *Cx)
}

func (*SheetElement) isElement() {}

// Sheet returns an edge-attached slide-over sheet with the given ID. Render it
// while it is open (or control visibility with Open); it displays above the
// window content along the configured logical edge.
//
// By default a Sheet is modal on SheetEdgeStart with DismissOnBackdrop(true),
// DismissOnEscape(true), and FocusOnOpen(true). When Modal(false) is set, the
// sheet has no backdrop scrim, DismissOnBackdrop defaults to false, and it
// joins non-modal Tab order after Trigger (or at its declaration position).
//
// Its optional close button has ID "close" under the sheet's ID, and scrolling
// content is placed under "body" (<id>/close and <id>/body/<childID>).
func Sheet(id string) *SheetElement {
	return &SheetElement{
		base:            base{id: id, role: RoleDialog},
		open:            true,
		modal:           true,
		dismissOnEscape: true,
		focusOnOpen:     true,
	}
}

// Open controls whether the sheet is shown (default true when rendered).
// Passing false hides the sheet and triggers its exit motion when closing.
func (e *SheetElement) Open(open bool) *SheetElement { e.open = open; return e }

// Edge selects the logical window edge the sheet attaches to (default
// SheetEdgeStart). Start and End mirror automatically in right-to-left layouts.
func (e *SheetElement) Edge(edge SheetEdge) *SheetElement { e.edge = edge; return e }

// Modal selects modal mode (default true). A modal sheet dims the window with
// a scrim, traps keyboard focus, blocks background pointer and Agent input, and
// publishes Modal semantics; a non-modal sheet leaves the background interactive.
func (e *SheetElement) Modal(modal bool) *SheetElement { e.modal = modal; return e }

// Size sets the sheet's size along its slide axis in logical pixels: width for
// Start/End (default 320) and height for Bottom/Top (default 360). Values are
// clamped to the available window layer bounds.
func (e *SheetElement) Size(px float32) *SheetElement {
	if finite(px) && px >= 0 {
		e.size, e.hasSize = px, true
	}
	return e
}

// MinSize sets the minimum size along the sheet's slide axis in logical pixels.
func (e *SheetElement) MinSize(px float32) *SheetElement {
	if finite(px) && px >= 0 {
		e.minSize, e.hasMinSize = px, true
	}
	return e
}

// MaxSize sets the maximum size along the sheet's slide axis in logical pixels.
func (e *SheetElement) MaxSize(px float32) *SheetElement {
	if finite(px) && px >= 0 {
		e.maxSize, e.hasMaxSize = px, true
	}
	return e
}

// Title sets the header title text, which also names the sheet for Agents and
// accessibility unless Label is set explicitly. When Title is non-empty, a
// close button is shown by default unless ShowCloseButton(false) is set.
func (e *SheetElement) Title(title string) *SheetElement { e.title = title; return e }

// Header sets a custom header element shown in the fixed top header area.
// Passing nil (or a typed nil) clears it.
func (e *SheetElement) Header(content Element) *SheetElement {
	if isNilElement(content) {
		content = nil
	}
	e.header = content
	return e
}

// Child appends children to the sheet's scrollable body; nil elements are skipped.
func (e *SheetElement) Child(children ...Element) *SheetElement {
	for _, c := range children {
		if c != nil && !isNilElement(c) {
			e.children = append(e.children, c)
		}
	}
	return e
}

// Footer sets a fixed footer element pinned at the bottom of the sheet.
// Passing nil (or a typed nil) clears it.
func (e *SheetElement) Footer(content Element) *SheetElement {
	if isNilElement(content) {
		content = nil
	}
	e.footer = content
	return e
}

// ShowCloseButton controls whether the header displays a close button (ID
// "close"). By default it is shown whenever Title is non-empty.
func (e *SheetElement) ShowCloseButton(show bool) *SheetElement {
	e.showCloseButton, e.hasShowCloseButton = show, true
	return e
}

// DismissOnBackdrop controls whether clicking outside the sheet (the scrim in
// modal mode, or outside the panel in non-modal mode) calls OnDismiss. Defaults
// to true when Modal(true) and false when Modal(false).
func (e *SheetElement) DismissOnBackdrop(dismiss bool) *SheetElement {
	e.dismissOnBackdrop, e.hasDismissOnBackdrop = dismiss, true
	return e
}

// DismissOnEscape controls whether pressing Escape dismisses the sheet when no
// nested popup above it handles the key (default true).
func (e *SheetElement) DismissOnEscape(dismiss bool) *SheetElement {
	e.dismissOnEscape = dismiss
	return e
}

// FocusOnOpen controls whether opening a non-modal sheet automatically moves
// focus into it (default true). Modal sheets always trap focus inside.
func (e *SheetElement) FocusOnOpen(focus bool) *SheetElement {
	e.focusOnOpen = focus
	return e
}

// Trigger declares the element that opened the sheet, used for non-modal focus
// restoration on close and trigger click suppression when DismissOnBackdrop is enabled.
func (e *SheetElement) Trigger(r *Ref) *SheetElement { e.trigger = r; return e }

// Role overrides the semantic role of the sheet container (default RoleDialog).
func (e *SheetElement) Role(role Role) *SheetElement { e.role = role; return e }

// Label sets the semantic label for Agents and accessibility, overriding Title.
func (e *SheetElement) Label(label string) *SheetElement {
	e.label, e.hasLabel = label, true
	return e
}

// OnDismiss sets the callback invoked when the sheet is dismissed by the close
// button, backdrop/outside click (when enabled), or Escape (when enabled).
func (e *SheetElement) OnDismiss(fn func(cx *Cx)) *SheetElement { e.onDismiss = fn; return e }

func resolveSheetPhysicalEdge(edge SheetEdge, rtl bool) sheetPhysicalEdge {
	switch edge {
	case SheetEdgeStart:
		if rtl {
			return sheetPhysicalRight
		}
		return sheetPhysicalLeft
	case SheetEdgeEnd:
		if rtl {
			return sheetPhysicalLeft
		}
		return sheetPhysicalRight
	case SheetEdgeBottom:
		return sheetPhysicalBottom
	case SheetEdgeTop:
		return sheetPhysicalTop
	default:
		if rtl {
			return sheetPhysicalRight
		}
		return sheetPhysicalLeft
	}
}

func (e *SheetElement) slideDistance(horizontal bool, effSize, effMin, effMax, axisBound float32) float32 {
	var dim length
	var hasDim, hasMax bool
	var maxDim length
	if horizontal {
		dim, hasDim = e.style.width, e.style.set[0]&sWidth != 0
		maxDim, hasMax = e.style.maxW, e.style.set[0]&sMaxW != 0
	} else {
		dim, hasDim = e.style.height, e.style.set[0]&sHeight != 0
		maxDim, hasMax = e.style.maxH, e.style.set[0]&sMaxH != 0
	}
	if !hasDim {
		return effSize
	}
	var resolved float32
	switch dim.kind {
	case lenPx:
		resolved = dim.v
	case lenPercent:
		resolved = axisBound * dim.v
	default:
		return effSize
	}
	if !finite(resolved) || resolved < 0 {
		return effSize
	}
	hi := effMax
	if hasMax {
		switch maxDim.kind {
		case lenAuto:
			hi = axisBound
		case lenPx:
			if finite(maxDim.v) && maxDim.v >= 0 {
				hi = min(axisBound, maxDim.v)
			}
		case lenPercent:
			if finite(maxDim.v) && maxDim.v >= 0 {
				hi = min(axisBound, axisBound*maxDim.v)
			}
		}
	}
	lo := min(effMin, hi)
	return clampf(resolved, lo, hi)
}

func (e *SheetElement) layer(b *builder, parent *node, ts textStyle) *AnchoredElement {
	th := b.th
	bound := b.layerBounds()
	edge := e.edge
	if edge > SheetEdgeTop {
		edge = SheetEdgeStart
	}

	dir := ts.layoutDirection
	if e.style.set[0]&sLayoutDirection != 0 {
		dir = e.style.layoutDirection.resolve(ts.layoutDirection)
	}
	rtl := dir == LayoutDirectionRightToLeft
	physEdge := resolveSheetPhysicalEdge(edge, rtl)
	horizontal := edge == SheetEdgeStart || edge == SheetEdgeEnd

	var capSize, crossCap, axisBound, defaultSize float32
	if horizontal {
		axisBound = max(0, bound.Width)
		capSize = axisBound
		if e.modal && axisBound >= defaultSheetHorizontalSize {
			capSize = axisBound - sheetModalEdgeMargin
		}
		crossCap = max(0, bound.Height)
		defaultSize = defaultSheetHorizontalSize
	} else {
		axisBound = max(0, bound.Height)
		capSize = axisBound
		crossCap = max(0, bound.Width)
		defaultSize = defaultSheetVerticalSize
	}

	effMin := float32(0)
	if e.hasMinSize && finite(e.minSize) && e.minSize > 0 {
		effMin = min(e.minSize, capSize)
	}
	effMax := capSize
	if e.hasMaxSize && finite(e.maxSize) && e.maxSize > 0 {
		effMax = min(e.maxSize, capSize)
	}
	if effMax < effMin {
		effMax = effMin
	}
	targetSize := defaultSize
	if e.hasSize && finite(e.size) && e.size >= 0 {
		targetSize = e.size
	}
	effSize := clampf(targetSize, effMin, effMax)
	slideDist := e.slideDistance(horizontal, effSize, effMin, effMax, axisBound)

	card := &DivElement{base: e.base, modal: e.modal}
	if !card.hasLabel && e.title != "" {
		card.label, card.hasLabel = e.title, true
	}

	def := &Style{}
	def.Column().Background(th.Surface).BorderColor(th.Border).Shadow(shadowLgPreset).
		TextColor(th.Text).applyBodyDefaults(th)
	if horizontal {
		def.Width(effSize).Height(crossCap).MaxWidth(effMax).MaxHeight(crossCap)
		if effMin > 0 {
			def.MinWidth(effMin)
		}
	} else {
		def.Width(crossCap).Height(effSize).MaxWidth(crossCap).MaxHeight(effMax)
		if effMin > 0 {
			def.MinHeight(effMin)
		}
	}
	switch physEdge {
	case sheetPhysicalLeft:
		def.BorderRightWidth(1)
	case sheetPhysicalRight:
		def.BorderLeftWidth(1)
	case sheetPhysicalBottom:
		def.BorderTopWidth(1)
	case sheetPhysicalTop:
		def.BorderBottomWidth(1)
	}
	if e.id != "" {
		var slide Motion
		switch physEdge {
		case sheetPhysicalLeft:
			slide = Motion{Opacity: 1, X: -slideDist}
		case sheetPhysicalRight:
			slide = Motion{Opacity: 1, X: slideDist}
		case sheetPhysicalBottom:
			slide = Motion{Opacity: 1, Y: slideDist}
		case sheetPhysicalTop:
			slide = Motion{Opacity: 1, Y: -slideDist}
		}
		def.Enter(slide).EnterTiming(Timing{Duration: th.durationMedium(), Easing: th.EasingEnter}).
			Exit(slide).ExitTiming(Timing{Duration: th.durationFast(), Easing: th.EasingExit})
	}
	card.defaults = def

	if e.modal && e.dismissOnEscape && e.onDismiss != nil {
		onDismiss := e.onDismiss
		card.onKeyDown = func(cx *Cx, ev KeyEvent) bool {
			if ev.Mods == 0 && ev.Key == KeyEscape {
				onDismiss(cx)
				return true
			}
			return false
		}
	}

	showClose := e.title != ""
	if e.hasShowCloseButton {
		showClose = e.showCloseButton
	}
	var closeBtn *DivElement
	if showClose {
		closeBtn = Div().ID("close").Role(RoleButton).Label(b.appStrings().Close).
			Focusable().Size(28).Shrink(0).Radius(th.RadiusSmall).
			AlignItems(Center).JustifyContent(Center).Cursor(CursorPointer).
			HoverStyle(func(s *Style) { s.Background(th.SurfaceHover) }).
			ActiveStyle(func(s *Style) { s.Background(th.SurfaceActive) }).
			Child(Icon(IconClose).FontSize(14).TextColor(th.TextMuted))
		closeBtn.dialogButton = 1
		closeBtn.selectRow = true
		if e.onDismiss != nil {
			closeBtn.OnClick(e.onDismiss)
		}
	}

	if e.title != "" || e.header != nil || closeBtn != nil {
		hdr := Div().Column().Gap(8).PaddingX(16).PaddingY(12).
			BorderBottomWidth(1).BorderColor(th.Border).Shrink(0)
		if e.title != "" || closeBtn != nil {
			topRow := Div().Row().AlignItems(Center).Gap(8)
			switch {
			case e.title != "":
				topRow.Child(Text(e.title).TextRole(TextRoleTitle).Grow(1).Shrink(1).MinWidth(0))
			case e.header != nil:
				topRow.Child(Div().Grow(1).Shrink(1).MinWidth(0).Child(e.header))
			default:
				topRow.JustifyContent(End)
			}
			if closeBtn != nil {
				topRow.Child(closeBtn)
			}
			hdr.Child(topRow)
			if e.title != "" && e.header != nil {
				hdr.Child(e.header)
			}
		} else {
			hdr.Child(e.header)
		}
		card.children = append(card.children, hdr)
	}

	hasCustomPad := e.style.set[0]&sPadding != 0 || e.style.set[1]&(sPadStart|sPadEnd) != 0
	if len(e.children) > 0 {
		body := Div().ID("body").Column().Gap(12).OverflowYScroll().Grow(1).Shrink(1).MinHeight(0)
		if !hasCustomPad {
			body.Padding(16)
		}
		body.Child(e.children...)
		card.children = append(card.children, body)
	} else if e.footer != nil {
		card.children = append(card.children, Div().Grow(1).Shrink(1))
	}

	if e.footer != nil {
		ftr := Div().Column().PaddingX(16).PaddingY(12).
			BorderTopWidth(1).BorderColor(th.Border).Shrink(0).
			Child(e.footer)
		card.children = append(card.children, ftr)
	}

	dismissOnBackdrop := e.modal
	if e.hasDismissOnBackdrop {
		dismissOnBackdrop = e.dismissOnBackdrop
	}

	if e.modal {
		scrim := Div().Width(bound.Width).Height(bound.Height).Background(th.Scrim).
			AlignItems(Stretch).Child(card)
		if e.style.set[0]&sLayoutDirection != 0 {
			scrim.LayoutDirection(e.style.layoutDirection)
		}
		switch edge {
		case SheetEdgeStart:
			scrim.Row().JustifyContent(Start)
		case SheetEdgeEnd:
			scrim.Row().JustifyContent(End)
		case SheetEdgeBottom:
			scrim.Column().JustifyContent(End)
		case SheetEdgeTop:
			scrim.Column().JustifyContent(Start)
		}
		if card.style.set[0]&sOpacity != 0 {
			scrim.Opacity(card.style.opacity)
			card.style.set[0] &^= sOpacity
		}
		scrim.attrs().exposure = semanticChildrenOnly
		layer := Anchored(scrim).Position(bound.X, bound.Y)
		layer.sheetEdge = uint8(edge) + 1
		layer.scrim = true
		layer.noBackdropDismiss = !dismissOnBackdrop
		layer.noEscapeDismiss = !e.dismissOnEscape
		layer.onDismiss = e.onDismiss
		layer.trigger = e.trigger
		layer.focusOnOpen = e.focusOnOpen
		if parent != nil {
			layer.declareIndex = int32(len(parent.children))
		}
		if e.id != "" {
			scrim.Enter(Fade).EnterTiming(Timing{Duration: th.durationFast(), Easing: th.EasingEnter})
			layer.motionID = "sheet-scrim-" + e.id
		}
		return layer
	}

	layer := Anchored(card)
	layer.sheetEdge = uint8(edge) + 1
	layer.noBackdropDismiss = !dismissOnBackdrop
	layer.noEscapeDismiss = !e.dismissOnEscape
	layer.onDismiss = e.onDismiss
	layer.trigger = e.trigger
	layer.focusOnOpen = e.focusOnOpen
	if parent != nil {
		layer.declareIndex = int32(len(parent.children))
	}
	return layer
}
