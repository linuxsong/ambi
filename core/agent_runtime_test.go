package core

import (
	"encoding/json"
	"errors"
	"image"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

type mockProcessNamePlatform struct {
	platform.Platform
	name string
}

func (p *mockProcessNamePlatform) ProcessName() string { return p.name }

type mockAgentOffscreenRasterizer struct {
	img         *image.RGBA
	err         error
	calls       int
	lastScene   any
	closedCount int
}

func (m *mockAgentOffscreenRasterizer) RenderImage(sc any, _ any) (*image.RGBA, error) {
	m.calls++
	m.lastScene = sc
	if m.err != nil {
		return nil, m.err
	}
	if m.img != nil {
		return m.img, nil
	}
	return image.NewRGBA(image.Rect(0, 0, 8, 8)), nil
}

func (m *mockAgentOffscreenRasterizer) ReleaseImages([]uint64) {}

func (m *mockAgentOffscreenRasterizer) Close() {
	m.closedCount++
}

func findAgentSnap(root *corebridge.AgentNodeSnapshot, id string) *corebridge.AgentNodeSnapshot {
	if root == nil {
		return nil
	}
	if root.ID == id {
		return root
	}
	for _, child := range root.Children {
		if found := findAgentSnap(child, id); found != nil {
			return found
		}
	}
	return nil
}

func TestObserveNodeActionsQ9ResolveActionAuthority(t *testing.T) {
	// 1. AppName() reads Identity().Name, falls back to platform.ProcessName(app.plat), and handles nil.
	if got := (*appBridgeHandle)(nil).AppName(); got == "" {
		t.Fatal("nil bridge AppName() must fall back to non-empty process name")
	}
	platApp := newInitializedApp()
	defer platApp.closeApp()
	platApp.plat = &mockProcessNamePlatform{name: "PlatformProcName"}
	platRT := platApp.newBridgeHandle().(corebridge.AgentRuntime)
	if got := platRT.AppName(); got != "PlatformProcName" {
		t.Fatalf("AppName fallback = %q, want PlatformProcName", got)
	}
	if maxCap, hiddenCap := (*appBridgeHandle)(nil).AgentCapabilities(); maxCap != corebridge.AgentCapRead || hiddenCap != corebridge.AgentCapRead {
		t.Fatalf("nil AgentCapabilities = (%d, %d), want (Read, Read)", maxCap, hiddenCap)
	}
	if (*appBridgeHandle)(nil).AgentWindows() != nil || (*appBridgeHandle)(nil).AgentWindow("") != nil {
		t.Fatal("nil bridge windows must be nil")
	}

	hcID := newHeadlessCore(corebridge.HeadlessConfig{
		Root:     Div(),
		Identity: corebridge.AppIdentityDTO{ID: "com.ambi.agent", Name: "IdentityAppName", Version: "1.0"},
	})
	defer hcID.Close()
	idRT := hcID.app.newBridgeHandle().(corebridge.AgentRuntime)
	if got := idRT.AppName(); got != "IdentityAppName" {
		t.Fatalf("AppName from Identity = %q, want IdentityAppName", got)
	}

	// 2. Full Observe projection (42 wire fields + 2 provenance flags + #38b relation filtering + Q9 actions).
	app := newInitializedApp()
	defer app.closeApp()
	app.SetAgentCapability(Sensitive)

	readAct := NewAction("doc.read", Read)
	interactAct := NewAction("doc.edit", Interact)
	mutateAct := NewAction("doc.save", Mutate)
	sensitiveAct := NewAction("doc.secret", Sensitive)
	conflictWinAct := NewAction("doc.conflict", Read)
	conflictRegAct := NewAction("doc.conflict", Read)
	app.RegisterActions(conflictRegAct)

	pubLabelRef := NewRef()
	anonLabelRef := NewRef()
	privLabelRef := NewRef()
	privDescRef := NewRef()
	focusRef := NewRef()

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		App:   app,
		Title: "Observe Win",
		Root: Column(
			Text("Public Label").ID("pub-lbl").Ref(pubLabelRef),
			Text("Anon Label").Ref(anonLabelRef),
			Text("Secret Label").ID("priv-lbl").Private().Ref(privLabelRef),
			Text("Secret Desc").Private().Ref(privDescRef),
			WithSemantics(NewSemantics().
				Role(RoleSlider).
				Value("42").
				ValueText("forty two").
				Placeholder("hint").
				Range(0, 100).
				Checked(TriStateMixed).
				Expanded(true).
				HasPopup(PopupListbox).
				Multiselectable(true).
				Count(10).
				RowCount(5).
				ColumnCount(2).
				RowIndex(1).
				ColumnIndex(0).
				Index(3).
				Level(2).
				Required(true).
				Invalid(true).
				Orientation(OrientationHorizontal).
				SortDirection(SortAscending).
				Live(LivePolite).
				LiveAtomic(true).
				Selected(true).
				Modal(true).
				Options([]string{"optA", "optB"}).
				LabelledBy(pubLabelRef, anonLabelRef).
				DescribedBy(privDescRef).
				OnActivate(func(*Cx) {}).
				OnSetValue(func(*Cx, string) bool { return true }).
				OnIncrement(func(*Cx) {}).
				OnDecrement(func(*Cx) {}).
				OnExpand(func(*Cx, bool) {}).
				OnSelect(func(*Cx, bool) {}).
				Build(),
				Div().ID("full-node").Ref(focusRef).Focusable(true).
					On(readAct.Handle(func(*Cx) error { return nil })).
					On(interactAct.Handle(func(*Cx) error { return nil })).
					On(mutateAct.Handle(func(*Cx) error { return nil })).
					On(sensitiveAct.Handle(func(*Cx) error { return nil })).
					On(conflictWinAct.Handle(func(*Cx) error { return nil })).
					OnContextMenu(func(*Cx, ContextMenuEvent) bool { return true }),
			),
			WithSemantics(NewSemantics().
				Role(RoleGroup).
				LabelledBy(privLabelRef).
				DescribedBy(privDescRef).
				Options([]string{}).
				Build(),
				Div().ID("derived-priv"),
			),
			WithSemantics(NewSemantics().Role(RoleCheckbox).Checked(TriStateTrue).Build(), Div().ID("checked-true")),
			WithSemantics(NewSemantics().Role(RoleCheckbox).Checked(TriStateFalse).Build(), Div().ID("checked-false")),
			Rich(Span("hello "), Span("code").SemanticRole(SpanRoleCode)).ID("rich-node"),
			WithSemantics(NewSemantics().Role(RoleButton).OnActivate(func(*Cx) {}).Build(),
				Div().ID("disabled-node").Disabled(true).
					On(readAct.Handle(func(*Cx) error { return nil })),
			),
		),
	})
	defer hc.Close()

	hc.Focus(uint64(focusRef.NodeID()))
	hc.Settle()

	rt := app.newBridgeHandle().(corebridge.AgentRuntime)
	if maxCap, hiddenCap := rt.AgentCapabilities(); maxCap != corebridge.AgentCapSensitive || hiddenCap != corebridge.AgentCapRead {
		t.Fatalf("live AgentCapabilities = (%d, %d), want (Sensitive, Read)", maxCap, hiddenCap)
	}
	wins := rt.AgentWindows()
	if len(wins) != 1 || wins[0].Title != "Observe Win" || !wins[0].HasPresented {
		t.Fatalf("AgentWindows = %+v", wins)
	}
	if blocker, blocked := rt.AgentAppModalBlocker(); blocked || blocker != "" {
		t.Fatalf("AgentAppModalBlocker = (%q, %v), want empty/false", blocker, blocked)
	}
	aw := rt.AgentWindow("")
	if aw == nil || aw.Info().ID != wins[0].ID {
		t.Fatalf("AgentWindow(\"\") = %v, want %s", aw, wins[0].ID)
	}
	if rt.AgentWindow(wins[0].ID) == nil || rt.AgentWindow("w999999") != nil {
		t.Fatal("AgentWindow by ID lookup mismatch")
	}
	if msg := aw.NoElementMessage(""); msg == "" {
		t.Fatal("NoElementMessage empty id must be non-empty")
	}
	if msg := aw.NoElementMessage("missing-x"); !strings.Contains(msg, "missing-x") {
		t.Fatalf("NoElementMessage = %q", msg)
	}

	snapMutate, aerr := aw.Observe(true, corebridge.AgentCapMutate)
	if aerr != nil || snapMutate.Tree == nil {
		t.Fatalf("Observe(redact=true, Mutate) err=%v snap=%+v", aerr, snapMutate)
	}
	if snapMutate.Focus != "full-node" || snapMutate.Window != wins[0].ID || snapMutate.Rev == 0 || snapMutate.Frame == 0 {
		t.Fatalf("Observe meta = %+v", snapMutate)
	}

	full := findAgentSnap(snapMutate.Tree, "full-node")
	if full == nil {
		t.Fatal("missing full-node in snapshot")
	}
	if full.Role != "slider" || full.Value != "42" || full.ValueText != "forty two" || full.Placeholder != "hint" {
		t.Fatalf("basic fields mismatch: %+v", full)
	}
	if full.Min == nil || *full.Min != 0 || full.Max == nil || *full.Max != 100 {
		t.Fatalf("range mismatch: min=%v max=%v", full.Min, full.Max)
	}
	if full.Checked == nil || *full.Checked || !full.Mixed {
		t.Fatalf("TriStateMixed projection mismatch: checked=%v mixed=%v", full.Checked, full.Mixed)
	}
	if full.Expanded == nil || !*full.Expanded || full.HasPopup != "listbox" || !full.Multiselectable {
		t.Fatalf("expanded/popup/multi mismatch: %+v", full)
	}
	if full.Count == nil || *full.Count != 10 || full.RowCount == nil || *full.RowCount != 5 ||
		full.ColumnCount == nil || *full.ColumnCount != 2 || full.RowIndex == nil || *full.RowIndex != 1 ||
		full.ColumnIndex == nil || *full.ColumnIndex != 0 || full.Index == nil || *full.Index != 3 || full.Level != 2 {
		t.Fatalf("coords/level mismatch: %+v", full)
	}
	if !full.Required || !full.Invalid || full.Orientation != "horizontal" || full.SortDirection != "ascending" ||
		full.Live != "polite" || !full.LiveAtomic || !full.Focused || !full.Selected || !full.Modal {
		t.Fatalf("flags/enums mismatch: %+v", full)
	}
	if !slices.Equal(full.Options, []string{"optA", "optB"}) {
		t.Fatalf("Options = %v, want [optA optB]", full.Options)
	}
	// #38b D4478: LabelledBy filters out anonLabelRef, keeping only pub-lbl; DescribedBy filters out anonymous privDescRef.
	if !slices.Equal(full.LabelledBy, []string{"pub-lbl"}) {
		t.Fatalf("LabelledBy = %v, want [pub-lbl]", full.LabelledBy)
	}
	if len(full.DescribedBy) != 0 {
		t.Fatalf("DescribedBy = %v, want empty (anonymous target filtered)", full.DescribedBy)
	}
	// D4663 #G3 + Q9: increment/decrement/scroll_to excluded; doc.conflict excluded (wrong meta); doc.secret excluded (> Mutate).
	for _, forbidden := range []string{"increment", "decrement", "scroll_to", "doc.conflict", "doc.secret"} {
		if slices.Contains(full.Actions, forbidden) {
			t.Fatalf("Node.Actions must not contain %q, got %v", forbidden, full.Actions)
		}
	}
	for _, wantAct := range []string{"activate", "focus", "set_value", "expand", "collapse", "context_menu", "select", "doc.edit", "doc.read", "doc.save"} {
		if !slices.Contains(full.Actions, wantAct) {
			t.Fatalf("Node.Actions missing %q, got %v", wantAct, full.Actions)
		}
	}
	// Disabled node exposes no live named actions.
	if dis := findAgentSnap(snapMutate.Tree, "disabled-node"); dis == nil || len(dis.Actions) != 0 {
		t.Fatalf("disabled node actions = %v, want empty", dis)
	}
	// Checked true/false projections.
	if ct := findAgentSnap(snapMutate.Tree, "checked-true"); ct == nil || ct.Checked == nil || !*ct.Checked || ct.Mixed {
		t.Fatalf("checked-true = %+v", ct)
	}
	if cf := findAgentSnap(snapMutate.Tree, "checked-false"); cf == nil || cf.Checked == nil || *cf.Checked || cf.Mixed {
		t.Fatalf("checked-false = %+v", cf)
	}
	// InlineSemantics projection.
	if rich := findAgentSnap(snapMutate.Tree, "rich-node"); rich == nil || len(rich.InlineSemantics) != 1 || rich.InlineSemantics[0].Role != "code" {
		t.Fatalf("rich-node InlineSemantics = %+v", rich)
	}
	// Derived private provenance flags & redaction + non-nil empty Options preserved on non-private node.
	dpRedacted := findAgentSnap(snapMutate.Tree, "derived-priv")
	if dpRedacted == nil || !dpRedacted.LabelDerivedPrivate || !dpRedacted.DescriptionDerivedPrivate ||
		dpRedacted.Label != "" || dpRedacted.Description != "" || dpRedacted.Options == nil || len(dpRedacted.Options) != 0 {
		t.Fatalf("derived-priv redacted = %+v", dpRedacted)
	}
	// Unredacted Sensitive observe includes doc.secret and unredacted derived private text.
	snapSens, aerr := aw.Observe(false, corebridge.AgentCapSensitive)
	if aerr != nil {
		t.Fatalf("Observe(Sensitive) err=%v", aerr)
	}
	if fullSens := findAgentSnap(snapSens.Tree, "full-node"); fullSens == nil || !slices.Contains(fullSens.Actions, "doc.secret") {
		t.Fatalf("Sensitive Observe missing doc.secret: %+v", fullSens)
	}
	if dpSens := findAgentSnap(snapSens.Tree, "derived-priv"); dpSens == nil || dpSens.Label != "Secret Label" || dpSens.Description != "Secret Desc" {
		t.Fatalf("Sensitive Observe derived-priv = %+v", dpSens)
	}

	// 3. AgentWindow("") falls back to unpresented live window when no presented window exists.
	unpresApp := newInitializedApp()
	defer unpresApp.closeApp()
	unpresWin := &Window{id: nextWindowID.Add(1), app: unpresApp, pipeline: newFramePipeline(newTreeStore(unpresApp), nil)}
	unpresApp.windows = append(unpresApp.windows, unpresWin)
	unpresRT := unpresApp.newBridgeHandle().(corebridge.AgentRuntime)
	gotUnpres := unpresRT.AgentWindow("")
	if gotUnpres == nil || gotUnpres.Info().HasPresented {
		t.Fatalf("unpresented fallback = %+v", gotUnpres)
	}
	if _, obsErr := gotUnpres.Observe(true, corebridge.AgentCapRead); obsErr == nil || obsErr.Code != corebridge.AgentErrNotFound {
		t.Fatalf("Observe on unpresented window = %+v, want not_found", obsErr)
	}
}

func TestAgentActAllTenOpsAndErrorPriority(t *testing.T) {
	app := newInitializedApp()
	defer app.closeApp()
	app.SetAgentCapability(Sensitive)

	activated := 0
	toggled := 0
	expandedLog := []bool{}
	selectedLog := []bool{}
	ctxMenuCount := 0
	expandedState := NewState(false)
	selectedState := NewState(false)
	fieldState := NewTextFieldState("hello")

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		App:    app,
		Width:  200,
		Height: 120,
		Root: Func(func(cx *Cx) Element {
			return Column(
				WithSemantics(NewSemantics().Role(RoleButton).OnActivate(func(*Cx) {
					activated++
				}).Build(), Div().ID("btn").Focusable(true)),
				WithSemantics(NewSemantics().Role(RoleCheckbox).Checked(TriStateFalse).OnActivate(func(*Cx) {
					toggled++
				}).Build(), Div().ID("chk").Focusable(true)),
				EditableText(EditableTextSpec{State: fieldState}).ID("edit"),
				WithSemantics(NewSemantics().Secure(true).ReadOnly(true).Build(),
					EditableText(EditableTextSpec{State: NewTextFieldState("secret")}).ID("sec-ro"),
				),
				WithSemantics(NewSemantics().Role(RoleTextField).Secure(true).Busy(true).OnSetValue(func(*Cx, string) bool { return true }).Build(),
					Div().ID("sec-busy"),
				),
				WithSemantics(NewSemantics().Role(RoleButton).Busy(true).OnActivate(func(*Cx) {}).Build(),
					Div().ID("busy-btn"),
				),
				WithSemantics(NewSemantics().Role(RoleButton).Secure(true).OnActivate(func(*Cx) {}).Build(),
					Div().ID("dis-btn").Disabled(true),
				),
				WithSemantics(NewSemantics().
					Role(RoleButton).
					Expanded(expandedState.Get(cx)).
					OnExpand(func(_ *Cx, want bool) {
						expandedLog = append(expandedLog, want)
						expandedState.Set(want)
					}).Build(),
					Div().ID("disc"),
				),
				WithSemantics(NewSemantics().Role(RoleListBox).Multiselectable(true).Build(),
					Div().ID("multi-list").Child(
						WithSemantics(NewSemantics().
							Role(RoleOption).
							Selected(selectedState.Get(cx)).
							OnSelect(func(_ *Cx, want bool) {
								selectedLog = append(selectedLog, want)
								selectedState.Set(want)
							}).Build(),
							Div().ID("item"),
						),
					),
				),
				Div().ID("ctx-node").OnContextMenu(func(*Cx, ContextMenuEvent) bool {
					ctxMenuCount++
					return true
				}),
				ScrollView(ScrollViewSpec{Child: Column(
					Div().Style(NewStyle().Width(100).Height(300).Build()),
					Div().ID("scroll-target").Style(NewStyle().Width(100).Height(20).Build()),
				)}).Style(NewStyle().Width(100).Height(40).Build()),
			)
		}),
	})
	defer hc.Close()

	aw := hc.win.agentWindow()
	curRev := func() uint64 { return aw.WaitState().SemRev }

	// Reject non-agent ops ("press", "increment", "decrement", "bogus") after Stale/NotFound/Disabled.
	if res := aw.Act(corebridge.AgentActRequest{
		Rev: curRev() + 99, Target: "btn", Op: "press", GrantedCap: corebridge.AgentCapSensitive,
	}); res.Err == nil || res.Err.Code != corebridge.AgentErrStale {
		t.Fatalf("unknown op with stale rev = %+v, want stale", res)
	}
	if res := aw.Act(corebridge.AgentActRequest{
		Rev: curRev(), Target: "missing", Op: "press", GrantedCap: corebridge.AgentCapSensitive,
	}); res.Err == nil || res.Err.Code != corebridge.AgentErrNotFound {
		t.Fatalf("unknown op with missing target = %+v, want not_found", res)
	}
	if res := aw.Act(corebridge.AgentActRequest{
		Rev: curRev(), Target: "dis-btn", Op: "press", GrantedCap: corebridge.AgentCapSensitive,
	}); res.Err == nil || res.Err.Code != corebridge.AgentErrDisabled {
		t.Fatalf("unknown op on disabled target = %+v, want disabled", res)
	}
	if res := aw.Act(corebridge.AgentActRequest{
		Rev: curRev(), Target: "busy-btn", Op: "press", GrantedCap: corebridge.AgentCapSensitive,
	}); res.Err == nil || res.Err.Code != corebridge.AgentErrBadRequest {
		t.Fatalf("unknown op on busy target = %+v, want bad_request", res)
	}
	for _, badOp := range []string{"press", "increment", "decrement", "bogus"} {
		res := aw.Act(corebridge.AgentActRequest{
			Rev: curRev(), Target: "btn", Op: badOp, GrantedCap: corebridge.AgentCapSensitive,
		})
		if res.Err == nil || res.Err.Code != corebridge.AgentErrBadRequest {
			t.Fatalf("Act(%q) = %+v, want bad_request", badOp, res)
		}
	}

	// Error priority checks (ADR-004 & D3424 #1):
	// 1) Base Interact cap Denied before BadRequest/Stale (even for set_value).
	if res := aw.Act(corebridge.AgentActRequest{Rev: 0, Target: "btn", Op: "press", GrantedCap: corebridge.AgentCapRead}); res.Err == nil || res.Err.Code != corebridge.AgentErrDenied {
		t.Fatalf("low base cap = %+v, want denied", res)
	}
	if res := aw.Act(corebridge.AgentActRequest{Rev: curRev() + 99, Target: "dis-btn", Op: "set_value", GrantedCap: corebridge.AgentCapRead}); res.Err == nil || res.Err.Code != corebridge.AgentErrDenied {
		t.Fatalf("set_value under Read cap = %+v, want denied", res)
	}
	// 1b) Idle set_value without Mutate cap preserves Stale -> NotFound -> Disabled -> Denied order.
	if res := aw.Act(corebridge.AgentActRequest{Rev: curRev() + 99, Target: "dis-btn", Op: "set_value", GrantedCap: corebridge.AgentCapInteract}); res.Err == nil || res.Err.Code != corebridge.AgentErrStale {
		t.Fatalf("idle stale set_value under Interact = %+v, want stale", res)
	}
	if res := aw.Act(corebridge.AgentActRequest{Rev: curRev(), Target: "missing", Op: "set_value", GrantedCap: corebridge.AgentCapInteract}); res.Err == nil || res.Err.Code != corebridge.AgentErrNotFound {
		t.Fatalf("idle missing set_value under Interact = %+v, want not_found", res)
	}
	if res := aw.Act(corebridge.AgentActRequest{Rev: curRev(), Target: "dis-btn", Op: "set_value", GrantedCap: corebridge.AgentCapInteract}); res.Err == nil || res.Err.Code != corebridge.AgentErrDisabled {
		t.Fatalf("idle disabled set_value under Interact = %+v, want disabled", res)
	}
	if res := aw.Act(corebridge.AgentActRequest{Rev: curRev(), Target: "edit", Op: "set_value", ValueIsString: false, GrantedCap: corebridge.AgentCapInteract}); res.Err == nil || res.Err.Code != corebridge.AgentErrDenied {
		t.Fatalf("idle enabled set_value under Interact = %+v, want denied", res)
	}
	// 2) Stale rev before NotFound.
	if res := aw.Act(corebridge.AgentActRequest{Rev: curRev() + 99, Target: "missing", Op: "activate", GrantedCap: corebridge.AgentCapSensitive}); res.Err == nil || res.Err.Code != corebridge.AgentErrStale {
		t.Fatalf("stale rev = %+v, want stale", res)
	}
	// 3) NotFound for missing target.
	if res := aw.Act(corebridge.AgentActRequest{Rev: curRev(), Target: "missing", Op: "activate", GrantedCap: corebridge.AgentCapSensitive}); res.Err == nil || res.Err.Code != corebridge.AgentErrNotFound {
		t.Fatalf("missing target = %+v, want not_found", res)
	}
	// 4) Disabled before node cap (Sensitive on Secure dis-btn) / bad_request.
	if res := aw.Act(corebridge.AgentActRequest{Rev: curRev(), Target: "dis-btn", Op: "set_value", GrantedCap: corebridge.AgentCapMutate}); res.Err == nil || res.Err.Code != corebridge.AgentErrDisabled {
		t.Fatalf("disabled node = %+v, want disabled", res)
	}
	// 5) Node cap Denied before Busy/BadRequest (sec-ro is Secure + ReadOnly; sec-busy is Secure + Busy).
	if res := aw.Act(corebridge.AgentActRequest{Rev: curRev(), Target: "sec-ro", Op: "set_value", ValueString: "x", ValueIsString: true, GrantedCap: corebridge.AgentCapMutate}); res.Err == nil || res.Err.Code != corebridge.AgentErrDenied {
		t.Fatalf("sec-ro under Mutate = %+v, want denied", res)
	}
	if res := aw.Act(corebridge.AgentActRequest{Rev: curRev(), Target: "sec-busy", Op: "set_value", ValueString: "x", ValueIsString: true, GrantedCap: corebridge.AgentCapMutate}); res.Err == nil || res.Err.Code != corebridge.AgentErrDenied {
		t.Fatalf("sec-busy under Mutate = %+v, want denied", res)
	}
	// 6) Busy -> Disabled when capability is satisfied.
	if res := aw.Act(corebridge.AgentActRequest{Rev: curRev(), Target: "busy-btn", Op: "activate", GrantedCap: corebridge.AgentCapSensitive}); res.Err == nil || res.Err.Code != corebridge.AgentErrDisabled {
		t.Fatalf("busy-btn = %+v, want disabled", res)
	}
	// 7) Static validity: set_value requires ValueIsString, unsupported op -> BadRequest.
	if res := aw.Act(corebridge.AgentActRequest{Rev: curRev(), Target: "edit", Op: "set_value", ValueIsString: false, GrantedCap: corebridge.AgentCapMutate}); res.Err == nil || res.Err.Code != corebridge.AgentErrBadRequest {
		t.Fatalf("non-string set_value = %+v, want bad_request", res)
	}
	if res := aw.Act(corebridge.AgentActRequest{Rev: curRev(), Target: "btn", Op: "expand", GrantedCap: corebridge.AgentCapSensitive}); res.Err == nil || res.Err.Code != corebridge.AgentErrBadRequest {
		t.Fatalf("unsupported expand on btn = %+v, want bad_request", res)
	}

	// Execute all 10 supported ops!
	runOK := func(req corebridge.AgentActRequest) corebridge.AgentExecResult {
		t.Helper()
		req.Rev = curRev()
		req.GrantedCap = corebridge.AgentCapSensitive
		res := aw.Act(req)
		if res.Err != nil {
			t.Fatalf("Act(%s on %s) failed: %+v", req.Op, req.Target, res.Err)
		}
		hc.Settle()
		return res
	}
	runOK(corebridge.AgentActRequest{Target: "btn", Op: "activate"})
	runOK(corebridge.AgentActRequest{Target: "btn", Op: "focus"})
	runOK(corebridge.AgentActRequest{Target: "chk", Op: "toggle"})
	runOK(corebridge.AgentActRequest{Target: "edit", Op: "set_value", ValueString: "world", ValueIsString: true})
	runOK(corebridge.AgentActRequest{Target: "disc", Op: "expand"})
	runOK(corebridge.AgentActRequest{Target: "disc", Op: "collapse"})
	runOK(corebridge.AgentActRequest{Target: "item", Op: "select"})
	runOK(corebridge.AgentActRequest{Target: "item", Op: "deselect"})
	runOK(corebridge.AgentActRequest{Target: "ctx-node", Op: "context_menu"})
	scrollRes := runOK(corebridge.AgentActRequest{Target: "scroll-target", Op: "scroll_to"})
	if scrollRes.NextGen == 0 || !scrollRes.Executed {
		t.Fatalf("scroll_to inside ScrollView = %+v, want NextGen>0 Executed=true", scrollRes)
	}
	if activated != 1 || toggled != 1 || fieldState.PeekText() != "world" ||
		!slices.Equal(expandedLog, []bool{true, false}) ||
		!slices.Equal(selectedLog, []bool{true, false}) ||
		ctxMenuCount != 1 {
		t.Fatalf("10-op side effects mismatch: act=%d tog=%d text=%q exp=%v sel=%v ctx=%d",
			activated, toggled, fieldState.PeekText(), expandedLog, selectedLog, ctxMenuCount)
	}

	// Closed window returns NotFound.
	hc.Close()
	if res := aw.Act(corebridge.AgentActRequest{Rev: 1, Target: "btn", Op: "activate", GrantedCap: corebridge.AgentCapSensitive}); res.Err == nil || res.Err.Code != corebridge.AgentErrNotFound {
		t.Fatalf("closed window Act = %+v, want not_found", res)
	}
}

func TestAgentActCapCombinationsAndInvokeModalScope(t *testing.T) {
	app := newInitializedApp()
	defer app.closeApp()
	app.SetAgentCapability(Sensitive)

	if got := nodeActivateCap(nil); got != corebridge.AgentCapInteract {
		t.Fatalf("nodeActivateCap(nil) = %d, want AgentCapInteract", got)
	}
	if got := nodeActivateCap(&RenderNode{}); got != corebridge.AgentCapInteract {
		t.Fatalf("nodeActivateCap(no cold) = %d, want AgentCapInteract", got)
	}

	interactAct := NewAction("cap.interact", Interact)
	mutateAct := NewAction("cap.mutate", Mutate)
	sensAct := NewAction("cap.sens", Sensitive)
	typedSensAct := NewActionOf[int]("cap.typed_sens", Sensitive)
	modalAct := NewAction("modal.inside", Interact)
	outerAct := NewAction("modal.outside", Interact)
	noHandlerAct := NewAction("modal.unhandled", Interact)
	showModal := NewState(false)
	runs := []string{}

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		App: app,
		Root: Func(func(cx *Cx) Element {
			children := []Element{
				Div().ID("pure-interact").Action(interactAct).
					On(interactAct.Handle(func(*Cx) error { runs = append(runs, "pure-interact"); return nil })),
				Div().ID("click-only").OnClick(func(*Cx) { runs = append(runs, "click-only") }),
				WithSemantics(NewSemantics().Role(RoleButton).OnActivate(func(*Cx) {
					runs = append(runs, "sem-activate")
				}).Build(), Div().ID("sem-activate")),
				Div().ID("hybrid-interact").
					OnClick(func(*Cx) { runs = append(runs, "hybrid-int-click") }).
					Action(interactAct).
					On(interactAct.Handle(func(*Cx) error { runs = append(runs, "hybrid-int-act"); return nil })),
				Div().ID("hybrid-sens").
					OnClick(func(*Cx) { runs = append(runs, "hybrid-sens-click") }).
					Action(sensAct).
					On(sensAct.Handle(func(*Cx) error { runs = append(runs, "hybrid-sens-act"); return nil })),
				WithSemantics(NewSemantics().Role(RoleCheckbox).Checked(TriStateFalse).Build(),
					Div().ID("toggle-click").OnClick(func(*Cx) { runs = append(runs, "toggle-click") }),
				),
				WithSemantics(NewSemantics().Role(RoleButton).Expanded(false).OnActivate(func(*Cx) {
					runs = append(runs, "exp-onactivate")
				}).Build(), Div().ID("exp-onactivate")),
				Div().ID("plain-nonact"),
				Div().ID("act-btn").Action(mutateAct).
					On(mutateAct.Handle(func(*Cx) error { runs = append(runs, "mutate"); return nil })),
				Div().ID("argcall-btn").Action(typedSensAct.With(7)).
					On(typedSensAct.Handle(func(_ *Cx, val int) error {
						if val == 7 {
							runs = append(runs, "typed7")
						}
						return nil
					})),
				WithSemantics(NewSemantics().Role(RoleButton).Expanded(false).Build(),
					Div().ID("exp-fallback").Action(mutateAct).
						On(mutateAct.Handle(func(*Cx) error { runs = append(runs, "exp-fallback"); return nil })),
				),
				WithSemantics(NewSemantics().Role(RoleButton).Expanded(false).OnExpand(func(*Cx, bool) {
					runs = append(runs, "exp-explicit")
				}).Build(),
					Div().ID("exp-explicit").Action(mutateAct),
				),
				Div().ID("outer-node").
					On(outerAct.Handle(func(*Cx) error { runs = append(runs, "outer"); return nil })),
			}
			if showModal.Get(cx) {
				children = append(children, Overlay(OverlaySpec{
					Modal: true,
					Content: func(*Cx) Element {
						return Div().ID("modal-body").
							On(modalAct.Handle(func(*Cx) error { runs = append(runs, "modal"); return nil })).
							Child(
								Div().ID("modal-trigger").Action(noHandlerAct),
							)
					},
				}))
			}
			return Column(children...)
		}),
	})
	defer hc.Close()

	aw := hc.win.agentWindow()
	rev := aw.WaitState().SemRev

	// Pure Interact named .Action(...) succeeds under Interact.
	if res := aw.Act(corebridge.AgentActRequest{Rev: rev, Target: "pure-interact", Op: "activate", GrantedCap: corebridge.AgentCapInteract}); res.Err != nil {
		t.Fatalf("pure-interact under Interact failed: %+v", res)
	}

	// Plain OnClick requires Mutate.
	if res := aw.Act(corebridge.AgentActRequest{Rev: rev, Target: "click-only", Op: "activate", GrantedCap: corebridge.AgentCapInteract}); res.Err == nil || res.Err.Code != corebridge.AgentErrDenied {
		t.Fatalf("click-only under Interact = %+v, want denied", res)
	}
	if res := aw.Act(corebridge.AgentActRequest{Rev: rev, Target: "click-only", Op: "activate", GrantedCap: corebridge.AgentCapMutate}); res.Err != nil {
		t.Fatalf("click-only under Mutate failed: %+v", res)
	}

	// Semantic OnActivate requires Mutate.
	if res := aw.Act(corebridge.AgentActRequest{Rev: rev, Target: "sem-activate", Op: "activate", GrantedCap: corebridge.AgentCapInteract}); res.Err == nil || res.Err.Code != corebridge.AgentErrDenied {
		t.Fatalf("sem-activate under Interact = %+v, want denied", res)
	}
	if res := aw.Act(corebridge.AgentActRequest{Rev: rev, Target: "sem-activate", Op: "activate", GrantedCap: corebridge.AgentCapMutate}); res.Err != nil {
		t.Fatalf("sem-activate under Mutate failed: %+v", res)
	}

	// Hybrid OnClick + Interact Action requires Mutate (not downgraded to Interact).
	if res := aw.Act(corebridge.AgentActRequest{Rev: rev, Target: "hybrid-interact", Op: "activate", GrantedCap: corebridge.AgentCapInteract}); res.Err == nil || res.Err.Code != corebridge.AgentErrDenied {
		t.Fatalf("hybrid-interact under Interact = %+v, want denied", res)
	}
	if res := aw.Act(corebridge.AgentActRequest{Rev: rev, Target: "hybrid-interact", Op: "activate", GrantedCap: corebridge.AgentCapMutate}); res.Err != nil {
		t.Fatalf("hybrid-interact under Mutate failed: %+v", res)
	}

	// Hybrid OnClick + Sensitive Action requires Sensitive.
	if res := aw.Act(corebridge.AgentActRequest{Rev: rev, Target: "hybrid-sens", Op: "activate", GrantedCap: corebridge.AgentCapInteract}); res.Err == nil || res.Err.Code != corebridge.AgentErrDenied {
		t.Fatalf("hybrid-sens under Interact = %+v, want denied", res)
	}
	if res := aw.Act(corebridge.AgentActRequest{Rev: rev, Target: "hybrid-sens", Op: "activate", GrantedCap: corebridge.AgentCapMutate}); res.Err == nil || res.Err.Code != corebridge.AgentErrDenied {
		t.Fatalf("hybrid-sens under Mutate = %+v, want denied", res)
	}
	if res := aw.Act(corebridge.AgentActRequest{Rev: rev, Target: "hybrid-sens", Op: "activate", GrantedCap: corebridge.AgentCapSensitive}); res.Err != nil {
		t.Fatalf("hybrid-sens under Sensitive failed: %+v", res)
	}

	// OnClick-backed toggle requires Mutate.
	if res := aw.Act(corebridge.AgentActRequest{Rev: rev, Target: "toggle-click", Op: "toggle", GrantedCap: corebridge.AgentCapInteract}); res.Err == nil || res.Err.Code != corebridge.AgentErrDenied {
		t.Fatalf("toggle-click under Interact = %+v, want denied", res)
	}
	if res := aw.Act(corebridge.AgentActRequest{Rev: rev, Target: "toggle-click", Op: "toggle", GrantedCap: corebridge.AgentCapMutate}); res.Err != nil {
		t.Fatalf("toggle-click under Mutate failed: %+v", res)
	}

	// OnActivate-backed expand fallback requires Mutate.
	if res := aw.Act(corebridge.AgentActRequest{Rev: rev, Target: "exp-onactivate", Op: "expand", GrantedCap: corebridge.AgentCapInteract}); res.Err == nil || res.Err.Code != corebridge.AgentErrDenied {
		t.Fatalf("exp-onactivate under Interact = %+v, want denied", res)
	}
	if res := aw.Act(corebridge.AgentActRequest{Rev: rev, Target: "exp-onactivate", Op: "expand", GrantedCap: corebridge.AgentCapMutate}); res.Err != nil {
		t.Fatalf("exp-onactivate under Mutate failed: %+v", res)
	}

	// Non-activatable node returns AgentErrBadRequest (never spurious AgentErrDenied).
	if res := aw.Act(corebridge.AgentActRequest{Rev: rev, Target: "plain-nonact", Op: "activate", GrantedCap: corebridge.AgentCapInteract}); res.Err == nil || res.Err.Code != corebridge.AgentErrBadRequest {
		t.Fatalf("plain-nonact under Interact = %+v, want bad_request", res)
	}
	if res := aw.Act(corebridge.AgentActRequest{Rev: rev, Target: "plain-nonact", Op: "activate", GrantedCap: corebridge.AgentCapMutate}); res.Err == nil || res.Err.Code != corebridge.AgentErrBadRequest {
		t.Fatalf("plain-nonact under Mutate = %+v, want bad_request", res)
	}

	// *Action callCap = Mutate: denied under Interact, allowed under Mutate.
	if res := aw.Act(corebridge.AgentActRequest{Rev: rev, Target: "act-btn", Op: "activate", GrantedCap: corebridge.AgentCapInteract}); res.Err == nil || res.Err.Code != corebridge.AgentErrDenied {
		t.Fatalf("act-btn under Interact = %+v, want denied", res)
	}
	if res := aw.Act(corebridge.AgentActRequest{Rev: rev, Target: "act-btn", Op: "activate", GrantedCap: corebridge.AgentCapMutate}); res.Err != nil {
		t.Fatalf("act-btn under Mutate failed: %+v", res)
	}

	// ActionOf[T].With(v) (argCall) callCap = Sensitive: denied under Mutate, allowed under Sensitive.
	if res := aw.Act(corebridge.AgentActRequest{Rev: rev, Target: "argcall-btn", Op: "activate", GrantedCap: corebridge.AgentCapMutate}); res.Err == nil || res.Err.Code != corebridge.AgentErrDenied {
		t.Fatalf("argcall-btn under Mutate = %+v, want denied", res)
	}
	if res := aw.Act(corebridge.AgentActRequest{Rev: rev, Target: "argcall-btn", Op: "activate", GrantedCap: corebridge.AgentCapSensitive}); res.Err != nil {
		t.Fatalf("argcall-btn under Sensitive failed: %+v", res)
	}

	// OpExpand without OnExpand inherits nodeActivateCap (Mutate); with OnExpand requires only Interact.
	if res := aw.Act(corebridge.AgentActRequest{Rev: rev, Target: "exp-fallback", Op: "expand", GrantedCap: corebridge.AgentCapInteract}); res.Err == nil || res.Err.Code != corebridge.AgentErrDenied {
		t.Fatalf("exp-fallback under Interact = %+v, want denied", res)
	}
	if res := aw.Act(corebridge.AgentActRequest{Rev: rev, Target: "exp-fallback", Op: "expand", GrantedCap: corebridge.AgentCapMutate}); res.Err != nil {
		t.Fatalf("exp-fallback under Mutate failed: %+v", res)
	}
	if res := aw.Act(corebridge.AgentActRequest{Rev: rev, Target: "exp-explicit", Op: "expand", GrantedCap: corebridge.AgentCapInteract}); res.Err != nil {
		t.Fatalf("exp-explicit under Interact failed: %+v", res)
	}

	// Modal overlay scope checks for Invoke.
	showModal.Set(true)
	hc.Frame()
	if res := aw.Invoke(corebridge.AgentInvokeRequest{Action: "modal.outside", GrantedCap: corebridge.AgentCapInteract}); res.Err == nil || res.Err.Code != corebridge.AgentErrDisabled {
		t.Fatalf("outer action during modal = %+v, want disabled", res)
	}
	if res := aw.Invoke(corebridge.AgentInvokeRequest{Action: "modal.outside", Target: "outer-node", GrantedCap: corebridge.AgentCapInteract}); res.Err == nil || res.Err.Code != corebridge.AgentErrDisabled {
		t.Fatalf("explicit outer target during modal = %+v, want disabled", res)
	}
	if res := aw.Invoke(corebridge.AgentInvokeRequest{Action: "modal.unhandled", GrantedCap: corebridge.AgentCapInteract}); res.Err == nil || res.Err.Code != corebridge.AgentErrNotFound {
		t.Fatalf("modal-bound unhandled action = %+v, want not_found", res)
	}
	if res := aw.Invoke(corebridge.AgentInvokeRequest{Action: "modal.inside", GrantedCap: corebridge.AgentCapInteract}); res.Err != nil {
		t.Fatalf("modal.inside invoke failed: %+v", res)
	}
	wantRuns := []string{
		"pure-interact", "click-only", "sem-activate",
		"hybrid-int-click", "hybrid-int-act",
		"hybrid-sens-click", "hybrid-sens-act",
		"toggle-click", "exp-onactivate",
		"mutate", "typed7", "exp-fallback", "exp-explicit", "modal",
	}
	if !slices.Equal(runs, wantRuns) {
		t.Fatalf("runs = %v, want %v", runs, wantRuns)
	}
}

func TestAgentActUnifiedSemanticGateAndContextMenu(t *testing.T) {
	app := newInitializedApp()
	defer app.closeApp()
	app.SetAgentCapability(Mutate)

	showConsumeOv := NewState(true)
	btnClicks := 0
	dismissCount := 0
	fieldState := NewTextFieldState("abc")
	var winRef *Window

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		App: app,
		Root: Func(func(cx *Cx) Element {
			items := []Element{
				WithSemantics(NewSemantics().Role(RoleButton).OnActivate(func(*Cx) {
					btnClicks++
				}).Build(), Div().ID("under-btn")),
				EditableText(EditableTextSpec{
					State: fieldState,
					InputFilter: func(ch TextEditChange) (string, TextSelection, bool) {
						if ch.NewText == "bad" {
							return "", TextSelection{}, false
						}
						return ch.NewText, ch.NewSelection, true
					},
				}).ID("filtered-edit"),
				Div().ID("ctx-unconsumed").OnContextMenu(func(*Cx, ContextMenuEvent) bool {
					return false
				}),
				Div().ID("ctx-revoked").OnContextMenu(func(*Cx, ContextMenuEvent) bool {
					if winRef != nil {
						winRef.hide()
					}
					return false
				}),
			}
			if showConsumeOv.Get(cx) {
				items = append(items, Overlay(OverlaySpec{
					Content:               func(*Cx) Element { return Div().ID("ov-content") },
					DismissOnOutsideClick: true,
					ConsumeOutsideClick:   true,
					OnDismiss: func(*Cx) {
						dismissCount++
						showConsumeOv.Set(false)
					},
				}))
			}
			return Column(items...)
		}),
	})
	defer hc.Close()
	winRef = hc.win
	aw := hc.win.agentWindow()

	// 1. ConsumeOutsideClick overlay dismisses overlay and returns AgentErrDisabled (semActionBlockedByOverlay).
	resOv := aw.Act(corebridge.AgentActRequest{
		Rev: aw.WaitState().SemRev, Target: "under-btn", Op: "activate", GrantedCap: corebridge.AgentCapMutate,
	})
	if resOv.Err == nil || resOv.Err.Code != corebridge.AgentErrDisabled || dismissCount != 1 || btnClicks != 0 {
		t.Fatalf("consumeOutsideClick gate = %+v dismiss=%d clicks=%d", resOv, dismissCount, btnClicks)
	}
	hc.Frame()

	// 2. InputFilter reject -> AgentErrFailed with Executed=true; invalid UTF-8 -> AgentErrBadRequest.
	resFilter := aw.Act(corebridge.AgentActRequest{
		Rev: aw.WaitState().SemRev, Target: "filtered-edit", Op: "set_value",
		ValueString: "bad", ValueIsString: true, GrantedCap: corebridge.AgentCapMutate,
	})
	if resFilter.Err == nil || resFilter.Err.Code != corebridge.AgentErrFailed || !resFilter.Executed {
		t.Fatalf("filter reject = %+v, want failed+Executed", resFilter)
	}
	resInvalidUTF8 := aw.Act(corebridge.AgentActRequest{
		Rev: aw.WaitState().SemRev, Target: "filtered-edit", Op: "set_value",
		ValueString: string([]byte{0xff, 0xfe}), ValueIsString: true, GrantedCap: corebridge.AgentCapMutate,
	})
	if resInvalidUTF8.Err == nil || resInvalidUTF8.Err.Code != corebridge.AgentErrBadRequest || resInvalidUTF8.Executed {
		t.Fatalf("invalid utf8 set_value = %+v, want bad_request+!Executed", resInvalidUTF8)
	}

	// 3. ContextMenu unconsumed -> semActionNotConsumed -> AgentErrFailed (Executed=true).
	resUnconsumed := aw.Act(corebridge.AgentActRequest{
		Rev: aw.WaitState().SemRev, Target: "ctx-unconsumed", Op: "context_menu", GrantedCap: corebridge.AgentCapInteract,
	})
	if resUnconsumed.Err == nil || resUnconsumed.Err.Code != corebridge.AgentErrFailed || !resUnconsumed.Executed {
		t.Fatalf("unconsumed context_menu = %+v, want failed+Executed", resUnconsumed)
	}

	// 4. ContextMenu revoked (hides window mid-dispatch) -> semActionRevoked -> AgentErrFailed (Executed=true).
	resRevoked := aw.Act(corebridge.AgentActRequest{
		Rev: aw.WaitState().SemRev, Target: "ctx-revoked", Op: "context_menu", GrantedCap: corebridge.AgentCapInteract,
	})
	if resRevoked.Err == nil || resRevoked.Err.Code != corebridge.AgentErrFailed || !resRevoked.Executed {
		t.Fatalf("revoked context_menu = %+v, want failed+Executed", resRevoked)
	}
}

func TestAgentHiddenAndInactiveWindowDispatchAndFlush(t *testing.T) {
	app := newInitializedApp()
	defer app.closeApp()
	app.SetAgentCapability(Mutate)

	counter := NewState(0)
	nestedChecked := false
	var win *Window

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		App: app,
		Root: Func(func(cx *Cx) Element {
			val := counter.Get(cx)
			return WithSemantics(NewSemantics().
				Role(RoleButton).
				Label(string(rune('0'+val))).
				OnActivate(func(*Cx) {
					// Nested 8-field inputDispatchFrame stack regression:
					// overwrite all 8 active fields in an inner enterInputDispatch, then pop and verify restoration.
					router := &win.input
					outerHideGen := router.activeStartHideGen
					outerCommitGen := router.activeStartCommitGen
					router.enterInputDispatch(42, PointerTouch, PointerDown, PointerButtonSecondary)
					router.activeAborted = true
					router.activeStartCommitGen = outerCommitGen + 7
					router.activeStartHideGen = outerHideGen + 3
					if router.activeAllowHiddenInactive {
						t.Error("inner enterInputDispatch must set activeAllowHiddenInactive=false")
					}
					router.leaveInputDispatch()
					if !router.activeAllowHiddenInactive || router.activeAborted ||
						router.activeStartHideGen != outerHideGen || router.activeStartCommitGen != outerCommitGen ||
						router.activePointerID != 0 || router.activePointerType != PointerMouse ||
						router.activePhase != 0 || router.activeButton != PointerButtonNone {
						t.Errorf("outer 8-field dispatch frame corrupted after nested pop: %+v", router)
					}
					if router.dismissDispatchAborted() {
						t.Error("outer agent dispatch on hidden/inactive window must not be aborted after inner pop")
					}
					nestedChecked = true
					counter.Set(val + 1)
				}).Build(),
				Div().ID("hidden-btn"),
			)
		}),
	})
	defer hc.Close()
	win = hc.win
	aw := win.agentWindow()

	// Hide window: default hiddenMaxCap == Read rejects Interact Act.
	win.hide()
	if res := aw.Act(corebridge.AgentActRequest{
		Rev: aw.WaitState().SemRev, Target: "hidden-btn", Op: "activate",
		GrantedCap: corebridge.AgentCapMutate, HiddenMaxCap: corebridge.AgentCapMutate,
	}); res.Err == nil || res.Err.Code != corebridge.AgentErrDenied {
		t.Fatalf("hidden window default cap = %+v, want denied", res)
	}

	// Raise hidden cap to Mutate and also deactivate window: Act and FlushDiscreteInput both succeed.
	app.SetAgentHiddenWindowCapability(Mutate)
	win.setActive(false)
	res := aw.Act(corebridge.AgentActRequest{
		Rev: aw.WaitState().SemRev, Target: "hidden-btn", Op: "activate",
		GrantedCap: corebridge.AgentCapMutate, HiddenMaxCap: corebridge.AgentCapMutate,
	})
	if res.Err != nil || !nestedChecked || res.NextGen == 0 {
		t.Fatalf("hidden+inactive Act = %+v nestedChecked=%v", res, nestedChecked)
	}
	// FlushDiscreteInput commits the dirty frame on hidden+inactive window.
	aw.FlushDiscreteInput()
	snap, aerr := aw.Observe(true, corebridge.AgentCapMutate)
	if aerr != nil || findAgentSnap(snap.Tree, "hidden-btn").Label != "1" {
		t.Fatalf("post-flush hidden+inactive observe = %+v err=%v", snap, aerr)
	}

	// P2-1: inner retireAll must mark outer frames on dispatchFrameStack aborted.
	router := &win.input
	router.enterAgentDispatch()
	if router.dismissDispatchAborted() {
		t.Fatal("outer agent dispatch frame must not start aborted")
	}
	router.enterInputDispatch(99, PointerMouse, PointerDown, PointerButtonPrimary)
	router.retireAll(deliverySilent)
	router.leaveInputDispatch()
	if !router.dismissDispatchAborted() {
		t.Fatal("outer frame dismissDispatchAborted() = false after inner retireAll, want true")
	}
	router.leaveInputDispatch()

	// P2-3: inner triggerPendingOverflow must also mark outer frames on dispatchFrameStack aborted.
	router.enterAgentDispatch()
	if router.dismissDispatchAborted() {
		t.Fatal("outer agent dispatch frame must not start aborted before overflow")
	}
	router.enterInputDispatch(100, PointerMouse, PointerDown, PointerButtonPrimary)
	router.triggerPendingOverflow()
	router.leaveInputDispatch()
	if !router.dismissDispatchAborted() {
		t.Fatal("outer frame dismissDispatchAborted() = false after inner triggerPendingOverflow, want true")
	}
	router.leaveInputDispatch()
	router.queue.overflow = false

	// P2-2: Observe rejects appClosing with AgentErrNotFound.
	app.postMu.Lock()
	app.lifeState = appClosing
	app.postMu.Unlock()
	if _, cerr := aw.Observe(true, corebridge.AgentCapRead); cerr == nil || cerr.Code != corebridge.AgentErrNotFound {
		t.Fatalf("appClosing Observe err = %+v, want not_found", cerr)
	}
	app.postMu.Lock()
	app.lifeState = appAlive
	app.postMu.Unlock()
}

func TestAgentDiscreteFlushStaleAndDynamicMount(t *testing.T) {
	app := newInitializedApp()
	defer app.closeApp()
	app.SetAgentCapability(Mutate)

	labelState := NewState("v1")
	mountDyn := NewState(false)
	mountChain := NewState(false)
	mountDyn2 := NewState(false)
	downgradeOnMount := NewState(false)
	dynAct := NewAction("dyn.run", Interact)
	dyn2Act := NewAction("dyn2.run", Interact)
	dynRuns := 0
	dyn2Runs := 0
	pointerMutates := false

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		App: app,
		Root: Func(func(cx *Cx) Element {
			children := []Element{
				WithSemantics(NewSemantics().
					Role(RoleButton).
					Label(labelState.Get(cx)).
					OnActivate(func(*Cx) {}).Build(),
					Div().ID("base-btn").Style(NewStyle().Width(80).Height(32).Build()).OnPointer(func(*Cx, PointerEvent) bool {
						if pointerMutates {
							pointerMutates = false
							mountChain.Set(true)
						}
						return false
					}),
				),
			}
			if mountDyn.Get(cx) {
				children = append(children, Div().ID("dyn-node").
					On(dynAct.Handle(func(*Cx) error { dynRuns++; return nil })))
			}
			if mountChain.Get(cx) {
				children = append(children, Mount(func(*InitContext) *mountHookComp {
					return &mountHookComp{onMount: func(*Cx) {
						mountDyn2.Set(true)
					}}
				}))
			}
			if mountDyn2.Get(cx) {
				children = append(children, Div().ID("dyn2-node").
					On(dyn2Act.Handle(func(*Cx) error { dyn2Runs++; return nil })))
			}
			if downgradeOnMount.Get(cx) {
				children = append(children, Mount(func(*InitContext) *mountHookComp {
					return &mountHookComp{onMount: func(*Cx) {
						app.SetAgentCapability(Read)
					}}
				}))
			}
			return Column(children...)
		}),
	})
	defer hc.Close()
	aw := hc.win.agentWindow()

	// 1. Dirty state advances sem.rev during FlushDiscreteInput -> post-flush recheck returns AgentErrStale.
	rev1 := aw.WaitState().SemRev
	labelState.Set("v2")
	hc.win.input.enqueuePendingInput(pendingInput{
		kind:    inputKindPointer,
		pointer: PointerEvent{Phase: PointerMove, Type: PointerMouse, Primary: true},
	})
	resStale := aw.Act(corebridge.AgentActRequest{
		Rev: rev1, Target: "base-btn", Op: "activate", GrantedCap: corebridge.AgentCapMutate,
	})
	if resStale.Err == nil || resStale.Err.Code != corebridge.AgentErrStale {
		t.Fatalf("flush-advanced rev = %+v, want stale", resStale)
	}

	// 2. Pending state dynamically mounts dyn-node and dyn.run during Invoke's FlushDiscreteInput.
	mountDyn.Set(true)
	resDyn := aw.Invoke(corebridge.AgentInvokeRequest{
		Action: "dyn.run", Target: "dyn-node", GrantedCap: corebridge.AgentCapInteract,
	})
	if resDyn.Err != nil || dynRuns != 1 {
		t.Fatalf("dynamic mount Invoke = %+v dynRuns=%d", resDyn, dynRuns)
	}

	// 2b. P1-2 fixed-point convergence: queued postEvent + discrete input updates label
	//     and chains OnMount -> state mutation -> dynamic mount in one flush.
	oldRev := aw.WaitState().SemRev
	hc.win.pipeline.enqueuePostEvent(func() {
		labelState.Set("v3-post")
	})
	pointerMutates = true
	hc.win.input.enqueuePendingInput(pendingInput{
		kind:    inputKindPointer,
		pointer: PointerEvent{Phase: PointerMove, Type: PointerMouse, Primary: true, Position: Point{X: 10, Y: 10}},
	})
	resPostStale := aw.Act(corebridge.AgentActRequest{
		Rev: oldRev, Target: "base-btn", Op: "activate", GrantedCap: corebridge.AgentCapMutate,
	})
	if resPostStale.Err == nil || resPostStale.Err.Code != corebridge.AgentErrStale {
		t.Fatalf("postEvent+input fixed-point Act(oldRev) = %+v, want stale", resPostStale)
	}
	snapPost, obsErr := aw.Observe(true, corebridge.AgentCapMutate)
	if obsErr != nil || findAgentSnap(snapPost.Tree, "base-btn").Label != "v3-post" {
		t.Fatalf("postEvent fixed-point Observe = %+v err=%v, want label v3-post", snapPost, obsErr)
	}
	resDyn2 := aw.Invoke(corebridge.AgentInvokeRequest{
		Action: "dyn2.run", Target: "dyn2-node", GrantedCap: corebridge.AgentCapInteract,
	})
	if resDyn2.Err != nil || dyn2Runs != 1 {
		t.Fatalf("chained OnMount Invoke = %+v dyn2Runs=%d, want ok/1", resDyn2, dyn2Runs)
	}

	// 3. Flush midway capability downgrade via OnMount -> post-flush recheck returns AgentErrDenied.
	revBefore := aw.WaitState().SemRev
	downgradeOnMount.Set(true)
	resDown := aw.Act(corebridge.AgentActRequest{
		Rev: revBefore, Target: "base-btn", Op: "activate", GrantedCap: corebridge.AgentCapMutate,
	})
	if resDown.Err == nil || resDown.Err.Code != corebridge.AgentErrDenied {
		t.Fatalf("mid-flush downgrade = %+v, want denied", resDown)
	}

	// 4. Exercise all 4 early-break guards in flushDiscreteInputForAgent (D3612).
	// (a) drainPendingInsets marks appClosing synchronously via SafeAreaInsets Selector.
	insetApp := newInitializedApp()
	insetSub := NewState(false)
	var insetHC *headlessCore
	insetSel := NewSelector(func(rc ReadContext) float32 {
		top := insetHC.win.SafeAreaInsetsSource().Get(rc).Top
		if top > 0 {
			insetApp.postMu.Lock()
			insetApp.lifeState = appClosing
			insetApp.postMu.Unlock()
		}
		return top
	})
	insetHC = newHeadlessCore(corebridge.HeadlessConfig{
		App: insetApp,
		Root: Func(func(cx *Cx) Element {
			if insetSub.Get(cx) {
				_ = insetSel.Is(cx, 9)
			}
			return Div()
		}),
	})
	insetSub.Set(true)
	insetHC.Frame()
	insetHC.win.pendingInsets = &WindowInsets{SafeArea: EdgeInsets{Top: 9}}
	insetHC.win.agentWindow().FlushDiscreteInput()
	if insetApp.canAcceptWindow() {
		t.Fatal("expected drainPendingInsets effect to mark insetApp closing")
	}
	insetApp.postMu.Lock()
	insetApp.lifeState = appAlive
	insetApp.postMu.Unlock()
	insetHC.Close()
	insetApp.closeApp()

	// (b) drainAppWork closes window.
	workApp := newInitializedApp()
	workHC := newHeadlessCore(corebridge.HeadlessConfig{App: workApp, Root: Div()})
	workApp.postExternal(func() { workHC.Close() })
	workHC.win.agentWindow().FlushDiscreteInput()
	if !workHC.win.closed {
		t.Fatal("expected drainAppWork to close workHC")
	}
	workApp.closeApp()

	// (c) drainAgentInputsAndWork closes window.
	inpApp := newInitializedApp()
	var inpHC *headlessCore
	inpHC = newHeadlessCore(corebridge.HeadlessConfig{
		App: inpApp,
		Root: Div().Style(NewStyle().Width(80).Height(40).Build()).OnPointer(func(*Cx, PointerEvent) bool {
			inpHC.Close()
			return true
		}),
	})
	inpHC.win.input.enqueuePendingInput(pendingInput{
		kind:    inputKindPointer,
		pointer: PointerEvent{Phase: PointerMove, Type: PointerMouse, Primary: true, Position: Point{X: 10, Y: 10}},
	})
	inpHC.win.agentWindow().FlushDiscreteInput()
	if !inpHC.win.closed {
		t.Fatal("expected drainAgentInputsAndWork to close inpHC")
	}
	inpApp.closeApp()

	// (d) runBatchedFrameWork postEvent marks appClosing.
	frameApp := newInitializedApp()
	frameHC := newHeadlessCore(corebridge.HeadlessConfig{App: frameApp, Root: Div()})
	frameHC.win.pipeline.enqueuePostEvent(func() {
		frameApp.postMu.Lock()
		frameApp.lifeState = appClosing
		frameApp.postMu.Unlock()
	})
	frameHC.win.agentWindow().FlushDiscreteInput()
	if frameApp.canAcceptWindow() {
		t.Fatal("expected runBatchedFrameWork postEvent to mark frameApp closing")
	}
	frameApp.postMu.Lock()
	frameApp.lifeState = appAlive
	frameApp.postMu.Unlock()
	frameHC.Close()
	frameApp.closeApp()
}

func TestAgentInvokeTypedArgModalAndWindowless(t *testing.T) {
	type payload struct {
		Count int `json:"count"`
	}
	typedAct := NewActionOf[payload]("app.typed", Interact)
	plainAct := NewAction("app.plain", Interact)
	badInputAct := NewAction("app.badinput", Interact)
	failAct := NewAction("app.fail", Interact)
	missingHandlerAct := NewAction("app.nohandler", Interact)
	reenterAct := NewAction("app.reenter", Interact)
	panicBatchAct := NewAction("app.panic_batch", Interact)

	// 1. Windowless AgentInvokeApp (no open window).
	app := newInitializedApp()
	app.SetAgentCapability(Mutate)
	gotCount := 0
	plainRuns := 0
	reenterChecked := false
	var openedHC *headlessCore
	var rt corebridge.AgentRuntime
	app.On(typedAct.Handle(func(_ *Cx, p payload) error {
		gotCount = p.Count
		return nil
	}))
	app.On(plainAct.Handle(func(*Cx) error {
		plainRuns++
		return nil
	}))
	app.On(badInputAct.Handle(func(*Cx) error {
		return ErrInvalidInput
	}))
	app.On(failAct.Handle(func(*Cx) error {
		return errors.New("boom")
	}))
	app.On(reenterAct.Handle(func(*Cx) error {
		if res := rt.AgentInvokeApp("app.plain", nil, json.Unmarshal); res.Err == nil || res.Err.Code != corebridge.AgentErrFailed {
			t.Errorf("reentrant AgentInvokeApp = %+v, want failed", res)
		}
		openedHC = newHeadlessCore(corebridge.HeadlessConfig{
			App:  app,
			Root: Div().ID("opened-in-invoke"),
		})
		if !openedHC.win.agentWindow().WaitState().BusyForAgent {
			t.Error("window opened inside AgentInvokeApp must report BusyForAgent=true")
		}
		reenterChecked = true
		return nil
	}))
	app.On(panicBatchAct.Handle(func(*Cx) error {
		app.Batch(func() {})
		panic("app invoke batch panic")
	}))
	app.RegisterActions(missingHandlerAct)

	rt = app.newBridgeHandle().(corebridge.AgentRuntime)
	if res := (*appBridgeHandle)(nil).AgentInvokeApp("app.plain", nil, json.Unmarshal); res.Err == nil || res.Err.Code != corebridge.AgentErrFailed {
		t.Fatalf("nil AgentInvokeApp = %+v", res)
	}
	if res := rt.AgentInvokeApp("unknown.act", nil, json.Unmarshal); res.Err == nil || res.Err.Code != corebridge.AgentErrNotFound {
		t.Fatalf("unknown AgentInvokeApp = %+v", res)
	}
	if res := rt.AgentInvokeApp("app.nohandler", nil, json.Unmarshal); res.Err == nil || res.Err.Code != corebridge.AgentErrNotFound {
		t.Fatalf("nohandler AgentInvokeApp = %+v", res)
	}
	if res := rt.AgentInvokeApp("app.typed", []byte(`{"count":"nope"}`), json.Unmarshal); res.Err == nil || res.Err.Code != corebridge.AgentErrBadRequest || res.Executed {
		t.Fatalf("bad typed arg = %+v", res)
	}
	if res := rt.AgentInvokeApp("app.plain", []byte(`{"unexpected":1}`), json.Unmarshal); res.Err == nil || res.Err.Code != corebridge.AgentErrBadRequest || res.Executed {
		t.Fatalf("unexpected arg on plain action = %+v", res)
	}
	if res := rt.AgentInvokeApp("app.typed", []byte(`{"count":42}`), json.Unmarshal); res.Err != nil || !res.Executed || gotCount != 42 {
		t.Fatalf("typed AgentInvokeApp = %+v count=%d", res, gotCount)
	}
	if res := rt.AgentInvokeApp("app.plain", nil, json.Unmarshal); res.Err != nil || plainRuns != 1 {
		t.Fatalf("plain AgentInvokeApp = %+v runs=%d", res, plainRuns)
	}
	if res := rt.AgentInvokeApp("app.badinput", nil, json.Unmarshal); res.Err == nil || res.Err.Code != corebridge.AgentErrBadRequest || !res.Executed {
		t.Fatalf("ErrInvalidInput handler = %+v", res)
	}
	if res := rt.AgentInvokeApp("app.fail", nil, json.Unmarshal); res.Err == nil || res.Err.Code != corebridge.AgentErrFailed || !res.Executed {
		t.Fatalf("generic error handler = %+v", res)
	}

	// P1-3: capability defense-in-depth, dispatch depth reentrancy, new-window BusyForAgent, and panic-after-Batch unwind.
	app.SetAgentCapability(Read)
	if res := rt.AgentInvokeApp("app.plain", nil, json.Unmarshal); res.Err == nil || res.Err.Code != corebridge.AgentErrDenied {
		t.Fatalf("AgentInvokeApp under Read cap = %+v, want denied", res)
	}
	app.SetAgentCapability(Mutate)

	if res := rt.AgentInvokeApp("app.reenter", nil, json.Unmarshal); res.Err != nil || !reenterChecked || openedHC == nil {
		t.Fatalf("reenter AgentInvokeApp = %+v checked=%v", res, reenterChecked)
	}
	if openedHC.win.agentWindow().WaitState().BusyForAgent {
		t.Fatal("window opened inside AgentInvokeApp must clear BusyForAgent after return")
	}
	hook := &probeAgentHook{}
	detachHook, err := app.newBridgeHandle().AttachAgentHook(hook)
	if err != nil {
		t.Fatalf("AttachAgentHook failed: %v", err)
	}
	hook.resolved = 0
	panicked := false
	func() {
		defer func() {
			if recover() != nil {
				panicked = true
			}
		}()
		rt.AgentInvokeApp("app.panic_batch", nil, json.Unmarshal)
	}()
	if !panicked || app.inputDispatchDepth != 0 {
		t.Fatalf("AgentInvokeApp panic state: panicked=%v inputDispatchDepth=%d", panicked, app.inputDispatchDepth)
	}
	if hook.resolved != 0 {
		t.Fatalf("AgentInvokeApp app.Batch + panic must not resolve waiters: hook.resolved=%d", hook.resolved)
	}
	detachHook()
	openedHC.Close()

	// 2. Window-scoped Invoke: typed arg, unfocused bubble to app handler, missing target, handler errors.
	var reportedWinErrs []error
	var disableSelfID NodeID
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		App: app,
		Root: Column(
			Div().ID("root-box"),
			Div().ID("act-badinput").Action(badInputAct),
			Div().ID("act-fail").Action(failAct),
			Div().ID("act-disable-self").OnClick(func(*Cx) {
				if disableSelfID.Valid() {
					if node := app.windows[len(app.windows)-1].pipeline.tree.arena.resolve(disableSelfID); node != nil {
						node.flags |= flagDisabled
					}
				}
			}).Action(failAct),
			WithSemantics(NewSemantics().Role(RoleCheckbox).Checked(TriStateFalse).Build(),
				Div().ID("toggle-fail").Action(failAct),
			),
			WithSemantics(NewSemantics().Role(RoleButton).Expanded(false).Build(),
				Div().ID("expand-fail").Action(failAct),
			),
		),
	})
	app.OnError(func(err error) { reportedWinErrs = append(reportedWinErrs, err) })
	defer app.OnError(nil)
	aw := hc.win.agentWindow()
	if res := aw.Invoke(corebridge.AgentInvokeRequest{
		Action: "app.typed", Arg: []byte(`{"count":99}`), DecodeArg: json.Unmarshal, GrantedCap: corebridge.AgentCapInteract,
	}); res.Err != nil || gotCount != 99 {
		t.Fatalf("window Invoke typed = %+v count=%d", res, gotCount)
	}
	if res := aw.Invoke(corebridge.AgentInvokeRequest{
		Action: "app.plain", Target: "missing-el", GrantedCap: corebridge.AgentCapInteract,
	}); res.Err == nil || res.Err.Code != corebridge.AgentErrNotFound {
		t.Fatalf("missing target Invoke = %+v", res)
	}
	if res := aw.Invoke(corebridge.AgentInvokeRequest{
		Action: "app.badinput", GrantedCap: corebridge.AgentCapInteract,
	}); res.Err == nil || res.Err.Code != corebridge.AgentErrBadRequest || !res.Executed {
		t.Fatalf("window Invoke ErrInvalidInput = %+v", res)
	}
	if res := aw.Invoke(corebridge.AgentInvokeRequest{
		Action: "app.fail", GrantedCap: corebridge.AgentCapInteract,
	}); res.Err == nil || res.Err.Code != corebridge.AgentErrFailed || !res.Executed {
		t.Fatalf("window Invoke generic err = %+v", res)
	}
	if res := aw.Invoke(corebridge.AgentInvokeRequest{
		Action: "app.typed", Arg: []byte(`{}`), DecodeArg: nil, GrantedCap: corebridge.AgentCapInteract,
	}); res.Err == nil || res.Err.Code != corebridge.AgentErrBadRequest {
		t.Fatalf("window Invoke nil DecodeArg = %+v", res)
	}
	if res := aw.Invoke(corebridge.AgentInvokeRequest{
		Action: "app.typed", Arg: []byte(`{"count":1}`), DecodeArg: json.Unmarshal, GrantedCap: corebridge.AgentCapRead,
	}); res.Err == nil || res.Err.Code != corebridge.AgentErrDenied {
		t.Fatalf("window Invoke denied = %+v", res)
	}

	// P2-2: Act activate / toggle / fallback expand propagate bound-action handler errors verbatim with Executed=true.
	actRev := aw.WaitState().SemRev
	if res := aw.Act(corebridge.AgentActRequest{
		Rev: actRev, Target: "act-badinput", Op: "activate", GrantedCap: corebridge.AgentCapInteract,
	}); res.Err == nil || res.Err.Code != corebridge.AgentErrBadRequest || res.Err.Message != ErrInvalidInput.Error() || !res.Executed {
		t.Fatalf("Act activate ErrInvalidInput = %+v, want bad_request+Executed+verbatim", res)
	}
	if res := aw.Act(corebridge.AgentActRequest{
		Rev: actRev, Target: "act-fail", Op: "activate", GrantedCap: corebridge.AgentCapInteract,
	}); res.Err == nil || res.Err.Code != corebridge.AgentErrFailed || res.Err.Message != "boom" || !res.Executed {
		t.Fatalf("Act activate generic err = %+v, want failed(boom)+Executed", res)
	}
	if res := aw.Act(corebridge.AgentActRequest{
		Rev: actRev, Target: "toggle-fail", Op: "toggle", GrantedCap: corebridge.AgentCapInteract,
	}); res.Err == nil || res.Err.Code != corebridge.AgentErrFailed || res.Err.Message != "boom" || !res.Executed {
		t.Fatalf("Act toggle generic err = %+v, want failed(boom)+Executed", res)
	}
	if res := aw.Act(corebridge.AgentActRequest{
		Rev: actRev, Target: "expand-fail", Op: "expand", GrantedCap: corebridge.AgentCapInteract,
	}); res.Err == nil || res.Err.Code != corebridge.AgentErrFailed || res.Err.Message != "boom" || !res.Executed {
		t.Fatalf("Act expand fallback generic err = %+v, want failed(boom)+Executed", res)
	}
	if len(reportedWinErrs) != 0 {
		t.Fatalf("Agent Act must propagate action errors directly without reportWindowError, got %v", reportedWinErrs)
	}
	// Physical/AccessKit dispatchSemanticAction reports handler error via reportWindowError and returns false.
	failSN, ok := hc.win.pipeline.tree.sem.tree.Find("act-fail")
	if !ok {
		t.Fatal("missing act-fail semantic node")
	}
	var physOK bool
	hc.win.withAgentDispatchScope(func(epoch uint64) {
		physOK = hc.win.dispatchSemanticAction(failSN.NodeID(), semActActivate, "", epoch)
	})
	if physOK || len(reportedWinErrs) != 1 || reportedWinErrs[0].Error() != "boom" {
		t.Fatalf("physical dispatchSemanticAction err path: ok=%v errs=%v", physOK, reportedWinErrs)
	}
	// Physical activateNode still reports handler error via reportWindowError.
	hc.win.withAgentDispatchScope(func(uint64) {
		t := hc.win.pipeline.tree
		hc.win.input.activateNode(t, t.arena.resolve(failSN.NodeID()))
	})
	if len(reportedWinErrs) != 2 || reportedWinErrs[1].Error() != "boom" {
		t.Fatalf("physical activateNode err path: errs=%v", reportedWinErrs)
	}
	// Hybrid OnClick disqualifying target before bound Action returns nil without running Action.
	disSN, ok := hc.win.pipeline.tree.sem.tree.Find("act-disable-self")
	if !ok {
		t.Fatal("missing act-disable-self semantic node")
	}
	disableSelfID = disSN.NodeID()
	if res := aw.Act(corebridge.AgentActRequest{
		Rev: actRev, Target: "act-disable-self", Op: "activate", GrantedCap: corebridge.AgentCapMutate,
	}); res.Err != nil || !res.Executed {
		t.Fatalf("Act disable-self hybrid = %+v, want Executed without action err", res)
	}
	if len(reportedWinErrs) != 2 {
		t.Fatalf("disable-self must not run failAct or reportWindowError, got %v", reportedWinErrs)
	}

	hc.Close()
	app.closeApp()
	if res := rt.AgentInvokeApp("app.plain", nil, json.Unmarshal); res.Err == nil || res.Err.Code != corebridge.AgentErrFailed {
		t.Fatalf("closed app AgentInvokeApp = %+v", res)
	}
}

type probeAgentHook struct {
	added    int
	removed  int
	resolved int
	lastWin  any
}

func (h *probeAgentHook) OnWindowAdded(w any) {
	h.added++
	h.lastWin = w
}

func (h *probeAgentHook) OnWindowRemoved(w any) {
	h.removed++
	h.lastWin = w
}

func (h *probeAgentHook) OnResolveWaiters(w any) {
	h.resolved++
	h.lastWin = w
}

func (h *probeAgentHook) OnAppClosing() {}

func TestAgentNoOpActAndInvokeReturnZeroNextGen(t *testing.T) {
	app := newInitializedApp()
	defer app.closeApp()
	app.SetAgentCapability(Mutate)

	noopAct := NewAction("noop.act", Interact)
	postAct := NewAction("post.act", Interact)
	counter := NewState(0)
	postRuns := 0

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		App:         app,
		ManualClock: true,
		Width:       200,
		Height:      120,
		Root: Func(func(cx *Cx) Element {
			// Continuous animation on manual clock must NOT cause no-op Act/Invoke to report NextGen > 0.
			cx.stillMoving()
			_ = counter.Get(cx)
			return Column(
				WithSemantics(NewSemantics().Role(RoleButton).OnActivate(func(*Cx) {}).Build(), Div().ID("noop-btn")),
				WithSemantics(NewSemantics().Role(RoleButton).OnActivate(func(*Cx) {
					counter.Set(counter.Peek() + 1)
				}).Build(), Div().ID("mutate-btn")),
				WithSemantics(NewSemantics().Role(RoleButton).OnActivate(func(*Cx) {
					panic("agent act panic unwind")
				}).Build(), Div().ID("panic-btn")),
				WithSemantics(NewSemantics().Role(RoleButton).Expanded(true).OnExpand(func(*Cx, bool) {}).Build(), Div().ID("exp-true")),
				WithSemantics(NewSemantics().Role(RoleButton).Expanded(false).OnExpand(func(*Cx, bool) {}).Build(), Div().ID("exp-false")),
				WithSemantics(NewSemantics().Role(RoleListBox).Multiselectable(true).Build(),
					Div().ID("ms-list").Children(
						WithSemantics(NewSemantics().Role(RoleOption).Selected(true).OnSelect(func(*Cx, bool) {}).Build(), Div().ID("sel-true")),
						WithSemantics(NewSemantics().Role(RoleOption).Selected(false).OnSelect(func(*Cx, bool) {}).Build(), Div().ID("sel-false")),
					),
				),
				Div().ID("unscrolled-target"),
				Div().ID("invoke-host").
					On(noopAct.Handle(func(*Cx) error { return nil })).
					On(postAct.Handle(func(*Cx) error {
						app.postExternal(func() { postRuns++ })
						return nil
					})),
				ScrollView(ScrollViewSpec{
					Child: Column(
						Div().Style(NewStyle().Width(100).Height(300).Build()),
						Overlay(OverlaySpec{
							Content: func(*Cx) Element {
								return Div().ID("overlay-inside-scroll").Style(NewStyle().Width(50).Height(20).Build())
							},
						}),
					),
				}).Style(NewStyle().Width(100).Height(40).Build()),
			)
		}),
	})
	defer hc.Close()
	aw := hc.win.agentWindow()
	rev := aw.WaitState().SemRev

	for _, tc := range []struct {
		target string
		op     string
	}{
		{"noop-btn", "activate"},
		{"exp-true", "expand"},
		{"exp-false", "collapse"},
		{"sel-true", "select"},
		{"sel-false", "deselect"},
		{"unscrolled-target", "scroll_to"},
		{"overlay-inside-scroll", "scroll_to"},
	} {
		res := aw.Act(corebridge.AgentActRequest{
			Rev: rev, Target: tc.target, Op: tc.op, GrantedCap: corebridge.AgentCapMutate,
		})
		if res.Err != nil || res.NextGen != 0 || !res.Executed {
			t.Fatalf("no-op Act(%s, %s) = %+v, want NextGen=0 Executed=true", tc.target, tc.op, res)
		}
	}

	// No-op Invoke returns NextGen == 0 even with active manual-clock animation.
	if res := aw.Invoke(corebridge.AgentInvokeRequest{Action: "noop.act", Target: "invoke-host", GrantedCap: corebridge.AgentCapInteract}); res.Err != nil || res.NextGen != 0 || !res.Executed {
		t.Fatalf("no-op Invoke = %+v, want NextGen=0 Executed=true", res)
	}

	// Invoke calling app.Post bumps extPostQueueLen -> returns NextGen == prevGen + 1.
	prevGen := aw.WaitState().Gen
	if res := aw.Invoke(corebridge.AgentInvokeRequest{Action: "post.act", Target: "invoke-host", GrantedCap: corebridge.AgentCapInteract}); res.Err != nil || res.NextGen != prevGen+1 {
		t.Fatalf("post Invoke = %+v, want NextGen=%d", res, prevGen+1)
	}
	hc.PumpAppOnce()
	if postRuns != 1 {
		t.Fatalf("postRuns = %d, want 1", postRuns)
	}

	// State-mutating Act returns NextGen == prevGen + 1.
	prevGen = aw.WaitState().Gen
	if res := aw.Act(corebridge.AgentActRequest{
		Rev: aw.WaitState().SemRev, Target: "mutate-btn", Op: "activate", GrantedCap: corebridge.AgentCapMutate,
	}); res.Err != nil || res.NextGen != prevGen+1 {
		t.Fatalf("mutating Act = %+v, want NextGen=%d", res, prevGen+1)
	}
	hc.Frame()

	// Panic inside withAgentDispatchScope cleans up dispatchDepth and runs wakeOnUnwindSafe.
	panicked := false
	func() {
		defer func() {
			if recover() != nil {
				panicked = true
			}
		}()
		aw.Act(corebridge.AgentActRequest{
			Rev: aw.WaitState().SemRev, Target: "panic-btn", Op: "activate", GrantedCap: corebridge.AgentCapMutate,
		})
	}()
	if !panicked || hc.win.input.dispatchDepth != 0 {
		t.Fatalf("panic unwind state: panicked=%v dispatchDepth=%d", panicked, hc.win.input.dispatchDepth)
	}
}

func TestAgentFrameGenCommitAndFailureNoReplayOK(t *testing.T) {
	app := newInitializedApp()
	defer app.closeApp()
	app.SetAgentCapability(Mutate)

	triggerPanic := NewState(false)
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		App: app,
		Root: Func(func(cx *Cx) Element {
			if triggerPanic.Get(cx) {
				panic("phase1 build failure")
			}
			return WithSemantics(NewSemantics().Role(RoleButton).OnActivate(func(*Cx) {
				triggerPanic.Set(true)
			}).Build(), Div().ID("boom-btn"))
		}),
	})
	aw := hc.win.agentWindow()
	st0 := aw.WaitState()
	if st0.Gen != 1 || st0.PresentedGen != 1 || !st0.HasPresented || st0.SemRev == 0 {
		t.Fatalf("initial WaitState = %+v", st0)
	}

	res := aw.Act(corebridge.AgentActRequest{
		Rev: st0.SemRev, Target: "boom-btn", Op: "activate", GrantedCap: corebridge.AgentCapMutate,
	})
	if res.Err != nil || res.NextGen != 2 || !res.Executed {
		t.Fatalf("Act triggering failing frame = %+v, want NextGen=2", res)
	}

	buildPanicked := false
	func() {
		defer func() {
			if recover() != nil {
				buildPanicked = true
			}
		}()
		hc.Frame()
	}()
	if !buildPanicked {
		t.Fatal("expected Phase 1 Build panic")
	}
	stFailed := aw.WaitState()
	if stFailed.Gen < res.NextGen || stFailed.PresentedGen >= res.NextGen || !stFailed.HasPresented {
		t.Fatalf("failed commit WaitState = %+v, want Gen>=%d PresentedGen<%d HasPresented=true", stFailed, res.NextGen, res.NextGen)
	}

	// P2-4: Post-export / pre-commit unwind in executeFramePipeline and runSyncFrameBody must isolate
	// PresentedGen, SemRev, and Observe to the prior committed snapshot (both mid-frame and post-unwind).
	labelState := NewState("committed-v1")
	hoverHideStyle := NewStyle().Width(80).Height(32).Background(RGB(0x112233)).
		Hover(NewStyle().Hidden(true).Build()).Build()
	postRoot := Func(func(cx *Cx) Element {
		return Column(
			Div().ID("hover-retire").Style(hoverHideStyle),
			WithSemantics(NewSemantics().Role(RoleButton).Label(labelState.Get(cx)).Build(),
				Div().ID("post-label"),
			),
		)
	})
	hcPost := newHeadlessCore(corebridge.HeadlessConfig{
		App:    app,
		Width:  200,
		Height: 120,
		Root:   postRoot,
	})
	defer hcPost.Close()
	awPost := hcPost.win.agentWindow()
	obsCommit, obsErr := awPost.Observe(true, corebridge.AgentCapMutate)
	if obsErr != nil || findAgentSnap(obsCommit.Tree, "post-label").Label != "committed-v1" {
		t.Fatalf("initial post-export observe = (%+v, %v)", obsCommit, obsErr)
	}

	runPostExportUnwind := func(mode string, nextLabel string, runFrame func()) {
		t.Helper()
		prevSt := awPost.WaitState()
		prevObs, perr := awPost.Observe(true, corebridge.AgentCapMutate)
		if perr != nil {
			t.Fatalf("%s pre-Observe err: %v", mode, perr)
		}
		prevLabel := findAgentSnap(prevObs.Tree, "post-label").Label
		hcPost.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 10, Y: 10}})
		labelState.Set(nextLabel)
		midChecked := false
		hcPost.win.setOnNeedsFrame(func() {
			if !hcPost.win.pipeline.producingFrame {
				return
			}
			if hcPost.win.pipeline.tree.sem.rev <= prevSt.SemRev {
				t.Errorf("%s expected live sem.rev > %d after runSemanticsExportPhase, got %d",
					mode, prevSt.SemRev, hcPost.win.pipeline.tree.sem.rev)
			}
			stMid := awPost.WaitState()
			if stMid.PresentedGen != prevSt.PresentedGen || stMid.SemRev != prevSt.SemRev {
				t.Errorf("%s mid-frame WaitState = %+v, want PresentedGen=%d SemRev=%d",
					mode, stMid, prevSt.PresentedGen, prevSt.SemRev)
			}
			obsMid, merr := awPost.Observe(true, corebridge.AgentCapMutate)
			if merr != nil || obsMid.Rev != prevSt.SemRev || obsMid.Frame != prevSt.PresentedGen ||
				findAgentSnap(obsMid.Tree, "post-label").Label != prevLabel {
				t.Errorf("%s mid-frame Observe = (%+v, %v), want Rev=%d Frame=%d Label=%q",
					mode, obsMid, merr, prevSt.SemRev, prevSt.PresentedGen, prevLabel)
			}
			midChecked = true
			panic("post-export pre-commit unwind")
		})
		unwound := false
		func() {
			defer func() {
				if recover() != nil {
					unwound = true
				}
			}()
			runFrame()
		}()
		hcPost.win.setOnNeedsFrame(nil)
		if !unwound || !midChecked {
			t.Fatalf("%s expected post-export unwind: unwound=%v midChecked=%v", mode, unwound, midChecked)
		}
		stAfter := awPost.WaitState()
		if stAfter.Gen != prevSt.Gen+1 || stAfter.PresentedGen != prevSt.PresentedGen || stAfter.SemRev != prevSt.SemRev {
			t.Fatalf("%s post-unwind WaitState = %+v, want Gen=%d PresentedGen=%d SemRev=%d",
				mode, stAfter, prevSt.Gen+1, prevSt.PresentedGen, prevSt.SemRev)
		}
		obsAfter, aerr := awPost.Observe(true, corebridge.AgentCapMutate)
		if aerr != nil || obsAfter.Rev != prevSt.SemRev || obsAfter.Frame != prevSt.PresentedGen ||
			findAgentSnap(obsAfter.Tree, "post-label").Label != prevLabel {
			t.Fatalf("%s post-unwind Observe = (%+v, %v), want Rev=%d Frame=%d Label=%q",
				mode, obsAfter, aerr, prevSt.SemRev, prevSt.PresentedGen, prevLabel)
		}
		if !hcPost.win.pipeline.tree.sem.dirty {
			t.Fatalf("%s expected sem.dirty=true after post-export rollback", mode)
		}
		// Recovery frame re-exports and commits cleanly.
		hcPost.Frame()
		stRec := awPost.WaitState()
		obsRec, rerr := awPost.Observe(true, corebridge.AgentCapMutate)
		if rerr != nil || stRec.PresentedGen != stRec.Gen || stRec.SemRev <= prevSt.SemRev ||
			obsRec.Rev != stRec.SemRev || findAgentSnap(obsRec.Tree, "post-label").Label != nextLabel {
			t.Fatalf("%s recovery frame = (st:%+v obs:%+v err:%v), want label=%q",
				mode, stRec, obsRec, rerr, nextLabel)
		}
	}

	runPostExportUnwind("executeFramePipeline", "uncommitted-lifecycle", func() {
		hcPost.Frame()
	})
	// Exercise the runSyncFrameBody path in core/paint_phase.go.
	runPostExportUnwind("runSyncFrameBody", "uncommitted-sync", func() {
		hcPost.win.pipeline.runSyncFrame(postRoot, 200, 120, 1)
	})
	// Direct white-box runSemanticsExportPhase when idle & presentedGen == frameGen still surfaces updated SemRev.
	stBeforeDirect := awPost.WaitState()
	hcPost.win.pipeline.tree.sem.semHash ^= 1
	hcPost.win.pipeline.tree.sem.dirty = true
	hcPost.win.pipeline.runSemanticsExportPhase(hcPost.win.pipeline.tree.rootNode(), 200, 120, false)
	if got := awPost.WaitState().SemRev; got != stBeforeDirect.SemRev+1 {
		t.Fatalf("direct runSemanticsExportPhase WaitState.SemRev = %d, want %d", got, stBeforeDirect.SemRev+1)
	}

	// Closing window retains historical Gen/PresentedGen/HasPresented/SemRev.
	hc.Close()
	stClosed := aw.WaitState()
	if !stClosed.Closed || stClosed.Gen != stFailed.Gen || stClosed.PresentedGen != stFailed.PresentedGen ||
		!stClosed.HasPresented || stClosed.SemRev != stFailed.SemRev {
		t.Fatalf("closed WaitState = %+v, want historical fields from %+v", stClosed, stFailed)
	}
	// Nil receiver guards.
	var nilWin *Window
	if nilWin.agentWindow() != nil {
		t.Fatal("(*Window)(nil).agentWindow() must return nil")
	}
	var emptyHandle agentWindowHandle
	if info := emptyHandle.Info(); !info.Closed {
		t.Fatalf("empty handle Info = %+v", info)
	}
	if st := emptyHandle.WaitState(); !st.Closed {
		t.Fatalf("empty handle WaitState = %+v", st)
	}
	emptyHandle.FlushDiscreteInput()
}

func TestAgentScreenshotDelegatesM18b1AndMapsErrors(t *testing.T) {
	app := newInitializedApp()
	defer app.closeApp()

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		App:  app,
		Root: Column(Text("Public"), Text("Secret").Private()),
	})
	aw := hc.win.agentWindow()

	// nil callback is a safe no-op.
	aw.Screenshot(true, nil)

	// Unconfigured rasterizer factory -> AgentErrFailed.
	var gotImg *image.RGBA
	var gotErr *corebridge.AgentError
	aw.Screenshot(true, func(img *image.RGBA, err *corebridge.AgentError) {
		gotImg, gotErr = img, err
	})
	if gotImg != nil || gotErr == nil || gotErr.Code != corebridge.AgentErrFailed {
		t.Fatalf("unconfigured factory screenshot = (%v, %+v), want failed", gotImg, gotErr)
	}

	// Configure mock OffscreenRasterizerFactory: success for redact=true and redact=false.
	rast := &mockAgentOffscreenRasterizer{}
	bridge := app.newBridgeHandle().(corebridge.OffscreenScreenshotConfig)
	bridge.SetOffscreenRasterizerFactory(func() corebridge.OffscreenRasterizer {
		return rast
	})

	for _, redact := range []bool{true, false} {
		gotImg, gotErr = nil, nil
		aw.Screenshot(redact, func(img *image.RGBA, err *corebridge.AgentError) {
			gotImg, gotErr = img, err
		})
		if gotErr != nil || gotImg == nil {
			t.Fatalf("Screenshot(redact=%v) = (%v, %+v), want non-nil image", redact, gotImg, gotErr)
		}
	}
	if rast.calls != 2 {
		t.Fatalf("rasterizer calls = %d, want 2", rast.calls)
	}

	// Rasterizer failure -> AgentErrFailed.
	rast.err = errors.New("render boom")
	gotImg, gotErr = nil, nil
	aw.Screenshot(true, func(img *image.RGBA, err *corebridge.AgentError) {
		gotImg, gotErr = img, err
	})
	if gotImg != nil || gotErr == nil || gotErr.Code != corebridge.AgentErrFailed {
		t.Fatalf("rasterizer err screenshot = (%v, %+v), want failed", gotImg, gotErr)
	}
	rast.err = nil

	// Unpresented window -> AgentErrNotFound.
	unpresWin := &Window{id: nextWindowID.Add(1), app: app, pipeline: newFramePipeline(newTreeStore(app), nil)}
	gotImg, gotErr = nil, nil
	unpresWin.agentWindow().Screenshot(true, func(img *image.RGBA, err *corebridge.AgentError) {
		gotImg, gotErr = img, err
	})
	if gotImg != nil || gotErr == nil || gotErr.Code != corebridge.AgentErrNotFound {
		t.Fatalf("unpresented screenshot = (%v, %+v), want not_found", gotImg, gotErr)
	}

	// Closed window -> AgentErrNotFound.
	hc.Close()
	gotImg, gotErr = nil, nil
	aw.Screenshot(true, func(img *image.RGBA, err *corebridge.AgentError) {
		gotImg, gotErr = img, err
	})
	if gotImg != nil || gotErr == nil || gotErr.Code != corebridge.AgentErrNotFound {
		t.Fatalf("closed screenshot = (%v, %+v), want not_found", gotImg, gotErr)
	}
}

func TestAgentSharedAppCrossWindowBusyForAgent(t *testing.T) {
	app := newInitializedApp()
	defer app.closeApp()
	app.SetAgentCapability(Mutate)

	pingAct := NewAction("shared.ping", Interact)
	app.On(pingAct.Handle(func(*Cx) error { return nil }))

	var hc2 *headlessCore
	var hc1 *headlessCore
	var checkedBusy bool
	var phase1Checked bool
	var unmountOrder []string
	phase1Probe := NewState(0)

	hc1 = newHeadlessCore(corebridge.HeadlessConfig{
		App: app,
		Root: Func(func(cx *Cx) Element {
			stage := phase1Probe.Get(cx)
			if stage == 1 && !IsVerifyReadOnly(cx) && hc1 != nil {
				aw := hc1.win.agentWindow()
				curRev := aw.WaitState().SemRev
				if res := aw.Act(corebridge.AgentActRequest{
					Rev: curRev, Target: "missing-target", Op: "activate", GrantedCap: corebridge.AgentCapMutate,
				}); res.Err == nil || res.Err.Code != corebridge.AgentErrFailed || res.Err.Message != "window is busy" {
					t.Errorf("Phase 1 missing target Act = %+v, want failed(window is busy)", res)
				}
				if res := aw.Act(corebridge.AgentActRequest{
					Rev: curRev, Target: "ephemeral-btn", Op: "activate", GrantedCap: corebridge.AgentCapMutate,
				}); res.Err == nil || res.Err.Code != corebridge.AgentErrFailed || res.Err.Message != "window is busy" {
					t.Errorf("Phase 1 unmounted target Act = %+v, want failed(window is busy)", res)
				}
				if res := aw.Act(corebridge.AgentActRequest{
					Rev: curRev + 99, Target: "w1-btn", Op: "activate", GrantedCap: corebridge.AgentCapMutate,
				}); res.Err == nil || res.Err.Code != corebridge.AgentErrFailed || res.Err.Message != "window is busy" {
					t.Errorf("Phase 1 stale rev Act = %+v, want failed(window is busy)", res)
				}
				if res := aw.Act(corebridge.AgentActRequest{
					Rev: curRev + 99, Target: "missing-target", Op: "set_value", GrantedCap: corebridge.AgentCapInteract,
				}); res.Err == nil || res.Err.Code != corebridge.AgentErrDenied {
					t.Errorf("Phase 1 set_value lacking Mutate = %+v, want denied", res)
				}
				phase1Checked = true
			}
			items := []Element{
				WithSemantics(NewSemantics().Role(RoleButton).OnActivate(func(*Cx) {
					aw2 := hc2.win.agentWindow()
					if !aw2.WaitState().BusyForAgent {
						t.Error("w2 must report BusyForAgent=true while w1 is in dispatch")
					}
					if res := aw2.Act(corebridge.AgentActRequest{
						Rev: aw2.WaitState().SemRev, Target: "w2-btn", Op: "activate", GrantedCap: corebridge.AgentCapMutate,
					}); res.Err == nil || res.Err.Code != corebridge.AgentErrFailed {
						t.Errorf("w2 Act while w1 busy = %+v, want failed", res)
					}
					if res := aw2.Invoke(corebridge.AgentInvokeRequest{
						Action: "shared.ping", GrantedCap: corebridge.AgentCapInteract,
					}); res.Err == nil || res.Err.Code != corebridge.AgentErrFailed {
						t.Errorf("w2 Invoke while w1 busy = %+v, want failed", res)
					}
					rt := app.newBridgeHandle().(corebridge.AgentRuntime)
					if res := rt.AgentInvokeApp("shared.ping", nil, json.Unmarshal); res.Err == nil || res.Err.Code != corebridge.AgentErrFailed {
						t.Errorf("AgentInvokeApp while w1 busy = %+v, want failed", res)
					}
					if hc2.CanPumpInline() || hc2.PumpAppOnce() {
						t.Error("CanPumpInline/PumpAppOnce must be false while w1 is busy")
					}
					checkedBusy = true
				}).Build(), Div().ID("w1-btn")),
			}
			if stage == 0 {
				items = append(items, WithSemantics(NewSemantics().Role(RoleButton).OnActivate(func(*Cx) {}).Build(), Div().ID("ephemeral-btn")))
			}
			return Column(items...)
		}),
	})

	hc2 = newHeadlessCore(corebridge.HeadlessConfig{
		App: app,
		Root: Column(
			WithSemantics(NewSemantics().Role(RoleButton).OnActivate(func(*Cx) {}).Build(), Div().ID("w2-btn")),
			Mount(func(*InitContext) *mountHookComp {
				return &mountHookComp{onUnmount: func() {
					unmountOrder = append(unmountOrder, "w2-unmount")
					hc2.AfterCloseFinalize(func() {
						if !hc2.win.closed {
							t.Error("AfterCloseFinalize callback must run after finalizeClose marks win.closed")
						}
						unmountOrder = append(unmountOrder, "w2-after-finalize")
					})
				}}
			}),
		),
	})

	// Trigger w1 dispatch and verify cross-window busy checks.
	aw1 := hc1.win.agentWindow()
	if res := aw1.Act(corebridge.AgentActRequest{
		Rev: aw1.WaitState().SemRev, Target: "w1-btn", Op: "activate", GrantedCap: corebridge.AgentCapMutate,
	}); res.Err != nil || !checkedBusy {
		t.Fatalf("w1 Act = %+v checkedBusy=%v", res, checkedBusy)
	}

	// P1-4: Phase 1 Func build must reject missing/unmounted targets and stale rev with "window is busy",
	// while static set_value capability denial still takes precedence.
	phase1Probe.Set(1)
	hc1.Frame()
	if !phase1Checked {
		t.Fatal("Phase 1 Func build busy check did not run")
	}

	// HeadlessAgentExt UI vs background goroutine checks.
	if !hc1.IsUIThread() || !hc1.AppCanAttach() || !hc1.CanPumpInline() || hc1.ExtWakeCh() == nil {
		t.Fatal("UI-thread HeadlessAgentExt checks failed")
	}
	var nilHC *headlessCore
	if nilHC.IsUIThread() || nilHC.AppCanAttach() || nilHC.CanPumpInline() || nilHC.ExtWakeCh() != nil {
		t.Fatal("nil headlessCore HeadlessAgentExt checks failed")
	}
	bgDone := make(chan bool, 1)
	go func() {
		bgDone <- !hc1.IsUIThread() && !hc1.CanPumpInline() && !hc1.PumpAppOnce()
	}()
	if !<-bgDone {
		t.Fatal("background goroutine IsUIThread/CanPumpInline/PumpAppOnce must return false")
	}

	// Synchronous AfterCloseFinalize outside drainingUnmounts + nil fn guard.
	hc1.AfterCloseFinalize(nil)
	syncRan := false
	hc1.AfterCloseFinalize(func() { syncRan = true })
	if !syncRan {
		t.Fatal("AfterCloseFinalize outside drainingUnmounts must run synchronously")
	}

	// Deferred AfterCloseFinalize during drainingUnmounts runs after finalizeClose.
	hc2.Close()
	if !slices.Equal(unmountOrder, []string{"w2-unmount", "w2-after-finalize"}) {
		t.Fatalf("unmountOrder = %v, want [w2-unmount w2-after-finalize]", unmountOrder)
	}

	// Even after hc2 closed, hc2.CanPumpInline() still allows pumping shared live App.
	if !hc2.CanPumpInline() {
		t.Fatal("closed window handle on live shared App must still report CanPumpInline=true")
	}

	hc1.Close()
	app.closeApp()
	if hc1.AppCanAttach() {
		t.Fatal("closed App must report AppCanAttach=false")
	}
}

func TestAgentWaitIdleAsyncNoDirtyFrameWake(t *testing.T) {
	app := newInitializedApp()
	defer app.closeApp()
	app.SetAgentCapability(Mutate)
	bridge := app.newBridgeHandle()

	// 1. Per-hook attachedCommitSeq 3 scenarios:
	// Scenario A: Frame 1 commits with 0 hooks -> attach H1 -> non-quiescent flushDirtyCursors must not notify H1.
	blockCh := make(chan struct{})
	taskStarted := make(chan struct{})
	var taskFinished atomic.Bool
	dirtyState := NewState(0)

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		App: app,
		Root: Func(func(cx *Cx) Element {
			_ = dirtyState.Get(cx)
			return WithSemantics(NewSemantics().Role(RoleButton).OnActivate(func(cbCx *Cx) {
				cbCx.Task("no-dirty", func(TaskContext) func(*Cx) {
					close(taskStarted)
					<-blockCh
					return func(*Cx) {
						taskFinished.Store(true)
					}
				})
			}).Build(), Div().ID("task-btn"))
		}),
	})
	defer hc.Close()
	aw := hc.win.agentWindow()

	hook1 := &probeAgentHook{}
	detach1, err := bridge.AttachAgentHook(hook1)
	if err != nil {
		t.Fatalf("AttachAgentHook(hook1) failed: %v", err)
	}
	if res := aw.Act(corebridge.AgentActRequest{
		Rev: aw.WaitState().SemRev, Target: "task-btn", Op: "activate", GrantedCap: corebridge.AgentCapMutate,
	}); res.Err != nil {
		t.Fatalf("start task Act failed: %+v", res.Err)
	}
	<-taskStarted
	// Keep UI non-quiescent (pending inset) while verifying per-hook attachedCommitSeq isolation.
	hc.win.pendingInsets = &WindowInsets{SafeArea: EdgeInsets{Top: 1}}
	hook1.resolved = 0
	app.flushDirtyCursors()
	if hook1.resolved != 0 {
		t.Fatalf("Scenario A: H1 falsely notified for pre-attach commit: %d", hook1.resolved)
	}

	// Verify all 3 pendingAsyncTaskCount sources contribute to BusyTasks & Observe.BusyTasks.
	if got := aw.WaitState().BusyTasks; got != 1 {
		t.Fatalf("Cx.Task BusyTasks = %d, want 1", got)
	}
	if app.clipboard.activeImages == nil {
		app.clipboard.activeImages = make(map[*clipboardImage]struct{})
	}
	dummyClipImg := &clipboardImage{}
	app.clipboard.activeImages[dummyClipImg] = struct{}{}
	sys := app.ensureSysOps()
	sys.pendingOps.Add(1)
	if got := aw.WaitState().BusyTasks; got != 3 {
		t.Fatalf("combined BusyTasks (task+clipboard+sysOps) = %d, want 3", got)
	}
	if snap, aerr := aw.Observe(true, corebridge.AgentCapRead); aerr != nil || snap.BusyTasks != 3 {
		t.Fatalf("Observe BusyTasks = %d err=%v, want 3", snap.BusyTasks, aerr)
	}
	delete(app.clipboard.activeImages, dummyClipImg)
	sys.pendingOps.Add(-1)

	// Scenario C: H1 alive -> commit frame while non-quiescent (task still pending) -> H1 gets notified ->
	// attach H2 -> detach H1 -> non-quiescent flush must NOT leak H1's old commit to H2!
	hc.win.pipeline.commitPresentedGen(hc.win.pipeline.frameGen)
	hook2 := &probeAgentHook{}
	detach2, err := bridge.AttachAgentHook(hook2)
	if err != nil {
		t.Fatalf("AttachAgentHook(hook2) failed: %v", err)
	}
	// Flush while H1 and H2 are both attached and UI is non-quiescent: H1 sees the new commit, H2 does not!
	app.flushDirtyCursors()
	if hook1.resolved == 0 {
		t.Fatal("Scenario C: live H1 must receive new commit while UI is non-quiescent")
	}
	if hook2.resolved != 0 {
		t.Fatalf("Scenario C: H2 falsely received pre-attach commit: %d", hook2.resolved)
	}
	// Another commit while H1 is alive, then attach H2b and detach H1 BEFORE flush: H2b must not receive H1's old commit.
	hc.win.pipeline.commitPresentedGen(hc.win.pipeline.frameGen)
	hook2b := &probeAgentHook{}
	detach2b, err := bridge.AttachAgentHook(hook2b)
	if err != nil {
		t.Fatalf("AttachAgentHook(hook2b) failed: %v", err)
	}
	detach1()
	app.flushDirtyCursors()
	if hook2.resolved == 0 || hook2b.resolved != 0 {
		t.Fatalf("Scenario C: hook2.resolved=%d hook2b.resolved=%d, want >0 and 0", hook2.resolved, hook2b.resolved)
	}
	detach2b()

	// Scenario B: commit while H2 is alive -> detach H2 -> attach H3 after commit -> non-quiescent flush must NOT notify H3.
	hc.win.pipeline.commitPresentedGen(hc.win.pipeline.frameGen)
	detach2()
	hook3 := &probeAgentHook{}
	detach3, err := bridge.AttachAgentHook(hook3)
	if err != nil {
		t.Fatalf("AttachAgentHook(hook3) failed: %v", err)
	}
	defer detach3()
	app.flushDirtyCursors()
	if hook3.resolved != 0 {
		t.Fatalf("Scenario B: H3 falsely notified for old commit: %d", hook3.resolved)
	}

	// Complete the async task (callback does NOT dirty any frame): PumpAppOnce must wake OnResolveWaiters!
	hc.win.pendingInsets = nil
	hook3.resolved = 0
	close(blockCh)
	select {
	case <-hc.ExtWakeCh():
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for ExtWakeCh after Cx.Task completion")
	}
	if !hc.PumpAppOnce() {
		t.Fatal("PumpAppOnce must report progress when draining completed Cx.Task")
	}
	if !taskFinished.Load() || aw.WaitState().BusyTasks != 0 || !aw.WaitState().Stable {
		t.Fatalf("post-task state: finished=%v waitState=%+v", taskFinished.Load(), aw.WaitState())
	}
	if hook3.resolved == 0 {
		t.Fatal("completing no-dirty-frame async task must fire OnResolveWaiters")
	}
}

func TestAgentWaitIdlePendingInputAndTimerInterleave(t *testing.T) {
	app := newInitializedApp()
	defer app.closeApp()
	bridge := app.newBridgeHandle()

	hook := &probeAgentHook{}
	detach, err := bridge.AttachAgentHook(hook)
	if err != nil {
		t.Fatalf("AttachAgentHook failed: %v", err)
	}
	defer detach()

	timerFired := false
	postRan := false
	mountRan := false
	showExtra := NewState(false)
	clockLabel := NewState("init")

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		App:         app,
		ManualClock: true,
		Root: Func(func(cx *Cx) Element {
			children := []Element{
				Text(clockLabel.Get(cx)),
			}
			if showExtra.Get(cx) {
				children = append(children, Mount(func(*InitContext) *mountHookComp {
					return &mountHookComp{onMount: func(mcx *Cx) {
						mountRan = true
						mcx.After(10*time.Millisecond, func(*Cx) {
							timerFired = true
							clockLabel.Set("after-timer")
						})
					}}
				}))
			}
			return Column(children...)
		}),
	})
	defer hc.Close()

	// Interleave pendingInsets, app.postExternal, state mutation mounting a timer, and queued input.
	hc.win.pendingInsets = &WindowInsets{SafeArea: EdgeInsets{Top: 12}}
	app.postExternal(func() { postRan = true })
	showExtra.Set(true)
	hc.win.input.enqueuePendingInput(pendingInput{
		kind:    inputKindPointer,
		pointer: PointerEvent{Phase: PointerMove, Type: PointerMouse, Primary: true},
	})

	pumps := 0
	for hc.PumpAppOnce() && pumps < 10 {
		pumps++
	}
	if pumps == 0 || !postRan || !mountRan || hc.win.pendingInsets != nil {
		t.Fatalf("interleave pump failed: pumps=%d post=%v mount=%v insets=%v", pumps, postRan, mountRan, hc.win.pendingInsets)
	}

	// Advance manual clock past 10ms deadline so due timer runs via PumpAppOnce.
	hc.win.pipeline.now = hc.win.pipeline.now.Add(20 * time.Millisecond)
	hook.resolved = 0
	for hc.PumpAppOnce() {
	}
	if !timerFired || clockLabel.Peek() != "after-timer" || hook.resolved == 0 {
		t.Fatalf("due timer pump failed: fired=%v label=%q resolved=%d", timerFired, clockLabel.Peek(), hook.resolved)
	}

	// Wall-clock continuous animation must NOT cause PumpAppOnce to spin.
	hcWall := newHeadlessCore(corebridge.HeadlessConfig{
		App:         app,
		ManualClock: false,
		Root: Func(func(cx *Cx) Element {
			cx.stillMoving()
			return Div().Style(NewStyle().Width(20).Height(20).Build())
		}),
	})
	defer hcWall.Close()
	if hcWall.PumpAppOnce() {
		t.Fatal("PumpAppOnce must skip wall-clock continuous-animation-only frames to avoid spin")
	}
}

func TestAgentWaitIdleAsyncCallbackPanicNoPrematureResolve(t *testing.T) {
	// Also exercise public NewApp() so core/agent_prod.go maybeAutoAttachAgent is covered in default builds.
	pubApp := NewApp()
	pubApp.closeApp()

	app := newInitializedApp()
	defer app.closeApp()
	app.SetAgentCapability(Mutate)
	bridge := app.newBridgeHandle()

	blockCh := make(chan struct{})
	started := make(chan struct{})
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		App: app,
		Root: WithSemantics(NewSemantics().Role(RoleButton).OnActivate(func(cx *Cx) {
			cx.Task("panic-task", func(TaskContext) func(*Cx) {
				close(started)
				<-blockCh
				return func(*Cx) {
					panic("async callback boom")
				}
			})
		}).Build(), Div().ID("panic-task-btn")),
	})
	defer hc.Close()
	aw := hc.win.agentWindow()

	if res := aw.Act(corebridge.AgentActRequest{
		Rev: aw.WaitState().SemRev, Target: "panic-task-btn", Op: "activate", GrantedCap: corebridge.AgentCapMutate,
	}); res.Err != nil {
		t.Fatalf("start panic task Act failed: %+v", res.Err)
	}
	<-started

	hook := &probeAgentHook{}
	detach, err := bridge.AttachAgentHook(hook)
	if err != nil {
		t.Fatalf("AttachAgentHook failed: %v", err)
	}
	defer detach()
	hook.resolved = 0

	close(blockCh)
	select {
	case <-hc.ExtWakeCh():
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for ExtWakeCh")
	}

	panicked := false
	func() {
		defer func() {
			if recover() != nil {
				panicked = true
			}
		}()
		app.drainExternalPosts()
	}()
	if !panicked {
		t.Fatal("expected async callback panic")
	}
	if hook.resolved != 0 {
		t.Fatalf("panicking async callback prematurely fired OnResolveWaiters: %d", hook.resolved)
	}
}

func TestAgentRootComputedCheckCleanWakesWaiters(t *testing.T) {
	app := newInitializedApp()
	defer app.closeApp()
	app.SetAgentCapability(Mutate)
	bridge := app.newBridgeHandle()

	raw := NewState(0)
	parity := NewComputed(func(rc ReadContext) int {
		return raw.Get(rc) % 2
	})
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		App: app,
		Root: Column(
			Each([]int{0}, func(int) string { return "k" }, func(cx *Cx, _, _ int) Element {
				_ = parity.Get(cx)
				return Div()
			}),
			WithSemantics(NewSemantics().Role(RoleButton).OnActivate(func(*Cx) {
				raw.Set(2)
			}).Build(), Div().ID("parity-btn")),
		),
	})
	defer hc.Close()
	aw := hc.win.agentWindow()

	hook := &probeAgentHook{}
	detach, err := bridge.AttachAgentHook(hook)
	if err != nil {
		t.Fatalf("AttachAgentHook failed: %v", err)
	}
	defer detach()
	hook.resolved = 0

	res := aw.Act(corebridge.AgentActRequest{
		Rev: aw.WaitState().SemRev, Target: "parity-btn", Op: "activate", GrantedCap: corebridge.AgentCapMutate,
	})
	if res.Err != nil || res.NextGen == 0 {
		t.Fatalf("Act mutating raw 0->2 = %+v err=%+v, want NextGen>0", res, res.Err)
	}
	if aw.WaitState().Stable {
		t.Fatal("WaitState.Stable must be false while rootSub is computedCheck")
	}
	if hc.win.pipeline.tree.rootSub.state != computedCheck {
		t.Fatalf("rootSub.state = %v, want computedCheck", hc.win.pipeline.tree.rootSub.state)
	}

	// Single Frame() converges rootSub computedCheck -> computedClean with !needFrame and wakes waiters.
	hc.Frame()
	if !aw.WaitState().Stable || hook.resolved == 0 {
		t.Fatalf("after rootSub Check->Clean Frame(): Stable=%v hook.resolved=%d, want true/>0", aw.WaitState().Stable, hook.resolved)
	}

	// Speculative clean empty frame must still take flushDirtyCursorsOnly (no extra OnResolveWaiters).
	hook.resolved = 0
	hc.Frame()
	if hook.resolved != 0 {
		t.Fatalf("speculative clean empty Frame() fired OnResolveWaiters: %d", hook.resolved)
	}
}

func TestAgentActSkipPaintNoCrossGenTear(t *testing.T) {
	app := newInitializedApp()
	defer app.closeApp()
	app.SetAgentCapability(Sensitive)

	btnGen := NewState(1)
	showEphemeral := NewState(true)
	disableToggleBtn := NewState(false)
	showModal := NewState(false)
	useSensAction := NewState(false)
	editState := NewTextFieldState("init")
	secState := NewTextFieldState("secret")
	interactAct := NewAction("r4.interact", Interact)
	sensAct := NewAction("r4.sens", Sensitive)
	app.On(interactAct.Handle(func(*Cx) error { return nil }))
	app.On(sensAct.Handle(func(*Cx) error { return nil }))
	var targetHits []int
	var expandHits int

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		App:    app,
		Width:  320,
		Height: 240,
		Root: Func(func(cx *Cx) Element {
			g := btnGen.Get(cx)
			key := "k1"
			if g == 2 {
				key = "k2"
			}
			var capCall ActionCall = interactAct
			if useSensAction.Get(cx) {
				capCall = sensAct
			}
			children := []Element{
				WithSemantics(NewSemantics().Role(RoleButton).Label("Target").OnActivate(func(*Cx) {
					targetHits = append(targetHits, g)
				}).Build(), Div().Key(key).ID("target-btn").Style(NewStyle().Width(80).Height(24).Build())),
				WithSemantics(NewSemantics().Role(RoleCheckbox).Checked(TriStateFalse).Build(),
					Div().ID("toggle-click").OnClick(func(*Cx) {}),
				),
				WithSemantics(NewSemantics().Role(RoleButton).Expanded(false).Build(),
					Div().ID("exp-click").OnClick(func(*Cx) {}),
				),
				WithSemantics(NewSemantics().Role(RoleButton).Expanded(false).OnExpand(func(*Cx, bool) {
					expandHits++
				}).Build(), Div().ID("exp-explicit")),
				WithSemantics(NewSemantics().Role(RoleButton).Label("CapShift").Build(),
					Div().ID("cap-shift").Action(capCall),
				),
				WithSemantics(NewSemantics().Role(RoleButton).Label("ToggleDis").OnActivate(func(*Cx) {}).Build(),
					Div().ID("toggle-dis-btn").Disabled(disableToggleBtn.Get(cx)).Style(NewStyle().Width(80).Height(24).Build()),
				),
				WithSemantics(NewSemantics().Role(RoleButton).Label("AlreadyDis").OnActivate(func(*Cx) {}).Build(),
					Div().ID("already-dis").Disabled(true),
				),
				EditableText(EditableTextSpec{State: editState}).ID("edit"),
				WithSemantics(NewSemantics().Secure(true).Build(),
					EditableText(EditableTextSpec{State: secState}).ID("sec-edit"),
				),
				WithSemantics(NewSemantics().Role(RoleButton).Busy(true).OnActivate(func(*Cx) {}).Build(),
					Div().ID("busy-focus").Focusable(true),
				),
				WithSemantics(NewSemantics().Role(RoleButton).Busy(true).OnActivate(func(*Cx) {}).Build(),
					Div().ID("busy-nofocus"),
				),
				Div().ID("plain-static"),
			}
			if showEphemeral.Get(cx) {
				children = append(children, WithSemantics(NewSemantics().Role(RoleButton).Label("Eph").OnActivate(func(*Cx) {}).Build(),
					Div().ID("ephemeral-btn"),
				))
			}
			if showModal.Get(cx) {
				children = append(children, Overlay(OverlaySpec{
					Modal: true,
					Content: func(*Cx) Element {
						return WithSemantics(NewSemantics().Role(RoleDialog).Modal(true).Build(),
							Div().ID("modal-box").Style(NewStyle().Width(100).Height(60).Build()),
						)
					},
				}))
			}
			return Column(children...)
		}),
	})
	defer hc.Close()
	aw := hc.win.agentWindow()

	triggerSkipPaint := func() {
		t.Helper()
		hc.win.sendPointer(PointerEvent{
			Phase:     PointerDown,
			Type:      PointerMouse,
			PointerID: MousePointerID,
			Button:    PointerButtonPrimary,
			Buttons:   PointerButtonsPrimary,
			Position:  Point{X: 300, Y: 220},
		})
		hc.win.sendPointer(PointerEvent{
			Phase:     PointerUp,
			Type:      PointerMouse,
			PointerID: MousePointerID,
			Button:    PointerButtonPrimary,
			Position:  Point{X: 300, Y: 220},
		})
	}
	enqueueProbeInput := func() {
		hc.win.input.enqueuePendingInput(pendingInput{
			kind:    inputKindPointer,
			pointer: PointerEvent{Phase: PointerMove, Type: PointerMouse, Primary: true, Position: Point{X: 299, Y: 219}},
		})
	}

	// 1. Rebuild target-btn under a new Key so skipPaint=true frees old NodeID while preserving semantics.
	rev0 := aw.WaitState().SemRev
	oldSN, ok := hc.win.pipeline.tree.sem.tree.Find("target-btn")
	if !ok || !oldSN.NodeID().Valid() {
		t.Fatal("expected initial target-btn in sem.tree")
	}
	oldTargetID := oldSN.NodeID()

	btnGen.Set(2)
	triggerSkipPaint()
	tree := hc.win.pipeline.tree
	if !hc.win.pipeline.render.visualStale || tree.ids.rev == tree.sem.lastIDRev {
		t.Fatalf("expected skipPaint desync: visualStale=%v ids.rev=%d lastIDRev=%d",
			hc.win.pipeline.render.visualStale, tree.ids.rev, tree.sem.lastIDRev)
	}
	if tree.sem.tree.Rev() != rev0 {
		t.Fatalf("skipPaint unexpectedly advanced sem.tree.Rev: %d != %d", tree.sem.tree.Rev(), rev0)
	}
	if tree.arena.resolve(oldTargetID) != nil {
		t.Fatal("expected skipPaint drainPendingFree to reclaim old target-btn NodeID")
	}

	// 1a. Verify preflightAgentActSemOnly rejects invalid/unauthorized requests pre-flush:
	//     enqueued discrete input MUST remain pending, 0 extra paints, semRev unchanged.
	enqueueProbeInput()
	paintsBefore := hc.Counters().Paints
	for _, tc := range []struct {
		name string
		req  corebridge.AgentActRequest
		want string
	}{
		{"missing", corebridge.AgentActRequest{Rev: rev0, Target: "no-such", Op: "activate", GrantedCap: corebridge.AgentCapMutate}, corebridge.AgentErrNotFound},
		{"disabled", corebridge.AgentActRequest{Rev: rev0, Target: "already-dis", Op: "activate", GrantedCap: corebridge.AgentCapMutate}, corebridge.AgentErrDisabled},
		{"low_cap_activate", corebridge.AgentActRequest{Rev: rev0, Target: "target-btn", Op: "activate", GrantedCap: corebridge.AgentCapInteract}, corebridge.AgentErrDenied},
		{"low_cap_toggle", corebridge.AgentActRequest{Rev: rev0, Target: "toggle-click", Op: "toggle", GrantedCap: corebridge.AgentCapInteract}, corebridge.AgentErrDenied},
		{"low_cap_expand_fallback", corebridge.AgentActRequest{Rev: rev0, Target: "exp-click", Op: "expand", GrantedCap: corebridge.AgentCapInteract}, corebridge.AgentErrDenied},
		{"low_cap_collapse_fallback", corebridge.AgentActRequest{Rev: rev0, Target: "exp-click", Op: "collapse", GrantedCap: corebridge.AgentCapInteract}, corebridge.AgentErrDenied},
		{"low_cap_busy_focus", corebridge.AgentActRequest{Rev: rev0, Target: "busy-focus", Op: "activate", GrantedCap: corebridge.AgentCapInteract}, corebridge.AgentErrDenied},
		{"busy_focus_activate", corebridge.AgentActRequest{Rev: rev0, Target: "busy-focus", Op: "activate", GrantedCap: corebridge.AgentCapSensitive}, corebridge.AgentErrDisabled},
		{"low_cap_busy_nofocus_mask0", corebridge.AgentActRequest{Rev: rev0, Target: "busy-nofocus", Op: "activate", GrantedCap: corebridge.AgentCapInteract}, corebridge.AgentErrDenied},
		{"busy_nofocus_mask0_disabled", corebridge.AgentActRequest{Rev: rev0, Target: "busy-nofocus", Op: "activate", GrantedCap: corebridge.AgentCapSensitive}, corebridge.AgentErrDisabled},
		{"static_mask0_bad_request", corebridge.AgentActRequest{Rev: rev0, Target: "plain-static", Op: "activate", GrantedCap: corebridge.AgentCapMutate}, corebridge.AgentErrBadRequest},
		{"set_value_interact", corebridge.AgentActRequest{Rev: rev0, Target: "edit", Op: "set_value", ValueString: "a", ValueIsString: true, GrantedCap: corebridge.AgentCapInteract}, corebridge.AgentErrDenied},
		{"set_value_secure_mutate", corebridge.AgentActRequest{Rev: rev0, Target: "sec-edit", Op: "set_value", ValueString: "a", ValueIsString: true, GrantedCap: corebridge.AgentCapMutate}, corebridge.AgentErrDenied},
		{"set_value_non_string", corebridge.AgentActRequest{Rev: rev0, Target: "edit", Op: "set_value", ValueIsString: false, GrantedCap: corebridge.AgentCapMutate}, corebridge.AgentErrBadRequest},
		{"unsupported_op", corebridge.AgentActRequest{Rev: rev0, Target: "edit", Op: "expand", GrantedCap: corebridge.AgentCapMutate}, corebridge.AgentErrBadRequest},
		{"unknown_op_disabled_first", corebridge.AgentActRequest{Rev: rev0, Target: "already-dis", Op: "bogus", GrantedCap: corebridge.AgentCapSensitive}, corebridge.AgentErrDisabled},
		{"unknown_op_busy_bad_req", corebridge.AgentActRequest{Rev: rev0, Target: "busy-focus", Op: "bogus", GrantedCap: corebridge.AgentCapSensitive}, corebridge.AgentErrBadRequest},
		{"unknown_op_on_edit", corebridge.AgentActRequest{Rev: rev0, Target: "edit", Op: "bogus", GrantedCap: corebridge.AgentCapSensitive}, corebridge.AgentErrBadRequest},
	} {
		res := aw.Act(tc.req)
		if res.Err == nil || res.Err.Code != tc.want {
			t.Fatalf("desynced preflight(%s) = %+v, want %s", tc.name, res, tc.want)
		}
		if !hc.win.input.canDrainPendingInputs() {
			t.Fatalf("desynced preflight(%s) unexpectedly drained pending input", tc.name)
		}
		if hc.Counters().Paints != paintsBefore || aw.WaitState().SemRev != rev0 {
			t.Fatalf("desynced preflight(%s) caused flush/paint/rev drift: paints=%d->%d rev=%d->%d",
				tc.name, paintsBefore, hc.Counters().Paints, rev0, aw.WaitState().SemRev)
		}
	}

	// 1b. Desynced explicit OnExpand under Interact + scroll_to under Interact both pass semNodeActCap.
	if res := aw.Act(corebridge.AgentActRequest{
		Rev: rev0, Target: "exp-explicit", Op: "expand", GrantedCap: corebridge.AgentCapInteract,
	}); res.Err != nil || !res.Executed || expandHits != 1 {
		t.Fatalf("desynced explicit OnExpand under Interact = %+v hits=%d, want OK/1", res, expandHits)
	}
	hc.Settle()

	// Re-trigger skipPaint rebuild and verify scroll_to + target-btn hit gen=2 node.
	rev0b := aw.WaitState().SemRev
	btnGen.Set(1)
	triggerSkipPaint()
	if res := aw.Act(corebridge.AgentActRequest{
		Rev: rev0b, Target: "plain-static", Op: "scroll_to", GrantedCap: corebridge.AgentCapInteract,
	}); res.Err != nil || !res.Executed {
		t.Fatalf("desynced scroll_to under Interact = %+v, want OK", res)
	}
	hc.Settle()

	rev0c := aw.WaitState().SemRev
	btnGen.Set(2)
	triggerSkipPaint()
	resHit := aw.Act(corebridge.AgentActRequest{
		Rev: rev0c, Target: "target-btn", Op: "activate", GrantedCap: corebridge.AgentCapMutate,
	})
	if resHit.Err != nil || !resHit.Executed {
		t.Fatalf("Act on skipPaint-rebuilt target-btn = %+v, want OK", resHit)
	}
	if !slices.Equal(targetHits, []int{2}) {
		t.Fatalf("targetHits = %v, want [2]", targetHits)
	}
	hc.Settle()

	// 1c. Verify interactSemanticCapBits refreshes sem.cache agentMeta without bumping semRev.
	revCapBefore := aw.WaitState().SemRev
	useSensAction.Set(true)
	hc.Settle()
	if aw.WaitState().SemRev != revCapBefore {
		t.Fatalf("capability-only action swap bumped semRev: %d -> %d", revCapBefore, aw.WaitState().SemRev)
	}
	btnGen.Set(1)
	triggerSkipPaint()
	enqueueProbeInput()
	paintsCap := hc.Counters().Paints
	if res := aw.Act(corebridge.AgentActRequest{
		Rev: revCapBefore, Target: "cap-shift", Op: "activate", GrantedCap: corebridge.AgentCapMutate,
	}); res.Err == nil || res.Err.Code != corebridge.AgentErrDenied {
		t.Fatalf("desynced cap-shift(Sensitive) under Mutate = %+v, want denied", res)
	}
	if !hc.win.input.canDrainPendingInputs() || hc.Counters().Paints != paintsCap {
		t.Fatal("desynced cap-shift rejection must not flush or paint")
	}
	hc.Settle()

	// 1d. Modal overlay blocked node in sem.tree rejects pre-flush with ErrDisabled (precedes ErrDenied/ErrBadRequest).
	showModal.Set(true)
	hc.Settle()
	revModal := aw.WaitState().SemRev
	btnGen.Set(2)
	triggerSkipPaint()
	enqueueProbeInput()
	paintsModal := hc.Counters().Paints
	if res := aw.Act(corebridge.AgentActRequest{
		Rev: revModal, Target: "sec-edit", Op: "set_value", ValueString: "x", ValueIsString: true, GrantedCap: corebridge.AgentCapInteract,
	}); res.Err == nil || res.Err.Code != corebridge.AgentErrDisabled {
		t.Fatalf("desynced modal-blocked sec-edit = %+v, want disabled", res)
	}
	if !hc.win.input.canDrainPendingInputs() || hc.Counters().Paints != paintsModal {
		t.Fatal("desynced modal-blocked rejection must not flush or paint")
	}
	showModal.Set(false)
	hc.Settle()

	// 2. Unmount ephemeral-btn via skipPaint=true: must return ErrStale (never spurious ErrNotFound).
	rev1 := aw.WaitState().SemRev
	oldEphSN, ok := hc.win.pipeline.tree.sem.tree.Find("ephemeral-btn")
	if !ok || !oldEphSN.NodeID().Valid() {
		t.Fatal("expected ephemeral-btn in sem.tree")
	}
	showEphemeral.Set(false)
	triggerSkipPaint()
	if hc.win.pipeline.tree.arena.resolve(oldEphSN.NodeID()) != nil {
		t.Fatal("expected skipPaint to reclaim ephemeral-btn NodeID")
	}
	if res := aw.Act(corebridge.AgentActRequest{
		Rev: rev1, Target: "ephemeral-btn", Op: "activate", GrantedCap: corebridge.AgentCapMutate,
	}); res.Err == nil || res.Err.Code != corebridge.AgentErrStale {
		t.Fatalf("Act on skipPaint-removed node = %+v, want stale", res)
	}
	hc.Settle()

	// 3. Disable toggle-dis-btn via skipPaint=true: must return ErrStale (never spurious ErrDisabled).
	rev2 := aw.WaitState().SemRev
	disableToggleBtn.Set(true)
	triggerSkipPaint()
	toggleSN, _ := hc.win.pipeline.tree.sem.tree.Find("toggle-dis-btn")
	liveToggle := hc.win.pipeline.tree.arena.resolve(toggleSN.NodeID())
	if liveToggle == nil || liveToggle.flags&flagDisabled == 0 || toggleSN.Disabled() {
		t.Fatal("expected live arena disabled while exported sem.tree snapshot stays enabled")
	}
	if res := aw.Act(corebridge.AgentActRequest{
		Rev: rev2, Target: "toggle-dis-btn", Op: "activate", GrantedCap: corebridge.AgentCapMutate,
	}); res.Err == nil || res.Err.Code != corebridge.AgentErrStale {
		t.Fatalf("Act on skipPaint-disabled node = %+v, want stale", res)
	}
	hc.Settle()

	// 4. Phase 1/2/3 unwind desync (ids.dirty=true while visualStale=false) hits semTreeDesyncedFromArena head guard.
	rev3 := aw.WaitState().SemRev
	hc.win.pipeline.render.visualStale = false
	hc.win.pipeline.tree.ids.dirty = true
	enqueueProbeInput()
	if res := aw.Act(corebridge.AgentActRequest{
		Rev: rev3, Target: "already-dis", Op: "activate", GrantedCap: corebridge.AgentCapMutate,
	}); res.Err == nil || res.Err.Code != corebridge.AgentErrDisabled {
		t.Fatalf("ids.dirty(!visualStale) desync = %+v, want disabled", res)
	}
	if !hc.win.input.canDrainPendingInputs() {
		t.Fatal("ids.dirty desync rejection must not flush pending input")
	}
	hc.Settle()

	// 5. Visual-stale + node dirtySemantics desync (ids.dirty=false, ids.rev==lastIDRev, !sem.dirty):
	//    mark live editNode disabled + CapMutate -> live path would return ErrDisabled, whereas
	//    tail branch routes to sem-only preflight -> flushes & re-exports -> returns ErrStale.
	rev4 := aw.WaitState().SemRev
	editSN, _ := hc.win.pipeline.tree.sem.tree.Find("edit")
	editNode := hc.win.pipeline.tree.arena.resolve(editSN.NodeID())
	editNode.flags |= flagDisabled
	hc.win.pipeline.render.visualStale = true
	hc.win.pipeline.tree.markDirty(editNode, dirtySemantics)
	if res := aw.Act(corebridge.AgentActRequest{
		Rev: rev4, Target: "edit", Op: "set_value", ValueString: "ok", ValueIsString: true, GrantedCap: corebridge.AgentCapMutate,
	}); res.Err == nil || res.Err.Code != corebridge.AgentErrStale {
		t.Fatalf("visualStale+dirtySemantics tail branch = %+v, want stale (proving sem-only preflight ran)", res)
	}
	editNode.flags &^= flagDisabled
	hc.Settle()
}

func TestAgentBusyWindowExactTargetAuthAndUnknownOp(t *testing.T) {
	app := newInitializedApp()
	defer app.closeApp()
	app.SetAgentCapability(Sensitive)

	interactAct := NewAction("busy.interact", Interact)
	sensAct := NewAction("busy.sens", Sensitive)
	app.On(interactAct.Handle(func(*Cx) error { return nil }))
	app.On(sensAct.Handle(func(*Cx) error { return nil }))

	secState := NewTextFieldState("secret")
	editState := NewTextFieldState("plain")
	var checked bool
	var hc *headlessCore

	hc = newHeadlessCore(corebridge.HeadlessConfig{
		App: app,
		Root: Column(
			WithSemantics(NewSemantics().Role(RoleButton).OnActivate(func(*Cx) {
				aw := hc.win.agentWindow()
				rev := aw.WaitState().SemRev
				paints0 := hc.Counters().Paints
				hc.win.input.enqueuePendingInput(pendingInput{
					kind:    inputKindPointer,
					pointer: PointerEvent{Phase: PointerMove, Type: PointerMouse, Primary: true},
				})

				// Busy + CapMutate on Secure set_value -> ErrDenied (Sensitive), not window is busy.
				if got := aw.BusyActRequiredCap(rev, "sec-ed", "set_value"); got != corebridge.AgentCapSensitive {
					t.Errorf("BusyActRequiredCap(sec-ed, set_value) = %d, want Sensitive", got)
				}
				if res := aw.Act(corebridge.AgentActRequest{
					Rev: rev, Target: "sec-ed", Op: "set_value", ValueString: "pw", ValueIsString: true, GrantedCap: corebridge.AgentCapMutate,
				}); res.Err == nil || res.Err.Code != corebridge.AgentErrDenied || res.Err.Message != "requires capability sensitive" {
					t.Errorf("busy Secure set_value under Mutate = %+v, want denied(sensitive)", res)
				}
				// Busy + CapInteract on OnClick activate -> ErrDenied (Mutate), not window is busy.
				if res := aw.Act(corebridge.AgentActRequest{
					Rev: rev, Target: "click-btn", Op: "activate", GrantedCap: corebridge.AgentCapInteract,
				}); res.Err == nil || res.Err.Code != corebridge.AgentErrDenied || res.Err.Message != "requires capability mutate" {
					t.Errorf("busy OnClick activate under Interact = %+v, want denied(mutate)", res)
				}
				// Busy + CapMutate on Sensitive Action activate -> ErrDenied (Sensitive).
				if res := aw.Act(corebridge.AgentActRequest{
					Rev: rev, Target: "sens-btn", Op: "activate", GrantedCap: corebridge.AgentCapMutate,
				}); res.Err == nil || res.Err.Code != corebridge.AgentErrDenied || res.Err.Message != "requires capability sensitive" {
					t.Errorf("busy Sensitive action activate under Mutate = %+v, want denied(sensitive)", res)
				}
				// Busy + CapInteract on Interact Action activate -> ErrFailed (window is busy).
				if res := aw.Act(corebridge.AgentActRequest{
					Rev: rev, Target: "int-btn", Op: "activate", GrantedCap: corebridge.AgentCapInteract,
				}); res.Err == nil || res.Err.Code != corebridge.AgentErrFailed || res.Err.Message != "window is busy" {
					t.Errorf("busy Interact action activate under Interact = %+v, want busy", res)
				}
				// Busy + CapSensitive on unknown op -> ErrFailed (window is busy), matching agentserver.
				if res := aw.Act(corebridge.AgentActRequest{
					Rev: rev, Target: "click-btn", Op: "bogus", GrantedCap: corebridge.AgentCapSensitive,
				}); res.Err == nil || res.Err.Code != corebridge.AgentErrFailed || res.Err.Message != "window is busy" {
					t.Errorf("busy unknown op = %+v, want busy", res)
				}
				// Busy + CapMutate on disabled Secure field -> ErrFailed (busy), does not leak Secure.
				if res := aw.Act(corebridge.AgentActRequest{
					Rev: rev, Target: "dis-sec", Op: "set_value", ValueString: "pw", ValueIsString: true, GrantedCap: corebridge.AgentCapMutate,
				}); res.Err == nil || res.Err.Code != corebridge.AgentErrFailed || res.Err.Message != "window is busy" {
					t.Errorf("busy disabled Secure under Mutate = %+v, want busy", res)
				}
				// Busy + CapMutate on plain edit set_value -> ErrFailed (busy).
				if res := aw.Act(corebridge.AgentActRequest{
					Rev: rev, Target: "plain-ed", Op: "set_value", ValueString: "ok", ValueIsString: true, GrantedCap: corebridge.AgentCapMutate,
				}); res.Err == nil || res.Err.Code != corebridge.AgentErrFailed || res.Err.Message != "window is busy" {
					t.Errorf("busy plain set_value under Mutate = %+v, want busy", res)
				}
				if hc.Counters().Paints != paints0 || !hc.win.input.hasPendingInputs() {
					t.Errorf("busy preflight checks must not paint or drain pending inputs: paints=%d->%d pending=%v",
						paints0, hc.Counters().Paints, hc.win.input.hasPendingInputs())
				}
				checked = true
			}).Build(), Div().ID("trigger-btn")),
			Div().ID("click-btn").OnClick(func(*Cx) {}),
			Div().ID("int-btn").Action(interactAct),
			Div().ID("sens-btn").Action(sensAct),
			EditableText(EditableTextSpec{State: editState}).ID("plain-ed"),
			WithSemantics(NewSemantics().Secure(true).Build(),
				EditableText(EditableTextSpec{State: secState}).ID("sec-ed"),
			),
			WithSemantics(NewSemantics().Role(RoleTextField).Secure(true).OnSetValue(func(*Cx, string) bool { return true }).Build(),
				Div().ID("dis-sec").Disabled(true),
			),
		),
	})
	defer hc.Close()

	aw := hc.win.agentWindow()
	if res := aw.Act(corebridge.AgentActRequest{
		Rev: aw.WaitState().SemRev, Target: "trigger-btn", Op: "activate", GrantedCap: corebridge.AgentCapMutate,
	}); res.Err != nil || !checked {
		t.Fatalf("busy exact auth probe failed: res=%+v checked=%v", res, checked)
	}
	// Verify BusyActRequiredCap directly on closed window hits unpresented guard safely.
	hc.Close()
	if got := aw.BusyActRequiredCap(1, "sec-ed", "set_value"); got != corebridge.AgentCapMutate {
		t.Fatalf("closed window BusyActRequiredCap(set_value) = %d, want Mutate", got)
	}
}

func TestAgentInvokeDeferredDecodeOrdering(t *testing.T) {
	app := newInitializedApp()
	defer app.closeApp()
	app.SetAgentCapability(Mutate)

	type payload struct {
		Count int `json:"count"`
	}
	typedAct := NewActionOf[payload]("inv.typed", Interact)
	var runs int
	app.On(typedAct.Handle(func(_ *Cx, _ payload) error {
		runs++
		return nil
	}))

	flushedState := NewState("before")
	var pointerFlushed bool
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		App: app,
		Root: Func(func(cx *Cx) Element {
			return Column(
				Div().ID("host").Style(NewStyle().Width(80).Height(30).Build()).OnPointer(func(*Cx, PointerEvent) bool {
					pointerFlushed = true
					flushedState.Set("after")
					return true
				}),
				Text(flushedState.Get(cx)).ID("status"),
				Div().ID("dis-target").Disabled(true),
			)
		}),
	})
	defer hc.Close()
	aw := hc.win.agentWindow()

	// 1. Low capability + malformed arg must reject pre-flush (pending input stays queued).
	hc.win.input.enqueuePendingInput(pendingInput{
		kind:    inputKindPointer,
		pointer: PointerEvent{Phase: PointerMove, Type: PointerMouse, Primary: true, Position: Point{X: 10, Y: 10}},
	})
	if res := aw.Invoke(corebridge.AgentInvokeRequest{
		Action: "inv.typed", Arg: []byte("{bad"), DecodeArg: json.Unmarshal, GrantedCap: corebridge.AgentCapRead,
	}); res.Err == nil || res.Err.Code != corebridge.AgentErrDenied {
		t.Fatalf("low cap malformed invoke = %+v, want denied", res)
	}
	if pointerFlushed || !hc.win.input.canDrainPendingInputs() {
		t.Fatal("denied invoke must not flush pending discrete input")
	}

	// 2. Authorized malformed arg + pending input MUST flush first (ADR-004:60 / D3424 #2) before decode ErrBadRequest.
	if res := aw.Invoke(corebridge.AgentInvokeRequest{
		Action: "inv.typed", Arg: []byte("{bad"), DecodeArg: json.Unmarshal, GrantedCap: corebridge.AgentCapInteract,
	}); res.Err == nil || res.Err.Code != corebridge.AgentErrBadRequest {
		t.Fatalf("malformed invoke after flush = %+v, want bad_request", res)
	}
	if !pointerFlushed || hc.win.input.canDrainPendingInputs() {
		t.Fatal("authorized invoke with malformed arg must flush pending input before decoding arg")
	}

	// 3. Malformed arg + missing explicit target MUST return ErrNotFound before decode ErrBadRequest.
	if res := aw.Invoke(corebridge.AgentInvokeRequest{
		Action: "inv.typed", Target: "missing-el", Arg: []byte("{bad"), DecodeArg: json.Unmarshal, GrantedCap: corebridge.AgentCapInteract,
	}); res.Err == nil || res.Err.Code != corebridge.AgentErrNotFound {
		t.Fatalf("malformed invoke missing target = %+v, want not_found", res)
	}

	// 4. Malformed arg + disabled explicit target MUST return ErrDisabled before decode ErrBadRequest.
	if res := aw.Invoke(corebridge.AgentInvokeRequest{
		Action: "inv.typed", Target: "dis-target", Arg: []byte("{bad"), DecodeArg: json.Unmarshal, GrantedCap: corebridge.AgentCapInteract,
	}); res.Err == nil || res.Err.Code != corebridge.AgentErrDisabled {
		t.Fatalf("malformed invoke disabled target = %+v, want disabled", res)
	}

	if runs != 0 {
		t.Fatalf("failed invokes unexpectedly ran handler: runs=%d", runs)
	}
}

func TestAgentInvokeAppCapabilityClamp(t *testing.T) {
	app := newInitializedApp()
	defer app.closeApp()

	overCapAct := NewAction("app.overcap", Capability(99))
	runs := 0
	app.On(overCapAct.Handle(func(*Cx) error {
		runs++
		return nil
	}))
	rt := app.newBridgeHandle().(corebridge.AgentRuntime)

	// Under Mutate, Capability(99) clamps to Sensitive and must be denied.
	app.SetAgentCapability(Mutate)
	resDenied := rt.AgentInvokeApp("app.overcap", nil, json.Unmarshal)
	if resDenied.Err == nil || resDenied.Err.Code != corebridge.AgentErrDenied || resDenied.Err.Message != "requires capability sensitive" {
		t.Fatalf("AgentInvokeApp(Cap(99)) under Mutate = %+v, want denied(sensitive)", resDenied)
	}
	if runs != 0 {
		t.Fatalf("denied AgentInvokeApp executed handler: runs=%d", runs)
	}

	// Under Sensitive, Capability(99) clamps to Sensitive and must succeed symmetrically with catalog/window invoke.
	app.SetAgentCapability(Sensitive)
	resOK := rt.AgentInvokeApp("app.overcap", nil, json.Unmarshal)
	if resOK.Err != nil || !resOK.Executed || runs != 1 {
		t.Fatalf("AgentInvokeApp(Cap(99)) under Sensitive = %+v runs=%d, want OK/1", resOK, runs)
	}
}

func TestObserveNamedActionsImmutableSnapshotNoCrossGenTear(t *testing.T) {
	app := newInitializedApp()
	defer app.closeApp()
	app.SetAgentCapability(Sensitive)

	actOldA := NewAction("node.oldA", Interact)
	actOldB := NewAction("node.oldB", Mutate)
	actNew := NewAction("node.new", Interact)
	actDup := NewAction("node.dup", Interact)
	app.RegisterActions(actOldA, actOldB, actNew, actDup)

	mode := NewState(0) // 0=oldA+oldB, 1=producingFrame swap to new, 2=skipPaint key-rebuild to new, 3=same-node swap back to oldA, 4=remove last action
	var hc *headlessCore
	var midBuildObserved bool
	var midBuildActionsMutate []string
	var midBuildActionsInteract []string
	var midBuildPrivActions []string
	var midBuildPrivLabel string

	hc = newHeadlessCore(corebridge.HeadlessConfig{
		App:    app,
		Width:  320,
		Height: 200,
		Root: Func(func(cx *Cx) Element {
			m := mode.Get(cx)
			if m == 1 && !IsVerifyReadOnly(cx) && hc != nil && hc.win.pipeline.producingFrame {
				aw := hc.win.agentWindow()
				if obsM, err := aw.Observe(false, corebridge.AgentCapMutate); err == nil {
					if n := findAgentSnap(obsM.Tree, "host"); n != nil {
						midBuildActionsMutate = slices.Clone(n.Actions)
					}
				}
				if obsI, err := aw.Observe(true, corebridge.AgentCapInteract); err == nil {
					if n := findAgentSnap(obsI.Tree, "host"); n != nil {
						midBuildActionsInteract = slices.Clone(n.Actions)
					}
					if p := findAgentSnap(obsI.Tree, "priv-host"); p != nil {
						midBuildPrivActions = slices.Clone(p.Actions)
						midBuildPrivLabel = p.Label
					}
				}
				midBuildObserved = true
			}

			var host Element
			switch m {
			case 0:
				// Unsorted + duplicate handler + invalid handler exercises sorting, pointer dedup, and !h.valid().
				host = OnAction(actOldA.Handle(func(*Cx) error { return nil }),
					Div().ID("host").
						On(ActionHandler{}).
						On(actOldB.Handle(func(*Cx) error { return nil })).
						On(actOldA.Handle(func(*Cx) error { return nil })),
				)
			case 1:
				host = Div().ID("host").On(actNew.Handle(func(*Cx) error { return nil }))
			case 2:
				host = Div().Key("rebuilt").ID("host").On(actNew.Handle(func(*Cx) error { return nil }))
			case 3:
				host = Div().Key("rebuilt").ID("host").On(actOldA.Handle(func(*Cx) error { return nil }))
			default:
				host = Div().Key("rebuilt").ID("host")
			}

			privHost := Div().ID("priv-host").Private().
				On(actOldA.Handle(func(*Cx) error { return nil })).
				Child(Text("secret-text"))

			return Column(host, privHost)
		}),
	})
	defer hc.Close()
	aw := hc.win.agentWindow()

	// 1. Initial committed snapshot has sorted deduped named actions; Redacted() preserves Private namedActions.
	obs0, err0 := aw.Observe(true, corebridge.AgentCapMutate)
	if err0 != nil {
		t.Fatalf("initial Observe failed: %+v", err0)
	}
	if got := findAgentSnap(obs0.Tree, "host").Actions; !slices.Equal(got, []string{"node.oldA", "node.oldB"}) {
		t.Fatalf("initial host.Actions = %v, want [node.oldA node.oldB]", got)
	}
	obsRead, errRead := aw.Observe(true, corebridge.AgentCapRead)
	if errRead != nil || len(findAgentSnap(obsRead.Tree, "host").Actions) != 0 {
		t.Fatalf("read-cap Observe host.Actions = (%+v, %+v), want filtered empty", obsRead, errRead)
	}
	priv0 := findAgentSnap(obs0.Tree, "priv-host")
	if priv0 == nil || priv0.Label != "" || !slices.Equal(priv0.Actions, []string{"node.oldA"}) {
		t.Fatalf("redacted priv-host = %+v, want empty label + [node.oldA]", priv0)
	}

	// 2. During producingFrame (mode 0 -> 1), Observe reads preCommit immutable semNodeRare.namedActions (no tear).
	mode.Set(1)
	hc.Settle()
	if !midBuildObserved {
		t.Fatal("expected mid-build producingFrame Observe to run")
	}
	if !slices.Equal(midBuildActionsMutate, []string{"node.oldA", "node.oldB"}) {
		t.Fatalf("mid-build Mutate host.Actions = %v, want committed [node.oldA node.oldB]", midBuildActionsMutate)
	}
	if !slices.Equal(midBuildActionsInteract, []string{"node.oldA"}) {
		t.Fatalf("mid-build Interact host.Actions = %v, want committed [node.oldA]", midBuildActionsInteract)
	}
	if midBuildPrivLabel != "" || !slices.Equal(midBuildPrivActions, []string{"node.oldA"}) {
		t.Fatalf("mid-build redacted priv-host = label:%q actions:%v, want empty/[node.oldA]", midBuildPrivLabel, midBuildPrivActions)
	}
	obs1, err1 := aw.Observe(false, corebridge.AgentCapMutate)
	if err1 != nil || !slices.Equal(findAgentSnap(obs1.Tree, "host").Actions, []string{"node.new"}) {
		t.Fatalf("post-commit mode=1 host.Actions = %+v err=%+v, want [node.new]", obs1, err1)
	}

	// 3. skipPaint=true rebuilds host under new Key (frees old NodeID) & swaps to actNew while old snapshot had actNew -> swap back to actOldA via skipPaint.
	mode.Set(3)
	hc.Settle()
	revBeforeSkip := aw.WaitState().SemRev
	oldSN, ok := hc.win.pipeline.tree.sem.tree.Find("host")
	if !ok || !oldSN.NodeID().Valid() {
		t.Fatal("expected host in sem.tree before skipPaint")
	}
	oldHostID := oldSN.NodeID()

	// Switch to mode=1 (drops Key("rebuilt") -> frees oldHostID & swaps action to actNew) and trigger real skipPaint=true.
	mode.Set(1)
	hc.win.sendPointer(PointerEvent{
		Phase:     PointerDown,
		Type:      PointerMouse,
		PointerID: MousePointerID,
		Button:    PointerButtonPrimary,
		Buttons:   PointerButtonsPrimary,
		Position:  Point{X: 300, Y: 180},
	})
	hc.win.sendPointer(PointerEvent{
		Phase:     PointerUp,
		Type:      PointerMouse,
		PointerID: MousePointerID,
		Button:    PointerButtonPrimary,
		Position:  Point{X: 300, Y: 180},
	})
	if hc.win.pipeline.tree.arena.resolve(oldHostID) != nil {
		t.Fatal("expected skipPaint drainPendingFree to reclaim old host NodeID")
	}
	// Observe without flushing must still read committed immutable sem.tree snapshot ([node.oldA]), zero tear!
	obsSkip, errSkip := aw.Observe(false, corebridge.AgentCapMutate)
	if errSkip != nil || obsSkip.Rev != revBeforeSkip {
		t.Fatalf("skipPaint Observe = rev:%d err:%+v, want rev:%d", obsSkip.Rev, errSkip, revBeforeSkip)
	}
	if got := findAgentSnap(obsSkip.Tree, "host").Actions; !slices.Equal(got, []string{"node.oldA"}) {
		t.Fatalf("skipPaint Observe host.Actions = %v, want committed [node.oldA] (no cross-gen tear)", got)
	}

	// Settle commits new frame -> semHash reflects namedActions change -> rev bumps and actions become [node.new].
	hc.Settle()
	obsAfterSkip, _ := aw.Observe(false, corebridge.AgentCapMutate)
	if obsAfterSkip.Rev <= revBeforeSkip || !slices.Equal(findAgentSnap(obsAfterSkip.Tree, "host").Actions, []string{"node.new"}) {
		t.Fatalf("post-skipPaint settled Observe = rev:%d actions:%v, want >%d/[node.new]",
			obsAfterSkip.Rev, findAgentSnap(obsAfterSkip.Tree, "host").Actions, revBeforeSkip)
	}

	// 4. syncNodeInteract actionsChanged -> dirtySemantics: same-node swap (mode 2 -> 3) & remove last action (c.interact = nil, mode 3 -> 4).
	mode.Set(2)
	hc.Settle()
	revMode2 := aw.WaitState().SemRev
	mode.Set(3)
	hc.Settle()
	obsMode3, _ := aw.Observe(false, corebridge.AgentCapMutate)
	if obsMode3.Rev <= revMode2 || !slices.Equal(findAgentSnap(obsMode3.Tree, "host").Actions, []string{"node.oldA"}) {
		t.Fatalf("same-node action swap = rev:%d actions:%v, want >%d/[node.oldA]",
			obsMode3.Rev, findAgentSnap(obsMode3.Tree, "host").Actions, revMode2)
	}
	revMode3 := obsMode3.Rev
	mode.Set(4)
	hc.Settle()
	obsMode4, _ := aw.Observe(false, corebridge.AgentCapMutate)
	if obsMode4.Rev <= revMode3 || len(findAgentSnap(obsMode4.Tree, "host").Actions) != 0 {
		t.Fatalf("remove last action (c.interact=nil) = rev:%d actions:%v, want >%d/[]",
			obsMode4.Rev, findAgentSnap(obsMode4.Tree, "host").Actions, revMode3)
	}

	// 5. D3612 coverage for full redaction with namedActions, applySemNodeRedactionAndSecure,
	//    and P2-1 compareSemNodeFields (agent=0x%x & namedActions mismatch).
	privNoAct := &semNode{flags: semFlagPrivate, rare: &semNodeRare{minVal: 1}}
	if cloneRareForRedaction(privNoAct.rare, semHasRange) != nil {
		t.Fatal("cloneRareForRedaction without namedActions/level must return nil")
	}
	privWithAct := &semNode{flags: semFlagPrivate, rare: &semNodeRare{namedActions: []*actionMeta{actOldA.meta}}}
	if got := cloneRareForRedaction(privWithAct.rare, 0); got == nil || !slices.Equal(got.namedActions, []*actionMeta{actOldA.meta}) {
		t.Fatalf("cloneRareForRedaction with namedActions = %+v, want preserved namedActions", got)
	}
	redactedNode := &RenderNode{flags: flagRedacted}
	snRedacted := &semNode{rare: &semNodeRare{minVal: 2, namedActions: []*actionMeta{actOldA.meta}}}
	applySemNodeRedactionAndSecure(snRedacted, redactedNode)
	if snRedacted.rare == nil || !slices.Equal(snRedacted.rare.namedActions, []*actionMeta{actOldA.meta}) {
		t.Fatalf("applySemNodeRedactionAndSecure must preserve namedActions: %+v", snRedacted.rare)
	}
	snRedactedNoAct := &semNode{rare: &semNodeRare{minVal: 2}}
	applySemNodeRedactionAndSecure(snRedactedNoAct, redactedNode)
	if snRedactedNoAct.rare != nil {
		t.Fatalf("applySemNodeRedactionAndSecure without namedActions/level must clear rare: %+v", snRedactedNoAct.rare)
	}
	snInvalidOnly := &semNode{}
	applySemNodeNamedActions(snInvalidOnly, &RenderNode{
		cold: &nodeCold{interact: &interactCold{actionHandlers: []ActionHandler{{}}}},
	}, semAncCtx{})
	if snInvalidOnly.rare != nil {
		t.Fatalf("applySemNodeNamedActions with only invalid handlers must leave rare nil: %+v", snInvalidOnly.rare)
	}
	if !semNodeMatchesFullRedaction(snRedacted) {
		t.Fatal("semNodeMatchesFullRedaction must accept rare holding only namedActions")
	}
	if semNodeMatchesFullRedaction(&semNode{rare: &semNodeRare{}}) {
		t.Fatal("semNodeMatchesFullRedaction must reject empty non-nil rare without level or namedActions")
	}

	// compareSemNodeFields P2-1 agentMeta mismatch formatting & P1-2 namedActions mismatch.
	snA := &semNode{id: "n", agentMeta: 0x05, rare: &semNodeRare{namedActions: []*actionMeta{actOldA.meta}}}
	snB := &semNode{id: "n", agentMeta: 0x09, rare: &semNodeRare{namedActions: []*actionMeta{actOldA.meta}}}
	if err := compareSemNodeFields("n", snA, snB); err == nil || !strings.Contains(err.Error(), "agent=0x5") || !strings.Contains(err.Error(), "agent=0x9") {
		t.Fatalf("compareSemNodeFields agentMeta mismatch = %v, want agent=0x5 and agent=0x9", err)
	}
	snC := &semNode{id: "n", agentMeta: 0x05, rare: &semNodeRare{namedActions: []*actionMeta{actNew.meta}}}
	if err := compareSemNodeFields("n", snA, snC); err == nil || !strings.Contains(err.Error(), "namedActions mismatch") {
		t.Fatalf("compareSemNodeFields namedActions mismatch = %v, want namedActions mismatch", err)
	}
	if err := compareSemNodeFields("n", snA, &semNode{id: "n", agentMeta: 0x05, rare: &semNodeRare{namedActions: []*actionMeta{actOldA.meta}}}); err != nil {
		t.Fatalf("compareSemNodeFields identical namedActions = %v, want nil", err)
	}
}

func TestAgentQuiescenceAndPumpDrainPendingDeferredTimers(t *testing.T) {
	app := newInitializedApp()
	defer app.closeApp()
	app.SetAgentCapability(Mutate)

	labelState := NewState("initial")
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		App:         app,
		Width:       240,
		Height:      160,
		ManualClock: true,
		Root: Func(func(cx *Cx) Element {
			return WithSemantics(NewSemantics().Role(RoleButton).Label(labelState.Get(cx)).Build(),
				Div().ID("timer-target"),
			)
		}),
	})
	defer hc.Close()
	w := hc.win
	aw := w.agentWindow()
	if !w.isQuiescentForAgent() || !aw.WaitState().Stable {
		t.Fatalf("expected quiescent initial window, WaitState=%+v", aw.WaitState())
	}

	// 1. Overflow >512 internalTimerAnimSettle callbacks so 12 spill into off-heap pendingAnimSettles
	//    while the min-heap itself has no due timers left.
	t0 := w.currentNow()
	const extra = 12
	const total = maxInternalTimersPerTurn + extra
	var settleRan int
	for i := range total {
		idx := i
		w.timers.scheduleInternalTimerWithMeta(w, internalTimerAnimSettle, uint64(idx+1), t0, 0, 0, func(win *Window) {
			if win == nil {
				return
			}
			settleRan++
			if settleRan == total {
				labelState.Set("settled-all")
			}
		})
	}
	budgets := defaultTurnTimerBudgets()
	hitMask, _ := hc.win.pipeline.runFrameWithTimerBudget(&budgets, false)
	if hitMask&timerLimitInternal == 0 {
		t.Fatalf("Turn 1 hitMask = %#x, want timerLimitInternal", hitMask)
	}
	if settleRan != maxInternalTimersPerTurn {
		t.Fatalf("Turn 1 settleRan = %d, want %d", settleRan, maxInternalTimersPerTurn)
	}
	if w.hasDueTimersNow() {
		t.Fatal("expected min-heap hasDueTimersNow() == false after Turn 1 overflow")
	}
	if !w.hasPendingDeferredTimerWork() || !w.hasDueOrPendingTimerWork() {
		t.Fatal("expected off-heap pendingAnimSettles to report pending deferred timer work")
	}
	if w.isQuiescentForAgent() || aw.WaitState().Stable {
		t.Fatalf("off-heap pendingAnimSettles must keep window non-quiescent: WaitState=%+v", aw.WaitState())
	}
	if !w.hasWindowFramePendingForAgent(app.extPostQueueLen()) {
		t.Fatal("hasWindowFramePendingForAgent must return true while off-heap pendingAnimSettles is non-empty")
	}

	// Cooperative Agent pump drains all off-heap settles + flushes state update frame until Stable.
	pumped := 0
	for !aw.WaitState().Stable && pumped < 16 {
		if !hc.PumpAppOnce() {
			t.Fatalf("PumpAppOnce returned false before convergence (pumped=%d, settleRan=%d/%d, WaitState=%+v)",
				pumped, settleRan, total, aw.WaitState())
		}
		pumped++
	}
	if settleRan != total {
		t.Fatalf("post-pump settleRan = %d, want %d", settleRan, total)
	}
	if w.hasPendingDeferredTimerWork() || !w.isQuiescentForAgent() || !aw.WaitState().Stable {
		t.Fatalf("expected quiescent stable state after pump: pending=%v WaitState=%+v",
			w.hasPendingDeferredTimerWork(), aw.WaitState())
	}
	obs, obsErr := aw.Observe(true, corebridge.AgentCapRead)
	if obsErr != nil || findAgentSnap(obs.Tree, "timer-target").Label != "settled-all" {
		t.Fatalf("post-pump Observe = (%+v, %+v), want label=settled-all", obs, obsErr)
	}

	// 2. pendingMotionWake alone marks window non-quiescent & pending; with a due heap timer,
	//    pump drains pendingMotionWake first (hitMask==0) and then drains due heap timer in same turn.
	motionRan := 0
	heapRan := 0
	w.timers.pendingMotionWake = func(*Window) { motionRan++ }
	if w.hasDueTimersNow() || !w.hasPendingDeferredTimerWork() {
		t.Fatal("expected pendingMotionWake with empty heap")
	}
	if w.isQuiescentForAgent() || !w.hasWindowFramePendingForAgent(app.extPostQueueLen()) {
		t.Fatal("pendingMotionWake must report non-quiescent and frame-pending for Agent")
	}
	w.timers.scheduleInternalTimerWithMeta(w, internalTimerAnimSettle, 77777, t0, 0, 0, func(win *Window) {
		if win != nil {
			heapRan++
		}
	})
	if !hc.PumpAppOnce() {
		t.Fatal("PumpAppOnce must report progress for pendingMotionWake + due heap timer")
	}
	if motionRan != 1 || heapRan != 1 {
		t.Fatalf("after motion+heap pump: motionRan=%d heapRan=%d, want 1/1", motionRan, heapRan)
	}
	if !w.isQuiescentForAgent() || !aw.WaitState().Stable {
		t.Fatalf("expected quiescent state after motion+heap pump, WaitState=%+v", aw.WaitState())
	}

	// 3. When pendingAnimSettles exhausts internal budget (hitMask!=0), pump skips drainDueTimers in Turn 1
	//    and finishes remaining deferred + heap timer in Turn 2.
	const overflowTotal = maxInternalTimersPerTurn + 4
	overflowRan := 0
	for i := range overflowTotal {
		w.timers.pendingAnimSettles = append(w.timers.pendingAnimSettles, internalTimerEntry{
			kind: internalTimerAnimSettle,
			key:  uint64(90000 + i),
			fn:   func(win *Window) { overflowRan++ },
		})
	}
	deferredHeapRan := 0
	w.timers.scheduleInternalTimerWithMeta(w, internalTimerAnimSettle, 88888, t0, 0, 0, func(win *Window) {
		if win != nil {
			deferredHeapRan++
		}
	})
	if !hc.PumpAppOnce() {
		t.Fatal("Turn 1 overflow PumpAppOnce must report progress")
	}
	if overflowRan != maxInternalTimersPerTurn || deferredHeapRan != 0 {
		t.Fatalf("Turn 1 overflow must stop before drainDueTimers: overflowRan=%d deferredHeapRan=%d", overflowRan, deferredHeapRan)
	}
	if w.isQuiescentForAgent() {
		t.Fatal("window must remain non-quiescent after Turn 1 budget limit")
	}
	if !hc.PumpAppOnce() {
		t.Fatal("Turn 2 overflow PumpAppOnce must report progress")
	}
	if overflowRan != overflowTotal || deferredHeapRan != 1 {
		t.Fatalf("Turn 2 overflow must drain rest + due heap timer: overflowRan=%d/%d deferredHeapRan=%d",
			overflowRan, overflowTotal, deferredHeapRan)
	}
	if !w.isQuiescentForAgent() || !aw.WaitState().Stable {
		t.Fatalf("expected quiescent state after Turn 2 overflow pump, WaitState=%+v", aw.WaitState())
	}
}

func TestPrePONRStepPanicPreservesSemDirtyAfterRestore(t *testing.T) {
	app := newInitializedApp()
	defer app.closeApp()
	app.SetAgentCapability(Mutate)

	labelState := NewState("v0")
	rootEl := Func(func(cx *Cx) Element {
		return WithSemantics(NewSemantics().Role(RoleButton).Label(labelState.Get(cx)).Build(),
			Div().ID("ponr-target"),
		)
	})
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		App:    app,
		Width:  200,
		Height: 120,
		Root:   rootEl,
	})
	defer hc.Close()
	pipe := hc.win.pipeline
	aw := hc.win.agentWindow()

	if pipe.tree.sem.dirty {
		t.Fatal("expected initial committed frame to clear sem.dirty")
	}

	runCase := func(name string, targetStep int, nextLabel string, runFrame func()) {
		t.Helper()
		prevSt := aw.WaitState()
		if pipe.tree.sem.dirty {
			t.Fatalf("%s expected clean sem.dirty before panic injection", name)
		}
		labelState.Set(nextLabel)
		injected := false
		pipe.beforePublishStepHook = func(step int) {
			if step == targetStep {
				injected = true
				panic("pre-PONR injected panic")
			}
		}
		panicked := false
		func() {
			defer func() {
				if recover() != nil {
					panicked = true
				}
			}()
			runFrame()
		}()
		pipe.beforePublishStepHook = nil

		if !injected || !panicked {
			t.Fatalf("%s expected step %d panic: injected=%v panicked=%v", name, targetStep, injected, panicked)
		}
		if !pipe.tree.sem.dirty {
			t.Fatalf("%s pre-PONR step %d panic must preserve tree.sem.dirty == true after unwind", name, targetStep)
		}
		if pipe.tree.sem.preCommitTree != nil {
			t.Fatalf("%s expected preCommitTree == nil after pre-PONR unwind", name)
		}
		stAfter := aw.WaitState()
		if stAfter.PresentedGen != prevSt.PresentedGen || stAfter.SemRev != prevSt.SemRev {
			t.Fatalf("%s WaitState mutated across pre-PONR unwind: got %+v, want PresentedGen=%d SemRev=%d",
				name, stAfter, prevSt.PresentedGen, prevSt.SemRev)
		}
		// Recovery frame through the same pipeline path re-exports and commits cleanly.
		runFrame()
		obs, err := aw.Observe(true, corebridge.AgentCapRead)
		if err != nil || pipe.tree.sem.dirty || findAgentSnap(obs.Tree, "ponr-target").Label != nextLabel {
			t.Fatalf("%s recovery frame failed: dirty=%v obs=%+v err=%+v wantLabel=%q",
				name, pipe.tree.sem.dirty, obs, err, nextLabel)
		}
	}

	runCase("executeFramePipeline_step3", 3, "exec-step3", func() { hc.Frame() })
	runCase("executeFramePipeline_step4", 4, "exec-step4", func() { hc.Frame() })
	runCase("runSyncFrameBody_step3", 3, "sync-step3", func() { pipe.runSyncFrame(rootEl, 200, 120, 1) })
	runCase("runSyncFrameBody_step4", 4, "sync-step4", func() { pipe.runSyncFrame(rootEl, 200, 120, 1) })

	// Direct invariant check on restorePublishSnapshot: preserves s.dirty == true set by unwindPresentFailure
	// even when snap.dirty == false and exported == false.
	var sem semExportState
	snapClean := sem.capturePublishSnapshot()
	sem.dirty = true
	sem.restorePublishSnapshot(snapClean)
	if !sem.dirty {
		t.Fatal("restorePublishSnapshot must OR-preserve s.dirty == true when snap.dirty and exported are false")
	}
	sem.dirty = false
	sem.restorePublishSnapshot(snapClean)
	if sem.dirty {
		t.Fatal("restorePublishSnapshot must keep s.dirty == false when s.dirty, snap.dirty, and exported are all false")
	}
}

type realAgentResolveHook struct {
	stableResolves int
	onResolve      func(any)
}

func (h *realAgentResolveHook) OnWindowAdded(any)   {}
func (h *realAgentResolveHook) OnWindowRemoved(any) {}
func (h *realAgentResolveHook) OnAppClosing()       {}
func (h *realAgentResolveHook) OnResolveWaiters(w any) {
	if h.onResolve != nil {
		h.onResolve(w)
	}
	if aw, ok := w.(corebridge.AgentWindow); ok && aw.WaitState().Stable {
		h.stableResolves++
	}
}

func TestAgentRealWindowFlushPresentsAndHostBusyGuard(t *testing.T) {
	runRealHost := func(t *testing.T, body func(a *App, plat *fakeRealPlatform, gpuBE *fakeGPUBackend, fw *fakeRealWindow, surf *fakeRenderSurface, w *Window, label *State[string])) {
		t.Helper()
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		app := newInitializedApp()
		app.SetAgentCapability(Mutate)
		label := NewState("v1")
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w, werr := a.OpenWindow(WindowOptions{
				Title:  "RealAgent",
				Width:  240,
				Height: 160,
			}, Func(func(cx *Cx) Element {
				lbl := label.Get(cx)
				return WithSemantics(NewSemantics().Role(RoleButton).Label(lbl).OnActivate(func(*Cx) {
					label.Set("activated")
				}).Build(), Div().ID("real-btn").Child(Text(lbl)))
			}))
			if werr != nil {
				t.Fatalf("OpenWindow: %v", werr)
			}
			fw := plat.windows[0]
			surf := gpuBE.surfaces[0]
			fw.h.Frame(platform.FrameInfo{})
			if w.pipeline.counters.Paints != 1 || surf.renderCnt != 1 || w.host.seenPaints != 1 {
				t.Fatalf("initial frame mismatch: paints=%d renders=%d seen=%d",
					w.pipeline.counters.Paints, surf.renderCnt, w.host.seenPaints)
			}
			body(a, plat, gpuBE, fw, surf, w, label)
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	}

	t.Run("NoAgentBaselineStateChangePresents", func(t *testing.T) {
		runRealHost(t, func(_ *App, _ *fakeRealPlatform, _ *fakeGPUBackend, fw *fakeRealWindow, surf *fakeRenderSurface, w *Window, label *State[string]) {
			label.Set("v2")
			fw.h.Frame(platform.FrameInfo{})
			if w.pipeline.counters.Paints != 2 || surf.renderCnt != 2 || w.host.seenPaints != 2 || w.host.presentDirty != 0 {
				t.Fatalf("baseline state change present mismatch: paints=%d renders=%d seen=%d dirty=%#x",
					w.pipeline.counters.Paints, surf.renderCnt, w.host.seenPaints, w.host.presentDirty)
			}
		})
	})

	t.Run("AgentObserveFlushThenNativeFramePresents", func(t *testing.T) {
		runRealHost(t, func(_ *App, _ *fakeRealPlatform, _ *fakeGPUBackend, fw *fakeRealWindow, surf *fakeRenderSurface, w *Window, label *State[string]) {
			aw := w.agentWindow()
			label.Set("v2")
			// Simulate no pending native frame request before Agent flush to prove
			// flushDiscreteInputForAgent actively marks presentDirtyFrame and wakes host.
			w.host.frameRequested = false
			reqBefore := fw.requestFrameCnt

			aw.FlushDiscreteInput()
			obs, obsErr := aw.Observe(true, corebridge.AgentCapRead)
			if obsErr != nil || findAgentSnap(obs.Tree, "real-btn").Label != "v2" {
				t.Fatalf("Observe after flush = (%+v, %+v), want label=v2", obs, obsErr)
			}
			if w.pipeline.counters.Paints != 2 || surf.renderCnt != 1 || w.host.seenPaints != 1 {
				t.Fatalf("post-flush pre-frame mismatch: paints=%d renders=%d seen=%d",
					w.pipeline.counters.Paints, surf.renderCnt, w.host.seenPaints)
			}
			if w.host.presentDirty&presentDirtyFrame == 0 || fw.requestFrameCnt <= reqBefore {
				t.Fatalf("flushDiscreteInputForAgent must mark presentDirtyFrame and request frame: dirty=%#x req=%d->%d",
					w.host.presentDirty, reqBefore, fw.requestFrameCnt)
			}

			// Native Frame arrives after Agent already cleared dirty bits: core paints stay 2, GPU renders +1.
			fw.h.Frame(platform.FrameInfo{})
			if w.pipeline.counters.Paints != 2 || surf.renderCnt != 2 || w.host.seenPaints != 2 || w.host.presentDirty != 0 {
				t.Fatalf("post-observe native frame mismatch: paints=%d renders=%d seen=%d dirty=%#x",
					w.pipeline.counters.Paints, surf.renderCnt, w.host.seenPaints, w.host.presentDirty)
			}

			// Subsequent clean native Frame must NOT redundantly present.
			fw.h.Frame(platform.FrameInfo{})
			if surf.renderCnt != 2 {
				t.Fatalf("clean follow-up Frame must not re-render: renders=%d, want 2", surf.renderCnt)
			}
		})
	})

	t.Run("AgentActStaleFlushThenNativeFramePresents", func(t *testing.T) {
		runRealHost(t, func(_ *App, _ *fakeRealPlatform, _ *fakeGPUBackend, fw *fakeRealWindow, surf *fakeRenderSurface, w *Window, label *State[string]) {
			aw := w.agentWindow()
			oldRev := aw.WaitState().SemRev
			label.Set("v2-stale")
			w.host.frameRequested = false
			reqBefore := fw.requestFrameCnt

			res := aw.Act(corebridge.AgentActRequest{
				Rev:        oldRev,
				Target:     "real-btn",
				Op:         "activate",
				GrantedCap: corebridge.AgentCapMutate,
			})
			if res.Err == nil || res.Err.Code != corebridge.AgentErrStale {
				t.Fatalf("stale Act result = %+v, want ErrStale", res)
			}
			if w.pipeline.counters.Paints != 2 || surf.renderCnt != 1 || w.host.presentDirty&presentDirtyFrame == 0 || fw.requestFrameCnt <= reqBefore {
				t.Fatalf("post-stale-act state mismatch: paints=%d renders=%d dirty=%#x req=%d->%d",
					w.pipeline.counters.Paints, surf.renderCnt, w.host.presentDirty, reqBefore, fw.requestFrameCnt)
			}

			fw.h.Frame(platform.FrameInfo{})
			if w.pipeline.counters.Paints != 2 || surf.renderCnt != 2 || w.host.seenPaints != 2 || w.host.presentDirty != 0 {
				t.Fatalf("post-stale-act native frame mismatch: paints=%d renders=%d seen=%d dirty=%#x",
					w.pipeline.counters.Paints, surf.renderCnt, w.host.seenPaints, w.host.presentDirty)
			}
		})
	})

	t.Run("SurfaceOpDepthAndHostBusyGuardAndSafepointResolve", func(t *testing.T) {
		runRealHost(t, func(a *App, _ *fakeRealPlatform, _ *fakeGPUBackend, fw *fakeRealWindow, surf *fakeRenderSurface, w *Window, label *State[string]) {
			aw := w.agentWindow()
			hook := &realAgentResolveHook{}
			detach, herr := corebridge.AppBridge(a).AttachAgentHook(hook)
			if herr != nil {
				t.Fatalf("AttachAgentHook: %v", herr)
			}
			defer detach()

			// 1. Direct surfaceOpDepth > 0 makes isBusyForAgent() == true and blocks FlushDiscreteInput.
			label.Set("pending-while-surface-op")
			paintsBefore := w.pipeline.counters.Paints
			w.host.surfaceOpDepth = 1
			if !w.isBusyForAgent() || w.isQuiescentForAgent() {
				t.Fatal("surfaceOpDepth > 0 must report isBusyForAgent()==true and isQuiescentForAgent()==false")
			}
			aw.FlushDiscreteInput()
			if w.pipeline.counters.Paints != paintsBefore {
				t.Fatalf("FlushDiscreteInput must not run while surfaceOpDepth > 0: paints=%d->%d",
					paintsBefore, w.pipeline.counters.Paints)
			}
			w.host.surfaceOpDepth = 0
			if w.isBusyForAgent() {
				t.Fatal("clearing surfaceOpDepth must clear isBusyForAgent()")
			}
			// Drain the pending label change so window is quiescent before testing host callback safepoint wakes.
			fw.h.Frame(platform.FrameInfo{})
			if !w.isQuiescentForAgent() {
				t.Fatal("expected quiescent window before OnCloseRequest safepoint test")
			}

			// 2. Real host callback scope (OnCloseRequest -> runHostCallbackScope) & real non-frame tx
			//    (FocusChanged -> runTx) mark App/Window busy for Agent and notify waiters upon normal exit.
			var sawBusyInCloseReq bool
			w.meta.onCloseRequest = func(*Cx) bool {
				sawBusyInCloseReq = a.isEngineOrPhaseBusyForAgent() && w.isBusyForAgent() && !w.isQuiescentForAgent()
				return false
			}
			resolvesBeforeCloseReq := hook.stableResolves
			if fw.h.CloseRequested() {
				t.Fatal("OnCloseRequest returned false, expected CloseRequested()==false")
			}
			w.meta.onCloseRequest = nil
			if !sawBusyInCloseReq {
				t.Fatal("OnCloseRequest (runHostCallbackScope) must mark App/Window busy for Agent")
			}
			if a.isEngineOrPhaseBusyForAgent() || w.isBusyForAgent() {
				t.Fatal("exiting OnCloseRequest must clear Agent busy state")
			}
			if hook.stableResolves <= resolvesBeforeCloseReq {
				t.Fatalf("exiting OnCloseRequest safepoint must notify waiters: resolves=%d->%d",
					resolvesBeforeCloseReq, hook.stableResolves)
			}

			var sawBusyInFocusTx bool
			w.meta.onActiveChange = func(*Cx, bool) {
				sawBusyInFocusTx = a.isEngineOrPhaseBusyForAgent() && w.isBusyForAgent()
			}
			resolvesBeforeFocus := hook.stableResolves
			fw.h.FocusChanged(true)
			w.meta.onActiveChange = nil
			if !sawBusyInFocusTx || w.isBusyForAgent() || hook.stableResolves <= resolvesBeforeFocus {
				t.Fatalf("FocusChanged (runTx) busy/safepoint mismatch: sawBusy=%v busyAfter=%v resolves=%d->%d",
					sawBusyInFocusTx, w.isBusyForAgent(), resolvesBeforeFocus, hook.stableResolves)
			}

			// 3. During native Frame's GPU surface.Render (realFrameActive, surfaceOpDepth==1, gpuOpDepth==1):
			//    isBusyForAgent()==true blocks reentrant flush, and exiting finishFrameTx notifies
			//    OnResolveWaiters with Stable==true at the top-level safepoint.
			label.Set("trigger-render-callback")
			var sawBusyInRender bool
			var flushBlockedInRender bool
			surf.onRender = func(_ *scene.Scene, _ scene.GlyphRasterizer) error {
				sawBusyInRender = w.isBusyForAgent() && a.isEngineOrPhaseBusyForAgent() && !w.isQuiescentForAgent()
				label.Set("dirty-inside-render")
				pBefore := w.pipeline.counters.Paints
				aw.FlushDiscreteInput()
				flushBlockedInRender = w.pipeline.counters.Paints == pBefore
				return nil
			}
			fw.h.Frame(platform.FrameInfo{})
			surf.onRender = nil
			if !sawBusyInRender || !flushBlockedInRender {
				t.Fatalf("in-render busy guard failed: sawBusy=%v flushBlocked=%v", sawBusyInRender, flushBlockedInRender)
			}

			// Follow-up frame drains dirty-inside-render cleanly and fires Stable safepoint resolve.
			resolvesBefore := hook.stableResolves
			fw.h.Frame(platform.FrameInfo{})
			if w.isBusyForAgent() || !w.isQuiescentForAgent() || !aw.WaitState().Stable {
				t.Fatalf("post-frame safepoint must be quiescent/stable: busy=%v WaitState=%+v",
					w.isBusyForAgent(), aw.WaitState())
			}
			if hook.stableResolves <= resolvesBefore {
				t.Fatalf("expected finishFrameTx safepoint to notify OnResolveWaiters with Stable==true: resolves=%d->%d",
					resolvesBefore, hook.stableResolves)
			}
		})
	})

	t.Run("AppPostDrainedInFrameSingleWindow", func(t *testing.T) {
		runRealHost(t, func(a *App, _ *fakeRealPlatform, _ *fakeGPUBackend, fw *fakeRealWindow, surf *fakeRenderSurface, w *Window, _ *State[string]) {
			aw := w.agentWindow()
			pingAct := NewAction("app.ping", Interact)
			a.RegisterActions(pingAct)
			pingRuns := 0
			a.On(pingAct.Handle(func(*Cx) error {
				pingRuns++
				return nil
			}))

			rev0 := aw.WaitState().SemRev
			var actRes corebridge.AgentExecResult
			var obsSnap corebridge.AgentObserveSnapshot
			var obsErr *corebridge.AgentError
			var invRes corebridge.AgentExecResult
			var postRan bool

			if !a.Post(func() {
				postRan = true
				actRes = aw.Act(corebridge.AgentActRequest{
					Rev:        rev0,
					Target:     "real-btn",
					Op:         "activate",
					GrantedCap: corebridge.AgentCapMutate,
				})
				aw.FlushDiscreteInput()
				obsSnap, obsErr = aw.Observe(true, corebridge.AgentCapRead)
				invRes = corebridge.AppBridge(a).(corebridge.AgentRuntime).AgentInvokeApp("app.ping", nil, json.Unmarshal)
			}) {
				t.Fatal("App.Post rejected")
			}

			// Do NOT run pump; trigger native Frame directly so handleFrame -> realFramePreDrain -> drainAppWork
			// executes the Agent RPCs, then transitions to realFrameActive and presents in the SAME frame.
			reqBefore := fw.requestFrameCnt
			fw.h.Frame(platform.FrameInfo{})

			if !postRan {
				t.Fatal("App.Post callback did not drain during handleFrame")
			}
			if actRes.Err != nil || !actRes.Executed {
				t.Fatalf("Act in handleFrame pre-drain failed: %+v", actRes)
			}
			if obsErr != nil || findAgentSnap(obsSnap.Tree, "real-btn").Label != "activated" {
				t.Fatalf("Observe in handleFrame pre-drain = (%+v, %+v), want label=activated", obsSnap, obsErr)
			}
			if invRes.Err != nil || !invRes.Executed || pingRuns != 1 {
				t.Fatalf("AgentInvokeApp in handleFrame pre-drain = %+v runs=%d, want OK/1", invRes, pingRuns)
			}
			if w.pipeline.counters.Paints != 2 || surf.renderCnt != 2 || w.host.seenPaints != 2 || w.host.presentDirty != 0 {
				t.Fatalf("single-pass present mismatch: paints=%d renders=%d seen=%d dirty=%#x",
					w.pipeline.counters.Paints, surf.renderCnt, w.host.seenPaints, w.host.presentDirty)
			}
			if fw.requestFrameCnt != reqBefore {
				t.Fatalf("same-frame present must not emit redundant RequestFrame: req=%d->%d",
					reqBefore, fw.requestFrameCnt)
			}
		})
	})

	t.Run("AppPostDrainedInFrameMultiWindowCrossWindow", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		app := newInitializedApp()
		app.SetAgentCapability(Mutate)
		labelB := NewState("b-v1")

		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			wA, errA := a.OpenWindow(WindowOptions{Title: "WinA", Width: 200, Height: 120}, Div().ID("a-root").Child(Text("A")))
			if errA != nil {
				t.Fatalf("OpenWindow A: %v", errA)
			}
			wB, errB := a.OpenWindow(WindowOptions{Title: "WinB", Width: 200, Height: 120}, Func(func(cx *Cx) Element {
				lbl := labelB.Get(cx)
				return WithSemantics(NewSemantics().Role(RoleButton).Label(lbl).OnActivate(func(*Cx) {
					labelB.Set("b-activated")
				}).Build(), Div().ID("b-btn").Child(Text(lbl)))
			}))
			if errB != nil {
				t.Fatalf("OpenWindow B: %v", errB)
			}
			fwA, fwB := plat.windows[0], plat.windows[1]
			surfB := gpuBE.surfaces[1]
			fwA.h.Frame(platform.FrameInfo{})
			fwB.h.Frame(platform.FrameInfo{})

			awB := wB.agentWindow()
			revB := awB.WaitState().SemRev
			var actB corebridge.AgentExecResult
			var obsB corebridge.AgentObserveSnapshot
			var obsBErr *corebridge.AgentError
			if !a.Post(func() {
				actB = awB.Act(corebridge.AgentActRequest{
					Rev:        revB,
					Target:     "b-btn",
					Op:         "activate",
					GrantedCap: corebridge.AgentCapMutate,
				})
				awB.FlushDiscreteInput()
				obsB, obsBErr = awB.Observe(true, corebridge.AgentCapRead)
			}) {
				t.Fatal("App.Post rejected")
			}

			// Trigger Frame on Window A only: must drain Window B's Agent RPC without false cross-window busy.
			fwA.h.Frame(platform.FrameInfo{})
			if actB.Err != nil || !actB.Executed {
				t.Fatalf("cross-window Act on B during A.Frame failed: %+v", actB)
			}
			if obsBErr != nil || findAgentSnap(obsB.Tree, "b-btn").Label != "b-activated" {
				t.Fatalf("cross-window Observe on B = (%+v, %+v), want b-activated", obsB, obsBErr)
			}
			if wB.host.presentDirty&presentDirtyFrame == 0 {
				t.Fatal("cross-window flush on B must mark B presentDirtyFrame")
			}

			// Window B's subsequent Frame presents the flushed scene to B's GPU surface.
			fwB.h.Frame(platform.FrameInfo{})
			if surfB.renderCnt != 2 || wB.host.seenPaints != wB.pipeline.counters.Paints || wB.host.presentDirty != 0 {
				t.Fatalf("Window B present mismatch: renders=%d seen=%d paints=%d dirty=%#x",
					surfB.renderCnt, wB.host.seenPaints, wB.pipeline.counters.Paints, wB.host.presentDirty)
			}
			_ = wA
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("WaitAfterRevNonQuiescentNotLostDuringRealFrameActive", func(t *testing.T) {
		runRealHost(t, func(a *App, _ *fakeRealPlatform, _ *fakeGPUBackend, fw *fakeRealWindow, surf *fakeRenderSurface, w *Window, label *State[string]) {
			aw := w.agentWindow()
			rev0 := aw.WaitState().SemRev
			var resolveEvents []corebridge.AgentWindowWaitState
			hook := &realAgentResolveHook{
				onResolve: func(raw any) {
					if winH, ok := raw.(corebridge.AgentWindow); ok {
						resolveEvents = append(resolveEvents, winH.WaitState())
					}
				},
			}
			detach, herr := corebridge.AppBridge(a).AttachAgentHook(hook)
			if herr != nil {
				t.Fatalf("AttachAgentHook: %v", herr)
			}
			defer detach()

			label.Set("v2-after-rev")
			var commitPreservedDuringRender bool
			var resolvesDuringRender int
			surf.onRender = func(_ *scene.Scene, _ scene.GlyphRasterizer) error {
				// p.runFrame() already finished and called flushDirtyCursors() -> notifyResolveWaitersIfIdle,
				// but realFrameActive busy guard must prevent early consumption of lastNotifiedCommitSeq!
				commitPreservedDuringRender = w.lastCommitSeq > w.lastNotifiedCommitSeq
				resolvesDuringRender = len(resolveEvents)
				// Keep window non-quiescent across finishFrameTx exit so only hasNewCommit can wake waiter.
				w.pendingInsets = &WindowInsets{SafeArea: EdgeInsets{Top: 8}}
				return nil
			}
			fw.h.Frame(platform.FrameInfo{})
			surf.onRender = nil

			if !commitPreservedDuringRender {
				t.Fatal("lastNotifiedCommitSeq was prematurely consumed during realFrameActive before GPU present")
			}
			if resolvesDuringRender != 0 {
				t.Fatalf("OnResolveWaiters fired %d times during realFrameActive, want 0", resolvesDuringRender)
			}
			if len(resolveEvents) != 1 {
				t.Fatalf("post-finishFrameTx OnResolveWaiters count = %d, want 1", len(resolveEvents))
			}
			st := resolveEvents[0]
			if st.WaiterGated || st.Stable || st.SemRev <= rev0 {
				t.Fatalf("non-quiescent after_rev waiter wake state = %+v, want WaiterGated=false Stable=false SemRev>%d",
					st, rev0)
			}
			if w.lastNotifiedCommitSeq != w.lastCommitSeq {
				t.Fatalf("lastNotifiedCommitSeq=%d != lastCommitSeq=%d after safepoint wake",
					w.lastNotifiedCommitSeq, w.lastCommitSeq)
			}
			w.pendingInsets = nil
		})
	})

	t.Run("OnClosedSiblingBusyIsolationAndPreDrainAbortSafepoint", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		app := newInitializedApp()
		app.SetQuitOnLastWindowClosed(false)

		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			var sawSiblingBusyInOnClosed bool
			var sawAppBusyInOnClosed bool
			var w2 *Window

			w1, err1 := a.OpenWindow(WindowOptions{
				Title:  "W1",
				Width:  200,
				Height: 120,
				OnClosed: func() {
					sawSiblingBusyInOnClosed = w2.isBusyForAgent()
					sawAppBusyInOnClosed = a.isEngineOrPhaseBusyForAgent()
				},
			}, Div().ID("w1").Child(Text("1")))
			if err1 != nil {
				t.Fatalf("OpenWindow W1: %v", err1)
			}
			var err2 error
			w2, err2 = a.OpenWindow(WindowOptions{
				Title:  "W2",
				Width:  200,
				Height: 120,
			}, Div().ID("w2").Child(Text("2")))
			if err2 != nil {
				t.Fatalf("OpenWindow W2: %v", err2)
			}
			fw1, fw2 := plat.windows[0], plat.windows[1]
			fw1.h.Frame(platform.FrameInfo{})
			fw2.h.Frame(platform.FrameInfo{})

			var postFinishFrameResolves int
			var totalResolves int
			hook := &realAgentResolveHook{
				onResolve: func(any) {
					totalResolves++
					if w1.host.framePhase == realFrameIdle {
						postFinishFrameResolves++
					}
				},
			}
			detach, herr := corebridge.AppBridge(a).AttachAgentHook(hook)
			if herr != nil {
				t.Fatalf("AttachAgentHook: %v", herr)
			}
			defer detach()

			// Panic unwind inside runTx (FocusChanged -> OnActiveChange) must leave agentBusyDepth == 0
			// and MUST NOT trigger OnResolveWaiters.
			resolvesBeforePanic := totalResolves
			w2.meta.onActiveChange = func(*Cx, bool) { panic("focus-tx-boom") }
			func() {
				defer func() { _ = recover() }()
				fw2.h.FocusChanged(true)
			}()
			w2.meta.onActiveChange = nil
			h := a.host.Load()
			if h.agentBusyDepth != 0 || w2.isBusyForAgent() || totalResolves != resolvesBeforePanic {
				t.Fatalf("panic unwind in runTx mismatch: depth=%d busy=%v resolves=%d->%d",
					h.agentBusyDepth, w2.isBusyForAgent(), resolvesBeforePanic, totalResolves)
			}

			// Close W1 inside App.Post drained during W1's handleFrame pre-drain:
			// exercises closeNativeAndCore + handleClosed + OnClosed sibling isolation AND
			// isolates finishFrameTx's prevPhase == realFramePreDrain safepoint wake
			// (which fires only after framePhase resets to realFrameIdle, distinct from drainExternalPostsOnce).
			postFinishFrameResolves = 0
			if !a.Post(func() { w1.Close() }) {
				t.Fatal("App.Post close W1 rejected")
			}
			fw1.h.Frame(platform.FrameInfo{})

			if !sawSiblingBusyInOnClosed || !sawAppBusyInOnClosed {
				t.Fatalf("OnClosed sibling isolation failed: siblingBusy=%v appBusy=%v",
					sawSiblingBusyInOnClosed, sawAppBusyInOnClosed)
			}
			if h.agentBusyDepth != 0 || w2.isBusyForAgent() || a.isEngineOrPhaseBusyForAgent() {
				t.Fatalf("post-close sibling/App must be idle: depth=%d w2Busy=%v appBusy=%v",
					h.agentBusyDepth, w2.isBusyForAgent(), a.isEngineOrPhaseBusyForAgent())
			}
			if postFinishFrameResolves != 1 {
				t.Fatalf("finishFrameTx pre-drain abort safepoint wake count = %d, want 1", postFinishFrameResolves)
			}

			// Verify handleFatalGPUError wraps ShowFatalMessage with enterAgentBusy/leaveAgentBusy(false)
			// and fails closed via terminalQuitFatal.
			var sawBusyInFatal bool
			plat.onShowFatal = func(_, _ string) {
				sawBusyInFatal = a.isEngineOrPhaseBusyForAgent() && w2.isBusyForAgent()
			}
			h.handleFatalGPUError(errors.New("synthetic fatal gpu"))
			if !sawBusyInFatal || h.agentBusyDepth != 0 || !a.isEngineOrPhaseBusyForAgent() {
				t.Fatalf("fatal GPU error busy state mismatch: inFatal=%v depth=%d afterFatal=%v",
					sawBusyInFatal, h.agentBusyDepth, a.isEngineOrPhaseBusyForAgent())
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("HiddenAndOccludedFlushRetainsPresentDirtyUntilVisibleFrame", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		app := newInitializedApp()
		app.SetAgentCapability(Mutate)
		label := NewState("v1")
		var fw *fakeRealWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw = &fakeRealWindow{
				plat:   plat,
				opts:   opts,
				h:      h,
				width:  opts.Width,
				height: opts.Height,
				scale:  1,
				bufW:   int(opts.Width),
				bufH:   int(opts.Height),
			}
			return fakeRealWindowExtended{fw}, nil
		}
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w, werr := a.OpenWindow(WindowOptions{
				Title:  "OccludedAgent",
				Width:  240,
				Height: 160,
			}, Func(func(cx *Cx) Element {
				lbl := label.Get(cx)
				return WithSemantics(NewSemantics().Role(RoleButton).Label(lbl).Build(), Div().ID("occ-btn").Child(Text(lbl)))
			}))
			if werr != nil {
				t.Fatalf("OpenWindow: %v", werr)
			}
			surf := gpuBE.surfaces[0]
			fw.h.Frame(platform.FrameInfo{})
			if w.pipeline.counters.Paints != 1 || surf.renderCnt != 1 || w.host.seenPaints != 1 {
				t.Fatalf("initial frame mismatch: paints=%d renders=%d seen=%d",
					w.pipeline.counters.Paints, surf.renderCnt, w.host.seenPaints)
			}
			aw := w.agentWindow()

			// 1. Occluded window: Agent flush paints, Frame updates seenPaints without GPU render and keeps presentDirtyFrame.
			fw.occluded = true
			label.Set("occluded-v2")
			aw.FlushDiscreteInput()
			fw.h.Frame(platform.FrameInfo{})
			if w.pipeline.counters.Paints != 2 || w.host.seenPaints != 2 || surf.renderCnt != 1 || w.host.presentDirty&presentDirtyFrame == 0 {
				t.Fatalf("occluded flush/frame mismatch: paints=%d seen=%d renders=%d dirty=%#x",
					w.pipeline.counters.Paints, w.host.seenPaints, surf.renderCnt, w.host.presentDirty)
			}

			// 2. Hidden window: visibility false -> true triggers RequestFrame and next Frame presents.
			fw.occluded = false
			fw.h.VisibilityChanged(false)
			label.Set("hidden-v3")
			aw.FlushDiscreteInput()
			fw.h.Frame(platform.FrameInfo{})
			if w.pipeline.counters.Paints != 3 || w.host.seenPaints != 3 || surf.renderCnt != 1 || w.host.presentDirty&presentDirtyFrame == 0 {
				t.Fatalf("hidden flush/frame mismatch: paints=%d seen=%d renders=%d dirty=%#x",
					w.pipeline.counters.Paints, w.host.seenPaints, surf.renderCnt, w.host.presentDirty)
			}

			w.host.frameRequested = false
			reqBeforeVis := fw.requestFrameCnt
			fw.h.VisibilityChanged(true)
			if fw.requestFrameCnt <= reqBeforeVis {
				t.Fatalf("VisibilityChanged(true) with retained presentDirtyFrame must request frame: %d->%d",
					reqBeforeVis, fw.requestFrameCnt)
			}
			fw.h.Frame(platform.FrameInfo{})
			if surf.renderCnt != 2 || w.host.presentDirty != 0 {
				t.Fatalf("restored visible frame did not present: renders=%d dirty=%#x",
					surf.renderCnt, w.host.presentDirty)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("ConsecutiveFlushesAndCloseDuringFlush", func(t *testing.T) {
		runRealHost(t, func(a *App, _ *fakeRealPlatform, _ *fakeGPUBackend, fw *fakeRealWindow, surf *fakeRenderSurface, w *Window, label *State[string]) {
			aw := w.agentWindow()
			for _, v := range []string{"c1", "c2", "c3"} {
				label.Set(v)
				aw.FlushDiscreteInput()
			}
			if w.pipeline.counters.Paints != 4 || surf.renderCnt != 1 || w.host.presentDirty&presentDirtyFrame == 0 {
				t.Fatalf("after 3 consecutive flushes: paints=%d renders=%d dirty=%#x",
					w.pipeline.counters.Paints, surf.renderCnt, w.host.presentDirty)
			}
			fw.h.Frame(platform.FrameInfo{})
			if surf.renderCnt != 2 || w.host.seenPaints != 4 || w.host.presentDirty != 0 {
				t.Fatalf("single Frame after 3 flushes mismatch: renders=%d seen=%d dirty=%#x",
					surf.renderCnt, w.host.seenPaints, w.host.presentDirty)
			}

			// Window closed during flush via queued Post: must exit cleanly without requesting a frame.
			reqBeforeClose := fw.requestFrameCnt
			a.post(func() { w.Close() })
			aw.FlushDiscreteInput()
			if !w.closed || fw.requestFrameCnt != reqBeforeClose {
				t.Fatalf("close during flush mismatch: closed=%v req=%d->%d",
					w.closed, reqBeforeClose, fw.requestFrameCnt)
			}
		})
	})

	t.Run("ExtDrainingSuppressesIntermediateSafepointNotify", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		app := newInitializedApp()
		app.SetQuitOnLastWindowClosed(false)
		label1 := NewState("init")

		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w1, err1 := a.OpenWindow(WindowOptions{Title: "W1", Width: 200, Height: 120}, Func(func(cx *Cx) Element {
				lbl := label1.Get(cx)
				return WithSemantics(NewSemantics().Role(RoleButton).Label(lbl).Build(), Div().ID("w1-btn").Child(Text(lbl)))
			}))
			if err1 != nil {
				t.Fatalf("OpenWindow W1: %v", err1)
			}
			w2, err2 := a.OpenWindow(WindowOptions{Title: "W2", Width: 200, Height: 120}, Div().ID("w2").Child(Text("2")))
			if err2 != nil {
				t.Fatalf("OpenWindow W2: %v", err2)
			}
			fw1, fw2 := plat.windows[0], plat.windows[1]
			fw1.h.Frame(platform.FrameInfo{})
			fw2.h.Frame(platform.FrameInfo{})

			resolves := 0
			hook := &realAgentResolveHook{
				onResolve: func(any) { resolves++ },
			}
			detach, herr := corebridge.AppBridge(a).AttachAgentHook(hook)
			if herr != nil {
				t.Fatalf("AttachAgentHook: %v", herr)
			}
			defer detach()

			// Case A: w2.Close() inside App.Post must NOT fire intermediate OnResolveWaiters before label1.Set.
			midAfterClose := -1
			if !a.Post(func() {
				w2.Close()
				midAfterClose = resolves
				label1.Set("saved-after-close")
			}) {
				t.Fatal("App.Post Case A rejected")
			}
			a.drainExternalPosts()
			if midAfterClose != 0 {
				t.Fatalf("w2.Close() inside App.Post fired %d premature OnResolveWaiters, want 0", midAfterClose)
			}
			fw1.h.Frame(platform.FrameInfo{})
			obs1, obsErr1 := w1.agentWindow().Observe(true, corebridge.AgentCapRead)
			if obsErr1 != nil || findAgentSnap(obs1.Tree, "w1-btn").Label != "saved-after-close" {
				t.Fatalf("Case A Observe = (%+v, %+v), want saved-after-close", obs1, obsErr1)
			}
			if resolves == 0 || a.host.Load().agentBusyDepth != 0 {
				t.Fatalf("Case A post-frame state: resolves=%d depth=%d", resolves, a.host.Load().agentBusyDepth)
			}

			// Case B: OpenWindow inside App.Post must NOT fire intermediate OnResolveWaiters before label1.Set.
			resolves = 0
			midAfterOpen := -1
			var w3 *Window
			if !a.Post(func() {
				var oerr error
				w3, oerr = a.OpenWindow(WindowOptions{Title: "W3", Width: 180, Height: 100}, Div().ID("w3").Child(Text("3")))
				if oerr != nil {
					t.Errorf("OpenWindow W3: %v", oerr)
				}
				midAfterOpen = resolves
				label1.Set("saved-after-open")
			}) {
				t.Fatal("App.Post Case B rejected")
			}
			a.drainExternalPosts()
			if midAfterOpen != 0 {
				t.Fatalf("OpenWindow inside App.Post fired %d premature OnResolveWaiters, want 0", midAfterOpen)
			}
			if w3 == nil {
				t.Fatal("expected W3 opened")
			}
			fw1.h.Frame(platform.FrameInfo{})
			obs2, obsErr2 := w1.agentWindow().Observe(true, corebridge.AgentCapRead)
			if obsErr2 != nil || findAgentSnap(obs2.Tree, "w1-btn").Label != "saved-after-open" {
				t.Fatalf("Case B Observe = (%+v, %+v), want saved-after-open", obs2, obsErr2)
			}
			if resolves == 0 || a.host.Load().agentBusyDepth != 0 {
				t.Fatalf("Case B post-frame state: resolves=%d depth=%d", resolves, a.host.Load().agentBusyDepth)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("HostCallbackScopeSettlePanicNoAgentBusyLeak", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		app := newInitializedApp()
		app.SetQuitOnLastWindowClosed(false)

		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w, werr := a.OpenWindow(WindowOptions{
				Title:  "SettlePanic",
				Width:  200,
				Height: 120,
			}, Div().ID("sp").Child(Text("ok")))
			if werr != nil {
				t.Fatalf("OpenWindow: %v", werr)
			}
			fw := plat.windows[0]
			fw.h.Frame(platform.FrameInfo{})

			resolves := 0
			hook := &realAgentResolveHook{
				onResolve: func(any) { resolves++ },
			}
			detach, herr := corebridge.AppBridge(a).AttachAgentHook(hook)
			if herr != nil {
				t.Fatalf("AttachAgentHook: %v", herr)
			}
			defer detach()

			// Closing the last window inside OnCloseRequest defers zero-window settle to
			// runHostCallbackScope's exit; panic in GPU.Close must NOT leak agentBusyDepth.
			gpuBE.onClose = func() { panic("gpu-close-boom") }
			w.meta.onCloseRequest = func(*Cx) bool {
				w.Close()
				return false
			}
			var gotPanic any
			func() {
				defer func() { gotPanic = recover() }()
				_ = fw.h.CloseRequested()
			}()
			gpuBE.onClose = nil

			if gotPanic != "gpu-close-boom" {
				t.Fatalf("panic = %#v, want gpu-close-boom", gotPanic)
			}
			h := a.host.Load()
			if h.hostCallbackDepth != 0 || h.agentBusyDepth != 0 || h.isBusyForAgent() {
				t.Fatalf("hostCallbackScope settle panic leaked depth: hostCb=%d agentBusy=%d busy=%v",
					h.hostCallbackDepth, h.agentBusyDepth, h.isBusyForAgent())
			}
			if resolves != 0 {
				t.Fatalf("panic unwind during zero-window settle must not fire OnResolveWaiters: got %d", resolves)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("FlushDiscreteInputPostCommitAndCursorPanicStillPresents", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		app := newInitializedApp()
		app.SetAgentCapability(Mutate)

		var panicOnCursor bool
		var fw *fakeRealWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw = &fakeRealWindow{
				plat:   plat,
				opts:   opts,
				h:      h,
				width:  opts.Width,
				height: opts.Height,
				scale:  1,
			}
			return &panicCursorRealWindow{fakeRealWindow: fw, shouldPanic: &panicOnCursor}, nil
		}

		label := NewState("v1")
		mountBoom := NewState(false)
		cursorGrab := NewState(false)

		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w, werr := a.OpenWindow(WindowOptions{
				Title:  "FlushPanicPresent",
				Width:  240,
				Height: 160,
			}, Func(func(cx *Cx) Element {
				lbl := label.Get(cx)
				st := NewStyle().Width(240).Height(160)
				if cursorGrab.Get(cx) {
					st = st.Cursor(CursorGrab)
				}
				children := []Element{Text(lbl)}
				if mountBoom.Get(cx) {
					children = append(children, Mount(func(*InitContext) *mountHookComp {
						return &mountHookComp{onMount: func(*Cx) {
							panic("onmount-after-paint-boom")
						}}
					}))
				}
				return Div().ID("flush-root").Style(st.Build()).Children(children...)
			}))
			if werr != nil {
				t.Fatalf("OpenWindow: %v", werr)
			}
			surf := gpuBE.surfaces[0]
			fw.h.Frame(platform.FrameInfo{})
			if w.pipeline.counters.Paints != 1 || surf.renderCnt != 1 || w.host.seenPaints != 1 {
				t.Fatalf("initial frame mismatch: paints=%d renders=%d seen=%d",
					w.pipeline.counters.Paints, surf.renderCnt, w.host.seenPaints)
			}
			// Establish hover inside window so cursor changes trigger pw.SetCursor on flushDirtyCursors.
			fw.h.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: 20, Y: 20})
			aw := w.agentWindow()

			// Case A: Paint commits, then OnMount panics (completed == false unwind path -> syncRealPresent(true)).
			label.Set("v2-mount-panic")
			mountBoom.Set(true)
			w.host.frameRequested = false
			reqBeforeA := fw.requestFrameCnt
			var panicA any
			func() {
				defer func() { panicA = recover() }()
				aw.FlushDiscreteInput()
			}()
			if panicA != "onmount-after-paint-boom" {
				t.Fatalf("Case A panic = %#v, want onmount-after-paint-boom", panicA)
			}
			if w.pipeline.counters.Paints != 2 || w.host.presentDirty&presentDirtyFrame == 0 || fw.requestFrameCnt <= reqBeforeA {
				t.Fatalf("Case A unwind lost present: paints=%d dirty=%#x req=%d->%d",
					w.pipeline.counters.Paints, w.host.presentDirty, reqBeforeA, fw.requestFrameCnt)
			}
			fw.h.Frame(platform.FrameInfo{})
			if surf.renderCnt != 2 || w.host.seenPaints != 2 || w.host.presentDirty != 0 {
				t.Fatalf("Case A follow-up Frame failed to present: renders=%d seen=%d dirty=%#x",
					surf.renderCnt, w.host.seenPaints, w.host.presentDirty)
			}

			// Case B: Paint commits and loop completes, then flushDirtyCursors -> pw.SetCursor panics
			//         (!flushed nested defer path -> syncRealPresent(true)).
			mountBoom.Set(false)
			label.Set("v3-cursor-panic")
			cursorGrab.Set(true)
			w.host.frameRequested = false
			reqBeforeB := fw.requestFrameCnt
			panicOnCursor = true
			var panicB any
			func() {
				defer func() { panicB = recover() }()
				aw.FlushDiscreteInput()
			}()
			panicOnCursor = false
			if panicB != "setcursor-boom" {
				t.Fatalf("Case B panic = %#v, want setcursor-boom", panicB)
			}
			if w.pipeline.counters.Paints != 3 || w.host.presentDirty&presentDirtyFrame == 0 || fw.requestFrameCnt <= reqBeforeB {
				t.Fatalf("Case B cursor-panic unwind lost present: paints=%d dirty=%#x req=%d->%d",
					w.pipeline.counters.Paints, w.host.presentDirty, reqBeforeB, fw.requestFrameCnt)
			}
			fw.h.Frame(platform.FrameInfo{})
			if surf.renderCnt != 3 || w.host.seenPaints != 3 || w.host.presentDirty != 0 {
				t.Fatalf("Case B follow-up Frame failed to present: renders=%d seen=%d dirty=%#x",
					surf.renderCnt, w.host.seenPaints, w.host.presentDirty)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})
}

type panicCursorRealWindow struct {
	*fakeRealWindow
	shouldPanic *bool
}

func (w *panicCursorRealWindow) SetCursor(c platform.Cursor) {
	if w.shouldPanic != nil && *w.shouldPanic {
		panic("setcursor-boom")
	}
	w.fakeRealWindow.SetCursor(c)
}

func TestAgentSemanticDisabledFocusDesyncAndInvokeMatrix(t *testing.T) {
	t.Parallel()

	// Truth table for agentActDisabled across (physDisabled, semDisabled, op).
	if agentActDisabled(agentOpFocus, false, false) || agentActDisabled(agentOpFocus, false, true) ||
		!agentActDisabled(agentOpFocus, true, false) || !agentActDisabled(agentOpFocus, true, true) {
		t.Fatal("agentActDisabled focus truth table mismatch")
	}
	for _, op := range []agentActOp{agentOpActivate, agentOpSetValue, agentOpScrollTo, 0} {
		if agentActDisabled(op, false, false) || !agentActDisabled(op, false, true) ||
			!agentActDisabled(op, true, false) || !agentActDisabled(op, true, true) {
			t.Fatalf("agentActDisabled op %d truth table mismatch", op)
		}
	}

	app := NewApp()
	defer app.closeApp()
	focusNamedAct := NewAction("focus", Read)
	namedHits := 0
	app.On(focusNamedAct.Handle(func(*Cx) error { namedHits++; return nil }))

	btnGen := NewState(1)
	setAccept := false
	setCalls := 0
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		App:    app,
		Width:  320,
		Height: 240,
		Root: Func(func(cx *Cx) Element {
			gen := btnGen.Get(cx)
			return Column(
				Div().ID("bg-skip").Style(NewStyle().Width(280).Height(20).Build()).OnClick(func(*Cx) {
					btnGen.Set(gen + 1)
				}),
				WithSemantics(
					NewSemantics().Role(RoleButton).Disabled(true).OnActivate(func(*Cx) {}).Build(),
					Div().ID("sem-dis-foc").Key("gen").Focusable(true).Action(focusNamedAct).
						On(focusNamedAct.Handle(func(*Cx) error { namedHits++; return nil })).
						Style(NewStyle().Width(80).Height(24).Build()),
				),
				WithSemantics(
					NewSemantics().Role(RoleButton).Disabled(true).OnActivate(func(*Cx) {}).Build(),
					Div().ID("sem-dis-nofoc").Style(NewStyle().Width(80).Height(24).Build()),
				),
				WithSemantics(
					NewSemantics().Role(RoleButton).Disabled(false).OnActivate(func(*Cx) {}).Build(),
					Div().ID("phys-dis").Disabled(true).Focusable(true).Style(NewStyle().Width(80).Height(24).Build()),
				),
				WithSemantics(
					NewSemantics().Role(RoleTextField).OnSetValue(func(*Cx, string) bool { setCalls++; return setAccept }).Build(),
					Div().ID("val-node").Style(NewStyle().Width(80).Height(24).Build()),
				),
			)
		}),
	})
	defer hc.Close()
	aw := hc.win.agentWindow()

	// Normal (synced) state checks.
	rev := aw.WaitState().SemRev
	if res := aw.Act(corebridge.AgentActRequest{Rev: rev, Target: "sem-dis-foc", Op: "focus", GrantedCap: corebridge.AgentCapInteract}); res.Err != nil || !res.Executed {
		t.Fatalf("synced sem-dis-foc focus = %+v, want OK", res)
	}
	rev = aw.WaitState().SemRev
	if res := aw.Act(corebridge.AgentActRequest{Rev: rev, Target: "sem-dis-nofoc", Op: "focus", GrantedCap: corebridge.AgentCapInteract}); res.Err == nil || res.Err.Code != corebridge.AgentErrBadRequest || res.Executed {
		t.Fatalf("synced sem-dis-nofoc focus = %+v, want bad_request/Executed=false", res)
	}
	for _, op := range []string{"activate", "scroll_to", "bogus"} {
		res := aw.Act(corebridge.AgentActRequest{Rev: rev, Target: "sem-dis-foc", Op: op, GrantedCap: corebridge.AgentCapMutate})
		if res.Err == nil || res.Err.Code != corebridge.AgentErrDisabled || res.Executed {
			t.Fatalf("synced sem-dis-foc op %q = %+v, want disabled/Executed=false", op, res)
		}
	}
	if res := aw.Act(corebridge.AgentActRequest{Rev: rev, Target: "phys-dis", Op: "focus", GrantedCap: corebridge.AgentCapInteract}); res.Err == nil || res.Err.Code != corebridge.AgentErrDisabled || res.Executed {
		t.Fatalf("synced phys-dis focus = %+v, want disabled/Executed=false", res)
	}
	// Explicit Target Invoke rejects semantically disabled node even when named action is "focus".
	if res := aw.Invoke(corebridge.AgentInvokeRequest{Action: "focus", Target: "sem-dis-foc", GrantedCap: corebridge.AgentCapInteract}); res.Err == nil || res.Err.Code != corebridge.AgentErrDisabled || res.Executed {
		t.Fatalf("explicit Invoke(focus) on sem-dis-foc = %+v, want disabled/Executed=false", res)
	}
	if namedHits != 0 {
		t.Fatalf("explicit Invoke leaked handler call: %d", namedHits)
	}
	// OnSetValue returning false maps to AgentErrBadRequest with Executed=false.
	rev = aw.WaitState().SemRev
	if res := aw.Act(corebridge.AgentActRequest{Rev: rev, Target: "val-node", Op: "set_value", ValueString: "bad", ValueIsString: true, GrantedCap: corebridge.AgentCapMutate}); res.Err == nil || res.Err.Code != corebridge.AgentErrBadRequest || res.Executed || setCalls != 1 {
		t.Fatalf("OnSetValue(false) = (exec=%v err=%+v calls=%d), want bad_request/Executed=false/calls=1", res.Executed, res.Err, setCalls)
	}
	setAccept = true
	rev = aw.WaitState().SemRev
	if res := aw.Act(corebridge.AgentActRequest{Rev: rev, Target: "val-node", Op: "set_value", ValueString: "ok", ValueIsString: true, GrantedCap: corebridge.AgentCapMutate}); res.Err != nil || !res.Executed || setCalls != 2 {
		t.Fatalf("OnSetValue(true) = (exec=%v err=%+v calls=%d), want OK/calls=2", res.Executed, res.Err, setCalls)
	}

	// Desynced state checks (ids.dirty=true forces semTreeDesyncedFromArena=true).
	tree := hc.win.pipeline.tree
	tree.ids.dirty = true
	if got := hc.win.busyActRequiredCap(rev, "sem-dis-foc", "focus"); got != corebridge.AgentCapInteract {
		t.Fatalf("busyActRequiredCap(sem-dis-foc, focus) = %d, want AgentCapInteract", got)
	}
	if res := hc.win.preflightAgentActSemOnly(tree, corebridge.AgentActRequest{Target: "sem-dis-foc", Op: "focus"}, agentOpFocus, true, corebridge.AgentCapInteract); res != nil {
		t.Fatalf("desynced sem-dis-foc focus preflight = %+v, want nil", res)
	}
	if res := hc.win.preflightAgentActSemOnly(tree, corebridge.AgentActRequest{Target: "phys-dis", Op: "focus"}, agentOpFocus, true, corebridge.AgentCapInteract); res == nil || res.Code != corebridge.AgentErrDisabled {
		t.Fatalf("desynced phys-dis focus preflight = %+v, want disabled", res)
	}
	if res := hc.win.preflightAgentActSemOnly(tree, corebridge.AgentActRequest{Target: "sem-dis-foc", Op: "activate"}, agentOpActivate, true, corebridge.AgentCapMutate); res == nil || res.Code != corebridge.AgentErrDisabled {
		t.Fatalf("desynced sem-dis-foc activate preflight = %+v, want disabled", res)
	}
	if res := hc.win.preflightAgentActSemOnly(tree, corebridge.AgentActRequest{Target: "sem-dis-foc", Op: "scroll_to"}, agentOpScrollTo, true, corebridge.AgentCapInteract); res == nil || res.Code != corebridge.AgentErrDisabled {
		t.Fatalf("desynced sem-dis-foc scroll_to preflight = %+v, want disabled", res)
	}
	if res := hc.win.preflightAgentActSemOnly(tree, corebridge.AgentActRequest{Target: "sem-dis-foc", Op: "bogus"}, 0, false, corebridge.AgentCapInteract); res == nil || res.Code != corebridge.AgentErrDisabled {
		t.Fatalf("desynced sem-dis-foc bogus preflight = %+v, want disabled", res)
	}
	if res := hc.win.preflightAgentActSemOnly(tree, corebridge.AgentActRequest{Target: "sem-dis-nofoc", Op: "focus"}, agentOpFocus, true, corebridge.AgentCapInteract); res == nil || res.Code != corebridge.AgentErrBadRequest {
		t.Fatalf("desynced sem-dis-nofoc focus preflight = %+v, want bad_request", res)
	}
	tree.ids.dirty = false
}

func TestAgentSetValueBlockedByComposition(t *testing.T) {
	direct, nested := NewTextFieldState("10"), NewTextFieldState("20")
	sets := 0
	hc := newIMEHeadless(t, Column(
		EditableText(EditableTextSpec{State: direct}).ID("direct").Style(imeFieldStyle()),
		WithSemantics(NewSemantics().Role(RoleSlider).OnSetValue(func(*Cx, string) bool { sets++; return true }).Build(),
			Div(EditableText(EditableTextSpec{State: nested}).ID("nested").Style(imeFieldStyle())).ID("stepper")),
	), 260, 120)
	aw := hc.win.agentWindow()
	setValue := func(target string) corebridge.AgentExecResult {
		return aw.Act(corebridge.AgentActRequest{
			Rev: aw.WaitState().SemRev, Target: target, Op: "set_value", ValueString: "99", ValueIsString: true,
			GrantedCap: corebridge.AgentCapMutate,
		})
	}
	for _, tc := range []struct{ focus, target string }{{"direct", "direct"}, {"nested", "stepper"}} {
		focusEditableByID(t, hc, tc.focus)
		hc.win.sendPreedit("ni", 2)
		hc.SettleSync()
		res := setValue(tc.target)
		if res.Executed || res.Err == nil || res.Err.Code != corebridge.AgentErrDisabled ||
			res.Err.Message != "element "+tc.target+" is blocked by active IME composition" {
			t.Fatalf("%s while composing = %+v (%+v)", tc.target, res, res.Err)
		}
		if !hc.win.ime.comp.active || direct.PeekText() != "10" || nested.PeekText() != "20" || sets != 0 {
			t.Fatalf("%s changed state: composing=%v direct=%q nested=%q sets=%d", tc.target,
				hc.win.ime.comp.active, direct.PeekText(), nested.PeekText(), sets)
		}
		hc.win.sendPreedit("", 0)
		hc.SettleSync()
	}
	for _, target := range []string{"direct", "stepper"} {
		if res := setValue(target); res.Err != nil || !res.Executed {
			t.Fatalf("idle %s = %+v (%+v)", target, res, res.Err)
		}
		hc.SettleSync()
	}
	if direct.PeekText() != "99" || sets != 1 {
		t.Fatalf("idle set_value: direct=%q sets=%d", direct.PeekText(), sets)
	}

	mapped := hc.win.mapSemanticActionStatus(corebridge.AgentActRequest{Target: "direct"}, semActionBlockedByComposition, nil, 0, 0)
	if mapped.Executed || mapped.Err == nil || mapped.Err.Code != corebridge.AgentErrDisabled {
		t.Fatalf("mapped status = %+v (%+v)", mapped, mapped.Err)
	}
}
