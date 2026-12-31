package dev_test

import (
	"slices"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
)

func TestHeadlessAccessibilityNilZeroAndClosedSafety(t *testing.T) {
	t.Parallel()

	var nilH *dev.Headless
	var zeroH dev.Headless
	for _, h := range []*dev.Headless{nilH, &zeroH} {
		if h.SemanticTree() != nil || h.AccessibilityTree() != nil || len(h.Announcements()) != 0 {
			t.Fatal("nil/zero Headless accessibility getters must return nil")
		}
		if _, ok := h.Find("any"); ok {
			t.Fatal("nil/zero Headless.Find must return false")
		}
		h.ClearAnnouncements()
	}

	var nilAX *dev.AccessibilityNode
	if nilAX.Find("x") != nil {
		t.Fatal("nil AccessibilityNode.Find must return nil")
	}

	h := dev.NewHeadless(core.Div().ID("root"))
	h.Close()
	if h.SemanticTree() != nil || h.AccessibilityTree() != nil || len(h.Announcements()) != 0 {
		t.Fatal("closed Headless accessibility getters must return nil")
	}
	if _, ok := h.Find("root"); ok {
		t.Fatal("closed Headless.Find must return false")
	}
	h.ClearAnnouncements()
}

func TestHeadlessAccessibilityTreePrivacyAndAntiPollution(t *testing.T) {
	t.Parallel()

	optRef := core.NewRef()
	root := core.Column(
		core.WithSemantics(
			core.NewSemantics().
				Role(core.RoleSlider).
				Label("SecretSlider").
				Value("50").
				ValueText("50%").
				Range(0, 100).
				Expanded(true).
				Index(1).
				Count(4).
				RowIndex(2).
				ColumnIndex(3).
				RowCount(5).
				ColumnCount(6).
				ActiveDescendant(optRef).
				Live(core.LivePolite).
				LiveAtomic(true).
				OnSetValue(func(*core.Cx, string) bool { return true }).
				OnExpand(func(*core.Cx, bool) {}).
				Build(),
			core.Div().ID("priv-slider").Private().Focusable(true).Style(core.NewStyle().Width(100).Height(30).Build()),
		),
		core.WithSemantics(
			core.NewSemantics().Role(core.RoleOption).Label("Choice").Build(),
			core.Div().ID("choice").Ref(optRef).Style(core.NewStyle().Width(80).Height(24).Build()),
		),
		core.WithSemantics(
			core.NewSemantics().Role(core.RoleTextField).Secure(true).Value("top-secret").ValueText("masked").
				OnSetValue(func(*core.Cx, string) bool { return true }).Build(),
			core.Div().ID("pwd").Style(core.NewStyle().Width(100).Height(24).Build()),
		),
		core.WithSemantics(
			core.NewSemantics().Role(core.RoleWebView).Value("https://internal.example/doc").Build(),
			core.Div().ID("wv").Style(core.NewStyle().Width(100).Height(24).Build()),
		),
	)

	h := dev.NewHeadless(root, dev.WithSize(400, 300), dev.WithVerifyIncremental(true))
	defer h.Close()

	// 1. SemanticTree & Find.
	st := h.SemanticTree()
	if st == nil || st.Root().Role() != core.RoleWindow {
		t.Fatalf("unexpected SemanticTree: %+v", st)
	}
	if _, ok := h.Find(""); ok {
		t.Fatal("Headless.Find(\"\") must return false")
	}
	sn, ok := h.Find("priv-slider")
	if !ok || sn.Label() != "SecretSlider" || !sn.Private() || sn.ActiveDescendantID() != "choice" {
		t.Fatalf("Find(priv-slider) mismatch: ok=%v label=%q priv=%v ad=%q", ok, sn.Label(), sn.Private(), sn.ActiveDescendantID())
	}

	// Redacted() clears Private & RoleWebView and exposes independent redacted byID.
	red := st.Redacted()
	if rp, ok := red.Find("priv-slider"); !ok || rp.Label() != "" || rp.Value() != "" || !rp.Private() {
		t.Fatalf("Redacted priv-slider mismatch: ok=%v label=%q val=%q", ok, rp.Label(), rp.Value())
	}
	if rwv, ok := red.Find("wv"); !ok || rwv.Value() != "" {
		t.Fatalf("Redacted wv mismatch: ok=%v val=%q", ok, rwv.Value())
	}

	// 2. AccessibilityTree preserves normal Private content (native screen reader), redacts Secure value,
	//    and returns deep-cloned Actions & pointers immune to caller mutation.
	ax1 := h.AccessibilityTree()
	if ax1 == nil || ax1.Role != core.RoleWindow {
		t.Fatalf("unexpected AccessibilityTree root: %+v", ax1)
	}
	if ax1.Find("") != nil {
		t.Fatal("AccessibilityNode.Find(\"\") must return nil")
	}
	privAX := ax1.Find("priv-slider")
	if privAX == nil || privAX.Label != "SecretSlider" || privAX.Value != "50" || privAX.ValueText != "50%" ||
		privAX.ActiveDescendantID != "choice" || privAX.Live != core.LivePolite || !privAX.LiveAtomic ||
		privAX.Min == nil || *privAX.Min != 0 || privAX.Max == nil || *privAX.Max != 100 ||
		privAX.Expanded == nil || !*privAX.Expanded ||
		privAX.Index == nil || *privAX.Index != 1 || privAX.Count == nil || *privAX.Count != 4 ||
		privAX.RowIndex == nil || *privAX.RowIndex != 2 || privAX.ColumnIndex == nil || *privAX.ColumnIndex != 3 ||
		privAX.RowCount == nil || *privAX.RowCount != 5 || privAX.ColumnCount == nil || *privAX.ColumnCount != 6 {
		t.Fatalf("privAX fields mismatch: %+v", privAX)
	}
	pwdAX := ax1.Find("pwd")
	if pwdAX == nil || !pwdAX.Secure || pwdAX.Value != "" || pwdAX.ValueText != "" || !slices.Contains(pwdAX.Actions, "set_value") {
		t.Fatalf("pwdAX mismatch: %+v", pwdAX)
	}

	// Mutate every pointer & slice in ax1 and assert ax2 is completely unpolluted.
	if len(privAX.Actions) == 0 {
		t.Fatal("expected non-empty Actions on priv-slider")
	}
	origFirstAct := privAX.Actions[0]
	privAX.Actions[0] = "MUTATED"
	*privAX.Min = -999
	*privAX.Max = -888
	*privAX.Expanded = false
	*privAX.Index = 999
	*privAX.Count = 999
	*privAX.RowIndex = 999
	*privAX.ColumnIndex = 999
	*privAX.RowCount = 999
	*privAX.ColumnCount = 999

	ax2 := h.AccessibilityTree()
	privAX2 := ax2.Find("priv-slider")
	if privAX2.Actions[0] != origFirstAct || *privAX2.Min != 0 || *privAX2.Max != 100 ||
		!*privAX2.Expanded || *privAX2.Index != 1 || *privAX2.Count != 4 ||
		*privAX2.RowIndex != 2 || *privAX2.ColumnIndex != 3 ||
		*privAX2.RowCount != 5 || *privAX2.ColumnCount != 6 {
		t.Fatalf("AccessibilityTree mutation polluted internal snapshot: %+v", privAX2)
	}

	// 3. Announcements & ClearAnnouncements via public dev API.
	h.Window().Announce("Saved", core.LivePolite)
	h.Window().Announce("Error!", core.LiveAssertive)
	gotAnn := h.Announcements()
	wantAnn := []dev.Announcement{
		{Text: "Saved", Politeness: core.LivePolite},
		{Text: "Error!", Politeness: core.LiveAssertive},
	}
	if !slices.Equal(gotAnn, wantAnn) {
		t.Fatalf("Announcements = %+v, want %+v", gotAnn, wantAnn)
	}
	// Mutating returned slice must not pollute stored announcements.
	gotAnn[0].Text = "TAMPERED"
	if h.Announcements()[0].Text != "Saved" {
		t.Fatal("Announcements() returned aliased slice")
	}
	h.ClearAnnouncements()
	if len(h.Announcements()) != 0 {
		t.Fatalf("Announcements after Clear = %+v, want empty", h.Announcements())
	}

	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental failed: %v", err)
	}
}

func TestHeadlessAccessibilityComplexOracleMutations(t *testing.T) {
	t.Parallel()

	swapOv := core.NewState(false)
	hideOvContent := core.NewState(false)
	failBoundary := core.NewState(false)
	renameOpt := core.NewState(false)
	optRef := core.NewRef()

	root := core.Func(func(cx *core.Cx) core.Element {
		optID := "opt-a"
		if renameOpt.Get(cx) {
			optID = "opt-b"
		}
		ov1 := core.Overlay(core.OverlaySpec{
			Position: &core.Point{X: 10, Y: 100},
			Content: func(ovCx *core.Cx) core.Element {
				st := core.NewStyle().Width(80).Height(30)
				if hideOvContent.Get(ovCx) {
					st.Hidden(true)
				}
				return core.WithSemantics(core.NewSemantics().Role(core.RoleOption).Label("Ov1").Build(),
					core.Div().ID("dup-ov").Style(st.Build()),
				)
			},
		})
		ov2 := core.Overlay(core.OverlaySpec{
			Position: &core.Point{X: 120, Y: 100},
			Content: func(*core.Cx) core.Element {
				return core.WithSemantics(core.NewSemantics().Role(core.RoleOption).Label("Ov2").Build(),
					core.Div().ID("dup-ov").Ref(optRef).Style(core.NewStyle().Width(80).Height(30).Build()),
				)
			},
		})
		overlays := []core.Element{ov1, ov2}
		if swapOv.Get(cx) {
			overlays = []core.Element{ov2, ov1}
		}
		return core.Column(
			core.WithSemantics(core.NewSemantics().Role(core.RoleComboBox).ActiveDescendant(optRef).Build(),
				core.Div().ID("combo").Style(core.NewStyle().Width(100).Height(28).Build()),
			),
			core.Div().ID(optID).Style(core.NewStyle().Width(60).Height(20).Build()),
			core.Each([]string{"dir/sub", "50%"}, func(s string) string { return s }, func(_ *core.Cx, _ int, s string) core.Element {
				return core.Text(s).ID("item")
			}),
			core.Div().Private().Children(
				core.ErrorBoundary(
					func(ebCx *core.Cx) core.Element {
						if failBoundary.Get(ebCx) {
							panic("oracle-boom")
						}
						return core.Text("SafeText").ID("eb-ok")
					},
					func(error, func()) core.Element {
						return core.WithSemantics(core.NewSemantics().Role(core.RoleButton).Build(),
							core.Div().ID("eb-fb").Children(core.Text("HiddenPII")),
						)
					},
				).ResetKey(failBoundary.Get(cx)),
			),
			core.WithSemantics(core.NewSemantics().Role(core.RoleTextField).Secure(true).Value("pw").Build(), core.Div().ID("sec")),
			core.WithSemantics(core.NewSemantics().Role(core.RoleWebView).Value("https://x.test").Build(), core.Div().ID("wv")),
			core.Fragment(overlays...),
		)
	})

	h := dev.NewHeadless(root,
		dev.WithSize(400, 300),
		dev.WithAllowDuplicateIDs(true),
		dev.WithVerifyIncremental(true),
	)
	defer h.Close()

	// Enable AX export so Oracle verifies both SemanticTree and AXNode across every mutation.
	if h.AccessibilityTree() == nil {
		t.Fatal("expected non-nil AccessibilityTree")
	}

	// Step 1: pure overlay reorder + key escaping check.
	if _, ok := h.Find("dir%2Fsub/item"); !ok {
		t.Fatal("missing escaped key dir%2Fsub/item")
	}
	if _, ok := h.Find("50%25/item"); !ok {
		t.Fatal("missing escaped key 50%25/item")
	}
	swapOv.Set(true)
	h.Settle()
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after overlay reorder: %v", err)
	}
	if combo, _ := h.Find("combo"); combo.ActiveDescendantID() != "dup-ov" {
		t.Fatalf("ActiveDescendantID after swap = %q, want dup-ov", combo.ActiveDescendantID())
	}

	// Step 2: empty overlay visRoot + ErrorBoundary failure + real skipPaint discrete input flush (PointerDown).
	hideOvContent.Set(true)
	failBoundary.Set(true)
	renameOpt.Set(true)
	// Discrete PointerDown triggers prepareDiscreteInput -> executeFramePipeline(skipPaint=true),
	// leaving committed SemanticTree untouched until full frame settles.
	h.SendPointer(core.PointerEvent{
		Phase:     core.PointerDown,
		Type:      core.PointerMouse,
		PointerID: core.MousePointerID,
		Button:    core.PointerButtonPrimary,
		Buttons:   core.PointerButtonsPrimary,
		Position:  core.Point{X: 20, Y: 10},
	})
	if _, stillOld := h.Find("opt-a"); !stillOld {
		t.Fatal("P1-4: PointerDown skipPaint must keep previous committed SemanticTree until Phase 4b runs")
	}
	if _, alreadyNew := h.Find("opt-b"); alreadyNew {
		t.Fatal("P1-4: PointerDown skipPaint unexpectedly exported Phase 4b early")
	}
	h.SendPointer(core.PointerEvent{
		Phase:     core.PointerUp,
		Type:      core.PointerMouse,
		PointerID: core.MousePointerID,
		Button:    core.PointerButtonPrimary,
		Position:  core.Point{X: 20, Y: 10},
	})
	h.Settle()
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after empty visRoot + ErrorBoundary + skipPaint: %v", err)
	}
	if _, ok := h.Find("opt-b"); !ok {
		t.Fatal("expected opt-b after Settle commits Phase 4b")
	}
	if fb, ok := h.Find("eb-fb"); !ok || fb.Label() != "" {
		t.Fatalf("ErrorBoundary redacted fallback button leaked label: ok=%v label=%q", ok, fb.Label())
	}

	// Step 3: recover ErrorBoundary and restore overlay content.
	hideOvContent.Set(false)
	failBoundary.Set(false)
	h.Settle()
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after recovery: %v", err)
	}
}

func TestHeadlessAccessibilityAllEnumMappings(t *testing.T) {
	t.Parallel()

	root := core.Column(
		core.WithSemantics(core.NewSemantics().Role(core.RoleCheckbox).Checked(core.TriStateUnset).HasPopup(core.PopupNone).SortDirection(core.SortNone).Live(core.LiveUnset).Orientation(core.OrientationUnset).Build(), core.Div().ID("e0")),
		core.WithSemantics(core.NewSemantics().Role(core.RoleCheckbox).Checked(core.TriStateFalse).HasPopup(core.PopupMenu).SortDirection(core.SortAscending).Live(core.LiveOff).Orientation(core.OrientationHorizontal).Build(), core.Div().ID("e1")),
		core.WithSemantics(core.NewSemantics().Role(core.RoleCheckbox).Checked(core.TriStateTrue).HasPopup(core.PopupListbox).SortDirection(core.SortDescending).Live(core.LivePolite).Orientation(core.OrientationVertical).Build(), core.Div().ID("e2")),
		core.WithSemantics(core.NewSemantics().Role(core.RoleCheckbox).Checked(core.TriStateMixed).HasPopup(core.PopupDialog).Live(core.LiveAssertive).Build(), core.Div().ID("e3")),
	)
	h := dev.NewHeadless(root, dev.WithSize(300, 200))
	defer h.Close()

	ax := h.AccessibilityTree()
	if ax == nil {
		t.Fatal("expected non-nil AccessibilityTree")
	}
	cases := []struct {
		id     string
		chk    core.TriState
		pop    core.PopupKind
		sort   core.SortDirection
		live   core.LivePoliteness
		orient core.SemanticOrientation
	}{
		{"e0", core.TriStateUnset, core.PopupNone, core.SortNone, core.LiveUnset, core.OrientationUnset},
		{"e1", core.TriStateFalse, core.PopupMenu, core.SortAscending, core.LiveOff, core.OrientationHorizontal},
		{"e2", core.TriStateTrue, core.PopupListbox, core.SortDescending, core.LivePolite, core.OrientationVertical},
		{"e3", core.TriStateMixed, core.PopupDialog, core.SortNone, core.LiveAssertive, core.OrientationUnset},
	}
	for _, tc := range cases {
		n := ax.Find(tc.id)
		if n == nil {
			t.Fatalf("missing AX node %q", tc.id)
		}
		if n.Checked != tc.chk || n.HasPopup != tc.pop || n.SortDirection != tc.sort || n.Live != tc.live || n.Orientation != tc.orient {
			t.Fatalf("%s enums = (chk=%v pop=%v sort=%v live=%v orient=%v), want (%v %v %v %v %v)",
				tc.id, n.Checked, n.HasPopup, n.SortDirection, n.Live, n.Orientation,
				tc.chk, tc.pop, tc.sort, tc.live, tc.orient)
		}
	}
}

func TestHeadlessAccessibilityRelationsProjection(t *testing.T) {
	t.Parallel()

	// Compile-time sentinel locking public dev.AccessibilityNode fields (D4475 #1 / D4478).
	var check dev.AccessibilityNode
	lockFields := func(_, _ *[]string) {}
	lockFields(&check.LabelledBy, &check.DescribedBy)

	explicitLbl, anonLbl, descRef := core.NewRef(), core.NewRef(), core.NewRef()
	root := core.Column(
		core.Text("Email").ID("email-lbl").Ref(explicitLbl),
		core.Text("Work").Ref(anonLbl),
		core.Text("Required field").Ref(descRef),
		core.WithSemantics(
			core.NewSemantics().Role(core.RoleTextField).LabelledBy(explicitLbl, anonLbl).DescribedBy(descRef).Build(),
			core.Div().ID("email-input"),
		),
	)
	h := dev.NewHeadless(root, dev.WithSize(400, 300), dev.WithVerifyIncremental(true))
	defer h.Close()

	ax := h.AccessibilityTree()
	if ax == nil {
		t.Fatal("expected non-nil AccessibilityTree")
	}
	field := ax.Find("email-input")
	if field == nil {
		t.Fatal("missing email-input")
	}
	if len(field.LabelledBy) != 2 || field.LabelledBy[0] != "email-lbl" || len(field.DescribedBy) != 1 {
		t.Fatalf("unexpected relation slices: labelledBy=%v describedBy=%v", field.LabelledBy, field.DescribedBy)
	}
	// Every exported ID (explicit and opaque AX alias) resolves via AccessibilityNode.Find.
	for _, id := range field.LabelledBy {
		if ax.Find(id) == nil {
			t.Fatalf("AccessibilityTree.Find(%q) returned nil for LabelledBy target", id)
		}
	}
	for _, id := range field.DescribedBy {
		if ax.Find(id) == nil {
			t.Fatalf("AccessibilityTree.Find(%q) returned nil for DescribedBy target", id)
		}
	}
	if field.Label != "Email Work" || field.Description != "Required field" {
		t.Fatalf("unexpected derived text: label=%q desc=%q", field.Label, field.Description)
	}
	// Mutating returned slice must not pollute internal snapshot.
	orig := field.LabelledBy[0]
	field.LabelledBy[0] = "MUTATED"
	if got := h.AccessibilityTree().Find("email-input").LabelledBy[0]; got != orig {
		t.Fatalf("AccessibilityTree.LabelledBy mutation leaked: got %q, want %q", got, orig)
	}
}
