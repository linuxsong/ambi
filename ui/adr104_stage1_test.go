package ui

import (
	"encoding/json"
	"math"
	"slices"
	"strings"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
)

func TestADR104Stage1SemAttrsLayoutAndZeroAlloc(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) == 8 {
		if got := unsafe.Sizeof(semAttrs{}); got != 192 {
			t.Fatalf("semAttrs size = %d, want 192", got)
		}
		if off := unsafe.Offsetof(semAttrs{}.headingLevel); off != 92 {
			t.Fatalf("semAttrs.headingLevel offset = %d, want 92", off)
		}
	}

	d := Div().ID("clean")
	for _, level := range []int{0, -1, -100} {
		allocs := testing.AllocsPerRun(100, func() {
			d.HeadingLevel(level)
		})
		if allocs != 0 {
			t.Fatalf("Div().HeadingLevel(%d) allocs = %v, want 0", level, allocs)
		}
		if d.sem != nil {
			t.Fatalf("Div().HeadingLevel(%d) unexpectedly allocated semAttrs", level)
		}
	}
}

func collectSemByRole(n *SemNode, role Role, out *[]*SemNode) {
	if n == nil {
		return
	}
	if n.Role == string(role) {
		*out = append(*out, n)
	}
	for _, c := range n.Children {
		collectSemByRole(c, role, out)
	}
}

func collectAXByRole(n *platform.AXNode, role Role, out *[]*platform.AXNode) {
	if n == nil {
		return
	}
	if n.Role == string(role) {
		*out = append(*out, n)
	}
	for _, c := range n.Children {
		collectAXByRole(c, role, out)
	}
}

func TestADR104Stage1DocumentRoles(t *testing.T) {
	if RoleDocument != "document" || RoleArticle != "article" || RoleParagraph != "paragraph" ||
		RoleBlockquote != "blockquote" || RoleListItem != "listitem" {
		t.Fatalf("unexpected document roles: doc=%q article=%q p=%q quote=%q li=%q",
			RoleDocument, RoleArticle, RoleParagraph, RoleBlockquote, RoleListItem)
	}

	hideBlockquote := false
	zeroOpacityPara := false
	v := newView(func(*Cx) Element {
		para := Div().Role(RoleParagraph).Child(Text("Paragraph body"))
		if zeroOpacityPara {
			para.Opacity(0)
		}
		quote := Div().Role(RoleBlockquote).Child(
			Div().Role(RoleParagraph).Child(Text("Quoted text")),
		)
		if hideBlockquote {
			quote.Hidden(true)
		}
		return Div().Role(RoleDocument).Child(
			Div().Role(RoleArticle).Child(
				para,
				quote,
				Div().Role(RoleList).Child(
					Div().Role(RoleListItem).Child(Text("Item one")),
					Div().Role(RoleListItem).Label("Explicit item").Child(Text("Item two")),
				),
			),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 480, Height: 360, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	tree := h.Tree()
	ax := presentAX(t, h)

	// Unkeyed document roles remain in the semantic and AX trees and never
	// auto-collect descendant text into Label.
	for _, tc := range []struct {
		role       Role
		wantCount  int
		wantLabels []string
	}{
		{RoleDocument, 1, []string{""}},
		{RoleArticle, 1, []string{""}},
		{RoleParagraph, 2, []string{"", ""}},
		{RoleBlockquote, 1, []string{""}},
		{RoleListItem, 2, []string{"", "Explicit item"}},
	} {
		var sNodes []*SemNode
		collectSemByRole(tree, tc.role, &sNodes)
		if len(sNodes) != tc.wantCount {
			t.Fatalf("%s SemNode count = %d, want %d", tc.role, len(sNodes), tc.wantCount)
		}
		var aNodes []*platform.AXNode
		collectAXByRole(ax, tc.role, &aNodes)
		if len(aNodes) != tc.wantCount {
			t.Fatalf("%s AXNode count = %d, want %d", tc.role, len(aNodes), tc.wantCount)
		}
		for i, wantLabel := range tc.wantLabels {
			if sNodes[i].ID != "" || aNodes[i].ID != "" {
				t.Errorf("%s[%d] unexpectedly has ID (%q / %q)", tc.role, i, sNodes[i].ID, aNodes[i].ID)
			}
			if sNodes[i].Label != wantLabel || aNodes[i].Label != wantLabel {
				t.Errorf("%s[%d] Label = (%q, %q), want %q", tc.role, i, sNodes[i].Label, aNodes[i].Label, wantLabel)
			}
		}
	}

	// Descendant statictext nodes stay independent.
	var textNodes []*SemNode
	collectSemByRole(tree, RoleText, &textNodes)
	if len(textNodes) != 4 {
		t.Fatalf("statictext nodes = %d, want 4", len(textNodes))
	}

	// Hidden and zero-opacity document structure nodes are omitted.
	update(h, v, func() {
		hideBlockquote = true
		zeroOpacityPara = true
	})
	noErrors(t, h)
	tree = h.Tree()
	ax = presentAX(t, h)
	var quotes []*SemNode
	collectSemByRole(tree, RoleBlockquote, &quotes)
	if len(quotes) != 0 {
		t.Fatalf("hidden RoleBlockquote remained in semantic tree: %+v", quotes)
	}
	var paras []*SemNode
	collectSemByRole(tree, RoleParagraph, &paras)
	if len(paras) != 0 {
		t.Fatalf("hidden/zero-opacity RoleParagraph remained: %+v", paras)
	}
	var axParas []*platform.AXNode
	collectAXByRole(ax, RoleParagraph, &axParas)
	if len(axParas) != 0 {
		t.Fatalf("hidden/zero-opacity RoleParagraph remained in AX tree: %+v", axParas)
	}
}

func TestADR104Stage1StaticListAndSeparatorContracts(t *testing.T) {
	checked := false
	sliderVal := float32(30)
	v := newView(func(*Cx) Element {
		return Div().ID("root").Column().Gap(6).Child(
			Div().ID("doc-list").Role(RoleList).Column().Child(
				Div().ID("item-btn").Role(RoleListItem).Row().Child(
					Text("Open item"),
					Button("btn", "Action").OnClick(func(*Cx) {}),
				),
				Div().ID("item-chk").Role(RoleListItem).Row().Child(
					Checkbox("chk", checked).Text("Done").OnToggle(func(_ *Cx, v bool) { checked = v }),
				),
				Div().ID("item-link").Role(RoleListItem).Row().Child(
					Rich(Span("Read spec").Link(func(*Cx) {})).ID("lnk"),
				),
			),
			Divider(), // omitted from semantics
			Divider().Role(RoleSeparator),
			Divider().ID("named-sep").Role(RoleSeparator),
			Slider("vol", sliderVal, 0, 100).Label("Volume").OnChange(func(_ *Cx, v float32) { sliderVal = v }),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 480, Height: 400, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	ax := presentAX(t, h)

	listSem := h.Find("root/doc-list")
	listAX := findAX(ax, "root/doc-list")
	if listSem == nil || listAX == nil || listSem.Role != string(RoleList) || listAX.Role != string(RoleList) {
		t.Fatalf("static list = sem:%+v ax:%+v", listSem, listAX)
	}
	if listSem.Count != nil || listSem.Multiselectable || listAX.Count != nil || listAX.Multiselectable {
		t.Fatalf("static list unexpectedly got virtual list props: sem=%+v ax=%+v", listSem, listAX)
	}
	for _, id := range []string{"root/doc-list/item-btn", "root/doc-list/item-chk", "root/doc-list/item-link"} {
		sn := h.Find(id)
		an := findAX(ax, id)
		if sn == nil || an == nil || sn.Role != string(RoleListItem) || an.Role != string(RoleListItem) {
			t.Fatalf("%s = sem:%+v ax:%+v, want RoleListItem", id, sn, an)
		}
		if sn.Selected || sn.Index != nil || len(sn.Actions) != 0 || an.Selected || an.Index != nil || len(an.Actions) != 0 {
			t.Fatalf("%s unexpectedly got selectable/interactive list item props: sem=%+v ax=%+v", id, sn, an)
		}
	}

	var sepSem []*SemNode
	collectSemByRole(h.Tree(), RoleSeparator, &sepSem)
	var sepAX []*platform.AXNode
	collectAXByRole(ax, RoleSeparator, &sepAX)
	if len(sepSem) != 2 || len(sepAX) != 2 {
		t.Fatalf("RoleSeparator count = sem:%d ax:%d, want 2 (default Divider omitted)", len(sepSem), len(sepAX))
	}
	for i := range sepSem {
		sn, an := sepSem[i], sepAX[i]
		if sn.Focused || sn.Value != "" || sn.Min != nil || sn.Max != nil || len(sn.Actions) != 0 {
			t.Errorf("static separator[%d] SemNode has interactive/range props: %+v", i, sn)
		}
		if an.Focused || an.Value != "" || an.Min != nil || an.Max != nil || len(an.Actions) != 0 {
			t.Errorf("static separator[%d] AXNode has interactive/range props: %+v", i, an)
		}
	}

	// Verify Slider keeps its range & adjustment path alongside static RoleSeparator.
	sl := h.Find("root/vol")
	slAX := findAX(ax, "root/vol")
	if sl == nil || slAX == nil || sl.Min == nil || *sl.Min != 0 || sl.Max == nil || *sl.Max != 100 ||
		!slices.Contains(sl.Actions, agent.OpSetValue) || !slices.Contains(slAX.Actions, "increment") {
		t.Fatalf("Slider lost range/adjustment props: sem=%+v ax=%+v", sl, slAX)
	}
}

func TestADR104Stage1HeadingLevelNormalization(t *testing.T) {
	t.Run("valid-levels-and-order-independence", func(t *testing.T) {
		treeModel := TreeOf([]*treeItem{{name: "n0", children: []*treeItem{{name: "n1"}}}},
			func(it *treeItem) string { return it.name },
			func(it *treeItem) []*treeItem { return it.children },
		)
		v := newView(func(*Cx) Element {
			return Div().ID("root").Column().Gap(4).Child(
				Div().HeadingLevel(1).Child(Text("Implicit H1")),
				Div().ID("h2").HeadingLevel(2).Role(RoleHeading).Child(Text("Heading before Role")),
				Div().ID("h3").Role(RoleHeading).HeadingLevel(3).Child(Text("Role before Heading")),
				Div().ID("h4").HeadingLevel(4).Label("Explicit H4").Child(Text("Ignored child text")),
				Div().ID("h5").HeadingLevel(5).Role(RoleNone).Child(Text("Reset RoleNone still derives")),
				Div().ID("h6").HeadingLevel(6).Child(Text("Implicit H6")),
				Div().HeadingLevel(2).HeadingLevel(0).Child(Text("Withdrawn heading")),
				Div().HeadingLevel(2).HeadingLevel(-5).Child(Text("Withdrawn negative")),
				Div().ID("explicit-cleared-a").Role(RoleHeading).HeadingLevel(3).HeadingLevel(0).Child(Text("Explicit A")),
				Div().ID("explicit-cleared-b").HeadingLevel(3).Role(RoleHeading).HeadingLevel(0).Child(Text("Explicit B")),
				Div().ID("explicit-cleared-c").HeadingLevel(3).HeadingLevel(0).Role(RoleHeading).Child(Text("Explicit C")),
				Div().ID("btn-cleared").HeadingLevel(2).Role(RoleButton).HeadingLevel(0).Label("Button OK"),
				Div().ID("scroll-h").Role(RoleHeading).OverflowYScroll().HeadingLevel(2).Height(30).Label("Scroll Heading"),
				Tree("tree", treeModel, func(_ *Cx, it *treeItem) Element { return Text(it.name) }).
					Expanded(func(key string) bool { return key == "n0" }).Height(60),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 480, Height: 600, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		ax := presentAX(t, h)
		var headings []*SemNode
		collectSemByRole(h.Tree(), RoleHeading, &headings)
		// Expected headings: Implicit H1, h2..h6, explicit-cleared-a/b/c, scroll-h = 10 headings.
		if len(headings) != 10 {
			t.Fatalf("RoleHeading count = %d, want 10 (withdrawn headings must revert to RoleNone)", len(headings))
		}
		if headings[0].ID != "" || headings[0].Level != 1 || headings[0].Label != "Implicit H1" {
			t.Fatalf("implicit H1 = %+v", headings[0])
		}
		for _, tc := range []struct {
			id    string
			level int
			label string
		}{
			{"root/h2", 2, "Heading before Role"},
			{"root/h3", 3, "Role before Heading"},
			{"root/h4", 4, "Explicit H4"},
			{"root/h5", 5, "Reset RoleNone still derives"},
			{"root/h6", 6, "Implicit H6"},
			{"root/explicit-cleared-a", 0, "Explicit A"},
			{"root/explicit-cleared-b", 0, "Explicit B"},
			{"root/explicit-cleared-c", 0, "Explicit C"},
			{"root/scroll-h", 2, "Scroll Heading"},
		} {
			sn := h.Find(tc.id)
			an := findAX(ax, tc.id)
			if sn == nil || an == nil || sn.Role != string(RoleHeading) || an.Role != string(RoleHeading) {
				t.Fatalf("%s = sem:%+v ax:%+v, want RoleHeading", tc.id, sn, an)
			}
			if sn.Level != tc.level || an.Level != tc.level {
				t.Errorf("%s Level = (sem:%d, ax:%d), want %d", tc.id, sn.Level, an.Level, tc.level)
			}
			if sn.Label != tc.label || an.Label != tc.label {
				t.Errorf("%s Label = (sem:%q, ax:%q), want %q", tc.id, sn.Label, an.Label, tc.label)
			}
		}

		btn := h.Find("root/btn-cleared")
		if btn == nil || btn.Role != string(RoleButton) || btn.Level != 0 {
			t.Fatalf("btn-cleared = %+v, want RoleButton with Level 0", btn)
		}

		// Tree item level (a.row path) remains orthogonal.
		leaf := h.Find("root/tree/n1")
		leafAX := findAX(ax, "root/tree/n1")
		if leaf == nil || leafAX == nil || leaf.Role != string(RoleTreeItem) || leaf.Level != 2 || leafAX.Level != 2 {
			t.Fatalf("tree leaf = sem:%+v ax:%+v, want RoleTreeItem Level=2", leaf, leafAX)
		}
	})

	t.Run("build-errors-preserve-previous-frame", func(t *testing.T) {
		badCases := []struct {
			name string
			make func() Element
			want string
		}{
			{"level-7", func() Element { return Div().HeadingLevel(7).Child(Text("x")) }, "HeadingLevel"},
			{"level-256-no-wrap", func() Element { return Div().HeadingLevel(256).Child(Text("x")) }, "HeadingLevel"},
			{"level-258-no-wrap", func() Element { return Div().HeadingLevel(258).Child(Text("x")) }, "HeadingLevel"},
			{"level-maxint", func() Element { return Div().HeadingLevel(math.MaxInt).Child(Text("x")) }, "HeadingLevel"},
			{"role-then-level", func() Element { return Div().ID("x").Role(RoleButton).HeadingLevel(2) }, "non-heading role"},
			{"level-then-role", func() Element { return Div().ID("x").HeadingLevel(2).Role(RoleButton) }, "non-heading role"},
			{"separator-then-level", func() Element { return Divider().Role(RoleSeparator).HeadingLevel(2) }, "non-heading role"},
			{"level-then-separator", func() Element { return Divider().HeadingLevel(2).Role(RoleSeparator) }, "non-heading role"},
			{"modal-then-level", func() Element { return Div().ID("m").Modal().HeadingLevel(2) }, "non-heading role"},
			{"scroll-then-level", func() Element { return Div().ID("s").OverflowYScroll().HeadingLevel(2) }, "non-heading role"},
		}
		for _, tc := range badCases {
			t.Run(tc.name, func(t *testing.T) {
				bad := false
				v := newView(func(*Cx) Element {
					if !bad {
						return Div().ID("safe").HeadingLevel(2).Child(Text("Valid"))
					}
					return Div().ID("root").Child(tc.make())
				})
				h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300})
				defer h.Close()
				noErrors(t, h)

				update(h, v, func() { bad = true })
				errs := h.Errors()
				if len(errs) == 0 {
					t.Fatalf("%s: expected build error, got none", tc.name)
				}
				if !strings.Contains(errs[0].Error(), tc.want) {
					t.Fatalf("%s: error = %v, want substring %q", tc.name, errs[0], tc.want)
				}
				// Previous valid frame stays presented.
				if prev := h.Find("safe"); prev == nil || prev.Level != 2 || prev.Label != "Valid" {
					t.Fatalf("%s: previous frame not preserved: %+v", tc.name, prev)
				}
			})
		}
	})
}

func TestADR104Stage1ListSectionHeaderHeadingLevel(t *testing.T) {
	type row struct {
		key    string
		header bool
		custom bool
		named  bool
		bad    bool
		label  string
		level  int
	}
	rows := []row{
		{key: "h-sh", header: true, label: "Section H2", level: 2},
		{key: "r1", label: "Row 1"},
		{key: "h-div", header: true, custom: true, label: "Custom H3", level: 3},
		{key: "h-named", header: true, named: true, label: "Named H4", level: 4},
	}
	reusableSH := SectionHeader("Reusable H5").HeadingLevel(5)
	useReusable := false

	v := newView(func(*Cx) Element {
		return List("list", Slice(rows, func(r row) string { return r.key }), func(_ *Cx, r row, _ int) Element {
			if r.header {
				if useReusable && r.key == "h-sh" {
					return reusableSH
				}
				if r.bad {
					return SectionHeader(r.label).HeadingLevel(r.level)
				}
				if r.custom {
					return Div().HeadingLevel(r.level).Child(Text(r.label))
				}
				if r.named {
					return SectionHeader(r.label).ID("inner").HeadingLevel(r.level)
				}
				return SectionHeader(r.label).HeadingLevel(r.level)
			}
			return Text(r.label)
		}).SectionHeaders(func(i int) bool { return rows[i].header }).RowHeight(32).Width(320).Height(300)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 360, Height: 340, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	ax := presentAX(t, h)

	// Anonymous SectionHeader("Section H2").HeadingLevel(2): single RoleHeading node with Level 2.
	sh := h.Find("list/h-sh")
	shAX := findAX(ax, "list/h-sh")
	if sh == nil || shAX == nil || sh.Role != string(RoleHeading) || sh.Level != 2 || shAX.Level != 2 || sh.Label != "Section H2" {
		t.Fatalf("anonymous section header = sem:%+v ax:%+v", sh, shAX)
	}
	var shSubHeadings []*SemNode
	collectSemByRole(sh, RoleHeading, &shSubHeadings)
	if len(shSubHeadings) != 1 || len(sh.Children) != 0 {
		t.Fatalf("anonymous section header projected more than once or kept inner nodes: %+v", sh)
	}

	// Anonymous Div().HeadingLevel(3): hoisted once onto outer heading row.
	custom := h.Find("list/h-div")
	customAX := findAX(ax, "list/h-div")
	if custom == nil || customAX == nil || custom.Role != string(RoleHeading) || custom.Level != 3 || customAX.Level != 3 || custom.Label != "Custom H3" {
		t.Fatalf("anonymous custom heading = sem:%+v ax:%+v", custom, customAX)
	}
	var customSubHeadings []*SemNode
	collectSemByRole(custom, RoleHeading, &customSubHeadings)
	if len(customSubHeadings) != 1 {
		t.Fatalf("anonymous custom heading projected %d headings, want 1", len(customSubHeadings))
	}

	// Named SectionHeader keeps its inner ID and Level.
	namedOuter := h.Find("list/h-named")
	namedInner := h.Find("list/h-named/inner")
	if namedOuter == nil || namedInner == nil || namedOuter.Level != 0 || namedInner.Role != string(RoleHeading) || namedInner.Level != 4 {
		t.Fatalf("named section header = outer:%+v inner:%+v", namedOuter, namedInner)
	}

	// Stripping the anonymous heading from reusableSH must not mutate reusableSH.sem.
	update(h, v, func() { useReusable = true })
	noErrors(t, h)
	if reusableSH.headingLevel() != 5 || reusableSH.role != RoleHeading {
		t.Fatalf("reusable SectionHeader mutated in place: role=%q level=%d", reusableSH.role, reusableSH.headingLevel())
	}
	if got := h.Find("list/h-sh"); got == nil || got.Level != 5 {
		t.Fatalf("reusable section header = %+v, want Level 5", got)
	}

	// Invalid HeadingLevel inside anonymous SectionHeader still triggers a build error.
	update(h, v, func() {
		useReusable = false
		rows[0].bad = true
		rows[0].level = 7
	})
	if errs := h.Errors(); len(errs) == 0 || !strings.Contains(errs[0].Error(), "HeadingLevel") {
		t.Fatalf("expected HeadingLevel error for section header > 6, got %v", errs)
	}
}

func TestADR104Stage1ListSectionHeaderPrivacyVisibilityAndConflicts(t *testing.T) {
	type row struct {
		key string
		el  func() Element
	}
	baseRows := []row{
		{key: "h-priv-sh", el: func() Element { return SectionHeader("Secret Header").Private().HeadingLevel(2) }},
		{key: "h-priv-div", el: func() Element { return Div().Private().Label("Secret LabelDiv").HeadingLevel(3) }},
		{key: "h-priv-text", el: func() Element { return Div().Private().HeadingLevel(4).Child(Text("Secret ChildText")) }},
		{key: "h-hid-sh", el: func() Element { return SectionHeader("Hidden Header").Hidden(true).HeadingLevel(2) }},
		{key: "h-hid-div", el: func() Element { return Div().Hidden(true).Label("Hidden Div").HeadingLevel(3) }},
		{key: "h-opac-sh", el: func() Element { return SectionHeader("ZeroOpacity Header").Opacity(0).HeadingLevel(4) }},
		{key: "h-neg-opac-sh", el: func() Element { return SectionHeader("NegOpacity Header").Opacity(-0.1).HeadingLevel(4) }},
		{key: "h-semhid-sh", el: func() Element {
			d := SectionHeader("SemHidden Header").HeadingLevel(5)
			d.attrs().exposure = semanticHidden
			return d
		}},
		{key: "h-dis-sh", el: func() Element { return SectionHeader("Disabled Header").Disabled(true).HeadingLevel(2) }},
		{key: "h-dis-div", el: func() Element { return Div().Disabled(true).HeadingLevel(3).Child(Text("Disabled Div")) }},
		{key: "r-ok", el: func() Element { return Text("Public Row") }},
	}

	v := newView(func(*Cx) Element {
		return List("list", Slice(baseRows, func(r row) string { return r.key }), func(_ *Cx, r row, _ int) Element {
			return r.el()
		}).SectionHeaders(func(i int) bool { return baseRows[i].key != "r-ok" }).RowHeight(32).Width(320).Height(420)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 360, Height: 440, verifyIncremental: true})
	defer h.Close()
	h.Run(func(a *App) { a.SetAgentCapability(Sensitive) })
	noErrors(t, h)

	// 1. Low-privilege Agent observe must redact Private labels on hoisted section headers
	// and omit Hidden/Opacity(<=0)/semanticHidden headers completely.
	lowClient := hello(t, h, agent.CapInteract)
	lowObs, err := lowClient.Observe(agent.ObserveParams{})
	must(t, err)
	lowJSON, err := json.Marshal(lowObs.Tree)
	must(t, err)
	for _, forbidden := range []string{"Secret", "Hidden", "ZeroOpacity", "NegOpacity", "SemHidden"} {
		if strings.Contains(string(lowJSON), forbidden) {
			t.Fatalf("low-privilege Agent observe leaked %q: %s", forbidden, lowJSON)
		}
	}
	for _, tc := range []struct {
		id    string
		level int
	}{
		{"list/h-priv-sh", 2},
		{"list/h-priv-div", 3},
		{"list/h-priv-text", 4},
	} {
		n := lowObs.Tree.Find(tc.id)
		if n == nil || !n.Private || n.Role != string(RoleHeading) || n.Level != tc.level || n.Label != "" {
			t.Fatalf("low-privilege %s = %+v, want redacted Private RoleHeading level=%d", tc.id, n, tc.level)
		}
	}

	// 2. High-privilege Agent (CapSensitive) sees Private labels; hidden headers remain absent.
	highClient := hello(t, h, agent.CapSensitive)
	highObs, err := highClient.Observe(agent.ObserveParams{})
	must(t, err)
	for _, tc := range []struct {
		id    string
		label string
		level int
	}{
		{"list/h-priv-sh", "Secret Header", 2},
		{"list/h-priv-div", "Secret LabelDiv", 3},
		{"list/h-priv-text", "Secret ChildText", 4},
	} {
		n := highObs.Tree.Find(tc.id)
		if n == nil || !n.Private || n.Role != string(RoleHeading) || n.Level != tc.level || n.Label != tc.label {
			t.Fatalf("sensitive %s = %+v, want Private RoleHeading label=%q level=%d", tc.id, n, tc.label, tc.level)
		}
	}
	for _, hidID := range []string{"list/h-hid-sh", "list/h-hid-div", "list/h-opac-sh", "list/h-neg-opac-sh", "list/h-semhid-sh"} {
		if h.Find(hidID) != nil || lowObs.Tree.Find(hidID) != nil || highObs.Tree.Find(hidID) != nil {
			t.Fatalf("hidden section header %q leaked into semantic tree", hidID)
		}
	}
	for _, tc := range []struct {
		id    string
		label string
		level int
	}{
		{"list/h-dis-sh", "Disabled Header", 2},
		{"list/h-dis-div", "Disabled Div", 3},
	} {
		if n := highObs.Tree.Find(tc.id); n == nil || !n.Disabled || n.Role != string(RoleHeading) || n.Level != tc.level || n.Label != tc.label {
			t.Fatalf("disabled section header %s = %+v, want Disabled RoleHeading label=%q level=%d", tc.id, n, tc.label, tc.level)
		}
	}

	// 3. AX tree preserves private headers with full label/level and disabled state, and omits hidden headers.
	ax := presentAX(t, h)
	for _, tc := range []struct {
		id    string
		label string
		level int
	}{
		{"list/h-priv-sh", "Secret Header", 2},
		{"list/h-priv-div", "Secret LabelDiv", 3},
		{"list/h-priv-text", "Secret ChildText", 4},
	} {
		if an := findAX(ax, tc.id); an == nil || an.Role != string(RoleHeading) || an.Level != tc.level || an.Label != tc.label {
			t.Fatalf("AX %s = %+v, want RoleHeading label=%q level=%d", tc.id, an, tc.label, tc.level)
		}
	}
	for _, tc := range []struct {
		id    string
		label string
		level int
	}{
		{"list/h-dis-sh", "Disabled Header", 2},
		{"list/h-dis-div", "Disabled Div", 3},
	} {
		if an := findAX(ax, tc.id); an == nil || !an.Disabled || an.Role != string(RoleHeading) || an.Level != tc.level || an.Label != tc.label {
			t.Fatalf("AX disabled %s = %+v, want Disabled RoleHeading label=%q level=%d", tc.id, an, tc.label, tc.level)
		}
	}
	for _, hidID := range []string{"list/h-hid-sh", "list/h-hid-div", "list/h-opac-sh", "list/h-neg-opac-sh", "list/h-semhid-sh"} {
		if an := findAX(ax, hidID); an != nil {
			t.Fatalf("hidden section header %q leaked into AX tree: %+v", hidID, an)
		}
	}

	// 4. Role conflict checks must NOT be bypassed by anonymous section-header hoisting.
	conflicts := []struct {
		name string
		el   func() Element
		want string
	}{
		{"sectionheader-role-then-level", func() Element { return SectionHeader("Btn").Role(RoleButton).HeadingLevel(2) }, `"button"`},
		{"sectionheader-level-then-role", func() Element { return SectionHeader("Btn").HeadingLevel(2).Role(RoleButton) }, `"button"`},
		{"anonymous-modal-then-level", func() Element { return Div().Modal().HeadingLevel(2) }, `"dialog"`},
		{"named-sectionheader-role-level", func() Element { return SectionHeader("Btn").ID("b").Role(RoleButton).HeadingLevel(2) }, `"button"`},
	}
	for _, tc := range conflicts {
		t.Run(tc.name, func(t *testing.T) {
			bad := false
			cv := newView(func(*Cx) Element {
				rows := []row{{key: "ok", el: func() Element { return SectionHeader("Valid").HeadingLevel(2) }}}
				if bad {
					rows = []row{{key: "bad", el: tc.el}}
				}
				return List("list", Slice(rows, func(r row) string { return r.key }), func(_ *Cx, r row, _ int) Element {
					return r.el()
				}).SectionHeaders(func(int) bool { return true }).RowHeight(32).Width(320).Height(120)
			})
			ch := NewHeadless(cv, HeadlessOptions{Width: 360, Height: 160})
			defer ch.Close()
			noErrors(t, ch)

			update(ch, cv, func() { bad = true })
			errs := ch.Errors()
			if len(errs) == 0 {
				t.Fatalf("%s: expected build error, got none", tc.name)
			}
			if !strings.Contains(errs[0].Error(), "HeadingLevel") || !strings.Contains(errs[0].Error(), tc.want) {
				t.Fatalf("%s: error = %v, want HeadingLevel and %s", tc.name, errs[0], tc.want)
			}
			// Previous valid frame remains intact.
			if prev := ch.Find("list/ok"); prev == nil || prev.Level != 2 || prev.Label != "Valid" {
				t.Fatalf("%s: previous frame lost: %+v", tc.name, prev)
			}
		})
	}
}
