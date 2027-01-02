package calendar

import (
	"strconv"
	"strings"

	"github.com/linuxsong/ambi/calendar/internal/dateformat"
	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/internal/cldr"
)

type segmentViewSpec struct {
	engine        *segmentEngine
	cfg           segmentConfig
	state         segmentFieldState
	metrics       controlMetrics
	theme         *core.Theme
	textScale     float32
	strings       *stringSetData
	ident         elemIdentity
	effectiveRO   bool
	disabled      bool
	onKeyDown     func(cx *core.Cx, part cldr.DateField, ev core.KeyEvent) bool
	onBlur        func(cx *core.Cx)
	resolveConfig func(cx *core.Cx) segmentConfig
}

func segmentFieldRootStyle(m controlMetrics, invalid bool) core.Style {
	borderColor := core.ColorBorder
	if invalid {
		borderColor = core.ColorDanger
	}
	return core.NewStyle().
		Row().AlignItems(core.Center).Gap(1).PaddingX(4).
		MinHeight(m.minHeight).Radius(m.radius).
		Border(1, borderColor).
		Background(core.ColorSurface).TextColor(core.ColorText).
		FontSize(m.fontSize).
		AlignSelf(core.Start).
		FocusRing(core.FocusRingWithin).
		DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.5) }).
		Build()
}

func buildSegmentElements(spec segmentViewSpec) []core.Element {
	children := make([]core.Element, 0, len(spec.cfg.tokens))
	for _, tok := range spec.cfg.tokens {
		if tok.Width == 0 {
			sep := core.WithSemantics(
				core.NewSemantics().Hidden(true).Build(),
				core.Div(core.Text(tok.Literal).Style(core.NewStyle().FontSize(spec.metrics.fontSize).Build())),
			)
			children = append(children, sep)
			continue
		}
		children = append(children, buildSegmentElement(spec, tok))
	}
	return children
}

func buildSegmentElement(spec segmentViewSpec, tok dateformat.SegmentToken) core.Element {
	part := tok.Part
	lo, hi, digits := spec.engine.adapter.partBounds(part, spec.cfg.mode)
	width := segmentWidth(spec.cfg.dates, tok, digits, spec.metrics.fontSize, spec.textScale)
	segHeightScale := max(float32(1), spec.textScale)

	display := segmentDisplayText(spec.cfg.dates, tok, spec.state, lo, digits)
	textColor := core.ColorText
	if display == "" {
		display = strings.Repeat("–", max(2, tok.Width))
		textColor = core.ColorTextMuted
	}

	style := core.NewStyle().
		Row().AlignItems(core.Center).JustifyContent(core.Center).
		Width(width).MinWidth(0).PaddingX(3).
		Height(roundControlPx((spec.metrics.baseHeight-4)*segHeightScale)).
		Border(0, core.ColorBorder).
		Background(core.ColorSurface).
		TextColor(textColor).
		FontSize(spec.metrics.fontSize).
		Radius(spec.theme.RadiusSmall).
		FocusRing(core.FocusRingNone).
		FocusFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSelection) }).
		Build()

	label := core.Text(display).Style(core.NewStyle().FontSize(spec.metrics.fontSize).TextColor(textColor).Build())
	editable := !spec.disabled && !spec.effectiveRO

	segDiv := core.Div(label).
		Style(style).
		Ref(spec.engine.refs[part]).
		Focusable(!spec.disabled).
		Disabled(spec.disabled).
		OnKeyDown(func(ecx *core.Cx, ev core.KeyEvent) bool {
			return spec.onKeyDown(ecx, part, ev)
		})
	// Always attach OnBlur/OnFocus while not physically disabled so read-only
	// segments still invalidate Enter repeat state on blur and refresh focus state.
	if !spec.disabled {
		segDiv.OnBlur(spec.onBlur).OnFocus(func(ecx *core.Cx) {
			spec.engine.focus(spec.resolveConfig(ecx), part)
		})
	}
	if editable {
		segDiv.OnTextInput(func(ecx *core.Cx, text string) {
			spec.engine.typeText(ecx, spec.resolveConfig(ecx), part, text)
		}).OnPaste(func(ecx *core.Cx, ev core.PasteEvent) bool {
			return spec.engine.paste(ecx, spec.resolveConfig(ecx), ev.Text)
		})
	}
	if spec.ident.id != "" {
		segDiv.ID(dateformat.SegmentNames[part])
	}
	if spec.ident.private {
		segDiv.Private()
	}

	sem := core.NewSemantics().
		Role(core.RoleSpinButton).
		Label(spec.cfg.dates.FieldName(part)).
		Range(float64(lo), float64(hi)).
		ReadOnly(spec.effectiveRO).
		PresentationalDescendants(true)
	if raw := segmentUnresolvedText(spec.state, part, lo, digits); raw != "" {
		sem.ValueText(raw)
	} else if val := spec.state.draft[part]; val.set {
		sem.Value(strconv.Itoa(val.number)).ValueText(segmentDisplayValue(spec.cfg.dates, tok, val))
	} else {
		sem.ValueText(spec.strings.emptyDate)
	}
	if editable {
		sem.OnSetValue(func(ecx *core.Cx, raw string) bool {
			number, err := strconv.Atoi(raw)
			if err != nil {
				return false
			}
			return spec.engine.setPart(ecx, spec.resolveConfig(ecx), part, number)
		}).OnIncrement(func(ecx *core.Cx) {
			spec.engine.step(ecx, spec.resolveConfig(ecx), part, 1)
		}).OnDecrement(func(ecx *core.Cx) {
			spec.engine.step(ecx, spec.resolveConfig(ecx), part, -1)
		})
	}
	seg := core.WithSemantics(sem.Build(), segDiv)
	if spec.ident.id != "" {
		return core.WithScopeID(spec.ident.id, seg)
	}
	return seg
}

func formatFieldRootValueText(
	eng *segmentEngine,
	cfg segmentConfig,
	state segmentFieldState,
	reasonText string,
) string {
	pending := eng.isPending(state, cfg)
	if !pending && state.invalidReason == invalidNone {
		if state.committed == "" {
			return ""
		}
		return formatSegmentDraft(cfg.dates, cfg.tokens, eng.adapter.fromISO(state.committed, cfg.mode))
	}
	localizedDraft := formatSegmentDisplayDraft(cfg.dates, cfg.tokens, state, eng.adapter.partBounds)
	if state.invalidReason == invalidNone || reasonText == "" {
		return localizedDraft
	}
	if localizedDraft == "" {
		return reasonText
	}
	return localizedDraft + ", " + reasonText
}
