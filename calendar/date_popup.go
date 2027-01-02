package calendar

import (
	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/internal/cldr"
	"github.com/linuxsong/ambi/widgets"
)

func (c *dateFieldComp) anchorRefFor(p dateFieldProps) *core.Ref {
	if p.common.ident.ref != nil {
		return p.common.ident.ref
	}
	return c.fieldAnchorRef
}

func (c *dateFieldComp) fieldOwnsNode(cfg segmentConfig, id core.NodeID) bool {
	if id == 0 {
		return false
	}
	return c.engine.containsNode(cfg, id) || id == c.calendarButtonRef.NodeID()
}

func (c *dateFieldComp) closePopup(*core.Cx) {
	if c.open.Peek() {
		c.open.Set(false)
	}
}

func (c *dateFieldComp) handleFieldBlur(ecx *core.Cx, fromButton bool) {
	c.engine.invalidateEnterRepeat()
	if c.open.Peek() {
		return
	}
	cfg := c.resolveConfig(ecx)
	if !c.engine.editable(cfg) {
		return
	}
	nextFocus := ecx.FocusedNode()
	if c.engine.containsNode(cfg, nextFocus) {
		if !fromButton {
			c.engine.blurToSegment(ecx, cfg)
		}
		return
	}
	if nextFocus != 0 && nextFocus == c.calendarButtonRef.NodeID() {
		if !fromButton {
			c.engine.leaveSegmentToButton(cfg)
		}
		return
	}
	c.engine.settleBlur(ecx, cfg)
}

func (c *dateFieldComp) handleSegmentKeyDown(ecx *core.Cx, part cldr.DateField, ev core.KeyEvent) bool {
	cfg := c.resolveConfig(ecx)
	if ev.Key == core.KeyDown && ev.Modifiers == core.ModifierAlt {
		if !c.engine.editable(cfg) {
			return false
		}
		if !ev.Repeat {
			c.openPopup(ecx, c.engine.refs[part])
		}
		return true
	}
	return c.engine.keyDown(ecx, cfg, part, ev)
}

func (c *dateFieldComp) openPopup(cx *core.Cx, sourceRef *core.Ref) {
	cfg := c.resolveConfig(cx)
	if !c.engine.editable(cfg) || c.open.Peek() {
		return
	}
	c.actualOpenSourceRef = sourceRef
	c.open.Set(true)
	c.engine.settlePopupOpen(cx, cfg)
	if !c.open.Peek() {
		return
	}
}

func (c *dateFieldComp) acceptPopupDate(cx *core.Cx, day Date) bool {
	cfg := c.resolveConfig(cx)
	if !c.engine.editable(cfg) {
		return false
	}
	cur := c.engine.currentState(cfg)
	next := cur
	next.draft = dateSegments(day)
	next.activeBuf = activeBuffer{}
	next.invalidReason = invalidNone
	ev := c.evaluateDate(cfg, next, false)
	if ev.outcome != outcomeValid {
		return false
	}
	c.engine.commitEvaluated(cx, cfg, cur, next, ev, false, true)
	c.closePopup(cx)
	return true
}

func (c *dateFieldComp) buildCalendarButton(
	p dateFieldProps,
	m controlMetrics,
	textScale float32,
	th *core.Theme,
	str *stringSetData,
	effectiveRO bool,
	editable bool,
	expanded bool,
) core.Element {
	segHeightScale := max(float32(1), textScale)
	btnHeight := roundControlPx((m.baseHeight - 4) * segHeightScale)
	iconSize := roundControlPx(min(btnHeight-4, max(float32(12), m.fontSize*0.9)))
	icon := core.Div(calendarIconCanvas(iconSize)).
		ExcludeFocus(true).
		Style(core.NewStyle().Row().AlignItems(core.Center).JustifyContent(core.Center).Build())

	style := core.NewStyle().
		Row().AlignItems(core.Center).JustifyContent(core.Center).
		Width(btnHeight).Height(btnHeight).
		MarginLeft(2).
		Radius(th.RadiusSmall).
		Background(core.ColorSurface).
		TextColor(core.ColorText).
		FocusRing(core.FocusRingNone).
		FocusFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSelection) })
	if editable {
		style.Cursor(core.CursorPointer).
			HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover) })
	} else {
		style.Opacity(0.5).Cursor(core.CursorDefault)
	}

	btn := core.Div(icon).
		Style(style.Build()).
		Ref(c.calendarButtonRef).
		Focusable(!p.disabled).
		Disabled(p.disabled).
		BlockActivation(!editable)
	if !p.disabled {
		btn.OnBlur(func(ecx *core.Cx) {
			c.handleFieldBlur(ecx, true)
		})
	}
	if editable {
		btn.OnClick(func(ecx *core.Cx) {
			if c.open.Peek() {
				c.closePopup(ecx)
				return
			}
			c.openPopup(ecx, c.calendarButtonRef)
		})
	}
	if p.common.ident.id != "" {
		btn.ID("calendar")
	}
	if p.common.ident.private {
		btn.Private()
	}

	sem := core.NewSemantics().
		Role(core.RoleButton).
		Label(str.chooseDate).
		Expanded(expanded).
		HasPopup(core.PopupDialog).
		Disabled(p.disabled || effectiveRO).
		PresentationalDescendants(true)
	el := core.WithSemantics(sem.Build(), btn)
	if p.common.ident.id != "" {
		return core.WithScopeID(p.common.ident.id, el)
	}
	return el
}

func (c *dateFieldComp) buildCalendarPopover(
	p dateFieldProps,
	state segmentFieldState,
	anchorRef *core.Ref,
	str *stringSetData,
	expanded bool,
) core.Element {
	if !expanded {
		return nil
	}
	committedDate, _ := ParseDate(state.committed)
	calIdent := elemIdentity{private: p.common.ident.private}
	if p.common.ident.id != "" {
		calIdent.id = "calendar"
		calIdent.scopeID = "popup"
	}
	popupCalendar := mountCalendar(calendarProps{
		common:           commonConfig{ident: calIdent},
		value:            committedDate,
		minimum:          p.min,
		maximum:          p.max,
		unavailable:      p.unavailable,
		locale:           p.locale,
		firstWeekday:     p.firstWeekday,
		onAccept:         c.acceptPopupDate,
		autoFocusOnMount: true,
	})
	pop := widgets.Popover().
		Open(expanded).
		AnchorRef(anchorRef).
		Trigger(c.actualOpenSourceRef).
		Content(widgets.ClearFieldContext(popupCalendar)).
		Label(str.chooseDate).
		FocusOnOpen(false).
		RestoreFocus(true).
		ConsumeOutsideClick(true).
		DismissOnHidden(true).
		DismissOnDisabled(true).
		OnDismiss(c.closePopup)
	if p.common.ident.id != "" {
		pop.ScopeID(p.common.ident.id).ID("popup")
	}
	if p.common.ident.private {
		pop.Private()
	}
	return pop.Element()
}

func calendarIconCanvas(size float32) core.Element {
	st := core.NewStyle().Width(size).Height(size).Shrink(0).Build()
	canvas := core.Canvas(func(p *core.Painter) {
		sz := p.Size()
		w, h := sz.Width, sz.Height
		col := p.TextColor().Color()
		stroke := core.Stroke{
			Width: max(float32(1.2), w*0.1),
			Cap:   core.CapRound,
			Join:  core.JoinRound,
		}
		bx, by, bw, bh := w*0.14, h*0.22, w*0.72, h*0.64
		p.StrokeRoundedRect(bx, by, bw, bh, w*0.12, stroke, col)
		p.StrokeLine(bx, h*0.42, bx+bw, h*0.42, stroke, col)
		p.StrokeLine(w*0.34, h*0.12, w*0.34, h*0.28, stroke, col)
		p.StrokeLine(w*0.66, h*0.12, w*0.66, h*0.28, stroke, col)
	}).Style(st)
	return core.WithSemantics(core.NewSemantics().Hidden(true).Build(), core.IgnorePointer(canvas))
}
