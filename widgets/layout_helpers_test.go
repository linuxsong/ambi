package widgets_test

import (
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
	"github.com/linuxsong/ambi/widgets"
)

func TestSpacerSectionHeaderAndSeparator(t *testing.T) {
	t.Parallel()

	sepRef := core.NewRef()
	gk := core.NewGlobalKey()
	h := dev.NewHeadless(
		core.Column(
			core.Row(
				core.Div().ID("left").Style(core.NewStyle().Width(30).Height(20).Build()),
				widgets.Spacer(),
				core.Div().ID("right").Style(core.NewStyle().Width(40).Height(20).Build()),
			).Style(core.NewStyle().Width(200).Height(24).Build()),
			widgets.SectionHeader("General Settings"),
			widgets.Separator().ID("sep-decor").Element(),
			widgets.Separator().ID("sep-h").Semantic(true).Label("Section divider").Element(),
			core.Row(
				core.Div().Style(core.NewStyle().Width(20).Height(30).Build()),
				widgets.Separator().ID("sep-v").Vertical().Semantic(true).Ref(sepRef).Private().
					ScopeID("sp").Key("k").GlobalKey(gk).Paint(core.PaintBindings{}).
					Style(core.NewStyle().Opacity(0.9).Build()).Element(),
				widgets.Separator().ID("sep-v-invalid-orient").Orientation(widgets.SeparatorOrientation(99)).Label("Fallback").Element(),
				core.Div().Style(core.NewStyle().Width(20).Height(30).Build()),
			).Style(core.NewStyle().Width(100).Height(30).Build()),
		),
		dev.WithSize(240, 200),
		dev.WithVerifyIncremental(true),
	)
	defer h.Close()

	if len(h.Errors()) != 0 {
		t.Fatalf("unexpected headless errors: %v", h.Errors())
	}

	// Spacer pushes left and right to opposite ends of the 200 px Row.
	leftInfo, err := dev.Inspect(h, "left")
	if err != nil {
		t.Fatalf("Inspect(left): %v", err)
	}
	rightInfo, err := dev.Inspect(h, "right")
	if err != nil {
		t.Fatalf("Inspect(right): %v", err)
	}
	if leftInfo.Bounds.X != 0 || rightInfo.Bounds.X != 160 {
		t.Fatalf("Spacer layout mismatch: left.X=%v right.X=%v, want 0/160", leftInfo.Bounds.X, rightInfo.Bounds.X)
	}

	// SectionHeader exports RoleHeading with Level == 0 (ADR-060).
	st := h.SemanticTree()
	foundHeading := false
	for node := range st.Root().Descendants() {
		if node.Role() == core.RoleHeading && node.Label() == "General Settings" {
			foundHeading = true
			if node.Level() != 0 {
				t.Fatalf("SectionHeader HeadingLevel/Level = %d, want 0", node.Level())
			}
		}
	}
	if !foundHeading {
		t.Fatal("missing RoleHeading for SectionHeader")
	}

	// Decorative Separator is visually present (height 1) yet hidden from SemanticTree.
	decorInfo, err := dev.Inspect(h, "sep-decor")
	if err != nil {
		t.Fatalf("Inspect(sep-decor): %v", err)
	}
	if decorInfo.Bounds.Height != 1 {
		t.Fatalf("sep-decor height = %v, want 1", decorInfo.Bounds.Height)
	}
	if _, ok := st.Find("sep-decor"); ok {
		t.Fatal("decorative Separator must be hidden from SemanticTree")
	}

	// Semantic horizontal Separator.
	sepH, ok := st.Find("sep-h")
	if !ok || sepH.Role() != core.RoleSeparator || sepH.Orientation() != core.OrientationHorizontal || sepH.Label() != "Section divider" {
		t.Fatalf("sep-h mismatch: ok=%v role=%q orient=%v label=%q", ok, sepH.Role(), sepH.Orientation(), sepH.Label())
	}

	// Semantic vertical Separator (with ScopeID "sp" -> "sp/sep-v").
	sepV, ok := st.Find("sp/sep-v")
	if !ok || sepV.Role() != core.RoleSeparator || sepV.Orientation() != core.OrientationVertical || !sepV.Private() {
		t.Fatalf("sep-v mismatch: ok=%v role=%q orient=%v priv=%v", ok, sepV.Role(), sepV.Orientation(), sepV.Private())
	}
	if !sepRef.NodeID().Valid() {
		t.Fatal("sepRef must bind to Separator root")
	}
	sepVInfo, err := dev.InspectPath(h, "sp/sep-v")
	if err != nil {
		t.Fatalf("InspectPath(sp/sep-v): %v", err)
	}
	if sepVInfo.ExplicitID != "sep-v" || sepVInfo.Path != "sp/sep-v" || sepVInfo.Bounds.Width != 1 || sepVInfo.Bounds.Height != 30 {
		t.Fatalf("sep-v inspect = %+v, want id=sep-v path=sp/sep-v 1x30", sepVInfo)
	}

	// Out-of-range Orientation normalizes to horizontal and non-empty Label promotes to RoleSeparator.
	sepFb, ok := st.Find("sep-v-invalid-orient")
	if !ok || sepFb.Role() != core.RoleSeparator || sepFb.Orientation() != core.OrientationHorizontal || sepFb.Label() != "Fallback" {
		t.Fatalf("sep-v-invalid-orient mismatch: ok=%v role=%q orient=%v label=%q", ok, sepFb.Role(), sepFb.Orientation(), sepFb.Label())
	}

	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental: %v", err)
	}
}
