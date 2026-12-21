package ui

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"math/rand"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/gpu/webgputest"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/text"
	"golang.org/x/image/font/gofont/gomono"
	"golang.org/x/image/font/gofont/goregular"
)

// incrementalTestTree is both a mutable tree description and a view. Separate
// views exercise rebuilding one branch while its siblings keep cached elements.
type incrementalTestTree struct {
	kind           int
	key            string
	id             string
	text           string
	style          Style
	checked        bool
	disabled       bool
	variable       bool
	header         bool
	sectionHeaders bool
	selection      *Selection
	sized          func(cx *Cx, size Size) // OnSizeChange of a container (needs an ID)
	scrolled       func(cx *Cx, info ScrollInfo)
	zoom           Transform // ContentTransform of a container
	// deco is the text of a container's pure Div subtree, which rebuilds of
	// the container reuse through element memos (D107); "" omits it.
	deco string
	// motion animates the deco subtree's layout and entry: motion inside
	// an element memo (ADR-020).
	motion bool
	// anchored shows a layer anchored to a container: moving the container
	// moves the layer. Building a layer disables view reuse for every
	// enclosing build, so the test anchors at most one container at a time.
	anchored, passThrough bool
	// dialog shows a Dialog instead of the anchored layer.
	dialog   bool
	children []*incrementalTestTree
	// The first split pane can switch units and ownership. The second
	// always flexes, including when the optional third pane is absent.
	extraPane, flexiblePane, controlledPane bool
	collapsedPane                           bool
	paneValue                               float32
	infoSeverity                            InfoBarSeverity
	infoClosable, infoAction, infoContent   bool
	selected                                int
	colorValue                              Color
	colorAlpha, colorCompact, colorUnset    bool
	rangeValue                              DateRange
	rangeMonths                             int
	rangeNonContiguous                      bool
	destructive                             bool
	buttonSubtle                            bool
	buttonLoading                           bool
	iconButton                              bool
}

func (n *incrementalTestTree) Render(cx *Cx) Element {
	var el Element
	switch n.kind {
	case 0:
		d := Div().ID(n.id).ContentTransform(n.zoom)
		if n.sized != nil {
			d.OnSizeChange(n.sized)
		}
		if n.deco != "" {
			icon := Icon(IconChevronForward)
			if n.checked {
				icon = Icon(IconChevronBackward).MirrorInRightToLeft()
			}
			deco := Div().ID("deco-"+n.key).Row().Gap(2).Child(Text(n.deco), Text("12 (34)").PaddingStart(2), icon,
				Div().Column().Padding(1).Child(Text(n.key), Div().Size(4).Background(RGB(0x996633))))
			if n.motion {
				deco.AnimateLayout().Enter(Motion{Opacity: 0.3, X: -8, Scale: 0.95}).Transition(90 * time.Millisecond)
			}
			d.Child(deco)
		}
		if n.anchored && n.dialog {
			dlg := Dialog("dlg-"+n.key).Title("pop "+n.key).Message("message "+n.key).
				Content(Text("content "+n.key)).Confirm("OK", nil).Cancel("Cancel", nil)
			if n.destructive {
				dlg.Destructive()
			}
			if n.buttonSubtle {
				dlg.Secondary("Discard", nil).SecondaryDestructive()
			}
			d.Child(dlg)
		} else if n.anchored {
			a := Anchored(Div().ID("pop-"+n.key).Padding(2).Background(RGB(0xeeeeee)).Child(Text("pop "+n.key), Text("\u2067אב\u2069 12!")))
			if n.passThrough {
				a.PassThrough()
			}
			d.Child(a)
		}
		for _, child := range n.children {
			d.Child(Embed(child))
		}
		el = d
	case 1:
		el = Text(n.text).ID(n.id)
	case 2:
		b := Button(n.id, n.text).OnClick(func(cx *Cx) { n.checked = !n.checked })
		if n.iconButton {
			b.Icon(IconCheck)
		}
		if n.checked && !n.destructive {
			b.Primary()
		}
		if n.buttonSubtle {
			b.Subtle()
		}
		if n.destructive {
			b.Destructive()
		}
		if n.buttonLoading {
			b.Loading(true)
		}
		el = b
	case 3:
		el = Checkbox(n.id, n.checked).Text(n.text).Mixed(n.variable && !n.checked).
			OnToggle(func(cx *Cx, checked bool) { n.checked = checked })
	case 4:
		l := List(n.id, Slice(n.children, func(row *incrementalTestTree) string { return row.key }),
			func(cx *Cx, row *incrementalTestTree, _ int) Element {
				if n.sectionHeaders && row.header {
					return SectionHeader(row.text)
				}
				return Embed(row)
			}).Focusable().OnScroll(n.scrolled)
		if n.sectionHeaders {
			l.SectionHeaders(func(i int) bool { return n.children[i].header })
		}
		if n.selection != nil {
			l.Selection(n.selection)
		}
		if n.variable {
			l.EstimatedRowHeight(32)
		} else {
			l.RowHeight(32)
		}
		el = l
	case 5:
		el = RadioGroup(n.id, n.checked).OnSelect(func(cx *Cx, checked bool) { n.checked = checked }).Child(
			Radio("card", true).Content(Column(Div().Size(6).Background(RGB(0x557799)), Text(n.text)).Gap(2)),
		)
	case 6:
		start, end := float32(20), float32(60)
		if n.checked {
			start, end = 40, 80
		}
		el = RangeSlider(n.id, start, end, 0, 100).Label(n.text).
			OnChange(func(cx *Cx, start, end float32) { n.checked = !n.checked })
	case 7:
		// Not a text field: containers may get a ContentTransform.
		f := Field("field "+n.key, Slider(n.id, 3, 0, 10).OnChange(func(cx *Cx, v float32) { n.checked = !n.checked })).
			Description("about " + n.key)
		if n.checked {
			f.Required().Error("error " + n.key)
		}
		el = f
	case 8:
		el = RadioGroup(n.id, n.checked).Label(n.text).
			OnSelect(func(cx *Cx, checked bool) { n.checked = checked }).
			Child(
				Radio("a", false).Text("a "+n.key),
				Radio("b", true).Text("b "+n.key),
			)
	case 9:
		side := Pane("side", Text(n.text)).Size(n.paneValue).MinSize(12).Label(n.text)
		if n.flexiblePane {
			side.Flex(n.paneValue)
		} else {
			side.Collapsible().Collapsed(n.collapsedPane)
			if n.controlledPane {
				side.OnCollapse(func(cx *Cx, collapsed bool) { n.collapsedPane = collapsed })
			}
		}
		if n.controlledPane {
			side.OnResize(func(cx *Cx, value float32) { n.paneValue = value })
		}
		panes := []*PaneElement{side, Pane("main", Text("main")).MinSize(12)}
		if n.extraPane {
			panes = append(panes, Pane("extra", Text("extra")).Size(24))
		}
		el = Div().ID(n.id).Child(Split("panes", panes...).MinWidth(96).Grow(1).Height(24))
	case 10:
		d := Disclosure(n.id, n.text, n.checked).Disabled(n.disabled).
			OnToggle(func(cx *Cx, expanded bool) { n.checked = expanded })
		if !n.variable {
			d.Content(Column(
				Text("body "+n.text).ID("body"),
				Button("act", "Act").OnClick(func(cx *Cx) { n.variable = !n.variable }),
			).Gap(2))
		}
		el = d
	case 11:
		bar := InfoBar(n.id, n.infoSeverity).Message(n.text)
		if !n.checked {
			bar.Title("Title " + n.key)
		}
		if n.infoContent {
			bar.Content(Text("extra " + n.key).ID("extra"))
		}
		if n.infoAction {
			bar.Button("Act", func(*Cx) { n.checked = !n.checked })
		}
		if n.infoClosable {
			bar.OnClose(func(*Cx) { n.infoClosable = false })
		}
		el = bar
	case 12:
		tb := Toolbar(n.id).Label(n.text).Disabled(n.disabled)
		*tb.styleRef() = n.style
		if n.variable {
			tb.Vertical()
		}
		if n.extraPane {
			tb.OverflowMode(ToolbarOverflowNone).OverflowHidden()
			if n.variable {
				tb.Height(84)
			} else {
				tb.Width(84)
			}
		} else if n.checked {
			if n.variable {
				tb.Height(104)
			} else {
				tb.Width(104)
			}
		}
		a := Button("a", "A "+n.key).OnClick(func(*Cx) { n.checked = !n.checked })
		if n.checked {
			a.Primary()
		}
		if n.destructive {
			a.Destructive()
		}
		if n.buttonLoading {
			a.Loading(true)
		}
		tb.Child(
			ToolbarItem(a).Priority(ToolbarPriorityHigh),
			Divider(),
			Spacer(),
			Button("b", n.text).Checked(n.checked).OnToggle(func(_ *Cx, v bool) { n.checked = v }),
			ToolbarItem(
				RadioGroup("rg", n.selected).Row().Label("Mode").
					OnSelect(func(_ *Cx, v int) { n.selected = v }).
					Child(Radio("m0", 0).Text("L"), Radio("m1", 1).Text("G")),
			).Priority(ToolbarPriorityLow).Overflow(
				MenuRadioGroup("rg", n.selected).
					Item(0, MenuItem{ID: "m0", Title: "List"}).
					Item(1, MenuItem{ID: "m1", Title: "Grid"}).
					OnSelect(func(_ *Cx, v int) { n.selected = v }),
			),
		)
		if n.flexiblePane {
			tb.OverflowItems(MenuItem{Title: "Extra " + n.key, OnSelect: func(*Cx) { n.checked = !n.checked }})
		}
		el = tb
	case 13:
		cp := ColorPicker(n.id, n.colorValue).
			Alpha(n.colorAlpha).
			ShowInputs(false). // Containers under tree may get a ContentTransform.
			ShowPreview(!n.variable).
			ReadOnly(n.checked).
			Disabled(n.disabled).
			OnChange(func(_ *Cx, next Color) { n.colorValue = next })
		if n.infoContent {
			cp.Swatches(ColorSwatch{Color: RGB(0xff0000), Label: "Red"}, ColorSwatch{Color: RGB(0x00ff00)})
		}
		el = cp
	case 14:
		cf := ColorField(n.id, n.colorValue).
			Label(n.text).
			Alpha(n.colorAlpha).
			Compact(n.colorCompact).
			Unset(n.colorUnset).
			Placeholder("Pick " + n.key).
			ReadOnly(n.checked).
			Disabled(n.disabled).
			OnChange(func(_ *Cx, next Color) { n.colorValue, n.colorUnset = next, false })
		if n.infoClosable {
			cf.OnClear(func(*Cx) { n.colorUnset, n.colorValue = true, Transparent })
		}
		el = cf
	case 15:
		m := n.rangeMonths
		if m <= 0 {
			m = 2
		}
		rc := RangeCalendar(n.id, n.rangeValue).
			Label(n.text).
			Months(m).
			AllowNonContiguous(n.rangeNonContiguous).
			ReadOnly(n.checked).
			Disabled(n.disabled).
			OnChange(func(_ *Cx, next DateRange) { n.rangeValue = next })
		if n.infoContent {
			rc.Unavailable(func(d Date) bool { return d.Weekday() == time.Sunday })
		}
		el = rc
	}
	if n.kind != 12 {
		*el.(interface{ styleRef() *Style }).styleRef() = n.style
	}
	return el
}

const baselineIncrementalSteps = 500

func scaleIncrementalSteps(raw string, def int) (int, error) {
	if def < 1 {
		def = 1
	}
	if raw == "" {
		return def, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("AMBI_INCREMENTAL_STEPS=%q", raw)
	}
	n64, def64 := int64(n), int64(def)
	if n64 > (math.MaxInt64-baselineIncrementalSteps+1)/def64 {
		return 0, fmt.Errorf("AMBI_INCREMENTAL_STEPS=%d overflows scaled steps for def=%d", n, def)
	}
	scaled := (n64*def64 + baselineIncrementalSteps - 1) / baselineIncrementalSteps
	if scaled > int64(math.MaxInt) {
		return 0, fmt.Errorf("AMBI_INCREMENTAL_STEPS=%d exceeds int range (%d)", n, scaled)
	}
	if scaled < def64 {
		return def, nil
	}
	return int(scaled), nil
}

// incrementalSteps is the number of steps of the structural random test:
// scaled proportionally from def using AMBI_INCREMENTAL_STEPS (relative to the
// 500-step baseline), clamped to at least def so low AMBI_INCREMENTAL_STEPS values
// cannot starve fixed coverage assertions.
func incrementalSteps(t *testing.T, def int) int {
	t.Helper()
	steps, err := scaleIncrementalSteps(os.Getenv("AMBI_INCREMENTAL_STEPS"), def)
	if err != nil {
		t.Fatal(err)
	}
	return steps
}

func TestIncrementalStepsBoundsAndOverflow(t *testing.T) {
	if got, err := scaleIncrementalSteps("", 260); err != nil || got != 260 {
		t.Fatalf("empty = (%d, %v), want (260, nil)", got, err)
	}
	if got, err := scaleIncrementalSteps("10000", 260); err != nil || got != 5200 {
		t.Fatalf("10000/260 = (%d, %v), want (5200, nil)", got, err)
	}
	// Small positive values must never clamp below def (prevents 0-coverage crashes
	// in TestIncrementalRandomHostChanges and sibling coverage-guarded fuzzers).
	for _, raw := range []string{"1", "10", "50"} {
		if got, err := scaleIncrementalSteps(raw, 260); err != nil || got != 260 {
			t.Fatalf("%s/260 = (%d, %v), want (260, nil)", raw, got, err)
		}
	}
	if _, err := scaleIncrementalSteps(strconv.Itoa(math.MaxInt), 500); err == nil {
		t.Fatal("expected overflow error for MaxInt*500")
	}
	for _, bad := range []string{"0", "-1", "abc"} {
		if _, err := scaleIncrementalSteps(bad, 500); err == nil {
			t.Fatalf("expected error for invalid input %q", bad)
		}
	}
}

// extraIncrementalSeeds are the comma-separated seeds in
// AMBI_INCREMENTAL_SEEDS, run by the random tests in addition to their fixed
// seeds so that a scheduled run explores new sequences.
func extraIncrementalSeeds(t *testing.T) []int64 {
	s := os.Getenv("AMBI_INCREMENTAL_SEEDS")
	if s == "" {
		return nil
	}
	var seeds []int64
	for _, f := range strings.Split(s, ",") {
		n, err := strconv.ParseInt(strings.TrimSpace(f), 10, 64)
		if err != nil {
			t.Fatalf("AMBI_INCREMENTAL_SEEDS=%q", s)
		}
		seeds = append(seeds, n)
	}
	return seeds
}

// runIncrementalSeeds runs fn with the fixed seed in t itself, keeping the
// test's name, and with each extra seed as a parallel subtest.
func runIncrementalSeeds(t *testing.T, seed int64, fn func(t *testing.T, seed int64)) {
	for _, s := range extraIncrementalSeeds(t) {
		t.Run(fmt.Sprint(s), func(t *testing.T) {
			t.Parallel()
			fn(t, s)
		})
	}
	fn(t, seed)
}

func TestIncrementalRandomDateControls(t *testing.T) {
	t.Parallel()
	steps := incrementalSteps(t, 500)
	for _, seed := range append([]int64{1, 42, 20261111}, extraIncrementalSeeds(t)...) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			testIncrementalDateControls(t, seed, steps)
		})
	}
}

// The random tests run in parallel with each other, and so do the seeds of
// this one: each uses its own Headless window and random sources. Dedicated
// top-level suites (TestIncrementalRandomPopovers, TestIncrementalRandomSheets,
// TestIncrementalRandomWindowGeometry, and TestIncrementalRandomCompositedHostChanges)
// run alongside this test under -run '^TestIncrementalRandom' without duplicating seeds.
func TestIncrementalRandomChanges(t *testing.T) {
	t.Parallel()
	steps := incrementalSteps(t, 500)
	var mainSeedsRan, dialogsShown, splitDrags, suggestionPopups, disclosuresMutated, toolbarsMutated, colorControlsMutated, dateRangeControlsMutated, gridsMutated, windowStateMutated, windowActiveMutated atomic.Int64 // over all seeds
	// styleReaders: state style readers resolved again, and kept (ADR-095).
	var selectContentModes, styleReaders [2]atomic.Int64
	// Cleanup runs after the parallel subtests have finished.
	t.Cleanup(func() {
		if t.Failed() || mainSeedsRan.Load() < 2 {
			return
		}
		if dialogsShown.Load() == 0 {
			t.Error("no layer was a Dialog")
		}
		if splitDrags.Load() == 0 {
			t.Error("no split divider was dragged")
		}
		if disclosuresMutated.Load() == 0 {
			t.Error("no Disclosure was mutated")
		}
		if toolbarsMutated.Load() == 0 {
			t.Error("no Toolbar was mutated")
		}
		if colorControlsMutated.Load() == 0 {
			t.Error("no ColorPicker/ColorField was mutated")
		}
		if dateRangeControlsMutated.Load() == 0 {
			t.Error("no RangeCalendar/DateRangeField was mutated")
		}
		if gridsMutated.Load() == 0 {
			t.Error("no CSS Grid was mutated")
		}
		// The fixture's Canvas and motion nodes block color repaints, so
		// builds kept through repaints are asserted by
		// TestIncrementalRandomScrollHover.
		if styleReaders[0].Load() == 0 {
			t.Errorf("no state style reader was resolved again (%d kept through repaints)", styleReaders[1].Load())
		}
		if windowStateMutated.Load() == 0 || windowActiveMutated.Load() == 0 {
			t.Errorf("incomplete window geometry fuzz coverage: state=%d active=%d",
				windowStateMutated.Load(), windowActiveMutated.Load())
		}
		modes := [2]int64{selectContentModes[0].Load(), selectContentModes[1].Load()}
		if modes[0] == 0 || modes[1] == 0 || suggestionPopups.Load() == 0 {
			t.Errorf("incomplete option coverage: select modes %v, custom suggestion popups %d", modes, suggestionPopups.Load())
			return
		}
		t.Logf("opened %d default and %d custom Select popups, %d custom Combobox popups, %d color and %d date range mutations",
			modes[0], modes[1], suggestionPopups.Load(), colorControlsMutated.Load(), dateRangeControlsMutated.Load())
	})
	for _, seed := range append([]int64{1, 42, 20261111}, extraIncrementalSeeds(t)...) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			mainSeedsRan.Add(1)
			runIncrementalRandomChanges(t, seed, steps, false, nil, &dialogsShown, &splitDrags, &suggestionPopups, &disclosuresMutated, &toolbarsMutated, &colorControlsMutated, &dateRangeControlsMutated, &gridsMutated, &windowStateMutated, &windowActiveMutated, &selectContentModes, &styleReaders)
			t.Run("image-sources", func(t *testing.T) {
				runIncrementalImageChanges(t, seed, steps)
			})
			t.Run("scroll-content", func(t *testing.T) {
				runIncrementalScrollContent(t, seed, steps)
			})
			t.Run("navigation-stack", func(t *testing.T) {
				runIncrementalNavigationStack(t, seed, steps)
			})
		})
	}
	t.Run("threaded", func(t *testing.T) {
		t.Parallel()
		seeds := []int64{1, 42, 20261111}
		var stats threadedRandomStats
		t.Cleanup(func() {
			if t.Failed() {
				return
			}
			// Guard against the threaded submission channel never exercising
			// repaint paths when the full multi-seed suite runs, without
			// making single-seed runs flaky under wall-clock anim backpressure.
			if stats.seedsRan.Load() == int64(len(seeds)) && len(seeds) >= 2 {
				if stats.motionRepaints.Load() == 0 || stats.canvasRepaints.Load() == 0 {
					t.Errorf("threaded group missed repaint paths across %d seeds: motionRepaints=%d canvasRepaints=%d",
						stats.seedsRan.Load(), stats.motionRepaints.Load(), stats.canvasRepaints.Load())
				}
			}
		})
		for _, seed := range seeds {
			t.Run(fmt.Sprint(seed), func(t *testing.T) {
				t.Parallel()
				mainSeedsRan.Add(1)
				runIncrementalRandomChanges(t, seed, steps, true, &stats, &dialogsShown, &splitDrags, &suggestionPopups, &disclosuresMutated, &toolbarsMutated, &colorControlsMutated, &dateRangeControlsMutated, &gridsMutated, &windowStateMutated, &windowActiveMutated, &selectContentModes, &styleReaders)
			})
		}
	})
	t.Run("selectable-text", func(t *testing.T) {
		t.Parallel()
		testIncrementalSelectableText(t, steps)
	})
	t.Run("multiline-scroll", func(t *testing.T) {
		t.Parallel()
		// An even seed runs the Editor fixture, an odd one the TextArea.
		for _, seed := range append([]int64{2026120301, 2026120302}, extraIncrementalSeeds(t)...) {
			t.Run(fmt.Sprint(seed), func(t *testing.T) {
				t.Parallel()
				testIncrementalMultiLineScroll(t, seed, steps)
			})
		}
	})
	t.Run("menu-kinds", func(t *testing.T) {
		t.Parallel()
		testIncrementalMenuKinds(t, steps)
	})
	t.Run("list-section-headers", func(t *testing.T) {
		t.Parallel()
		for _, seed := range append([]int64{20261128}, extraIncrementalSeeds(t)...) {
			t.Run(fmt.Sprint(seed), func(t *testing.T) {
				t.Parallel()
				testIncrementalListSectionHeaders(t, seed, steps)
			})
		}
	})
	t.Run("info-bar", func(t *testing.T) {
		t.Parallel()
		testIncrementalInfoBar(t, steps)
	})
	t.Run("toolbar", func(t *testing.T) {
		t.Parallel()
		for _, seed := range append([]int64{2026112901}, extraIncrementalSeeds(t)...) {
			t.Run(fmt.Sprint(seed), func(t *testing.T) {
				t.Parallel()
				testIncrementalRandomToolbarsWithSteps(t, seed, steps)
			})
		}
	})
	t.Run("external-dnd", func(t *testing.T) {
		t.Parallel()
		for _, seed := range append([]int64{2026120101}, extraIncrementalSeeds(t)...) {
			t.Run(fmt.Sprint(seed), func(t *testing.T) {
				t.Parallel()
				testIncrementalExternalDnDWithSteps(t, seed, steps)
			})
		}
	})
	t.Run("css-grid", func(t *testing.T) {
		t.Parallel()
		for _, seed := range append([]int64{20261203}, extraIncrementalSeeds(t)...) {
			t.Run("inline/"+fmt.Sprint(seed), func(t *testing.T) {
				t.Parallel()
				testIncrementalRandomCSSGridWithSteps(t, seed, steps, false)
			})
			t.Run("threaded/"+fmt.Sprint(seed), func(t *testing.T) {
				t.Parallel()
				testIncrementalRandomCSSGridWithSteps(t, seed, steps, true)
			})
		}
	})
	t.Run("corner-radii", func(t *testing.T) {
		t.Parallel()
		for _, seed := range append([]int64{2026120301}, extraIncrementalSeeds(t)...) {
			t.Run(fmt.Sprint(seed), func(t *testing.T) {
				t.Parallel()
				testIncrementalRandomCornerRadiiWithSteps(t, seed, steps)
			})
		}
	})
	t.Run("font-family-overflow-wrap", func(t *testing.T) {
		t.Parallel()
		for _, seed := range append([]int64{2026120401}, extraIncrementalSeeds(t)...) {
			t.Run(fmt.Sprint(seed), func(t *testing.T) {
				t.Parallel()
				testIncrementalRandomFontFamilyAndOverflowWrapWithSteps(t, seed, steps)
			})
		}
	})
	t.Run("numberfield", func(t *testing.T) {
		t.Parallel()
		for _, seed := range append([]int64{2026120401}, extraIncrementalSeeds(t)...) {
			t.Run(fmt.Sprint(seed), func(t *testing.T) {
				t.Parallel()
				testIncrementalRandomNumberFieldsWithSteps(t, seed, steps)
			})
		}
	})
	t.Run("rich-inline-box", func(t *testing.T) {
		t.Parallel()
		for _, seed := range append([]int64{2026120801}, extraIncrementalSeeds(t)...) {
			t.Run(fmt.Sprint(seed), func(t *testing.T) {
				t.Parallel()
				testIncrementalRandomRichInlineBoxWithSteps(t, seed, steps)
			})
		}
	})
	t.Run("text-role", func(t *testing.T) {
		t.Parallel()
		for _, seed := range append([]int64{2026120801}, extraIncrementalSeeds(t)...) {
			t.Run(fmt.Sprint(seed), func(t *testing.T) {
				t.Parallel()
				testIncrementalRandomTextRoleWithSteps(t, seed, steps)
			})
		}
	})
	t.Run("collection-focus", func(t *testing.T) {
		t.Parallel()
		for _, seed := range append([]int64{2026120901}, extraIncrementalSeeds(t)...) {
			t.Run(fmt.Sprint(seed), func(t *testing.T) {
				t.Parallel()
				testIncrementalCollectionFocusWithSteps(t, seed, steps)
			})
		}
	})
	t.Run("with-theme", func(t *testing.T) {
		t.Parallel()
		for _, seed := range append([]int64{2026120901}, extraIncrementalSeeds(t)...) {
			t.Run(fmt.Sprint(seed), func(t *testing.T) {
				t.Parallel()
				testIncrementalRandomWithThemeWithSteps(t, seed, steps)
			})
		}
	})
	t.Run("elevation", func(t *testing.T) {
		t.Parallel()
		for _, seed := range append([]int64{2026120901}, extraIncrementalSeeds(t)...) {
			t.Run(fmt.Sprint(seed), func(t *testing.T) {
				t.Parallel()
				testIncrementalRandomElevationWithSteps(t, seed, steps)
			})
		}
	})
	t.Run("table-pins", func(t *testing.T) {
		t.Parallel()
		for _, seed := range append([]int64{2026121901}, extraIncrementalSeeds(t)...) {
			t.Run(fmt.Sprint(seed), func(t *testing.T) {
				t.Parallel()
				testIncrementalTablePinsWithSteps(t, seed, steps)
			})
		}
	})
	t.Run("tabs", func(t *testing.T) {
		t.Parallel()
		for _, seed := range append([]int64{2026121911}, extraIncrementalSeeds(t)...) {
			t.Run(fmt.Sprint(seed), func(t *testing.T) {
				t.Parallel()
				testIncrementalTabsWithSteps(t, seed, steps)
			})
		}
	})
	t.Run("tabs-overflow", func(t *testing.T) {
		t.Parallel()
		for _, seed := range append([]int64{2026121912}, extraIncrementalSeeds(t)...) {
			t.Run(fmt.Sprint(seed), func(t *testing.T) {
				t.Parallel()
				testIncrementalTabsOverflowWithSteps(t, seed, steps)
			})
		}
	})
	t.Run("dnd", func(t *testing.T) {
		t.Parallel()
		for _, seed := range append([]int64{2026121913}, extraIncrementalSeeds(t)...) {
			t.Run(fmt.Sprint(seed), func(t *testing.T) {
				t.Parallel()
				testIncrementalDnDWithSteps(t, seed, steps)
			})
		}
	})
	t.Run("treetable", func(t *testing.T) {
		t.Parallel()
		for _, seed := range append([]int64{2026121902}, extraIncrementalSeeds(t)...) {
			t.Run(fmt.Sprint(seed), func(t *testing.T) {
				t.Parallel()
				testIncrementalTreeTableWithSteps(t, seed, steps)
			})
		}
	})
	t.Run("control-size-form", func(t *testing.T) {
		t.Parallel()
		for _, seed := range append([]int64{2026121902}, extraIncrementalSeeds(t)...) {
			t.Run(fmt.Sprint(seed), func(t *testing.T) {
				t.Parallel()
				testIncrementalRandomControlSizeAndFormWithSteps(t, seed, steps)
			})
		}
	})
}

type threadedRandomStats struct {
	seedsRan       atomic.Int64
	motionRepaints atomic.Int64
	canvasRepaints atomic.Int64
}

func runIncrementalRandomChanges(t *testing.T, seed int64, steps int, threaded bool, threadedStats *threadedRandomStats, dialogsShown, splitDrags, suggestionPopups, disclosuresMutated, toolbarsMutated, colorControlsMutated, dateRangeControlsMutated, gridsMutated, windowStateMutated, windowActiveMutated *atomic.Int64, selectContentModes, styleReaders *[2]atomic.Int64) {
	rng := rand.New(rand.NewSource(seed))
	splitRNG := rand.New(rand.NewSource(seed)) // keep the existing tree and operation draws
	infoBarRNG := rand.New(rand.NewSource(seed + 60))
	toolbarRNG := rand.New(rand.NewSource(seed + 65))
	colorRNG := rand.New(rand.NewSource(seed + 70))
	dateRangeRNG := rand.New(rand.NewSource(seed + 71))
	gridRNG := rand.New(rand.NewSource(seed + 58))
	geomRNG := rand.New(rand.NewSource(seed + 66))
	optionRNG := rand.New(rand.NewSource(seed))
	sectionRNG := rand.New(rand.NewSource(seed))
	fontRNG := rand.New(rand.NewSource(seed + 79))
	btnRNG := rand.New(rand.NewSource(seed + 83))
	discreteRNG := rand.New(rand.NewSource(seed + 92))
	nextID, treeSized := 0, 0
	var generate func(depth int) *incrementalTestTree
	generate = func(depth int) *incrementalTestTree {
		nextID++
		key := fmt.Sprintf("n%d", nextID)
		n := &incrementalTestTree{kind: rng.Intn(4), key: key, id: key, text: "label " + key}
		if depth == 0 {
			n.kind = 1 + rng.Intn(3)
		}
		if n.kind == 3 && nextID%2 == 0 {
			n.kind = 5 // Radio content, without changing the random sequence.
		}
		if n.kind == 2 && nextID%3 == 1 {
			n.kind = 6 // RangeSlider, without changing the random sequence.
		}
		if n.kind < 2 && rng.Intn(2) == 0 {
			n.id = "" // Positional keys must survive anonymous child changes too.
		}
		// Form controls, without changing the random sequence.
		switch {
		case n.kind == 1 && n.id != "" && nextID%5 == 2:
			n.kind = 7
		case n.kind == 2 && nextID%3 == 2:
			n.kind = 8
		case n.kind == 3 && nextID%6 == 5:
			n.kind = 10 // Disclosure, without changing the random sequence.
		case n.kind == 3 && nextID%3 == 0:
			n.variable = true // mixed
		case n.kind == 2 && nextID%6 == 0:
			n.kind, n.paneValue = 9, 40
		case n.kind == 2 && nextID%12 == 3:
			n.kind = 11
			n.infoSeverity = InfoBarSeverity(nextID % 4)
			n.infoClosable = nextID%2 == 0
			n.infoAction = nextID%3 == 0
			n.infoContent = nextID%4 == 0
		case n.kind == 2 && nextID%12 == 9:
			n.kind = 12
			n.variable = nextID%2 == 0
			n.extraPane = nextID%4 == 1
			n.flexiblePane = nextID%5 == 0
		case n.kind == 3 && nextID%24 == 1:
			n.kind = 13
			n.colorValue = HSV(float32((nextID*37)%360), 0.7, 0.8)
			n.colorAlpha = nextID%2 == 0
			n.infoContent = nextID%3 == 0
		case n.kind == 3 && nextID%12 == 7:
			n.kind = 14
			n.colorValue = HSVA(float32((nextID*53)%360), 0.8, 0.9, 0.6)
			n.colorAlpha = nextID%2 == 0
			n.colorCompact = nextID%3 == 0
			n.colorUnset = nextID%4 == 0
			n.infoClosable = nextID%5 == 0
		case n.kind == 1 && n.id != "" && nextID%15 == 3:
			n.kind = 15
			start := DateOf(2026, time.Month(1+nextID%12), 1+nextID%20)
			n.rangeValue = DateRangeOf(start, start.AddDays(nextID%7))
			n.rangeMonths = 1 + nextID%2
			n.rangeNonContiguous = nextID%2 == 0
			n.infoContent = nextID%3 == 0
		}
		if n.kind == 0 && n.id != "" {
			// Watched in reused views whose parents render again.
			n.sized = func(*Cx, Size) { treeSized++ }
		}
		if n.kind == 0 && nextID%3 == 0 {
			n.deco = "deco " + key // without a random draw, keeping the sequence
		}
		n.style.Column().Gap(float32(rng.Intn(5))).Padding(float32(rng.Intn(4))).Shrink(0)
		// Motion elements in kept views, memos and lists (ADR-020),
		// without a random draw.
		if n.id != "" && nextID%2 == 1 {
			// Scales 0 (none), 0.45 and 0.9 (ADR-023).
			n.style.AnimateLayout().Enter(Motion{Opacity: 0.2, Y: 6, Scale: float32(nextID%3) * 0.45}).Transition(120 * time.Millisecond)
			if nextID%4 == 1 {
				n.style.Exit(Motion{Opacity: 0, Y: -6, Scale: 1.1}).EffectOrigin(0.5, 0)
			}
			// Curves and timing (ADR-032), without a random draw.
			switch nextID % 8 {
			case 1:
				n.style.ExitTiming(Timing{Duration: 80 * time.Millisecond, Delay: 20 * time.Millisecond, Easing: EaseIn})
			case 3:
				n.style.Delay(30 * time.Millisecond).Ease(CubicBezier(0.3, 0, 0.2, 1))
			case 5:
				n.style.EnterTiming(Timing{Duration: 100 * time.Millisecond, Delay: 40 * time.Millisecond, Easing: SpringBounce(0.4)})
			}
		}
		if nextID%5 == 4 {
			n.style.Opacity(0.8)
		}
		// Static effects (ADR-023), without a random draw; the Gap
		// change below changes them.
		switch nextID % 7 {
		case 2:
			n.style.ScaleEffect(0.9)
		case 5:
			n.style.RotationEffect(0.05).EffectOrigin(0, 1)
		}
		n.motion = nextID%6 == 3
		if n.kind == 0 {
			for range 2 + rng.Intn(3) {
				n.children = append(n.children, generate(depth-1))
			}
		}
		return n
	}
	tree := &incrementalTestTree{key: "tree", id: "tree"}
	tree.style.Column().Gap(3)
	for range 5 {
		tree.children = append(tree.children, generate(3))
	}
	list := &incrementalTestTree{kind: 4, key: "list", id: "list", variable: seed%2 != 0, sectionHeaders: true, selection: &Selection{}}
	var lastScrollGen uint64
	var repeatedScroll bool
	scrollReports, scrollSettled, scrollTargets := 0, 0, 0
	// Unlike root/scroll, whose enclosing root build is never reused, pane's
	// plain scroller sits in a reusable build: its offset is placed, not
	// built (D3500).
	// panesGrouped counts the pane offset changes whose frame kept its
	// children's placement as a group (keepChildren, ADR-096).
	panesKept, panesGrouped := 0, 0
	pane := newView(func(*Cx) Element {
		d := Div().ID("pane").Column().Width(90).Shrink(0).OverflowYScroll()
		for i := range 30 {
			if i%2 != 0 { // a plain row's hover is a style read (ADR-095)
				d.Child(Div().ID(fmt.Sprint("pane", i)).Height(24).Shrink(0).HoverStyle(func(s *Style) { s.Background(RGB(0xddeeff)) }).
					Child(Text(fmt.Sprint("Row ", i)).ID("label").HoverStyle(func(s *Style) { s.TextColor(RGB(0x224466)) })))
				continue
			}
			d.Child(Button(fmt.Sprint("pane", i), fmt.Sprint("Row ", i)).Height(24).Shrink(0).
				HoverStyle(func(s *Style) { s.Background(RGB(0xddeeff)) }))
		}
		return d
	})
	list.scrolled = func(cx *Cx, _ ScrollInfo) {
		gen := cx.w.presented.gen
		repeatedScroll = repeatedScroll || gen == lastScrollGen
		lastScrollGen = gen
		scrollReports++
	}
	list.style.Grow(1).Basis(0).MinHeight(0)
	for range 30 {
		c := generate(2)
		if c.kind != 0 && c.kind != 4 && sectionRNG.Intn(4) == 0 {
			c.header = true
		}
		list.children = append(list.children, c)
	}
	nextSectionID := 0
	listHeaderInserts, listHeaderDeletes, listHeaderFlips := 0, 0, 0
	var compactSeen, wideSeen bool
	// Animated values (ADR-032): level is read in a Canvas, which
	// repaints, gap in Render. The Canvas is shown only when wide:
	// it keeps color transitions from repainting (colorUnsafe).
	var level, gap Animated[float32]
	responsive := newView(func(cx *Cx) Element {
		if cx.WindowSize().Width < 680 {
			compactSeen = true
			return Button("compact", "Menu")
		}
		wideSeen = true
		return Div().ID("wide").Row().Gap(4+gap.Value(cx)).Child(Text("Wide").ID("label"), Button("action", "Action"),
			Canvas(func(p *Painter) { p.FillRect(0, 0, 4+level.Value(p), 8, RGB(0x3366aa)) }).ID("level").Width(48).Height(8).Shrink(0))
	})
	var query string
	search := newView(func(*Cx) Element {
		return SearchField("query", query).OnChange(func(_ *Cx, s string) { query = s }).Label("Search").Width(100).Suggestions([]string{"one", "two"})
	})
	cellWidth := float32(24)
	gridItems := make([]string, 40)
	for i := range gridItems {
		gridItems[i] = strconv.Itoa(i)
	}
	var gridSelection Selection
	grid := newView(func(*Cx) Element {
		return GridView("tiles", Slice(gridItems, func(s string) string { return s }),
			func(_ *Cx, item string, _ int) Element { return Text(item) }).
			CellSize(cellWidth, 16).Width(100).Height(32).Shrink(0).Selection(&gridSelection)
	})
	checked, selected := false, "a"
	tabVariant := 0
	var disableTab, disableBar, removeTab, addTab bool
	options := []string{"First", "Second"}
	selectIndex, selectContent := 0, 0
	var comboValue string
	drFieldVal := DateRangeOf(DateOf(2026, time.January, 5), DateOf(2026, time.January, 8))
	drFieldMonths := 2
	drFieldClearable, drFieldReadOnly, drFieldDisabled, drFieldPresets := true, false, false, true
	optionContent := func(_ *Cx, index int, state OptionState) Element {
		label := Text(options[index]).ID("caption")
		if state.Highlighted {
			label.Bold()
		}
		return Row(Div().Size(5).Shrink(0).Background(RGB(0x557799)), label).Gap(4)
	}
	controlMotion := newView(func(*Cx) Element {
		tabs := Tabs("tabs", selected).OnSelect(func(_ *Cx, key string) { selected = key })
		if tabVariant == 0 {
			tabs.Tab("a", "A").Tab("b", "Longer tab")
		} else {
			active := tabVariant
			first := Tab("a", "A").Icon(IconFile).Disabled(disableTab)
			if selected == "a" {
				first.Content(Row(Text("Active"), Div().Size(6).Background(RGB(0x995522))).Gap(4))
			}
			if !removeTab {
				tabs.Add(first)
			}
			tabs.Add(Tab("b", "Longer tab").Disabled(active%2 == 0).Closable(false).
				Content(Row(Text("Longer tab"), Div().Width(6).Height(28+float32(active%4)*4)).Gap(4))).
				Width(130).Disabled(disableBar).OnClose(func(*Cx, string) {}).
				TabContextMenu(func(*Cx, string) []MenuItem {
					if active%4 == 0 {
						return nil
					}
					return []MenuItem{{ID: "option", Title: "Tab option"}}
				}).
				TabStyle(PartStyle{
					Base:     func(s *Style) { s.PaddingStart(6).Radius(float32(active % 4)) },
					Selected: func(s *Style) { s.TextColor(RGB(0x115588)) },
					Hover:    func(s *Style) { s.Background(RGB(0xaabbcc)) },
					Disabled: func(s *Style) { s.Opacity(0.4) },
				}).
				IndicatorPosition(TabIndicatorPosition(active % 2)).
				IndicatorWidth(TabIndicatorWidth(active % 2)).
				IndicatorColor(RGB(0x332266)).IndicatorRadius(1).
				IndicatorThickness(1 + float32(active%4)).IndicatorHidden(active%4 == 3)
			if active%2 == 0 {
				tabs.Height(float32(20 + active))
			}
			if addTab {
				tabs.Tab("extra", "Extra")
			}
		}
		picker := SelectStrings("select", options).SelectedKey(options[selectIndex]).Searchable().
			OnSelect(func(_ *Cx, _ string, item string) {
				if i := slices.Index(options, item); i >= 0 {
					selectIndex = i
				}
			})
		if selectContent != 0 {
			picker.OptionContent(func(cx *Cx, item string, state OptionState) Element {
				return optionContent(cx, max(0, slices.Index(options, item)), state)
			})
		}
		return Div().ID("control-motion").Row().Gap(6).Shrink(0).AlignItems(Center).Child(
			Checkbox("switch", checked).Switch().Label("Switch").OnToggle(func(_ *Cx, value bool) { checked = value }),
			tabs,
			Button("menu", "Menu").Menu(
				MenuItem{ID: "more", Title: "More", Items: []MenuItem{
					MenuCheckboxItem(checked, MenuItem{ID: "opt", Title: "Option", OnSelect: func(*Cx) {}}),
					MenuRadioGroup("tab-pick", selected).
						Item("a", MenuItem{ID: "a", Title: "Pick A"}).
						Item("b", MenuItem{ID: "b", Title: "Pick B"}).
						OnSelect(func(_ *Cx, v string) { selected = v }),
				}},
				MenuCheckboxItem(checked, MenuItem{ID: "flag", Title: "Flag", OnSelect: func(*Cx) {}}),
			),
			picker,
			Button("tip", "Tip").Tooltip("A control tip"),
			Combobox("combo", comboValue, options).OnChange(func(_ *Cx, s string) { comboValue = s }).Width(92).SuggestionContent(optionContent),
			func() Element {
				dr := DateRangeField("date-range", drFieldVal).
					Months(drFieldMonths).
					Clearable(drFieldClearable).
					ReadOnly(drFieldReadOnly).
					Disabled(drFieldDisabled).
					OnChange(func(_ *Cx, next DateRange) { drFieldVal = next })
				if drFieldPresets {
					dr.Presets(DateRangePreset{Label: "Week", Range: DateRangeOf(DateOf(2026, time.January, 1), DateOf(2026, time.January, 7))})
				}
				return dr
			}(),
		)
	})
	var wheelGap, fitPad float32
	var wheelSeen bool
	sizeCalls := 0
	var scrollProbe Ref
	probeShown := false
	var toolsDirection, probeDirection LayoutDirection
	var probeScrollbarX, probeScrollbarY ScrollbarVisibility
	probeSize := Size{Width: 300, Height: 300}
	winStatus := newView(func(cx *Cx) Element {
		return Div().ID("win-status").Row().Height(14).Shrink(0).Gap(4).Child(
			Text(cx.WindowState().String()).ID("state"),
			Text(fmt.Sprintf("%v", cx.WindowActive())).ID("active"),
			Memo("memo-win", func(cx *Cx) Element {
				return Text(fmt.Sprintf("%s:%v", cx.WindowState(), cx.WindowActive())).ID("memo-win")
			}),
			&fuzzWinStateComp{},
			&fuzzWinActiveComp{},
		)
	})
	root := newView(func(cx *Cx) Element {
		d := Div().ID("root").Column().SizeFull().OnWheel(func(cx *Cx, e WheelEvent) bool {
			if e.Mods&ModCtrl == 0 && e.Zoom == 1 {
				return false
			}
			wheelGap, wheelSeen = float32(int(wheelGap+1)%6), true
			return true
		}).Child(
			Div().ID("tools").LayoutDirection(toolsDirection).Row().Gap(4+wheelGap).Padding(fitPad).Shrink(0).Child(
				Button("a", "Alpha").HoverStyle(func(s *Style) { s.PaddingX(17) }).
					ActiveStyle(func(s *Style) { s.Height(29) }).
					FocusStyle(func(s *Style) { s.Border(2, RGB(0x336699)) }),
				Button("b", "Beta"), Checkbox("check", false), Embed(responsive), Embed(search), Embed(grid)),
			Embed(winStatus),
			Embed(controlMotion),
			Div().Row().Grow(1).MinHeight(0).Child(
				// Its size feeds back into the layout before the frame is shown.
				Div().ID("scroll").Column().WidthPercent(55).OverflowYScroll().
					OnSizeChange(func(cx *Cx, s Size) { sizeCalls++; fitPad = float32(int(s.Width) % 4) }).
					Child(Embed(tree)),
				Embed(list), Embed(pane)))
		if probeShown {
			d.Child(Div().ID("scroll-probe").LayoutDirection(probeDirection).Row().Width(170).Height(30).Shrink(0).OverflowScroll().Ref(&scrollProbe).
				ScrollbarVisibilityX(probeScrollbarX).ScrollbarVisibilityY(probeScrollbarY).
				Child(Div().Width(probeSize.Width).Height(probeSize.Height).Shrink(0),
					Div().ID("target").Size(12).Shrink(0)))
		}
		return d
	})
	h := NewHeadless(root, HeadlessOptions{Width: 700, Height: 420, ManualClock: true, verifyIncremental: true})
	var (
		exec *threadedRenderExecutor
		dev  *webgputest.Device
	)
	if threaded {
		dev = webgputest.New()
		dev.Strict = true
		dev.DiscardCalls = true
		h.do(func() {
			exec = newThreadedRenderExecutor(h.app, newWebGPUTestBackend(dev))
			h.app.executor = exec
			exec.registerWindow(h.w, platform.SurfaceTarget{Kind: platform.SurfaceMetalLayer})
			h.w.surfaceConfigPending = true
			h.w.markDirty()
		})
		t.Logf("executor=threaded seed=%d steps=%d", seed, steps)
	} else {
		t.Logf("executor=inline seed=%d steps=%d", seed, steps)
	}
	defer func() {
		if exec != nil {
			h.do(func() { exec.shutdown(nil) })
			if len(dev.Violations) != 0 {
				t.Errorf("webgputest Strict violations: %v", dev.Violations)
			}
		}
		h.Close()
	}()
	noErrors(t, h)
	width, height, scale := float32(700), float32(420), float32(1)
	ops := rng.Perm(24)
	moves, layersShown, motionFrames, motionRepaints, canvasRepaints := 0, 0, 0, 0, 0
	searchEdits := 0
	controlFrames, submenuDirectionChanges, selectDirectionChanges := 0, 0, 0
	tabMenus, emptyTabMenus := 0, 0
	scrollbarEvents, directionReveals := 0, 0
	stringsChanges := 0
	discreteBursts := 0
	fuzzCustomStrings := testCustomStrings()
	for step := range steps {
		if step%len(ops) == 0 {
			ops = rng.Perm(len(ops))
		}
		op := ops[step%len(ops)]
		var nodes, parents, leaves, buttonNodes, splits, disclosures, infoBars, toolbars, colorNodes, dateRangeNodes []*incrementalTestTree
		var anchored, loadingBtn, loadingToolbar *incrementalTestTree
		parentOf := map[*incrementalTestTree]*incrementalTestTree{}
		var walk func(*incrementalTestTree)
		walk = func(n *incrementalTestTree) {
			nodes = append(nodes, n)
			if n.kind == 0 || n.kind == 4 {
				parents = append(parents, n)
			} else {
				leaves = append(leaves, n)
			}
			if n.kind == 2 {
				buttonNodes = append(buttonNodes, n)
				if n.buttonLoading {
					loadingBtn = n
				}
			}
			if n.kind == 9 {
				splits = append(splits, n)
			}
			if n.kind == 10 {
				disclosures = append(disclosures, n)
			}
			if n.kind == 11 {
				infoBars = append(infoBars, n)
			}
			if n.kind == 12 {
				toolbars = append(toolbars, n)
				if n.buttonLoading {
					loadingToolbar = n
				}
			}
			if n.kind == 13 || n.kind == 14 {
				colorNodes = append(colorNodes, n)
			}
			if n.kind == 15 {
				dateRangeNodes = append(dateRangeNodes, n)
			}
			if n.anchored {
				anchored = n
			}
			for _, c := range n.children {
				parentOf[c] = n
				walk(c)
			}
		}
		walk(tree)
		walk(list)
		n := nodes[rng.Intn(len(nodes))]
		parent := parents[rng.Intn(len(parents))]
		switch op {
		case 0, 16:
			n = leaves[rng.Intn(len(leaves))]
			update(h, n, func() {
				n.text = fmt.Sprintf("step %d %s", step, stringsForIncrementalTest[rng.Intn(len(stringsForIncrementalTest))])
				n.checked = !n.checked
				if n.kind == 10 {
					if step%3 == 0 {
						n.disabled = !n.disabled
					}
					if step%2 == 0 {
						n.variable = !n.variable
					}
					disclosuresMutated.Add(1)
				}
			})
			if len(disclosures) > 0 && n.kind != 10 && step%4 == 0 {
				d := disclosures[step%len(disclosures)]
				update(h, d, func() {
					d.checked = !d.checked
					if step%8 == 0 {
						d.disabled = !d.disabled
					}
					if step%12 == 0 {
						d.variable = !d.variable
					}
					disclosuresMutated.Add(1)
				})
			}
			if op == 16 && len(splits) > 0 {
				split := splits[splitRNG.Intn(len(splits))]
				update(h, split, func() {
					switch splitRNG.Intn(4) {
					case 0:
						split.extraPane = !split.extraPane
					case 1:
						split.flexiblePane = !split.flexiblePane
						split.paneValue = 40
						if split.flexiblePane {
							split.paneValue = 1
						}
					case 2:
						split.controlledPane = !split.controlledPane
					case 3:
						split.collapsedPane = !split.collapsedPane
					}
				})
			}
			if op == 0 && len(infoBars) > 0 {
				ib := infoBars[infoBarRNG.Intn(len(infoBars))]
				update(h, ib, func() {
					ib.infoSeverity = InfoBarSeverity(infoBarRNG.Intn(4))
					ib.checked = !ib.checked
					ib.text = fmt.Sprintf("info %d", step)
					switch infoBarRNG.Intn(3) {
					case 0:
						ib.infoClosable = !ib.infoClosable
					case 1:
						ib.infoAction = !ib.infoAction
					case 2:
						ib.infoContent = !ib.infoContent
					}
				})
			}
			if op == 0 && len(toolbars) > 0 {
				if loadingToolbar != nil {
					lt := loadingToolbar
					update(h, lt, func() { lt.buttonLoading = false })
				} else {
					tb := toolbars[toolbarRNG.Intn(len(toolbars))]
					update(h, tb, func() {
						tb.checked = !tb.checked
						tb.text = fmt.Sprintf("tb %d", step)
						switch toolbarRNG.Intn(4) {
						case 0:
							tb.variable = !tb.variable
						case 1:
							tb.extraPane = !tb.extraPane
						case 2:
							tb.flexiblePane = !tb.flexiblePane
						case 3:
							tb.disabled = !tb.disabled
						}
						switch btnRNG.Intn(3) {
						case 0:
							tb.destructive = !tb.destructive
						case 1:
							tb.buttonLoading = true
						}
						toolbarsMutated.Add(1)
					})
				}
			}
			if op == 0 && len(buttonNodes) > 0 {
				if loadingBtn != nil {
					lb := loadingBtn
					update(h, lb, func() { lb.buttonLoading = false })
				} else {
					bn := buttonNodes[btnRNG.Intn(len(buttonNodes))]
					update(h, bn, func() {
						switch btnRNG.Intn(4) {
						case 0:
							bn.destructive = !bn.destructive
						case 1:
							bn.buttonSubtle = !bn.buttonSubtle
						case 2:
							bn.buttonLoading = true
						case 3:
							bn.iconButton = !bn.iconButton
						}
					})
				}
			}
			if op == 0 && len(colorNodes) > 0 {
				cn := colorNodes[colorRNG.Intn(len(colorNodes))]
				update(h, cn, func() {
					cn.text = fmt.Sprintf("clr %d", step)
					switch colorRNG.Intn(5) {
					case 0:
						cn.colorValue = HSVA(float32(colorRNG.Intn(360)), float32(colorRNG.Intn(101))/100, float32(colorRNG.Intn(101))/100, float32(colorRNG.Intn(101))/100)
					case 1:
						cn.colorAlpha = !cn.colorAlpha
					case 2:
						cn.colorCompact = !cn.colorCompact
						cn.variable = !cn.variable
					case 3:
						cn.colorUnset = !cn.colorUnset
						cn.infoContent = !cn.infoContent
					case 4:
						cn.checked = !cn.checked
						cn.disabled = !cn.disabled
						cn.infoClosable = !cn.infoClosable
					}
					colorControlsMutated.Add(1)
				})
			}
			if op == 0 && len(dateRangeNodes) > 0 {
				dn := dateRangeNodes[dateRangeRNG.Intn(len(dateRangeNodes))]
				update(h, dn, func() {
					dn.text = fmt.Sprintf("rng %d", step)
					switch dateRangeRNG.Intn(4) {
					case 0:
						if dateRangeRNG.Intn(4) == 0 {
							dn.rangeValue = DateRange{}
						} else {
							start := DateOf(2026, time.Month(1+dateRangeRNG.Intn(12)), 1+dateRangeRNG.Intn(20))
							dn.rangeValue = DateRangeOf(start, start.AddDays(dateRangeRNG.Intn(10)))
						}
					case 1:
						if dn.rangeMonths == 1 {
							dn.rangeMonths = 2
						} else {
							dn.rangeMonths = 1
						}
					case 2:
						dn.rangeNonContiguous = !dn.rangeNonContiguous
						dn.infoContent = !dn.infoContent
					case 3:
						dn.checked = !dn.checked
						dn.disabled = !dn.disabled
					}
					dateRangeControlsMutated.Add(1)
				})
			}
			if op == 0 {
				update(h, controlMotion, func() {
					switch dateRangeRNG.Intn(4) {
					case 0:
						if dateRangeRNG.Intn(3) == 0 {
							drFieldVal = DateRange{}
						} else {
							start := DateOf(2026, time.Month(1+dateRangeRNG.Intn(12)), 1+dateRangeRNG.Intn(20))
							drFieldVal = DateRangeOf(start, start.AddDays(1+dateRangeRNG.Intn(5)))
						}
					case 1:
						drFieldMonths = 3 - drFieldMonths
					case 2:
						drFieldClearable = !drFieldClearable
						drFieldPresets = !drFieldPresets
					case 3:
						drFieldReadOnly = !drFieldReadOnly
						if drFieldReadOnly {
							drFieldDisabled = !drFieldDisabled
						} else {
							drFieldDisabled = false
						}
					}
					dateRangeControlsMutated.Add(1)
				})
			}
		case 1, 2:
			if len(nodes) > 400 {
				// Long runs keep the tree's size bounded.
				break
			}
			update(h, parent, func() {
				at := len(parent.children)
				if op == 1 && at > 0 {
					at /= 2 // Include insertion before existing positional children.
				}
				parent.children = slices.Insert(parent.children, at, generate(1))
			})
		case 3:
			update(h, parent, func() {
				if len(parent.children) > 1 {
					at := rng.Intn(len(parent.children))
					parent.children = slices.Delete(parent.children, at, at+1)
				}
			})
		case 4, 5, 6, 7, 8, 9:
			update(h, n, func() {
				switch op {
				case 4:
					n.style.Width(float32(35 + rng.Intn(220)))
				case 5:
					n.style.Height(float32(15 + rng.Intn(100)))
				case 6:
					g := rng.Intn(12)
					n.style.Gap(float32(g)).ScaleEffect(1 - float32(g%3)*0.1).RotationEffect(float32(g%2) * 0.05)
				case 7:
					n.style.Padding(float32(rng.Intn(10)))
				case 8:
					n.style.Hidden(!n.style.hidden)
				case 9:
					if n.style.direction == dirColumn {
						n.style.Row()
					} else {
						n.style.Column()
					}
				}
			})
			if op == 9 {
				target := n
				if (target.kind != 0 || target == tree) && parent.kind == 0 && parent != tree {
					target = parent
				}
				if target.kind == 0 && target != tree && gridRNG.Intn(2) == 0 {
					update(h, target, func() {
						if target.style.direction == dirGrid {
							target.style.Column()
						} else {
							target.style.Grid().GridColumnCount(1 + gridRNG.Intn(3))
						}
						gridsMutated.Add(1)
					})
				}
			}
		case 10, 11, 12:
			var id string
			var p Point
			var dividers []Point
			h.do(func() {
				var candidates []*node
				for _, n := range h.w.presented.focusOrder() {
					vis := n.bounds.Intersect(n.clip)
					if !n.hidden && !vis.Empty() && h.w.presented.contains(n, h.w.presented.hitTest(vis.Center())) {
						candidates = append(candidates, n)
						if op == 10 && n.role == RoleSeparator {
							dividers = append(dividers, vis.Center())
						}
					}
				}
				n := candidates[rng.Intn(len(candidates))]
				id, p = n.id, n.bounds.Intersect(n.clip).Center()
			})
			if op == 12 {
				h.Focus(id)
			} else {
				if len(dividers) > 0 {
					d := dividers[splitRNG.Intn(len(dividers))]
					dx := float32(12)
					if splitRNG.Intn(2) == 0 {
						dx = -dx
					}
					h.Drag(d.X, d.Y, d.X+dx, d.Y)
					splitDrags.Add(1)
					if step%2 == 0 && strings.HasSuffix(h.Focused(), "/side-divider") {
						pressKeys(t, h, "enter")
					}
				}
				h.HoverAt(p.X, p.Y)
				if op == 11 {
					h.do(func() { h.w.pointer(pe(platform.PointerDown, p)) })
					noErrors(t, h)
					h.do(func() { h.w.pointer(pe(platform.PointerUp, p)) })
				}
			}
		case 13:
			var paneKids []*node
			var paneGroups int
			h.do(func() {
				id := "root/scroll"
				if rng.Intn(2) == 0 && !h.w.presented.byID.get("root/list").hidden {
					id = "root/list"
				}
				p := h.w.presented.byID.get(id).bounds.Intersect(h.w.presented.byID.get(id).clip).Center()
				e := platform.ScrollEvent{X: p.X, Y: p.Y, DY: float32(rng.Intn(161) - 80), Precise: true}
				switch step % 4 {
				case 0: // Ctrl+wheel reaches the root's OnWheel when the container cannot move.
					e.Mods = platform.Modifiers(ModCtrl)
				case 1: // Pinches skip scroll containers.
					e = platform.ScrollEvent{X: p.X, Y: p.Y, Pinch: true, Magnify: 0.1, Phase: platform.ScrollUpdate}
				}
				h.w.scrollEvent(e)
				// The pane's offset moves without invalidating its build;
				// verification compares the frame with a full build.
				n := h.w.presented.byID.get("root/pane")
				if n == nil {
					return
				}
				// The pointer rests on a pane row, whose hover moves with the
				// scroll. Hovering a plain row keeps the pane's build (ADR-095).
				p = n.bounds.Intersect(n.clip).Center()
				h.w.pointer(pe(pMove, p))
				st, c := h.w.states["root/pane"], h.w.views[pane].build
				if st == nil || c == nil || !c.safe || c.stale {
					return
				}
				if st.consumes(stateScroll) {
					t.Errorf("step %d: a build reads the root/pane offset", step)
				}
				dy, before := float32(48), st.scroll
				if before.Y > n.scrollMax.Y/2 {
					dy = -dy
				}
				paneKids, paneGroups = n.children, h.w.keptGroups
				h.w.scrollEvent(platform.ScrollEvent{X: p.X, Y: p.Y, DY: dy, Precise: true})
				if st.scroll != before && !c.stale {
					panesKept++
				} else {
					paneKids = nil
				}
			})
			if paneKids != nil {
				h.do(func() {
					if n := h.w.presented.byID.get("root/pane"); n != nil && sameSlice(n.children, paneKids) && h.w.keptGroups > paneGroups {
						panesGrouped++
					}
				})
			}
		case 14:
			h.do(func() {
				if h.w.resolvedDirection() == LayoutDirectionRightToLeft {
					h.Window().SetLayoutDirection(LayoutDirectionLeftToRight)
				} else {
					h.Window().SetLayoutDirection(LayoutDirectionRightToLeft)
				}
			})
			width, height = float32(500+rng.Intn(350)), float32(300+rng.Intn(250))
			h.Resize(width, height, scale)
		case 15:
			scale = []float32{1, 1.25, 1.5, 2}[rng.Intn(4)]
			h.Resize(width, height, scale)
			// Zoom and pan the tree, whose views are kept.
			update(h, tree, func() {
				tree.zoom = []Transform{{}, {Scale: 1, X: 3, Y: -2}, {Scale: 0.75, X: 10.3, Y: 4}, {Scale: 1.6, X: -20, Y: 7.5}}[step%4]
			})
		case 17:
			update(h, parent, func() { slices.Reverse(parent.children) })
		case 18:
			if anchored == nil {
				const controls = "root/control-motion/"
				switch controlFrames % 5 {
				case 0:
					update(h, controlMotion, func() {
						tabVariant = (tabVariant + 1) % 7
						checked, selected = true, "b"
					})
					h.Advance(32 * time.Millisecond)
					update(h, controlMotion, func() { checked, selected = false, "a" })
					if tabVariant != 0 {
						const tab = controls + "tabs/a"
						const menu = tab + "/menu"
						opened := false
						h.do(func() { opened = h.w.openContextMenu(h.w.presentedNode(tab)) })
						if !opened {
							t.Fatalf("step %d: tab menu did not handle the request", step)
						}
						if tabVariant%4 == 0 {
							emptyTabMenus++
							if h.Find(menu) != nil {
								t.Fatalf("step %d: empty tab menu opened", step)
							}
							break
						}
						tabMenus++
						if h.Find(menu+"/option") == nil {
							t.Fatalf("step %d: tab menu did not open", step)
						}
						update(h, controlMotion, func() {
							switch tabVariant % 3 {
							case 1:
								disableTab, addTab = true, true
							case 2:
								removeTab = true
							default:
								disableBar = true
							}
						})
						if stillOpen := h.Find(menu) != nil; stillOpen != disableTab {
							t.Fatalf("step %d: tab menu open=%v after a tab or bar change", step, stillOpen)
						} else if stillOpen {
							pressKeys(t, h, "escape")
						}
						update(h, controlMotion, func() {
							disableTab, disableBar, removeTab, addTab = false, false, false, false
						})
						if h.Find(menu) != nil {
							t.Fatalf("step %d: tab menu reopened after the change was undone", step)
						}
					}
				case 1, 2:
					id := controls + "menu"
					if controlFrames%5 == 2 {
						id = controls + "select"
						update(h, controlMotion, func() {
							selectIndex = optionRNG.Intn(len(options))
							selectContent = optionRNG.Intn(2)
						})
					}
					// Random input can leave an earlier popup open. Start
					// this keyboard sequence outside those layers.
					h.do(func() { h.w.dismissFrom(h.w.presentedNode(controls + "switch")) })
					h.Focus(id)
					if h.Focused() != id || h.Find(id).Expanded == nil || *h.Find(id).Expanded {
						t.Fatalf("step %d: %s not focused and closed before opening: focus=%q", step, id, h.Focused())
					}
					pressKeys(t, h, "enter")
					h.Advance(150 * time.Millisecond)
					if id == controls+"menu" {
						menu := presentedNode(h, id+"/menu")
						if menu == nil {
							t.Fatalf("step %d: menu did not open for direction change", step)
						}
						pressKeys(t, h, string(menu.ts.layoutDirection.logicalHorizontalKey(KeyRight)))
						if h.Find(id+"/menu/more/menu") == nil {
							t.Fatalf("step %d: submenu did not open for direction change", step)
						}
						submenuDirectionChanges++
					} else {
						optsNode := h.Find(id + "/options")
						if optsNode == nil || len(optsNode.Children) == 0 {
							t.Fatalf("step %d: select did not open for direction change", step)
						}
						if got := presentedNode(h, optsNode.Children[0].ID+"/caption") != nil; got != (selectContent != 0) {
							t.Fatalf("step %d: select custom content shown=%v, mode=%d", step, got, selectContent)
						}
						selectContentModes[selectContent].Add(1)
						selectDirectionChanges++
					}
					h.do(func() {
						direction := h.w.resolvedDirection()
						if direction == LayoutDirectionRightToLeft {
							direction = LayoutDirectionLeftToRight
						} else {
							direction = LayoutDirectionRightToLeft
						}
						h.Window().SetLayoutDirection(direction)
					})
					pressKeys(t, h, "escape")
					if id == controls+"menu" {
						pressKeys(t, h, "escape") // close the parent after the submenu
					}
					h.Advance(45 * time.Millisecond)
					must(t, h.Click(id))
					h.Advance(16 * time.Millisecond)
					pressKeys(t, h, "escape")
				case 3:
					must(t, h.Hover(controls+"tip"))
					h.Advance(time.Second)
					h.Advance(32 * time.Millisecond)
					must(t, h.Hover(controls+"switch"))
				case 4:
					h.do(func() { h.w.dismissFrom(h.w.presentedNode(controls + "switch")) })
					const combo = controls + "combo"
					h.Focus(combo)
					if h.Focused() == combo {
						pressKeys(t, h, "down")
						if presentedNode(h, combo+"/suggestions/0/caption") == nil {
							t.Fatalf("step %d: custom combo suggestion did not open", step)
						}
						pressKeys(t, h, "enter")
						if comboValue != options[0] || h.Find(combo+"/suggestions") != nil {
							t.Fatalf("step %d: accepted combo suggestion %q", step, comboValue)
						}
						suggestionPopups.Add(1)
					}
					h.Focus(controls + "switch")
					h.Focus(controls + "tabs")
				}
				controlFrames++
			}
			// Animated values, without a random draw.
			h.do(func() {
				cx := &Cx{w: h.w, view: responsive}
				switch step % 5 {
				case 0:
					level.AnimateTo(cx, float32(step%40), Timing{Duration: 90 * time.Millisecond})
				case 1:
					level.AnimateTo(cx, float32(step%44), Timing{Easing: Spring})
				case 2:
					level.Loop(cx, Timing{Duration: 120 * time.Millisecond}, 0, 40, 0)
				case 3:
					level.Keyframes(cx, Timing{Duration: 100 * time.Millisecond, Delay: 20 * time.Millisecond}, 0, 30, 10)
					gap.AnimateTo(cx, float32(step%7), Timing{Duration: 40 * time.Millisecond})
					h.w.invalidate(responsive)
				}
			})
			// Short animation frames after the first, as at a display
			// refresh: color transitions end before motion (D1065).
			for i := range 4 {
				d := 16 * time.Millisecond
				if i == 0 {
					d = time.Duration(10+rng.Intn(100)) * time.Millisecond
				}
				h.Advance(d)
				h.do(func() {
					if f := h.w.presented; f.repainted && len(f.motion) != 0 {
						motionRepaints++
					}
					if f := h.w.presented; f.repainted && f.paintAnimating {
						canvasRepaints++
					}
				})
			}
		case 19:
			options := ScrollOptions{Smooth: step%4 != 0, OnSettled: func(*Cx) { scrollSettled++ }}
			h.do(func() {
				cx := &Cx{w: h.w, view: root}
				cx.ScrollToIndex("root/list", rng.Intn(len(list.children)), options)
				scrollTargets++
				if step%3 == 0 {
					probeShown = !probeShown
					h.w.invalidate(root)
					if probeShown {
						probeSize = Size{Width: 300, Height: 300}
						if step%2 == 0 {
							probeSize.Height = 20
						}
						scrollProbe.ScrollTo(cx, 60, options)
						cx.ScrollIntoView("root/scroll-probe/target", options)
						directionReveals++
					}
				}
			})
			h.Advance(24 * time.Millisecond)
			if probeShown && step%2 == 1 {
				update(h, root, func() { probeDirection = LayoutDirection((int(probeDirection) + 1) % 3) })
			}
			if step%2 == 0 {
				h.do(func() { (&Cx{w: h.w, view: root}).ScrollTo("root/list", float32(step%100), options) })
			}
		case 20:
			// An embedded view moves to another parent, possibly into
			// or out of the list.
			from := parentOf[n]
			to := parent
			for p := to; p != nil && from != nil; p = parentOf[p] {
				if p == n {
					to = nil // Not into its own subtree.
					break
				}
			}
			if from == nil || to == nil || to == from || len(from.children) < 2 {
				break
			}
			h.do(func() {
				// Give the old and new scopes opposite directions so a
				// moved view has to revalidate its inherited inputs.
				from.style.LayoutDirection(LayoutDirectionLeftToRight)
				to.style.LayoutDirection(LayoutDirectionRightToLeft)
				from.children = slices.DeleteFunc(from.children, func(c *incrementalTestTree) bool { return c == n })
				to.children = slices.Insert(to.children, rng.Intn(len(to.children)+1), n)
				h.w.invalidate(from)
				h.w.invalidate(to)
			})
			moves++
		case 21:
			// Inherited text style: the views below see new input.
			update(h, n, func() {
				n.style.LayoutDirection(LayoutDirection(step % 3))
				switch rng.Intn(3) {
				case 0:
					n.style.FontSize(float32(11 + rng.Intn(10)))
				case 1:
					n.style.TextColor(RGB(uint32(rng.Intn(0x1000000))))
				default:
					n.style.FontWeight([]Weight{Regular, Bold}[rng.Intn(2)])
				}
				switch fontRNG.Intn(6) {
				case 0:
					n.style.FontFamily(FontFamily{})
				case 1:
					n.style.Mono()
				case 2:
					n.style.FontFamily(FontFamilies(FontSansSerif))
				case 3:
					n.style.Mono().FontFamily(FontFamilies(FontSerif, FontSansSerif))
				case 4:
					n.style.FontFamily(FontFamilies(FontSerif, FontSansSerif)).Mono()
				case 5:
					n.style.Mono().FontFamily(FontFamily{})
				}
				wraps := [3]OverflowWrap{OverflowWrapNormal, OverflowWrapAnywhere, OverflowWrapBreakWord}
				n.style.OverflowWrap(wraps[fontRNG.Intn(len(wraps))])
			})
		case 22:
			p := parents[rng.Intn(len(parents))]
			if p.kind == 0 {
				update(h, p, func() { p.deco = stringsForIncrementalTest[rng.Intn(len(stringsForIncrementalTest))] })
			}
		case 23:
			if anchored != nil {
				update(h, anchored, func() { anchored.anchored = false })
				break
			}
			if p := parents[rng.Intn(len(parents))]; p.kind == 0 {
				destr := btnRNG.Intn(2) == 0
				secDestr := btnRNG.Intn(2) == 0
				update(h, p, func() {
					p.anchored, p.passThrough, p.dialog = true, rng.Intn(2) == 0, step%3 == 0
					p.destructive, p.buttonSubtle = destr, secDestr
				})
				anchored = p
			}
		}
		// Independent of the random draws used for earlier features.
		switch step % 53 {
		case 9:
			h.do(func() {
				h.app.setScrollbarPreference(platform.ScrollbarAutoHide)
				if step%2 == 0 {
					h.app.SetReducedMotionOverride(true)
				}
			})
			scrollbarEvents++
		case 10:
			h.do(func() {
				if n := h.w.presented.byID.get("root/scroll-probe"); n != nil {
					g := h.w.presented.window(n)
					if track, ok := n.hScrollbar(g.visible()); ok {
						visible := g.rect(track).Intersect(g.clip)
						if !visible.Empty() {
							p := visible.Center()
							h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: p.X, Y: p.Y})
							h.w.scrollEvent(platform.ScrollEvent{X: p.X, Y: p.Y, DX: float32(2*step%77 - 38)})
							return
						}
					}
				}
				n := h.w.presented.byID.get("root/list")
				g := h.w.presented.window(n)
				if track, ok := n.scrollbar(g.visible()); ok {
					p := g.rect(track).Intersect(g.clip).Center()
					h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: p.X, Y: p.Y})
				}
			})
		case 11:
			h.do(func() { h.w.pointer(platform.PointerEvent{Phase: platform.PointerLeave}) })
			h.Advance(scrollbarIdle - time.Millisecond)
			h.Advance(time.Millisecond)
			h.Advance(73 * time.Millisecond)
		case 13:
			h.do(func() {
				h.app.setScrollbarPreference(platform.ScrollbarAlways)
				h.app.SetReducedMotionOverride(false)
			})
		case 12, 14:
			h.do(func() {
				if !probeShown {
					return
				}
				cx := &Cx{w: h.w, view: root}
				if step%53 == 12 {
					probeScrollbarX = ScrollbarVisibility((step / 53) % 3)
					probeScrollbarY = ScrollbarVisibility((step/53 + 1) % 3)
					h.w.invalidate(root)
					scrollProbe.FlashScrollbars(cx)
				} else {
					cx.FlashScrollbars("root/scroll-probe")
				}
			})
		case 15:
			h.do(func() {
				if (step/53)%2 == 0 {
					h.app.SetStrings(fuzzCustomStrings)
				} else {
					h.app.SetStrings(Strings{DismissToast: "Fuzz Dismiss", SearchPlaceholder: "Fuzz Filter"})
				}
			})
			stringsChanges++
		case 37:
			h.do(func() {
				if (step/53)%2 == 0 {
					h.app.SetStrings(DefaultStrings())
				} else {
					h.app.SetStrings(Strings{})
				}
			})
			stringsChanges++
		}
		// Exercise window states and active transitions without altering rng.
		if step%11 == 4 {
			switch geomRNG.Intn(6) {
			case 0:
				states := []WindowState{WindowStateNormal, WindowStateMaximized, WindowStateFullScreen, WindowStateMinimized}
				h.SetWindowState(states[geomRNG.Intn(len(states))])
			case 1:
				h.do(func() { h.Window().SetMaximized(geomRNG.Intn(2) == 0) })
			case 2:
				h.do(func() { h.Window().SetFullScreen(geomRNG.Intn(2) == 0) })
			case 3:
				h.do(func() { h.Window().ToggleMaximize() })
			case 4:
				h.do(func() { h.Window().Minimize() })
			case 5:
				h.do(func() { h.Window().Activate() })
			}
			windowStateMutated.Add(1)
		}
		if step%13 == 6 {
			h.SetWindowActive(geomRNG.Intn(2) == 0)
			windowActiveMutated.Add(1)
		}
		// Exercise section headers inside list without altering rng.
		switch step % 7 {
		case 0:
			if len(list.children) < 50 {
				update(h, list, func() {
					nextSectionID++
					key := fmt.Sprintf("sh%d", nextSectionID)
					at := sectionRNG.Intn(len(list.children) + 1)
					list.children = slices.Insert(list.children, at, &incrementalTestTree{
						kind:   1,
						key:    key,
						id:     key,
						text:   "Section " + key,
						header: true,
					})
					listHeaderInserts++
				})
			}
		case 1:
			if len(list.children) > 4 {
				var headers []int
				for i, c := range list.children {
					if c.header {
						headers = append(headers, i)
					}
				}
				if len(headers) > 0 {
					update(h, list, func() {
						idx := headers[sectionRNG.Intn(len(headers))]
						list.children = slices.Delete(list.children, idx, idx+1)
						listHeaderDeletes++
					})
				}
			}
		case 2:
			var candidates []*incrementalTestTree
			for _, c := range list.children {
				if c.kind != 0 && c.kind != 4 {
					candidates = append(candidates, c)
				}
			}
			if len(candidates) > 0 {
				c := candidates[sectionRNG.Intn(len(candidates))]
				update(h, list, func() {
					c.header = !c.header
					if c.header {
						list.selection.Remove(c.key)
					}
					listHeaderFlips++
				})
			}
		case 3:
			h.Focus("root/list")
			if h.Focused() == "root/list" {
				keys := [...]string{"down", "shift-down", "home", "end", "pagedown", "mod-a"}
				pressKeys(t, h, keys[sectionRNG.Intn(len(keys))])
			}
		}
		for _, c := range list.children {
			if c.header && list.selection.Has(c.key) {
				t.Fatalf("step %d: list selection contains header key %q", step, c.key)
			}
		}
		// Exercise the grid independently without consuming tree RNG draws.
		// The exact-frame oracle checks these changes beside kept views.
		switch op {
		case 5:
			update(h, grid, func() {
				if cellWidth == 24 {
					cellWidth = 40
				} else {
					cellWidth = 24
				}
			})
		case 9:
			update(h, grid, func() {
				gridSelection.Set(gridItems[step%len(gridItems)])
			})
		case 14:
			update(h, grid, func() { slices.Reverse(gridItems) })
		case 16:
			update(h, root, func() { toolsDirection = LayoutDirection((int(toolsDirection) + 1) % 3) })
		case 19:
			h.do(func() {
				(&Cx{w: h.w, view: grid}).ScrollToIndex("root/tools/tiles", step%len(gridItems), ScrollOptions{})
			})
		}
		if op == 16 {
			// A modal can hold focus elsewhere. Exercise the field in the
			// remaining frames while the surrounding views change and move.
			const id = "root/tools/query"
			h.Focus(id)
			if h.Focused() == id {
				h.Type("o")
				pressKeys(t, h, "down")
				if searchEdits%2 == 0 {
					pressKeys(t, h, "enter")
				} else {
					pressKeys(t, h, "escape")
				}
				pressKeys(t, h, "escape")
				if query != "" {
					t.Fatalf("step %d: clearing search left %q", step, query)
				}
				searchEdits++
			}
		}
		if discreteRNG.Intn(4) == 0 {
			burst := 2 + discreteRNG.Intn(3) // 2..4 discrete events on the same frame
			useTabs := discreteRNG.Intn(2) == 0
			h.do(func() {
				w := h.w
				if w.presented == nil || w.closed || w.isModalBlocked() {
					return
				}
				genBefore := w.presented.gen
				switchNode := w.presented.byID.get("root/control-motion/switch")
				tabsNode := w.presented.byID.get("root/control-motion/tabs")
				if useTabs && tabsNode != nil && !tabsNode.disabled && !tabsNode.hidden && !w.presented.blocked(tabsNode) {
					w.setFocus(tabsNode.id, true)
					w.produceFrame(true)
					genBefore = w.presented.gen
					for i := range burst {
						key := "right"
						if (i+step)%2 == 1 {
							key = "left"
						}
						w.key(platform.KeyEvent{Down: true, Key: key})
					}
				} else if switchNode != nil && !switchNode.disabled && !switchNode.hidden && !w.presented.blocked(switchNode) {
					p := Point{
						X: switchNode.bounds.X + switchNode.bounds.Width/2,
						Y: switchNode.bounds.Y + switchNode.bounds.Height/2,
					}
					for range burst {
						w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: p.X, Y: p.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
						w.pointer(platform.PointerEvent{Phase: platform.PointerUp, X: p.X, Y: p.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
					}
				}
				if w.presented.gen > genBefore {
					discreteBursts++
				}
			})
		}
		// Even a no-op input must compare a frame on every mutation step.
		h.do(func() { h.w.markDirty() })
		if errs := h.Errors(); len(errs) != 0 {
			t.Fatalf("step %d operation %d: %v", step, op, errs)
		}
		var slotErr error
		h.do(func() {
			if len(h.w.presented.motion) != 0 {
				motionFrames++
			}
			if slotErr = checkSlots(h.w); slotErr == nil {
				slotErr = checkHitIndex(h.w.presented, rand.New(rand.NewSource(seed*1000+int64(step))))
			}
		})
		if slotErr != nil {
			t.Fatalf("step %d operation %d: %v", step, op, slotErr)
		}
		if op == 23 && anchored != nil && anchored.anchored && hasLabel(h.Tree(), "pop "+anchored.key) {
			layersShown++
			if anchored.dialog {
				dialogsShown.Add(1)
			}
		}
	}
	if searchEdits == 0 {
		t.Fatal("search field never received input")
	}
	if !compactSeen || !wideSeen {
		t.Fatalf("window-size view saw compact=%v wide=%v", compactSeen, wideSeen)
	}
	if !wheelSeen {
		t.Fatal("the root OnWheel handler never consumed an event")
	}
	if repeatedScroll || scrollTargets == 0 || scrollReports == 0 || scrollSettled == 0 {
		t.Fatalf("scroll: %d targets, %d reports, %d settled, duplicate report=%v", scrollTargets, scrollReports, scrollSettled, repeatedScroll)
	}
	t.Logf("scroll: %d targets, %d reports, %d settled", scrollTargets, scrollReports, scrollSettled)
	if panesKept == 0 {
		t.Fatal("no root/pane offset change kept its build")
	}
	if panesGrouped == 0 {
		t.Fatal("no root/pane offset change kept its children's placement as a group")
	}
	t.Logf("%d root/pane offset changes kept its build, %d its children's placement", panesKept, panesGrouped)
	if directionReveals == 0 {
		t.Fatal("no reveal combined with a scroll-container direction change")
	}
	t.Logf("%d scrollbar preference and deadline sequences, %d reveals with a direction change", scrollbarEvents, directionReveals)
	if steps >= 16 && stringsChanges == 0 {
		t.Fatal("no SetStrings change executed")
	}
	if steps >= 16 && discreteBursts == 0 {
		t.Fatal("no same-frame discrete burst executed")
	}
	t.Logf("%d SetStrings switches, %d discrete bursts verified", stringsChanges, discreteBursts)
	if controlFrames >= 5 && submenuDirectionChanges > 0 && selectDirectionChanges > 0 {
		t.Logf("%d control motion mutations, %d open submenus and %d open selects changed direction",
			controlFrames, submenuDirectionChanges, selectDirectionChanges)
	} else {
		t.Fatalf("only %d control motion mutations", controlFrames)
	}
	if tabMenus == 0 {
		t.Fatal("no tab context menu opened")
	}
	t.Logf("%d tab context menus opened and %d empty requests handled", tabMenus, emptyTabMenus)
	if sizeCalls < 2 || treeSized == 0 {
		t.Fatalf("OnSizeChange called %d times at the root, %d in the tree", sizeCalls, treeSized)
	}
	// The reuse paths must stay reachable: a tree that disables reuse
	// (as layers do for enclosing builds) would still pass.
	var kept, paths, memos int
	var lastReceiptGen uint64
	if threaded {
		waitForCond(t, "threaded render receipt", 2*time.Second, func() bool {
			h.do(func() {
				exec.drainReceipts()
				lastReceiptGen = h.w.lastReceiptGen
			})
			return lastReceiptGen > 0
		})
	}
	var restyled, keptReaders int
	h.do(func() {
		kept, paths, memos, lastReceiptGen = h.w.keptViews, h.w.pathViews, h.w.reusedElems, h.w.lastReceiptGen
		restyled, keptReaders = h.w.restyledReaders, h.w.keptReaders
	})
	styleReaders[0].Add(int64(restyled))
	styleReaders[1].Add(int64(keptReaders))
	t.Logf("state style readers: %d resolved again, %d kept through repaints", restyled, keptReaders)
	t.Logf("%d moves, %d layers shown, %d kept views, %d path rebuilds, %d element memos, %d motion frames, %d repainted, %d Canvas repaints, receiptGen=%d",
		moves, layersShown, kept, paths, memos, motionFrames, motionRepaints, canvasRepaints, lastReceiptGen)
	if moves == 0 || layersShown == 0 || kept == 0 || paths == 0 || memos == 0 || motionFrames == 0 ||
		listHeaderInserts == 0 || listHeaderDeletes == 0 || listHeaderFlips == 0 {
		t.Fatalf("%d moves, %d layers shown, %d kept views, %d path rebuilds, %d element memos, %d motion frames, %d repainted, %d Canvas repaints, list headers (%d/%d/%d)",
			moves, layersShown, kept, paths, memos, motionFrames, motionRepaints, canvasRepaints,
			listHeaderInserts, listHeaderDeletes, listHeaderFlips)
	}
	if threaded {
		if lastReceiptGen == 0 {
			t.Fatal("threaded executor never delivered a render receipt")
		}
		if threadedStats != nil {
			threadedStats.seedsRan.Add(1)
			threadedStats.motionRepaints.Add(int64(motionRepaints))
			threadedStats.canvasRepaints.Add(int64(canvasRepaints))
		}
	} else if motionRepaints == 0 || canvasRepaints == 0 {
		t.Fatalf("inline executor missed repaint paths: %d motion frames, %d repainted, %d Canvas repaints",
			motionFrames, motionRepaints, canvasRepaints)
	}
}

func testIncrementalListSectionHeaders(t *testing.T, seed int64, steps int) {
	rng := rand.New(rand.NewSource(seed))
	type rowSpec struct {
		key    string
		label  string
		header bool
		tall   bool
	}
	nextKey := 0
	makeRow := func(header bool) rowSpec {
		nextKey++
		prefixes := []string{"Alpha", "Beta", "Group", "Echo", "Top", "Tail"}
		return rowSpec{
			key:    fmt.Sprintf("k%d", nextKey),
			label:  fmt.Sprintf("%s %d", prefixes[rng.Intn(len(prefixes))], nextKey),
			header: header,
			tall:   rng.Intn(2) == 0,
		}
	}
	var rows []rowSpec
	for i := range 24 {
		rows = append(rows, makeRow(i%5 == 0))
	}
	variable := seed%2 == 1
	multi := false
	reverse := false
	selected := -1
	var sel Selection
	siblingTick := 0

	sibling := newView(func(*Cx) Element {
		return Button("sibling", fmt.Sprintf("Sibling %d", siblingTick)).OnClick(func(*Cx) { siblingTick++ })
	})
	siblingBox := newView(func(*Cx) Element {
		return Div().ID("sibbox").Child(Embed(sibling))
	})
	listOwner := newView(func(*Cx) Element {
		l := List("list", Slice(rows, func(r rowSpec) string { return r.key }), func(cx *Cx, r rowSpec, i int) Element {
			if r.header {
				h := SectionHeader(r.label)
				if variable && r.tall {
					h.Height(24)
				}
				return h
			}
			d := Div().Child(Text(r.label))
			if variable && r.tall {
				d.Height(46)
			}
			return d
		}).SectionHeaders(func(i int) bool { return rows[i].header }).
			Typeahead(func(r rowSpec) string { return r.label }).
			Height(180)
		if variable {
			l.EstimatedRowHeight(32)
		} else {
			l.RowHeight(28)
		}
		if reverse {
			l.ColumnReverse()
		}
		if multi {
			l.Selection(&sel)
		} else {
			l.Selected(selected).OnSelect(func(_ *Cx, i int) { selected = i })
		}
		return Div().ID("owner").Column().Child(l)
	})
	root := newView(func(*Cx) Element {
		return Div().ID("root").Column().Gap(6).Child(Embed(siblingBox), Embed(listOwner))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 300, ManualClock: true, verifyIncremental: true})
	defer h.Close()

	var inserts, deletes, flips, multiMoves, singleMoves, typeaheads, varToggles, headerClicks, rowClicks, keptSeen, pathSeen int
	for step := range steps {
		var keptBefore, pathBefore int
		h.do(func() {
			keptBefore = h.w.keptViews
			pathBefore = h.w.pathViews
		})
		switch rng.Intn(11) {
		case 0: // Insert a header or ordinary row (including empty groups).
			if len(rows) < 60 {
				update(h, listOwner, func() {
					at := rng.Intn(len(rows) + 1)
					hdr := rng.Intn(2) == 0
					rows = slices.Insert(rows, at, makeRow(hdr))
					if selected >= at {
						selected++
					}
					if hdr {
						inserts++
					}
				})
			}
		case 1: // Delete a row (preferring headers occasionally).
			if len(rows) > 3 {
				update(h, listOwner, func() {
					at := rng.Intn(len(rows))
					wasHdr := rows[at].header
					rows = slices.Delete(rows, at, at+1)
					if selected == at {
						selected = -1
					} else if selected > at {
						selected--
					}
					if wasHdr {
						deletes++
					}
				})
			}
		case 2: // Flip an ordinary row to a header or back (tests rowHeights.remap and selection invariance).
			if len(rows) > 0 {
				at := rng.Intn(len(rows))
				update(h, listOwner, func() {
					rows[at].header = !rows[at].header
					if rows[at].header {
						if selected == at {
							selected = -1
						}
						sel.Remove(rows[at].key)
					}
					flips++
				})
			}
		case 3: // Toggle variable row height vs uniform height, or ColumnReverse.
			update(h, listOwner, func() {
				if rng.Intn(2) == 0 {
					variable = !variable
					varToggles++
				} else {
					reverse = !reverse
				}
			})
		case 4: // Toggle multi-selection vs single-selection.
			update(h, listOwner, func() {
				multi = !multi
				if !multi && selected >= 0 && selected < len(rows) && rows[selected].header {
					selected = -1
				}
			})
		case 5: // Keyboard navigation across headers (single and multi).
			h.Focus("root/owner/list")
			keys := [...]string{"down", "up", "home", "end", "pageup", "pagedown", "shift-down", "shift-up", "space", "mod-a"}
			pressKeys(t, h, keys[rng.Intn(len(keys))])
			if multi {
				multiMoves++
			} else {
				singleMoves++
			}
		case 6: // Typeahead jump (including letters starting header titles).
			h.Focus("root/owner/list")
			if rng.Intn(2) == 0 {
				h.Advance(2 * time.Second)
			}
			letters := [...]string{"a", "b", "e", "g", "t"}
			pressKeys(t, h, letters[rng.Intn(len(letters))])
			typeaheads++
		case 7: // Click a visible header (must not change selection) or ordinary row.
			var target string
			var wasHeader bool
			h.do(func() {
				if listNode := h.w.presented.byID.get("root/owner/list"); listNode != nil && len(listNode.children) > 0 {
					kids := listNode.children[0].children
					if len(kids) > 0 {
						c := kids[rng.Intn(len(kids))]
						vis := c.bounds.Intersect(c.clip)
						p := c.bounds.Center()
						if !c.hidden && !vis.Empty() && vis.Contains(p) && h.w.presented.contains(c, h.w.presented.hitTest(p)) {
							target = c.id
							wasHeader = c.role == RoleHeading
						}
					}
				}
			})
			if target != "" {
				prevSelected := selected
				prevKeys := sel.Keys()
				must(t, h.Click(target))
				if wasHeader {
					headerClicks++
					if selected != prevSelected || !slices.Equal(sel.Keys(), prevKeys) {
						t.Fatalf("seed %d step %d: clicking header %q changed selection (%d -> %d, %v -> %v)",
							seed, step, target, prevSelected, selected, prevKeys, sel.Keys())
					}
				} else {
					rowClicks++
				}
			}
		case 8: // Scroll the list.
			h.do(func() {
				(&Cx{w: h.w, view: listOwner}).ScrollTo("root/owner/list", float32(rng.Intn(500))-100, ScrollOptions{})
			})
		case 9: // Unrelated sibling update -> rebuildPath + kept listOwner view reuse.
			update(h, sibling, func() { siblingTick++ })
			h.do(func() {
				if h.w.pathViews > pathBefore {
					pathSeen++
				}
			})
		case 10: // Full dirty rebuild -> keepView reuse at root.
			h.do(func() {
				h.w.markDirty()
				h.w.produceFrame(true)
				if h.w.keptViews > keptBefore {
					keptSeen++
				}
			})
		}

		// Invariants on every step.
		if !multi && selected >= 0 && (selected >= len(rows) || rows[selected].header) {
			t.Fatalf("seed %d step %d: single selection landed on header or OOB (%d/%d)", seed, step, selected, len(rows))
		}
		ordinaryCount := 0
		headerKeys := make(map[string]bool)
		for _, r := range rows {
			if r.header {
				headerKeys[r.key] = true
			} else {
				ordinaryCount++
			}
		}
		for _, k := range sel.Keys() {
			if headerKeys[k] {
				t.Fatalf("seed %d step %d: multi-selection contains header key %q", seed, step, k)
			}
		}
		listNode := h.Find("root/owner/list")
		if listNode == nil || listNode.Count == nil || *listNode.Count != ordinaryCount {
			t.Fatalf("seed %d step %d: semantic list Count=%v, want %d", seed, step, listNode, ordinaryCount)
		}
		for _, c := range listNode.Children {
			isHdr := strings.HasSuffix(c.Role, "heading")
			if isHdr {
				if c.Index != nil || c.Selected {
					t.Fatalf("seed %d step %d: header child has index/selected: %+v", seed, step, c)
				}
			} else if c.Role != string(RoleRow) || c.Index == nil || *c.Index < 0 || *c.Index >= ordinaryCount {
				t.Fatalf("seed %d step %d: invalid ordinary child semantics: %+v", seed, step, c)
			}
		}
		var slotErr error
		h.do(func() { slotErr = checkSlots(h.w) })
		if slotErr != nil {
			t.Fatalf("seed %d step %d: %v", seed, step, slotErr)
		}
		for _, err := range h.Errors() {
			if strings.Contains(err.Error(), "incremental verification") || strings.Contains(err.Error(), "internal:") {
				t.Fatalf("seed %d step %d: verification failed: %v", seed, step, err)
			}
		}
	}
	if inserts == 0 || deletes == 0 || flips == 0 || multiMoves == 0 || singleMoves == 0 ||
		typeaheads == 0 || varToggles == 0 || headerClicks == 0 || rowClicks == 0 || keptSeen == 0 || pathSeen == 0 {
		t.Fatalf("seed %d incomplete coverage: inserts=%d deletes=%d flips=%d multi=%d single=%d typeahead=%d var=%d headerClick=%d rowClick=%d kept=%d path=%d",
			seed, inserts, deletes, flips, multiMoves, singleMoves, typeaheads, varToggles, headerClicks, rowClicks, keptSeen, pathSeen)
	}
}

var testFuzzInfoBarAction = NewAction("test.fuzz.infobar", Interact)

func testIncrementalInfoBar(t *testing.T, steps int) {
	rng := rand.New(rand.NewSource(2026112802))
	shown := true
	severity := InfoBarInformational
	hasTitle := true
	msgIdx := 0
	closable := true
	btnMode := 1 // 0 none, 1 closure, 2 action
	hasContent := true
	siblingTick := 0
	rootTick := 0
	closes, actions := 0, 0

	sibling := newView(func(*Cx) Element {
		return Button("sibling", fmt.Sprintf("Sibling %d", siblingTick))
	})
	barOwner := newView(func(*Cx) Element {
		col := Div().ID("owner").Column().Gap(6)
		if !shown {
			return col.Child(Text("Dismissed").ID("empty"))
		}
		bar := InfoBar("bar", severity).Message(fmt.Sprintf("Notice message %d", msgIdx))
		if hasTitle {
			bar.Title(fmt.Sprintf("Title %d", msgIdx))
		}
		if hasContent {
			bar.Content(Text(fmt.Sprintf("v%d", msgIdx)).ID("extra"))
		}
		switch btnMode {
		case 1:
			bar.Button("Retry", func(*Cx) { actions++ })
		case 2:
			bar.ButtonAction("Retry", testFuzzInfoBarAction)
		}
		if closable {
			bar.OnClose(func(*Cx) { closes++; shown = false })
		}
		return col.Child(bar)
	})
	root := newView(func(*Cx) Element {
		return Div().ID("root").Column().Gap(8).Padding(8).
			On(testFuzzInfoBarAction.Handle(func(*Cx) error { actions++; return nil })).
			Child(Embed(barOwner), Embed(sibling), Text(fmt.Sprintf("Root %d", rootTick)).ID("root-tick"))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 520, Height: 260, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	motionFrames, ghostFrames := 0, 0
	for step := range steps {
		switch rng.Intn(9) {
		case 0:
			// Toggle visibility to exercise Enter(Fade) and Exit(Fade) ghosts.
			update(h, barOwner, func() { shown = !shown })
		case 1:
			// Switch severity across all four levels.
			update(h, barOwner, func() { severity = InfoBarSeverity(rng.Intn(4)) })
		case 2:
			// Toggle title presence and change message text.
			update(h, barOwner, func() {
				hasTitle = !hasTitle
				msgIdx++
			})
		case 3:
			// Toggle close button presence.
			update(h, barOwner, func() { closable = !closable })
		case 4:
			// Cycle button mode (none / closure / ActionCall) and optional Content.
			update(h, barOwner, func() {
				btnMode = rng.Intn(3)
				hasContent = rng.Intn(2) == 0
			})
		case 5:
			// Update only sibling so barOwner is reused.
			update(h, sibling, func() { siblingTick++ })
		case 6:
			// Update root so barOwner is kept via keepView.
			update(h, root, func() { rootTick++ })
		case 7:
			// Toggle layout direction between LTR and RTL.
			h.do(func() {
				if h.w.resolvedDirection() == LayoutDirectionRightToLeft {
					h.Window().SetLayoutDirection(LayoutDirectionLeftToRight)
				} else {
					h.Window().SetLayoutDirection(LayoutDirectionRightToLeft)
				}
			})
		case 8:
			// Click close or action button when present.
			if h.Find("root/owner/bar/close") != nil && rng.Intn(2) == 0 {
				must(t, h.Click("root/owner/bar/close"))
			} else if h.Find("root/owner/bar/action") != nil {
				must(t, h.Click("root/owner/bar/action"))
			}
		}
		h.Advance(30 * time.Millisecond)
		h.do(func() {
			if len(h.w.presented.motion) > 0 {
				motionFrames++
			}
			if len(h.w.presented.exitGhosts()) > 0 {
				ghostFrames++
			}
			if err := checkSlots(h.w); err != nil {
				t.Fatalf("step %d: %v", step, err)
			}
		})
		noErrors(t, h)
	}
	h.do(func() {
		if h.w.keptViews == 0 {
			t.Error("views were never reused during info-bar random changes")
		}
	})
	if motionFrames == 0 || ghostFrames == 0 || closes == 0 || actions == 0 {
		t.Fatalf("coverage gap: motion=%d ghosts=%d closes=%d actions=%d", motionFrames, ghostFrames, closes, actions)
	}
}

func testIncrementalMenuKinds(t *testing.T, steps int) {
	rng := rand.New(rand.NewSource(20261128))
	wrap := false
	selected := 0
	opts := []int{0, 1, 2}
	nextVal := 3
	dup := false
	groupDisabled := false
	siblingTick := 0

	sibling := newView(func(*Cx) Element {
		return Button("sibling", fmt.Sprintf("Sibling %d", siblingTick))
	})
	buildNamedGroup := func(id string) MenuItem {
		g := MenuRadioGroup(id, selected)
		for i, v := range opts {
			g.Item(v, MenuItem{ID: fmt.Sprintf("o%d", i), Title: fmt.Sprintf("Choice %d", v)})
		}
		if dup && len(opts) > 0 {
			g.Item(opts[0], MenuItem{ID: "dup", Title: "Duplicate"})
		}
		item := g.OnSelect(func(_ *Cx, v int) { selected = v })
		item.Disabled = groupDisabled
		return item
	}
	buildGroup := func() MenuItem { return buildNamedGroup("choices") }
	buildDeepSub := func() MenuItem {
		s := MenuSubmenu("Deep",
			MenuItem{ID: "deepLeaf", Title: "Delete", Icon: IconTrash, Destructive: true, OnSelect: func(*Cx) { wrap = !wrap }},
			buildNamedGroup("deepChoices"),
		)
		s.ID = "deep"
		return s
	}
	menuOwner := newView(func(*Cx) Element {
		return Div().ID("owner").Column().Gap(6).Child(
			Button("btn", "Menu").Menu(
				MenuCheckboxItem(wrap, MenuItem{ID: "wrap", Title: "Wrap", OnSelect: func(*Cx) { wrap = !wrap }}),
				MenuSeparator,
				buildGroup(),
				MenuItem{ID: "sub", Title: "Sub", Icon: IconSettings, Items: []MenuItem{
					MenuSection("Sub Options"),
					MenuCheckboxItem(!wrap, MenuItem{ID: "subwrap", Title: "Sub Wrap", Subtitle: "Toggle wrap", OnSelect: func(*Cx) { wrap = !wrap }}),
					buildGroup(),
					buildDeepSub(),
				}},
			),
			Div().ID("ctx").Width(120).Height(32).ContextMenu(func(*Cx) []MenuItem {
				return []MenuItem{
					MenuCheckboxItem(wrap, MenuItem{ID: "cwrap", Title: "Wrap", OnSelect: func(*Cx) { wrap = !wrap }}),
					buildGroup(),
				}
			}),
		)
	})
	root := newView(func(*Cx) Element {
		return Div().ID("root").Column().Gap(8).Child(Embed(menuOwner), Embed(sibling))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 480, Height: 360, ManualClock: true, verifyIncremental: true})
	defer h.Close()

	checkedCount := func(menuID, groupID string) (int, bool) {
		grp := h.Find(menuID + "/" + groupID)
		if grp == nil {
			return 0, false
		}
		n := 0
		for _, c := range grp.Children {
			if c.Checked != nil && *c.Checked {
				n++
			}
		}
		return n, true
	}

	errCount := 0
	seenDupErrs := 0
	for step := range steps {
		menuOpen := h.Find("root/owner/btn/menu") != nil || h.Find("root/owner/ctx/menu") != nil
		switch rng.Intn(11) {
		case 0:
			// Change selected (including unmatched values).
			update(h, menuOwner, func() {
				if len(opts) > 0 && rng.Intn(3) != 0 {
					selected = opts[rng.Intn(len(opts))]
				} else {
					selected = -1
				}
			})
		case 1:
			// Insert or delete an option inside the radio group (including empty group).
			update(h, menuOwner, func() {
				switch {
				case len(opts) == 0 || len(opts) < 4 && rng.Intn(2) == 0:
					opts = append(opts, nextVal)
					nextVal++
				default:
					idx := rng.Intn(len(opts))
					opts = slices.Delete(opts, idx, idx+1)
				}
			})
		case 2:
			// Toggle duplicate value presence.
			update(h, menuOwner, func() { dup = !dup })
		case 3:
			// Toggle checkbox item state.
			update(h, menuOwner, func() { wrap = !wrap })
		case 4:
			// Toggle group Disabled.
			update(h, menuOwner, func() { groupDisabled = !groupDisabled })
		case 5:
			// Open or close button menu.
			h.do(func() { h.w.dismissFrom(h.w.presentedNode("root/sibling")) })
			if !menuOpen {
				must(t, h.Click("root/owner/btn"))
			}
		case 6:
			// Open context menu when nothing covers it.
			h.do(func() { h.w.dismissFrom(h.w.presentedNode("root/sibling")) })
			must(t, h.RightClick("root/owner/ctx"))
		case 7:
			// Drive open menu via keyboard (including submenu navigation and activation).
			keys := [...]string{"down", "up", "home", "end", "right", "left", "enter", "space", "escape"}
			pressKeys(t, h, keys[rng.Intn(len(keys))])
		case 8:
			// Update only the sibling view so menuOwner is reused across frames.
			update(h, sibling, func() { siblingTick++ })
		case 9:
			// Toggle layout direction while menus may be open.
			h.do(func() {
				if h.w.resolvedDirection() == LayoutDirectionRightToLeft {
					h.Window().SetLayoutDirection(LayoutDirectionLeftToRight)
				} else {
					h.Window().SetLayoutDirection(LayoutDirectionRightToLeft)
				}
			})
		case 10:
			// Click an option directly if the button menu is open.
			if h.Find("root/owner/btn/menu/choices/o0") != nil {
				must(t, h.Click("root/owner/btn/menu/choices/o0"))
			} else if h.Find("root/owner/btn/menu/wrap") != nil {
				must(t, h.Click("root/owner/btn/menu/wrap"))
			}
		}

		// Mutual exclusion invariant: at most one option in a group is checked, even with duplicates.
		for _, target := range []struct{ menuID, groupID string }{
			{"root/owner/btn/menu", "choices"},
			{"root/owner/btn/menu/sub/menu", "choices"},
			{"root/owner/btn/menu/sub/menu/deep/menu", "deepChoices"},
			{"root/owner/ctx/menu", "choices"},
		} {
			if h.Find(target.menuID) == nil {
				continue
			}
			c, ok := checkedCount(target.menuID, target.groupID)
			if len(opts) > 0 && !ok {
				t.Fatalf("step %d: open menu %s missing expected radio group %q", step, target.menuID, target.groupID)
			}
			if c > 1 {
				t.Fatalf("step %d: %s/%s has %d checked radio options", step, target.menuID, target.groupID, c)
			}
		}
		errs := h.Errors()
		newErrs := errs[errCount:]
		errCount = len(errs)
		if !dup {
			if len(newErrs) > 0 {
				t.Fatalf("step %d: unexpected error without duplicates: %v", step, newErrs)
			}
		} else {
			for _, err := range newErrs {
				if !strings.Contains(err.Error(), "duplicate value") {
					t.Fatalf("step %d: unexpected non-duplicate error: %v", step, err)
				}
				seenDupErrs++
			}
		}
		var err error
		h.do(func() { err = checkSlots(h.w) })
		if err != nil {
			t.Fatalf("step %d: %v", step, err)
		}
	}
	if seenDupErrs == 0 {
		t.Fatal("duplicate value errors were never observed")
	}
	h.do(func() {
		if h.w.keptViews == 0 {
			t.Error("views were never reused during menu kind random changes")
		}
	})
}

// testIncrementalMultiLineScroll scrolls a multi-line field by wheel,
// scroll bar, page keys and dragged selections while its text changes,
// checking each frame against a full rebuild. Its fixed viewport keeps the
// field reachable, unlike the main fixture's random tree.
func testIncrementalMultiLineScroll(t *testing.T, seed int64, steps int) {
	const id = "area"
	rng := rand.New(rand.NewSource(seed))
	value := strings.Repeat("text row\n", 30)
	onChange := func(_ *Cx, v string) { value = v }
	root := newView(func(*Cx) Element {
		if seed%2 == 0 {
			return Div().Column().Child(
				Editor(id, value).OnChange(onChange).Width(155).Height(76).ScrollbarVisibilityY(ScrollbarVisibilityVisible),
				Button("other", "Other"))
		}
		return Div().Column().Child(
			TextArea(id, value).OnChange(onChange).Width(155).Height(76).ScrollbarVisibilityY(ScrollbarVisibilityVisible),
			Button("other", "Other"))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 240, Height: 180, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	var ran [6]int
	dragScrolls := 0
	for step := range steps {
		operation := rng.Intn(len(ran))
		switch operation {
		case 0:
			delta := float32(8 + rng.Intn(55))
			if rng.Intn(2) == 0 {
				delta = -delta
			}
			must(t, h.Scroll(id, delta))
		case 1:
			var thumb Point
			h.do(func() { thumb = h.w.presented.windowThumb(h.w.presented.byID.get(id)).Center() })
			delta := float32(3 + rng.Intn(15))
			if rng.Intn(2) == 0 {
				delta = -delta
			}
			h.Drag(thumb.X, thumb.Y, thumb.X, thumb.Y+delta)
		case 2:
			h.Focus("other")
			update(h, root, func() { value = strings.Repeat("wrapped text row שלום\n", 8+rng.Intn(24)) })
		case 3:
			h.Focus(id)
			h.Type("x")
		case 4:
			h.Focus(id)
			key := []string{"pageup", "pagedown", "shift-pagedown", "alt-pageup", "home", "end"}[rng.Intn(6)]
			must(t, h.Press(key))
			h.Advance(time.Duration(rng.Intn(400)) * time.Millisecond)
		case 5:
			box := paddingOf(h, id)
			x := box.X + 4 + float32(rng.Intn(int(box.Width-8)))
			to := box.Y - float32(1+rng.Intn(60))
			if rng.Intn(2) == 0 {
				to = box.Y + box.Height + float32(rng.Intn(60))
			}
			h.PressAt(x, box.Y+box.Height/2)
			from := placedScroll(h, id)
			h.MoveAt(x, to)
			for range 1 + rng.Intn(3) {
				h.Advance(time.Duration(10+rng.Intn(60)) * time.Millisecond)
			}
			if placedScroll(h, id) != from {
				dragScrolls++
			}
			h.ReleaseAt(x, to)
		}
		if errs := h.Errors(); len(errs) != 0 {
			t.Fatalf("seed %d step %d operation %d: %v", seed, step, operation, errs)
		}
		ran[operation]++
	}
	for operation, count := range ran {
		if count == 0 {
			t.Fatalf("seed %d did not exercise operation %d", seed, operation)
		}
	}
	if dragScrolls == 0 {
		t.Fatalf("seed %d: no dragged selection scrolled the field", seed)
	}
	t.Logf("%d wheel steps, %d thumb drags, %d external changes, %d edits, %d page keys, %d drag selections (%d scrolled)",
		ran[0], ran[1], ran[2], ran[3], ran[4], ran[5], dragScrolls)
}

// A separate fixture keeps viewport changes and random modal layers from
// covering the text being selected.
func testIncrementalSelectableText(t *testing.T, steps int) {
	rng := rand.New(rand.NewSource(46))
	clicks := 0
	items := func(*Cx) []MenuItem { return []MenuItem{{Title: "Inspect"}} }
	sibling := newView(func(*Cx) Element { return Button("other", "Other") })
	root := newView(func(*Cx) Element {
		return Div().Column().AlignItems(Start).Child(
			Text("First value").ID("selection-a").Selectable().
				HoverStyle(func(s *Style) { s.Underline(UnderlineDashed) }).
				OnClick(func(*Cx, TextClickEvent) { clicks++ }),
			Text("Second value").ID("selection-b").Selectable(),
			Div().Row().Gap(12).Child(
				Text("Menu A").ID("menu-a").Selectable().Menu(items),
				Text("Menu B").ID("menu-b").Selectable().Menu(items),
			),
			Embed(sibling),
		)
	})
	h := NewHeadless(root, HeadlessOptions{ManualClock: true, verifyIncremental: true})
	defer h.Close()
	for step := range steps {
		switch rng.Intn(7) {
		case 0:
			must(t, h.Click("selection-a"))
			pressKeys(t, h, "mod-a")
		case 1:
			must(t, h.Click("selection-b"))
			pressKeys(t, h, "mod-a")
		case 2:
			h.Focus("other")
		case 3:
			h.Focus("selection-a")
		case 4:
			h.do(func() { (*platformHandler)(h.w).FocusChanged(!h.w.winActive.value) })
		case 5:
			update(h, root, func() {})
		case 6:
			before := clicks
			must(t, h.Click("selection-a"))
			h.Advance(platform.DefaultDoubleClickInterval)
			if clicks != before+1 {
				t.Fatalf("confirming one click changed callback count from %d to %d", before, clicks)
			}
		}
		if step%47 == 0 {
			first, second := "menu-a", "menu-b"
			if step%2 != 0 {
				first, second = second, first
			}
			h.Focus(first)
			pressKeys(t, h, "enter")
			if h.Find(first+"/menu") == nil {
				t.Fatalf("step %d: the first text menu did not open", step)
			}
			must(t, h.Click(second))
			h.Advance(platform.DefaultDoubleClickInterval)
			if h.Find(first+"/menu") != nil || h.Find(second+"/menu") == nil {
				t.Fatalf("step %d: one click did not switch text menus", step)
			}
			must(t, h.Click(second))
			h.Advance(platform.DefaultDoubleClickInterval)
			if h.Find(second+"/menu") != nil {
				t.Fatalf("step %d: clicking the trigger did not close the text menu", step)
			}
		}
		noErrors(t, h)
	}
	h.do(func() {
		if h.w.keptViews == 0 {
			t.Error("the sibling view was never kept")
		}
	})
}

var stringsForIncrementalTest = []string{"", "short", "a much longer wrapped label with words", "中文文字", "first\nsecond"}

// This sequence deliberately keeps pure state changes separate from ordinary
// invalidations. The general random-tree test requests a full frame after each
// operation, which would otherwise hide repaint-to-rebuild cache mistakes.
func TestIncrementalColorRepaintRandom(t *testing.T) {
	rng := rand.New(rand.NewSource(20261112))
	label, private := "label 0", false
	var bound Value[string]
	bound.Set("field 0")
	fontSize := float32(14)
	baseColor, explicitColor, spanColor := RGB(0x223344), RGB(0x773355), RGB(0x338866)
	swatchColor := RGB(0x446688)
	// Reuse immutable pixel buffers. Update changes the ImageData version,
	// never a pixel buffer retained in an older frame's display list.
	var pixels [2][2]*image.RGBA
	for size, width := range []int{4, 8} {
		for variant := range 2 {
			pixels[size][variant] = image.NewRGBA(image.Rect(0, 0, width, 4))
			for y := range 4 {
				for x := range width {
					pixels[size][variant].SetRGBA(x, y, color.RGBA{R: uint8(80 + variant*100), G: uint8(30 + size*80), B: 90, A: 255})
				}
			}
		}
	}
	imageSize, imageVariant := 0, 0
	picture := NewImage(pixels[imageSize][imageVariant])
	rows := make([]View, 8)
	for i := range rows {
		rows[i] = newView(func(cx *Cx) Element {
			return Button(fmt.Sprint("b", i), fmt.Sprint("Button ", i))
		})
	}
	text := newView(func(cx *Cx) Element { return Text(label).ID("label") })
	colors := newView(func(cx *Cx) Element {
		return Div().ID("colors").Column().Padding(4).TextColor(baseColor).Transition(120*time.Millisecond).
			HoverStyle(func(s *Style) { s.TextColor(RGB(0xcc4422)) }).Child(
			Text("inherited color").ID("inherited"),
			Text("explicit child color").ID("explicit").TextColor(explicitColor),
			Rich(Span("inherited "), Span("explicit span").TextColor(spanColor), Span(" bold").Bold()).ID("rich"))
	})
	root := newView(func(cx *Cx) Element {
		d := Div().ID("root").Column().FontSize(fontSize).Child(Embed(text),
			Div().ID("live").Row().AlignItems(Start).Gap(8).Child(TextField("field", "").Bind(&bound).Width(180), Image(picture).ID("image").Width(24)),
			Embed(colors),
			// An element memo: its nodes repaint without their element (D119).
			Div().ID("swatch").Height(12).Background(swatchColor).Transition(120*time.Millisecond).Delay(30*time.Millisecond))
		if private {
			d.Private()
		}
		for _, row := range rows {
			d.Child(Embed(row))
		}
		return d
	})
	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 600, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	var retained []repaintFrameSnapshot
	var liveHeap []uint64
	h.do(func() { retained = append(retained, snapshotRepaintFrame(h.w.presented)) })
	current, overColors := -1, false
	hoverButton := func() {
		h.do(func() {
			current = rng.Intn(len(rows))
			// Layout changes can move a different row under the stationary
			// pointer. Choose against the actual chain, not the last target.
			if slices.Contains(h.w.interact.hover.chain, fmt.Sprint("root/b", current)) {
				current = (current + 1) % len(rows)
			}
		})
		if err := h.Hover(fmt.Sprint("root/b", current)); err != nil {
			t.Fatal(err)
		}
		overColors = false
	}
	hoverInherited := func() {
		var point Point
		h.do(func() {
			r := h.w.presented.byID.get("root/colors").bounds
			// Hit the parent's padding so text IDs do not turn this into
			// the separate synthetic-link/unsupported-target test case.
			point = Point{r.X + 2, r.Y + 2}
		})
		h.HoverAt(point.X, point.Y)
		overColors = true
	}
	names := [...]string{"hover-0", "hover-1", "hover-2", "hover-3", "pressed", "label-notify", "resize-scale", "private",
		"font-size", "bound-without-notify", "image-same-size", "image-resize", "inherit-hover", "inherit-leave",
		"inherit-base-notify", "explicit-child-notify", "rich-span-notify", "transition-tick", "transition-interrupt", "transition-end-full",
		"memo-color", "memo-hover", "field-menu"}
	var operations, produced, fastByOp, fullByOp [len(names)]int
	order := rng.Perm(len(names))
	fast, full, textFast, transitionFast := 0, 0, 0, 0
	labelVersion, boundVersion, resizeVersion, baseVersion, explicitVersion, spanVersion, swatchVersion := 0, 0, 0, 0, 0, 0, 0
	for step := range 500 * len(names) {
		if step%len(order) == 0 {
			order = rng.Perm(len(order))
		}
		op := order[step%len(order)]
		operations[op]++
		var beforeGen uint64
		var beforeLayouts, beforeRenders int
		h.do(func() { beforeGen, beforeLayouts, beforeRenders = h.w.gen, h.w.layouts, h.w.renders })
		switch op {
		case 0, 1, 2, 3:
			hoverButton()
		case 4:
			if current < 0 || overColors {
				hoverButton()
			}
			h.do(func() {
				id := fmt.Sprint("root/b", current)
				st := h.w.state(id)
				st.setPressed(!st.pressed)
				h.w.markPaintState(id)
			})
		case 5:
			update(h, text, func() { labelVersion ^= 1; label = fmt.Sprint("label ", labelVersion) })
		case 6:
			resizeVersion ^= 1
			h.Resize([]float32{380, 420}[resizeVersion], 600, []float32{1, 1.25}[resizeVersion])
		case 7:
			update(h, root, func() { private = !private })
		case 8:
			update(h, root, func() {
				if fontSize == 14 {
					fontSize = 18
				} else {
					fontSize = 14
				}
			})
		case 9:
			h.do(func() { boundVersion ^= 1; bound.Set(fmt.Sprint("field ", boundVersion)) })
			hoverButton() // Value.Set updates the bound field without re-rendering root
		case 10:
			h.do(func() { imageVariant ^= 1; picture.Update(pixels[imageSize][imageVariant]) })
			hoverButton()
		case 11:
			h.do(func() { imageSize ^= 1; picture.Update(pixels[imageSize][imageVariant]) })
			hoverButton()
		case 12:
			if overColors {
				hoverButton()
			}
			hoverInherited()
			h.Advance(16 * time.Millisecond)
		case 13:
			if !overColors {
				hoverInherited()
			}
			hoverButton()
			h.Advance(16 * time.Millisecond)
		case 14:
			update(h, colors, func() { baseVersion ^= 1; baseColor = []Color{RGB(0x223344), RGB(0x556677)}[baseVersion] })
		case 15:
			update(h, colors, func() { explicitVersion ^= 1; explicitColor = []Color{RGB(0x773355), RGB(0x884466)}[explicitVersion] })
		case 16:
			update(h, colors, func() { spanVersion ^= 1; spanColor = []Color{RGB(0x338866), RGB(0x449977)}[spanVersion] })
		case 17:
			if !h.Animating() {
				hoverButton()
			}
			h.Advance(16 * time.Millisecond)
		case 18:
			hoverButton()
			h.Advance(16 * time.Millisecond)
			hoverButton() // retarget before the previous 120 ms transition ends
			h.Advance(16 * time.Millisecond)
		case 19:
			hoverButton()
			h.Advance(200 * time.Millisecond)
			update(h, text, func() { labelVersion ^= 1; label = fmt.Sprint("label ", labelVersion) })
		case 20:
			update(h, root, func() { swatchVersion ^= 1; swatchColor = []Color{RGB(0x446688), RGB(0x884466)}[swatchVersion] })
		case 21:
			// Hovering the unsubscribed memo swatch produces zero frames, while
			// markPaintState("root/swatch") repaints it during its transition or
			// after it ended in a repaint frame.
			if rng.Intn(2) == 0 {
				h.Advance(200 * time.Millisecond)
			}
			if err := h.Hover("root/label"); err != nil {
				t.Fatal(err)
			}
			var staticGen uint64
			h.do(func() { staticGen = h.w.gen })
			if err := h.Hover("root/swatch"); err != nil {
				t.Fatal(err)
			}
			h.do(func() {
				if h.w.gen != staticGen || h.w.needsFrame || len(h.w.styleDirty) != 0 {
					t.Errorf("step %d: hovering static memo swatch produced frame (%d->%d, needsFrame=%v, styleDirty=%v)",
						step, staticGen, h.w.gen, h.w.needsFrame, h.w.styleDirty)
				}
				h.w.markPaintState("root/swatch")
			})
			current, overColors = -1, false
		case 22:
			// The field's built-in context menu (ADR-022) focuses it and
			// adds a menu layer; Escape gives the field focus back.
			if err := h.RightClick("root/live/field"); err != nil {
				t.Fatal(err)
			}
			if h.Find("root/live/field/menu") == nil {
				t.Fatalf("step %d: the field's context menu did not open", step)
			}
			if err := h.Press("escape"); err != nil {
				t.Fatal(err)
			}
			h.do(func() { h.w.setFocus("", false) })
			current, overColors = -1, false
		}
		if errs := h.Errors(); len(errs) != 0 {
			t.Fatalf("step %d operation %s: %v", step, names[op], errs)
		}
		h.do(func() {
			f := h.w.presented
			if h.w.gen == beforeGen {
				t.Errorf("step %d operation %s produced no verified frame", step, names[op])
			} else {
				produced[op]++
			}
			if f.repainted {
				fast++
				fastByOp[op]++
			}
			if h.w.layouts > beforeLayouts {
				full++
				fullByOp[op]++
			}
			if f.repainted && len(f.paintTextColors) != 0 {
				textFast++
			}
			if f.repainted && len(f.colorTargets) != 0 {
				transitionFast++
			}
			if len(f.paintOverrides) > 64 || len(f.colorTargets) > 64 || len(f.paintTextColors) > 64 {
				t.Errorf("step %d retained %d overrides / %d targets / %d text declarations", step,
					len(f.paintOverrides), len(f.colorTargets), len(f.paintTextColors))
			}
			if got := f.effectiveTextColor(f.byID.get("root/colors/explicit")); got != explicitColor {
				t.Errorf("step %d inherited color replaced an explicit child: %v != %v", step, got, explicitColor)
			}
			if op >= 9 && op <= 11 {
				if h.w.layouts == beforeLayouts || h.w.renders != beforeRenders {
					t.Errorf("step %d live-source operation %s did not rebuild without Render", step, names[op])
				}
				if f.byID.get("root/live/field").value != bound.value {
					t.Errorf("step %d did not observe external field binding", step)
				}
				if got, want := f.byID.get("root/live/image").bounds.Height, []float32{24, 12}[imageSize]; got != want {
					t.Errorf("step %d image height %v, want %v", step, got, want)
				}
				found := false
				for _, img := range f.scene.Images {
					found = found || img.Key == picture.key && img.Version == picture.version && img.Src == pixels[imageSize][imageVariant]
				}
				if !found {
					t.Errorf("step %d did not paint the current immutable image buffer", step)
				}
			}
			// Keep old snapshots across image/binding updates, inherited color
			// overlays and full topology rebuilds; their maps and pixels must
			// remain readable independently of the current ImageData value.
			if len(retained) < 6 && f.repainted && step >= len(retained)*1500 {
				retained = append(retained, snapshotRepaintFrame(f))
			}
		})
		if (step+1)%2000 == 0 {
			// All strings, image buffers, font sizes and window sizes come
			// from finite sets; heap growth cannot hide behind changing data.
			runtime.GC()
			var mem runtime.MemStats
			runtime.ReadMemStats(&mem)
			liveHeap = append(liveHeap, mem.HeapAlloc)
			runtime.KeepAlive(retained)
		}
	}
	for op, name := range names {
		t.Logf("operation=%s count=%d produced=%d ending-repaint=%d containing-full-build=%d", name, operations[op], produced[op], fastByOp[op], fullByOp[op])
		if operations[op] != 500 || produced[op] != operations[op] {
			t.Errorf("operation %s did not execute 500 verified mutation steps", name)
		}
	}
	t.Logf("steps ending in repaint=%d containing full builds=%d text-color repaint=%d active-transition repaint=%d retained=%d", fast, full, textFast, transitionFast, len(retained))
	if fast < 2000 || full < 1000 || textFast < 100 || transitionFast < 100 || len(retained) != 6 {
		t.Fatalf("sequence did not exercise the new fast/full paths and retained snapshots")
	}
	for _, op := range []int{9, 10, 11} {
		if fullByOp[op] != operations[op] {
			t.Errorf("live-source operation %s missed its required full build", names[op])
		}
	}
	h.do(func() {
		for _, snapshot := range retained {
			assertRepaintSnapshot(t, snapshot)
		}
	})
	t.Logf("live heap after 2000/4000/6000/8000/10000 operations: %v bytes", liveHeap)
	// Allow runtime/cache variation and the deliberately retained snapshots;
	// this remains a live-frame leak guard, not an allocator microbenchmark.
	const heapAllowance = uint64(8 << 20)
	for _, sample := range liveHeap[1:] {
		if sample > liveHeap[0]+heapAllowance {
			t.Fatalf("live heap grew beyond the bounded-frame allowance: %v", liveHeap)
		}
	}
}

func TestIncrementalRandomHostChanges(t *testing.T) {
	t.Parallel()
	names := [...]string{"hover", "press", "layer-toggle", "layer-move", "pass-through", "sibling-notify", "snapshot-region", "leave", "host-hover-first", "host-hover-second", "host-ephemeral", "host-terminate", "host-dialog"}
	steps := incrementalSteps(t, 20*len(names))
	for _, seed := range append([]int64{1, 42, 20261111}, extraIncrementalSeeds(t)...) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			rng := rand.New(rand.NewSource(seed))
			showLayer, passThrough := false, false
			ephemeral := false
			layerX := float32(30)
			label, styleCalls := "before", 0
			sibling := newView(func(cx *Cx) Element { return Text(label).ID("label") })
			root := newView(func(cx *Cx) Element {
				first := WebView("first").Width(110).Height(160).Shrink(0).
					HoverStyle(func(s *Style) { styleCalls++; s.Background(RGB(0x224466)) })
				if ephemeral {
					first.Ephemeral()
				}
				d := Div().ID("root").SizeFull().Child(
					Div().Row().Height(35).Child(
						Button("a", "Alpha").Transition(0).HoverStyle(func(s *Style) { styleCalls++; s.Background(RGB(0x335577)) }),
						Button("b", "Beta").Transition(0).HoverStyle(func(s *Style) { styleCalls++; s.Background(RGB(0x775533)) })),
					Div().ID("clip").Absolute().Left(0).Top(50).Width(120).Height(120).OverflowHidden().
						Child(first),
					WebView("second").Absolute().Left(150).Top(50).Width(110).Height(160).
						HoverStyle(func(s *Style) { styleCalls++; s.Background(RGB(0x664422)) }),
					Div().Absolute().Top(225).Child(Embed(sibling)))
				if showLayer {
					layer := Anchored(Div().ID("popup").Width(80).Height(60).Background(RGB(0x223344))).Position(layerX, 70)
					if passThrough {
						layer.PassThrough()
					}
					d.Child(layer)
				}
				return d
			})
			h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 280, verifyIncremental: true})
			defer h.Close()
			fw := &incrementalHostWindow{snapshot: platform.HostImage{Pixels: image.NewRGBA(image.Rect(0, 0, 32, 24))}}
			h.do(func() { h.w.plat = fw; h.w.markDirty() })
			noErrors(t, h)
			var retained repaintFrameSnapshot
			h.do(func() { retained = snapshotRepaintFrame(h.w.presented) })
			var counts [len(names)]int
			order := rng.Perm(len(names))
			live, snapshot, stopped, dialogs := 0, 0, 0, 0
			for step := range steps {
				if step%len(order) == 0 {
					order = rng.Perm(len(order))
				}
				op := order[step%len(order)]
				counts[op]++
				var generation uint64
				h.do(func() { generation = h.w.gen })
				beforeCalls := fw.snapshotCalls
				beforeSyncs := fw.syncs
				switch op {
				case 0:
					id := "root/a"
					h.do(func() {
						if slices.Contains(h.w.interact.hover.chain, id) {
							id = "root/b"
						}
					})
					if err := h.Hover(id); err != nil {
						t.Fatal(err)
					}
				case 1:
					if err := h.Click([]string{"root/a", "root/b"}[rng.Intn(2)]); err != nil {
						t.Fatal(err)
					}
				case 2:
					update(h, root, func() { showLayer = !showLayer })
				case 3:
					update(h, root, func() { layerX = []float32{30, 170, 280}[rng.Intn(3)] })
				case 4:
					update(h, root, func() { passThrough = !passThrough })
				case 5:
					update(h, sibling, func() { label = fmt.Sprint("step ", step) })
				case 6:
					h.do(func() {
						fw.snapshot.Region = platform.Rect{X: float32(rng.Intn(12)), Y: float32(rng.Intn(12)), W: 32, H: 24}
						h.w.hostEvent("root/clip/first", platform.WebViewEvent{Kind: platform.WebViewEventSnapshot})
					})
				case 7:
					h.LeaveWindow()
				case 8, 9:
					var point Point
					h.do(func() {
						n := h.w.presented.byID.get([]string{"root/clip/first", "root/second"}[op-8])
						r := n.bounds.Intersect(n.clip)
						// The popup can cover the center; the top strip stays exposed.
						point = Point{r.X + 3, r.Y + 3}
					})
					h.HoverAt(point.X, point.Y)
				case 10:
					update(h, root, func() { ephemeral = !ephemeral })
				case 11:
					// Without a handler the second termination within 30 seconds
					// stops the WebView; the next LoadStart restores it.
					h.do(func() {
						kind := platform.WebViewEventTerminated
						if h.w.presented.byID.get("root/clip/first").wv.stopped {
							kind = platform.WebViewEventLoadStart
						}
						h.w.hostEvent("root/clip/first", platform.WebViewEvent{Kind: kind})
					})
					h.Settle()
				case 12:
					// Open a built-in dialog on the second WebView, or answer it.
					var open bool
					h.do(func() { open = h.w.presented.byID.get("root/second/dialog") != nil })
					if open {
						_ = h.Click([]string{"root/second/dialog/ok", "root/second/dialog/cancel"}[rng.Intn(2)])
					} else {
						h.do(func() {
							h.w.hostEvent("root/second", platform.WebViewEvent{
								Kind: platform.WebViewEventDialog, Dialog: platform.WebViewDialogKind(1 + rng.Intn(3)),
								ReqID: uint64(step), Data: "Message", Origin: "https://example.com", MainFrame: true,
							})
						})
						h.Settle()
					}
				}
				if errs := h.Errors(); len(errs) != 0 {
					t.Fatalf("step %d operation %s: %v", step, names[op], errs)
				}
				var slotErr error
				h.do(func() {
					if slotErr = checkSlots(h.w); slotErr == nil {
						slotErr = checkHitIndex(h.w.presented, rand.New(rand.NewSource(seed*1000+int64(step))))
					}
				})
				if slotErr != nil {
					t.Fatalf("step %d operation %s: %v", step, names[op], slotErr)
				}
				h.do(func() {
					f := h.w.presented
					painted := 2
					if f.byID.get("root/second/dialog") != nil {
						dialogs++
					}
					if f.byID.get("root/clip/first").wv.stopped {
						painted--
						stopped++
						if f.hostSpecs[0].Mode != platform.HostHidden {
							t.Errorf("step %d: stopped WebView spec = %+v, want hidden", step, f.hostSpecs[0])
						}
					}
					expectedCalls := painted * int(h.w.gen-generation)
					if op == 10 {
						// Replacing storage isolates the new WebView from the old host's snapshot on the replacement frame.
						expectedCalls--
					}
					if fw.snapshotCalls-beforeCalls != expectedCalls {
						t.Errorf("step %d: oracle repeated platform snapshot calls", step)
					}
					// The oracle independently derives and exactly compares every
					// HostSpec. Also verify commit published that checked sequence.
					if len(f.hostSpecs) != 2 || !slices.Equal(f.hostSpecs, h.w.lastHosts) {
						t.Errorf("step %d: committed host specs differ from the verified frame", step)
					}
					if len(f.hostSpecs) == 2 && (f.hostSpecs[0].Config != (platform.WebViewConfig{Ephemeral: ephemeral}) ||
						f.hostSpecs[1].Config != (platform.WebViewConfig{})) {
						t.Errorf("step %d: unexpected host configs: %+v", step, f.hostSpecs)
					}
					if op == 10 && fw.syncs-beforeSyncs != 2 {
						t.Errorf("step %d: storage change caused %d syncs, want removal and recreation", step, fw.syncs-beforeSyncs)
					}
					if f.repainted {
						t.Errorf("step %d: visible WebViews bypassed the full-build gate", step)
					}
					for _, spec := range f.hostSpecs {
						switch spec.Mode {
						case platform.HostLive:
							live++
						case platform.HostSnapshot:
							snapshot++
						}
					}
				})
			}
			if live == 0 || snapshot == 0 || stopped == 0 || dialogs == 0 || styleCalls == 0 {
				t.Fatalf("missing host coverage: live=%d snapshot=%d stopped=%d dialogs=%d state styles=%d", live, snapshot, stopped, dialogs, styleCalls)
			}
			minCount := steps / len(names)
			maxCount := minCount
			if steps%len(names) != 0 {
				maxCount++
			}
			for op, name := range names {
				if counts[op] < minCount || counts[op] > maxCount {
					t.Errorf("operation %s count = %d, want in [%d, %d]", name, counts[op], minCount, maxCount)
				}
			}
			assertRepaintSnapshot(t, retained)
			t.Logf("verified operations=%d live hosts=%d snapshot hosts=%d platform snapshots=%d", steps, live, snapshot, fw.snapshotCalls)
		})
	}
}

func TestIncrementalRandomCompositedHostChanges(t *testing.T) {
	t.Parallel()
	steps := incrementalSteps(t, 260)
	for _, seed := range append([]int64{1, 42, 20261111, 20261201}, extraIncrementalSeeds(t)...) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			testIncrementalRandomCompositedHostsWithSteps(t, seed, steps)
		})
	}
}

func testIncrementalRandomCompositedHostsWithSteps(t *testing.T, seed int64, steps int) {
	rng := rand.New(rand.NewSource(seed))
	showLayer, passThrough, showModal := false, false, false
	ephemeral := false
	layerX := float32(30)
	wvOpacity := float32(1)
	label, styleCalls := "before", 0
	sibling := newView(func(cx *Cx) Element { return Text(label).ID("label") })
	root := newView(func(cx *Cx) Element {
		first := WebView("first").Width(110).Height(160).Radius(10).Opacity(wvOpacity).Shrink(0).
			HoverStyle(func(s *Style) { styleCalls++; s.Background(RGB(0x224466)) })
		if ephemeral {
			first.Ephemeral()
		}
		d := Div().ID("root").SizeFull().Child(
			Div().Row().Height(35).Child(
				Button("a", "Alpha").Transition(0).HoverStyle(func(s *Style) { styleCalls++; s.Background(RGB(0x335577)) }),
				Button("b", "Beta").Transition(0).HoverStyle(func(s *Style) { styleCalls++; s.Background(RGB(0x775533)) })),
			Div().ID("clip").Absolute().Left(0).Top(50).Width(120).Height(120).OverflowHidden().
				Child(first),
			WebView("second").Absolute().Left(150).Top(50).Width(110).Height(160).Radius(8).
				HoverStyle(func(s *Style) { styleCalls++; s.Background(RGB(0x664422)) }),
			Div().Absolute().Top(225).Child(Embed(sibling)))
		if showLayer {
			layer := Anchored(Div().ID("popup").Width(80).Height(60).Background(RGB(0x223344))).Position(layerX, 70)
			if passThrough {
				layer.PassThrough()
			}
			d.Child(layer)
		}
		if showModal {
			d.Child(Anchored(Div().ID("dlg").Modal().Width(140).Height(90).
				Child(Button("ok", "OK"))).Position(70, 90))
		}
		return d
	})

	cw := newHeadlessCompositedWindow()
	bufs := [2]*image.RGBA{
		image.NewRGBA(image.Rect(0, 0, 32, 24)),
		image.NewRGBA(image.Rect(0, 0, 32, 24)),
	}
	cw.setFrame("root/clip/first", platform.HostImage{Pixels: bufs[0]})
	cw.setFrame("root/second", platform.HostImage{Pixels: bufs[1]})

	h := NewHeadless(root, HeadlessOptions{
		Width: 300, Height: 280, verifyIncremental: true, compositedHost: cw,
	})
	defer h.Close()
	noErrors(t, h)
	var retained repaintFrameSnapshot
	h.do(func() { retained = snapshotRepaintFrame(h.w.presented) })

	names := [...]string{
		"hover", "press", "layer-toggle", "layer-move", "pass-through", "modal-toggle",
		"sibling-notify", "frame-tick", "cursor-event", "text-input-ime", "host-input",
		"host-opacity", "leave", "host-ephemeral", "host-terminate", "host-dialog",
	}
	order := rng.Perm(len(names))
	var live, stopped, dialogs, modals, ptrCount, scrollCount, keyCount, imeCount int
	cursors := [...]platform.Cursor{platform.CursorDefault, platform.CursorPointer, platform.CursorText, platform.CursorGrab}

	for step := range steps {
		if step%len(order) == 0 {
			order = rng.Perm(len(order))
		}
		op := order[step%len(order)]
		var generation uint64
		var beforeCalls, beforeSyncs int
		h.do(func() {
			generation = h.w.gen
			beforeCalls = cw.snapshotCalls
			beforeSyncs = len(cw.syncs)
		})
		switch op {
		case 0:
			if !showModal {
				id := "root/a"
				h.do(func() {
					if slices.Contains(h.w.interact.hover.chain, id) {
						id = "root/b"
					}
				})
				if err := h.Hover(id); err != nil {
					t.Fatal(err)
				}
			}
		case 1:
			if showModal {
				_ = h.Click("root/dlg/ok")
			} else if err := h.Click([]string{"root/a", "root/b"}[rng.Intn(2)]); err != nil {
				t.Fatal(err)
			}
		case 2:
			update(h, root, func() { showLayer = !showLayer })
		case 3:
			update(h, root, func() { layerX = []float32{30, 170, 280}[rng.Intn(3)] })
		case 4:
			update(h, root, func() { passThrough = !passThrough })
		case 5:
			update(h, root, func() { showModal = !showModal })
		case 6:
			update(h, sibling, func() { label = fmt.Sprint("step ", step) })
		case 7:
			h.do(func() {
				cw.setFrame("root/clip/first", platform.HostImage{Pixels: bufs[step&1]})
				h.w.hostEvent("root/clip/first", platform.WebViewEvent{Kind: platform.WebViewEventFrame})
			})
			h.Settle()
		case 8:
			h.do(func() {
				h.w.hostEvent("root/second", platform.WebViewEvent{
					Kind:   platform.WebViewEventCursor,
					Cursor: cursors[step%len(cursors)],
				})
			})
		case 9:
			h.do(func() {
				targetID := "root/second"
				if n := h.w.presented.byID.get("root/second"); n == nil || webDialogCard(n) != nil {
					targetID = "root/clip/first"
				}
				n := h.w.presented.byID.get(targetID)
				active := !showModal && n != nil && !n.wv.stopped && webDialogCard(n) == nil
				h.w.hostEvent(targetID, platform.WebViewEvent{
					Kind: platform.WebViewEventTextInput,
					TextInput: platform.WebViewTextInput{
						Active: active,
						Caret:  platform.Rect{X: float32(4 + step%20), Y: float32(6 + step%16), W: 2, H: 14},
					},
				})
				if active {
					h.w.setFocus(targetID, false)
					h.w.preeditInput("拼", 3)
					h.w.textInput("中文")
				}
			})
			h.Settle()
		case 10:
			var point Point
			h.do(func() {
				n := h.w.presented.byID.get("root/second")
				r := n.bounds.Intersect(n.clip)
				point = Point{r.X + 4, r.Y + 4}
				h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: point.X, Y: point.Y})
				h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: point.X, Y: point.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
				h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, X: point.X, Y: point.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
				h.w.scrollEvent(platform.ScrollEvent{X: point.X, Y: point.Y, DY: 18, Precise: true})
				h.w.key(platform.KeyEvent{Down: true, Key: "a", Text: "a"})
				h.w.key(platform.KeyEvent{Down: false, Key: "a"})
			})
			h.Settle()
		case 11:
			update(h, root, func() {
				if wvOpacity < 0.9 {
					wvOpacity = 1
				} else {
					wvOpacity = 0.6
				}
			})
		case 12:
			h.LeaveWindow()
		case 13:
			update(h, root, func() { ephemeral = !ephemeral })
		case 14:
			h.do(func() {
				kind := platform.WebViewEventTerminated
				if h.w.presented.byID.get("root/clip/first").wv.stopped {
					kind = platform.WebViewEventLoadStart
				}
				h.w.hostEvent("root/clip/first", platform.WebViewEvent{Kind: kind})
			})
			h.Settle()
		case 15:
			var open bool
			h.do(func() { open = h.w.presented.byID.get("root/second/dialog") != nil })
			if open && !showModal {
				_ = h.Click([]string{"root/second/dialog/ok", "root/second/dialog/cancel"}[rng.Intn(2)])
			} else if !open {
				h.do(func() {
					h.w.hostEvent("root/second", platform.WebViewEvent{
						Kind: platform.WebViewEventDialog, Dialog: platform.WebViewDialogKind(1 + rng.Intn(3)),
						ReqID: uint64(step + 1), Data: "Message", Origin: "https://example.com", MainFrame: true,
					})
				})
				h.Settle()
			}
		}
		if errs := h.Errors(); len(errs) != 0 {
			t.Fatalf("step %d operation %s: %v", step, names[op], errs)
		}
		var slotErr error
		h.do(func() {
			if slotErr = checkSlots(h.w); slotErr == nil {
				slotErr = checkHitIndex(h.w.presented, rand.New(rand.NewSource(seed*1000+int64(step))))
			}
		})
		if slotErr != nil {
			t.Fatalf("step %d operation %s: %v", step, names[op], slotErr)
		}
		h.do(func() {
			f := h.w.presented
			painted := 2
			if showModal {
				modals++
			}
			if f.byID.get("root/second/dialog") != nil {
				dialogs++
			}
			if f.byID.get("root/clip/first").wv.stopped {
				painted--
				stopped++
				if f.hostSpecs[0].Mode != platform.HostHidden {
					t.Errorf("step %d: stopped composited WebView spec = %+v, want hidden", step, f.hostSpecs[0])
				}
			}
			expectedCalls := painted * int(h.w.gen-generation)
			if op == 13 {
				// Replacing storage isolates the new WebView from the old host's snapshot on the replacement frame.
				expectedCalls--
			}
			if cw.snapshotCalls-beforeCalls != expectedCalls {
				t.Errorf("step %d (%s): snapshotCalls delta %d != expected %d (painted %d * gens %d)",
					step, names[op], cw.snapshotCalls-beforeCalls, expectedCalls, painted, h.w.gen-generation)
			}
			if len(f.hostSpecs) != 2 || !slices.Equal(f.hostSpecs, h.w.lastHosts) {
				t.Errorf("step %d: committed composited host specs differ from verified frame", step)
			}
			if op == 13 && len(cw.syncs)-beforeSyncs != 2 {
				t.Errorf("step %d: ephemeral change caused %d syncs, want 2", step, len(cw.syncs)-beforeSyncs)
			}
			if f.repainted {
				t.Errorf("step %d: visible composited WebViews bypassed full-build gate", step)
			}
			for _, spec := range f.hostSpecs {
				if spec.Mode == platform.HostSnapshot {
					t.Errorf("step %d: composited host downgraded to HostSnapshot: %+v", step, spec)
				}
				if !spec.Occlude.Empty() || !spec.Cutout.Empty() {
					t.Errorf("step %d: composited host set Occlude/Cutout: %+v", step, spec)
				}
				if spec.Mode == platform.HostLive {
					live++
				}
			}
			ptrCount += len(cw.pointers)
			scrollCount += len(cw.scrolls)
			keyCount += len(cw.keys)
			imeCount += len(cw.imes)
			// Keep recorded buffers bounded during long (10000-step) fuzz runs.
			cw.resetForwarded()
			cw.cursors = cw.cursors[:0]
			cw.textInputs = cw.textInputs[:0]
			cw.syncs = cw.syncs[:0]
		})
	}
	if live == 0 || stopped == 0 || dialogs == 0 || modals == 0 || styleCalls == 0 ||
		ptrCount == 0 || scrollCount == 0 || keyCount == 0 || imeCount == 0 {
		t.Fatalf("incomplete composited host fuzz coverage: live=%d stopped=%d dialogs=%d modals=%d styles=%d ptr=%d scroll=%d key=%d ime=%d",
			live, stopped, dialogs, modals, styleCalls, ptrCount, scrollCount, keyCount, imeCount)
	}
	assertRepaintSnapshot(t, retained)
	t.Logf("composited fuzz steps=%d live=%d modals=%d dialogs=%d ptr=%d scroll=%d key=%d ime=%d",
		steps, live, modals, dialogs, ptrCount, scrollCount, keyCount, imeCount)
}

// hasLabel reports whether the semantic subtree has a node labeled label.
func hasLabel(n *SemNode, label string) bool {
	if n == nil {
		return false
	}
	if n.Label == label {
		return true
	}
	for _, c := range n.Children {
		if hasLabel(c, label) {
			return true
		}
	}
	return false
}

// Exercise caption controls changing shape beside kept views and a memoized
// move handle. Every step compares the presented frame with a clean rebuild.
func TestIncrementalRandomWindowControls(t *testing.T) {
	t.Parallel()
	for _, seed := range append([]int64{1, 42, 20261111}, extraIncrementalSeeds(t)...) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			testIncrementalWindowControlsRandomChanges(t, seed)
		})
	}
}

func testIncrementalWindowControlsRandomChanges(t *testing.T, seed int64) {
	rng := rand.New(rand.NewSource(seed))
	drawn := &headlessTitleBar{mirrorDirection: true,
		left:  []platform.WindowControl{platform.WindowControlClose},
		right: []platform.WindowControl{platform.WindowControlMinimize, platform.WindowControlMaximize, platform.WindowControlClose},
	}
	move := false
	stable := newView(func(*Cx) Element { return Text("Document").ID("document") })
	handle := newView(func(*Cx) Element {
		d := Div().ID("move").Width(120).Height(36)
		if move {
			d.MovesWindow()
		}
		return Div().ID("tools").Child(d, Div().ID("memo").Child(Text("Tools")))
	})
	root := newView(func(*Cx) Element {
		return Div().Column().Child(
			Div().Height(48).LayoutDirection(LayoutDirectionLeftToRight).Row().
				Child(WindowControlsLeft(), Div().Grow(1), WindowControlsRight()),
			Embed(handle), Embed(stable))
	})
	h := NewHeadless(root, HeadlessOptions{
		TitleBar: TitleBarOverlay, TitleBarArea: TitleBarArea{Height: 32},
		PlaceWindowControls: true, titleBar: drawn, verifyIncremental: true,
	})
	defer h.Close()
	noErrors(t, h)
	for range incrementalSteps(t, 150) {
		switch rng.Intn(9) {
		case 0:
			h.do(func() {
				drawn.area.Height = []float32{0, 32, 48}[rng.Intn(3)]
				(*platformHandler)(h.w).TitleBarChanged()
			})
		case 1:
			h.do(func() {
				drawn.maximized = !drawn.maximized
				drawn.left, drawn.right = drawn.right, drawn.left
				(*platformHandler)(h.w).TitleBarChanged()
			})
		case 2:
			update(h, handle, func() { move = !move })
			if n := presentedNode(h, "tools/move"); n == nil || n.movesWindow != move {
				t.Fatalf("move marker after memo reuse: %+v, want %v", n, move)
			}
		case 3:
			h.MoveAt(float32(rng.Intn(640)), float32(rng.Intn(50)))
		case 4:
			h.Resize(float32(600+rng.Intn(40)), 380, 1.5)
		case 5:
			h.do(func() { (*platformHandler)(h.w).FocusChanged(!h.w.winActive.value) })
		case 6:
			h.do(func() {
				previous := h.w.layoutVersion
				drawn.controlStyle = (drawn.controlStyle + 1) % 3
				(*platformHandler)(h.w).TitleBarChanged()
				if h.w.layoutVersion != previous+1 {
					t.Error("changing only the caption style did not invalidate layout")
				}
			})
		case 7:
			h.do(func() {
				drawn.border = !drawn.border
				(*platformHandler)(h.w).TitleBarChanged()
			})
		case 8:
			h.do(func() {
				direction := LayoutDirectionRightToLeft
				if h.w.resolvedDirection() == direction {
					direction = LayoutDirectionLeftToRight
				}
				h.Window().SetLayoutDirection(direction)
			})
		}
		h.do(func() {
			if err := checkSlots(h.w); err != nil {
				t.Error(err)
			}
		})
		noErrors(t, h)
	}
}

func TestIncrementalMenuBarRandomChanges(t *testing.T) {
	rng := rand.New(rand.NewSource(1304))
	placed, padding := true, float32(0)
	bar := newView(func(*Cx) Element {
		row := Div().ID("top").Row().PaddingLeft(padding)
		if placed {
			row.Child(MenuBar())
		}
		return row
	})
	stable := newView(func(*Cx) Element { return Button("document", "Document") })
	root := newView(func(*Cx) Element {
		return Div().ID("editor").Column().Child(Embed(bar), Embed(stable))
	})
	h := NewHeadless(root, HeadlessOptions{verifyIncremental: true})
	defer h.Close()
	reused := h.w.reusedViews
	barAction := NewActionOf[int]("fuzz.menubar.radio", Interact)
	var selected int
	errCount := 0
	for step := range 250 {
		expectDup := false
		switch rng.Intn(7) {
		case 0:
			selected = rng.Intn(5) - 1
			menus := make([]Menu, rng.Intn(4))
			for i := range menus {
				optCount := rng.Intn(4)
				g := MenuRadioGroup("mode", selected)
				for j := range optCount {
					g.Item(j, MenuItem{ID: fmt.Sprintf("m%d", j), Title: fmt.Sprintf("Mode %d", j)})
				}
				if optCount > 0 && rng.Intn(4) == 0 {
					g.Item(0, MenuItem{ID: "dup", Title: "Mode dup"})
					expectDup = true
				}
				menus[i] = Menu{Title: fmt.Sprintf("Menu %d.%d", step, i), Items: []MenuItem{
					{Title: "Options", ID: "options", Disabled: rng.Intn(4) == 0,
						Items: []MenuItem{
							MenuCheckboxItem(rng.Intn(2) == 0, MenuItem{Title: "Inspect", ID: "inspect"}),
							g.Action(barAction),
						}},
					MenuSeparator,
					{Title: "Preferences"},
				}}
			}
			var setErr error
			h.Run(func(a *App) { setErr = a.SetMenus(menus...) })
			if expectDup {
				if setErr == nil || !strings.Contains(setErr.Error(), "duplicate value") {
					t.Fatalf("step %d: expected duplicate value error, got %v", step, setErr)
				}
			} else if setErr != nil {
				t.Fatalf("step %d: unexpected SetMenus error: %v", step, setErr)
			}
		case 1:
			update(h, bar, func() { placed = !placed })
		case 2:
			update(h, bar, func() { padding = float32(rng.Intn(30)) })
		case 3:
			h.Resize(float32(200+rng.Intn(450)), 380, 1)
		case 4:
			keys := [...]string{"f10", "left", "right", "down", "enter", "space", "escape", "tab"}
			must(t, h.Press(keys[rng.Intn(len(keys))]))
		case 5:
			h.HoverAt(float32(rng.Intn(340)), 15)
		case 6:
			h.ClickAt(float32(rng.Intn(340)), 15)
		}
		errs := h.Errors()
		newErrs := errs[errCount:]
		errCount = len(errs)
		if expectDup {
			if len(newErrs) == 0 {
				t.Fatalf("step %d: duplicate error not reported to OnError", step)
			}
			for _, err := range newErrs {
				if !strings.Contains(err.Error(), "duplicate value") {
					t.Fatalf("step %d: unexpected error: %v", step, err)
				}
			}
		} else if len(newErrs) > 0 {
			t.Fatalf("step %d: unexpected error: %v", step, newErrs)
		}
		var err error
		h.do(func() { err = checkSlots(h.w) })
		if err != nil {
			t.Fatalf("step %d: %v", step, err)
		}
	}
	if h.w.reusedViews <= reused {
		t.Fatal("the view next to the menu bar was never reused")
	}
}

type randomObservableComponent struct {
	ComponentBase
	value *Value[int]
}

func (c *randomObservableComponent) Build(cx *Cx) Element {
	v := c.value.Get(cx)
	label := Text(strconv.Itoa(v)).ID("component")
	if v < 0 {
		return Div().Child(label, Text("duplicate").ID("component"))
	}
	return label
}

type randomObservableView struct {
	Observed
	values  [4]Value[int]
	derived View
}

func (v *randomObservableView) Render(cx *Cx) Element {
	return Div().Column().Child(
		Text(strconv.Itoa(v.values[0].Get(cx))).ID("view"),
		&randomObservableComponent{value: &v.values[1]},
		List("list", Slice([]int{0}, strconv.Itoa), func(cx *Cx, item int, index int) Element {
			return Text(strconv.Itoa(v.values[2].Get(cx))).ID("label")
		}).RowHeight(20).Height(24),
		Canvas(func(p *Painter) {
			p.FillRect(0, 0, 3, 3, RGB(0x123400+uint32(v.values[3].Get(p))))
		}).Size(10),
		Button("change", "Change").OnClick(func(cx *Cx) { v.values[1].Update(func(n *int) { *n++ }) }),
		Embed(v.derived),
	)
}

func TestIncrementalRandomObservableChanges(t *testing.T) {
	t.Parallel()
	runIncrementalSeeds(t, 20261124, testIncrementalRandomObservableChanges)
}

func testIncrementalRandomObservableChanges(t *testing.T, seed int64) {
	rng := rand.New(rand.NewSource(seed))
	// Keep the original Value operations and the derived operations on
	// separate streams so their interleaving preserves the existing sequence.
	derivedRNG := rand.New(rand.NewSource(seed + 1))
	var inputs [2]Value[int]
	var selected Value[int]
	bucket := Derive(func(at ReadContext) int {
		return inputs[selected.Get(at)].Get(at) / 4
	})
	derived := Derive(func(at ReadContext) int { return bucket.Get(at)*3 + 2 })
	v := &randomObservableView{derived: newView(func(cx *Cx) Element {
		return Text(strconv.Itoa(derived.Get(cx))).ID("derived")
	})}
	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: true})
	defer h.Close()
	var want [4]int
	var derivedInputs [2]int
	var derivedSelected int
	var second *Window
	var expectedErrors int
	for step := range incrementalSteps(t, 200) {
		i, n := rng.Intn(len(want)), rng.Intn(128)
		switch rng.Intn(8) {
		case 0, 1:
			want[i] = n
			h.do(func() { v.values[i].Set(n) })
		case 2:
			h.do(func() { v.values[i].Set(want[i]) })
		case 3:
			want[i] = (want[i] + 1) % 128
			h.do(func() { v.values[i].Update(func(old *int) { *old = (*old + 1) % 128 }) })
		case 4:
			want[1]++
			if err := h.Click("change"); err != nil {
				t.Fatalf("step %d: %v", step, err)
			}
		case 5:
			var oldFrame *frame
			h.do(func() { oldFrame = h.w.presented; v.values[1].Set(-1) })
			errs := h.Errors()
			if len(errs) != expectedErrors+1 || !strings.Contains(errs[expectedErrors].Error(), "duplicate element ID") || h.w.presented != oldFrame {
				t.Fatalf("step %d: invalid component did not roll back: %v", step, errs[expectedErrors:])
			}
			expectedErrors++
			want[1] = n
			h.do(func() { v.values[1].Set(n) })
		case 6:
			h.Run(func(app *App) {
				if second != nil {
					second.Close()
					second = nil
					return
				}
				second = app.OpenWindow(WindowOptions{Width: 100, Height: 60}, newView(func(cx *Cx) Element {
					return Div().Column().Child(
						Text(strconv.Itoa(v.values[1].Get(cx))).ID("mirror"),
						Text(strconv.Itoa(derived.Get(cx))).ID("derived-mirror"),
					)
				}))
			})
		case 7:
			h.do(func() {
				v.values[0].Set(n)
				v.values[1].Set(n + 1)
			})
			want[0], want[1] = n, n+1
		}
		if step%3 == 0 {
			op := derivedRNG.Intn(4)
			var before *frame
			h.do(func() {
				before = h.w.presented
				switch op {
				case 0:
					i := derivedRNG.Intn(len(inputs))
					derivedInputs[i] = derivedRNG.Intn(128)
					inputs[i].Set(derivedInputs[i])
				case 1:
					derivedSelected = 1 - derivedSelected
					selected.Set(derivedSelected)
				case 2:
					// Flip the low bit to guarantee a real write inside
					// the same bucket. The cutoff should prevent a frame.
					derivedInputs[derivedSelected] ^= 1
					inputs[derivedSelected].Set(derivedInputs[derivedSelected])
				case 3:
					for i := range inputs {
						derivedInputs[i] = derivedRNG.Intn(128)
						inputs[i].Set(derivedInputs[i])
					}
					derivedSelected = 1 - derivedSelected
					selected.Set(derivedSelected)
				}
			})
			if op == 2 && h.w.presented != before {
				t.Fatalf("step %d: equal derived result presented a frame", step)
			}
		}
		h.do(func() {
			f := h.w.presented
			wantDerived := strconv.Itoa(3*(derivedInputs[derivedSelected]/4) + 2)
			if n := f.byID.get("derived"); n == nil || n.text != wantDerived {
				t.Errorf("step %d: derived = %v, want %s", step, n, wantDerived)
			}
			for i, id := range []string{"view", "component", "list/0/label"} {
				if node := f.byID.get(id); node == nil || node.text != strconv.Itoa(want[i]) {
					t.Errorf("step %d: %s = %v, want %d", step, id, node, want[i])
				}
			}
			color := RGB(0x123400 + uint32(want[3]))
			painted := false
			for _, quad := range f.scene.Quads {
				if Color(quad.Fill) == color {
					painted = true
					break
				}
			}
			if !painted {
				t.Errorf("step %d: missing Canvas color %v", step, color)
			}
			if second != nil {
				mirror := second.rt.presented.byID.get("mirror")
				if mirror == nil || mirror.text != strconv.Itoa(want[1]) {
					t.Errorf("step %d: mirror = %v, want %d", step, mirror, want[1])
				}
				if n := second.rt.presented.byID.get("derived-mirror"); n == nil || n.text != wantDerived {
					t.Errorf("step %d: derived mirror = %v, want %s", step, n, wantDerived)
				}
			}
		})
		if t.Failed() {
			return
		}
	}
	if errs := h.Errors(); len(errs) != expectedErrors {
		t.Fatalf("unexpected frame errors: %v", errs[expectedErrors:])
	}
}

func TestIncrementalRandomRadioGroups(t *testing.T) {
	t.Parallel()
	runIncrementalSeeds(t, 20261128, testIncrementalRandomRadioGroups)
}

func testIncrementalRandomRadioGroups(t *testing.T, seed int64) {
	type itemSpec struct {
		id       string
		value    int
		wrong    bool // emits string Radio to exercise type mismatch replay
		disabled bool
	}
	rng := rand.New(rand.NewSource(seed))
	steps := incrementalSteps(t, 500)

	selected := 0
	inGroup := true
	useOnSelect := true
	tag := 0
	var lastTag int
	outsideTick := 0
	nextID := 10
	newItem := func(val int, wrong bool) itemSpec {
		nextID++
		return itemSpec{id: fmt.Sprintf("r%d", nextID), value: val, wrong: wrong, disabled: rng.Intn(6) == 0}
	}

	prefix := []itemSpec{}
	suffix := []itemSpec{}
	midItems := []itemSpec{{id: "m0", value: 0}, {id: "m1", value: 1}}
	deepItems := []itemSpec{{id: "d0", value: 2}}

	emitItem := func(it itemSpec) Element {
		if it.wrong {
			return Radio(it.id, fmt.Sprintf("w%d", it.value)).Text(it.id).Disabled(it.disabled)
		}
		return Radio(it.id, it.value).Text(it.id).Disabled(it.disabled)
	}

	header := newView(func(*Cx) Element {
		return Div().ID("hdr").Child(Text("Header"))
	})
	deep := newView(func(*Cx) Element {
		col := Div().ID("deep").Column().Gap(2)
		for _, it := range deepItems {
			col.Child(emitItem(it))
		}
		return col
	})
	mid := newView(func(*Cx) Element {
		col := Div().ID("mid").Column().Gap(2)
		for _, it := range midItems {
			col.Child(emitItem(it))
		}
		col.Child(Embed(deep))
		return col
	})
	outside := newView(func(*Cx) Element {
		return Button("tick", fmt.Sprintf("Tick %d", outsideTick)).OnClick(func(*Cx) { outsideTick++ })
	})
	root := newView(func(*Cx) Element {
		curTag := tag
		var body Element
		if !inGroup {
			body = Div().ID("g").Column().Gap(4).Child(Embed(header), Embed(mid))
		} else {
			g := RadioGroup("g", selected).Label("Group")
			if useOnSelect {
				g.OnSelect(func(_ *Cx, v int) {
					selected = v
					lastTag = curTag
				})
			}
			for _, it := range prefix {
				g.Child(emitItem(it))
			}
			g.Child(Embed(header), Embed(mid))
			for _, it := range suffix {
				g.Child(emitItem(it))
			}
			body = g
		}
		return Div().ID("root").Column().Gap(6).Child(Embed(outside), body)
	})

	h := NewHeadless(root, HeadlessOptions{Width: 420, Height: 480, ManualClock: true, verifyIncremental: true})
	defer h.Close()

	var outerSelectChanges, stableReuses, unrelatedReuses, dupSeen, dupCleared, pathRebuilds int
	hadDup := false

	for step := range steps {
		var reusedBefore, pathBefore int
		var midBefore, headerBefore uint64
		h.do(func() {
			reusedBefore = h.w.reusedViews
			pathBefore = h.w.pathViews
			if e := h.w.views[mid]; e != nil {
				midBefore = e.output
			}
			if e := h.w.views[header]; e != nil {
				headerBefore = e.output
			}
		})

		op := rng.Intn(11)
		switch op {
		case 0: // Outer selected changes while mid/deep/header views do not re-render.
			next := rng.Intn(6) - 1 // -1..4
			if next == selected {
				next = (selected + 2) % 5
			}
			update(h, root, func() { selected = next })
			h.do(func() {
				if e := h.w.views[mid]; e != nil && e.output == midBefore {
					outerSelectChanges++
				}
				if h.w.reusedViews > reusedBefore {
					if e := h.w.views[header]; e != nil && e.output == headerBefore {
						unrelatedReuses++
					}
				}
			})
		case 1: // Stable outer re-render (same selected, new OnSelect closure).
			update(h, root, func() { tag++ })
			h.do(func() {
				if h.w.reusedViews > reusedBefore {
					if e := h.w.views[mid]; e != nil && e.output == midBefore {
						stableReuses++
					}
				}
			})
		case 2: // Full-frame markDirty reuse (keepView at root).
			h.do(func() {
				h.w.markDirty()
				h.w.produceFrame(true)
			})
		case 3: // Insert/delete in prefix (may introduce/remove cross-view duplicates or mismatches).
			update(h, root, func() {
				if len(prefix) > 0 && (len(prefix) >= 3 || rng.Intn(2) == 0) {
					at := rng.Intn(len(prefix))
					prefix = slices.Delete(prefix, at, at+1)
				} else {
					at := rng.Intn(len(prefix) + 1)
					prefix = slices.Insert(prefix, at, newItem(rng.Intn(4), rng.Intn(5) == 0))
				}
			})
		case 4: // Insert/delete in suffix (tests replay of reused mid/deep values).
			update(h, root, func() {
				if len(suffix) > 0 && (len(suffix) >= 3 || rng.Intn(2) == 0) {
					at := rng.Intn(len(suffix))
					suffix = slices.Delete(suffix, at, at+1)
				} else {
					at := rng.Intn(len(suffix) + 1)
					suffix = slices.Insert(suffix, at, newItem(rng.Intn(4), rng.Intn(5) == 0))
				}
			})
		case 5: // Insert/delete inside mid view.
			update(h, mid, func() {
				if len(midItems) > 1 && (len(midItems) >= 4 || rng.Intn(2) == 0) {
					at := rng.Intn(len(midItems))
					midItems = slices.Delete(midItems, at, at+1)
				} else {
					at := rng.Intn(len(midItems) + 1)
					midItems = slices.Insert(midItems, at, newItem(rng.Intn(4), rng.Intn(6) == 0))
				}
			})
		case 6: // Insert/delete inside deep view.
			update(h, deep, func() {
				if len(deepItems) > 0 && (len(deepItems) >= 3 || rng.Intn(2) == 0) {
					at := rng.Intn(len(deepItems))
					deepItems = slices.Delete(deepItems, at, at+1)
				} else {
					at := rng.Intn(len(deepItems) + 1)
					deepItems = slices.Insert(deepItems, at, newItem(rng.Intn(4), rng.Intn(6) == 0))
				}
			})
		case 7: // Toggle inGroup or useOnSelect.
			update(h, root, func() {
				if rng.Intn(2) == 0 {
					inGroup = !inGroup
				} else {
					useOnSelect = !useOnSelect
				}
			})
		case 8: // Invalidate outside sibling view to exercise rebuildPath around RadioGroup.
			update(h, outside, func() { outsideTick++ })
			h.do(func() {
				if h.w.pathViews > pathBefore {
					pathRebuilds++
				}
			})
		case 9: // Click a visible radio in the tree.
			var target string
			h.do(func() {
				var radios []string
				h.w.presented.byID.each(func(id string, n *node) {
					if n.role == RoleRadio && !n.disabled && !n.hidden {
						radios = append(radios, id)
					}
				})
				if len(radios) > 0 {
					slices.Sort(radios)
					target = radios[rng.Intn(len(radios))]
				}
			})
			if target != "" {
				must(t, h.Click(target))
			}
		case 10: // Keyboard navigation.
			keys := [...]string{"tab", "shift-tab", "down", "up", "right", "left", "space"}
			must(t, h.Press(keys[rng.Intn(len(keys))]))
		}

		// Track duplicate appearance and disappearance across the sequence.
		hasDupNow := false
		if inGroup {
			seen := map[int]bool{}
			for _, list := range [][]itemSpec{prefix, midItems, deepItems, suffix} {
				for _, it := range list {
					if it.wrong {
						continue
					}
					if seen[it.value] {
						hasDupNow = true
					}
					seen[it.value] = true
				}
			}
		}
		if hasDupNow {
			dupSeen++
		} else if hadDup {
			dupCleared++
		}
		hadDup = hasDupNow

		// Every step must satisfy incremental verification (no internal errors) and slot invariants.
		var slotErr error
		h.do(func() { slotErr = checkSlots(h.w) })
		if slotErr != nil {
			t.Fatalf("seed %d step %d: %v", seed, step, slotErr)
		}
		for _, err := range h.Errors() {
			if strings.Contains(err.Error(), "incremental verification") || strings.Contains(err.Error(), "internal:") {
				t.Fatalf("seed %d step %d: verification failed: %v", seed, step, err)
			}
		}
		_ = lastTag
	}
	if outerSelectChanges == 0 || stableReuses == 0 || unrelatedReuses == 0 || dupSeen == 0 || dupCleared == 0 || pathRebuilds == 0 {
		t.Fatalf("seed %d incomplete coverage: outerSelect=%d stableReuse=%d unrelatedReuse=%d dupSeen=%d dupCleared=%d pathRebuilds=%d",
			seed, outerSelectChanges, stableReuses, unrelatedReuses, dupSeen, dupCleared, pathRebuilds)
	}
}

func TestIncrementalRandomPopovers(t *testing.T) {
	t.Parallel()
	runIncrementalSeeds(t, 20261129, testIncrementalRandomPopovers)
}

func testIncrementalRandomPopovers(t *testing.T, seed int64) {
	testIncrementalRandomPopoversWithSteps(t, seed, incrementalSteps(t, 500))
}

func testIncrementalRandomPopoversWithSteps(t *testing.T, seed int64, steps int) {
	rng := rand.New(rand.NewSource(seed))

	var tOuter, tInner, tInDlg Ref
	outerOpen := false
	innerOpen := false
	withTrigger := true
	trigDisabled := false
	trigHidden := false
	focusOnOpen := true
	textOnly := false
	placement := 0 // 0=below, 1=above, 2=beside, 3=anchorRect
	dlgOpen := false
	inDlgPop := false
	outsideTick := 0
	panelTick := 0
	panelInput := "init"
	stableCounter := 0

	outside := newView(func(*Cx) Element {
		return Button("tick", fmt.Sprintf("Tick %d", outsideTick)).OnClick(func(*Cx) { outsideTick++ })
	})
	panel := newView(func(*Cx) Element {
		col := Div().ID("panel").Column().Gap(4).Child(
			Text(fmt.Sprintf("count %d", panelTick)).ID("cnt"),
			Button("inner-trig", "Nested").Ref(&tInner).OnClick(func(*Cx) { innerOpen = !innerOpen }),
			TextField("edit", panelInput).OnChange(func(_ *Cx, s string) { panelInput = s }),
		)
		if innerOpen {
			col.Child(Popover("inner").Label("Inner").Trigger(&tInner).FocusOnOpen(focusOnOpen).
				OnDismiss(func(*Cx) { innerOpen = false }).
				Content(Div().ID("inner-box").Column().Gap(2).Child(
					Button("inner-ok", "Done").OnClick(func(*Cx) { innerOpen = false }),
				)))
		}
		return col
	})
	root := newView(func(*Cx) Element {
		_ = stableCounter
		declBox := Div().ID("decl").Column().Gap(4).Child(
			Button("before", "Before").OnClick(func(*Cx) {}),
		)
		if outerOpen {
			p := Popover("outer").Label("Outer").FocusOnOpen(focusOnOpen).Gap(6).
				OnDismiss(func(*Cx) {
					outerOpen = false
					innerOpen = false
				})
			if withTrigger {
				p.Trigger(&tOuter)
			}
			switch placement {
			case 1:
				p.Above()
			case 2:
				p.Beside()
			case 3:
				p.AnchorRect(Rect{X: 160, Y: 120, Width: 80, Height: 28})
			}
			if textOnly {
				p.Content(Text("Text-only popover").ID("note"))
			} else {
				p.Content(Div().ID("pop-body").Column().Gap(4).Child(
					Button("pop-btn", "Action").OnClick(func(*Cx) { panelTick++ }),
					Embed(panel),
				))
			}
			declBox.Child(p)
		}
		declBox.Child(Button("after", "After").OnClick(func(*Cx) {}))

		topRow := Div().ID("top").Row().Gap(6).Child(
			Button("trig", "Open").Ref(&tOuter).
				Disabled(trigDisabled).Hidden(trigHidden).
				OnClick(func(*Cx) { outerOpen = !outerOpen }),
			Button("open-dlg", "Dialog").OnClick(func(*Cx) { dlgOpen = true }),
			Embed(outside),
		)
		col := Div().ID("root").Column().Gap(6).Child(topRow, declBox)
		if dlgOpen {
			dlgBody := Div().ID("dlg-body").Column().Gap(4).Child(
				Button("dlg-trig", "More").Ref(&tInDlg).OnClick(func(*Cx) { inDlgPop = !inDlgPop }),
			)
			if inDlgPop {
				dlgBody.Child(Popover("dpop").Label("Modal Pop").Trigger(&tInDlg).FocusOnOpen(true).
					OnDismiss(func(*Cx) { inDlgPop = false }).
					Content(Button("dpop-act", "Apply").OnClick(func(*Cx) { inDlgPop = false })))
			}
			col.Child(Dialog("dlg").Title("Confirm").
				Content(dlgBody).
				Confirm("OK", func(*Cx) { dlgOpen = false; inDlgPop = false }).
				Cancel("Cancel", func(*Cx) { dlgOpen = false; inDlgPop = false }))
		}
		return col
	})

	h := NewHeadless(root, HeadlessOptions{Width: 420, Height: 480, ManualClock: true, verifyIncremental: true})
	defer h.Close()

	var opens, closes, nestedOpens, dialogPopOpens, stableReuses, pathRebuilds, rebuilds int
	wasOpen := false
	for step := range steps {
		var reusedBefore, pathBefore, rebuiltBefore int
		var outsideBefore uint64
		h.do(func() {
			reusedBefore = h.w.reusedViews
			pathBefore = h.w.pathViews
			rebuiltBefore = h.w.rebuiltViews
			if e := h.w.views[outside]; e != nil {
				outsideBefore = e.output
			}
		})

		op := rng.Intn(10)
		switch op {
		case 0: // Toggle outer popover programmatically.
			update(h, root, func() {
				outerOpen = !outerOpen
				if !outerOpen {
					innerOpen = false
				}
			})
		case 1: // Vary trigger presence, availability, focusOnOpen, text-only content and placement.
			update(h, root, func() {
				switch rng.Intn(6) {
				case 0:
					withTrigger = !withTrigger
				case 1:
					trigDisabled = !trigDisabled
				case 2:
					trigHidden = !trigHidden
				case 3:
					focusOnOpen = !focusOnOpen
				case 4:
					textOnly = !textOnly
				case 5:
					placement = (placement + 1 + rng.Intn(3)) % 4
				}
			})
		case 2: // Toggle nested popover inside outer popover.
			update(h, root, func() {
				if !outerOpen {
					outerOpen = true
				}
				textOnly = false
				innerOpen = !innerOpen
			})
		case 3: // Toggle Dialog and its inner Popover.
			update(h, root, func() {
				if !dlgOpen {
					dlgOpen = true
					inDlgPop = rng.Intn(2) == 0
				} else if rng.Intn(2) == 0 {
					inDlgPop = !inDlgPop
				} else {
					dlgOpen = false
					inDlgPop = false
				}
			})
		case 4: // Mutate embedded panel inside popover when open and not text-only.
			if outerOpen && !textOnly {
				update(h, panel, func() { panelTick++ })
			} else {
				update(h, outside, func() { outsideTick++ })
			}
		case 5: // Invalidate outside sibling view (exercises rebuildPath and reuse when closed).
			update(h, outside, func() { outsideTick++ })
		case 6: // Stable re-render / keepView at root.
			if rng.Intn(2) == 0 {
				update(h, root, func() { stableCounter++ })
			} else {
				h.do(func() {
					h.w.markDirty()
					h.w.produceFrame(true)
				})
			}
		case 7: // Click a random visible unblocked interactive target, or blank space.
			if rng.Intn(4) == 0 {
				h.ClickAt(410, 470)
			} else {
				var target string
				h.do(func() {
					f := h.w.presented
					var ids []string
					f.byID.each(func(id string, n *node) {
						if n.interactive() && !n.disabled && !n.hidden && !f.blocked(n) {
							ids = append(ids, id)
						}
					})
					if len(ids) > 0 {
						slices.Sort(ids)
						target = ids[rng.Intn(len(ids))]
					}
				})
				if target != "" {
					_ = h.Click(target)
				}
			}
		case 8: // Keyboard navigation and Esc dismissal.
			keys := [...]string{"tab", "shift-tab", "escape", "space"}
			_ = h.Press(keys[rng.Intn(len(keys))])
		case 9: // Advance clock for popupMotion animations.
			h.Advance(60 * time.Millisecond)
		}

		h.do(func() {
			if outerOpen && !wasOpen {
				opens++
			} else if !outerOpen && wasOpen {
				closes++
			}
			wasOpen = outerOpen
			if outerOpen && !textOnly && innerOpen {
				nestedOpens++
			}
			if dlgOpen && inDlgPop {
				dialogPopOpens++
			}
			if h.w.reusedViews > reusedBefore {
				if e := h.w.views[outside]; e != nil && e.output == outsideBefore {
					stableReuses++
				}
			}
			if h.w.pathViews > pathBefore {
				pathRebuilds++
			}
			if h.w.rebuiltViews > rebuiltBefore {
				rebuilds++
			}
		})

		var slotErr error
		h.do(func() { slotErr = checkSlots(h.w) })
		if slotErr != nil {
			t.Fatalf("seed %d step %d: %v", seed, step, slotErr)
		}
		for _, err := range h.Errors() {
			if strings.Contains(err.Error(), "incremental verification") || strings.Contains(err.Error(), "internal:") {
				t.Fatalf("seed %d step %d: verification failed: %v", seed, step, err)
			}
		}
	}
	if opens == 0 || closes == 0 || nestedOpens == 0 || dialogPopOpens == 0 || stableReuses == 0 || pathRebuilds == 0 || rebuilds == 0 {
		t.Fatalf("seed %d incomplete coverage: opens=%d closes=%d nested=%d dlgPop=%d stableReuses=%d pathRebuilds=%d rebuilds=%d",
			seed, opens, closes, nestedOpens, dialogPopOpens, stableReuses, pathRebuilds, rebuilds)
	}
}

func testIncrementalRandomToolbarsWithSteps(t *testing.T, seed int64, steps int) {
	rng := rand.New(rand.NewSource(seed))
	var trigRef Ref
	vertical := false
	disabled := false
	itemDisabled := false
	hasOverflow := true
	clipWidth := float32(0)  // 0 = dynamic overflow mode, >0 = OverflowHidden clip
	dynHostW := float32(620) // host width when clipWidth == 0; 0 = stretch to window width
	longLabel := false       // toggles overflowed button text width
	wrappedInToolbar := true
	bold := false
	radioVal := 0
	selVal := 0
	tfVal := ""
	popOpen := false
	dlgOpen := false
	richLong := false
	showBadge := true
	inhFontSize := float32(14)
	inhLineHeight := float32(1)
	memoTick := 0
	leafTick := 0
	outsideTick := 0
	feSeq := 2
	feModel := NewModel(func(s string) string { return s }, "f0", "f1")

	leafView := newView(func(*Cx) Element {
		return Button("leaf", fmt.Sprintf("Leaf %d", leafTick)).OnClick(func(*Cx) { leafTick++ })
	})
	wrapped := newView(func(*Cx) Element {
		return Div().ID("wrap").Row().Gap(4).Child(
			Button("sub", "Sub").Primary(),
			Embed(leafView),
		)
	})
	root := newView(func(*Cx) Element {
		tb := Toolbar("tb").Label("Tools").Disabled(disabled).Padding(4).
			HoverStyle(func(s *Style) { s.FontSize(22) })
		if vertical {
			tb.Vertical()
		}
		if clipWidth > 0 {
			tb.OverflowMode(ToolbarOverflowNone).OverflowHidden().Width(clipWidth)
		} else if dynHostW > 0 {
			if vertical {
				tb.Height(dynHostW)
			} else {
				tb.Width(dynHostW)
			}
		}
		if hasOverflow {
			tb.OverflowItems(MenuItem{Title: "Secondary", OnSelect: func(*Cx) { leafTick++ }})
		}
		boldText := "Bold"
		if longLabel {
			boldText = "Toggle bold style"
		}
		spanText := "S"
		if richLong {
			spanText = "LongRichSpanValue"
		}
		exportWrap := Div().ID("export-wrap").Child(
			Button("export", "Export").OnClick(func(*Cx) { leafTick++ }),
		)
		if dlgOpen {
			exportWrap.Child(
				Dialog("item-dlg").Title("Export Dialog").
					Confirm("OK", func(*Cx) { dlgOpen = false }).
					Cancel("Cancel", func(*Cx) { dlgOpen = false }).
					OnDismiss(func(*Cx) { dlgOpen = false }),
			)
		}
		tb.Child(
			ToolbarItem(Button("bold", boldText).Checked(bold).OnToggle(func(_ *Cx, v bool) { bold = v })).Priority(ToolbarPriorityHigh),
			Divider().ID("dyn-div").Disabled(itemDisabled).DisabledStyle(func(s *Style) { s.Hidden(true) }),
			Spacer(),
			ToolbarItem(Button("trig", "Pop").Ref(&trigRef).OnClick(func(*Cx) { popOpen = !popOpen })).Pin(),
			ToolbarItem(SelectStrings("tb-sel", []string{"OptA", "OptB"}).SelectedKey([]string{"OptA", "OptB"}[selVal]).OnSelect(func(_ *Cx, _ string, item string) {
				selVal = slices.Index([]string{"OptA", "OptB"}, item)
			})).
				Priority(ToolbarPriorityHigh).Overflow(MenuItem{ID: "m_sel", Title: "Select"}),
			ToolbarItem(TextField("tb-tf", tfVal).Width(72).OnChange(func(_ *Cx, s string) { tfVal = s })).
				Priority(ToolbarPriorityDefault).Overflow(MenuItem{ID: "m_tf", Title: "Input"}),
			ToolbarItem(Button("dis-btn", "StateHide").Disabled(itemDisabled).DisabledStyle(func(s *Style) { s.Hidden(true) })).
				Priority(ToolbarPriorityLow),
			ToolbarItem(Text("Inh").ID("inh-txt")).Priority(ToolbarPriorityLow).Overflow(MenuItem{ID: "m_inhtxt", Title: "Inh"}),
			ToolbarItem(Memo(fmt.Sprintf("m%d", memoTick), func(*Cx) Element {
				return Text(fmt.Sprintf("Memo%d", memoTick)).ID("memo-txt")
			})).Priority(ToolbarPriorityLow).Overflow(MenuItem{ID: "m_memo", Title: "Memo"}),
			ToolbarItem(Rich(Span("p "), Span(spanText).FontSize(inhFontSize)).ID("rich")).
				Priority(ToolbarPriorityLow).Overflow(MenuItem{ID: "m_rich", Title: "Rich"}),
			ForEach(feModel, func(_ *Cx, k string) Element {
				return ToolbarItem(Button("b", k)).Priority(ToolbarPriorityLow)
			}),
			Divider(),
			ToolbarItem(
				RadioGroup("rg", radioVal).Row().Label("Mode").OnSelect(func(_ *Cx, v int) { radioVal = v }).Child(
					Radio("m0", 0).Text("List"),
					Radio("m1", 1).Text("Grid"),
				),
			).Priority(ToolbarPriorityLow).Overflow(
				MenuRadioGroup("rg", radioVal).
					Item(0, MenuItem{ID: "m0", Title: "List"}).
					Item(1, MenuItem{ID: "m1", Title: "Grid"}).
					OnSelect(func(_ *Cx, v int) { radioVal = v }),
			),
			ToolbarItem(exportWrap).Priority(ToolbarPriorityLow).Overflow(MenuItem{ID: "m_export", Title: "Export"}),
		)
		if showBadge {
			tb.Child(Div().ID("abs-badge").Absolute().Top(2).Right(2).Size(8).Background(RGB(0xff4400)))
		}
		if wrappedInToolbar {
			tb.Child(Embed(wrapped))
		}
		if popOpen {
			tb.Child(Popover("pop").Label("Tools pop").Trigger(&trigRef).
				OnDismiss(func(*Cx) { popOpen = false }).
				Content(Button("pop-btn", "Inside pop").OnClick(func(*Cx) { popOpen = false })))
		}
		col := Div().ID("root").Column().Gap(8).Padding(8).
			FontSize(inhFontSize).LineHeight(inhLineHeight).Child(
			Button("before", "Before").Height(28).OnClick(func(*Cx) {}),
			tb,
		)
		if !wrappedInToolbar {
			col.Child(Div().ID("outside-wrap").Row().Child(Embed(wrapped)))
		}
		col.Child(Button("after", fmt.Sprintf("After %d", outsideTick)).OnClick(func(*Cx) { outsideTick++ }))
		return col
	})

	h := NewHeadless(root, HeadlessOptions{Width: 640, Height: 360, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	var roves, clips, dynOverflows, popOpens, reuses, paths int
	var styleMuts, contentMuts, forEachMuts, dialogOpens, selectOpens, composings, resizes int
	for step := range steps {
		var reusedBefore, pathBefore int
		h.do(func() {
			reusedBefore = h.w.reusedViews
			pathBefore = h.w.pathViews
		})
		switch rng.Intn(16) {
		case 0:
			update(h, root, func() { vertical = !vertical })
		case 1:
			update(h, root, func() {
				clipWidth = []float32{0, 68, 160}[rng.Intn(3)]
				if clipWidth > 0 {
					clips++
				}
			})
		case 2:
			update(h, root, func() {
				switch rng.Intn(6) {
				case 0:
					disabled = !disabled
				case 1:
					hasOverflow = !hasOverflow
				case 2:
					bold = !bold
				case 3:
					wrappedInToolbar = !wrappedInToolbar
				case 4:
					longLabel = !longLabel
				case 5:
					itemDisabled = !itemDisabled
				}
			})
		case 3:
			update(h, leafView, func() { leafTick++ })
		case 4:
			update(h, root, func() { outsideTick++ })
		case 5:
			update(h, root, func() { popOpen = !popOpen })
			if popOpen {
				popOpens++
			}
		case 6:
			if h.Focused() == "" {
				h.Focus("root/tb/bold")
			}
			keys := [...]string{"tab", "shift-tab", "left", "right", "up", "down", "home", "end"}
			_ = h.Press(keys[rng.Intn(len(keys))])
			roves++
		case 7:
			h.do(func() {
				d := h.w.resolvedDirection()
				if d == LayoutDirectionRightToLeft {
					h.Window().SetLayoutDirection(LayoutDirectionLeftToRight)
				} else {
					h.Window().SetLayoutDirection(LayoutDirectionRightToLeft)
				}
			})
		case 8:
			update(h, root, func() {
				clipWidth = 0
				dynHostW = []float32{620, 240, 150, 96}[rng.Intn(4)]
			})
			if h.Find("root/tb/overflow") != nil {
				dynOverflows++
			}
		case 9:
			if h.Find("root/tb/overflow") != nil && !dlgOpen && !disabled {
				_ = h.Click("root/tb/overflow")
				// Move parked cursor off the bar/popup area (see corner-radii) so HoverStyle
				// font resize never oscillates an open Popover under a stale click coordinate.
				h.HoverAt(1, 1)
			}
			// Immediately widen in some steps to cover open-overflow-menu auto-close & focus return.
			if rng.Intn(2) == 0 {
				update(h, root, func() {
					clipWidth = 0
					dynHostW = 620
				})
			}
		case 10:
			update(h, root, func() {
				inhFontSize = []float32{14, 20}[rng.Intn(2)]
				inhLineHeight = []float32{1, 2.5}[rng.Intn(2)]
				if rng.Intn(2) == 0 {
					itemDisabled = !itemDisabled
				}
			})
			if !dlgOpen {
				if tb := h.Find("root/tb"); tb != nil && rng.Intn(2) == 0 {
					h.HoverAt(tb.Bounds[0]+2, tb.Bounds[1]+2)
				} else {
					h.LeaveWindow()
				}
			}
			styleMuts++
		case 11:
			update(h, root, func() {
				memoTick++
				richLong = !richLong
				showBadge = !showBadge
			})
			contentMuts++
		case 12:
			h.do(func() {
				if feModel.Len() > 1 && rng.Intn(2) == 0 {
					feModel.Remove(0, 1)
				} else {
					feModel.Append(fmt.Sprintf("f%d", feSeq))
					feSeq++
				}
			})
			forEachMuts++
		case 13:
			update(h, root, func() { dlgOpen = !dlgOpen })
			if dlgOpen {
				dialogOpens++
			}
		case 14:
			// Clear modal dialog if needed so Select / TextField can receive pointer and IME events reliably.
			if dlgOpen {
				update(h, root, func() { dlgOpen = false })
			}
			if disabled {
				update(h, root, func() { disabled = false })
			}
			if rng.Intn(2) == 0 {
				if h.Find("root/tb/tb-sel/options") != nil {
					_ = h.Press("escape")
				} else {
					if h.Find("root/tb/tb-sel") == nil {
						update(h, root, func() {
							clipWidth = 0
							dynHostW = 620
						})
					}
					if h.Find("root/tb/tb-sel") != nil && h.Click("root/tb/tb-sel") == nil {
						selectOpens++
						h.HoverAt(1, 1)
					}
				}
			} else {
				var active bool
				h.do(func() { active = h.w.composing })
				if active {
					h.do(func() { h.w.preeditInput("", 0) })
				} else {
					if h.Find("root/tb/tb-tf") == nil {
						update(h, root, func() {
							clipWidth = 0
							dynHostW = 620
						})
					}
					if h.Find("root/tb/tb-tf") != nil {
						h.Focus("root/tb/tb-tf")
						h.do(func() { h.w.preeditInput("ni", 2) })
						composings++
					}
				}
			}
		case 15:
			winW := []float32{640, 260, 160, 120}[rng.Intn(4)]
			update(h, root, func() {
				vertical = false
				clipWidth = 0
				dynHostW = 0
			})
			h.Resize(winW, 360, 1)
			resizes++
		}

		var slotErr, hitErr error
		h.do(func() {
			if h.w.reusedViews > reusedBefore {
				reuses++
			}
			if h.w.pathViews > pathBefore {
				paths++
			}
			slotErr = checkSlots(h.w)
			if slotErr == nil && !popOpen && !dlgOpen && h.w.presented != nil &&
				h.w.presented.byID.get("root/tb/overflow/menu") == nil &&
				h.w.presented.byID.get("root/tb/tb-sel/options") == nil {
				hitErr = checkHitIndex(h.w.presented, rand.New(rand.NewSource(seed*1000+int64(step))))
			}
		})
		if slotErr != nil {
			t.Fatalf("seed %d step %d: %v", seed, step, slotErr)
		}
		if hitErr != nil {
			t.Fatalf("seed %d step %d: %v", seed, step, hitErr)
		}
		for _, err := range h.Errors() {
			if strings.Contains(err.Error(), "incremental verification") || strings.Contains(err.Error(), "internal:") {
				t.Fatalf("seed %d step %d: %v", seed, step, err)
			}
		}
	}
	if roves == 0 || clips == 0 || dynOverflows == 0 || popOpens == 0 || reuses == 0 || paths == 0 ||
		styleMuts == 0 || contentMuts == 0 || forEachMuts == 0 || dialogOpens == 0 || selectOpens == 0 || composings == 0 || resizes == 0 {
		t.Fatalf("seed %d incomplete toolbar fuzz coverage: roves=%d clips=%d dynOverflows=%d popOpens=%d reuses=%d paths=%d style=%d content=%d forEach=%d dlg=%d sel=%d comp=%d resizes=%d",
			seed, roves, clips, dynOverflows, popOpens, reuses, paths, styleMuts, contentMuts, forEachMuts, dialogOpens, selectOpens, composings, resizes)
	}
}

func TestIncrementalRandomSheets(t *testing.T) {
	t.Parallel()
	runIncrementalSeeds(t, 20261130, testIncrementalRandomSheets)
}

func testIncrementalRandomSheets(t *testing.T, seed int64) {
	testIncrementalRandomSheetsWithSteps(t, seed, incrementalSteps(t, 500))
}

func testIncrementalRandomSheetsWithSteps(t *testing.T, seed int64, steps int) {
	rng := rand.New(rand.NewSource(seed))

	var tOpen, tInPop Ref
	open := false
	useOpenAttr := false
	sheetHidden := false
	edge := SheetEdgeStart
	modal := true
	hasBackdropSet := false
	dismissOnBackdrop := true
	dismissOnEscape := true
	focusOnOpen := true
	withTrigger := true
	hasTitle := true
	showCloseSet := false
	showCloseVal := true
	hasHeader := false
	hasFooter := false
	customPad := false
	contentMode := 0 // 0=interactive + nested controls, 1=static text, 2=nil cleared
	sizeMode := 0    // 0=default, 1=fixed 180, 2=clamped Size(480)+Min(140)+Max(240)
	dirOverride := LayoutDirectionAutomatic
	inPopOpen := false
	selIdx := 0
	panelTick := 0
	outsideTick := 0
	stableCounter := 0
	sheetInput := "sheet"
	winW, winH := float32(480), float32(420)
	motionIdx := 0
	motionModesList := [...]platform.MotionMode{platform.MotionFull, platform.MotionWithoutMovement, platform.MotionInstant}

	outside := newView(func(*Cx) Element {
		return Button("tick", fmt.Sprintf("Tick %d", outsideTick)).OnClick(func(*Cx) { outsideTick++ })
	})
	panel := newView(func(*Cx) Element {
		col := Div().ID("panel").Column().Gap(4).Child(
			Text(fmt.Sprintf("panel %d", panelTick)).ID("cnt"),
			Button("in-trig", "Nested Pop").Ref(&tInPop).OnClick(func(*Cx) { inPopOpen = !inPopOpen }),
			Button("in-menu", "Menu").Menu(
				MenuItem{ID: "m1", Title: "One", OnSelect: func(*Cx) { panelTick++ }},
				MenuItem{ID: "m2", Title: "Two", OnSelect: func(*Cx) { panelTick++ }},
			),
			SelectStrings("in-sel", []string{"Alpha", "Beta", "Gamma"}).SelectedKey([]string{"Alpha", "Beta", "Gamma"}[selIdx]).
				OnSelect(func(_ *Cx, _ string, item string) {
					selIdx = slices.Index([]string{"Alpha", "Beta", "Gamma"}, item)
				}),
			TextField("in-edit", sheetInput).OnChange(func(_ *Cx, s string) { sheetInput = s }),
		)
		if inPopOpen {
			col.Child(Popover("in-pop").Label("Inner").Trigger(&tInPop).FocusOnOpen(true).
				OnDismiss(func(*Cx) { inPopOpen = false }).
				Content(Button("in-pop-ok", "OK").OnClick(func(*Cx) { inPopOpen = false })))
		}
		for i := range 8 {
			col.Child(Button(fmt.Sprintf("item-%d", i), fmt.Sprintf("Item %d", i)).Height(28))
		}
		return col
	})
	root := newView(func(*Cx) Element {
		_ = stableCounter
		decl := Div().ID("decl").Column().Gap(4).Child(
			Button("decl-a", "Decl A").OnClick(func(*Cx) {}),
		)
		if open || useOpenAttr {
			s := Sheet("sheet").Open(open).Hidden(sheetHidden).Edge(edge).Modal(modal).
				DismissOnEscape(dismissOnEscape).
				FocusOnOpen(focusOnOpen).
				OnDismiss(func(*Cx) {
					open = false
					inPopOpen = false
				})
			if hasBackdropSet {
				s.DismissOnBackdrop(dismissOnBackdrop)
			}
			if withTrigger {
				s.Trigger(&tOpen)
			}
			if hasTitle {
				s.Title("Panel")
			}
			if showCloseSet {
				s.ShowCloseButton(showCloseVal)
			}
			if hasHeader {
				s.Header(Text("Custom Header").ID("hdr-custom"))
			}
			if hasFooter {
				s.Footer(Button("apply", "Apply").OnClick(func(*Cx) { open = false; inPopOpen = false }))
			}
			if customPad {
				s.Padding(0)
			}
			switch sizeMode {
			case 1:
				s.Size(180)
			case 2:
				s.Size(480).MinSize(140).MaxSize(240)
			}
			if dirOverride != LayoutDirectionAutomatic {
				s.LayoutDirection(dirOverride)
			}
			switch contentMode {
			case 0:
				s.Child(Embed(panel))
			case 1:
				s.Child(Text("Static Sheet").ID("static-txt"))
			case 2:
				s.Child(nil)
			}
			decl.Child(s)
		}
		decl.Child(Button("decl-b", "Decl B").OnClick(func(*Cx) {}))

		return Div().ID("root").Column().Gap(6).Child(
			Button("before", "Before").OnClick(func(*Cx) {}),
			Button("trig", "Open Sheet").Ref(&tOpen).OnClick(func(*Cx) {
				open = !open
				sheetHidden = false
				if !open {
					inPopOpen = false
				}
			}),
			Embed(outside),
			decl,
			Button("main-btn", "Main Action").OnClick(func(*Cx) {}),
		)
	})

	h := NewHeadless(root, HeadlessOptions{Width: winW, Height: winH, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	var opens, closes, modals, nonModals, edgesMask, dirFlips, nestedOpens int
	var staticFallbacks, openFalseFrames, hiddenFrames, backdropCloses, escCloses int
	var stableReuses, pathRebuilds, rebuilds int
	wasVisible := false

	for step := range steps {
		var reusedBefore, pathBefore, rebuiltBefore int
		var outsideBefore uint64
		h.do(func() {
			reusedBefore = h.w.reusedViews
			pathBefore = h.w.pathViews
			rebuiltBefore = h.w.rebuiltViews
			if e := h.w.views[outside]; e != nil {
				outsideBefore = e.output
			}
		})

		op := rng.Intn(12)
		switch op {
		case 0: // Toggle sheet open state cleanly (clearing Hidden so open actually renders).
			update(h, root, func() {
				open = !open
				if open {
					sheetHidden = false
				} else {
					inPopOpen = false
				}
			})
		case 1: // Cycle logical edge.
			update(h, root, func() {
				edge = SheetEdge((int(edge) + 1 + rng.Intn(3)) % 4)
			})
		case 2: // Toggle modality, Open(false) / Hidden(true), backdrop/escape/trigger options.
			update(h, root, func() {
				switch rng.Intn(8) {
				case 0:
					modal = !modal
				case 1:
					useOpenAttr = !useOpenAttr
				case 2:
					sheetHidden = !sheetHidden
				case 3:
					hasBackdropSet = !hasBackdropSet
				case 4:
					hasBackdropSet = true
					dismissOnBackdrop = !dismissOnBackdrop
				case 5:
					dismissOnEscape = !dismissOnEscape
				case 6:
					focusOnOpen = !focusOnOpen
				case 7:
					withTrigger = !withTrigger
				}
			})
		case 3: // Vary content mode, header/close/footer/padding, size clamping, and Sheet direction override.
			update(h, root, func() {
				switch rng.Intn(9) {
				case 0:
					contentMode = (contentMode + 1 + rng.Intn(2)) % 3
					if contentMode != 0 {
						inPopOpen = false
					}
				case 1:
					hasTitle = !hasTitle
				case 2:
					showCloseSet = !showCloseSet
				case 3:
					showCloseSet = true
					showCloseVal = !showCloseVal
				case 4:
					hasHeader = !hasHeader
				case 5:
					hasFooter = !hasFooter
				case 6:
					customPad = !customPad
				case 7:
					sizeMode = (sizeMode + 1) % 3
				case 8:
					dirs := [...]LayoutDirection{LayoutDirectionAutomatic, LayoutDirectionLeftToRight, LayoutDirectionRightToLeft}
					dirOverride = dirs[(rng.Intn(len(dirs)))]
				}
			})
		case 4: // Open/toggle nested popup inside open sheet.
			update(h, root, func() {
				open = true
				sheetHidden = false
				contentMode = 0
				inPopOpen = !inPopOpen
			})
		case 5: // Mutate embedded panel inside sheet when visible, else mutate outside view.
			if open && !sheetHidden && contentMode == 0 {
				update(h, panel, func() { panelTick++ })
			} else {
				update(h, outside, func() { outsideTick++ })
			}
		case 6: // Mutate sibling outside view (drives pathRebuilds when open, stableReuses when closed).
			update(h, outside, func() { outsideTick++ })
		case 7: // No-op root rebuild (exercises keepView / element reuse).
			update(h, root, func() { stableCounter++ })
		case 8: // Resize viewport and flip window RTL direction.
			sizes := [...][2]float32{{280, 260}, {420, 360}, {640, 480}}
			sz := sizes[rng.Intn(len(sizes))]
			winW, winH = sz[0], sz[1]
			h.Resize(winW, winH, 1)
			h.do(func() {
				if h.w.resolvedDirection() == LayoutDirectionRightToLeft {
					h.Window().SetLayoutDirection(LayoutDirectionLeftToRight)
				} else {
					h.Window().SetLayoutDirection(LayoutDirectionRightToLeft)
				}
			})
			dirFlips++
		case 9: // Click either an outside backdrop point (when sheet visible) or an unblocked interactive target.
			var outsidePt Point
			var canOutside bool
			var target string
			h.do(func() {
				f := h.w.presented
				if sn := f.byID.get("root/decl/sheet"); sn != nil && !sn.hidden {
					candidates := []Point{
						{winW - 6, winH - 6},
						{6, winH - 6},
						{winW - 6, 6},
						{6, 6},
						{winW / 2, winH / 2},
					}
					for _, p := range candidates {
						if !sn.bounds.Contains(p) {
							outsidePt, canOutside = p, true
							break
						}
					}
				}
				var ids []string
				f.byID.each(func(id string, n *node) {
					if n.interactive() && !n.disabled && !n.hidden && !f.blocked(n) {
						ids = append(ids, id)
					}
				})
				if len(ids) > 0 {
					slices.Sort(ids)
					target = ids[rng.Intn(len(ids))]
				}
			})
			if canOutside && rng.Intn(2) == 0 {
				wasOpenBefore := open
				hasNested := inPopOpen || h.Find("root/decl/sheet/body/panel/in-sel/options") != nil || h.Find("root/decl/sheet/body/panel/in-menu/menu") != nil
				h.ClickAt(outsidePt.X, outsidePt.Y)
				if wasOpenBefore && !open && !hasNested {
					backdropCloses++
				}
			} else if target != "" {
				_ = h.Click(target)
			}
		case 10: // Keyboard navigation and Escape dismissal.
			wasOpenBefore := open
			hasNested := inPopOpen || h.Find("root/decl/sheet/body/panel/in-sel/options") != nil || h.Find("root/decl/sheet/body/panel/in-menu/menu") != nil
			keys := [...]string{"tab", "shift-tab", "escape", "enter", "space"}
			k := keys[rng.Intn(len(keys))]
			_ = h.Press(k)
			if k == "escape" && wasOpenBefore && !open && !hasNested {
				escCloses++
			}
		case 11: // Toggle reduced motion mode and advance clock for slide / scrim / ghostReturn frames.
			if rng.Intn(3) == 0 {
				motionIdx = (motionIdx + 1) % len(motionModesList)
				setTestMotionMode(h, motionModesList[motionIdx])
			}
			h.Advance(60 * time.Millisecond)
		}

		// Guarantee coverage of harder-to-hit states when step budget runs short (no artificial skipping, just triggers real mutations).
		visibleNow := open && !sheetHidden
		h.do(func() {
			if visibleNow && !wasVisible {
				opens++
			} else if !visibleNow && wasVisible {
				closes++
			}
			wasVisible = visibleNow
			if visibleNow {
				edgesMask |= 1 << uint(edge)
				if modal {
					modals++
				} else {
					nonModals++
				}
				if inPopOpen || h.w.presented.byID.get("root/decl/sheet/body/panel/in-sel/options") != nil || h.w.presented.byID.get("root/decl/sheet/body/panel/in-menu/menu") != nil {
					nestedOpens++
				}
				if sn := h.w.presented.byID.get("root/decl/sheet"); sn != nil && sn.focusable && !hasFocusableDescendant(sn) {
					staticFallbacks++
				}
			} else {
				if useOpenAttr && !open {
					openFalseFrames++
				}
				if open && sheetHidden {
					hiddenFrames++
				}
			}
			if h.w.reusedViews > reusedBefore {
				if e := h.w.views[outside]; e != nil && e.output == outsideBefore {
					stableReuses++
				}
			}
			if h.w.pathViews > pathBefore {
				pathRebuilds++
			}
			if h.w.rebuiltViews > rebuiltBefore {
				rebuilds++
			}
		})

		var slotErr, hitErr error
		h.do(func() {
			slotErr = checkSlots(h.w)
			if slotErr == nil && h.w.presented != nil {
				hitErr = checkHitIndex(h.w.presented, rand.New(rand.NewSource(seed*1000+int64(step))))
			}
		})
		if slotErr != nil {
			t.Fatalf("seed %d step %d: %v", seed, step, slotErr)
		}
		if hitErr != nil {
			t.Fatalf("seed %d step %d: %v", seed, step, hitErr)
		}
		for _, err := range h.Errors() {
			if strings.Contains(err.Error(), "incremental verification") || strings.Contains(err.Error(), "internal:") {
				t.Fatalf("seed %d step %d: verification failed: %v", seed, step, err)
			}
		}
	}

	if opens == 0 || closes == 0 || modals == 0 || nonModals == 0 || edgesMask != 0b1111 ||
		dirFlips == 0 || nestedOpens == 0 || staticFallbacks == 0 ||
		openFalseFrames == 0 || hiddenFrames == 0 ||
		stableReuses == 0 || pathRebuilds == 0 || rebuilds == 0 {
		t.Fatalf("seed %d incomplete sheet fuzz coverage: opens=%d closes=%d modals=%d nonModals=%d edges=%#x dirFlips=%d nested=%d static=%d openFalse=%d hidden=%d backdrop=%d esc=%d reuses=%d paths=%d rebuilds=%d",
			seed, opens, closes, modals, nonModals, edgesMask, dirFlips, nestedOpens, staticFallbacks,
			openFalseFrames, hiddenFrames, backdropCloses, escCloses, stableReuses, pathRebuilds, rebuilds)
	}
	t.Logf("sheet fuzz (%d steps): opens=%d closes=%d modals=%d nonModals=%d backdrop=%d esc=%d nested=%d static=%d reuses=%d paths=%d",
		steps, opens, closes, modals, nonModals, backdropCloses, escCloses, nestedOpens, staticFallbacks, stableReuses, pathRebuilds)
}

type fuzzWinStateComp struct {
	ComponentBase
	Observed
}

func (*fuzzWinStateComp) Build(cx *Cx) Element {
	return Text(cx.WindowState().String()).ID("obs-state")
}

type fuzzWinActiveComp struct {
	ComponentBase
	Observed
}

func (*fuzzWinActiveComp) Build(cx *Cx) Element {
	return Text(fmt.Sprintf("%v", cx.WindowActive())).ID("obs-active")
}

func TestIncrementalRandomWindowGeometry(t *testing.T) {
	t.Parallel()
	steps := incrementalSteps(t, 200)
	for _, seed := range append([]int64{1, 42, 20261130}, extraIncrementalSeeds(t)...) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			testIncrementalRandomWindowGeometryWithSteps(t, seed, steps)
		})
	}
}

func testIncrementalRandomWindowGeometryWithSteps(t *testing.T, seed int64, steps int) {
	rng := rand.New(rand.NewSource(seed))
	sim := &headlessTitleBar{
		right: []platform.WindowControl{platform.WindowControlMaximize, platform.WindowControlClose},
	}
	rootTick := 0
	stateView := newView(func(cx *Cx) Element {
		return Text(cx.WindowState().String()).ID("state-view")
	})
	activeView := newView(func(cx *Cx) Element {
		return Text(fmt.Sprintf("%v", cx.WindowActive())).ID("active-view")
	})
	sizeView := newView(func(cx *Cx) Element {
		sz := cx.WindowSize()
		return Text(fmt.Sprintf("%.0fx%.0f", sz.Width, sz.Height)).ID("size-view")
	})
	staticView := newView(func(cx *Cx) Element {
		return Text("static").ID("static-view")
	})
	var derivedSummary *Derived[string]
	var derivedColor *Derived[Color]
	root := newView(func(cx *Cx) Element {
		if derivedSummary == nil {
			stateSrc := cx.Window().WindowStateSource()
			activeSrc := cx.Window().WindowActiveSource()
			derivedSummary = Derive(func(at ReadContext) string {
				return fmt.Sprintf("%s:%v", stateSrc.Get(at), activeSrc.Get(at))
			})
			derivedColor = Derive(func(at ReadContext) Color {
				if activeSrc.Get(at) {
					return RGB(0x225588)
				}
				return RGB(0x777777)
			})
		}
		return Div().ID("root").Column().Gap(4).Child(
			Div().Row().Height(40).Child(Div().Grow(1), WindowControlsRight()),
			Text(fmt.Sprintf("tick:%d", rootTick)).ID("tick"),
			Embed(stateView),
			Embed(activeView),
			Embed(sizeView),
			Embed(staticView),
			TextFrom(derivedSummary).ID("derived-summary").TextColorFrom(derivedColor),
			Memo("memo-state", func(cx *Cx) Element {
				return Text(cx.WindowState().String()).ID("memo-state")
			}),
			Memo("memo-active", func(cx *Cx) Element {
				return Text(fmt.Sprintf("%v", cx.WindowActive())).ID("memo-active")
			}),
			Memo("memo-static", func(cx *Cx) Element {
				return Text("memo-static").ID("memo-static")
			}),
			&fuzzWinStateComp{},
			&fuzzWinActiveComp{},
		)
	})
	geomEvents := 0
	activeEvents := 0
	h := NewHeadless(root, HeadlessOptions{
		Width: 640, Height: 420,
		MinWidth: 320, MinHeight: 240, MaxWidth: 960, MaxHeight: 720,
		TitleBar: TitleBarOverlay, PlaceWindowControls: true,
		TitleBarArea: TitleBarArea{Height: 40}, titleBar: sim,
		verifyIncremental: true,
		OnGeometryChange:  func(*Cx) { geomEvents++ },
		OnActiveChange:    func(*Cx) { activeEvents++ },
	})
	defer h.Close()
	noErrors(t, h)

	var stateOps, activeOps, sizeOps, moveOps, keptStatic int
	for step := range steps {
		var staticBefore uint64
		h.do(func() {
			if e := h.w.views[staticView]; e != nil {
				staticBefore = e.output
			}
		})
		isGeomOnlyOp := false
		switch rng.Intn(10) {
		case 0:
			states := []WindowState{WindowStateNormal, WindowStateMaximized, WindowStateFullScreen, WindowStateMinimized}
			h.SetWindowState(states[rng.Intn(len(states))])
			stateOps++
			isGeomOnlyOp = true
		case 1:
			h.do(func() { h.Window().SetMaximized(rng.Intn(2) == 0) })
			stateOps++
			isGeomOnlyOp = true
		case 2:
			h.do(func() { h.Window().SetFullScreen(rng.Intn(2) == 0) })
			stateOps++
			isGeomOnlyOp = true
		case 3:
			h.do(func() { h.Window().ToggleMaximize() })
			stateOps++
			isGeomOnlyOp = true
		case 4:
			h.do(func() { h.Window().Minimize() })
			stateOps++
			isGeomOnlyOp = true
		case 5:
			h.do(func() { h.Window().Activate() })
			stateOps++
		case 6:
			h.SetWindowActive(rng.Intn(2) == 0)
			activeOps++
			isGeomOnlyOp = true
		case 7:
			w := float32(300 + rng.Intn(800))
			ht := float32(200 + rng.Intn(600))
			h.do(func() { h.Window().SetSize(Size{Width: w, Height: ht}) })
			sizeOps++
			isGeomOnlyOp = true
		case 8:
			if rng.Intn(2) == 0 {
				h.Resize(float32(360+rng.Intn(500)), float32(280+rng.Intn(380)), 1+float32(rng.Intn(2)))
			} else {
				h.do(func() { (*platformHandler)(h.w).Moved() })
			}
			moveOps++
			isGeomOnlyOp = true
		case 9:
			update(h, root, func() { rootTick++ })
		}

		var staticAfter uint64
		var slotErr error
		h.do(func() {
			if e := h.w.views[staticView]; e != nil {
				staticAfter = e.output
			}
			slotErr = checkSlots(h.w)
		})
		if isGeomOnlyOp && staticAfter == staticBefore {
			keptStatic++
		} else if isGeomOnlyOp && staticAfter != staticBefore {
			t.Fatalf("seed %d step %d: static view needlessly re-rendered on window geometry/active op", seed, step)
		}
		if slotErr != nil {
			t.Fatalf("seed %d step %d: %v", seed, step, slotErr)
		}
		noErrors(t, h)
	}
	if stateOps == 0 || activeOps == 0 || sizeOps == 0 || moveOps == 0 || keptStatic == 0 || geomEvents == 0 || activeEvents == 0 {
		t.Fatalf("seed %d incomplete window-geometry fuzz coverage: state=%d active=%d size=%d move=%d kept=%d geomEv=%d activeEv=%d",
			seed, stateOps, activeOps, sizeOps, moveOps, keptStatic, geomEvents, activeEvents)
	}
}

func testIncrementalExternalDnDWithSteps(t *testing.T, seed int64, steps int) {
	rng := rand.New(rand.NewSource(seed))
	var showAlt, disabled, modalOpen bool
	var drops, drags, leaves, reuses, paths int
	leaf := newView(func(cx *Cx) Element {
		return Div().ID("leaf").Height(40).
			DragOverStyle(func(s *Style) { s.Background(RGB(0x224466)) }).
			OnExternalDragOver(func(cx *Cx, e ExternalDropEvent) DropOperation {
				if e.Leave {
					return DropNone
				}
				return DropCopy
			}).
			OnExternalDrop(DataFormatFiles, func(cx *Cx, e ExternalDropEvent) bool {
				drops++
				return drops%2 == 1
			})
	})
	root := newView(func(cx *Cx) Element {
		col := Div().ID("root").Column().Padding(10).Gap(8).
			Child(Embed(leaf)).
			Child(Div().ID("zone").Height(50).Disabled(disabled).
				DragOverStyle(func(s *Style) { s.Border(2, RGB(0x00ff00)) }).
				OnExternalDrop(DataFormatFiles, func(cx *Cx, e ExternalDropEvent) bool {
					drops++
					return true
				}))
		if showAlt {
			col.Child(Div().ID("alt").Height(30).
				DragOverStyle(func(s *Style) { s.Background(RGB(0x883322)) }).
				OnExternalDrop(DataFormatFiles, func(cx *Cx, e ExternalDropEvent) bool {
					drops++
					return false
				}))
		}
		if modalOpen {
			col.Child(Dialog("dlg").Title("Busy").Confirm("OK", nil))
		}
		return col
	})

	h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 240, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	for step := range steps {
		var reusedBefore, pathBefore int
		h.do(func() {
			reusedBefore = h.w.reusedViews
			pathBefore = h.w.pathViews
		})
		switch rng.Intn(6) {
		case 0:
			update(h, root, func() { showAlt = !showAlt })
		case 1:
			update(h, root, func() { disabled = !disabled })
		case 2:
			update(h, root, func() { modalOpen = !modalOpen })
		case 3:
			x := float32(20 + rng.Intn(200))
			y := float32(15 + rng.Intn(130))
			h.DragExternalAt(x, y, DataFormatFiles, DropCopy)
			drags++
		case 4:
			h.LeaveExternalDrag()
			leaves++
		case 5:
			x := float32(20 + rng.Intn(200))
			y := float32(15 + rng.Intn(130))
			h.DropExternalAt(x, y, FilesPackage(LocalFile("/tmp/fuzz.txt")))
		}
		var slotErr error
		h.do(func() {
			if h.w.reusedViews > reusedBefore {
				reuses++
			}
			if h.w.pathViews > pathBefore {
				paths++
			}
			slotErr = checkSlots(h.w)
		})
		if slotErr != nil {
			t.Fatalf("seed %d step %d: %v", seed, step, slotErr)
		}
		for _, err := range h.Errors() {
			if strings.Contains(err.Error(), "incremental verification") || strings.Contains(err.Error(), "internal:") {
				t.Fatalf("seed %d step %d: %v", seed, step, err)
			}
		}
	}
	if drags == 0 || leaves == 0 || reuses == 0 || paths == 0 {
		t.Fatalf("seed %d incomplete external-dnd fuzz coverage: drags=%d leaves=%d reuses=%d paths=%d",
			seed, drags, leaves, reuses, paths)
	}
}

func TestIncrementalRandomParentWindowModality(t *testing.T) {
	t.Parallel()
	def := 80
	if testing.Short() {
		def = 30
	}
	steps := incrementalSteps(t, def)
	for _, seed := range append([]int64{1, 7}, extraIncrementalSeeds(t)...) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			testIncrementalParentWindowModalityWithSteps(t, seed, steps)
		})
	}
}

func testIncrementalParentWindowModalityWithSteps(t *testing.T, seed int64, steps int) {
	rng := rand.New(rand.NewSource(seed))
	var rootClicks, modalClicks int
	var popOpen bool
	var tfText = "seed"

	makeRoot := func(idPrefix string, clicks *int) View {
		return newView(func(cx *Cx) Element {
			col := Div().ID(idPrefix+"-root").Column().Width(360).Height(260).Child(
				Text(fmt.Sprintf("active:%v", cx.WindowActive())).ID(idPrefix+"-act"),
				Div().ID(idPrefix+"-btn").Width(100).Height(30).OnClick(func(*Cx) { *clicks++ }),
				TextField(idPrefix+"-tf", tfText).OnChange(func(_ *Cx, s string) { tfText = s }).Width(140).Height(28),
				WebView(idPrefix+"-wv").Width(180).Height(80),
			)
			if popOpen {
				col.Child(Popover(idPrefix + "-pop").AnchorRect(Rect{X: 10, Y: 40, Width: 100, Height: 30}).OnDismiss(func(*Cx) { popOpen = false }).Content(Text("Pop")))
			}
			return col
		})
	}

	h := NewHeadless(makeRoot("r0", &rootClicks), HeadlessOptions{
		Title: "Root0", Width: 360, Height: 260, verifyIncremental: true,
	})
	defer h.Close()
	h.Run(func(a *App) { a.SetQuitOnLastWindowClosed(false) })

	var peer *Window
	h.Run(func(a *App) {
		peer = a.OpenWindow(WindowOptions{Title: "Peer", Width: 320, Height: 220}, makeRoot("p0", &modalClicks))
		peer.rt.verifyIncremental = true
	})

	var opens, closes, hides, activates, blockedClicks int
	for step := range steps {
		switch rng.Intn(8) {
		case 0, 1:
			// Open a child or top-level window with random Kind / Modal / Hidden.
			h.do(func() {
				if len(h.app.windows) >= 7 {
					return
				}
				var parent *Window
				if rng.Intn(4) != 0 {
					parent = h.app.windows[rng.Intn(len(h.app.windows))].handle
				}
				kinds := []WindowKind{WindowKindRegular, WindowKindDialog, WindowKindUtility}
				kind := kinds[rng.Intn(len(kinds))]
				modal := WindowModalityNone
				switch rng.Intn(3) {
				case 1:
					if parent != nil {
						modal = WindowModalityWindow
					}
				case 2:
					modal = WindowModalityApplication
				}
				refuseClose := rng.Intn(4) == 0
				prefix := fmt.Sprintf("w%d", step)
				w := h.app.OpenWindow(WindowOptions{
					Title:  prefix,
					Width:  260,
					Height: 180,
					Parent: parent,
					Kind:   kind,
					Modal:  modal,
					Hidden: rng.Intn(5) == 0,
					OnCloseRequest: func(*Cx) bool {
						return !refuseClose
					},
				}, makeRoot(prefix, &modalClicks))
				w.rt.verifyIncremental = true
				opens++
			})
		case 2:
			// Hide or Activate a random window.
			h.do(func() {
				w := h.app.windows[rng.Intn(len(h.app.windows))]
				if rng.Intn(2) == 0 {
					w.handle.Hide()
					hides++
				} else {
					w.handle.Activate()
					activates++
				}
			})
		case 3:
			// Close or RequestClose a non-primary child window.
			h.do(func() {
				if len(h.app.windows) <= 2 {
					return
				}
				idx := 2 + rng.Intn(len(h.app.windows)-2)
				w := h.app.windows[idx]
				if rng.Intn(2) == 0 {
					w.handle.Close()
				} else if (*platformHandler)(w).CloseRequested() {
					w.closeRuntime()
				}
				closes++
			})
		case 4:
			// Toggle popover or trigger input on a random window (including blocked ones).
			h.do(func() {
				w := h.app.windows[rng.Intn(len(h.app.windows))]
				if w.presented == nil {
					return
				}
				if w.isModalBlocked() {
					beforeRoot, beforeMod := rootClicks, modalClicks
					w.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: 20, Y: 40, Clicks: 1})
					w.pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: 20, Y: 40, Clicks: 1})
					w.key(platform.KeyEvent{Down: true, Key: "a", Text: "a"})
					w.textInput("x")
					if op := w.externalDragMove(Point{X: 20, Y: 40}, DataFormatFiles, DropCopy); op != DropNone {
						t.Errorf("seed %d step %d: blocked externalDragMove = %v", seed, step, op)
					}
					if rootClicks != beforeRoot || modalClicks != beforeMod {
						t.Errorf("seed %d step %d: blocked click mutated counters", seed, step)
					}
					blockedClicks++
				} else {
					popOpen = !popOpen
					w.invalidate(w.root)
				}
			})
		case 5:
			// Exercise Window.Minimize / SetMaximized / ToggleMaximize constraints.
			h.do(func() {
				w := h.app.windows[rng.Intn(len(h.app.windows))]
				w.handle.Minimize()
				w.handle.SetMaximized(true)
				w.handle.ToggleMaximize()
			})
		case 6:
			// Simulate owned modal file panel toggle on a random window.
			h.do(func() {
				w := h.app.windows[rng.Intn(len(h.app.windows))]
				if w.modalFilePanels == 0 {
					w.modalFilePanels = 1
				} else {
					w.modalFilePanels = 0
				}
				h.app.syncModalState()
			})
		case 7:
			// SetWindowActive on random window.
			ws := h.Windows()
			target := ws[rng.Intn(len(ws))]
			target.SetWindowActive(rng.Intn(2) == 0)
		}

		// Verify invariants across all open windows after every step.
		h.do(func() {
			wantModalCount := 0
			wantOwnedFP := 0
			for _, w := range h.app.windows {
				if w.closed {
					t.Errorf("seed %d step %d: closed window still in app.windows: %s", seed, step, w.id)
				}
				if !w.hidden && w.modality != WindowModalityNone {
					wantModalCount++
				}
				if w.modalFilePanels > 0 {
					wantOwnedFP += w.modalFilePanels
				}
				blocked := w.isModalBlocked()
				if w.modalBlocked != blocked {
					t.Errorf("seed %d step %d: window %s modalBlocked=%v != isModalBlocked()=%v", seed, step, w.id, w.modalBlocked, blocked)
				}
				if blocked {
					for _, s := range w.lastHosts {
						if !s.Disabled || s.Focus {
							t.Errorf("seed %d step %d: blocked window %s has unblocked host spec %+v", seed, step, w.id, s)
						}
					}
				}
				if err := checkSlots(w); err != nil {
					t.Errorf("seed %d step %d: window %s slot error: %v", seed, step, w.id, err)
				}
			}
			if h.app.modalWindows != wantModalCount || h.app.ownedModalFilePanels != wantOwnedFP {
				t.Errorf("seed %d step %d: counter drift modal=%d/%d fp=%d/%d",
					seed, step, h.app.modalWindows, wantModalCount, h.app.ownedModalFilePanels, wantOwnedFP)
			}
		})
		for _, err := range h.Errors() {
			if strings.Contains(err.Error(), "incremental verification") || strings.Contains(err.Error(), "internal:") {
				t.Fatalf("seed %d step %d: %v", seed, step, err)
			}
		}
	}
	// Clean up simulated file panels before teardown.
	h.do(func() {
		for _, w := range h.app.windows {
			w.modalFilePanels = 0
		}
		h.app.syncModalState()
	})
	if opens == 0 || hides == 0 || activates == 0 || (closes == 0 && blockedClicks == 0) {
		t.Fatalf("seed %d incomplete modality fuzz coverage: opens=%d closes=%d hides=%d activates=%d blockedClicks=%d",
			seed, opens, closes, hides, activates, blockedClicks)
	}
}

func testIncrementalRandomCSSGridWithSteps(t *testing.T, seed int64, steps int, threaded bool) {
	rng := rand.New(rand.NewSource(seed))
	alignChoices := [...]Align{Start, Center, End, Stretch, Baseline}
	dirChoices := [...]LayoutDirection{LayoutDirectionAutomatic, LayoutDirectionLeftToRight, LayoutDirectionRightToLeft}

	trackMode := 0
	colCount := 3
	rowMode := 0
	autoRowMode := 0
	autoColMode := 0
	flow := GridAutoFlowRow
	justifyItems := Stretch
	alignItems := Baseline
	itemCol := -1 // -1 means GridColumnAuto
	itemRow := -1 // -1 means GridRowAuto
	itemColSpan := 1
	itemRowSpan := 1
	itemJustify := End
	itemAlign := Start
	dirMode := 0 // 0=Grid, 1=Row, 2=Column
	gridDir := LayoutDirectionAutomatic
	gridW := float32(620)
	gapX := float32(8)
	gapY := float32(6)
	tbSpan := 2
	tbLong := false
	tbClicks := 0
	gridTick := 0
	cellTick := 0
	extraOrder := []string{"e0", "e1", "e2"}
	extraCount := 2

	staticPeer := newView(func(*Cx) Element {
		return Div().ID("peer").Height(18).Shrink(0).Child(Text("static peer").ID("label"))
	})
	cellView := newView(func(*Cx) Element {
		return Div().ID("cell-view").Background(RGB(0xeef3f8)).Padding(2).Child(
			Text(fmt.Sprintf("Cell %d", cellTick)).ID("text").FontSize(12),
		)
	})
	gridView := newView(func(*Cx) Element {
		g := Grid().ID("grid-host").
			LayoutDirection(gridDir).
			Width(gridW).
			GapX(gapX).
			GapY(gapY).
			Shrink(0)
		switch dirMode {
		case 1:
			g.Row()
		case 2:
			g.Column()
		}
		switch trackMode {
		case 0:
			g.GridColumns(TrackMaxContent, TrackMinMax(TrackFixed(0), TrackFraction(1)), TrackFixed(64))
		case 1:
			g.GridColumnCount(colCount)
		case 2:
			g.GridColumns(TrackRepeat(2, TrackPercent(26)), TrackMinMax(TrackFixed(0), TrackFraction(1)))
		case 3:
			g.GridColumns(TrackRepeatAutoFill(TrackMinMax(TrackFixed(84), TrackFraction(1))))
		case 4:
			g.GridColumns(TrackRepeatAutoFit(TrackMinMax(TrackFixed(96), TrackFraction(1))))
		case 5:
			g.GridColumns(TrackMinContent, TrackFitContent(110), TrackMinMax(TrackFixed(0), TrackFraction(1)))
		}
		switch rowMode {
		case 0:
			g.GridRows()
		case 1:
			g.GridRows(TrackFixed(28), TrackAuto)
		case 2:
			g.GridRows(TrackRepeat(2, TrackMinMax(TrackFixed(22), TrackMaxContent)))
		}
		switch autoRowMode {
		case 0:
			g.GridAutoRows(TrackAuto)
		case 1:
			g.GridAutoRows(TrackFixed(24))
		case 2:
			g.GridAutoRows(TrackMinMax(TrackFixed(20), TrackMaxContent))
		}
		switch autoColMode {
		case 0:
			g.GridAutoColumns(TrackAuto)
		case 1:
			g.GridAutoColumns(TrackFixed(72))
		case 2:
			g.GridAutoColumns(TrackPercent(25))
		}
		g.GridAutoFlow(flow).JustifyItems(justifyItems).AlignItems(alignItems)

		first := Text(fmt.Sprintf("Small %d", gridTick%5)).ID("first").FontSize(11).
			JustifySelf(itemJustify).AlignSelf(itemAlign)
		if itemCol >= 0 {
			first.GridColumn(itemCol)
		} else {
			// Exercise overriding an explicit line back to auto.
			first.GridColumn(1).GridColumnAuto()
		}
		if itemRow >= 0 {
			first.GridRow(itemRow)
		} else {
			first.GridRow(1).GridRowAuto()
		}
		if itemColSpan > 1 {
			first.GridColumnSpan(itemColSpan)
		}
		if itemRowSpan > 1 {
			first.GridRowSpan(itemRowSpan)
		}

		large := Text("Baseline Large").ID("large").FontSize(17).Bold().JustifySelf(Start)

		memoCell := Div().ID("memo-cell").Child(
			Memo("grid-memo", func(*Cx) Element {
				return Div().ID("box").Background(RGB(0xdde6f2)).Padding(2).Child(Text("Memo cell").ID("label"))
			}),
		)

		openLabel := "Open"
		exportLabel := "Export"
		if tbLong {
			openLabel = "Open Workspace"
			exportLabel = "Export Package"
		}
		tb := Toolbar("grid-tb").Label("Grid Actions").
			GridColumnSpan(tbSpan).
			Child(
				Button("open", openLabel).OnClick(func(*Cx) { tbClicks++ }),
				Button("save", "Save").OnClick(func(*Cx) { tbClicks++ }),
				Button("export", exportLabel).OnClick(func(*Cx) { tbClicks++ }),
				Button("share", "Share").OnClick(func(*Cx) { tbClicks++ }),
				Button("settings", "Settings").OnClick(func(*Cx) { tbClicks++ }),
			)

		g.Child(first, large, Embed(cellView), memoCell, tb)
		for i := range extraCount {
			key := extraOrder[i]
			g.Child(Div().ID("extra-" + key).Background(RGB(0xf4f4f4)).Padding(2).Child(Text("Item " + key)))
		}
		return g
	})
	root := newView(func(*Cx) Element {
		return Div().ID("root").Column().SizeFull().AlignItems(Start).Padding(8).Gap(6).Child(
			Embed(staticPeer),
			Embed(gridView),
		)
	})

	h := NewHeadless(root, HeadlessOptions{Width: 720, Height: 420, ManualClock: true, verifyIncremental: true})
	var (
		exec *threadedRenderExecutor
		dev  *webgputest.Device
	)
	if threaded {
		dev = webgputest.New()
		dev.Strict = true
		dev.DiscardCalls = true
		h.do(func() {
			exec = newThreadedRenderExecutor(h.app, newWebGPUTestBackend(dev))
			h.app.executor = exec
			exec.registerWindow(h.w, platform.SurfaceTarget{Kind: platform.SurfaceMetalLayer})
			h.w.surfaceConfigPending = true
			h.w.markDirty()
		})
	}
	defer func() {
		if exec != nil {
			h.do(func() { exec.shutdown(nil) })
			if len(dev.Violations) != 0 {
				t.Errorf("css-grid webgputest Strict violations: %v", dev.Violations)
			}
		}
		h.Close()
	}()
	noErrors(t, h)

	var trackSeen [6]int
	var flowSeen [4]int
	var baselineSeen, rtlSeen, autoLineOverrides, dirToggles, tbOverflowSeen, tbExpandedSeen int
	trackSeen[trackMode]++
	flowSeen[flow]++

	for step := range steps {
		switch rng.Intn(10) {
		case 0:
			update(h, gridView, func() {
				dirMode = 0
				trackMode = rng.Intn(6)
				colCount = 1 + rng.Intn(4)
				gridTick++
				trackSeen[trackMode]++
			})
		case 1:
			update(h, gridView, func() {
				rowMode = rng.Intn(3)
				autoRowMode = rng.Intn(3)
				autoColMode = rng.Intn(3)
				gapX = float32(rng.Intn(13))
				gapY = float32(rng.Intn(11))
			})
		case 2:
			update(h, gridView, func() {
				flow = GridAutoFlow(rng.Intn(4))
				flowSeen[flow]++
			})
		case 3:
			update(h, gridView, func() {
				itemCol = rng.Intn(4) - 1
				itemRow = rng.Intn(3) - 1
				itemColSpan = 1 + rng.Intn(3)
				itemRowSpan = 1 + rng.Intn(2)
				if itemCol < 0 || itemRow < 0 {
					autoLineOverrides++
				}
			})
		case 4:
			update(h, gridView, func() {
				justifyItems = alignChoices[rng.Intn(len(alignChoices))]
				alignItems = alignChoices[rng.Intn(len(alignChoices))]
				itemJustify = alignChoices[rng.Intn(len(alignChoices))]
				itemAlign = alignChoices[rng.Intn(len(alignChoices))]
				if alignItems == Baseline || justifyItems == Baseline {
					baselineSeen++
				}
			})
		case 5:
			// Switch toolbar cell budget between narrow (overflow) and wide (expanded).
			update(h, gridView, func() {
				dirMode = 0
				if step%2 == 0 {
					trackMode = 0
					gridW = 260
					tbSpan = 1
					tbLong = true
				} else {
					trackMode = 0
					gridW = 660
					tbSpan = 2
					tbLong = false
				}
				trackSeen[trackMode]++
			})
		case 6:
			// Local child view invalidation exercises path rebuild while keeping peer/grid views.
			update(h, cellView, func() { cellTick++ })
		case 7:
			update(h, gridView, func() {
				extraCount = 1 + rng.Intn(len(extraOrder))
				slices.Reverse(extraOrder)
			})
		case 8:
			update(h, gridView, func() {
				gridDir = dirChoices[rng.Intn(len(dirChoices))]
				if gridDir == LayoutDirectionRightToLeft {
					rtlSeen++
				}
			})
			h.Resize(float32(520+rng.Intn(260)), float32(340+rng.Intn(160)), []float32{1, 1.5, 2}[rng.Intn(3)])
		case 9:
			update(h, gridView, func() {
				if dirMode == 0 {
					dirMode = 1 + rng.Intn(2)
				} else {
					dirMode = 0
				}
				dirToggles++
			})
		}

		noErrors(t, h)
		if h.Find("root/grid-host/grid-tb/overflow") != nil {
			tbOverflowSeen++
		} else if h.Find("root/grid-host/grid-tb/open") != nil {
			tbExpandedSeen++
		}
		var slotErr error
		h.do(func() {
			if slotErr = checkSlots(h.w); slotErr == nil {
				slotErr = checkHitIndex(h.w.presented, rand.New(rand.NewSource(seed*1000+int64(step))))
			}
		})
		if slotErr != nil {
			t.Fatalf("css-grid seed %d step %d: %v", seed, step, slotErr)
		}
	}

	var kept, paths, memos int
	var lastReceiptGen uint64
	if threaded {
		waitForCond(t, "css-grid threaded render receipt", 2*time.Second, func() bool {
			h.do(func() {
				exec.drainReceipts()
				lastReceiptGen = h.w.lastReceiptGen
			})
			return lastReceiptGen > 0
		})
	}
	h.do(func() {
		kept, paths, memos, lastReceiptGen = h.w.keptViews, h.w.pathViews, h.w.reusedElems, h.w.lastReceiptGen
	})
	t.Logf("css-grid threaded=%v seed=%d steps=%d tracks=%v flows=%v baseline=%d rtl=%d autoLine=%d dirToggle=%d tbOverflow=%d tbExpanded=%d kept=%d paths=%d memos=%d receiptGen=%d",
		threaded, seed, steps, trackSeen, flowSeen, baselineSeen, rtlSeen, autoLineOverrides, dirToggles, tbOverflowSeen, tbExpandedSeen, kept, paths, memos, lastReceiptGen)
	for i, n := range trackSeen {
		if n == 0 {
			t.Fatalf("css-grid track mode %d never executed", i)
		}
	}
	for i, n := range flowSeen {
		if n == 0 {
			t.Fatalf("css-grid auto-flow mode %d never executed", i)
		}
	}
	if baselineSeen == 0 || rtlSeen == 0 || autoLineOverrides == 0 || dirToggles == 0 ||
		tbOverflowSeen == 0 || tbExpandedSeen == 0 || kept == 0 || paths == 0 || memos == 0 {
		t.Fatalf("css-grid incomplete coverage: baseline=%d rtl=%d autoLine=%d dirToggle=%d tbOverflow=%d tbExpanded=%d kept=%d paths=%d memos=%d",
			baselineSeen, rtlSeen, autoLineOverrides, dirToggles, tbOverflowSeen, tbExpandedSeen, kept, paths, memos)
	}
	if threaded && lastReceiptGen == 0 {
		t.Fatal("css-grid threaded executor never delivered a render receipt")
	}
}

func testIncrementalRandomCornerRadiiWithSteps(t *testing.T, seed int64, steps int) {
	rng := rand.New(rand.NewSource(seed))
	inf := float32(math.Inf(1))
	nan := float32(math.NaN())
	vals := []float32{0, 4, 12, 30, 80, inf, -3, nan}
	pickR := func() float32 { return vals[rng.Intn(len(vals))] }

	type cardSpec struct {
		id          string
		dir         LayoutDirection
		radiusMode  int
		phys        [4]float32
		logical     [4]float32
		logicalMask uint8
		sizeMode    int // 0=fixed, 1=WidthAuto+HeightAuto, 2=MaxWidthNone+MaxHeightNone
		borderMode  int // 0=none, 1=uniform, 2=nonuniform
		overflow    bool
		shadow      bool
		hoverCorner bool
	}

	rootDir := LayoutDirectionLeftToRight
	cards := make([]cardSpec, 6)
	for i := range cards {
		cards[i] = cardSpec{id: fmt.Sprintf("c%d", i)}
	}
	stableRev := 0

	var stableView *viewFunc
	stableView = newView(func(*Cx) Element {
		return Div().ID("stable").Row().Gap(4).Child(
			Div().ID("s0").Size(24).Background(RGB(0xdddddd)).RadiusTopStart(6).RadiusBottomEnd(6),
			Div().ID("s1").Size(24).Background(RGB(0xcccccc)).Radius(4).WidthAuto().MaxWidthNone(),
			Text(fmt.Sprintf("r%d", stableRev)),
		)
	})

	applyCardStyle := func(el *DivElement, sp cardSpec) {
		if sp.dir != LayoutDirectionAutomatic {
			el.LayoutDirection(sp.dir)
		}
		switch sp.radiusMode {
		case 0:
			el.Radius(sp.phys[0])
		case 1:
			el.RadiusTopLeft(sp.phys[0]).RadiusTopRight(sp.phys[1]).
				RadiusBottomRight(sp.phys[2]).RadiusBottomLeft(sp.phys[3])
		case 2:
			el.Radius(sp.phys[0])
		}
		if sp.logicalMask&1 != 0 {
			el.RadiusTopStart(sp.logical[0])
		}
		if sp.logicalMask&2 != 0 {
			el.RadiusTopEnd(sp.logical[1])
		}
		if sp.logicalMask&4 != 0 {
			el.RadiusBottomEnd(sp.logical[2])
		}
		if sp.logicalMask&8 != 0 {
			el.RadiusBottomStart(sp.logical[3])
		}
		switch sp.sizeMode {
		case 0:
			el.Width(64).Height(48).MaxWidth(60).MaxHeight(44)
		case 1:
			el.Width(64).Height(48).WidthAuto().HeightAuto()
		case 2:
			el.Width(72).Height(52).MaxWidth(40).MaxHeight(30).MaxWidthNone().MaxHeightNone()
		}
		switch sp.borderMode {
		case 1:
			el.Border(3, RGB(0xcc3333))
		case 2:
			el.BorderColor(RGB(0x3333cc)).BorderTopWidth(1).BorderEndWidth(4).BorderBottomWidth(2).BorderStartWidth(6)
		}
		if sp.overflow {
			el.OverflowHidden()
		}
		if sp.shadow {
			el.Shadow(shadowSmPreset)
		}
		if sp.hoverCorner {
			r := sp.phys[1]
			el.HoverStyle(func(s *Style) { s.RadiusTopEnd(r).Background(RGB(0x557799)) })
		}
	}

	root := newView(func(*Cx) Element {
		wrap := Div().ID("root").LayoutDirection(rootDir).Column().Gap(6).Padding(6).Child(Embed(stableView))
		row := Div().ID("cards").Row().FlexWrap().Gap(6)
		for _, sp := range cards {
			card := Div().ID(sp.id).Background(RGB(0x336699)).Child(
				Div().ID("inner").Size(32).Background(RGB(0x88bb88)),
			)
			applyCardStyle(card, sp)
			row.Child(card)
		}
		// Include a Tabs bar exercising WidthAuto vs MaxWidthNone on default MaxWidth(220).
		tabMode := cards[0].sizeMode
		tabs := Tabs("tabs", "a").Add(Tab("a", "Long Tab Label Exercising Auto And None Limits")).
			TabStyle(PartStyle{Base: func(s *Style) {
				if tabMode == 1 {
					s.WidthAuto()
				} else if tabMode == 2 {
					s.MaxWidthNone()
				}
			}})
		return wrap.Child(row, tabs)
	})

	h := NewHeadless(root, HeadlessOptions{Width: 420, Height: 300, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	var rtlSeen, logicalSeen, autoSeen, noneSeen, hoverSeen int
	for step := range steps {
		op := rng.Intn(6)
		switch op {
		case 0: // toggle root direction
			update(h, root, func() {
				if rootDir == LayoutDirectionLeftToRight {
					rootDir = LayoutDirectionRightToLeft
					rtlSeen++
				} else {
					rootDir = LayoutDirectionLeftToRight
				}
			})
		case 1, 2, 3: // mutate a card's radii / size / border / overflow / shadow
			idx := rng.Intn(len(cards))
			update(h, root, func() {
				c := &cards[idx]
				c.dir = [3]LayoutDirection{LayoutDirectionAutomatic, LayoutDirectionLeftToRight, LayoutDirectionRightToLeft}[rng.Intn(3)]
				c.radiusMode = rng.Intn(3)
				c.phys = [4]float32{pickR(), pickR(), pickR(), pickR()}
				c.logical = [4]float32{pickR(), pickR(), pickR(), pickR()}
				c.logicalMask = uint8(rng.Intn(16))
				if c.logicalMask != 0 {
					logicalSeen++
				}
				c.sizeMode = rng.Intn(3)
				if c.sizeMode == 1 {
					autoSeen++
				} else if c.sizeMode == 2 {
					noneSeen++
				}
				c.borderMode = rng.Intn(3)
				c.overflow = rng.Intn(2) == 1
				c.shadow = rng.Intn(2) == 1
				c.hoverCorner = rng.Intn(2) == 1
			})
		case 4: // hover a card (exercises single-corner state style & hit testing)
			idx := rng.Intn(len(cards))
			id := fmt.Sprintf("root/cards/c%d", idx)
			if n := presentedNode(h, id); n != nil {
				// Hovering the geometric center is always strictly inside any
				// normalized rounded rect, exercising HoverStyle(RadiusTopEnd)
				// without inducing a 2-cycle commit/updateHover corner oscillation.
				p := Point{n.bounds.X + n.bounds.Width/2, n.bounds.Y + n.bounds.Height/2}
				h.HoverAt(p.X, p.Y)
				hoverSeen++
				var hitErr error
				h.do(func() {
					_ = h.w.presented.hitTest(Point{n.bounds.X + 1, n.bounds.Y + 1})
					hitErr = checkHitIndex(h.w.presented, rand.New(rand.NewSource(seed*1000+int64(step))))
				})
				if hitErr != nil {
					t.Fatalf("corner-radii seed %d step %d hitIndex: %v", seed, step, hitErr)
				}
				// Move pointer off the cards so subsequent RTL/size mutations do
				// not slide a HoverStyle-rounded corner underneath a parked cursor.
				h.HoverAt(1, 1)
			}
		case 5: // mutate stableView occasionally to alternate reuse and rebuild
			if rng.Intn(3) == 0 {
				update(h, stableView, func() { stableRev++ })
			} else {
				update(h, root, func() {})
			}
		}
		if errs := h.Errors(); len(errs) != 0 {
			t.Fatalf("corner-radii seed %d step %d: %v", seed, step, errs[0])
		}
	}
	var kept, memos int
	h.do(func() {
		kept, memos = h.w.keptViews, h.w.reusedElems
	})
	t.Logf("corner-radii seed=%d steps=%d rtl=%d logical=%d auto=%d none=%d hover=%d kept=%d memos=%d",
		seed, steps, rtlSeen, logicalSeen, autoSeen, noneSeen, hoverSeen, kept, memos)
	if rtlSeen == 0 || logicalSeen == 0 || autoSeen == 0 || noneSeen == 0 || hoverSeen == 0 || kept == 0 || memos == 0 {
		t.Fatalf("corner-radii incomplete coverage: rtl=%d logical=%d auto=%d none=%d hover=%d kept=%d memos=%d",
			rtlSeen, logicalSeen, autoSeen, noneSeen, hoverSeen, kept, memos)
	}
}

func testIncrementalRandomFontFamilyAndOverflowWrapWithSteps(t *testing.T, seed int64, steps int) {
	rng := rand.New(rand.NewSource(seed))
	wrapRNG := rand.New(rand.NewSource(seed + 101))

	wideDynTTF := renameTTFFamily(t, gomono.TTF, "FuzzFontDyn")
	narrowDynTTF := renameTTFFamily(t, goregular.TTF, "FuzzFontDyn")
	widePartialTTF := renameTTFFamily(t, gomono.TTF, "FuzzPartialFS")
	narrowPartialTTF := renameTTFFamily(t, goregular.TTF, "FuzzPartialFS")
	dynFam := FontFamilies("FuzzFontDyn", FontSansSerif)
	fsFam := FontFamilies("FuzzPartialFS", FontSansSerif)
	serifFam := FontFamilies(FontSerif, FontSansSerif)
	sansFam := FontFamilies(FontSansSerif)
	monoFam := FontFamilies(FontMonospace)

	zwjSample := strings.Repeat("\U0001F468\u200d\U0001F469\u200d\U0001F467\u200d\U0001F466e\u0301\u0327", 3)
	bidiSample := "\u2067שלוםשלום\u2069" + strings.Repeat("SuperLongBiDiToken", 2)
	longASCII := strings.Repeat("W", 24)
	texts := []string{longASCII, zwjSample, bidiSample, "alpha bravo charlie"}

	// Family mutation modes:
	// 0: omitted, 1: FontFamily{}, 2: FontSansSerif, 3: Mono(),
	// 4: Mono().FontFamily(custom), 5: FontFamily(custom).Mono(),
	// 6: Mono().FontFamily(FontFamily{}) roundtrip, 7: nested apply.
	const (
		famModeOmit = iota
		famModeZero
		famModeSans
		famModeMono
		famModeOrderMonoThenCustom
		famModeOrderCustomThenMono
		famModeRoundtripClear
		famModeNestedApply
		famModeCount
	)

	// Wrap modes decoupled from step % 3:
	// 0: omitted, 1: OverflowWrapNormal, 2: OverflowWrapAnywhere, 3: OverflowWrapBreakWord.
	const (
		wrapModeOmit = iota
		wrapModeNormal
		wrapModeAnywhere
		wrapModeBreakWord
		wrapModeCount
	)

	type counters struct {
		omittedFam, zeroReset, sansReset, monoFam, orderRev, roundtrip, nestedApply int
		wrapOmit, wrapNormal, wrapAnywhere, wrapBreakWord                           int
		partialFS                                                                   int
	}
	var cnt counters

	parentFamMode := famModeMono
	parentWrapMode := wrapModeAnywhere
	childFamMode := famModeOmit
	childWrapMode := wrapModeOmit
	spanFamMode := famModeMono
	boxWidth := float32(72)
	textIdx := 0
	stableRev := 0
	taText := longASCII
	edText := bidiSample
	measureMode := 0

	applyFamilyMode := func(s *Style, mode int, custom FontFamily) {
		switch mode {
		case famModeOmit:
		case famModeZero:
			s.FontFamily(FontFamily{})
		case famModeSans:
			s.FontFamily(sansFam)
		case famModeMono:
			s.Mono()
		case famModeOrderMonoThenCustom:
			s.Mono().FontFamily(custom)
		case famModeOrderCustomThenMono:
			s.FontFamily(custom).Mono()
		case famModeRoundtripClear:
			s.Mono().FontFamily(FontFamily{})
			if s.set[1]&sFontFamily != 0 || s.fontFamily != 0 {
				t.Errorf("roundtrip Mono().FontFamily(FontFamily{}) kept bit/id: %#x / %d", s.set[1], s.fontFamily)
			}
		case famModeNestedApply:
			var base, layer1, layer2 Style
			base.FontFamily(monoFam)
			layer1.FontFamily(custom).OverflowWrap(OverflowWrapBreakWord)
			layer2.Mono().FontFamily(FontFamily{}) // cleared bit must not clobber layer1
			layer1.apply(&layer2)
			base.apply(&layer1)
			s.apply(&base)
		}
	}

	applyWrapMode := func(s *Style, mode int) {
		switch mode {
		case wrapModeOmit:
		case wrapModeNormal:
			s.OverflowWrap(OverflowWrapNormal)
		case wrapModeAnywhere:
			s.OverflowWrap(OverflowWrapAnywhere)
		case wrapModeBreakWord:
			s.OverflowWrap(OverflowWrapBreakWord)
		}
	}

	var stableView *viewFunc
	stableView = newView(func(*Cx) Element {
		return Div().ID("stable").Column().Gap(2).Child(
			Text(fmt.Sprintf("rev%d iiiiii", stableRev)).ID("memo_text"),
			Toolbar("reused_tb").Vertical().Width(64).Height(70).Child(
				ToolbarItem(Button("pin", "Pin")).Pin(),
				ToolbarItem(Text(longASCII).ID("tok").Width(48)).Overflow(MenuItem{ID: "m", Title: "Tok"}),
			),
		)
	})

	root := newView(func(*Cx) Element {
		outer := Div().ID("root").Column().AlignItems(Start).Padding(4).Gap(4)
		applyFamilyMode(outer.styleRef(), parentFamMode, serifFam)
		applyWrapMode(outer.styleRef(), parentWrapMode)

		childBox := Div().ID("box").Column().Width(boxWidth).Gap(4)
		applyFamilyMode(childBox.styleRef(), childFamMode, dynFam)
		applyWrapMode(childBox.styleRef(), childWrapMode)

		span := Span("iiiiiiii").FontFamily(fsFam)
		if spanFamMode == famModeZero {
			span = Span("iiiiiiii").FontFamily(FontFamily{})
		} else if spanFamMode == famModeSans {
			span = Span("iiiiiiii").FontFamily(sansFam)
		} else if spanFamMode == famModeMono {
			span = Span("iiiiiiii").Mono()
		}

		txt := Text(texts[textIdx]).ID("txt").MinWidth(0)
		applyFamilyMode(txt.styleRef(), childFamMode, dynFam)
		applyWrapMode(txt.styleRef(), childWrapMode)

		// Change resolved text geometry while preserving IDs and text.
		if measureMode&1 != 0 {
			span = span.PaddingX(3).Italic()
		}
		rich := Rich(Span("pre "), span).ID("rich").MinWidth(0)
		ta := TextArea("ta", taText).Width(90).Rows(2).OnChange(func(_ *Cx, v string) { taText = v })
		ed := Editor("ed", edText).Width(90).Rows(1).MaxRows(3).OnChange(func(_ *Cx, v string) { edText = v })
		ed.Decorations(func(s string) []Decoration {
			if measureMode&2 != 0 {
				return []Decoration{Decorate(0, len(s)).Bold()}
			}
			return nil
		})
		applyWrapMode(ta.styleRef(), childWrapMode)

		tb := Toolbar("tb").Width(175).Child(
			ToolbarItem(Button("pin", "A")).Pin(),
			ToolbarItem(Rich(Span("p "), Span("iiiiiiii").FontFamily(sansFam).FontFamily(dynFam)).ID("tb_rich")).
				Overflow(MenuItem{ID: "tb_m", Title: "Rich"}),
		)
		childBox.Child(txt, rich, ta, ed, tb)

		zeroBox := Div().ID("zero").Column().Width(0).Child(
			Text("abcdefgh").ID("z").OverflowWrap(OverflowWrapAnywhere),
		)

		return outer.Child(childBox, zeroBox, Embed(stableView))
	})

	h := NewHeadless(root, HeadlessOptions{Width: 420, Height: 480, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	for step := range steps {
		switch step % 24 {
		case 3:
			h.Run(func(a *App) {
				if _, err := a.RegisterFont(wideDynTTF); err != nil {
					t.Error(err)
				}
			})
		case 9:
			h.Run(func(a *App) {
				if _, err := a.RegisterFont(narrowDynTTF); err != nil {
					t.Error(err)
				}
			})
		case 15:
			var fsErr error
			data := widePartialTTF
			if (step/24)%2 == 1 {
				data = narrowPartialTTF
			}
			f := fstest.MapFS{
				"fonts/ok.ttf":     {Data: data},
				"fonts/broken.ttf": {Data: []byte("not a font")},
			}
			h.Run(func(a *App) {
				_, fsErr = a.RegisterFontFS(f, "fonts/*.ttf")
			})
			if fsErr == nil || !strings.HasPrefix(fsErr.Error(), "ui: register font:") {
				t.Fatalf("step %d: expected partial RegisterFontFS error, got %v", step, fsErr)
			}
			cnt.partialFS++
		case 21:
			fams := [3]FontFamily{{}, sansFam, dynFam}
			pick := fams[rng.Intn(len(fams))]
			h.Run(func(a *App) {
				th := LightTheme()
				th.FontFamily = pick
				a.SetTheme(th)
			})
		}

		if rng.Intn(4) == 0 {
			update(h, stableView, func() { stableRev++ })
		} else {
			update(h, root, func() {
				parentFamMode = rng.Intn(famModeCount)
				childFamMode = rng.Intn(famModeCount)
				spanFamMode = rng.Intn(4)
				measureMode = step % 4
				// Decoupled wrap RNG ensures OverflowWrapNormal is hit reliably.
				parentWrapMode = wrapRNG.Intn(wrapModeCount)
				childWrapMode = wrapRNG.Intn(wrapModeCount)
				widths := [4]float32{0, 1, 24, 90}
				boxWidth = widths[rng.Intn(len(widths))]
				textIdx = rng.Intn(len(texts))

				for _, m := range [2]int{parentFamMode, childFamMode} {
					switch m {
					case famModeOmit:
						cnt.omittedFam++
					case famModeZero:
						cnt.zeroReset++
					case famModeSans:
						cnt.sansReset++
					case famModeMono:
						cnt.monoFam++
					case famModeOrderMonoThenCustom, famModeOrderCustomThenMono:
						cnt.orderRev++
					case famModeRoundtripClear:
						cnt.roundtrip++
					case famModeNestedApply:
						cnt.nestedApply++
					}
				}
				for _, w := range [2]int{parentWrapMode, childWrapMode} {
					switch w {
					case wrapModeOmit:
						cnt.wrapOmit++
					case wrapModeNormal:
						cnt.wrapNormal++
					case wrapModeAnywhere:
						cnt.wrapAnywhere++
					case wrapModeBreakWord:
						cnt.wrapBreakWord++
					}
				}
			})
		}
		h.Settle()
		if errs := h.Errors(); len(errs) != 0 {
			t.Fatalf("font-family-overflow-wrap seed %d step %d: %v", seed, step, errs[0])
		}
	}

	var kept, memos int
	h.do(func() {
		kept, memos = h.w.keptViews, h.w.reusedElems
	})
	t.Logf("font-family-overflow-wrap seed=%d steps=%d fam={omit:%d zero:%d sans:%d mono:%d rev:%d rt:%d apply:%d} wrap={omit:%d norm:%d any:%d bw:%d} partialFS=%d kept=%d memos=%d",
		seed, steps, cnt.omittedFam, cnt.zeroReset, cnt.sansReset, cnt.monoFam, cnt.orderRev, cnt.roundtrip, cnt.nestedApply,
		cnt.wrapOmit, cnt.wrapNormal, cnt.wrapAnywhere, cnt.wrapBreakWord, cnt.partialFS, kept, memos)
	if cnt.omittedFam == 0 || cnt.zeroReset == 0 || cnt.sansReset == 0 || cnt.monoFam == 0 ||
		cnt.orderRev == 0 || cnt.roundtrip == 0 || cnt.nestedApply == 0 ||
		cnt.wrapOmit == 0 || cnt.wrapNormal == 0 || cnt.wrapAnywhere == 0 || cnt.wrapBreakWord == 0 ||
		cnt.partialFS == 0 || kept == 0 || memos == 0 {
		t.Fatalf("font-family-overflow-wrap incomplete coverage: %+v kept=%d memos=%d", cnt, kept, memos)
	}
}

func testIncrementalRandomNumberFieldsWithSteps(t *testing.T, seed int64, steps int) {
	rng := rand.New(rand.NewSource(seed))
	locales := []Locale{
		{RegionalFormat: "en-US"},
		{RegionalFormat: "de-DE"},
		{RegionalFormat: "fr-FR"},
		{RegionalFormat: "hi-IN"},
		{RegionalFormat: "de-CH"},
		{RegionalFormat: "es-ES"},
		{RegionalFormat: "en-US", DecimalSeparator: ";", GroupingSeparator: "\u00a0"},
	}

	vals := [3]float64{1.5, 1234.5, 42}
	precs := [3]int{2, 2, -1}
	invalidFlag := false
	fieldErr := ""
	fieldLoc := locales[1]
	usePerFieldLoc := false
	stableRev := 0

	var stableView *viewFunc
	stableView = newView(func(*Cx) Element {
		return Div().ID("stable").Row().Gap(4).Child(
			Div().ID("s0").Size(24).Background(RGB(0xdddddd)).Child(Text("static")),
			Text(fmt.Sprintf("r%d", stableRev)),
		)
	})

	root := newView(func(*Cx) Element {
		nf0 := NumberField("nf0", vals[0]).Precision(precs[0]).Invalid(invalidFlag).Width(180).
			OnChange(func(_ *Cx, v float64) { vals[0] = v })
		nf1 := NumberField("nf1", vals[1]).Precision(precs[1]).Min(-1000).Max(100000).Width(180).
			OnChange(func(_ *Cx, v float64) { vals[1] = v })
		if usePerFieldLoc {
			nf1.Locale(fieldLoc)
		}
		nf2 := NumberField("nf2", vals[2]).Precision(precs[2]).Width(180).
			OnChange(func(_ *Cx, v float64) { vals[2] = v })
		return Div().ID("root").Column().Gap(6).Padding(6).Child(
			Embed(stableView),
			nf0,
			Field("Amount", nf1).Description("Numeric amount").Error(fieldErr),
			nf2,
			Button("blur", "Blur"),
		)
	})

	h := NewHeadless(root, HeadlessOptions{Width: 420, Height: 360, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	ids := [3]string{"root/nf0", "root/nf1", "root/nf2"}
	drafts := []string{"1,5", "1.234,5", "1,234.5", "1 234,5", "1’234.5", "12,34,567.8", "١٫٥", "１，５", "1;5", "bad", "2.75"}

	var localeSwitches, focusChanges, edits, commits int
	for step := range steps {
		switch rng.Intn(7) {
		case 0: // switch system locale
			loc := locales[rng.Intn(len(locales))]
			if rng.Intn(3) == 0 {
				loc = loc.WithRegionalFormat(locales[rng.Intn(len(locales))].RegionalFormat)
			}
			h.SetSystemLocale(loc)
			localeSwitches++
		case 1: // focus a NumberField or blur to button
			if rng.Intn(4) == 0 {
				h.Focus("root/blur")
			} else {
				h.Focus(ids[rng.Intn(len(ids))])
			}
			focusChanges++
		case 2: // edit focused or newly focused NumberField
			id := ids[rng.Intn(len(ids))]
			if h.Focused() != id {
				h.Focus(id)
				focusChanges++
			}
			if rng.Intn(3) == 0 {
				must(t, h.Press("mod-a"))
			}
			h.Type(drafts[rng.Intn(len(drafts))])
			edits++
		case 3: // commit or step
			id := ids[rng.Intn(len(ids))]
			if h.Focused() != id {
				h.Focus(id)
				focusChanges++
			}
			key := [...]string{"enter", "up", "down", "tab"}[rng.Intn(4)]
			must(t, h.Press(key))
			commits++
		case 4: // toggle Invalid, Field error, per-field Locale, Precision, or NaN
			update(h, root, func() {
				invalidFlag = rng.Intn(2) == 1
				if rng.Intn(2) == 1 {
					fieldErr = "Check value"
				} else {
					fieldErr = ""
				}
				usePerFieldLoc = rng.Intn(2) == 1
				fieldLoc = locales[rng.Intn(len(locales))]
				precs[0] = [...]int{-1, 0, 2, 3}[rng.Intn(4)]
				if rng.Intn(5) == 0 {
					vals[2] = math.NaN()
				} else if math.IsNaN(vals[2]) {
					vals[2] = 42
				}
			})
		case 5: // mutate stableView for element memo verification
			update(h, stableView, func() { stableRev++ })
		case 6: // rebuild root with unchanged stableView for view reuse verification
			update(h, root, func() {})
		}
		if errs := h.Errors(); len(errs) != 0 {
			t.Fatalf("numberfield seed %d step %d: %v", seed, step, errs[0])
		}
	}

	var kept, memos int
	h.do(func() {
		kept, memos = h.w.keptViews, h.w.reusedElems
	})
	t.Logf("numberfield seed=%d steps=%d localeSwitches=%d focus=%d edits=%d commits=%d kept=%d memos=%d",
		seed, steps, localeSwitches, focusChanges, edits, commits, kept, memos)
	if localeSwitches == 0 || focusChanges == 0 || edits == 0 || commits == 0 || kept == 0 || memos == 0 {
		t.Fatalf("numberfield incomplete coverage: locale=%d focus=%d edits=%d commits=%d kept=%d memos=%d",
			localeSwitches, focusChanges, edits, commits, kept, memos)
	}
}

func TestIncrementalAreaBlocksRandomChanges(t *testing.T) {
	seed := int64(2094)
	rng := rand.New(rand.NewSource(seed))
	doc := makeMixedBlocksDoc(94, 48)
	width := float32(220)
	fontSize := float32(14)
	decoEvery := 3
	editorMode := false
	steps := 160
	if testing.Short() {
		steps = 60
	}

	var root View
	root = newView(func(*Cx) Element {
		var field Element
		if editorMode {
			field = Editor("doc", doc).OnChange(func(_ *Cx, s string) { doc = s }).
				Decorations(func(s string) []Decoration {
					var out []Decoration
					bounds := text.GraphemeBoundaries(s)
					stride := max(6, len(bounds)/4)
					for idx := 0; idx+3 < len(bounds); idx += stride {
						if (idx/stride)%decoEvery == 0 {
							out = append(out, Decorate(bounds[idx], bounds[idx+3]).Bold())
						}
					}
					return out
				}).Rows(3).MaxRows(8).Width(width).FontSize(fontSize).LineHeight(1.25)
		} else {
			field = TextArea("doc", doc).OnChange(func(_ *Cx, s string) { doc = s }).
				Width(width).Height(160).FontSize(fontSize).LineHeight(1.25)
		}
		return Div().ID("root").Column().Child(field, Button("other", "Other"))
	})

	h := NewHeadless(root, HeadlessOptions{Width: 360, Height: 320, verifyIncremental: true})
	axPlat := &axWindow{}
	axSurf := &countingSurface{}
	h.do(func() {
		h.w.plat, h.w.surface = axPlat, axSurf
		h.w.markDirty()
		h.w.produceFrame(true)
	})
	defer func() {
		h.do(func() {
			h.w.plat, h.w.surface, h.w.needsFrame = nil, nil, false
		})
		h.Close()
	}()
	noErrors(t, h)

	const docID = "root/doc"
	h.Focus(docID)
	snippets := [...]string{"x", "中文", "\nnew line ", "ab\ncd", " אב ", ""}
	preedits := [...]string{"ni", "nihao", "拼", "pin yin", ""}
	moves := [...]string{"left", "right", "up", "down", "home", "end", "shift-right", "shift-down", "backspace", "delete", "enter", "mod-z", "mod-y"}
	var axUnfocused platform.UnfocusedText

	pickOffset := func(s string) int {
		bounds := text.GraphemeBoundaries(s)
		return bounds[rng.Intn(len(bounds))]
	}

	for step := range steps {
		op := rng.Intn(10)
		switch op {
		case 0, 1: // Typing / burst insertion
			if h.Focused() != docID {
				h.Focus(docID)
			}
			h.do(func() {
				h.w.preeditInput("", 0)
				if n := h.w.presented.byID.get(docID); n != nil {
					if ed := h.w.fieldEdit(n); ed != nil {
						p := pickOffset(ed.text)
						h.w.selectText(p, p)
					}
				}
			})
			ins := snippets[rng.Intn(len(snippets))]
			if ins != "" {
				h.Type(ins)
			}
		case 2: // Key movement / selection / deletion / undo / redo
			if h.Focused() != docID {
				h.Focus(docID)
			}
			must(t, h.Press(moves[rng.Intn(len(moves))]))
		case 3: // IME preedit cycle
			if h.Focused() != docID {
				h.Focus(docID)
			}
			pre := preedits[rng.Intn(len(preedits))]
			h.do(func() {
				caret := len(pre)
				if caret > 0 {
					caret = pickOffset(pre)
				}
				h.w.preeditInput(pre, caret)
			})
		case 4: // External prop update changing one paragraph or clearing/restoring
			h.do(func() { h.w.preeditInput("", 0) })
			update(h, root, func() {
				if rng.Intn(8) == 0 {
					doc = ""
				} else if doc == "" {
					doc = makeMixedBlocksDoc(uint64(step+1), 16)
				} else {
					parts := strings.Split(doc, "\n")
					idx := rng.Intn(len(parts))
					parts[idx] = parts[idx] + " ext" + strconv.Itoa(step)
					doc = strings.Join(parts, "\n")
				}
			})
		case 5: // Width resize (rebreak without reshape)
			update(h, root, func() {
				width = []float32{120, 180, 220, 280}[rng.Intn(4)]
			})
		case 6: // FontSize / Editor switch / decoration change
			h.do(func() { h.w.preeditInput("", 0) })
			update(h, root, func() {
				if rng.Intn(2) == 0 {
					editorMode = !editorMode
				}
				fontSize = []float32{12, 14, 16}[rng.Intn(3)]
				decoEvery = 2 + rng.Intn(3)
			})
		case 7: // Multi-edit single-frame burst crossing editDiffRingCap boundary
			if h.Focused() != docID {
				h.Focus(docID)
			}
			h.do(func() { h.w.preeditInput("", 0) })
			burst := editDiffRingCap + 2
			if rng.Intn(2) == 0 {
				burst = 3
			}
			h.do(func() {
				n := h.w.presented.byID.get(docID)
				if ed := h.w.fieldEdit(n); ed != nil {
					ed.record(editTyping)
					for k := range burst {
						p := pickOffset(ed.text)
						ed.replace(p, p, strconv.Itoa(k%10))
					}
					ed.caret = len(ed.text)
					ed.anchor = ed.caret
					h.w.fieldChanged(n, ed)
				}
			})
		case 8: // Scroll & focus toggle
			h.do(func() { h.w.preeditInput("", 0) })
			if rng.Intn(2) == 0 {
				h.Focus("root/other")
			} else {
				h.Focus(docID)
				must(t, h.Scroll(docID, float32(rng.Intn(120))))
			}
		case 9: // Accessibility TextLines / UnfocusedTextLines verification
			h.do(func() {
				if h.w.focus == docID {
					snap, ok := (*platformHandler)(h.w).TextLines(docID)
					if !ok || snap.LineCount() <= 0 {
						t.Fatalf("step %d: TextLines ok=%v count=%d", step, ok, snap.LineCount())
					}
					off := 0
					for li := range snap.LineCount() {
						ln := snap.Line(li)
						if ln.Start != off || ln.End < ln.Start {
							t.Fatalf("step %d: AX line %d span=[%d,%d) want start %d", step, li, ln.Start, ln.End, off)
						}
						off = ln.End
					}
					if off != len(snap.Text) {
						t.Fatalf("step %d: AX lines ended at %d, want %d", step, off, len(snap.Text))
					}
				} else {
					var ok bool
					axUnfocused, ok = (*platformHandler)(h.w).UnfocusedTextLines(docID, axUnfocused)
					if !ok || axUnfocused.Source == nil || axUnfocused.Source.Count <= 0 {
						t.Fatalf("step %d: UnfocusedTextLines ok=%v", step, ok)
					}
				}
			})
		}
		noErrors(t, h)
		assertAreaMatchesFreshBlocks(t, h, docID)
	}
}

func testIncrementalRandomRichInlineBoxWithSteps(t *testing.T, seed int64, steps int) {
	rng := rand.New(rand.NewSource(seed))
	var (
		boxWidth          = float32(180)
		padX              = float32(0)
		padY              = float32(0)
		borderW           = float32(0)
		radius            = float32(0)
		hasBg             = false
		hasBox2           = true
		truncate          = false
		maxLines          = 0
		overflowHid       = false
		privMode          = false
		bidiMode          = false
		hoverOn           = false
		memoRev           = 0
		tbPadX            = float32(4)
		clicks            = 0
		spanRoles         = []SpanRole{SpanRoleNone, SpanRoleCode, SpanRoleEmphasis, SpanRoleStrong, SpanRoleMark, SpanRoleInsertion, SpanRoleDeletion}
		roleIdx1          = 1
		roleIdx2          = 4
		linkRoleIdx       = 0
		explicitLabelMode = 0 // 0=unset, 1=custom, 2=""
		baseColor         = RGB(0x223344)
		hoverColor        = RGB(0xaa3322)
		boxColors         = []Color{RGB(0xffe082), RGB(0xdcedc8), RGB(0xbbdefb), RGBA(0xf44336, 0.25)}
		borderCols        = []Color{RGB(0xe65100), RGB(0x2e7d32), RGB(0x1565c0)}
		bgIdx, bdIdx      int
	)

	makeMemoSpans := func(rev int) []TextSpan {
		px := float32(0)
		if rev%2 == 1 {
			px = 6
		}
		return []TextSpan{
			Span("memo "),
			Span("chip").Background(boxColors[rev%len(boxColors)]).Border(float32(rev%3), borderCols[rev%len(borderCols)]).PaddingX(px).PaddingY(float32(rev % 4)).SemanticRole(spanRoles[rev%len(spanRoles)]),
		}
	}

	var memoView *viewFunc
	memoView = newView(func(*Cx) Element {
		return Div().ID("memo_box").Column().Child(
			Memo(memoRev, func(*Cx) Element {
				return Rich(makeMemoSpans(memoRev)...).ID("memo_rich")
			}),
		)
	})

	root := newView(func(*Cx) Element {
		p1 := Span("alpha bravo charlie delta")
		if bidiMode {
			p1 = Span("abc שלום def עולם 🚀")
		}
		if hasBg {
			p1 = p1.Background(boxColors[bgIdx])
		}
		if borderW > 0 {
			p1 = p1.Border(borderW, borderCols[bdIdx])
		}
		if radius != 0 {
			p1 = p1.Radius(radius)
		}
		if padX > 0 {
			p1 = p1.PaddingX(padX)
		}
		if padY > 0 {
			p1 = p1.PaddingY(padY)
		}
		p1 = p1.SemanticRole(spanRoles[roleIdx1])

		p2 := Span(" middle ").SemanticRole(spanRoles[roleIdx2])
		if hasBox2 {
			p2 = p2.Padding(3).Background(boxColors[(bgIdx+1)%len(boxColors)]).Border(1, borderCols[(bdIdx+1)%len(borderCols)]).Radius(float32(math.Inf(1)))
		}
		pLink := Span("link").Link(func(*Cx) { clicks++ }).Background(RGB(0xddeeff)).PaddingX(padX / 2).SemanticRole(spanRoles[linkRoleIdx])

		mainRich := Rich(Span("").SemanticRole(SpanRoleCode), p1, Span("\n"), p2, pLink).ID("main_rich").Selectable()
		switch explicitLabelMode {
		case 1:
			mainRich = mainRich.Label("Custom label override")
		case 2:
			mainRich = mainRich.Label("")
		}
		if truncate {
			mainRich = mainRich.Truncate()
		}
		if maxLines > 0 {
			mainRich = mainRich.MaxLines(maxLines)
		}
		if overflowHid {
			mainRich = mainRich.OverflowHidden().Height(36)
		}
		if privMode {
			mainRich = mainRich.Private()
		}

		hoverBox := Div().ID("hover_box").TextColor(baseColor).Transition(60 * time.Millisecond).Ease(Linear).
			HoverStyle(func(s *Style) { s.TextColor(hoverColor) }).
			Child(Rich(Span("hover "), Span("pill").Background(boxColors[bgIdx]).PaddingX(padX).PaddingY(padY)).ID("hover_rich"))

		tb := Toolbar("tb").Width(170).Child(
			ToolbarItem(Button("pin", "Pin")).Pin(),
			ToolbarItem(Rich(Span("tag"), Span("pad").PaddingX(tbPadX).Background(boxColors[0])).ID("tb_rich")).
				Overflow(MenuItem{ID: "ov", Title: "Tag"}),
		)

		scroller := Div().ID("scroller").Column().Width(boxWidth).Height(140).Gap(8).OverflowScroll().Child(
			Div().Height(20),
			mainRich,
			hoverBox,
			Rich(Span("offscreen pill").Background(boxColors[bgIdx]).PaddingX(padX).PaddingY(12)).ID("offscreen_rich"),
			Div().Height(220),
		)
		return Div().ID("root").Column().Padding(6).Gap(6).Child(tb, scroller, Embed(memoView))
	})

	h := NewHeadless(root, HeadlessOptions{Width: 420, Height: 480, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	for step := range steps {
		switch rng.Intn(10) {
		case 0: // Toggle PaddingX between 0 and positive (tests signature & resize cache transitions)
			update(h, root, func() {
				choices := []float32{0, 4, 8, 14}
				padX = choices[rng.Intn(len(choices))]
				tbPadX = choices[rng.Intn(len(choices))]
			})
		case 1: // Toggle Background / Border / Radius / PaddingY
			update(h, root, func() {
				hasBg = rng.Intn(2) == 0
				bgIdx = rng.Intn(len(boxColors))
				bdIdx = rng.Intn(len(borderCols))
				borderW = []float32{0, 1, 2}[rng.Intn(3)]
				radius = []float32{0, 4, 12, float32(math.Inf(1))}[rng.Intn(4)]
				padY = []float32{0, 2, 8}[rng.Intn(3)]
				hasBox2 = rng.Intn(2) == 0
			})
		case 2: // Width, Truncate, MaxLines, Bidi toggle
			update(h, root, func() {
				boxWidth = []float32{95, 140, 180, 260}[rng.Intn(4)]
				truncate = rng.Intn(2) == 0
				maxLines = []int{0, 1, 2}[rng.Intn(3)]
				bidiMode = rng.Intn(2) == 0
			})
		case 3: // OverflowHidden & Private toggles
			update(h, root, func() {
				overflowHid = rng.Intn(3) == 0
				privMode = rng.Intn(3) == 0
			})
		case 4: // Hover state repaint over cold spanBox
			hoverOn = !hoverOn
			h.do(func() {
				h.w.state("root/scroller/hover_box").setHovered(hoverOn)
				h.w.markPaintState("root/scroller/hover_box")
			})
			if hoverOn {
				h.Advance(30 * time.Millisecond)
			}
		case 5: // Scroll scroller to move main_rich and offscreen_rich across viewport cull boundary
			_ = h.Scroll("root/scroller", float32(rng.Intn(180)-90))
		case 6: // Memo key update (changing cold spanBox fields vs hit)
			if rng.Intn(2) == 0 {
				update(h, memoView, func() {
					memoRev++
				})
			}
		case 7: // Selectable pointer click & drag on main_rich
			h.do(func() {
				n := h.w.presented.byID.get("root/scroller/main_rich")
				if n == nil || n.hidden {
					return
				}
				cb := n.contentBox()
				p := Point{X: cb.X + min(cb.Width/2, 20), Y: cb.Y + 6}
				h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: p.X, Y: p.Y, Clicks: 1})
				h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: p.X + 28, Y: p.Y + 4, Clicks: 1})
				h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: p.X + 28, Y: p.Y + 4, Clicks: 1})
			})
		case 8: // Resize scale 1 <-> 2
			scale := float32(1 + rng.Intn(2))
			h.Resize(420, 480, scale)
		case 9: // Mutate SpanRole & explicit Label override
			update(h, root, func() {
				roleIdx1 = rng.Intn(len(spanRoles))
				roleIdx2 = rng.Intn(len(spanRoles))
				linkRoleIdx = rng.Intn(len(spanRoles))
				explicitLabelMode = rng.Intn(3)
			})
		}
		noErrors(t, h)
		var checkSemErr error
		h.do(func() {
			var verifyInline func(*SemNode, bool)
			verifyInline = func(sn *SemNode, redacted bool) {
				if checkSemErr != nil || sn == nil {
					return
				}
				if redacted && sn.Private && sn.InlineSemantics != nil {
					checkSemErr = fmt.Errorf("step %d: redacted node %q leaked InlineSemantics: %+v", step, sn.ID, sn.InlineSemantics)
					return
				}
				for _, sp := range sn.InlineSemantics {
					if sp.Start < 0 || sp.End <= sp.Start || sp.End > len(sn.Label) ||
						!utf8.RuneStart(sn.Label[sp.Start]) || (sp.End < len(sn.Label) && !utf8.RuneStart(sn.Label[sp.End])) ||
						!utf8.ValidString(sn.Label[sp.Start:sp.End]) {
						checkSemErr = fmt.Errorf("step %d: invalid InlineSemanticSpan %+v in label %q", step, sp, sn.Label)
						return
					}
				}
				for _, c := range sn.Children {
					verifyInline(c, redacted)
				}
			}
			verifyInline(h.w.presented.sem, false)
			verifyInline(h.w.presented.publicSem(), true)
			if mn := h.w.presented.sem.Find("root/scroller/main_rich"); mn != nil && explicitLabelMode > 0 && mn.InlineSemantics != nil {
				checkSemErr = fmt.Errorf("step %d: explicit Label kept InlineSemantics: %+v", step, mn.InlineSemantics)
			}
		})
		if checkSemErr != nil {
			t.Fatal(checkSemErr)
		}
	}
}

func TestIncrementalRandomTextRole(t *testing.T) {
	t.Parallel()
	steps := incrementalSteps(t, 200)
	for _, seed := range append([]int64{2026120801}, extraIncrementalSeeds(t)...) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			testIncrementalRandomTextRoleWithSteps(t, seed, steps)
		})
	}
}

func testIncrementalRandomTextRoleWithSteps(t *testing.T, seed int64, steps int) {
	rng := rand.New(rand.NewSource(seed))
	allRoles := []TextRole{
		TextRoleInherit, TextRoleDisplay, TextRoleTitleLarge, TextRoleTitle,
		TextRoleHeadline, TextRoleBodyStrong, TextRoleBody, TextRoleCaption,
	}

	const (
		modOmit = iota
		modRoleOnly
		modRoleThenWeight
		modWeightThenRole
		modFontSizeAndRole
		modInheritClear
		modCount
	)

	var parentMod, childMod, btnMod, secMod int
	var parentRoleIdx, childRoleIdx, btnRoleIdx, secRoleIdx, customTbRoleIdx int
	var tbWidth float32 = 160
	var themeIdx int
	var hoverActive bool
	var stableRev int

	applyMod := func(s *Style, mod int, r TextRole) {
		switch mod {
		case modOmit:
		case modRoleOnly:
			s.TextRole(r)
		case modRoleThenWeight:
			s.TextRole(r).FontWeight(Light)
		case modWeightThenRole:
			s.FontWeight(Light).TextRole(r)
		case modFontSizeAndRole:
			s.FontSize(21).LineHeight(1.4).TextRole(r)
		case modInheritClear:
			s.TextRole(TextRoleTitle).TextRole(TextRoleInherit)
		}
	}

	var stableView *viewFunc
	stableView = newView(func(*Cx) Element {
		return Div().ID("stable").Column().Gap(2).Child(
			Text(fmt.Sprintf("r%d", stableRev)).ID("stxt"),
		)
	})

	root := newView(func(*Cx) Element {
		outer := Div().ID("root").Column().AlignItems(Start).Padding(4).Gap(4)
		applyMod(outer.styleRef(), parentMod, allRoles[parentRoleIdx])

		childBox := Div().ID("box").Column().Gap(4)
		applyMod(childBox.styleRef(), childMod, allRoles[childRoleIdx])

		txt := Text("Role sample text").ID("txt")
		applyMod(txt.styleRef(), childMod, allRoles[childRoleIdx])
		txt.HoverStyle(func(s *Style) {
			if childMod == modInheritClear {
				s.TextRole(TextRoleInherit)
			} else {
				s.TextRole(allRoles[(childRoleIdx+1)%len(allRoles)])
			}
		})

		btn := Button("btn", "Action").HoverStyle(func(s *Style) {
			s.TextRole(allRoles[(btnRoleIdx+2)%len(allRoles)])
		})
		applyMod(btn.styleRef(), btnMod, allRoles[btnRoleIdx])

		sec := SectionHeader("Section").ID("sec")
		applyMod(sec.styleRef(), secMod, allRoles[secRoleIdx])

		tb := Toolbar("tb").Width(tbWidth).Child(
			ToolbarItem(Button("pin", "Ok")).Pin(),
			ToolbarItem(
				Div().ID("custom").Child(
					Text("WIDE").ID("tbtxt").TextRole(allRoles[customTbRoleIdx]),
				),
			).Overflow(MenuItem{ID: "tb_m", Title: "Wide"}),
		)

		childBox.Child(txt, btn, sec, tb)
		return outer.Child(childBox, Embed(stableView))
	})

	h := NewHeadless(root, HeadlessOptions{Width: 420, Height: 420, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	var seenInheritClear, seenThemeSwitch, seenHover, seenToolbar bool
	themeSizes := [3]float32{12, 14, 18}
	tbWidths := [3]float32{130, 175, 280}
	for step := range steps {
		switch step % 16 {
		case 5:
			themeIdx = rng.Intn(len(themeSizes))
			sz := themeSizes[themeIdx]
			h.Run(func(a *App) {
				th := LightTheme()
				th.FontSize = sz
				a.SetTheme(th)
			})
			seenThemeSwitch = true
		case 11:
			hoverActive = !hoverActive
			if hoverActive {
				// Park inside the top-left corner shared by all TextRole sizes so
				// HoverStyle shrinking txt never moves the pointer outside and
				// causes a 2-cycle commit/updateHover oscillation.
				b := windowBoundsOf(h, "root/box/txt")
				h.MoveAt(b.X+4, b.Y+4)
			} else {
				// Leave txt first so its unhover height stabilizes before measuring
				// and hovering btn; then park clear of elements whose bounds shift.
				h.MoveAt(418, 418)
				bb := windowBoundsOf(h, "root/box/btn")
				if bb.Width > 24 && bb.Height > 24 {
					h.MoveAt(bb.X+12, bb.Y+12)
					h.Settle()
					if errs := h.Errors(); len(errs) != 0 {
						t.Fatalf("text-role fuzz seed %d step %d btn hover: %v", seed, step, errs[0])
					}
					h.MoveAt(418, 418)
				}
			}
			seenHover = true
		}

		if rng.Intn(5) == 0 {
			update(h, stableView, func() { stableRev++ })
		} else {
			update(h, root, func() {
				parentMod = rng.Intn(modCount)
				childMod = rng.Intn(modCount)
				btnMod = rng.Intn(modCount)
				secMod = rng.Intn(modCount)
				parentRoleIdx = rng.Intn(len(allRoles))
				childRoleIdx = rng.Intn(len(allRoles))
				btnRoleIdx = rng.Intn(len(allRoles))
				secRoleIdx = rng.Intn(len(allRoles))
				customTbRoleIdx = rng.Intn(len(allRoles))
				tbWidth = tbWidths[rng.Intn(len(tbWidths))]
				if childMod == modInheritClear || parentMod == modInheritClear {
					seenInheritClear = true
				}
				seenToolbar = true
			})
		}
		h.Settle()
		if errs := h.Errors(); len(errs) != 0 {
			t.Fatalf("text-role fuzz seed %d step %d: %v", seed, step, errs[0])
		}
	}
	if !seenInheritClear || !seenThemeSwitch || !seenHover || !seenToolbar {
		t.Fatalf("text-role fuzz incomplete coverage: inheritClear=%v theme=%v hover=%v tb=%v",
			seenInheritClear, seenThemeSwitch, seenHover, seenToolbar)
	}
}

func testIncrementalCollectionFocusWithSteps(t *testing.T, seed int64, steps int) {
	rng := rand.New(rand.NewSource(seed))
	type colItem struct {
		key      string
		tall     bool
		hidden   bool
		disabled bool
		removed  bool
	}
	nextID := 0
	makeItems := func(prefix string, n int) []colItem {
		out := make([]colItem, n)
		for i := range n {
			nextID++
			out[i] = colItem{key: fmt.Sprintf("%s%d", prefix, nextID), tall: i%3 == 0}
		}
		return out
	}
	listItems := makeItems("l", 26)
	tableItems := makeItems("t", 26)
	treeItems := makeItems("n", 26)
	treeGroupOpen := true
	listVariable, listReverse, listFocusable := false, false, true
	tableFocusable, treeFocusable := true, true
	listSel, tableSel := 0, 0
	treeSel := ""
	siblingTick := 0

	sibling := newView(func(*Cx) Element {
		return Button("sibling", fmt.Sprintf("S%d", siblingTick)).OnClick(func(*Cx) { siblingTick++ })
	})
	var root View
	root = newView(func(*Cx) Element {
		rowBtn := func(it colItem) Element {
			if it.removed {
				return Text(it.key)
			}
			b := Button("btn", it.key).Hidden(it.hidden).Disabled(it.disabled)
			if listVariable && it.tall {
				b.Height(40)
			}
			return b
		}
		l := List("list", Slice(listItems, func(it colItem) string { return it.key }),
			func(_ *Cx, it colItem, _ int) Element { return rowBtn(it) }).
			Width(120).Height(96)
		if listVariable {
			l.EstimatedRowHeight(28)
		} else {
			l.RowHeight(24)
		}
		if listReverse {
			l.ColumnReverse()
		}
		if listFocusable {
			l.Selected(listSel).OnSelect(func(_ *Cx, i int) { listSel = i })
		}

		tbl := Table("tbl", Slice(tableItems, func(it colItem) string { return it.key }),
			Col("c", "Col", func(_ *Cx, it colItem, _ int) Element { return rowBtn(it) }).Width(100),
		).Width(120).Height(120).RowHeight(24)
		if tableFocusable {
			tbl.Selected(tableSel).OnSelect(func(_ *Cx, i int) { tableSel = i })
		}

		tr := Tree("tree", TreeOf([]string{"group"}, func(s string) string { return s }, func(s string) []string {
			if s == "group" {
				out := make([]string, len(treeItems))
				for i, it := range treeItems {
					out[i] = it.key
				}
				return out
			}
			return nil
		}), func(_ *Cx, key string) Element {
			if key == "group" {
				return Button("btn", "group")
			}
			for _, it := range treeItems {
				if it.key == key {
					return rowBtn(it)
				}
			}
			return Text(key)
		}).Width(120).Height(96).RowHeight(24).
			Expanded(func(k string) bool { return k == "group" && treeGroupOpen }).
			OnExpand(func(_ *Cx, k string, open bool) {
				if k == "group" {
					treeGroupOpen = open
				}
			})
		if treeFocusable {
			tr.Selected(treeSel).OnSelect(func(_ *Cx, k string) { treeSel = k })
		}

		return Div().ID("root").Row().Gap(6).Child(Embed(sibling), l, tbl, tr)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 420, Height: 220, ManualClock: true, verifyIncremental: true})
	defer h.Close()

	var offscreenPinSeen, scrollBackSeen, lostRecoverSeen, treeCollapseSeen, nonFocusableLossSeen, estimatedSeen int

	resetRowFlags := func(items []colItem) {
		for i := range items {
			items[i].hidden, items[i].disabled, items[i].removed = false, false, false
		}
	}

	pickCollection := func(which int) (colID string, items *[]colItem, focusable *bool, btnSuffix string, rowOffset int) {
		switch which {
		case 0:
			return "root/list", &listItems, &listFocusable, "/btn", 0
		case 1:
			return "root/tbl/rows", &tableItems, &tableFocusable, "/c/btn", 0
		default:
			return "root/tree", &treeItems, &treeFocusable, "/btn", 1
		}
	}

	findFocusedRow := func(colID string, items []colItem, btnSuffix string) int {
		f := h.Focused()
		prefix := colID + "/"
		if len(f) <= len(prefix) || f[:len(prefix)] != prefix {
			return -1
		}
		rest := f[len(prefix):]
		for i, it := range items {
			if rest == it.key+btnSuffix {
				return i
			}
		}
		return -1
	}

	for step := range steps {
		which := rng.Intn(3)
		colID, items, focusable, btnSuffix, rowOffset := pickCollection(which)
		if which == 2 && !treeGroupOpen {
			update(h, root, func() { treeGroupOpen = true })
		}

		switch rng.Intn(7) {
		case 0, 1: // Focus a visible or random row's control and scroll it far offscreen.
			idx := 1
			update(h, root, func() {
				if len(*items) < 12 {
					*items = append(*items, makeItems("add", 15)...)
				}
				resetRowFlags(*items)
				*focusable = true
				if rng.Intn(2) == 0 && len(*items) > 3 {
					idx = len(*items) - 2
				}
			})
			h.do(func() { (&Cx{w: h.w, view: root}).ScrollToIndex(colID, idx+rowOffset, ScrollOptions{}) })
			target := colID + "/" + (*items)[idx].key + btnSuffix
			h.Focus(target)
			if got := h.Focused(); got != target {
				t.Fatalf("step %d (%s): Focus(%q) = %q", step, colID, target, got)
			}
			far := len(*items) - 1 + rowOffset
			if idx > len(*items)/2 {
				far = 0
			}
			h.do(func() { (&Cx{w: h.w, view: root}).ScrollToIndex(colID, far, ScrollOptions{}) })
			if got := h.Focused(); got != target {
				t.Fatalf("step %d (%s): offscreen scroll dropped focus from %q to %q", step, colID, target, got)
			}
			if sem := h.Find(target); sem == nil || !sem.Focused {
				t.Fatalf("step %d: offscreen pinned %q missing from semantics", step, target)
			}
			var pinNode *node
			h.do(func() { pinNode = h.w.presented.byID.get(target) })
			if pinNode == nil || !pinNode.bounds.Intersect(pinNode.clip).Empty() {
				t.Fatalf("step %d: pinned target %q not clipped as expected: %v", step, target, pinNode)
			}
			offscreenPinSeen++
			if which == 0 && listVariable {
				estimatedSeen++
			}
		case 2: // Scroll back to the currently focused row if any.
			if idx := findFocusedRow(colID, *items, btnSuffix); idx >= 0 {
				h.do(func() { (&Cx{w: h.w, view: root}).ScrollToIndex(colID, idx+rowOffset, ScrollOptions{}) })
				scrollBackSeen++
			}
		case 3: // Toggle list variable/reverse mode and mutate sibling view.
			update(h, root, func() {
				if step%2 == 0 {
					listVariable = !listVariable
				} else {
					listReverse = !listReverse
				}
			})
			update(h, sibling, func() { siblingTick++ })
		case 4, 5: // Mutate the currently focused row control (remove/hide/disable/delete row/collapse).
			idx := findFocusedRow(colID, *items, btnSuffix)
			if idx < 0 && len(*items) > 4 {
				idx = 2
				update(h, root, func() { resetRowFlags(*items) })
				h.do(func() { (&Cx{w: h.w, view: root}).ScrollToIndex(colID, idx+rowOffset, ScrollOptions{}) })
				target := colID + "/" + (*items)[idx].key + btnSuffix
				h.Focus(target)
				if h.Focused() != target {
					var desc string
					h.do(func() {
						n := h.w.presented.byID.get(target)
						col := h.w.presented.byID.get(colID)
						desc = fmt.Sprintf("node=%v col=%v treeOpen=%v errs=%v", n, col, treeGroupOpen, h.Errors())
					})
					t.Fatalf("step %d (%s): failed to focus %q (got %q) %s", step, colID, target, h.Focused(), desc)
				}
			}
			if idx >= 0 {
				nextFocusable := rng.Intn(4) != 0
				wantFocus := colID
				if !nextFocusable {
					wantFocus = ""
				}
				mode := rng.Intn(4)
				if which == 2 && mode == 3 && rng.Intn(2) == 0 {
					update(h, root, func() {
						*focusable = nextFocusable
						treeGroupOpen = false
					})
					treeCollapseSeen++
				} else {
					update(h, root, func() {
						*focusable = nextFocusable
						switch mode {
						case 0:
							(*items)[idx].removed = true
						case 1:
							(*items)[idx].hidden = true
						case 2:
							(*items)[idx].disabled = true
						case 3:
							*items = slices.Delete(*items, idx, idx+1)
						}
					})
				}
				if got := h.Focused(); got != wantFocus {
					t.Fatalf("step %d (%s): lost focus = %q, want %q", step, colID, got, wantFocus)
				}
				if wantFocus == "" {
					nonFocusableLossSeen++
				} else {
					lostRecoverSeen++
				}
			}
		case 6: // Reorder items.
			if len(*items) > 4 {
				update(h, root, func() {
					a, b := rng.Intn(len(*items)), rng.Intn(len(*items))
					(*items)[a], (*items)[b] = (*items)[b], (*items)[a]
				})
			}
		}

		assertCollectionRowsOrderedAndUnique(t, h, colID)
		if errs := h.Errors(); len(errs) != 0 {
			t.Fatalf("step %d errors: %v", step, errs)
		}
		var slotErr error
		h.do(func() { slotErr = checkSlots(h.w) })
		if slotErr != nil {
			t.Fatalf("step %d checkSlots: %v", step, slotErr)
		}
	}
	if offscreenPinSeen == 0 || scrollBackSeen == 0 || lostRecoverSeen == 0 || treeCollapseSeen == 0 || nonFocusableLossSeen == 0 || estimatedSeen == 0 {
		t.Fatalf("collection-focus fuzz missed paths: offscreen=%d scrollBack=%d recover=%d collapse=%d nonFocusable=%d estimated=%d",
			offscreenPinSeen, scrollBackSeen, lostRecoverSeen, treeCollapseSeen, nonFocusableLossSeen, estimatedSeen)
	}
}

func TestIncrementalRandomWithTheme(t *testing.T) {
	t.Parallel()
	steps := incrementalSteps(t, 200)
	for _, seed := range append([]int64{2026120901}, extraIncrementalSeeds(t)...) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			testIncrementalRandomWithThemeWithSteps(t, seed, steps)
		})
	}
}

func TestIncrementalRandomElevation(t *testing.T) {
	t.Parallel()
	steps := incrementalSteps(t, 200)
	for _, seed := range append([]int64{2026120901}, extraIncrementalSeeds(t)...) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			testIncrementalRandomElevationWithSteps(t, seed, steps)
		})
	}
}

func testIncrementalRandomElevationWithSteps(t *testing.T, seed int64, steps int) {
	rng := rand.New(rand.NewSource(seed))
	levels := [4]Elevation{ElevationNone, ElevationRaised, ElevationFloating, ElevationModal}

	type elevCard struct {
		id         string
		omitElev   bool
		elev       Elevation
		hoverMode  int // 0: none, 1: switch elevation, 2: ElevationNone, 3: Bg repaint-only
		bgMode     int // 0: none, 1: defaultBg, 2: explicit Bg, 3: Bg(Color{}), 4: BgFrom
		borderMode int // 0: none, 1: uniform, 2: single-edge, 3: BorderWidth(0), 4: BorderStartWidth(0)
		shadowOff  bool
		transition bool
		asymRadius bool
	}

	cards := make([]elevCard, 6)
	for i := range cards {
		cards[i] = elevCard{id: fmt.Sprintf("c%d", i), elev: levels[i%len(levels)]}
	}

	var dynBg Value[Color]
	dynBg.Set(RGB(0x223344))
	themeMode := 0 // 0: light, 1: dark, 2: high-contrast
	stableRev := 0
	var memoRev int

	var stableView *viewFunc
	stableView = newView(func(*Cx) Element {
		return Div().ID("stable").Row().Gap(4).Child(
			Div().ID("s0").Size(24).Elevation(ElevationRaised),
			Text(fmt.Sprintf("r%d", stableRev)).ID("st"),
		)
	})

	applyCard := func(d *DivElement, c elevCard, th *Theme) {
		if !c.omitElev {
			d.Elevation(c.elev)
		}
		switch c.bgMode {
		case 1:
			d.defaults = new(Style).defaultBg(th.Surface)
		case 2:
			d.Background(RGB(0x283848))
		case 3:
			d.Background(Color{})
		case 4:
			d.BackgroundFrom(&dynBg)
		}
		switch c.borderMode {
		case 1:
			d.Border(1, th.Border)
		case 2:
			d.BorderLeftWidth(1).BorderColor(th.Border)
		case 3:
			d.Border(1, th.Border).BorderWidth(0)
		case 4:
			d.BorderStartWidth(2).BorderStartWidth(0).BorderColor(th.Border)
		}
		if c.shadowOff {
			d.Shadow(BoxShadow{})
		}
		if c.transition {
			d.Transition(120 * time.Millisecond)
		}
		if c.asymRadius {
			d.RadiusTopLeft(12).RadiusTopRight(4).RadiusBottomRight(8).RadiusBottomLeft(0)
		}
		switch c.hoverMode {
		case 1:
			next := levels[(int(c.elev)+1)%len(levels)]
			if next == ElevationNone {
				next = ElevationModal
			}
			d.HoverStyle(func(s *Style) { s.Elevation(next) })
		case 2:
			d.HoverStyle(func(s *Style) { s.Elevation(ElevationNone) })
		case 3:
			d.HoverStyle(func(s *Style) { s.Background(RGB(0x445566)) })
		}
	}

	root := newView(func(cx *Cx) Element {
		th := cx.Theme()
		wrap := Div().ID("root").Column().Gap(8).Padding(8).Child(
			Embed(stableView),
			Div().ID("memo").Width(48).Height(24).Elevation(levels[memoRev%len(levels)]),
		)
		row := Div().ID("cards").Row().FlexWrap().Gap(8)
		for _, c := range cards {
			el := Div().ID(c.id).Width(56).Height(36).Child(Text("E").ID("lbl").Elevation(ElevationRaised))
			applyCard(el, c, th)
			row.Child(el)
		}
		return wrap.Child(row)
	})

	h := NewHeadless(root, HeadlessOptions{Width: 420, Height: 300, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	var seenDark, seenHC, seenHoverElev, seenHoverNone, seenClearNone, seenBgFrom int
	for step := range steps {
		switch rng.Intn(6) {
		case 0:
			themeMode = (themeMode + 1) % 3
			h.Run(func(a *App) {
				switch themeMode {
				case 0:
					a.SetTheme(LightTheme())
				case 1:
					a.SetTheme(DarkTheme())
					seenDark++
				case 2:
					hc := DarkTheme()
					hc.HighContrast = true
					a.SetTheme(hc)
					seenHC++
				}
			})
		case 1, 2:
			idx := rng.Intn(len(cards))
			update(h, root, func() {
				c := &cards[idx]
				c.omitElev = rng.Intn(5) == 0
				c.elev = levels[rng.Intn(len(levels))]
				if c.elev == ElevationNone {
					seenClearNone++
				}
				c.hoverMode = rng.Intn(4)
				c.bgMode = rng.Intn(5)
				if c.bgMode == 4 {
					seenBgFrom++
				}
				c.borderMode = rng.Intn(5)
				c.shadowOff = rng.Intn(3) == 0
				c.transition = rng.Intn(2) == 1
				c.asymRadius = rng.Intn(2) == 1
				if rng.Intn(3) == 0 {
					memoRev++
				}
			})
		case 3:
			idx := rng.Intn(len(cards))
			id := fmt.Sprintf("root/cards/c%d", idx)
			if err := h.Hover(id); err != nil {
				t.Fatalf("elevation fuzz step %d hover %s: %v", step, id, err)
			}
			switch cards[idx].hoverMode {
			case 1:
				seenHoverElev++
			case 2:
				seenHoverNone++
			}
			h.Advance(60 * time.Millisecond)
			h.HoverAt(1, 1)
			h.Advance(200 * time.Millisecond)
		case 4:
			h.do(func() {
				dynBg.Set(RGB(uint32(0x102030 + rng.Intn(0x404040))))
			})
			h.Advance(50 * time.Millisecond)
		case 5:
			if rng.Intn(3) == 0 {
				update(h, stableView, func() { stableRev++ })
			} else {
				update(h, root, func() {})
			}
		}
		if errs := h.Errors(); len(errs) != 0 {
			t.Fatalf("elevation fuzz seed %d step %d: %v", seed, step, errs[0])
		}
	}

	var kept, memos int
	h.do(func() {
		kept, memos = h.w.keptViews, h.w.reusedElems
	})
	if seenDark == 0 || seenHC == 0 || seenHoverElev == 0 || seenHoverNone == 0 || seenClearNone == 0 || seenBgFrom == 0 || kept == 0 || memos == 0 {
		t.Fatalf("elevation fuzz incomplete coverage: dark=%d hc=%d hoverElev=%d hoverNone=%d clearNone=%d bgFrom=%d kept=%d memos=%d",
			seenDark, seenHC, seenHoverElev, seenHoverNone, seenClearNone, seenBgFrom, kept, memos)
	}
}

type fuzzWithThemeComp struct {
	ComponentBase
	Observed
	id    string
	label string
}

func (c *fuzzWithThemeComp) Build(cx *Cx) Element {
	th := cx.Theme()
	return Div().ID(c.id).Background(th.Surface).Padding(2).Child(Text(c.label).ID("lbl"))
}

func testIncrementalRandomWithThemeWithSteps(t *testing.T, seed int64, steps int) {
	rng := rand.New(rand.NewSource(seed))
	customColors := []Color{RGB(0x2a7fff), RGB(0xd946ef), RGB(0x16a34a), RGB(0xf97316)}
	customSizes := []float32{12, 14, 17}
	customPtr := DarkTheme()

	sharedComp := &fuzzWithThemeComp{id: "shared", label: "Shared"}
	obsComp := &fuzzWithThemeComp{id: "obs", label: "Observed"}
	feItems := NewModel(func(s string) string { return s }, "r0", "r1", "r2")
	listItems := NewModel(func(s string) string { return s }, "l0", "l1", "l2")

	var (
		rootMode       int // 0=light, 1=dark
		scopeMode      int // 0=nil, 1=fresh DarkTheme, 2=customPtr (in-place mutated), 3=LightTheme
		innerAccentIdx int
		nestedInner    bool
		nilWrapper     bool
		zeroRootDlg    bool
		popOpen        bool
		innerPopTh     bool
		selectIdx      int
		listSel        int
		padShift       float32
		childTag       string = "init"
		hoverTarget    int    // 0=none, 1=btn, 2=list row
		fixedTextMode  int    // 0=default, 1=root fixed, 2=root fixed + child unfixed
	)

	childReader := newView(func(cx *Cx) Element {
		th := cx.Theme()
		return Div().ID("cr").Background(th.Surface).Child(Text("cr:" + childTag).ID("t"))
	})
	childStatic := newView(func(*Cx) Element {
		return Div().ID("cs").Child(
			Div().Child(Text("anon-static")),
			Button("cs-btn", "B"),
		)
	})

	root := newView(func(cx *Cx) Element {
		var scoped *Theme
		switch scopeMode {
		case 1:
			scoped = DarkTheme()
		case 2:
			scoped = customPtr
		case 3:
			scoped = LightTheme()
		}

		innerContent := func() Element {
			col := Div().ID("card").Column().Gap(4).PaddingLeft(padShift).Background(cx.Theme().Background).Child(
				Text("bare").ID("bare"),
				sharedComp,
				obsComp,
				Embed(childReader),
				Embed(childStatic),
				Memo("fm", func(mc *Cx) Element {
					return Div().ID("fm-box").Background(mc.Theme().Accent).Child(Text("m"))
				}),
				Button("fbtn", "Act").OnClick(func(cc *Cx) { _ = cc.Theme() }),
				SelectStrings("fsel", []string{"A", "B", "C"}).SelectedKey([]string{"A", "B", "C"}[selectIdx]).
					OptionContent(func(sc *Cx, item string, _ OptionState) Element {
						return Div().ID("o" + item).Background(sc.Theme().Surface).Child(Text("Opt"))
					}).OnSelect(func(_ *Cx, _ string, item string) {
					selectIdx = slices.Index([]string{"A", "B", "C"}, item)
				}),
				List("flist", listItems, func(_ *Cx, s string, _ int) Element {
					return Text(s)
				}).RowHeight(22).Height(46).Selected(listSel).OnSelect(func(_ *Cx, i int) { listSel = i }),
				Div().ID("fe-box").Column().Child(
					ForEach(feItems, func(fc *Cx, item string) Element {
						return Div().ID("item").Background(fc.Theme().Surface).Child(Text(item))
					}),
				),
				Div().ID("fscroll").Height(32).OverflowYScroll().Child(Div().Height(120)),
			)
			if fixedTextMode == 1 {
				col.TextScaleFixed(true)
			} else if fixedTextMode == 2 {
				col.TextScaleFixed(true)
				col.Child(Div().ID("unfixed-sub").TextScaleFixed(false).Child(Text("sub")))
			}
			if zeroRootDlg {
				col.Child(WithTheme(DarkTheme(), func(*Cx) Element {
					return Dialog("zdlg").Title("Zero").Message("msg")
				}))
			}
			if popOpen {
				popInner := Element(Div().ID("pbody").Padding(4).Child(Text("pop").ID("ptxt")))
				popBody := popInner
				if innerPopTh {
					popBody = WithTheme(LightTheme(), func(*Cx) Element { return popInner })
				}
				col.Child(Div().ID("pwrap").Child(
					Button("panchor", "Pop"),
					Popover("fpop").Label("Pop").Content(popBody),
				))
			}
			return col
		}

		wrapped := WithTheme(scoped, func(*Cx) Element {
			if nestedInner {
				inner := *DarkTheme()
				inner.Accent = customColors[innerAccentIdx]
				return WithTheme(&inner, func(*Cx) Element { return innerContent() })
			}
			return innerContent()
		})
		if nilWrapper {
			baseWrapped := wrapped
			wrapped = WithTheme(nil, func(*Cx) Element { return baseWrapped })
		}

		return Div().ID("root").Column().Gap(6).Child(
			sharedComp,
			wrapped,
		)
	})

	h := NewHeadless(root, HeadlessOptions{Width: 520, Height: 480, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	var seenScopeSwitch, seenInPlaceMut, seenZeroDlg, seenPop, seenHover bool
	for step := range steps {
		switch rng.Intn(11) {
		case 0:
			rootMode = rng.Intn(3)
			h.Run(func(a *App) {
				switch rootMode {
				case 0:
					a.SetTheme(LightTheme())
				case 1:
					a.SetTheme(DarkTheme())
				case 2:
					a.SetTheme(nil)
				}
			})
		case 1, 2:
			update(h, root, func() {
				scopeMode = rng.Intn(4)
				innerAccentIdx = rng.Intn(len(customColors))
				nestedInner = rng.Intn(2) == 0
				nilWrapper = rng.Intn(2) == 0
				padShift = float32(rng.Intn(3) * 8)
				seenScopeSwitch = true
			})
		case 3:
			// In-place mutation of customPtr followed by invalidation of scoped root.
			customPtr.Accent = customColors[rng.Intn(len(customColors))]
			customPtr.FontSize = customSizes[rng.Intn(len(customSizes))]
			update(h, root, func() {
				scopeMode = 2
				seenInPlaceMut = true
			})
		case 4:
			update(h, root, func() {
				zeroRootDlg = !zeroRootDlg
				popOpen = !popOpen
				innerPopTh = rng.Intn(2) == 0
				if zeroRootDlg {
					seenZeroDlg = true
				}
				if popOpen {
					seenPop = true
				}
			})
		case 5:
			h.do(func() {
				switch rng.Intn(3) {
				case 0:
					feItems.Append(fmt.Sprintf("r%d", step))
				case 1:
					if feItems.Len() > 1 {
						feItems.Remove(0, 1)
					}
				default:
					childTag = fmt.Sprintf("v%d", step)
					h.w.invalidate(childReader)
				}
			})
		case 6:
			hoverTarget = (hoverTarget + 1) % 3
			switch hoverTarget {
			case 0:
				h.MoveAt(515, 475)
			case 1:
				if bb := windowBoundsOf(h, "root/card/fbtn"); bb.Width > 0 && bb.Height > 0 {
					h.MoveAt(bb.X+bb.Width/2, bb.Y+bb.Height/2)
				}
			case 2:
				if lb := windowBoundsOf(h, "root/card/flist/l0"); lb.Width > 0 && lb.Height > 0 {
					h.MoveAt(lb.X+lb.Width/2, lb.Y+lb.Height/2)
				}
			}
			h.Advance(60 * time.Millisecond)
			seenHover = true
		case 7:
			h.Focus("root/card/fbtn")
			h.Advance(30 * time.Millisecond)
		case 8:
			_ = h.Scroll("root/card/fscroll", 16)
		case 9:
			update(h, root, func() {
				selectIdx = (selectIdx + 1) % 3
				listSel = (listSel + 1) % 3
				fixedTextMode = (fixedTextMode + 1) % 3
			})
		case 10:
			scales := []float32{1.0, 1.5, 2.0}
			sc := scales[rng.Intn(len(scales))]
			ap := AppearanceLight
			if rng.Intn(2) == 1 {
				ap = AppearanceDark
			}
			hc := rng.Intn(3) == 0
			h.SetSystemPreferences(SystemPreferences{
				Appearance:         ap,
				HasAccentColor:     rng.Intn(2) == 1,
				AccentColor:        customColors[rng.Intn(len(customColors))],
				HighContrast:       hc,
				TextScale:          sc,
				FullKeyboardAccess: rng.Intn(2) == 0,
			})
			if rng.Intn(3) == 0 {
				h.Run(func(a *App) { a.SetTextScaleRange(1.0, 1.5) })
			} else {
				h.Run(func(a *App) { a.SetTextScaleRange(0, 0) })
			}
		}
		h.Settle()
		if errs := h.Errors(); len(errs) != 0 {
			t.Fatalf("with-theme fuzz seed %d step %d: %v", seed, step, errs[0])
		}
	}
	if !seenScopeSwitch || !seenInPlaceMut || !seenZeroDlg || !seenPop || !seenHover {
		t.Fatalf("with-theme fuzz incomplete coverage: scope=%v mut=%v dlg=%v pop=%v hover=%v",
			seenScopeSwitch, seenInPlaceMut, seenZeroDlg, seenPop, seenHover)
	}
}

func TestIncrementalRandomDocumentSemantics(t *testing.T) {
	t.Parallel()
	steps := incrementalSteps(t, 500)
	for _, seed := range append([]int64{20261208, 20261209}, extraIncrementalSeeds(t)...) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			testIncrementalRandomDocumentSemanticsWithSteps(t, seed, steps)
		})
	}
}

type lastAXWindow struct {
	fakeWindow
	last      *platform.AXNode
	publishes int
}

func (p *lastAXWindow) PublishesAccessibility() bool { return true }
func (p *lastAXWindow) SetAccessibility(root *platform.AXNode) {
	p.last = root
	p.publishes++
}

func testIncrementalRandomDocumentSemanticsWithSteps(t *testing.T, seed int64, steps int) {
	rng := rand.New(rand.NewSource(seed))
	type docItem struct {
		key        string
		kind       int // 0=paragraph, 1=blockquote, 2=heading, 3=static-list, 4=separator, 5=code
		level      int // 0..6
		explicit   bool
		hasID      bool
		hidden     bool
		checked    bool
		live       LiveRegion
		liveAtomic bool
		label      string
		subItems   []string
	}
	docRoles := []Role{RoleDocument, RoleArticle}
	docRoleIdx := 0
	docHasID := true
	docHidden := false
	docLive := LiveAssertive
	docAtomic := true
	statusExplicitOff := true
	stableRev := 0
	sectionLevel := 2
	inlineCodeRole := SpanRoleCode
	memoCodeRole := SpanRoleCode
	items := []*docItem{
		{key: "h0", kind: 2, level: 1, explicit: true, hasID: true, label: "Title"},
		{key: "p0", kind: 0, label: "Intro", live: LiveOff},
		{key: "q0", kind: 1, label: "Quote", live: LivePolite, liveAtomic: true},
		{key: "l0", kind: 3, hasID: true, subItems: []string{"a", "b"}},
		{key: "s0", kind: 4, explicit: true},
		{key: "c0", kind: 5, label: "go test ./..."},
	}
	nextKey := 1

	var stableView *viewFunc
	stableView = newView(func(*Cx) Element {
		return Div().ID("stable").Column().Gap(2).Child(
			Div().ID("memo-doc").Role(RoleParagraph).Child(Text("Stable paragraph")),
			Div().ID("memo-code").Role(RoleCode).Child(Rich(Span("memo "), Span("code").SemanticRole(memoCodeRole))),
			Div().ID("memo-h").HeadingLevel(3).Child(Text("Stable H3")),
			Text(fmt.Sprintf("rev-%d", stableRev)),
		)
	})
	pathWrapView := newView(func(*Cx) Element {
		return Div().ID("wrap").Column().Child(Embed(stableView))
	})

	listHeaders := []struct {
		key    string
		header bool
		label  string
	}{
		{key: "sec-a", header: true, label: "Section A"},
		{key: "row-0", label: "Entry 0"},
		{key: "sec-b", header: true, label: "Section B"},
		{key: "row-1", label: "Entry 1"},
	}

	root := newView(func(*Cx) Element {
		doc := Div().Role(docRoles[docRoleIdx]).Live(docLive).LiveAtomic(docAtomic).Column().Gap(4)
		if docHasID {
			doc.ID("doc")
		}
		if docHidden {
			doc.Opacity(0)
		}
		statusEl := Div().ID("status-live").Role(RoleStatus).Child(Text("Status"))
		if statusExplicitOff {
			statusEl.Live(LiveOff)
		}
		doc.Child(
			statusEl,
			Div().ID("memo-static").Role(RoleArticle).Child(
				Div().Role(RoleParagraph).Child(Text("Fixed summary")),
			),
			Div().Role(RoleArticle).Child(
				Div().Role(RoleBlockquote).Child(
					Div().Role(RoleParagraph).Child(Text("Unkeyed quote")),
				),
			),
		)
		for _, it := range items {
			var el *DivElement
			switch it.kind {
			case 0:
				el = Div().Role(RoleParagraph).Child(Text(it.label))
				if it.explicit {
					el.Label("P:" + it.key)
				}
			case 1:
				el = Div().Role(RoleBlockquote).Child(
					Div().Role(RoleParagraph).Child(Text(it.label)),
				)
			case 2:
				el = Div().HeadingLevel(it.level).Child(Text(it.label))
				if it.explicit {
					el.Role(RoleHeading)
				}
			case 3:
				el = Div().Role(RoleList).Column().Gap(2)
				for idx, sub := range it.subItems {
					li := Div().Role(RoleListItem).Row().Gap(4).Child(
						Text(sub),
						Button("btn-"+it.key+"-"+sub, "Go").OnClick(func(*Cx) { it.checked = !it.checked }),
					)
					if idx%2 == 1 {
						li.Child(
							Checkbox("chk-"+it.key+"-"+sub, it.checked).Text("Check").
								OnToggle(func(_ *Cx, v bool) { it.checked = v }),
						)
					} else {
						li.Child(Rich(Span("Link").Link(func(*Cx) {})).ID("lnk-" + it.key + "-" + sub))
					}
					if it.hasID {
						li.ID("li-" + it.key + "-" + sub)
					}
					el.Child(li)
				}
			case 4:
				el = Divider()
				if it.explicit {
					el.Role(RoleSeparator)
				}
			case 5:
				el = Div().Role(RoleCode).Child(
					Rich(Span("cmd: "), Span(it.label).SemanticRole(inlineCodeRole)),
				)
				if it.explicit {
					el.Label("Code:" + it.key)
				}
			}
			if it.hasID {
				el.ID(it.key)
			}
			if it.live != 0 {
				el.Live(it.live)
			}
			if it.liveAtomic {
				el.LiveAtomic(true)
			}
			if it.hidden {
				el.Hidden(true)
			}
			doc.Child(Div().ID("slot-" + it.key).Child(el))
		}
		vlist := List("vlist", Slice(listHeaders, func(r struct {
			key    string
			header bool
			label  string
		}) string {
			return r.key
		}), func(_ *Cx, r struct {
			key    string
			header bool
			label  string
		}, _ int) Element {
			if r.header {
				return SectionHeader(r.label).HeadingLevel(sectionLevel)
			}
			return Text(r.label)
		}).SectionHeaders(func(i int) bool { return listHeaders[i].header }).RowHeight(24).Height(48)
		return Div().ID("root").Column().Gap(6).Child(
			Embed(pathWrapView),
			vlist,
			doc,
		)
	})

	h := NewHeadless(root, HeadlessOptions{Width: 440, Height: 480, verifyIncremental: true})
	axPlat := &lastAXWindow{}
	axSurf := &countingSurface{}
	h.do(func() {
		h.w.plat, h.w.surface = axPlat, axSurf
		h.w.markDirty()
		h.w.produceFrame(true)
	})
	defer func() {
		h.do(func() {
			h.w.plat, h.w.surface, h.w.needsFrame = nil, nil, false
		})
		h.Close()
	}()
	noErrors(t, h)

	var roleFlips, headingMut, listMut, sepMut, spanMut, liveMut, announceCalls int
	liveModes := []LiveRegion{0, LiveOff, LivePolite, LiveAssertive}
	spanRoleCycle := []SpanRole{SpanRoleNone, SpanRoleCode, SpanRoleStrong, SpanRoleMark}
	for step := range steps {
		spanOnlyStep := false
		var axHashBefore uint64
		var axPubBefore int
		switch rng.Intn(11) {
		case 0: // Toggle outer document role / ID / opacity
			update(h, root, func() {
				docRoleIdx = 1 - docRoleIdx
				docHasID = rng.Intn(4) != 0
				docHidden = rng.Intn(6) == 0
				roleFlips++
			})
		case 1: // Mutate HeadingLevel & explicit RoleHeading, including SectionHeader level
			update(h, root, func() {
				for _, it := range items {
					if it.kind == 2 {
						it.level = rng.Intn(7)
						it.explicit = rng.Intn(2) == 1
					}
				}
				sectionLevel = rng.Intn(7)
				headingMut++
			})
		case 2: // Insert / remove / reorder items
			update(h, root, func() {
				if len(items) < 8 && (len(items) < 2 || rng.Intn(2) == 0) {
					k := fmt.Sprintf("it%d", nextKey)
					nextKey++
					items = append(items, &docItem{
						key:      k,
						kind:     rng.Intn(6),
						level:    1 + rng.Intn(6),
						explicit: rng.Intn(2) == 1,
						hasID:    rng.Intn(2) == 1,
						label:    "Item " + k,
						subItems: []string{"x", "y"},
					})
				} else if len(items) > 1 {
					idx := rng.Intn(len(items))
					items = append(items[:idx], items[idx+1:]...)
				}
				if len(items) >= 2 {
					i, j := rng.Intn(len(items)), rng.Intn(len(items))
					items[i], items[j] = items[j], items[i]
				}
			})
		case 3: // Mutate static RoleList -> RoleListItem children and IDs
			update(h, root, func() {
				changed := false
				for _, it := range items {
					if it.kind == 3 {
						changed = true
						it.hasID = rng.Intn(2) == 1
						if len(it.subItems) < 4 && rng.Intn(2) == 0 {
							it.subItems = append(it.subItems, fmt.Sprintf("s%d", nextKey))
							nextKey++
						} else if len(it.subItems) > 1 {
							it.subItems = it.subItems[:len(it.subItems)-1]
						}
						it.checked = !it.checked
					}
				}
				if changed {
					listMut++
				}
			})
		case 4: // Toggle Divider().Role(RoleSeparator) and item hidden
			update(h, root, func() {
				changed := false
				for _, it := range items {
					if it.kind == 4 {
						changed = true
						it.explicit = !it.explicit
					}
					if rng.Intn(4) == 0 {
						it.hidden = !it.hidden
					}
				}
				if changed {
					sepMut++
				}
			})
		case 5: // Rebuild stableView (exercises element memo & heading memo)
			update(h, stableView, func() { stableRev++ })
		case 6: // Rebuild root with unchanged stableView (exercises view reuse)
			update(h, root, func() {})
		case 7: // Scroll virtual list
			must(t, h.Scroll("root/vlist", float32(rng.Intn(49))))
		case 8: // Mutate SpanRole only (must not change axHash or trigger SetAccessibility)
			spanOnlyStep = true
			h.do(func() {
				axHashBefore = h.w.presented.axHash
				axPubBefore = axPlat.publishes
			})
			update(h, stableView, func() {
				memoCodeRole = spanRoleCycle[(slices.Index(spanRoleCycle, memoCodeRole)+1)%len(spanRoleCycle)]
			})
			if axAfterStable, pubAfterStable := func() (uint64, int) {
				var h0 uint64
				h.do(func() { h0 = h.w.presented.axHash })
				return h0, axPlat.publishes
			}(); axAfterStable != axHashBefore || pubAfterStable != axPubBefore {
				t.Fatalf("doc semantics seed %d step %d: memo SpanRole-only change mutated axHash (%x->%x) or published AX (%d->%d)",
					seed, step, axHashBefore, axAfterStable, axPubBefore, pubAfterStable)
			}
			update(h, root, func() {
				inlineCodeRole = spanRoleCycle[(slices.Index(spanRoleCycle, inlineCodeRole)+1)%len(spanRoleCycle)]
			})
			spanMut++
		case 9: // Mutate Live (including explicit LiveOff) and LiveAtomic
			update(h, root, func() {
				docLive = liveModes[rng.Intn(len(liveModes))]
				docAtomic = rng.Intn(2) == 1
				statusExplicitOff = rng.Intn(2) == 1
				for _, it := range items {
					if rng.Intn(2) == 0 {
						it.live = liveModes[rng.Intn(len(liveModes))]
						it.liveAtomic = rng.Intn(2) == 1
					}
				}
				liveMut++
			})
		case 10: // Call Window.Announce without altering semRev
			revBefore := h.Rev()
			mode := LivePolite
			msg := "Status updated"
			if rng.Intn(2) == 0 {
				mode = LiveAssertive
				msg = "Urgent alert"
			}
			h.do(func() { h.Window().Announce(msg, mode) })
			if gotRev := h.Rev(); gotRev != revBefore {
				t.Fatalf("step %d: Announce mutated semRev (%d -> %d)", step, revBefore, gotRev)
			}
			announceCalls++
		}
		if errs := h.Errors(); len(errs) != 0 {
			t.Fatalf("doc semantics seed %d step %d: %v", seed, step, errs[0])
		}
		if axPlat.last == nil {
			t.Fatalf("doc semantics seed %d step %d: missing AX tree", seed, step)
		}
		if spanOnlyStep {
			var axHashAfter uint64
			h.do(func() { axHashAfter = h.w.presented.axHash })
			if axHashAfter != axHashBefore || axPlat.publishes != axPubBefore {
				t.Fatalf("doc semantics seed %d step %d: SpanRole-only change mutated axHash (%x->%x) or published AX (%d->%d)",
					seed, step, axHashBefore, axHashAfter, axPubBefore, axPlat.publishes)
			}
		}
		// Check structural invariants on the live semantic & AX trees.
		var checkSem func(*SemNode)
		checkSem = func(sn *SemNode) {
			switch sn.Role {
			case string(RoleList):
				if sn.ID != "root/vlist" && (sn.Multiselectable || sn.Count != nil) {
					t.Fatalf("step %d: static RoleList got virtual props %+v", step, sn)
				}
			case string(RoleSeparator):
				if sn.Focused || sn.Min != nil || sn.Max != nil || sn.Value != "" || len(sn.Actions) != 0 {
					t.Fatalf("step %d: static RoleSeparator got interactive props %+v", step, sn)
				}
			case string(RoleStatus):
				wantLive := "polite"
				if statusExplicitOff {
					wantLive = "off"
				}
				if sn.Live != wantLive {
					t.Fatalf("step %d: RoleStatus Live = %q, want %q", step, sn.Live, wantLive)
				}
			case string(RoleCode):
				if len(sn.Children) != 1 || sn.Children[0].Role != string(RoleText) {
					t.Fatalf("step %d: RoleCode lost independent statictext child: %+v", step, sn)
				}
				if sn.Label != "" && !strings.HasPrefix(sn.Label, "Code:") {
					t.Fatalf("step %d: RoleCode unexpectedly collected descendant text: %+v", step, sn)
				}
			}
			for _, c := range sn.Children {
				checkSem(c)
			}
		}
		checkSem(h.Tree())
		var slotErr error
		h.do(func() { slotErr = checkSlots(h.w) })
		if slotErr != nil {
			t.Fatalf("doc semantics seed %d step %d: %v", seed, step, slotErr)
		}
	}

	var kept, paths, memos int
	h.do(func() {
		kept, paths, memos = h.w.keptViews, h.w.pathViews, h.w.reusedElems
	})
	if roleFlips == 0 || headingMut == 0 || listMut == 0 || sepMut == 0 || spanMut == 0 || liveMut == 0 || announceCalls == 0 || kept == 0 || paths == 0 || memos == 0 {
		t.Fatalf("doc semantics seed %d incomplete coverage: flips=%d head=%d list=%d sep=%d span=%d live=%d ann=%d kept=%d paths=%d memos=%d",
			seed, roleFlips, headingMut, listMut, sepMut, spanMut, liveMut, announceCalls, kept, paths, memos)
	}
}

func TestIncrementalRandomControlSizeAndForm(t *testing.T) {
	t.Parallel()
	steps := incrementalSteps(t, 400)
	for _, seed := range append([]int64{2026121902}, extraIncrementalSeeds(t)...) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			testIncrementalRandomControlSizeAndFormWithSteps(t, seed, steps)
		})
	}
}

func testIncrementalRandomControlSizeAndFormWithSteps(t *testing.T, seed int64, steps int) {
	t.Helper()
	rng := rand.New(rand.NewSource(seed))
	sizes := [4]ControlSize{ControlSizeInherit, ControlSizeCompact, ControlSizeRegular, ControlSizeLarge}
	labelWidths := [3]float32{0, 100, 150}
	textScales := [3]float32{1.0, 1.5, 2.0}

	var (
		outerSize      = ControlSizeRegular
		overrideSize   = ControlSizeInherit
		formLayout     = FormLayoutHorizontal
		formLabelW     float32
		formReadOnly   bool
		formDisabled   bool
		fieldErr       = "Required"
		gbFilled       bool
		gbFooter       bool
		cardElevated   = true
		cardClearElev  bool
		cardClicks     int
		formSubmits    int
		popOpen        bool
		darkTheme      bool
		textScaleIdx   int
		stableRev      int
		subNameVal     = "sub"
		nameVal        = "ada"
		countVal       = 10.0
		selKey         = "One"
		checked        = true
		wide           = true
		sidebarNarrow  bool
		densityFlips   int
		layoutFlips    int
		readOnlyFlips  int
		cardFlips      int
		focusInvalidOk int
	)

	childView := newView(func(cx *Cx) Element {
		return Div().ID("sub").Column().Gap(4).Child(
			Field("Sub Field", TextField("sub-in", subNameVal).OnChange(func(_ *Cx, s string) { subNameVal = s })).Error(fieldErr),
			Button("sub-btn", "Sub").ControlSize(overrideSize),
		)
	})

	stableView := newView(func(cx *Cx) Element {
		return Div().ID("stable").Row().Gap(4).Child(
			Text(fmt.Sprintf("r%d", stableRev)).ID("st"),
		)
	})

	root := newView(func(cx *Cx) Element {
		gb := GroupBox("Settings").
			Description("Form group").
			HeaderTrailing(Button("gb-act", "Reset")).
			Child(
				Field("Name", TextField("name", nameVal).OnChange(func(_ *Cx, s string) { nameVal = s })).Required(),
				Field("Count", NumberField("count", countVal).OnChange(func(_ *Cx, v float64) { countVal = v })),
				Field("Choice", SelectStrings("sel", []string{"One", "Two"}).SelectedKey(selKey).OnSelect(func(_ *Cx, k, _ string) { selKey = k })),
				Field("", Checkbox("chk", checked).Switch().Text("Active").OnToggle(func(_ *Cx, v bool) { checked = v })),
				Embed(childView),
			)
		if gbFilled {
			gb.Variant(GroupBoxFilled)
		}
		if gbFooter {
			gb.Footer("Applied immediately.")
		}

		f := Form("main-form").Label("Settings Form").
			Layout(formLayout).
			ReadOnly(formReadOnly).
			Disabled(formDisabled).
			OnSubmit(func(*Cx) { formSubmits++ }).
			Child(gb)
		if formLabelW > 0 {
			f.LabelWidth(formLabelW)
		}

		var formHost Element = f
		if sidebarNarrow {
			formHost = Div().ID("narrow-host").Width(320).Child(f)
		}

		card := Card().ID("action-card").Elevated(cardElevated).Interactive(true).
			OnClick(func(*Cx) { cardClicks++ }).
			Child(Text("Card Body").ID("ct"))
		if cardClearElev {
			card.Elevation(ElevationNone)
		}

		return Div().ID("root").Column().Gap(6).Padding(4).ControlSize(outerSize).Child(
			Embed(stableView),
			Div().ID("memo-box").Row().Gap(4).Child(Text("memo").ID("mt")),
			card,
			formHost,
			Popover("pop").Hidden(!popOpen).Content(Button("pop-btn", "PopAction")),
		)
	})

	h := NewHeadless(root, HeadlessOptions{Width: 640, Height: 960, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	for step := range steps {
		switch rng.Intn(9) {
		case 0:
			h.do(func() {
				outerSize = sizes[rng.Intn(len(sizes))]
				overrideSize = sizes[rng.Intn(len(sizes))]
				densityFlips++
				h.w.invalidate(root)
				h.w.invalidate(childView)
			})
			h.Settle()
		case 1:
			update(h, root, func() {
				if formLayout == FormLayoutHorizontal {
					formLayout = FormLayoutVertical
				} else {
					formLayout = FormLayoutHorizontal
				}
				formLabelW = labelWidths[rng.Intn(len(labelWidths))]
				sidebarNarrow = rng.Intn(3) == 0
				layoutFlips++
			})
		case 2:
			h.do(func() {
				formReadOnly = !formReadOnly
				if rng.Intn(4) == 0 {
					formDisabled = !formDisabled
				}
				if rng.Intn(2) == 0 {
					fieldErr = "Invalid"
				} else {
					fieldErr = ""
				}
				readOnlyFlips++
				h.w.invalidate(root)
				h.w.invalidate(childView)
			})
			h.Settle()
		case 3:
			update(h, root, func() {
				gbFilled = !gbFilled
				gbFooter = !gbFooter
				cardElevated = !cardElevated
				cardClearElev = rng.Intn(3) == 0
				popOpen = rng.Intn(3) == 0
				cardFlips++
			})
		case 4:
			wide = !wide
			if wide {
				h.Resize(640, 960, 1)
			} else {
				h.Resize(340, 960, 1)
			}
		case 5:
			darkTheme = !darkTheme
			h.Run(func(a *App) {
				if darkTheme {
					a.SetTheme(DarkTheme())
				} else {
					a.SetTheme(LightTheme())
				}
			})
		case 6:
			textScaleIdx = (textScaleIdx + 1) % len(textScales)
			h.SetSystemPreferences(SystemPreferences{
				TextScale:          textScales[textScaleIdx],
				FullKeyboardAccess: true,
				CaretBlinkInterval: 530 * time.Millisecond,
			})
		case 7:
			if !popOpen {
				if err := h.Click("root/action-card"); err != nil {
					t.Fatalf("step %d click card: %v", step, err)
				}
				if !formDisabled {
					h.do(func() {
						cx := &Cx{w: h.w, view: root}
						formPath := "root/main-form"
						if sidebarNarrow {
							formPath = "root/narrow-host/main-form"
						}
						if cx.FocusFirstInvalid(formPath) {
							focusInvalidOk++
						}
					})
					fieldPath := "root/main-form/name"
					if sidebarNarrow {
						fieldPath = "root/narrow-host/main-form/name"
					}
					if presentedNode(h, fieldPath) != nil {
						h.Focus(fieldPath)
						h.Press("enter")
					}
				}
			}
		case 8:
			if rng.Intn(2) == 0 {
				update(h, stableView, func() { stableRev++ })
			} else {
				update(h, root, func() {})
			}
		}
		if errs := h.Errors(); len(errs) != 0 {
			t.Fatalf("control-size-form fuzz seed %d step %d: %v", seed, step, errs[0])
		}
	}

	var memos int
	h.do(func() { memos = h.w.reusedElems })
	if densityFlips == 0 || layoutFlips == 0 || readOnlyFlips == 0 || cardFlips == 0 || focusInvalidOk == 0 || cardClicks == 0 || memos == 0 {
		t.Fatalf("control-size-form fuzz seed %d incomplete coverage: density=%d layout=%d ro=%d card=%d focusInvalid=%d clicks=%d memos=%d",
			seed, densityFlips, layoutFlips, readOnlyFlips, cardFlips, focusInvalidOk, cardClicks, memos)
	}
}

func runIncrementalNavigationStack(t *testing.T, seed int64, steps int) {
	t.Helper()
	rng := rand.New(rand.NewSource(seed ^ 0x4e617653))
	nav := NewNavigationHistory("r0")
	retention := NavigationRetentionKeepStack
	maxCached := 4
	headerMode := NavigationHeaderAuto
	animate := true
	popOnEscape := false
	interceptBack := false
	rtl := false
	tick := 0
	nextRoute := 1
	motionModes := [...]platform.MotionMode{platform.MotionFull, platform.MotionWithoutMovement, platform.MotionInstant}
	motionIdx := 0

	var pushes, pops, backFwds, replaces, resets, modeFlips, navCallbacks int
	childViews := map[string]*viewFunc{}
	childViewFor := func(route string) View {
		if v := childViews[route]; v != nil {
			return v
		}
		v := newView(func(*Cx) Element {
			return Text("sub " + route).ID("sub")
		})
		childViews[route] = v
		return v
	}

	root := newView(func(*Cx) Element {
		st := NavigationStack("nav", nav, func(_ *Cx, route string) NavigationPage {
			sc := Div().ID("sc").Height(60).Width(180).OverflowYScroll().Column().Child(
				Button("b0", route+" A").Height(22).OnClick(func(*Cx) { tick++ }),
				Button("b1", route+" B").Height(22).OnClick(func(*Cx) { nav.Push(fmt.Sprintf("r%d", nextRoute)); nextRoute++ }),
				Div().Height(140).Shrink(0).Child(Embed(childViewFor(route))),
			)
			page := NavigationPage{
				Content: sc,
			}
			if len(route) > 0 && route[len(route)-1]%2 == 0 {
				page.Title = "Title " + route
			}
			if len(route) > 0 && route[len(route)-1]%3 == 0 {
				page.HeaderActions = Button("act", "Act").OnClick(func(*Cx) { tick++ })
			}
			if len(route) > 0 && route[len(route)-1]%5 == 0 {
				page.KeepAlive = new(false)
			}
			if len(route) > 0 && route[len(route)-1]%7 == 0 {
				page.CanPop = new(false)
			}
			return page
		}).
			Retention(retention).
			MaxCachedPages(maxCached).
			HeaderMode(headerMode).
			AnimateTransitions(animate).
			PopOnEscape(popOnEscape).
			OnNavigate(func(*Cx, string) { navCallbacks++ }).
			OnSystemBack(func(*Cx) bool { return interceptBack }).
			Grow(1)
		if rtl {
			st.LayoutDirection(LayoutDirectionRightToLeft)
		} else {
			st.LayoutDirection(LayoutDirectionLeftToRight)
		}
		return Div().ID("root").Column().SizeFull().Child(
			TextFrom(nav.CurrentSource()).ID("cur"),
			st,
		)
	})

	h := NewHeadless(root, HeadlessOptions{Width: 360, Height: 240, ManualClock: true, verifyIncremental: true})
	defer h.Close()

	baseStates := len(h.w.states)
	baseViews := len(h.w.views)

	for step := range steps {
		switch rng.Intn(14) {
		case 0, 1, 2:
			route := fmt.Sprintf("r%d", nextRoute)
			if rng.Intn(4) == 0 {
				route = nav.Current() // duplicate value push
			} else {
				nextRoute++
			}
			h.Run(func(*App) { nav.Push(route) })
			pushes++
		case 3, 4:
			h.Run(func(*App) {
				if nav.Pop() {
					pops++
				}
			})
		case 5:
			h.Run(func(*App) {
				if nav.Index() > 0 && nav.PopTo(rng.Intn(nav.Index())) {
					pops++
				}
			})
		case 6:
			h.Run(func(*App) {
				if rng.Intn(2) == 0 {
					if nav.Back() {
						backFwds++
					}
				} else if nav.Forward() {
					backFwds++
				}
			})
		case 7:
			route := fmt.Sprintf("r%d", nextRoute)
			nextRoute++
			h.Run(func(*App) { nav.Replace(route) })
			replaces++
		case 8:
			if step%25 == 0 {
				route := fmt.Sprintf("r%d", nextRoute)
				nextRoute++
				h.Run(func(*App) { nav.Reset(route) })
				resets++
			} else {
				h.Run(func(*App) {
					if nav.Len() > 1 {
						nav.RemoveAt(rng.Intn(nav.Len()))
					}
				})
			}
		case 9:
			h.do(func() {
				switch rng.Intn(5) {
				case 0:
					if retention == NavigationRetentionKeepStack {
						retention = NavigationRetentionUnmount
					} else {
						retention = NavigationRetentionKeepStack
					}
				case 1:
					caps := [...]int{0, 2, 4, 16}
					maxCached = caps[rng.Intn(len(caps))]
				case 2:
					headerMode = NavigationHeaderMode(rng.Intn(3))
				case 3:
					animate = !animate
				case 4:
					rtl = !rtl
					popOnEscape = !popOnEscape
					interceptBack = rng.Intn(4) == 0
				}
				modeFlips++
				h.w.invalidate(root)
			})
		case 10:
			// Scroll active page container and focus one of its buttons.
			activePrefix := fmt.Sprintf("root/nav/p%d", nav.CurrentID())
			h.do(func() {
				if st := h.w.states[activePrefix+"/sc"]; st != nil {
					st.setScroll(Point{Y: float32(rng.Intn(80))})
					h.w.markDirty()
				}
			})
			target := activePrefix + "/sc/b0"
			if rng.Intn(2) == 1 {
				target = activePrefix + "/sc/b1"
			}
			if h.Find(target) != nil {
				h.Focus(target)
			}
		case 11:
			// Advance clock (including mid-flight animation ticks and full settle).
			if rng.Intn(2) == 0 {
				h.Advance(50 * time.Millisecond)
			} else {
				h.Advance(350 * time.Millisecond)
			}
		case 12:
			motionIdx = (motionIdx + 1) % len(motionModes)
			setTestMotionMode(h, motionModes[motionIdx])
		case 13:
			if h.Find("root/nav/header/back") != nil {
				_ = h.Click("root/nav/header/back")
			} else if popOnEscape {
				_ = h.Press("escape")
			}
		}

		// Active page semantic label must match Current().
		if got := h.Find("root/cur").Label; got != nav.Current() {
			t.Fatalf("nav stack seed %d step %d: cur text = %q, want %q", seed, step, got, nav.Current())
		}
		var slotErr error
		h.do(func() { slotErr = checkSlots(h.w) })
		if slotErr != nil {
			t.Fatalf("nav stack seed %d step %d: %v", seed, step, slotErr)
		}
		noErrors(t, h)
	}

	// Settle back to a single root page and verify zero state/view/snapshot leak.
	h.do(func() {
		animate = false
		headerMode = NavigationHeaderAuto
		retention = NavigationRetentionKeepStack
		nav.Reset("r0")
		h.w.invalidate(root)
	})
	h.Advance(400 * time.Millisecond)
	ns := h.w.states["root/nav"].comp.(*navStackState)
	if len(ns.pages) != 1 {
		t.Fatalf("nav stack seed %d: leaked snapshots after Reset: len(ns.pages)=%d, want 1", seed, len(ns.pages))
	}
	if len(h.w.views) != baseViews {
		t.Fatalf("nav stack seed %d: leaked views after Reset: len(views)=%d, want %d", seed, len(h.w.views), baseViews)
	}
	if len(h.w.states) > baseStates+1 {
		t.Fatalf("nav stack seed %d: leaked states after Reset: len(states)=%d, baseline=%d", seed, len(h.w.states), baseStates)
	}
	if pushes == 0 || pops == 0 || backFwds == 0 || replaces == 0 || resets == 0 || modeFlips == 0 || navCallbacks == 0 {
		t.Fatalf("nav stack seed %d incomplete coverage: pushes=%d pops=%d backFwds=%d replaces=%d resets=%d modeFlips=%d navCallbacks=%d",
			seed, pushes, pops, backFwds, replaces, resets, modeFlips, navCallbacks)
	}
	noErrors(t, h)
}

func testIncrementalTabsWithSteps(t *testing.T, seed int64, steps int) {
	t.Helper()
	type fuzzTab struct {
		key, title string
		pinned     bool
		disabled   bool
	}
	rng := rand.New(rand.NewSource(seed))
	tabs := []fuzzTab{
		{key: "p0", title: "Pin0", pinned: true},
		{key: "a", title: "Tab A"},
		{key: "b", title: "Tab B"},
		{key: "c", title: "Tab C"},
	}
	nextKey := 1
	selected := "a"
	vertical := false
	dir := LayoutDirectionLeftToRight
	pos := TabIndicatorEnd
	explicitPos := false
	customStyle := false
	reorderFn := func(key string, to int) {
		from := slices.IndexFunc(tabs, func(it fuzzTab) bool { return it.key == key })
		if from < 0 || to < 0 || to >= len(tabs) {
			return
		}
		it := tabs[from]
		tabs = slices.Delete(tabs, from, from+1)
		tabs = slices.Insert(tabs, to, it)
	}
	root := newView(func(*Cx) Element {
		bar := Tabs("tabs", selected).
			OnSelect(func(_ *Cx, key string) { selected = key }).
			OnReorder(func(_ *Cx, key string, to int) { reorderFn(key, to) }).
			OnClose(func(_ *Cx, key string) {
				if idx := slices.IndexFunc(tabs, func(it fuzzTab) bool { return it.key == key }); idx >= 0 && len(tabs) > 1 {
					tabs = slices.Delete(tabs, idx, idx+1)
				}
			})
		if vertical {
			bar.Vertical().Width(180).Height(200)
		} else {
			bar.Width(320)
		}
		if explicitPos {
			bar.IndicatorPosition(pos)
		}
		if customStyle {
			bar.TabStyle(PartStyle{
				Base:     func(s *Style) { s.PaddingX(8) },
				Selected: func(s *Style) { s.Background(RGB(0xddeeff)) },
			})
		}
		for _, it := range tabs {
			bar.Add(Tab(it.key, it.title).Pinned(it.pinned).Disabled(it.disabled))
		}
		return Div().ID("root").LayoutDirection(dir).Child(bar)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 420, Height: 260, ManualClock: true, verifyIncremental: true})
	defer h.Close()

	positions := []TabIndicatorPosition{TabIndicatorBottom, TabIndicatorTop, TabIndicatorStart, TabIndicatorEnd}
	for step := range steps {
		switch rng.Intn(8) {
		case 0:
			update(h, root, func() { vertical = !vertical })
		case 1:
			update(h, root, func() {
				if dir == LayoutDirectionLeftToRight {
					dir = LayoutDirectionRightToLeft
				} else {
					dir = LayoutDirectionLeftToRight
				}
			})
		case 2:
			update(h, root, func() {
				explicitPos = rng.Intn(2) == 1
				pos = positions[rng.Intn(len(positions))]
			})
		case 3:
			update(h, root, func() {
				selected = tabs[rng.Intn(len(tabs))].key
			})
		case 4:
			update(h, root, func() {
				idx := rng.Intn(len(tabs))
				if rng.Intn(2) == 0 {
					tabs[idx].pinned = !tabs[idx].pinned
				} else {
					tabs[idx].disabled = !tabs[idx].disabled
				}
			})
		case 5:
			update(h, root, func() {
				if len(tabs) < 8 {
					k := fmt.Sprintf("t%d", nextKey)
					nextKey++
					tabs = append(tabs, fuzzTab{key: k, title: "Item " + k})
				} else if len(tabs) > 2 {
					rm := rng.Intn(len(tabs))
					if tabs[rm].key == selected {
						selected = tabs[(rm+1)%len(tabs)].key
					}
					tabs = slices.Delete(tabs, rm, rm+1)
				}
			})
		case 6:
			update(h, root, func() { customStyle = !customStyle })
		case 7:
			h.Focus("root/tabs")
			if vertical {
				if rng.Intn(2) == 0 {
					must(t, h.Press("alt-up"))
				} else {
					must(t, h.Press("alt-down"))
				}
			} else {
				if rng.Intn(2) == 0 {
					must(t, h.Press("alt-left"))
				} else {
					must(t, h.Press("alt-right"))
				}
			}
		}
		if errs := h.Errors(); len(errs) != 0 {
			t.Fatalf("tabs seed %d step %d: %v", seed, step, errs[0])
		}
		var slotErr error
		h.do(func() { slotErr = checkSlots(h.w) })
		if slotErr != nil {
			t.Fatalf("tabs seed %d step %d: %v", seed, step, slotErr)
		}
	}
}

func testIncrementalTabsOverflowWithSteps(t *testing.T, seed int64, steps int) {
	t.Helper()
	rng := rand.New(rand.NewSource(seed))
	modes := []TabOverflowMode{TabOverflowScroll, TabOverflowScrollMenu, TabOverflowMenu}
	mode := TabOverflowScrollMenu
	vertical := false
	size := float32(220)
	selected := "t0"
	pinnedFirst := true
	root := newView(func(*Cx) Element {
		bar := Tabs("tabs", selected).Overflow(mode).
			OnSelect(func(_ *Cx, key string) { selected = key })
		if vertical {
			bar.Vertical().Width(140).Height(size)
		} else {
			bar.Width(size)
		}
		for i := range 9 {
			bar.Add(Tab(fmt.Sprint("t", i), fmt.Sprintf("Doc %d", i)).Pinned(pinnedFirst && i == 0))
		}
		return Div().ID("root").Child(bar)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 640, Height: 420, ManualClock: true, verifyIncremental: true})
	defer h.Close()

	for step := range steps {
		switch rng.Intn(6) {
		case 0:
			update(h, root, func() { mode = modes[rng.Intn(len(modes))] })
		case 1:
			update(h, root, func() { vertical = !vertical })
		case 2:
			update(h, root, func() { size = float32(110 + rng.Intn(500)) })
		case 3:
			update(h, root, func() { selected = fmt.Sprint("t", rng.Intn(9)) })
		case 4:
			update(h, root, func() { pinnedFirst = !pinnedFirst })
		case 5:
			if h.Find("root/tabs/overflow") != nil {
				_ = h.Click("root/tabs/overflow")
				if rng.Intn(2) == 0 {
					_ = h.Press("escape")
				} else if ov := h.Find("root/tabs/overflow/menu"); ov != nil && len(ov.Children) > 0 {
					pick := ov.Children[rng.Intn(len(ov.Children))].ID
					_ = h.Click(pick)
				}
			}
		}
		if errs := h.Errors(); len(errs) != 0 {
			t.Fatalf("tabs-overflow seed %d step %d: %v", seed, step, errs[0])
		}
		var slotErr error
		h.do(func() { slotErr = checkSlots(h.w) })
		if slotErr != nil {
			t.Fatalf("tabs-overflow seed %d step %d: %v", seed, step, slotErr)
		}
	}
}

func testIncrementalDnDWithSteps(t *testing.T, seed int64, steps int) {
	t.Helper()
	rng := rand.New(rand.NewSource(seed))
	ignoreGuard := true
	usePreview := false
	dir := LayoutDirectionLeftToRight
	root := newView(func(*Cx) Element {
		guard := Div().ID("guard")
		if ignoreGuard {
			guard.DragIgnore()
		}
		guard.Child(Button("btn", "X").Width(24).Height(20))
		return Div().ID("root").LayoutDirection(dir).Child(
			Div().ID("xscroll").Row().Width(180).Height(120).OverflowXScroll().Child(
				Div().ID("yscroll").Column().Width(340).Height(120).Shrink(0).OverflowYScroll().Child(
					Div().ID("src").Row().Width(340).Height(30).Shrink(0).Draggable("src").Child(guard),
					Div().ID("dst").Width(340).Height(30).Shrink(0).OnDrop(func(*Cx, DropEvent) {}),
					Div().Width(340).Height(240).Shrink(0),
				),
			),
		)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 180, ManualClock: true, verifyIncremental: true})
	defer h.Close()

	for step := range steps {
		switch rng.Intn(6) {
		case 0:
			update(h, root, func() { ignoreGuard = !ignoreGuard })
		case 1:
			update(h, root, func() { usePreview = !usePreview })
		case 2:
			update(h, root, func() {
				if dir == LayoutDirectionLeftToRight {
					dir = LayoutDirectionRightToLeft
				} else {
					dir = LayoutDirectionLeftToRight
				}
			})
		case 3:
			_ = h.StartDrag("root/xscroll/yscroll/src")
			if usePreview {
				h.do(func() {
					if d := h.w.interact.dnd; d != nil && d.active {
						d.preview = &dragPreview{label: "Dragged", count: 1 + rng.Intn(4)}
						d.indicator = dragIndicator{
							active:   true,
							kind:     indicatorLine,
							rect:     Rect{X: 10, Y: 40, Width: 100, Height: 2},
							startDot: true,
						}
					}
				})
			}
			_ = h.DragOverAt("root/xscroll", float32(2+rng.Intn(174)), float32(2+rng.Intn(114)))
			h.Advance(30 * time.Millisecond)
		case 4:
			h.Drop()
		case 5:
			_ = h.Press("escape")
			h.Drop()
		}
		if errs := h.Errors(); len(errs) != 0 {
			t.Fatalf("dnd seed %d step %d: %v", seed, step, errs[0])
		}
		var slotErr error
		h.do(func() { slotErr = checkSlots(h.w) })
		if slotErr != nil {
			t.Fatalf("dnd seed %d step %d: %v", seed, step, slotErr)
		}
	}
}
