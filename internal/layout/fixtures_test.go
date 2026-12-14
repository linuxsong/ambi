// Ported from Taffy (MIT), commit 0064bd5, tests/xml.rs and tests/common/src/lib.rs
// (the XML fixture harness and the Ahem text measure function).

package layout

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// The fixtures in testdata/flex_fixtures.json are converted from Taffy's
// Chrome-generated XML fixtures (tests/xml/flex at commit 0064bd5) by
// internal/gentest. This file mirrors Taffy's tests/xml.rs harness.

type fixtureFile struct {
	TaffyCommit string     `json:"taffyCommit"`
	Fixtures    []*fixture `json:"fixtures"`
}

type fixture struct {
	Name     string       `json:"name"`
	Rounding bool         `json:"rounding"`
	Viewport [2]string    `json:"viewport"`
	Root     *fixtureNode `json:"root"`
}

type fixtureNode struct {
	Style    map[string]string `json:"style"`
	Text     *string           `json:"text"`
	Expect   [4]float64        `json:"expect"`
	Scroll   []float64         `json:"scroll"`
	Children []*fixtureNode    `json:"children"`

	id NodeID
}

// unsupportedError marks fixtures that use features outside the port's
// scope. Its message is the (counted) skip reason.
type unsupportedError string

func (e unsupportedError) Error() string { return string(e) }

func loadFixturesFile(t *testing.T, path string) *fixtureFile {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var f fixtureFile
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}
	return &f
}

// expectedFlexSkips lists the out-of-scope flex fixtures by reason. Any change
// in these counts fails the test, so that scope changes are deliberate.
var expectedFlexSkips = map[string]int{
	"display: block container":                                 44,
	"flex-line-count (CSS Flexbox Level 2)":                    56,
	"flex-wrap: balance (CSS Flexbox Level 2)":                 80,
	"position: static (every node is positioned in this port)": 4,
	"sizing keyword (flex-basis: content)":                     8,
	"sizing keyword (flex-basis: fit-content)":                 4,
	"sizing keyword (flex-basis: max-content)":                 8,
	"sizing keyword (flex-basis: min-content)":                 8,
	"sizing keyword (flex-basis: stretch)":                     8,
	"sizing keyword (height: stretch)":                         4,
	"sizing keyword (width: max-content)":                      4,
	"sizing keyword (width: min-content)":                      4,
	"sizing keyword (width: stretch)":                          12,
}

// expectedGridSkips lists the out-of-scope grid fixtures by reason. Any change
// in these counts fails the test, so that scope changes are deliberate.
var expectedGridSkips = map[string]int{
	"display: block container":                                 16,
	"grid named lines/areas":                                   44,
	"position: static (every node is positioned in this port)": 12,
	"sizing keyword (height: max-content)":                     4,
	"sizing keyword (height: stretch)":                         4,
	"sizing keyword (width: max-content)":                      4,
	"sizing keyword (width: min-content)":                      4,
	"sizing keyword (width: stretch)":                          8,
}

func TestFlexFixtures(t *testing.T) {
	runFixtureSuite(t, "flex", "testdata/flex_fixtures.json", expectedFlexSkips)
}

func TestGridFixtures(t *testing.T) {
	runFixtureSuite(t, "grid", "testdata/grid_fixtures.json", expectedGridSkips)
}

func runFixtureSuite(t *testing.T, suiteName, path string, wantSkips map[string]int) {
	t.Helper()
	file := loadFixturesFile(t, path)
	skips := map[string]int{}
	ran, failed, nodes, scrolls := 0, 0, 0, 0
	for _, f := range file.Fixtures {
		t.Run(f.Name, func(t *testing.T) {
			tree := NewTree()
			root, available, err := buildFixture(tree, f)
			if err != nil {
				if reason, isSkip := err.(unsupportedError); isSkip {
					skips[string(reason)]++
					t.Skip(string(reason))
				}
				t.Fatal(err)
			}
			opts := Options{}
			if f.Rounding {
				opts.RoundingScale = 1
			}
			if err := tree.Compute(root.id, available, opts); err != nil {
				t.Fatal(err)
			}
			ran++
			n, s, mismatch := compareFixture(tree, root)
			nodes += n
			scrolls += s
			if mismatch {
				failed++
				var b strings.Builder
				printFixture(&b, tree, root, "")
				t.Errorf("layout mismatch (expected | actual):\n%s", b.String())
			}
		})
	}
	skipped := 0
	reasons := make([]string, 0, len(skips))
	for r, n := range skips {
		skipped += n
		reasons = append(reasons, r)
	}
	sort.Strings(reasons)
	var b strings.Builder
	fmt.Fprintf(&b, "Taffy %s %s fixtures: %d total, %d passed, %d failed, %d skipped (%d nodes and %d scroll sizes compared)\n",
		file.TaffyCommit[:7], suiteName, len(file.Fixtures), ran-failed, failed, skipped, nodes, scrolls)
	for _, r := range reasons {
		fmt.Fprintf(&b, "  skipped %4d: %s\n", skips[r], r)
	}
	t.Log(b.String())

	for r, n := range skips {
		if wantSkips[r] != n {
			t.Errorf("skip count for %q = %d, want %d", r, n, wantSkips[r])
		}
	}
	for r, n := range wantSkips {
		if _, ok := skips[r]; !ok {
			t.Errorf("expected %d fixtures skipped for %q, got none", n, r)
		}
	}
}

// compareFixture compares the computed layout with the expectations using
// Taffy's tolerance (0.1). It returns the number of nodes and scroll sizes
// compared.
func compareFixture(tree *Tree, n *fixtureNode) (nodes, scrolls int, mismatch bool) {
	l := tree.Layout(n.id)
	nodes++
	got := [4]float32{l.Location.X, l.Location.Y, l.Size.Width, l.Size.Height}
	for i := range got {
		if math.Abs(float64(got[i])-n.Expect[i]) >= 0.1 {
			mismatch = true
		}
	}
	if len(n.Scroll) == 2 {
		scrolls++
		if math.Abs(float64(l.ScrollWidth())-n.Scroll[0]) >= 0.1 || math.Abs(float64(l.ScrollHeight())-n.Scroll[1]) >= 0.1 {
			mismatch = true
		}
	}
	for _, c := range n.Children {
		cn, cs, cm := compareFixture(tree, c)
		nodes, scrolls, mismatch = nodes+cn, scrolls+cs, mismatch || cm
	}
	return nodes, scrolls, mismatch
}

func printFixture(b *strings.Builder, tree *Tree, n *fixtureNode, indent string) {
	l := tree.Layout(n.id)
	fmt.Fprintf(b, "%s[x: %-4g y: %-4g w: %-4g h: %-4g]", indent, n.Expect[0], n.Expect[1], n.Expect[2], n.Expect[3])
	if len(n.Scroll) == 2 {
		fmt.Fprintf(b, " [scroll %g %g]", n.Scroll[0], n.Scroll[1])
	}
	fmt.Fprintf(b, " | [x: %-4g y: %-4g w: %-4g h: %-4g] [scroll %g %g]", l.Location.X, l.Location.Y, l.Size.Width, l.Size.Height, l.ScrollWidth(), l.ScrollHeight())
	if n.Text != nil {
		fmt.Fprintf(b, " text=%q", *n.Text)
	}
	b.WriteByte('\n')
	for _, c := range n.Children {
		printFixture(b, tree, c, indent+"  ")
	}
}

// buildFixture builds the fixture's tree, mirroring construct_tree in
// Taffy's tests/xml.rs.
func buildFixture(tree *Tree, f *fixture) (*fixtureNode, Size[AvailableSpace], error) {
	var available Size[AvailableSpace]
	for i, v := range f.Viewport {
		a, err := parseAvailableSpace(v)
		if err != nil {
			return nil, available, err
		}
		if i == 0 {
			available.Width = a
		} else {
			available.Height = a
		}
	}
	if f.Root.Style["display"] == "block" {
		return nil, available, unsupportedError("display: block container")
	}
	if err := buildFixtureNode(tree, f.Root); err != nil {
		return nil, available, err
	}
	return f.Root, available, nil
}

func buildFixtureNode(tree *Tree, n *fixtureNode) error {
	style, err := parseFixtureStyle(n.Style, len(n.Children) > 0)
	if err != nil {
		return err
	}
	if len(n.Children) == 0 {
		var leaf Leaf
		if n.Text != nil {
			leaf = ahemTextMeasure(*n.Text, strings.Contains(n.Style["writing-mode"], "vertical"))
		}
		n.id = tree.NewLeaf(style, leaf)
		return nil
	}
	ids := make([]NodeID, len(n.Children))
	for i, c := range n.Children {
		if err := buildFixtureNode(tree, c); err != nil {
			return err
		}
		ids[i] = c.id
	}
	n.id = tree.NewNode(style, ids...)
	return nil
}

// ahemTextMeasure mirrors AhemTextMeasureData in Taffy's tests/common: every
// glyph of the Ahem font is a 10x10 square, and U+200B (zero width space)
// marks the only line break opportunities.
func ahemTextMeasure(text string, vertical bool) MeasureFunc {
	const hWidth, hHeight = 10, 10
	lines := strings.Split(text, "\u200b")
	minLineLength, maxLineLength := 0, 0
	for _, l := range lines {
		minLineLength = max(minLineLength, len(l))
		maxLineLength += len(l)
	}
	return func(known Size[float32], available Size[AvailableSpace]) Size[float32] {
		knownInline, knownBlock := known.Width, known.Height
		availableInline := available.Width
		if vertical {
			knownInline, knownBlock = known.Height, known.Width
			availableInline = available.Height
		}
		inlineSize := knownInline
		if inlineSize != inlineSize {
			switch availableInline.Kind {
			case AvailableMinContent:
				inlineSize = float32(minLineLength) * hWidth
			case AvailableMaxContent:
				inlineSize = float32(maxLineLength) * hWidth
			default:
				inlineSize = f32Min(availableInline.Value, float32(maxLineLength)*hWidth)
			}
		}
		inlineSize = f32Max(inlineSize, float32(minLineLength)*hWidth)

		blockSize := knownBlock
		if blockSize != blockSize {
			q := math.Floor(float64(inlineSize / hWidth))
			inlineLineLength := 0
			if q > 0 {
				inlineLineLength = int(q)
			}
			lineCount, currentLineLength := 1, 0
			for _, l := range lines {
				if currentLineLength+len(l) > inlineLineLength {
					if currentLineLength > 0 {
						lineCount++
					}
					currentLineLength = len(l)
				} else {
					currentLineLength += len(l)
				}
			}
			blockSize = float32(lineCount) * hHeight
		}
		if vertical {
			return Size[float32]{Width: blockSize, Height: inlineSize}
		}
		return Size[float32]{Width: inlineSize, Height: blockSize}
	}
}

func parseAvailableSpace(v string) (AvailableSpace, error) {
	switch v {
	case "max-content":
		return MaxContent(), nil
	case "min-content":
		return MinContent(), nil
	}
	f, err := parseNumber(strings.TrimSuffix(v, "px"))
	if err != nil {
		return AvailableSpace{}, fmt.Errorf("viewport %q: %w", v, err)
	}
	return Definite(f), nil
}

func parseNumber(v string) (float32, error) {
	f, err := strconv.ParseFloat(strings.TrimSpace(v), 32)
	return float32(f), err
}

// parseDimension parses a CSS length-percentage(-auto) value.
func parseDimension(prop, v string, allowAuto bool) (Dimension, error) {
	v = strings.TrimSpace(v)
	switch {
	case v == "auto" && allowAuto:
		return Auto(), nil
	case strings.HasSuffix(v, "%"):
		f, err := parseNumber(strings.TrimSuffix(v, "%"))
		return Percent(f / 100), err
	case strings.HasSuffix(v, "px"):
		f, err := parseNumber(strings.TrimSuffix(v, "px"))
		return Length(f), err
	case v == "0":
		return Length(0), nil
	}
	switch v {
	case "min-content", "max-content", "fit-content", "stretch", "content":
		return Dimension{}, unsupportedError(fmt.Sprintf("sizing keyword (%s: %s)", prop, v))
	}
	if strings.HasPrefix(v, "fit-content(") || strings.HasPrefix(v, "calc(") {
		return Dimension{}, unsupportedError(fmt.Sprintf("sizing keyword (%s: %s)", prop, v))
	}
	return Dimension{}, fmt.Errorf("%s: unsupported value %q", prop, v)
}

var alignItemsKeywords = map[string]AlignItems{
	"normal": AlignItemsNormal, "start": AlignItemsStart, "end": AlignItemsEnd,
	"flex-start": AlignItemsFlexStart, "flex-end": AlignItemsFlexEnd,
	"self-start": AlignItemsSelfStart, "self-end": AlignItemsSelfEnd,
	"center": AlignItemsCenter, "baseline": AlignItemsBaseline, "stretch": AlignItemsStretch,
}

var alignContentKeywords = map[string]AlignContent{
	"normal": AlignContentNormal, "start": AlignContentStart, "end": AlignContentEnd,
	"flex-start": AlignContentFlexStart, "flex-end": AlignContentFlexEnd, "center": AlignContentCenter,
	"stretch": AlignContentStretch, "space-between": AlignContentSpaceBetween,
	"space-evenly": AlignContentSpaceEvenly, "space-around": AlignContentSpaceAround,
}

// splitSafety splits a `safe`/`unsafe` prefix from an alignment value.
func splitSafety(v string) (AlignmentSafety, string) {
	fields := strings.Fields(v)
	if len(fields) == 2 {
		switch fields[0] {
		case "safe":
			return SafetySafe, fields[1]
		case "unsafe":
			return SafetyUnsafe, fields[1]
		}
	}
	return SafetyDefault, strings.TrimSpace(v)
}

func parseAlignItems(prop, v string) (AlignItems, error) {
	safety, k := splitSafety(v)
	a, ok := alignItemsKeywords[k]
	if !ok {
		return 0, fmt.Errorf("%s: unsupported value %q", prop, v)
	}
	switch safety {
	case SafetySafe:
		a = a.Safe()
	case SafetyUnsafe:
		a = a.Unsafe()
	}
	return a, nil
}

func parseAlignContent(prop, v string) (AlignContent, error) {
	safety, k := splitSafety(v)
	a, ok := alignContentKeywords[k]
	if !ok {
		return 0, fmt.Errorf("%s: unsupported value %q", prop, v)
	}
	switch safety {
	case SafetySafe:
		a = a.Safe()
	case SafetyUnsafe:
		a = a.Unsafe()
	}
	return a, nil
}

func parseOverflow(prop, v string) (Overflow, error) {
	switch v {
	case "visible":
		return OverflowVisible, nil
	case "clip":
		return OverflowClip, nil
	case "hidden":
		return OverflowHidden, nil
	case "scroll":
		return OverflowScroll, nil
	}
	return 0, fmt.Errorf("%s: unsupported value %q", prop, v)
}

// parseFixtureStyle converts the raw CSS attributes of a fixture node into a
// Style, mirroring build_style in Taffy's tests/xml.rs. Taffy's defaults for
// absent attributes are the CSS initial values (DefaultStyle), except that
// Taffy's position defaults to static.
func parseFixtureStyle(attrs map[string]string, hasChildren bool) (Style, error) {
	s := DefaultStyle()
	if _, ok := attrs["position"]; !ok {
		return s, unsupportedError("position: static (every node is positioned in this port)")
	}
	keys := make([]string, 0, len(attrs))
	for k := range attrs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, prop := range keys {
		v := attrs[prop]
		var err error
		dim := func(dst *Dimension, allowAuto bool) {
			*dst, err = parseDimension(prop, v, allowAuto)
		}
		switch prop {
		case "display":
			switch v {
			case "flex":
				s.Display = DisplayFlex
			case "grid":
				s.Display = DisplayGrid
			case "none":
				s.Display = DisplayNone
			case "block":
				// A childless node is laid out as a leaf whatever its display
				// (Taffy dispatches on display only for nodes with children).
				if hasChildren {
					return s, unsupportedError("display: " + v + " container")
				}
			default:
				err = fmt.Errorf("display: unsupported value %q", v)
			}
		case "position":
			switch v {
			case "relative":
				s.Position = PositionRelative
			case "absolute":
				s.Position = PositionAbsolute
			default:
				return s, unsupportedError("position: " + v)
			}
		case "direction":
			switch v {
			case "ltr":
				s.Direction = DirectionLTR
			case "rtl":
				s.Direction = DirectionRTL
			default:
				err = fmt.Errorf("direction: unsupported value %q", v)
			}
		case "box-sizing":
			switch v {
			case "border-box":
				s.BoxSizing = BorderBox
			case "content-box":
				s.BoxSizing = ContentBox
			default:
				err = fmt.Errorf("box-sizing: unsupported value %q", v)
			}
		case "overflow-x":
			s.Overflow.X, err = parseOverflow(prop, v)
		case "overflow-y":
			s.Overflow.Y, err = parseOverflow(prop, v)
		case "scrollbar-width":
			s.ScrollbarWidth, err = parseNumber(v)
		case "width":
			dim(&s.Size.Width, true)
		case "height":
			dim(&s.Size.Height, true)
		case "min-width":
			dim(&s.MinSize.Width, true)
		case "min-height":
			dim(&s.MinSize.Height, true)
		case "max-width":
			dim(&s.MaxSize.Width, true)
		case "max-height":
			dim(&s.MaxSize.Height, true)
		case "left":
			dim(&s.Inset.Left, true)
		case "right":
			dim(&s.Inset.Right, true)
		case "top":
			dim(&s.Inset.Top, true)
		case "bottom":
			dim(&s.Inset.Bottom, true)
		case "margin-left":
			dim(&s.Margin.Left, true)
		case "margin-right":
			dim(&s.Margin.Right, true)
		case "margin-top":
			dim(&s.Margin.Top, true)
		case "margin-bottom":
			dim(&s.Margin.Bottom, true)
		case "padding-left":
			dim(&s.Padding.Left, false)
		case "padding-right":
			dim(&s.Padding.Right, false)
		case "padding-top":
			dim(&s.Padding.Top, false)
		case "padding-bottom":
			dim(&s.Padding.Bottom, false)
		case "border-left":
			dim(&s.Border.Left, false)
		case "border-right":
			dim(&s.Border.Right, false)
		case "border-top":
			dim(&s.Border.Top, false)
		case "border-bottom":
			dim(&s.Border.Bottom, false)
		case "column-gap":
			dim(&s.Gap.Width, false)
		case "row-gap":
			dim(&s.Gap.Height, false)
		case "flex-basis":
			dim(&s.FlexBasis, true)
		case "aspect-ratio":
			s.AspectRatio, err = parseNumber(v)
		case "flex-grow":
			s.FlexGrow, err = parseNumber(v)
		case "flex-shrink":
			s.FlexShrink, err = parseNumber(v)
		case "flex-direction":
			switch v {
			case "row":
				s.FlexDirection = FlexDirectionRow
			case "column":
				s.FlexDirection = FlexDirectionColumn
			case "row-reverse":
				s.FlexDirection = FlexDirectionRowReverse
			case "column-reverse":
				s.FlexDirection = FlexDirectionColumnReverse
			default:
				err = fmt.Errorf("flex-direction: unsupported value %q", v)
			}
		case "flex-wrap":
			switch v {
			case "nowrap":
				s.FlexWrap = FlexNoWrap
			case "wrap":
				s.FlexWrap = FlexWrapWrap
			case "wrap-reverse":
				s.FlexWrap = FlexWrapReverse
			default:
				if strings.Contains(v, "balance") {
					return s, unsupportedError("flex-wrap: balance (CSS Flexbox Level 2)")
				}
				err = fmt.Errorf("flex-wrap: unsupported value %q", v)
			}
		case "flex-line-count":
			return s, unsupportedError("flex-line-count (CSS Flexbox Level 2)")
		case "align-items":
			s.AlignItems, err = parseAlignItems(prop, v)
		case "justify-items":
			s.JustifyItems, err = parseAlignItems(prop, v)
		case "align-self":
			s.AlignSelf, err = parseAlignSelf(prop, v)
		case "justify-self":
			s.JustifySelf, err = parseAlignSelf(prop, v)
		case "align-content":
			s.AlignContent, err = parseAlignContent(prop, v)
		case "justify-content":
			s.JustifyContent, err = parseAlignContent(prop, v)
		case "writing-mode":
			// Only affects the Ahem measure function (see ahemTextMeasure).
		case "grid-auto-flow":
			switch v {
			case "row":
				s.GridAutoFlow = GridAutoFlowRow
			case "column":
				s.GridAutoFlow = GridAutoFlowColumn
			case "row dense":
				s.GridAutoFlow = GridAutoFlowRowDense
			case "column dense":
				s.GridAutoFlow = GridAutoFlowColumnDense
			default:
				err = fmt.Errorf("grid-auto-flow: unsupported value %q", v)
			}
		case "grid-row-start":
			s.GridRow.Start, err = parseGridPlacement(prop, v)
		case "grid-row-end":
			s.GridRow.End, err = parseGridPlacement(prop, v)
		case "grid-column-start":
			s.GridColumn.Start, err = parseGridPlacement(prop, v)
		case "grid-column-end":
			s.GridColumn.End, err = parseGridPlacement(prop, v)
		case "grid-auto-rows":
			s.GridAutoRows, err = parseGridAutoTracks(prop, v)
		case "grid-auto-columns":
			s.GridAutoColumns, err = parseGridAutoTracks(prop, v)
		case "grid-template-rows":
			s.GridTemplateRows, err = parseGridTemplateTracks(prop, v)
		case "grid-template-columns":
			s.GridTemplateColumns, err = parseGridTemplateTracks(prop, v)
		case "grid-template-areas":
			return s, unsupportedError("grid named lines/areas")
		default:
			return s, unsupportedError("unsupported property " + prop)
		}
		if err != nil {
			return s, err
		}
	}
	return s, nil
}

func parseAlignSelf(prop, v string) (AlignSelf, error) {
	if strings.TrimSpace(v) == "auto" {
		return AlignSelfAuto, nil
	}
	a, err := parseAlignItems(prop, v)
	if err != nil {
		return AlignSelfAuto, err
	}
	return AlignSelf(a.keyword()+1) | AlignSelf(a&^alignKeywordMask), nil
}

func parseGridPlacement(prop, v string) (GridPlacement, error) {
	fields := strings.Fields(v)
	if len(fields) == 0 || (len(fields) == 1 && fields[0] == "auto") {
		return GridPlacementAuto(), nil
	}
	if len(fields) == 1 {
		n, err := strconv.ParseInt(fields[0], 10, 16)
		if err != nil {
			// Named line or out-of-i16 line identifier.
			return GridPlacement{}, unsupportedError("grid named lines/areas")
		}
		if n == 0 {
			return GridPlacement{}, fmt.Errorf("%s: grid line 0 is invalid", prop)
		}
		return GridPlacementLine(int16(n)), nil
	}
	if len(fields) == 2 && fields[0] == "span" {
		n, err := strconv.ParseUint(fields[1], 10, 16)
		if err != nil {
			return GridPlacement{}, unsupportedError("grid named lines/areas")
		}
		if n == 0 {
			return GridPlacement{}, fmt.Errorf("%s: grid span 0 is invalid", prop)
		}
		return GridPlacementSpan(uint16(n)), nil
	}
	return GridPlacement{}, unsupportedError("grid named lines/areas")
}

// splitTopLevelTokens splits s on whitespace while keeping parenthesized calls intact.
func splitTopLevelTokens(s string) []string {
	var tokens []string
	depth := 0
	start := -1
	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch {
		case ch == '(':
			if start < 0 {
				start = i
			}
			depth++
		case ch == ')':
			depth--
		case (ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r') && depth == 0:
			if start >= 0 {
				tokens = append(tokens, s[start:i])
				start = -1
			}
		default:
			if start < 0 {
				start = i
			}
		}
	}
	if start >= 0 {
		tokens = append(tokens, s[start:])
	}
	return tokens
}

func parseMinTrack(prop, v string) (MinTrackSizingFunction, error) {
	v = strings.TrimSpace(v)
	switch {
	case v == "auto":
		return MinTrackAutoFunc(), nil
	case v == "min-content":
		return MinTrackMinContentFunc(), nil
	case v == "max-content":
		return MinTrackMaxContentFunc(), nil
	case v == "0":
		return MinTrackLengthFunc(0), nil
	case strings.HasSuffix(v, "px"):
		f, err := parseNumber(strings.TrimSuffix(v, "px"))
		return MinTrackLengthFunc(f), err
	case strings.HasSuffix(v, "%"):
		f, err := parseNumber(strings.TrimSuffix(v, "%"))
		return MinTrackPercentFunc(f / 100), err
	}
	return MinTrackSizingFunction{}, fmt.Errorf("%s: unsupported min track %q", prop, v)
}

func parseMaxTrack(prop, v string) (MaxTrackSizingFunction, error) {
	v = strings.TrimSpace(v)
	switch {
	case v == "auto":
		return MaxTrackAutoFunc(), nil
	case v == "min-content":
		return MaxTrackMinContentFunc(), nil
	case v == "max-content":
		return MaxTrackMaxContentFunc(), nil
	case v == "0":
		return MaxTrackLengthFunc(0), nil
	case strings.HasSuffix(v, "px"):
		f, err := parseNumber(strings.TrimSuffix(v, "px"))
		return MaxTrackLengthFunc(f), err
	case strings.HasSuffix(v, "%"):
		f, err := parseNumber(strings.TrimSuffix(v, "%"))
		return MaxTrackPercentFunc(f / 100), err
	case strings.HasSuffix(v, "fr"):
		f, err := parseNumber(strings.TrimSuffix(v, "fr"))
		return MaxTrackFlexFunc(f), err
	case strings.HasPrefix(v, "fit-content(") && strings.HasSuffix(v, ")"):
		arg := strings.TrimSpace(v[len("fit-content(") : len(v)-1])
		switch {
		case arg == "0":
			return MaxTrackFitContentLengthFunc(0), nil
		case strings.HasSuffix(arg, "px"):
			f, err := parseNumber(strings.TrimSuffix(arg, "px"))
			return MaxTrackFitContentLengthFunc(f), err
		case strings.HasSuffix(arg, "%"):
			f, err := parseNumber(strings.TrimSuffix(arg, "%"))
			return MaxTrackFitContentPercentFunc(f / 100), err
		}
	}
	return MaxTrackSizingFunction{}, fmt.Errorf("%s: unsupported max track %q", prop, v)
}

func parseTrackSizingFunction(prop, v string) (TrackSizingFunction, error) {
	v = strings.TrimSpace(v)
	switch {
	case v == "auto":
		return TrackAuto(), nil
	case v == "min-content":
		return TrackMinContent(), nil
	case v == "max-content":
		return TrackMaxContent(), nil
	case v == "0":
		return TrackLength(0), nil
	case strings.HasSuffix(v, "px") && !strings.HasPrefix(v, "fit-content(") && !strings.HasPrefix(v, "minmax("):
		f, err := parseNumber(strings.TrimSuffix(v, "px"))
		return TrackLength(f), err
	case strings.HasSuffix(v, "%") && !strings.HasPrefix(v, "fit-content(") && !strings.HasPrefix(v, "minmax("):
		f, err := parseNumber(strings.TrimSuffix(v, "%"))
		return TrackPercent(f / 100), err
	case strings.HasSuffix(v, "fr") && !strings.HasPrefix(v, "minmax("):
		f, err := parseNumber(strings.TrimSuffix(v, "fr"))
		return TrackFlex(f), err
	case strings.HasPrefix(v, "fit-content(") && strings.HasSuffix(v, ")"):
		maxFn, err := parseMaxTrack(prop, v)
		if err != nil {
			return TrackSizingFunction{}, err
		}
		return TrackMinMax(MinTrackAutoFunc(), maxFn), nil
	case strings.HasPrefix(v, "minmax(") && strings.HasSuffix(v, ")"):
		inner := v[len("minmax(") : len(v)-1]
		comma := strings.IndexByte(inner, ',')
		if comma < 0 {
			return TrackSizingFunction{}, fmt.Errorf("%s: invalid minmax %q", prop, v)
		}
		minFn, err := parseMinTrack(prop, inner[:comma])
		if err != nil {
			return TrackSizingFunction{}, err
		}
		maxFn, err := parseMaxTrack(prop, inner[comma+1:])
		if err != nil {
			return TrackSizingFunction{}, err
		}
		return TrackMinMax(minFn, maxFn), nil
	}
	return TrackSizingFunction{}, fmt.Errorf("%s: unsupported track %q", prop, v)
}

func parseGridAutoTracks(prop, v string) (GridTrackSizingList, error) {
	if strings.Contains(v, "calc(") {
		return GridTrackSizingList{}, unsupportedError("sizing keyword (calc)")
	}
	v = strings.TrimSpace(v)
	if v == "" || v == "none" {
		return GridTrackSizingList{}, nil
	}
	tokens := splitTopLevelTokens(v)
	tracks := make([]TrackSizingFunction, len(tokens))
	for i, tok := range tokens {
		tr, err := parseTrackSizingFunction(prop, tok)
		if err != nil {
			return GridTrackSizingList{}, err
		}
		tracks[i] = tr
	}
	return NewGridAutoTracks(tracks...), nil
}

func parseGridTemplateTracks(prop, v string) (GridTemplateTrackList, error) {
	if strings.ContainsRune(v, '[') {
		return GridTemplateTrackList{}, unsupportedError("grid named lines/areas")
	}
	if strings.Contains(v, "calc(") {
		return GridTemplateTrackList{}, unsupportedError("sizing keyword (calc)")
	}
	v = strings.TrimSpace(v)
	if v == "" || v == "none" {
		return GridTemplateTrackList{}, nil
	}
	tokens := splitTopLevelTokens(v)
	components := make([]GridTemplateComponent, 0, len(tokens))
	for _, tok := range tokens {
		if strings.HasPrefix(tok, "repeat(") && strings.HasSuffix(tok, ")") {
			inner := tok[len("repeat(") : len(tok)-1]
			comma := strings.IndexByte(inner, ',')
			if comma < 0 {
				return GridTemplateTrackList{}, fmt.Errorf("%s: invalid repeat %q", prop, tok)
			}
			repStr := strings.TrimSpace(inner[:comma])
			var rep GridTrackRepetition
			switch repStr {
			case "auto-fill":
				rep = RepeatAutoFill()
			case "auto-fit":
				rep = RepeatAutoFit()
			default:
				n, err := strconv.ParseUint(repStr, 10, 16)
				if err != nil || n == 0 {
					return GridTemplateTrackList{}, fmt.Errorf("%s: invalid repeat count %q", prop, repStr)
				}
				rep = RepeatCount(uint16(n))
			}
			trackTokens := splitTopLevelTokens(inner[comma+1:])
			tracks := make([]TrackSizingFunction, len(trackTokens))
			for j, tt := range trackTokens {
				tr, err := parseTrackSizingFunction(prop, tt)
				if err != nil {
					return GridTemplateTrackList{}, err
				}
				tracks[j] = tr
			}
			components = append(components, GridTemplateRepeat(rep, tracks...))
			continue
		}
		tr, err := parseTrackSizingFunction(prop, tok)
		if err != nil {
			return GridTemplateTrackList{}, err
		}
		components = append(components, GridTemplateSingle(tr))
	}
	return NewGridTemplateTracks(components...), nil
}
