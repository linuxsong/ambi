package ui

import (
	"slices"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/agent"
)

type testRadioZoom int

type testRadioStructWithInterface struct {
	label string
	extra any
}

var (
	testRadioSelectAction = NewActionOf[string]("test.radio.select", Interact)
	testRadioOrderAction  = NewActionOf[int]("test.radio.order", Mutate)
)

func runRadioModes(t *testing.T, fn func(t *testing.T, verify bool)) {
	t.Helper()
	for _, verify := range []bool{false, true} {
		name := "normal"
		if verify {
			name = "verify"
		}
		t.Run(name, func(t *testing.T) {
			fn(t, verify)
		})
	}
}

func newRadioHeadless(t *testing.T, v View, opts HeadlessOptions, verify bool) *Headless {
	t.Helper()
	if opts.Width == 0 {
		opts.Width = 400
	}
	if opts.Height == 0 {
		opts.Height = 300
	}
	opts.verifyIncremental = verify
	h := NewHeadless(v, opts)
	t.Cleanup(h.Close)
	return h
}

func isChecked(t *testing.T, h *Headless, id string) bool {
	t.Helper()
	n := h.Find(id)
	if n == nil || n.Checked == nil {
		t.Fatalf("%s: missing radio or checked state: %+v", id, n)
	}
	return *n.Checked
}

func TestRadioControlledSelectionAndIsolation(t *testing.T) {
	runRadioModes(t, func(t *testing.T, verify bool) {
		// Unmatched selected value leaves the entire group unchecked.
		outer := "none"
		inner := 2
		other := "auto"
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Gap(8).Child(
				Button("before", "Before"),
				RadioGroup("outer", outer).Label("Outer").
					OnSelect(func(cx *Cx, v string) { outer = v }).
					Child(
						Radio("auto", "auto").Text("Auto"),
						Radio("manual", "manual").Text("Manual"),
						RadioGroup("inner", inner).Label("Inner").
							OnSelect(func(cx *Cx, v int) { inner = v }).
							Child(
								Radio("one", 1).Text("One"),
								Radio("two", 2).Text("Two"),
							),
					),
				RadioGroup("second", other).Label("Second").
					OnSelect(func(cx *Cx, v string) { other = v }).
					Child(
						Radio("auto", "auto").Text("Auto 2"),
						Radio("manual", "manual").Text("Manual 2"),
					),
				Button("after", "After"),
			)
		})
		h := newRadioHeadless(t, v, HeadlessOptions{}, verify)
		noErrors(t, h)

		// No match in outer -> all unchecked.
		if isChecked(t, h, "root/outer/auto") || isChecked(t, h, "root/outer/manual") {
			t.Fatal("unmatched outer group should have no checked radio")
		}
		// Inner and second groups keep their own selections independently.
		if isChecked(t, h, "root/outer/inner/one") || !isChecked(t, h, "root/outer/inner/two") {
			t.Fatal("inner group selection mismatch")
		}
		if !isChecked(t, h, "root/second/auto") || isChecked(t, h, "root/second/manual") {
			t.Fatal("second group selection mismatch")
		}

		// Selecting in second does not affect outer even though values match ("manual").
		must(t, h.Click("root/second/manual"))
		if other != "manual" || outer != "none" || !isChecked(t, h, "root/second/manual") || isChecked(t, h, "root/outer/manual") {
			t.Fatalf("second group affected outer: outer=%q other=%q", outer, other)
		}

		// Selecting in inner does not affect outer.
		must(t, h.Click("root/outer/inner/one"))
		if inner != 1 || outer != "none" || !isChecked(t, h, "root/outer/inner/one") {
			t.Fatalf("inner group affected outer: outer=%q inner=%d", outer, inner)
		}

		// Tab order respects nested groups: outer stop -> inner stop -> second stop.
		h.Focus("root/before")
		must(t, h.Press("tab"))
		if got := h.Focused(); got != "root/outer/auto" {
			t.Fatalf("Tab to outer group: %q", got)
		}
		// Arrow inside outer does not enter inner group.
		must(t, h.Press("down"))
		if got := h.Focused(); got != "root/outer/manual" || outer != "manual" {
			t.Fatalf("outer down arrow: focus=%q outer=%q", got, outer)
		}
		must(t, h.Press("down"))
		if got := h.Focused(); got != "root/outer/auto" || outer != "auto" {
			t.Fatalf("outer wrap arrow: focus=%q outer=%q", got, outer)
		}
		must(t, h.Press("tab"))
		if got := h.Focused(); got != "root/outer/inner/one" {
			t.Fatalf("Tab to inner group: %q", got)
		}
		must(t, h.Press("tab"))
		if got := h.Focused(); got != "root/second/manual" {
			t.Fatalf("Tab to second group: %q", got)
		}
		must(t, h.Press("tab"))
		if got := h.Focused(); got != "root/after" {
			t.Fatalf("Tab past groups: %q", got)
		}
		noErrors(t, h)
	})
}

func TestRadioDispatchRules(t *testing.T) {
	runRadioModes(t, func(t *testing.T, verify bool) {
		var log []string
		bothSel := 0
		actSel := "a"
		inertSel := 0
		disabledGroup := false
		disabledClicks := 0

		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Gap(8).
				On(testRadioOrderAction.Handle(func(cx *Cx, v int) error {
					log = append(log, "action")
					bothSel = v
					return nil
				})).
				On(testRadioSelectAction.Handle(func(cx *Cx, v string) error {
					actSel = v
					return nil
				})).
				Child(
					RadioGroup("both", bothSel).
						OnSelect(func(cx *Cx, v int) {
							log = append(log, "select")
							bothSel = v
						}).
						Action(testRadioOrderAction).
						Child(Radio("zero", 0).Text("Zero"), Radio("one", 1).Text("One")),
					RadioGroup("act", actSel).
						Action(testRadioSelectAction).
						Child(Radio("a", "a").Text("A"), Radio("b", "b").Text("B")),
					RadioGroup("inert", inertSel).
						Child(Radio("x", 0).Text("X"), Radio("y", 1).Text("Y")),
					RadioGroup("dis", 0).Disabled(disabledGroup).
						OnSelect(func(cx *Cx, v int) { disabledClicks++ }).
						Child(Radio("d0", 0).Text("D0"), Radio("d1", 1).Text("D1")),
				)
		})
		h := newRadioHeadless(t, v, HeadlessOptions{}, verify)
		noErrors(t, h)

		// Clicking already checked choice does not dispatch OnSelect or Action.
		must(t, h.Click("root/both/zero"))
		h.Focus("root/both/zero")
		must(t, h.Press("space"))
		must(t, h.Press("enter"))
		if len(log) != 0 {
			t.Fatalf("re-selecting checked radio dispatched: %v", log)
		}

		// Selecting an unchecked choice runs OnSelect first, then Action.
		must(t, h.Click("root/both/one"))
		if bothSel != 1 || !slices.Equal(log, []string{"select", "action"}) {
			t.Fatalf("both OnSelect+Action: sel=%d log=%v", bothSel, log)
		}

		// Re-selecting the newly checked choice does not dispatch again.
		log = nil
		must(t, h.Click("root/both/one"))
		if len(log) != 0 {
			t.Fatalf("re-selecting newly checked radio dispatched: %v", log)
		}

		// Action-only group works and allows Interact-level Agent OpToggle.
		c := hello(t, h, agent.CapInteract)
		obs, err := c.Observe(agent.ObserveParams{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: "root/act/b", Op: agent.OpToggle}); err != nil {
			t.Fatalf("Interact agent toggle on Action-only radio: %v", err)
		}
		if actSel != "b" || !isChecked(t, h, "root/act/b") {
			t.Fatalf("Action-only toggle: actSel=%q", actSel)
		}

		// Inert group (neither OnSelect nor Action) produces no effect and no errors.
		must(t, h.Click("root/inert/y"))
		if inertSel != 0 || !isChecked(t, h, "root/inert/x") || isChecked(t, h, "root/inert/y") {
			t.Fatal("inert group changed state")
		}

		// Group Disabled propagates to every item.
		update(h, v, func() { disabledGroup = true })
		for _, id := range []string{"root/dis/d0", "root/dis/d1"} {
			if n := h.Find(id); n == nil || !n.Disabled {
				t.Fatalf("%s should be disabled: %+v", id, n)
			}
		}
		must(t, h.Click("root/dis/d1"))
		if disabledClicks != 0 {
			t.Fatalf("disabled group received %d clicks", disabledClicks)
		}
		obs, err = c.Observe(agent.ObserveParams{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: "root/dis/d1", Op: agent.OpToggle}); agent.ErrorCode(err) != agent.ErrDisabled {
			t.Fatalf("disabled radio agent toggle: %v, want ErrDisabled", err)
		}
		noErrors(t, h)
	})
}

func TestRadioErrors(t *testing.T) {
	t.Run("outside-group", func(t *testing.T) {
		runRadioModes(t, func(t *testing.T, verify bool) {
			v := newView(func(*Cx) Element {
				return Div().ID("root").Column().Child(
					Radio("lone", 1).Text("Lone"),
				)
			})
			h := newRadioHeadless(t, v, HeadlessOptions{}, verify)
			// Frame builds normally and draws the radio unchecked.
			if n := h.Find("root/lone"); n == nil || n.Role != "radio" || n.Checked == nil || *n.Checked {
				t.Fatalf("outside-group radio: %+v", n)
			}
			errs := h.Errors()
			if len(errs) == 0 || !strings.Contains(errs[0].Error(), "root/lone") || !strings.Contains(errs[0].Error(), "RadioGroup") {
				t.Fatalf("expected outside-group error, got %v", errs)
			}
			// Selecting it has no effect.
			must(t, h.Click("root/lone"))
			if isChecked(t, h, "root/lone") {
				t.Fatal("outside-group radio became checked")
			}
		})
	})

	t.Run("type-mismatch", func(t *testing.T) {
		runRadioModes(t, func(t *testing.T, verify bool) {
			zoom := testRadioZoom(100)
			clicks := 0
			v := newView(func(*Cx) Element {
				return RadioGroup("zoom", zoom).Label("Zoom").
					OnSelect(func(_ *Cx, z testRadioZoom) { zoom = z; clicks++ }).
					Child(
						Radio("half", 50).Text("50%"), // int, group expects testRadioZoom
						Radio("actual", testRadioZoom(100)).Text("100%"),
						Radio("double", testRadioZoom(200)).Text("200%"),
					)
			})
			h := newRadioHeadless(t, v, HeadlessOptions{}, verify)
			// Frame still builds; valid items work, mismatched item is unchecked and inert.
			if isChecked(t, h, "zoom/half") || !isChecked(t, h, "zoom/actual") {
				t.Fatal("type-mismatched radio state wrong")
			}
			errs := h.Errors()
			if len(errs) == 0 {
				t.Fatal("expected type mismatch error")
			}
			msg := errs[0].Error()
			for _, want := range []string{"half", "int", "zoom", "testRadioZoom"} {
				if !strings.Contains(msg, want) {
					t.Errorf("error %q missing %q", msg, want)
				}
			}
			// Clicking mismatched radio has no effect.
			must(t, h.Click("zoom/half"))
			if clicks != 0 || zoom != 100 {
				t.Fatalf("mismatched radio dispatched: clicks=%d zoom=%d", clicks, zoom)
			}
			// Arrows on valid items skip the mismatched radio.
			h.Focus("zoom/actual")
			must(t, h.Press("down"))
			if got := h.Focused(); got != "zoom/double" || zoom != 200 {
				t.Fatalf("down from actual: focus=%q zoom=%d", got, zoom)
			}
			must(t, h.Press("down"))
			if got := h.Focused(); got != "zoom/actual" || zoom != 100 {
				t.Fatalf("wrap around skipped mismatched item: focus=%q zoom=%d", got, zoom)
			}
		})
	})

	t.Run("duplicate-value", func(t *testing.T) {
		runRadioModes(t, func(t *testing.T, verify bool) {
			sel := 1
			firstDisabled := false
			v := newView(func(*Cx) Element {
				return Div().ID("root").Column().Child(
					Button("before", "Before"),
					RadioGroup("dup", sel).Label("Dup").
						OnSelect(func(_ *Cx, v int) { sel = v }).
						Child(
							Radio("first", 1).Text("First").Disabled(firstDisabled),
							Radio("second", 1).Text("Second"),
							Radio("third", 2).Text("Third"),
						),
					Button("after", "After"),
				)
			})
			h := newRadioHeadless(t, v, HeadlessOptions{}, verify)
			// Only the first item with value 1 is checked.
			if !isChecked(t, h, "root/dup/first") || isChecked(t, h, "root/dup/second") || isChecked(t, h, "root/dup/third") {
				t.Fatal("only first duplicate should be checked")
			}
			errs := h.Errors()
			if len(errs) == 0 || !strings.Contains(errs[0].Error(), "root/dup/second") || !strings.Contains(errs[0].Error(), "duplicate") {
				t.Fatalf("expected duplicate value error, got %v", errs)
			}
			// Tab stop is the first item, never the duplicate.
			h.Focus("root/before")
			must(t, h.Press("tab"))
			if got := h.Focused(); got != "root/dup/first" {
				t.Fatalf("Tab stop with duplicate selected: %q", got)
			}
			must(t, h.Press("tab"))
			if got := h.Focused(); got != "root/after" {
				t.Fatalf("Tab out of duplicate group: %q", got)
			}
			// Even when no item matches and the first is disabled, the duplicate
			// cannot become the Tab stop; Tab lands on the third item.
			update(h, v, func() { sel = 99; firstDisabled = true })
			h.Focus("root/before")
			must(t, h.Press("tab"))
			if got := h.Focused(); got != "root/dup/third" {
				t.Fatalf("Tab stop when first disabled: %q, want root/dup/third", got)
			}
		})
	})

	t.Run("interface-type", func(t *testing.T) {
		runRadioModes(t, func(t *testing.T, verify bool) {
			clicks := 0
			// Use uncomparable dynamic values (slices) inside interfaces to prove
			// == is never executed and never panics.
			v := newView(func(*Cx) Element {
				return Div().ID("root").Column().Child(
					RadioGroup[any]("iface", []int{1}).
						OnSelect(func(_ *Cx, _ any) { clicks++ }).
						Child(
							Radio[any]("a", []int{1}).Text("A"),
							Radio[any]("b", "b").Text("B"),
						),
					RadioGroup("struct-iface", testRadioStructWithInterface{label: "x", extra: []int{1}}).
						OnSelect(func(_ *Cx, _ testRadioStructWithInterface) { clicks++ }).
						Child(
							Radio("sa", testRadioStructWithInterface{label: "x", extra: []int{1}}).Text("SA"),
							Radio("sb", testRadioStructWithInterface{label: "y", extra: 2}).Text("SB"),
						),
				)
			})
			h := newRadioHeadless(t, v, HeadlessOptions{}, verify)
			// Frame builds normally; all radios unchecked.
			for _, id := range []string{"root/iface/a", "root/iface/b", "root/struct-iface/sa", "root/struct-iface/sb"} {
				if isChecked(t, h, id) {
					t.Errorf("%s should be unchecked for interface value type", id)
				}
			}
			errs := h.Errors()
			if len(errs) < 2 {
				t.Fatalf("expected 2 interface-type errors, got %v", errs)
			}
			if !strings.Contains(errs[0].Error(), "root/iface") || !strings.Contains(errs[1].Error(), "root/struct-iface") {
				t.Fatalf("unexpected interface-type errors: %v", errs)
			}
			must(t, h.Click("root/iface/b"))
			must(t, h.Click("root/struct-iface/sb"))
			if clicks != 0 {
				t.Fatalf("interface-type groups dispatched %d clicks", clicks)
			}
		})
	})

	t.Run("type-check-cached-zero-allocs", func(t *testing.T) {
		// Prime the cache for both a valid and an interface type.
		if radioTypeContainsInterface[testRadioZoom]() {
			t.Fatal("testRadioZoom should not contain interface")
		}
		if !radioTypeContainsInterface[testRadioStructWithInterface]() {
			t.Fatal("testRadioStructWithInterface should contain interface")
		}
		if allocs := testing.AllocsPerRun(100, func() {
			if radioTypeContainsInterface[testRadioZoom]() {
				t.Fatal("unexpected")
			}
			if !radioTypeContainsInterface[testRadioStructWithInterface]() {
				t.Fatal("unexpected")
			}
		}); allocs != 0 {
			t.Fatalf("cached type check allocated %.2f times per run, want 0", allocs)
		}
	})
}

func TestRadioFieldNamingAndFocus(t *testing.T) {
	runRadioModes(t, func(t *testing.T, verify bool) {
		size := 1
		v := newView(func(*Cx) Element {
			return Div().ID("root").Column().Gap(12).Child(
				Field("Size", RadioGroup("size", size).
					OnSelect(func(_ *Cx, s int) { size = s }).
					Child(
						Radio("s", 0).Text("Small"),
						Radio("m", 1).Text("Medium"),
						Field("Ignored field label", Radio("l", 2).Text("Large")),
					)),
			)
		})
		h := newRadioHeadless(t, v, HeadlessOptions{}, verify)
		noErrors(t, h)
		if n := h.Find("root/size"); n == nil || n.Label != "Size" || n.Role != "radiogroup" {
			t.Fatalf("group named by Field: %+v", n)
		}
		// Radio with its own text keeps its own name rather than taking Field's label.
		if n := h.Find("root/size/l"); n == nil || n.Label != "Large" {
			t.Fatalf("radio named by own text: %+v", n)
		}
		// Clicking the Field label focuses the group's selected radio.
		b := h.Find("root/size").Bounds
		h.Focus("")
		h.ClickAt(b[0]+4, b[1]-8)
		if got := h.Focused(); got != "root/size/m" {
			t.Fatalf("click Field label focused %q, want root/size/m", got)
		}
	})
}

func TestRadioKeyboardAndRTL(t *testing.T) {
	runRadioModes(t, func(t *testing.T, verify bool) {
		for _, rtl := range []bool{false, true} {
			t.Run(directionName(rtl), func(t *testing.T) {
				dir, nextKey, prevKey := controlDirection(rtl)
				sel := 0
				disabled := 1
				v := newView(func(*Cx) Element {
					return Div().ID("root").Column().Child(
						Button("before", "Before"),
						RadioGroup("g", sel).Row().Label("Choice").
							OnSelect(func(_ *Cx, v int) { sel = v }).
							Child(
								Radio("a", 0).Text("A").Disabled(disabled == 0),
								Radio("b", 1).Text("B").Disabled(disabled == 1),
								Radio("c", 2).Text("C").Disabled(disabled == 2),
							),
						Button("after", "After"),
					)
				})
				h := newRadioHeadless(t, v, HeadlessOptions{LayoutDirection: dir}, verify)
				noErrors(t, h)

				// Tab lands on checked radio.
				h.Focus("root/before")
				must(t, h.Press("tab"))
				if got := h.Focused(); got != "root/g/a" {
					t.Fatalf("Tab into group: %q", got)
				}
				// Next horizontal key skips disabled item b and selects c.
				must(t, h.Press(nextKey))
				if got := h.Focused(); got != "root/g/c" || sel != 2 || !isChecked(t, h, "root/g/c") {
					t.Fatalf("%s: focus=%q sel=%d", nextKey, got, sel)
				}
				// Wrapping next goes back to a.
				must(t, h.Press(nextKey))
				if got := h.Focused(); got != "root/g/a" || sel != 0 {
					t.Fatalf("%s wrap: focus=%q sel=%d", nextKey, got, sel)
				}
				// Previous horizontal key wraps to c.
				must(t, h.Press(prevKey))
				if got := h.Focused(); got != "root/g/c" || sel != 2 {
					t.Fatalf("%s wrap: focus=%q sel=%d", prevKey, got, sel)
				}

				// If the checked item is disabled, Tab lands on the first enabled item.
				update(h, v, func() { disabled = 2 })
				h.Focus("root/before")
				must(t, h.Press("tab"))
				if got := h.Focused(); got != "root/g/a" {
					t.Fatalf("Tab when checked item disabled: %q, want root/g/a", got)
				}
				noErrors(t, h)
			})
		}
	})
}

func TestRadioAgentToggleAndSemantics(t *testing.T) {
	runRadioModes(t, func(t *testing.T, verify bool) {
		sel := "small"
		calls := 0
		v := newView(func(*Cx) Element {
			return RadioGroup("size", sel).Label("Size").
				OnSelect(func(_ *Cx, v string) { sel = v; calls++ }).
				Child(
					Radio("small", "small").Text("Small"),
					Radio("large", "large").Text("Large"),
				)
		})
		h := newRadioHeadless(t, v, HeadlessOptions{}, verify)
		noErrors(t, h)

		g := h.Find("size")
		if g == nil || g.Role != "radiogroup" || g.Label != "Size" || len(g.Children) != 2 {
			t.Fatalf("radiogroup node: %+v", g)
		}
		small := h.Find("size/small")
		large := h.Find("size/large")
		if small.Role != "radio" || small.Label != "Small" || !*small.Checked {
			t.Fatalf("small radio: %+v", small)
		}
		if large.Role != "radio" || large.Label != "Large" || *large.Checked {
			t.Fatalf("large radio: %+v", large)
		}
		for _, wantOp := range []string{agent.OpActivate, agent.OpToggle, agent.OpFocus} {
			if !slices.Contains(small.Actions, wantOp) || !slices.Contains(large.Actions, wantOp) {
				t.Fatalf("radio actions missing %s: small=%v large=%v", wantOp, small.Actions, large.Actions)
			}
		}

		axRoot := presentAX(t, h)
		if ax := findAX(axRoot, "size"); ax == nil || ax.Role != "radiogroup" || ax.Label != "Size" {
			t.Fatalf("AX radiogroup: %+v", ax)
		}
		if ax := findAX(axRoot, "size/small"); ax == nil || ax.Role != "radio" || ax.Checked != 1 {
			t.Fatalf("AX checked radio: %+v", ax)
		}
		if ax := findAX(axRoot, "size/large"); ax == nil || ax.Role != "radio" || ax.Checked != 0 {
			t.Fatalf("AX unchecked radio: %+v", ax)
		}

		c := hello(t, h, agent.CapMutate)
		obs, err := c.Observe(agent.ObserveParams{})
		if err != nil {
			t.Fatal(err)
		}
		// Toggling already checked item is a no-op.
		if _, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: "size/small", Op: agent.OpToggle}); err != nil {
			t.Fatal(err)
		}
		if calls != 0 || sel != "small" {
			t.Fatalf("toggling checked radio dispatched: calls=%d sel=%q", calls, sel)
		}
		// Toggling unchecked item requests selecting it.
		if _, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: "size/large", Op: agent.OpToggle}); err != nil {
			t.Fatal(err)
		}
		if calls != 1 || sel != "large" || !isChecked(t, h, "size/large") || isChecked(t, h, "size/small") {
			t.Fatalf("toggling unchecked radio: calls=%d sel=%q", calls, sel)
		}
		noErrors(t, h)
	})
}

func TestRadioInvalidAcrossEmbed(t *testing.T) {
	runRadioModes(t, func(t *testing.T, verify bool) {
		invalid := false
		header := newView(func(*Cx) Element { return Text("Size").ID("title") })
		choices := newView(func(*Cx) Element {
			return Column(Radio("a", 0).Text("A"), Radio("b", 1).Text("B"))
		})
		root := newView(func(*Cx) Element {
			return RadioGroup("g", 0).Label("Size").Invalid(invalid).Child(Embed(header), Embed(choices))
		})
		h := newRadioHeadless(t, root, HeadlessOptions{}, verify)
		title := presentedNode(h, "g/title").nodeBuild
		th := h.w.app.theme
		for _, bad := range []bool{true, false} {
			update(h, root, func() { invalid = bad })
			noErrors(t, h)
			if presentedNode(h, "g/title").nodeBuild != title {
				t.Fatal("changing Invalid rebuilt the unrelated header")
			}
			for id, want := range map[string]Color{"g/a": th.AccentFill, "g/b": th.BorderStrong} {
				if bad {
					want = th.Danger
				}
				if got := presentedNode(h, id).children[0].style.borderC; got != want {
					t.Fatalf("Invalid(%t): %s border = %v, want %v", bad, id, got, want)
				}
			}
			if h.Find("g").Invalid != bad || findAX(presentAX(t, h), "g").Invalid != bad {
				t.Fatalf("group semantics out of sync with Invalid(%t)", bad)
			}
		}
	})
}

func TestRadioViewReuseAndReplay(t *testing.T) {
	runRadioModes(t, func(t *testing.T, verify bool) {
		sel := 0
		tag := "v1"
		var pickedTag string
		var pickedVal int
		prefixDup := false
		suffixDup := false
		innerDup := false
		typeMismatch := false
		inGroup := true

		header := newView(func(*Cx) Element {
			return Div().ID("hdr").Child(Text("Choose a size"))
		})
		choices := newView(func(*Cx) Element {
			col := Div().ID("choices").Column().Gap(4).Child(
				Radio("a", 0).Text("A"),
				Radio("b", 1).Text("B"),
			)
			if innerDup {
				col.Child(Radio("b-dup", 1).Text("B dup"))
			}
			if typeMismatch {
				col.Child(Radio("bad", "str").Text("Bad"))
			}
			return col
		})
		root := newView(func(*Cx) Element {
			curTag := tag
			if !inGroup {
				return Div().ID("root").Column().Child(Embed(header), Embed(choices))
			}
			g := RadioGroup("g", sel).Label("Group").
				OnSelect(func(_ *Cx, v int) {
					pickedTag, pickedVal = curTag, v
					sel = v
				})
			if prefixDup {
				g.Child(Radio("pre", 0).Text("Pre"))
			}
			g.Child(Embed(header), Embed(choices))
			if suffixDup {
				g.Child(Radio("suf", 1).Text("Suf"))
			}
			return Div().ID("root").Column().Child(g)
		})

		h := newRadioHeadless(t, root, HeadlessOptions{}, verify)
		noErrors(t, h)
		viewOutput := func(v View) uint64 {
			var out uint64
			h.do(func() {
				if e := h.w.views[v]; e != nil {
					out = e.output
				}
			})
			return out
		}
		headerOut := viewOutput(header)
		choicesOut := viewOutput(choices)
		if headerOut == 0 || choicesOut == 0 {
			t.Fatalf("initial outputs missing: header=%d choices=%d", headerOut, choicesOut)
		}
		if !isChecked(t, h, "root/g/choices/a") || isChecked(t, h, "root/g/choices/b") {
			t.Fatal("initial selection wrong")
		}

		// 1. Stable outer re-render (same selected, new OnSelect closure tag):
		// both header and choices views are reused, yet clicking invokes the latest closure.
		var reusedBefore int
		h.do(func() { reusedBefore = h.w.reusedViews })
		update(h, root, func() { tag = "v2" })
		var reusedAfter int
		h.do(func() { reusedAfter = h.w.reusedViews })
		if viewOutput(header) != headerOut || viewOutput(choices) != choicesOut || reusedAfter <= reusedBefore {
			t.Fatalf("stable frame did not reuse child views: header=%d->%d choices=%d->%d reused=%d->%d",
				headerOut, viewOutput(header), choicesOut, viewOutput(choices), reusedBefore, reusedAfter)
		}
		must(t, h.Click("root/g/choices/b"))
		if pickedTag != "v2" || pickedVal != 1 || sel != 1 {
			t.Fatalf("reused child radio did not call latest OnSelect: tag=%q val=%d sel=%d", pickedTag, pickedVal, sel)
		}
		if viewOutput(choices) != choicesOut {
			t.Fatalf("clicking radio unnecessarily re-rendered choices view: %d -> %d", choicesOut, viewOutput(choices))
		}
		if isChecked(t, h, "root/g/choices/a") || !isChecked(t, h, "root/g/choices/b") {
			t.Fatal("selection did not update after click")
		}

		// 2. Outer selected changes: choices rebuilds without re-rendering, while
		// unrelated sibling header view keeps reusing.
		var rebuiltBefore int
		h.do(func() {
			reusedBefore = h.w.reusedViews
			rebuiltBefore = h.w.rebuiltViews
		})
		update(h, root, func() { sel = 0 })
		h.do(func() {
			reusedAfter = h.w.reusedViews
			rebuiltBefore = h.w.rebuiltViews - rebuiltBefore
		})
		if viewOutput(header) != headerOut || viewOutput(choices) != choicesOut {
			t.Fatalf("outer select re-rendered child views: header=%d->%d choices=%d->%d",
				headerOut, viewOutput(header), choicesOut, viewOutput(choices))
		}
		if !isChecked(t, h, "root/g/choices/a") || isChecked(t, h, "root/g/choices/b") {
			t.Fatal("outer select did not update choices checked state")
		}
		if reusedAfter <= reusedBefore {
			t.Fatalf("unrelated sibling view inside RadioGroup was not reused on outer select")
		}

		// 3. Suffix duplicate after reused choices view: replay detects it.
		errBefore := len(h.Errors())
		update(h, root, func() { suffixDup = true })
		if errs := h.Errors(); len(errs) != errBefore+1 || !strings.Contains(errs[errBefore].Error(), "root/g/suf") {
			t.Fatalf("suffix duplicate not detected after reused view: %v", errs[errBefore:])
		}
		update(h, root, func() { suffixDup = false })

		// 4. Prefix duplicate before choices view: choices cannot reuse stale checked state,
		// so pre becomes checked and choices/a becomes unchecked duplicate; removing pre restores a.
		errBefore = len(h.Errors())
		update(h, root, func() { prefixDup = true })
		if errs := h.Errors(); len(errs) != errBefore+1 || !strings.Contains(errs[errBefore].Error(), "root/g/choices/a") {
			t.Fatalf("prefix duplicate error missing: %v", errs[errBefore:])
		}
		if !isChecked(t, h, "root/g/pre") || isChecked(t, h, "root/g/choices/a") {
			t.Fatal("prefix duplicate did not uncheck choices/a")
		}
		errBefore = len(h.Errors())
		update(h, root, func() { prefixDup = false })
		if errs := h.Errors(); len(errs) != errBefore {
			t.Fatalf("unexpected error after removing prefix duplicate: %v", errs[errBefore:])
		}
		if !isChecked(t, h, "root/g/choices/a") {
			t.Fatal("choices/a did not become checked after removing prefix duplicate")
		}

		// 5. Inner duplicate and type mismatch errors replay when choices view is reused.
		errBefore = len(h.Errors())
		update(h, choices, func() { innerDup = true; typeMismatch = true })
		if errs := h.Errors(); len(errs) != errBefore+2 {
			t.Fatalf("expected 2 inner errors on build, got %v", errs[errBefore:])
		}
		errBefore = len(h.Errors())
		update(h, root, func() { tag = "v3" }) // choices is reused here!
		if errs := h.Errors(); len(errs) != errBefore+2 {
			t.Fatalf("expected 2 inner errors replayed on reuse, got %v", errs[errBefore:])
		}
		update(h, choices, func() { innerDup = false; typeMismatch = false })

		// 6. Moving choices out of RadioGroup and back in rebuilds properly.
		// Clear focus first so removing "root/g/choices/b" does not schedule an extra
		// focus-loss frame after commit.
		h.Focus("")
		errBefore = len(h.Errors())
		update(h, root, func() { inGroup = false })
		if errs := h.Errors(); len(errs) != errBefore+2 {
			t.Fatalf("expected 2 outside-group errors, got %v", errs[errBefore:])
		}
		if isChecked(t, h, "root/choices/a") || isChecked(t, h, "root/choices/b") {
			t.Fatal("radios moved outside group should be unchecked")
		}
		errBefore = len(h.Errors())
		update(h, root, func() { inGroup = true })
		if errs := h.Errors(); len(errs) != errBefore {
			t.Fatalf("unexpected errors after moving back into group: %v", errs[errBefore:])
		}
		if !isChecked(t, h, "root/g/choices/a") {
			t.Fatal("choices/a not checked after returning to group")
		}
	})
}
