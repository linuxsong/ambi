package ui

import (
	"math"
	"testing"

	"github.com/linuxsong/ambi/internal/layout"
)

func TestUILeavesSizingModesAndCanonicalConsistency(t *testing.T) {
	img := NewImage(testImage(48, 24))
	longText := "alpha beta gamma delta epsilon zeta theta kappa lambda sigma omega"
	growText := "line1\nline2\nline3\nline4"
	plainField := "hello"
	areaText := "notes"

	v := newView(func(*Cx) Element {
		return Div().ID("root").Column().Gap(8).Padding(12).Child(
			Text(longText).ID("text-wrap"),
			Text(longText).ID("text-trunc").Width(90).Truncate(),
			Text(longText).ID("text-maxlines").MaxLines(2),
			Rich(Span("bold ").Bold(), Span(longText)).ID("text-rich"),
			Icon(IconUndo).ID("icon").FontSize(20),
			Image(img).ID("image").Width(48),
			TextField("field", plainField).OnChange(func(_ *Cx, s string) { plainField = s }),
			TextArea("area", areaText).Rows(3).OnChange(func(_ *Cx, s string) { areaText = s }),
			Editor("editor-fixed", growText).Rows(2).MaxRows(2).OnChange(func(_ *Cx, s string) { growText = s }),
			Editor("editor-grow", growText).Rows(1).MaxRows(4).OnChange(func(_ *Cx, s string) { growText = s }),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 480, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	checkSizing := func(id string, want layout.LeafSizing) layout.Leaf {
		t.Helper()
		var gotLeaf layout.Leaf
		h.do(func() {
			n := h.w.presented.byID.get(id)
			if n == nil {
				t.Fatalf("missing node %q", id)
			}
			switch n.kind {
			case kindText:
				gotLeaf = (&builder{w: h.w, fonts: h.App().fonts, scale: h.w.scale}).textLeaf(n)
			case kindIcon:
				gotLeaf = iconMeasure{size: n.ts.size}
			case kindImage:
				ls := toLayoutStyle(&n.style, n.ts.layoutDirection)
				gotLeaf = n.imageLayout(&ls)
			case kindTextField:
				b := &builder{w: h.w, fonts: h.App().fonts, scale: h.w.scale}
				gotLeaf = b.fieldLeaf(n)
			default:
				t.Fatalf("unexpected kind %v for %q", n.kind, id)
			}
			sl, ok := gotLeaf.(layout.SizingLeaf)
			if !ok {
				t.Fatalf("%q leaf %T does not implement layout.SizingLeaf", id, gotLeaf)
			}
			if got := sl.Sizing(); got != want {
				t.Fatalf("%q Sizing() = %v, want %v", id, got, want)
			}
		})
		return gotLeaf
	}

	leaves := []struct {
		id   string
		want layout.LeafSizing
	}{
		{"root/text-wrap", layout.LeafSizingHeightForWidth},
		{"root/text-trunc", layout.LeafSizingHeightForWidth},
		{"root/text-maxlines", layout.LeafSizingHeightForWidth},
		{"root/text-rich", layout.LeafSizingHeightForWidth},
		{"root/icon", layout.LeafSizingConstant},
		{"root/image", layout.LeafSizingConstant},
		{"root/field", layout.LeafSizingConstant},
		{"root/area", layout.LeafSizingConstant},
		{"root/editor-fixed", layout.LeafSizingConstant},
		{"root/editor-grow", layout.LeafSizingGeneral},
	}

	nan32 := float32(math.NaN())
	tree := layout.NewTree()
	for _, tc := range leaves {
		lf := checkSizing(tc.id, tc.want)
		// Run each UI leaf directly inside a layout.Tree across diverse
		// parent constraints and known overrides so ambi_layoutcheck verifies
		// canonical-vs-raw bit-level equivalence for every mode.
		for _, style := range []layout.Style{
			layout.DefaultStyle(),
			func() layout.Style {
				s := layout.DefaultStyle()
				s.Size.Width = layout.Length(80)
				return s
			}(),
			func() layout.Style {
				s := layout.DefaultStyle()
				s.Size.Height = layout.Length(30)
				return s
			}(),
			func() layout.Style {
				s := layout.DefaultStyle()
				s.FlexShrink = 1
				s.FlexGrow = 1
				return s
			}(),
		} {
			tree.Reset()
			lid := tree.NewLeaf(style, lf)
			rowStyle := layout.DefaultStyle()
			rowStyle.Size.Width = layout.Length(140)
			row := tree.NewNode(rowStyle, lid)
			colStyle := layout.DefaultStyle()
			colStyle.FlexDirection = layout.FlexDirectionColumn
			colStyle.Size = layout.Size[layout.Dimension]{Width: layout.Length(140), Height: layout.Length(180)}
			root := tree.NewNode(colStyle, row)
			if err := tree.Compute(root, layout.Size[layout.AvailableSpace]{
				Width:  layout.Definite(140),
				Height: layout.Definite(180),
			}, layout.Options{RoundingScale: 2}); err != nil {
				t.Fatalf("%s layout Compute failed: %v", tc.id, err)
			}
			// Also directly check Measure(NaN×NaN, Definite(80)) vs Measure(80×NaN, MinContent)
			// for canonical leaves outside the tree.
			if tc.want != layout.LeafSizingGeneral {
				raw := lf.Measure(
					layout.Size[float32]{Width: nan32, Height: nan32},
					layout.Size[layout.AvailableSpace]{Width: layout.Definite(80), Height: layout.MaxContent()},
				)
				withKnown := lf.Measure(
					layout.Size[float32]{Width: 80, Height: nan32},
					layout.Size[layout.AvailableSpace]{Width: layout.MinContent(), Height: layout.Definite(10)},
				)
				if withKnown.Width != 80 {
					t.Fatalf("%s known.Width override failed: got %v, want 80", tc.id, withKnown.Width)
				}
				if math.Float32bits(withKnown.Height) != math.Float32bits(raw.Height) {
					t.Fatalf("%s canonical height mismatch: raw=%v (0x%08x), withKnown=%v (0x%08x)",
						tc.id, raw.Height, math.Float32bits(raw.Height), withKnown.Height, math.Float32bits(withKnown.Height))
				}
			}
		}
	}

	// Resize window to exercise incremental layout reuse across canonical modes.
	h.Resize(180, 320, 1)
	h.Resize(320, 480, 2)
	noErrors(t, h)
}
