package ui

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
	"unsafe"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/text"
)

func TestADR105Stage2SizesOffsetAndZeroAlloc(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) == 8 {
		if got := unsafe.Sizeof(TextSpan{}); got != 96 {
			t.Fatalf("sizeof(TextSpan) = %d, want 96", got)
		}
		if off := unsafe.Offsetof(TextSpan{}.semanticRole); off != 46 {
			t.Fatalf("offsetof(TextSpan.semanticRole) = %d, want 46", off)
		}
		if got := unsafe.Sizeof(TextElement{}); got != 600 {
			t.Fatalf("sizeof(TextElement) = %d, want 600", got)
		}
	}

	base := Span("go test")
	allocs := testing.AllocsPerRun(100, func() {
		s := base.SemanticRole(SpanRoleCode)
		if s.extra != nil || s.semanticRole != SpanRoleCode {
			t.Fatalf("unexpected SemanticRole state: %+v", s)
		}
	})
	if allocs != 0 {
		t.Fatalf("TextSpan.SemanticRole allocs = %v, want 0", allocs)
	}
	if base.semanticRole != SpanRoleNone || base.extra != nil {
		t.Fatalf("SemanticRole mutated source TextSpan: %+v", base)
	}
	if invalid := base.SemanticRole(SpanRole(99)); invalid.semanticRole != SpanRoleNone {
		t.Fatalf("invalid SpanRole(99) was not sanitized to SpanRoleNone: %v", invalid.semanticRole)
	}
}

func TestADR105Stage2SpanRolesAndOrthogonality(t *testing.T) {
	v := newView(func(*Cx) Element {
		return Div().ID("root").Column().Gap(4).Child(
			Rich(
				Span("none ").SemanticRole(SpanRoleNone),
				Span("code").SemanticRole(SpanRoleCode),
				Span(" em").SemanticRole(SpanRoleEmphasis),
				Span(" strong").SemanticRole(SpanRoleStrong),
				Span(" mark").SemanticRole(SpanRoleMark),
				Span(" ins").SemanticRole(SpanRoleInsertion),
				Span(" del").SemanticRole(SpanRoleDeletion),
			).ID("all-roles"),
			Rich(
				Span("bold ").Bold(),
				Span("italic ").Italic(),
				Span("mono ").Mono(),
				Span("under ").Underline(),
				Span("strike ").Strikethrough(),
				Span("boxed").Background(RGB(0xffeeaa)).Border(1, RGB(0xdd8800)).Radius(4).Padding(2),
			).ID("visual-only"),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 480, Height: 320, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	all := h.Find("root/all-roles")
	if all == nil {
		t.Fatal("missing root/all-roles")
	}
	if len(all.Children) != 0 {
		t.Fatalf("inline SpanRole unexpectedly split semantic children: %+v", all.Children)
	}
	wantRoles := []struct {
		text string
		role string
	}{
		{"code", "code"},
		{" em", "emphasis"},
		{" strong", "strong"},
		{" mark", "mark"},
		{" ins", "insertion"},
		{" del", "deletion"},
	}
	if len(all.InlineSemantics) != len(wantRoles) {
		t.Fatalf("InlineSemantics len = %d, want %d (%+v)", len(all.InlineSemantics), len(wantRoles), all.InlineSemantics)
	}
	for i, sp := range all.InlineSemantics {
		if sp.Role != wantRoles[i].role {
			t.Errorf("span[%d] Role = %q, want %q", i, sp.Role, wantRoles[i].role)
		}
		if got := all.Label[sp.Start:sp.End]; got != wantRoles[i].text {
			t.Errorf("span[%d] slice %q != %q", i, got, wantRoles[i].text)
		}
	}

	vis := h.Find("root/visual-only")
	if vis == nil || vis.InlineSemantics != nil {
		t.Fatalf("visual-only Rich unexpectedly derived InlineSemantics: %+v", vis)
	}
}

func TestADR105Stage2UTF8OffsetsAndEdgeCases(t *testing.T) {
	linkClicks := 0
	v := newView(func(*Cx) Element {
		return Div().ID("root").Column().Gap(4).Child(
			Rich(
				Span("").SemanticRole(SpanRoleCode),
				Span("前缀 "),
				Span("中文代码").SemanticRole(SpanRoleCode),
				Span("").SemanticRole(SpanRoleMark),
				Span(" 🚀 ").SemanticRole(SpanRoleMark),
				Span("αβγ").SemanticRole(SpanRoleEmphasis),
				Span("").SemanticRole(SpanRoleStrong),
				Span("bad").SemanticRole(SpanRole(99)),
			).ID("utf8"),
			Rich(
				Span("").SemanticRole(SpanRoleCode),
				Span("plain").SemanticRole(SpanRoleNone),
			).ID("empty-semantics"),
			Rich(
				Span("go test").SemanticRole(SpanRoleCode),
				Span(" !").SemanticRole(SpanRoleStrong),
			).ID("explicit-label").Label("Custom summary"),
			Rich(
				Span("go test").SemanticRole(SpanRoleCode),
			).ID("explicit-empty-label").Label(""),
			Rich(
				Span("see "),
				Span("API docs").Link(func(*Cx) { linkClicks++ }).SemanticRole(SpanRoleCode),
				Span(" today").SemanticRole(SpanRoleEmphasis),
			).ID("with-link"),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 480, Height: 360, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	u := h.Find("root/utf8")
	if u == nil {
		t.Fatal("missing root/utf8")
	}
	wantLabel := "前缀 中文代码 🚀 αβγbad"
	if u.Label != wantLabel {
		t.Fatalf("utf8 Label = %q, want %q", u.Label, wantLabel)
	}
	wantSpans := []agent.InlineSemanticSpan{
		{Start: len("前缀 "), End: len("前缀 中文代码"), Role: "code"},
		{Start: len("前缀 中文代码"), End: len("前缀 中文代码 🚀 "), Role: "mark"},
		{Start: len("前缀 中文代码 🚀 "), End: len("前缀 中文代码 🚀 αβγ"), Role: "emphasis"},
	}
	if !slices.Equal(u.InlineSemantics, wantSpans) {
		t.Fatalf("utf8 InlineSemantics = %+v, want %+v", u.InlineSemantics, wantSpans)
	}
	for _, sp := range u.InlineSemantics {
		if sp.Start < 0 || sp.End > len(u.Label) || sp.Start >= sp.End ||
			!utf8.RuneStart(u.Label[sp.Start]) || (sp.End < len(u.Label) && !utf8.RuneStart(u.Label[sp.End])) ||
			!utf8.ValidString(u.Label[sp.Start:sp.End]) {
			t.Errorf("invalid UTF-8 boundary in %+v for %q", sp, u.Label)
		}
	}

	if es := h.Find("root/empty-semantics"); es == nil || es.InlineSemantics != nil {
		t.Fatalf("all-empty/none spans should have InlineSemantics == nil: %+v", es)
	}
	if el := h.Find("root/explicit-label"); el == nil || el.Label != "Custom summary" || el.InlineSemantics != nil {
		t.Fatalf("explicit Label did not clear InlineSemantics: %+v", el)
	}
	if eel := h.Find("root/explicit-empty-label"); eel == nil || eel.Label != "" || eel.InlineSemantics != nil {
		t.Fatalf("explicit empty Label(\"\") did not clear InlineSemantics: %+v", eel)
	}

	lnkRich := h.Find("root/with-link")
	if lnkRich == nil || lnkRich.Label != "see API docs today" {
		t.Fatalf("with-link = %+v", lnkRich)
	}
	wantLinkSpans := []agent.InlineSemanticSpan{
		{Start: len("see "), End: len("see API docs"), Role: "code"},
		{Start: len("see API docs"), End: len("see API docs today"), Role: "emphasis"},
	}
	if !slices.Equal(lnkRich.InlineSemantics, wantLinkSpans) {
		t.Fatalf("with-link InlineSemantics = %+v, want %+v", lnkRich.InlineSemantics, wantLinkSpans)
	}
	if len(lnkRich.Children) != 1 || lnkRich.Children[0].ID != "root/with-link/link0" || lnkRich.Children[0].Role != string(RoleLink) {
		t.Fatalf("with-link children = %+v, want single RoleLink child", lnkRich.Children)
	}
	must(t, h.Click("root/with-link/link0"))
	if linkClicks != 1 {
		t.Fatalf("linkClicks = %d, want 1", linkClicks)
	}

	// Internal boundary guard: synthetic mismatched node text, out-of-bounds spans,
	// raw invalid SpanRole enum, and split/invalid UTF-8 sequences must never emit
	// out-of-bounds or broken UTF-8 intervals.
	lbl, spans := projectTextSemantics(&node{nodeBuild: &nodeBuild{
		kind: kindText,
		text: "ab",
		spans: []TextSpan{
			Span("ab").SemanticRole(SpanRoleCode),
			Span("overflow").SemanticRole(SpanRoleStrong),
			{text: "x", semanticRole: SpanRole(42)},
		},
	}}, true)
	if lbl != "ab" || !slices.Equal(spans, []agent.InlineSemanticSpan{{Start: 0, End: 2, Role: "code"}}) {
		t.Fatalf("out-of-bounds guard = (%q, %+v)", lbl, spans)
	}

	// Out-of-bounds partial/full spans must be skipped rather than clamped.
	lbl2, spans2 := projectTextSemantics(&node{nodeBuild: &nodeBuild{
		kind: kindText,
		text: "ab",
		spans: []TextSpan{
			Span("abcd").SemanticRole(SpanRoleCode),
		},
	}}, true)
	if lbl2 != "ab" || spans2 != nil {
		t.Fatalf("partial out-of-bounds span not skipped = (%q, %+v)", lbl2, spans2)
	}

	// Split UTF-8 rune "\xe4\xb8\xad" ("中") across spans and raw invalid byte "\xff"
	// must stop emitting further inline ranges so encoding/json U+FFFD replacement
	// never drifts subsequent offsets.
	lbl3, spans3 := projectTextSemantics(&node{nodeBuild: &nodeBuild{
		kind: kindText,
		text: "\xe4\xb8\xad" + "\xff" + "bad" + "ok",
		spans: []TextSpan{
			Span("\xe4\xb8").SemanticRole(SpanRoleCode),
			Span("\xad").SemanticRole(SpanRoleEmphasis),
			Span("\xff").SemanticRole(SpanRoleMark),
			{text: "bad", semanticRole: SpanRole(77)},
			Span("ok").SemanticRole(SpanRoleStrong),
		},
	}}, true)
	if lbl3 != "\xe4\xb8\xad\xffbadok" || spans3 != nil {
		t.Fatalf("split/invalid UTF-8 guard = (%q, %+v), want nil spans", lbl3, spans3)
	}

	// End-to-end JSON round-trip check for invalid UTF-8 prefix / middle spans
	// via Headless Agent Observe: valid prefix spans stay aligned in JSON, while
	// the invalid UTF-8 span and everything after it are stopped.
	jsonView := newView(func(*Cx) Element {
		return Div().ID("json-root").Column().Child(
			Rich(
				Span("ok").SemanticRole(SpanRoleCode),
				Span("\xff"),
				Span("after").SemanticRole(SpanRoleStrong),
			).ID("mid-invalid"),
			Rich(
				Span("\xff"),
				Span("ok").SemanticRole(SpanRoleCode),
			).ID("prefix-invalid"),
		)
	})
	jh := NewHeadless(jsonView, HeadlessOptions{Width: 320, Height: 200, verifyIncremental: true})
	defer jh.Close()
	noErrors(t, jh)

	jc := jh.Agent()
	if _, err := jc.Hello(agent.HelloParams{Client: "t"}); err != nil {
		t.Fatal(err)
	}
	jobs, err := jc.Observe(agent.ObserveParams{})
	must(t, err)
	rawObs, err := json.Marshal(jobs.Tree)
	must(t, err)
	var decodedTree agent.Node
	must(t, json.Unmarshal(rawObs, &decodedTree))

	mid := decodedTree.Find("json-root/mid-invalid")
	if mid == nil || mid.Label != "ok\ufffdafter" ||
		!slices.Equal(mid.InlineSemantics, []agent.InlineSemanticSpan{{Start: 0, End: 2, Role: "code"}}) ||
		mid.Label[mid.InlineSemantics[0].Start:mid.InlineSemantics[0].End] != "ok" {
		t.Fatalf("mid-invalid after JSON round-trip = %+v", mid)
	}
	pref := decodedTree.Find("json-root/prefix-invalid")
	if pref == nil || pref.Label != "\ufffdok" || pref.InlineSemantics != nil {
		t.Fatalf("prefix-invalid after JSON round-trip = %+v", pref)
	}
}

func TestADR105Stage2ZeroReshapeAndAXDecoupling(t *testing.T) {
	roleA := SpanRoleNone
	roleB := SpanRoleNone
	labelOverride := false

	v := newView(func(*Cx) Element {
		r := Rich(
			Span("run "),
			Span("go test").Mono().SemanticRole(roleA),
			Span(" "),
			Span("passed").Bold().SemanticRole(roleB),
			Span("!"),
		).ID("rich")
		if labelOverride {
			r.Label("explicit")
		}
		return Div().ID("root").Width(240).Column().Gap(4).Child(
			Rich(
				Span("run "),
				Span("go test").Mono(),
				Span(" "),
				Span("passed").Bold(),
				Span("!"),
			).ID("baseline"),
			r,
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 240, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	axPlat := &axWindow{}
	surf := &countingSurface{}
	var basePara *text.Paragraph
	var baseSig measureSignature
	var shape0 uint64
	var axHash0 uint64

	h.do(func() {
		h.w.plat, h.w.surface = axPlat, surf
		h.w.markDirty()
		h.w.produceFrame(true)

		f := h.w.presented
		nb := f.byID.get("root/baseline")
		nr := f.byID.get("root/rich")
		if nb.para == nil || nb.para != nr.para {
			t.Fatalf("baseline and unannotated rich did not share Paragraph: %p vs %p", nb.para, nr.para)
		}
		b := &builder{f: f, scale: f.scale, fonts: h.app.fonts}
		basePara = nr.para
		baseSig = b.measurementSignature(nr, b.textLeaf(nr))
		shape0 = h.app.fonts.ShapeCalls()
		axHash0 = f.axHash
	})
	defer func() {
		h.do(func() { h.w.plat, h.w.surface, h.w.needsFrame = nil, nil, false })
	}()

	if len(axPlat.trees) != 1 {
		t.Fatalf("initial SetAccessibility count = %d, want 1", len(axPlat.trees))
	}

	// 1. Add SpanRoles: must NOT reshape, must share Paragraph, must bump semRev,
	// and must NOT change axHash or call SetAccessibility.
	rev0 := h.Rev()
	update(h, v, func() {
		roleA = SpanRoleCode
		roleB = SpanRoleMark
	})
	noErrors(t, h)
	if h.Rev() <= rev0 {
		t.Fatalf("adding SpanRole did not advance semantic revision: %d -> %d", rev0, h.Rev())
	}
	h.do(func() {
		f := h.w.presented
		nr := f.byID.get("root/rich")
		b := &builder{f: f, scale: f.scale, fonts: h.app.fonts}
		if got := h.app.fonts.ShapeCalls(); got != shape0 {
			t.Errorf("ShapeCalls grew from %d to %d when changing SpanRole only", shape0, got)
		}
		if nr.para != basePara {
			t.Errorf("rich.para changed (%p -> %p) when adding SpanRole", basePara, nr.para)
		}
		if gotSig := b.measurementSignature(nr, b.textLeaf(nr)); !gotSig.equal(baseSig) {
			t.Errorf("measurementSignature changed on SpanRole: %+v != %+v", gotSig, baseSig)
		}
		if f.axHash != axHash0 {
			t.Errorf("axHash changed on SpanRole only: %x != %x", f.axHash, axHash0)
		}
	})
	if len(axPlat.trees) != 1 {
		t.Fatalf("SetAccessibility called on SpanRole-only update: count=%d, want 1", len(axPlat.trees))
	}
	rn := h.Find("root/rich")
	if rn == nil || len(rn.InlineSemantics) != 2 || rn.InlineSemantics[0].Role != "code" || rn.InlineSemantics[1].Role != "mark" {
		t.Fatalf("unexpected InlineSemantics after adding SpanRole: %+v", rn)
	}

	// 2. Switch SpanRoleCode -> SpanRoleStrong: still zero reshape, zero SetAccessibility.
	rev1 := h.Rev()
	update(h, v, func() {
		roleA = SpanRoleStrong
		roleB = SpanRoleDeletion
	})
	noErrors(t, h)
	if h.Rev() <= rev1 {
		t.Fatalf("updating SpanRole did not advance semantic revision: %d -> %d", rev1, h.Rev())
	}
	h.do(func() {
		if got := h.app.fonts.ShapeCalls(); got != shape0 {
			t.Errorf("ShapeCalls grew from %d to %d on SpanRole transition", shape0, got)
		}
		if h.w.presented.byID.get("root/rich").para != basePara {
			t.Errorf("rich.para changed on SpanRole transition")
		}
		if h.w.presented.axHash != axHash0 {
			t.Errorf("axHash changed on SpanRole transition")
		}
	})
	if len(axPlat.trees) != 1 {
		t.Fatalf("SetAccessibility called on SpanRole transition: count=%d, want 1", len(axPlat.trees))
	}
	rn = h.Find("root/rich")
	if rn == nil || len(rn.InlineSemantics) != 2 || rn.InlineSemantics[0].Role != "strong" || rn.InlineSemantics[1].Role != "deletion" {
		t.Fatalf("unexpected InlineSemantics after transition: %+v", rn)
	}

	// 3. Explicit .Label(...) changes Label (shared AX field), so it DOES trigger SetAccessibility
	// and clears InlineSemantics.
	update(h, v, func() { labelOverride = true })
	noErrors(t, h)
	if len(axPlat.trees) != 2 {
		t.Fatalf("explicit Label change did not publish AX update: count=%d, want 2", len(axPlat.trees))
	}
	if got := h.Find("root/rich"); got == nil || got.Label != "explicit" || got.InlineSemantics != nil {
		t.Fatalf("after explicit Label: %+v", got)
	}
}

func TestADR105Stage2PrivateRedactionAndCollectText(t *testing.T) {
	v := newView(func(*Cx) Element {
		return Div().ID("root").Column().Gap(4).Child(
			Rich(
				Span("secret "),
				Span("token-42").SemanticRole(SpanRoleCode),
			).ID("priv-direct").Private(),
			Div().ID("priv-parent").Private().Child(
				Rich(
					Span("pin "),
					Span("9999").SemanticRole(SpanRoleMark),
				).ID("priv-child"),
			),
			Div().ID("btn-rich").Role(RoleButton).Child(
				Rich(
					Span("Run "),
					Span("build").SemanticRole(SpanRoleCode),
				),
			),
			Div().ID("btn-label-override").Role(RoleButton).Child(
				Rich(
					Span("ignored").SemanticRole(SpanRoleCode),
				).Label("Shown"),
			),
			Div().ID("btn-label-empty").Role(RoleButton).Child(
				Rich(
					Span("hidden-from-label").SemanticRole(SpanRoleCode),
				).Label(""),
			),
			Div().ID("btn-priv").Role(RoleButton).Child(
				Rich(
					Span("api-key").SemanticRole(SpanRoleCode),
				).Private(),
			),
			Div().ID("save").Role(RoleButton).Child(
				Text("保存"),
				Text("").Private(),
			),
			Div().ID("save-explicit-empty").Role(RoleButton).Child(
				Text("保存"),
				Text("").Label("").Private(),
			),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 420, Height: 360, verifyIncremental: true})
	defer h.Close()
	h.Run(func(a *App) { a.SetAgentCapability(Sensitive) })
	noErrors(t, h)

	// 1. Low-privilege Agent: Private nodes redact both Label and InlineSemantics.
	low := hello(t, h, agent.CapInteract)
	lowObs, err := low.Observe(agent.ObserveParams{})
	must(t, err)
	lowJSON, err := json.Marshal(lowObs.Tree)
	must(t, err)
	for _, secret := range []string{"secret", "token-42", "pin", "9999", "api-key", "hidden-from-label"} {
		if strings.Contains(string(lowJSON), secret) {
			t.Fatalf("low-privilege Agent observe leaked %q: %s", secret, lowJSON)
		}
	}
	for _, id := range []string{"root/priv-direct", "root/priv-parent/priv-child"} {
		sn := lowObs.Tree.Find(id)
		if sn == nil || !sn.Private || sn.Label != "" || sn.InlineSemantics != nil {
			t.Fatalf("low-privilege %s = %+v, want Private with redacted Label and nil InlineSemantics", id, sn)
		}
	}
	if pb := lowObs.Tree.Find("root/btn-priv"); pb == nil || !pb.Private || pb.Label != "" {
		t.Fatalf("low-privilege btn-priv = %+v, want Private with empty Label", pb)
	}
	if sv := lowObs.Tree.Find("root/save"); sv == nil || sv.Private || sv.Label != "保存" {
		t.Fatalf("low-privilege save = %+v, want non-Private with Label \"保存\"", sv)
	}
	if se := lowObs.Tree.Find("root/save-explicit-empty"); se == nil || !se.Private || se.Label != "" {
		t.Fatalf("low-privilege save-explicit-empty = %+v, want Private with redacted empty Label", se)
	}

	// 2. High-privilege Agent (CapSensitive): Private nodes retain Label and InlineSemantics.
	high := hello(t, h, agent.CapSensitive)
	highObs, err := high.Observe(agent.ObserveParams{})
	must(t, err)
	pd := highObs.Tree.Find("root/priv-direct")
	if pd == nil || !pd.Private || pd.Label != "secret token-42" ||
		!slices.Equal(pd.InlineSemantics, []agent.InlineSemanticSpan{{Start: 7, End: 15, Role: "code"}}) {
		t.Fatalf("sensitive priv-direct = %+v", pd)
	}
	pc := highObs.Tree.Find("root/priv-parent/priv-child")
	if pc == nil || !pc.Private || pc.Label != "pin 9999" ||
		!slices.Equal(pc.InlineSemantics, []agent.InlineSemanticSpan{{Start: 4, End: 8, Role: "mark"}}) {
		t.Fatalf("sensitive priv-child = %+v", pc)
	}
	if pb := highObs.Tree.Find("root/btn-priv"); pb == nil || !pb.Private || pb.Label != "api-key" {
		t.Fatalf("sensitive btn-priv = %+v", pb)
	}

	// 3. collectText projection on Buttons uses the shared helper.
	if b1 := h.Find("root/btn-rich"); b1 == nil || b1.Label != "Run build" || b1.InlineSemantics != nil {
		t.Fatalf("btn-rich = %+v, want Label=\"Run build\" InlineSemantics=nil", b1)
	}
	if b2 := h.Find("root/btn-label-override"); b2 == nil || b2.Label != "Shown" {
		t.Fatalf("btn-label-override = %+v", b2)
	}
	if b3 := h.Find("root/btn-label-empty"); b3 == nil || b3.Label != "" {
		t.Fatalf("btn-label-empty = %+v", b3)
	}

	// 4. AX tree keeps full labels for screen readers without InlineSemantics.
	ax := presentAX(t, h)
	if axDirect := findAX(ax, "root/priv-direct"); axDirect == nil || axDirect.Label != "secret token-42" {
		t.Fatalf("AX priv-direct = %+v", axDirect)
	}
}

func TestADR105Stage2RoleCodeBlockContract(t *testing.T) {
	if RoleCode != "code" {
		t.Fatalf("RoleCode = %q, want \"code\"", RoleCode)
	}

	hideBlock := false
	zeroOpacity := false
	semHide := false
	v := newView(func(*Cx) Element {
		unkeyed := Div().Role(RoleCode).Child(
			Text("fmt.Println(1)"),
		)
		if hideBlock {
			unkeyed.Hidden(true)
		}
		richBlock := Div().Role(RoleCode).Child(
			Rich(Span("const "), Span("x = 1").SemanticRole(SpanRoleCode)),
		)
		if zeroOpacity {
			richBlock.Opacity(0)
		}
		named := Div().ID("named-code").Role(RoleCode).Label("Go snippet").Child(
			Text("return nil"),
		)
		semHidden := Div().Role(RoleCode).Child(Text("hidden code"))
		if semHide {
			semHidden.attrs().exposure = semanticHidden
		}
		docList := Div().ID("doc-list").Role(RoleList).Column().Child(
			Div().ID("li-code").Role(RoleListItem).Child(
				Div().Role(RoleCode).Child(Text("go test ./...")),
			),
		)
		return Div().ID("root").Column().Gap(4).Child(unkeyed, richBlock, named, semHidden, docList)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 480, Height: 360, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	tree := h.Tree()
	ax := presentAX(t, h)

	var semCodes []*SemNode
	collectSemByRole(tree, RoleCode, &semCodes)
	var axCodes []*platform.AXNode
	collectAXByRole(ax, RoleCode, &axCodes)
	if len(semCodes) != 5 || len(axCodes) != 5 {
		t.Fatalf("RoleCode count sem=%d ax=%d, want 5", len(semCodes), len(axCodes))
	}
	// Unkeyed RoleCode keeps empty Label (never auto-collects child text) and keeps child statictext independent.
	if semCodes[0].ID != "" || semCodes[0].Label != "" || len(semCodes[0].Children) != 1 ||
		semCodes[0].Children[0].Role != string(RoleText) || semCodes[0].Children[0].Label != "fmt.Println(1)" {
		t.Fatalf("unkeyed RoleCode = %+v", semCodes[0])
	}
	if axCodes[0].ID != "" || axCodes[0].Label != "" || len(axCodes[0].Children) != 1 ||
		axCodes[0].Children[0].Role != string(RoleText) || axCodes[0].Children[0].Label != "fmt.Println(1)" {
		t.Fatalf("unkeyed RoleCode AX = %+v", axCodes[0])
	}
	// Second RoleCode holds Rich child with InlineSemantics intact.
	if len(semCodes[1].Children) != 1 || semCodes[1].Children[0].Label != "const x = 1" ||
		!slices.Equal(semCodes[1].Children[0].InlineSemantics, []agent.InlineSemanticSpan{{Start: 6, End: 11, Role: "code"}}) {
		t.Fatalf("RoleCode rich child = %+v", semCodes[1])
	}
	// Explicit Label is preserved on named RoleCode.
	if named := h.Find("root/named-code"); named == nil || named.Role != string(RoleCode) || named.Label != "Go snippet" {
		t.Fatalf("named RoleCode = %+v", named)
	}
	// Static list containing RoleListItem -> RoleCode keeps RoleList (does not become ListBox).
	if lst := h.Find("root/doc-list"); lst == nil || lst.Role != string(RoleList) || lst.Count != nil || lst.Multiselectable {
		t.Fatalf("static list containing RoleCode = %+v", lst)
	}

	// Hidden, zero-opacity, and semanticHidden RoleCode containers are omitted.
	update(h, v, func() {
		hideBlock = true
		zeroOpacity = true
		semHide = true
	})
	noErrors(t, h)
	semCodes = nil
	axCodes = nil
	collectSemByRole(h.Tree(), RoleCode, &semCodes)
	collectAXByRole(presentAX(t, h), RoleCode, &axCodes)
	if len(semCodes) != 2 || len(axCodes) != 2 {
		t.Fatalf("after hiding, RoleCode count sem=%d ax=%d, want 2", len(semCodes), len(axCodes))
	}

	// HeadingLevel conflict rejects combining HeadingLevel with RoleCode.
	conflict := false
	cv := newView(func(*Cx) Element {
		if !conflict {
			return Div().ID("ok").Role(RoleCode).Child(Text("safe"))
		}
		return Div().ID("bad").Role(RoleCode).HeadingLevel(2).Child(Text("nope"))
	})
	ch := NewHeadless(cv, HeadlessOptions{Width: 320, Height: 200})
	defer ch.Close()
	noErrors(t, ch)
	update(ch, cv, func() { conflict = true })
	if errs := ch.Errors(); len(errs) == 0 || !strings.Contains(errs[0].Error(), "non-heading role") {
		t.Fatalf("expected non-heading role build error for RoleCode + HeadingLevel, got %v", errs)
	}
}
