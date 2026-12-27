package core_test

import (
	"testing"

	"github.com/linuxsong/ambi/core"
)

// Compile-time exact-signature sentinel locking all 22 exported M1.6-prep-a symbols
// (19 new exports + 3 associated locked types/constructors).
var (
	// 1. ControlSize (5 symbols)
	_ core.ControlSize                                 = core.ControlSizeInherit
	_ core.ControlSize                                 = core.ControlSizeCompact
	_ core.ControlSize                                 = core.ControlSizeRegular
	_ core.ControlSize                                 = core.ControlSizeLarge
	_ func(*core.App) core.ControlSize                 = (*core.App).ControlSize
	_ func(*core.App, core.ControlSize)                = (*core.App).SetControlSize
	_ func(*core.Cx) core.ControlSize                  = (*core.Cx).ControlSize
	_ func(core.ControlSize, core.Element) core.Element = core.WithControlSize

	// 2. ComponentStyles (7 symbols)
	_ *core.ComponentStyles                                        = (*core.ComponentStyles)(nil)
	_ func(core.ComponentStylesOptions) *core.ComponentStyles      = core.NewComponentStyles
	_ func(*core.App) *core.ComponentStyles                        = (*core.App).ComponentStyles
	_ func(*core.App, *core.ComponentStyles)                       = (*core.App).SetComponentStyles
	_ func(*core.Cx) *core.ComponentStyles                         = (*core.Cx).ComponentStyles
	_ func(*core.ComponentStyles, core.Element) core.Element       = core.WithComponentStyles
	_ func(*core.ComponentStyles, core.Element) core.Element       = core.WithComponentStylesReplace

	// 3. PartSkipHoverActive (1 symbol)
	_ core.PartStyleFlags = core.PartSkipHoverActive

	// 4. RoleTooltip (1 symbol)
	_ core.SemanticRole = core.RoleTooltip

	// 5. SemanticsBuilder extensions (3 symbols)
	_ func(*core.SemanticsBuilder, bool) *core.SemanticsBuilder = (*core.SemanticsBuilder).Editable
	_ func(*core.SemanticsBuilder, bool) *core.SemanticsBuilder = (*core.SemanticsBuilder).HighlightableSuggestion
	_ func(*core.SemanticsBuilder, bool) *core.SemanticsBuilder = (*core.SemanticsBuilder).GridView

	// 6. SemNode extensions (4 symbols; Multiline is reserved and always false in M1.6-prep-a)
	_ func(core.SemNode) bool = core.SemNode.Editable
	_ func(core.SemNode) bool = core.SemNode.Multiline
	_ func(core.SemNode) bool = core.SemNode.HighlightableSuggestion
	_ func(core.SemNode) bool = core.SemNode.GridView

	// 7. CustomState.UpdateWith (1 symbol)
	_ func(*core.CustomState[int], *core.Cx, func(int) int) = (*core.CustomState[int]).UpdateWith
)

func TestM16PrepAPublicSurfaceSentinel(t *testing.T) {
	t.Parallel()

	if core.RoleTooltip != "tooltip" {
		t.Fatalf("core.RoleTooltip = %q, want %q", core.RoleTooltip, "tooltip")
	}
	if core.PartSkipHoverActive != 1<<5 {
		t.Fatalf("core.PartSkipHoverActive = %#x, want %#x", core.PartSkipHoverActive, 1<<5)
	}
	if core.NewComponentStyles(core.ComponentStylesOptions{}) != nil {
		t.Fatal("core.NewComponentStyles(zero) must return nil")
	}

	app := core.NewApp()
	if app.ControlSize() != core.ControlSizeRegular || app.ComponentStyles() != nil {
		t.Fatalf("unexpected initial App defaults: size=%v cs=%v", app.ControlSize(), app.ComponentStyles())
	}
	app.SetControlSize(core.ControlSizeCompact)
	if app.ControlSize() != core.ControlSizeCompact {
		t.Fatalf("app.ControlSize() = %v, want ControlSizeCompact", app.ControlSize())
	}

	var zeroSem core.SemNode
	if zeroSem.Editable() || zeroSem.Multiline() || zeroSem.HighlightableSuggestion() || zeroSem.GridView() {
		t.Fatal("zero core.SemNode extended flags must be false")
	}

	cs := core.NewCustomState(1, func(a, b int) bool { return a == b })
	cs.UpdateWith(nil, func(cur int) int { return cur + 1 })
	if cs.Peek() != 2 {
		t.Fatalf("CustomState.UpdateWith result = %d, want 2", cs.Peek())
	}
}
