package widgets

import (
	"time"

	"github.com/linuxsong/ambi/core"
)

var (
	_ func(*core.Cx) core.ControlSize                                      = (*core.Cx).ControlSize
	_ func(*core.Cx) float32                                               = (*core.Cx).TextScale
	_ func(*core.Cx) *core.ComponentStyles                                 = (*core.Cx).ComponentStyles
	_ core.PartStyleFlags                                                  = core.PartSkipHoverActive
	_ func(core.PartStyle, core.PartStyle, core.PartStyleFlags) core.Style = core.PreparePartStyle
	_ func(*core.Painter) core.ResolvedColor                               = (*core.Painter).TextColor
	_ func(*core.Painter) core.LayoutDirection                             = (*core.Painter).LayoutDirection
	_ func(core.FrameClock) time.Time                                      = core.AnimationTime
	_ core.Elevation                                                       = core.ElevationRaised
	_ func(*core.StyleBuilder, core.Color) *core.StyleBuilder              = (*core.StyleBuilder).DefaultBackground
	_ func(*core.StyleBuilder) *core.StyleBuilder                          = (*core.StyleBuilder).Absolute
	_ func(*core.StyleBuilder, float32) *core.StyleBuilder                 = (*core.StyleBuilder).Inset
	_ func(*core.StyleBuilder, core.FocusRingMode) *core.StyleBuilder      = (*core.StyleBuilder).FocusRing
	_ func(*core.Theme) *core.Theme                                        = core.NormalizeTheme
	_ func(core.Element) (core.Element, bool)                              = core.SingleSlot
	_ func(core.Element) core.Element                                      = core.IgnorePointer
	_ func(core.Element) core.Element                                      = core.RovingActive
	_                                                                      = core.RovingOptions{ActivateOnMove: true}
	_ func(any) bool                                                       = core.IsComparable[any]
	_ func(*core.DivElement, bool) *core.DivElement                        = (*core.DivElement).InteractionScope
	_ func(*core.DivElement, bool) *core.DivElement                        = (*core.DivElement).InheritInteractionState
	_ func(*core.DivElement, bool) *core.DivElement                        = (*core.DivElement).BlockActivation
	_ func(*core.DivElement, bool) *core.DivElement                        = (*core.DivElement).ExcludeFocus
	_ func(*core.SemanticsBuilder, bool) *core.SemanticsBuilder            = (*core.SemanticsBuilder).PresentationalDescendants
	_ func(*core.Cx, core.ActionCall) error                                = (*core.Cx).Dispatch
	_ func(*core.Ref, *core.Cx)                                            = (*core.Ref).Activate
	_ func(error) core.Element                                             = core.Fail
)

var (
	_                                                                                  = core.ControlledText{Mode: core.ControlledTextStrict}
	_                                                                                  = core.ControlledText{Mode: core.ControlledTextExternal}
	_ func(*core.DivElement, *core.Ref) *core.DivElement                               = (*core.DivElement).FocusDelegate
	_ func(*core.SemanticsBuilder, bool) *core.SemanticsBuilder                        = (*core.SemanticsBuilder).Disabled
	_ func(*core.SemanticsBuilder, func(*core.Cx, string) bool) *core.SemanticsBuilder = (*core.SemanticsBuilder).OnSetValue
	_                                                                                  = core.EditableTextSpec{Secure: true, RevealText: true}
	_                                                                                  = core.EditEndEvent{Disabled: true}
	_ core.NumberFormat                                                                = core.Locale{}.ResolvedNumberFormat()
	_ core.NumberGrouping                                                              = core.DisabledNumberGrouping()
	_ func(*core.SemanticsBuilder, bool) *core.SemanticsBuilder                        = (*core.SemanticsBuilder).Secure
	_ func(*core.SemanticsBuilder, float64, float64) *core.SemanticsBuilder            = (*core.SemanticsBuilder).Range
	_ func(*core.SemanticsBuilder, string) *core.SemanticsBuilder                      = (*core.SemanticsBuilder).Value
	_ func(*core.SemanticsBuilder, string) *core.SemanticsBuilder                      = (*core.SemanticsBuilder).ValueText
	_ func(*core.SemanticsBuilder, func(*core.Cx)) *core.SemanticsBuilder              = (*core.SemanticsBuilder).OnIncrement
	_ func(*core.SemanticsBuilder, func(*core.Cx)) *core.SemanticsBuilder              = (*core.SemanticsBuilder).OnDecrement
)
