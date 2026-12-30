package agentserver

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"net"
	"os"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/corebridge"
)

func TestCorebridgeAgentConstantsAndNodeParity(t *testing.T) {
	t.Parallel()

	capPairs := []struct {
		cb   uint8
		want string
	}{
		{corebridge.AgentCapRead, agent.CapRead},
		{corebridge.AgentCapInteract, agent.CapInteract},
		{corebridge.AgentCapMutate, agent.CapMutate},
		{corebridge.AgentCapSensitive, agent.CapSensitive},
	}
	for _, tc := range capPairs {
		if got := capName(tc.cb); got != tc.want {
			t.Fatalf("capName(%d) = %q, want %q", tc.cb, got, tc.want)
		}
		parsed, ok := parseCapability(tc.want)
		if !ok || parsed != tc.cb {
			t.Fatalf("parseCapability(%q) = (%d, %v), want (%d, true)", tc.want, parsed, ok, tc.cb)
		}
	}
	if _, ok := parseCapability("bogus"); ok {
		t.Fatal("parseCapability accepted unknown capability")
	}

	errPairs := [][2]string{
		{corebridge.AgentErrBadRequest, agent.ErrBadRequest},
		{corebridge.AgentErrNotFound, agent.ErrNotFound},
		{corebridge.AgentErrStale, agent.ErrStale},
		{corebridge.AgentErrDenied, agent.ErrDenied},
		{corebridge.AgentErrDisabled, agent.ErrDisabled},
		{corebridge.AgentErrFailed, agent.ErrFailed},
		{corebridge.AgentErrTimeout, agent.ErrTimeout},
	}
	for _, pair := range errPairs {
		if pair[0] != pair[1] {
			t.Fatalf("corebridge error %q != agent error %q", pair[0], pair[1])
		}
	}

	// Verify first 42 fields match 1:1 between corebridge.AgentNodeSnapshot and agent.Node,
	// followed by 2 internal privacy provenance fields on AgentNodeSnapshot only.
	cbType := reflect.TypeFor[corebridge.AgentNodeSnapshot]()
	agType := reflect.TypeFor[agent.Node]()
	if cbType.NumField() != 44 || agType.NumField() != 42 {
		t.Fatalf("field counts: corebridge=%d agent=%d, want 44/42", cbType.NumField(), agType.NumField())
	}
	for i := range agType.NumField() {
		cf, af := cbType.Field(i), agType.Field(i)
		if cf.Name != af.Name {
			t.Fatalf("field %d mismatch: corebridge=%s agent=%s", i, cf.Name, af.Name)
		}
	}
	if cbType.Field(42).Name != "LabelDerivedPrivate" || cbType.Field(43).Name != "DescriptionDerivedPrivate" {
		t.Fatalf("unexpected trailing provenance fields: %s, %s", cbType.Field(42).Name, cbType.Field(43).Name)
	}
}

func TestAttachValidation(t *testing.T) {
	t.Parallel()

	if _, err := Attach(nil); err == nil {
		t.Fatal("Attach(nil) succeeded")
	}
	var typedNil *mockApp
	if _, err := Attach(typedNil); err == nil {
		t.Fatal("Attach(typedNil) succeeded")
	}
	onlyHandle := &handleOnlyApp{}
	if _, err := Attach(onlyHandle); err == nil {
		t.Fatal("Attach(handle without AgentRuntime) succeeded")
	}
	if onlyHandle.attachCalls != 0 {
		t.Fatalf("AttachAgentHook called %d times on invalid runtime", onlyHandle.attachCalls)
	}
	app := newMockApp(true)
	defer app.stop()
	wantErr := errors.New("hook failed")
	app.attachErr = wantErr
	if _, err := Attach(app); !errors.Is(err, wantErr) {
		t.Fatalf("Attach hook error = %v, want %v", err, wantErr)
	}

	// Hook invoking OnAppClosing synchronously during Attach must detach cleanly.
	var syncDetachCalls atomic.Int32
	syncApp := &attachRaceApp{
		mockApp: newMockApp(false),
		attachFn: func(hook corebridge.AgentHook) (func(), error) {
			hook.OnAppClosing()
			return func() { syncDetachCalls.Add(1) }, nil
		},
	}
	defer syncApp.stop()
	syncSrv, err := Attach(syncApp)
	if err != nil {
		t.Fatal(err)
	}
	if syncDetachCalls.Load() != 1 {
		t.Fatalf("expected detach called immediately after sync OnAppClosing, got %d", syncDetachCalls.Load())
	}
	syncSrv.mu.Lock()
	leftover := syncSrv.detachHook
	syncSrv.mu.Unlock()
	if leftover != nil {
		t.Fatal("expected detachHook left nil after sync OnAppClosing")
	}
}

type attachRaceApp struct {
	*mockApp
	attachFn func(hook corebridge.AgentHook) (func(), error)
}

func (a *attachRaceApp) AttachAgentHook(hook corebridge.AgentHook) (func(), error) {
	return a.attachFn(hook)
}

func TestFullSevenMethodsAndPermissions(t *testing.T) {
	t.Parallel()

	app := newMockApp(false)
	defer app.stop()
	app.maxCap = corebridge.AgentCapMutate
	app.hiddenMaxCap = corebridge.AgentCapRead
	app.actions = []corebridge.AgentActionInfo{
		{Name: "doc.read", Capability: corebridge.AgentCapRead},
		{Name: "doc.open", Capability: corebridge.AgentCapInteract},
		{Name: "doc.save", Capability: corebridge.AgentCapMutate, HasArg: true},
		{Name: "doc.secret", Capability: corebridge.AgentCapSensitive},
	}

	w1 := newMockWindow(1, "main")
	w1.focus = "root/child"
	w1.waitState.BusyTasks = 2
	w1.tree = &corebridge.AgentNodeSnapshot{
		ID:   "root",
		Role: "window",
		Children: []*corebridge.AgentNodeSnapshot{
			{ID: "root/child", Role: "button", Label: "Save"},
		},
	}
	wClosed := newMockWindow(2, "closed")
	wClosed.info.Closed = true
	wHidden := newMockWindow(3, "tray")
	wHidden.info.Hidden = true
	wHidden.info.Kind = agent.WindowKindTrayPanel
	app.windows = []*mockWindow{w1, wClosed, wHidden}

	srv, err := Attach(app)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()

	c := newPipeClient(t, srv)

	// Every non-hello method (including unknown methods) is denied before hello.
	if _, err := c.Windows(); agent.ErrorCode(err) != agent.ErrDenied {
		t.Fatalf("windows before hello: %v", err)
	}
	if _, err := c.Observe(agent.ObserveParams{}); agent.ErrorCode(err) != agent.ErrDenied {
		t.Fatalf("observe before hello: %v", err)
	}
	if _, err := c.Screenshot(agent.ScreenshotParams{}); agent.ErrorCode(err) != agent.ErrDenied {
		t.Fatalf("screenshot before hello: %v", err)
	}
	if _, err := c.Wait(agent.WaitParams{TimeoutMS: 20}); agent.ErrorCode(err) != agent.ErrDenied {
		t.Fatalf("wait before hello: %v", err)
	}
	if _, err := c.Act(agent.ActParams{}); agent.ErrorCode(err) != agent.ErrDenied {
		t.Fatalf("act before hello: %v", err)
	}
	if _, err := c.Invoke(agent.InvokeParams{Action: "doc.read"}); agent.ErrorCode(err) != agent.ErrDenied {
		t.Fatalf("invoke before hello: %v", err)
	}
	var dummy any
	if err := c.Call("unknown", nil, &dummy); agent.ErrorCode(err) != agent.ErrDenied {
		t.Fatalf("unknown before hello: %v", err)
	}

	// Request all levels plus an unknown entry; app caps at Mutate and never leaks Sensitive action.
	hello, err := c.Hello(agent.HelloParams{
		Client:       "test",
		Capabilities: []string{agent.CapRead, agent.CapInteract, agent.CapMutate, agent.CapSensitive, "unknown"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if hello.Protocol != agent.Protocol || hello.App != "mock-app" {
		t.Fatalf("unexpected hello: %+v", hello)
	}
	if !slices.Equal(hello.Granted, []string{agent.CapRead, agent.CapInteract, agent.CapMutate}) {
		t.Fatalf("granted = %v", hello.Granted)
	}
	if len(hello.Actions) != 3 {
		t.Fatalf("expected 3 actions, got %+v", hello.Actions)
	}
	if len(hello.Windows) != 2 || hello.Windows[0].ID != "main" || hello.Windows[1].ID != "tray" {
		t.Fatalf("windows = %+v", hello.Windows)
	}

	// Requesting only a disallowed level grants CapRead (highest allowed requested level).
	cOnlySens := newPipeClient(t, srv)
	onlySensRes, err := cOnlySens.Hello(agent.HelloParams{Capabilities: []string{agent.CapSensitive}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(onlySensRes.Granted, []string{agent.CapRead}) {
		t.Fatalf("only-sensitive granted = %v, want [read]", onlySensRes.Granted)
	}

	// Pre-flight requireOn blocks CapRead from act even while BusyForAgent is true.
	w1.mu.Lock()
	flushesBefore := w1.flushes
	w1.waitState.BusyForAgent = true
	w1.mu.Unlock()
	var actCalled atomic.Bool
	w1.mu.Lock()
	w1.actFn = func(corebridge.AgentActRequest) corebridge.AgentExecResult {
		actCalled.Store(true)
		return corebridge.AgentExecResult{NextGen: 1, Executed: true}
	}
	w1.mu.Unlock()
	if _, err := cOnlySens.Act(agent.ActParams{Rev: 1, Target: "root/child", Op: agent.OpActivate}); agent.ErrorCode(err) != agent.ErrDenied {
		t.Fatalf("CapRead busy act err = %v, want ErrDenied", err)
	}
	w1.mu.Lock()
	w1.waitState.BusyForAgent = false
	w1.mu.Unlock()
	if actCalled.Load() || w1.flushes != flushesBefore {
		t.Fatalf("CapRead act reached handler or flushed: called=%v flushes=%d->%d", actCalled.Load(), flushesBefore, w1.flushes)
	}

	// Hidden window with default hiddenMax=CapRead denies act and Interact+ invoke, allows CapRead invoke.
	var hiddenActCalls, hiddenInvokeCalls atomic.Int32
	wHidden.mu.Lock()
	wHidden.actFn = func(corebridge.AgentActRequest) corebridge.AgentExecResult {
		hiddenActCalls.Add(1)
		return corebridge.AgentExecResult{NextGen: 1, Executed: true}
	}
	wHidden.invokeFn = func(corebridge.AgentInvokeRequest) corebridge.AgentExecResult {
		hiddenInvokeCalls.Add(1)
		return corebridge.AgentExecResult{NextGen: 1, Executed: true}
	}
	wHidden.mu.Unlock()
	if _, err := c.Act(agent.ActParams{Window: "tray", Rev: 1, Target: "root", Op: agent.OpActivate}); agent.ErrorCode(err) != agent.ErrDenied {
		t.Fatalf("hidden act err = %v, want ErrDenied", err)
	}
	if _, err := c.Invoke(agent.InvokeParams{Window: "tray", Action: "doc.open"}); agent.ErrorCode(err) != agent.ErrDenied {
		t.Fatalf("hidden interact invoke err = %v, want ErrDenied", err)
	}
	if hiddenActCalls.Load() != 0 || hiddenInvokeCalls.Load() != 0 || wHidden.flushes != 0 {
		t.Fatalf("hidden denied ops reached window: act=%d invoke=%d flushes=%d", hiddenActCalls.Load(), hiddenInvokeCalls.Load(), wHidden.flushes)
	}
	if _, err := c.Invoke(agent.InvokeParams{Window: "tray", Action: "doc.read"}); err != nil {
		t.Fatalf("hidden read invoke err = %v", err)
	}
	if hiddenInvokeCalls.Load() != 1 {
		t.Fatalf("hidden read invoke calls = %d, want 1", hiddenInvokeCalls.Load())
	}

	// Unknown method after hello returns ErrBadRequest.
	if err := c.Call("nope", nil, &dummy); agent.ErrorCode(err) != agent.ErrBadRequest {
		t.Fatalf("unknown after hello: %v", err)
	}

	// Windows query preserves session capabilities.
	wins, err := c.Windows()
	if err != nil || len(wins) != 2 {
		t.Fatalf("windows = %+v, %v", wins, err)
	}

	// Observe full tree, subtree, max_depth, and missing root.
	obs, err := c.Observe(agent.ObserveParams{MaxDepth: 1})
	if err != nil {
		t.Fatal(err)
	}
	if obs.Window != "main" || obs.Rev != 1 || obs.Frame != 1 || obs.Focus != "root/child" || !obs.Busy || obs.Tasks != 2 {
		t.Fatalf("unexpected observe: %+v", obs)
	}
	if obs.Tree.Find("root/child") == nil {
		t.Fatal("missing child in observe")
	}
	if _, err := c.Observe(agent.ObserveParams{Root: "missing"}); agent.ErrorCode(err) != agent.ErrNotFound {
		t.Fatalf("missing root err = %v", err)
	}

	// Screenshot encodes valid PNG and passes redactPrivate=true below CapSensitive.
	var gotRedact atomic.Bool
	w1.mu.Lock()
	w1.screenFn = func(redactPrivate bool, done func(*image.RGBA, *corebridge.AgentError)) {
		gotRedact.Store(redactPrivate)
		done(image.NewRGBA(image.Rect(0, 0, 4, 3)), nil)
	}
	w1.mu.Unlock()
	shot, err := c.Screenshot(agent.ScreenshotParams{})
	if err != nil {
		t.Fatal(err)
	}
	if !gotRedact.Load() || shot.Width != 4 || shot.Height != 3 || shot.Rev != 1 {
		t.Fatalf("unexpected screenshot: redact=%v %+v", gotRedact.Load(), shot)
	}
	if _, err := png.Decode(bytes.NewReader(shot.PNG)); err != nil {
		t.Fatalf("invalid PNG: %v", err)
	}

	// Pre-parsed set_value string reaches AgentWindow.Act.
	var gotAct corebridge.AgentActRequest
	w1.mu.Lock()
	w1.actFn = func(req corebridge.AgentActRequest) corebridge.AgentExecResult {
		gotAct = req
		w1.mu.Lock()
		w1.waitState.Gen = 2
		w1.waitState.PresentedGen = 2
		w1.waitState.SemRev = 2
		w1.mu.Unlock()
		return corebridge.AgentExecResult{NextGen: 2, Executed: true}
	}
	w1.mu.Unlock()
	res, err := c.Act(agent.ActParams{
		Rev:    1,
		Target: "root/child",
		Op:     agent.OpSetValue,
		Value:  json.RawMessage(`"hello"`),
	})
	if err != nil || !res.OK || res.Rev != 2 {
		t.Fatalf("act = %+v, %v", res, err)
	}
	if !gotAct.ValueIsString || gotAct.ValueString != "hello" || gotAct.GrantedCap != corebridge.AgentCapMutate || gotAct.HiddenMaxCap != corebridge.AgentCapRead {
		t.Fatalf("unexpected act request: %+v", gotAct)
	}

	// Observe and screenshot recheck !Closed && HasPresented after FlushDiscreteInput.
	w1.mu.Lock()
	w1.actFn = nil
	w1.flushFn = func() {
		w1.mu.Lock()
		w1.info.HasPresented = false
		w1.mu.Unlock()
	}
	w1.mu.Unlock()
	if _, err := c.Observe(agent.ObserveParams{}); agent.ErrorCode(err) != agent.ErrNotFound {
		t.Fatalf("observe after flush drop presented: %v", err)
	}
	if _, err := c.Screenshot(agent.ScreenshotParams{}); agent.ErrorCode(err) != agent.ErrNotFound {
		t.Fatalf("screenshot after flush drop presented: %v", err)
	}

	// Observe returning nil Tree defensively returns ErrNotFound.
	w1.mu.Lock()
	w1.flushFn = nil
	w1.info.HasPresented = true
	w1.observeFn = func(bool, uint8) (corebridge.AgentObserveSnapshot, *corebridge.AgentError) {
		return corebridge.AgentObserveSnapshot{}, nil
	}
	w1.mu.Unlock()
	if _, err := c.Observe(agent.ObserveParams{}); agent.ErrorCode(err) != agent.ErrNotFound {
		t.Fatalf("observe with nil tree: %v", err)
	}

	// Verify DecodeArg decodes nested structured payloads for ActionOf[T].
	type complexArg struct {
		Name  string         `json:"name"`
		Items []int          `json:"items"`
		Meta  map[string]int `json:"meta"`
		Flag  *bool          `json:"flag"`
	}
	var decodedWin complexArg
	w1.mu.Lock()
	w1.observeFn = nil
	w1.invokeFn = func(req corebridge.AgentInvokeRequest) corebridge.AgentExecResult {
		if req.DecodeArg == nil {
			return corebridge.AgentExecResult{Err: &corebridge.AgentError{Code: corebridge.AgentErrFailed, Message: "nil DecodeArg"}}
		}
		if err := req.DecodeArg(req.Arg, &decodedWin); err != nil {
			return corebridge.AgentExecResult{Err: &corebridge.AgentError{Code: corebridge.AgentErrBadRequest, Message: err.Error()}}
		}
		return corebridge.AgentExecResult{NextGen: 2, Executed: true}
	}
	w1.mu.Unlock()
	if _, err := c.Invoke(agent.InvokeParams{
		Action: "doc.save",
		Arg:    json.RawMessage(`{"name":"n","items":[1,2],"meta":{"k":3},"flag":true}`),
	}); err != nil {
		t.Fatalf("invoke DecodeArg failed: %v", err)
	}
	if decodedWin.Name != "n" || !slices.Equal(decodedWin.Items, []int{1, 2}) || decodedWin.Meta["k"] != 3 || decodedWin.Flag == nil || !*decodedWin.Flag {
		t.Fatalf("unexpected decoded invoke arg: %+v", decodedWin)
	}
}

func TestHelloDefensivelyFiltersActionsAboveGranted(t *testing.T) {
	t.Parallel()

	app := newMockApp(false)
	defer app.stop()
	app.maxCap = corebridge.AgentCapInteract
	app.actions = []corebridge.AgentActionInfo{
		{Name: "r", Capability: corebridge.AgentCapRead},
		{Name: "s", Capability: corebridge.AgentCapSensitive},
	}
	// Wrap mockApp to simulate a buggy runtime returning an over-privileged action.
	srv, err := Attach(&leakyActionsApp{mockApp: app})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()
	c := newPipeClient(t, srv)
	res, err := c.Hello(agent.HelloParams{Capabilities: []string{agent.CapSensitive}})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Actions) != 1 || res.Actions[0].Name != "r" {
		t.Fatalf("leaky action was not filtered: %+v", res.Actions)
	}
}

type leakyActionsApp struct{ *mockApp }

func (l *leakyActionsApp) AgentActionsUpTo(uint8) []corebridge.AgentActionInfo {
	return l.actions
}

func TestRedactionAndOptionsFidelity(t *testing.T) {
	t.Parallel()

	minVal, maxVal := 1.0, 9.0
	checked, expanded := true, false
	count, rc, cc, ri, ci, idx := 10, 2, 3, 1, 2, 0
	src := &corebridge.AgentNodeSnapshot{
		ID:    "root",
		Role:  "group",
		Label: "Root",
		Children: []*corebridge.AgentNodeSnapshot{
			{
				ID:        "pw",
				Role:      "textfield",
				Label:     "Password",
				Value:     "top-secret",
				ValueText: "ten dots",
				Secure:    true,
			},
			{
				ID:              "priv",
				Role:            "textfield",
				Label:           "Private label",
				Value:           "private value",
				ValueText:       "private text",
				Description:     "private desc",
				Placeholder:     "private hint",
				Min:             &minVal,
				Max:             &maxVal,
				Bounds:          [4]float32{1, 2, 3, 4},
				Checked:         &checked,
				Mixed:           true,
				Expanded:        &expanded,
				HasPopup:        "menu",
				Multiselectable: true,
				Count:           &count,
				RowCount:        &rc,
				ColumnCount:     &cc,
				RowIndex:        &ri,
				ColumnIndex:     &ci,
				Index:           &idx,
				Level:           2,
				Disabled:        true,
				ReadOnly:        true,
				Required:        true,
				Invalid:         true,
				Orientation:     "vertical",
				SortDirection:   "ascending",
				Live:            "polite",
				LiveAtomic:      true,
				Focused:         true,
				Selected:        true,
				Modal:           true,
				Busy:            true,
				Private:         true,
				Actions:         []string{agent.OpFocus},
				Options:         []string{"a", "b"},
				InlineSemantics: []corebridge.AgentInlineSemanticSpan{{Start: 0, End: 7, Role: "code"}},
				Children: []*corebridge.AgentNodeSnapshot{
					nil,
					{ID: "priv-child", Role: "text", Label: "nested secret"},
				},
			},
			{
				ID:    "wv",
				Role:  "webview",
				Value: "https://private.example/token",
			},
			{
				ID:      "empty-opts",
				Role:    "searchbox",
				Options: []string{},
			},
			{
				ID:      "nil-opts",
				Role:    "searchbox",
				Options: nil,
			},
		},
	}

	// Below CapSensitive: private 9 fields cleared, webview value cleared, secure cleared.
	redacted := toAgentNode(src, true)
	pw := redacted.Find("pw")
	if pw.Value != "" || pw.ValueText != "" {
		t.Fatalf("secure leaked below sensitive: %+v", pw)
	}
	priv := redacted.Find("priv")
	if priv.Label != "" || priv.Value != "" || priv.ValueText != "" || priv.Description != "" ||
		priv.Placeholder != "" || priv.Min != nil || priv.Max != nil || priv.Options != nil ||
		priv.InlineSemantics != nil {
		t.Fatalf("private fields leaked: %+v", priv)
	}
	if priv.Find("priv-child").Label != "" || !priv.Find("priv-child").Private {
		t.Fatalf("private descendant leaked label or dropped Private flag: %+v", priv.Find("priv-child"))
	}
	if pruned := redacted.Prune(2); pruned == nil || pruned.Find("priv-child") == nil {
		t.Fatalf("Prune failed on converted tree containing skipped nil child: %+v", pruned)
	}
	if priv.ID != "priv" || priv.Role != "textfield" || !priv.Focused || !priv.Selected {
		t.Fatalf("non-sensitive private fields lost: %+v", priv)
	}
	if redacted.Find("wv").Value != "" {
		t.Fatalf("webview value leaked: %+v", redacted.Find("wv"))
	}

	// CapSensitive: private & webview preserved, but secure STILL cleared (D2-Q2).
	sens := toAgentNode(src, false)
	if sens.Find("pw").Value != "" || sens.Find("pw").ValueText != "" {
		t.Fatalf("secure leaked at CapSensitive: %+v", sens.Find("pw"))
	}
	if sens.Find("priv").Label != "Private label" || sens.Find("priv").Value != "private value" ||
		len(sens.Find("priv").Options) != 2 || len(sens.Find("priv").InlineSemantics) != 1 {
		t.Fatalf("private fields not preserved at CapSensitive: %+v", sens.Find("priv"))
	}
	if sens.Find("wv").Value != "https://private.example/token" {
		t.Fatalf("webview value not preserved at CapSensitive: %+v", sens.Find("wv"))
	}

	// Options nil vs non-nil empty slice JSON fidelity.
	emptyJSON, err := json.Marshal(sens.Find("empty-opts"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(emptyJSON), `"options":[]`) {
		t.Fatalf("empty non-nil Options serialized as %s, want \"options\":[]", emptyJSON)
	}
	nilJSON, err := json.Marshal(sens.Find("nil-opts"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(nilJSON), `"options"`) {
		t.Fatalf("nil Options should be omitted, got %s", nilJSON)
	}
}

func TestReplayIntentCoalescingAndP0_07(t *testing.T) {
	t.Parallel()

	t.Run("intent_normalization_and_coalescing", func(t *testing.T) {
		t.Parallel()
		app := newMockApp(true)
		defer app.stop()
		w := newMockWindow(10, "main")
		app.windows = []*mockWindow{w}
		srv, err := Attach(app)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = srv.Close() }()

		var runs int
		w.waitState.Stable = false
		w.waitState.WaitersReady = false
		w.invokeFn = func(corebridge.AgentInvokeRequest) corebridge.AgentExecResult {
			runs++
			return corebridge.AgentExecResult{NextGen: 2, Executed: true}
		}

		out := map[int64]agent.Response{}
		sess := &session{
			server:  srv,
			hello:   true,
			granted: corebridge.AgentCapMutate,
			replay:  newReplayCache(maxAgentReplay),
			out:     func(r agent.Response) { out[r.ID] = r },
		}
		send := func(id int64, method string, p any) {
			raw, err := json.Marshal(p)
			if err != nil {
				t.Fatal(err)
			}
			sess.handle(agent.Request{ID: id, Method: method, Params: raw})
		}

		orig := agent.InvokeParams{
			Action:    "a",
			Target:    "t",
			RequestID: "k1",
			Arg:       json.RawMessage(`{"a":9007199254740992,"b":[1,true]}`),
		}
		retry := orig
		retry.Arg = json.RawMessage(`{ "b": [1,true], "\u0061": 9007199254740992 }`)

		send(1, "invoke", orig)
		send(2, "invoke", retry)
		if len(out) != 0 {
			t.Fatalf("coalesced retry replied prematurely: %+v", out)
		}

		// Conflicting large integer and trailing JSON.
		badInt := orig
		badInt.Arg = json.RawMessage(`{"a":9007199254740993,"b":[1,true]}`)
		send(3, "invoke", badInt)
		if out[3].Error == nil || out[3].Error.Code != agent.ErrBadRequest {
			t.Fatalf("large int conflict = %+v", out[3])
		}
		trailingOp := agentOperation{window: orig.Window, target: orig.Target, name: orig.Action, arg: json.RawMessage(`{"a":1} trailing`)}
		if _, err := trailingOp.intent("invoke", 10); err == nil {
			t.Fatal("expected trailing JSON error")
		}

		// Settle the window and verify both coalesced calls succeeded once.
		w.waitState.Stable = true
		w.waitState.WaitersReady = true
		w.waitState.Gen = 2
		w.waitState.PresentedGen = 2
		w.waitState.SemRev = 2
		srv.OnResolveWaiters(w)
		if runs != 1 || out[1].Error != nil || out[2].Error != nil || string(out[1].Result) != string(out[2].Result) {
			t.Fatalf("runs=%d out1=%+v out2=%+v", runs, out[1], out[2])
		}

		// Reusing the same window ID with a new InstanceID must conflict.
		w2 := newMockWindow(11, "main")
		app.windows = []*mockWindow{w2}
		send(5, "invoke", retry)
		if out[5].Error == nil || out[5].Error.Code != agent.ErrBadRequest {
			t.Fatalf("reused window ID conflict = %+v", out[5])
		}
	})

	t.Run("WO12_R10_P0_07_executed_semantics", func(t *testing.T) {
		t.Parallel()
		app := newMockApp(false)
		defer app.stop()
		w := newMockWindow(1, "main")
		app.windows = []*mockWindow{w}
		srv, err := Attach(app, WithActTimeout(30*time.Millisecond))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = srv.Close() }()
		c := newPipeClient(t, srv)
		if _, err := c.Hello(agent.HelloParams{Capabilities: []string{agent.CapMutate}}); err != nil {
			t.Fatal(err)
		}

		// 1. Pre-flight busy rejection (Executed=false) must NOT poison replay cache.
		w.mu.Lock()
		w.waitState.BusyForAgent = true
		w.mu.Unlock()
		p := agent.ActParams{Rev: 1, Target: "b", Op: agent.OpActivate, RequestID: "busy-key"}
		if _, err := c.Act(p); agent.ErrorCode(err) != agent.ErrFailed {
			t.Fatalf("busy err = %v", err)
		}
		var calls int
		w.mu.Lock()
		w.waitState.BusyForAgent = false
		w.actFn = func(corebridge.AgentActRequest) corebridge.AgentExecResult {
			calls++
			return corebridge.AgentExecResult{NextGen: 1, Executed: true}
		}
		w.mu.Unlock()
		if res, err := c.Act(p); err != nil || !res.OK || calls != 1 {
			t.Fatalf("retry after busy failed: res=%+v err=%v calls=%d", res, err, calls)
		}

		// 2. Executed=false ErrFailed from handler preflight must NOT poison replay cache.
		attempt := 0
		w.mu.Lock()
		w.actFn = func(corebridge.AgentActRequest) corebridge.AgentExecResult {
			attempt++
			if attempt == 1 {
				return corebridge.AgentExecResult{
					Executed: false,
					Err:      &corebridge.AgentError{Code: corebridge.AgentErrFailed, Message: "transient"},
				}
			}
			return corebridge.AgentExecResult{NextGen: 1, Executed: true}
		}
		w.mu.Unlock()
		p2 := agent.ActParams{Rev: 1, Target: "b", Op: agent.OpActivate, RequestID: "preflight-fail"}
		if _, err := c.Act(p2); agent.ErrorCode(err) != agent.ErrFailed {
			t.Fatalf("preflight fail = %v", err)
		}
		if res, err := c.Act(p2); err != nil || !res.OK || attempt != 2 {
			t.Fatalf("retry after Executed=false failed: res=%+v err=%v attempt=%d", res, err, attempt)
		}

		// 3. Executed=true ErrFailed MUST replay without re-running.
		execFailRuns := 0
		w.mu.Lock()
		w.actFn = func(corebridge.AgentActRequest) corebridge.AgentExecResult {
			execFailRuns++
			return corebridge.AgentExecResult{
				Executed: true,
				Err:      &corebridge.AgentError{Code: corebridge.AgentErrFailed, Message: "boom"},
			}
		}
		w.mu.Unlock()
		p3 := agent.ActParams{Rev: 1, Target: "b", Op: agent.OpActivate, RequestID: "biz-fail"}
		for range 2 {
			if _, err := c.Act(p3); agent.ErrorCode(err) != agent.ErrFailed {
				t.Fatalf("biz fail = %v", err)
			}
		}
		if execFailRuns != 1 {
			t.Fatalf("Executed=true ErrFailed ran %d times, want 1", execFailRuns)
		}

		// 4. Failed frame commit (Gen >= nextGen && PresentedGen < nextGen) returns ErrFailed and replays.
		commitRuns := 0
		w.mu.Lock()
		w.actFn = func(corebridge.AgentActRequest) corebridge.AgentExecResult {
			commitRuns++
			w.mu.Lock()
			w.waitState.Gen = 5
			w.waitState.PresentedGen = 4
			w.mu.Unlock()
			return corebridge.AgentExecResult{NextGen: 5, Executed: true}
		}
		w.mu.Unlock()
		p4 := agent.ActParams{Rev: 1, Target: "b", Op: agent.OpActivate, RequestID: "frame-fail"}
		for range 2 {
			if _, err := c.Act(p4); agent.ErrorCode(err) != agent.ErrFailed {
				t.Fatalf("frame fail = %v", err)
			}
		}
		if commitRuns != 1 {
			t.Fatalf("frame fail ran %d times, want 1", commitRuns)
		}

		// 5. Timeout must NOT enter replay cache.
		timeoutRuns := 0
		w.mu.Lock()
		w.actFn = func(corebridge.AgentActRequest) corebridge.AgentExecResult {
			timeoutRuns++
			w.mu.Lock()
			w.waitState.Stable = false
			w.waitState.WaitersReady = false
			w.mu.Unlock()
			return corebridge.AgentExecResult{NextGen: 9, Executed: true}
		}
		w.mu.Unlock()
		p5 := agent.ActParams{Rev: 1, Target: "b", Op: agent.OpActivate, RequestID: "timeout-key"}
		for range 2 {
			if _, err := c.Act(p5); agent.ErrorCode(err) != agent.ErrTimeout {
				t.Fatalf("timeout = %v", err)
			}
		}
		if timeoutRuns != 2 {
			t.Fatalf("timeout was cached: runs=%d, want 2", timeoutRuns)
		}

		// 6. Success (Err == nil) with Executed=false MUST still enter replay cache for idempotency and conflict detection.
		noopRuns := 0
		w.mu.Lock()
		w.waitState.Stable = true
		w.waitState.WaitersReady = true
		w.waitState.Gen = 1
		w.waitState.PresentedGen = 1
		w.actFn = func(corebridge.AgentActRequest) corebridge.AgentExecResult {
			noopRuns++
			return corebridge.AgentExecResult{NextGen: 1, Executed: false}
		}
		w.mu.Unlock()
		p6 := agent.ActParams{Rev: 1, Target: "b", Op: agent.OpActivate, RequestID: "noop-ok"}
		for range 2 {
			if res, err := c.Act(p6); err != nil || !res.OK {
				t.Fatalf("noop ok replay = %+v, %v", res, err)
			}
		}
		if noopRuns != 1 {
			t.Fatalf("noop success ran %d times, want 1", noopRuns)
		}
		conflict := p6
		conflict.Op = agent.OpFocus
		if _, err := c.Act(conflict); agent.ErrorCode(err) != agent.ErrBadRequest {
			t.Fatalf("conflict against cached noop success = %v, want ErrBadRequest", err)
		}

		// 7. Failed commit followed by window close (Closed=true, Gen>=NextGen, PresentedGen<NextGen) returns ErrFailed and replays.
		closedCommitRuns := 0
		w.mu.Lock()
		w.actFn = func(corebridge.AgentActRequest) corebridge.AgentExecResult {
			closedCommitRuns++
			w.mu.Lock()
			w.info.Closed = true
			w.waitState.Closed = true
			w.waitState.HasPresented = true
			w.waitState.Gen = 12
			w.waitState.PresentedGen = 11
			w.mu.Unlock()
			return corebridge.AgentExecResult{NextGen: 12, Executed: true}
		}
		w.mu.Unlock()
		p7 := agent.ActParams{Rev: 1, Target: "b", Op: agent.OpActivate, RequestID: "closed-commit-fail"}
		if _, err := c.Act(p7); agent.ErrorCode(err) != agent.ErrFailed {
			t.Fatalf("closed failed commit = %v, want ErrFailed", err)
		}
		// Restore presented state so replay hits the cache rather than failing window lookup.
		w.mu.Lock()
		w.info.Closed = false
		w.waitState.Closed = false
		w.mu.Unlock()
		if _, err := c.Act(p7); agent.ErrorCode(err) != agent.ErrFailed || closedCommitRuns != 1 {
			t.Fatalf("closed failed commit replay ran %d times, err=%v", closedCommitRuns, err)
		}
	})

	t.Run("windowless_invoke_app", func(t *testing.T) {
		t.Parallel()
		app := newMockApp(false)
		defer app.stop()
		app.actions = []corebridge.AgentActionInfo{{Name: "app.quit", Capability: corebridge.AgentCapMutate}}
		srv, err := Attach(app)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = srv.Close() }()
		c := newPipeClient(t, srv)
		if _, err := c.Hello(agent.HelloParams{Capabilities: []string{agent.CapInteract}}); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Invoke(agent.InvokeParams{Action: "missing"}); agent.ErrorCode(err) != agent.ErrNotFound {
			t.Fatalf("missing action: %v", err)
		}
		if _, err := c.Invoke(agent.InvokeParams{Action: "app.quit"}); agent.ErrorCode(err) != agent.ErrDenied {
			t.Fatalf("insufficient cap: %v", err)
		}
		c = newPipeClient(t, srv)
		if _, err := c.Hello(agent.HelloParams{Capabilities: []string{agent.CapMutate}}); err != nil {
			t.Fatal(err)
		}
		app.mu.Lock()
		app.modalBlocked = true
		app.modalBlockerID = "dlg"
		app.mu.Unlock()
		if _, err := c.Invoke(agent.InvokeParams{Action: "app.quit"}); agent.ErrorCode(err) != agent.ErrDisabled {
			t.Fatalf("app modal blocked: %v", err)
		}
		app.mu.Lock()
		app.modalBlocked = false
		app.mu.Unlock()
		if _, err := c.Invoke(agent.InvokeParams{Action: "app.quit", Target: "x"}); agent.ErrorCode(err) != agent.ErrNotFound {
			t.Fatalf("target without window: %v", err)
		}
		var (
			calls   int
			decoded struct {
				Count int `json:"count"`
			}
		)
		app.invokeAppFn = func(_ string, rawArg []byte, decodeArg func([]byte, any) error) corebridge.AgentExecResult {
			calls++
			if decodeArg == nil {
				return corebridge.AgentExecResult{Err: &corebridge.AgentError{Code: corebridge.AgentErrFailed, Message: "nil decodeArg"}}
			}
			if len(rawArg) > 0 {
				if err := decodeArg(rawArg, &decoded); err != nil {
					return corebridge.AgentExecResult{Err: &corebridge.AgentError{Code: corebridge.AgentErrBadRequest, Message: err.Error()}}
				}
			}
			return corebridge.AgentExecResult{Executed: true}
		}
		p := agent.InvokeParams{Action: "app.quit", Arg: json.RawMessage(`{"count":7}`), RequestID: "app-op"}
		for range 2 {
			if res, err := c.Invoke(p); err != nil || !res.OK {
				t.Fatalf("invokeApp: %+v, %v", res, err)
			}
		}
		if calls != 1 || decoded.Count != 7 {
			t.Fatalf("invokeApp ran %d times decoded=%+v, want 1/7", calls, decoded)
		}
	})
}

func TestWaiterLifecycleDisconnectAndAppClosing(t *testing.T) {
	t.Parallel()

	t.Run("wait_unpresented_and_close_semantics", func(t *testing.T) {
		t.Parallel()
		app := newMockApp(false)
		defer app.stop()
		w := newMockWindow(1, "splash")
		w.info.HasPresented = false
		w.waitState.HasPresented = false
		w.waitState.SemRev = 0
		w.waitState.Stable = false
		w.waitState.WaitersReady = false
		app.windows = []*mockWindow{w}
		srv, err := Attach(app)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = srv.Close() }()
		c := newPipeClient(t, srv)
		if _, err := c.Hello(agent.HelloParams{}); err != nil {
			t.Fatal(err)
		}
		// Wait is allowed on !HasPresented window.
		done := make(chan error, 1)
		go func() {
			_, err := c.Wait(agent.WaitParams{AfterRev: 0, Stable: true, TimeoutMS: 2000})
			done <- err
		}()
		waitForWaiters := func(want int) {
			t.Helper()
			waitUntil(t, time.Second, func() bool {
				ch := make(chan int, 1)
				if !app.Post(func() {
					if ws := srv.waiters[1]; ws != nil {
						ch <- len(ws.waiters)
						return
					}
					ch <- 0
				}) {
					return false
				}
				return <-ch == want
			})
		}
		waitForWaiters(1)
		// Non-AgentWindow hook calls are ignored safely.
		srv.OnWindowAdded("ignored")
		srv.OnWindowRemoved(123)
		srv.OnResolveWaiters(nil)

		w.mu.Lock()
		w.info.HasPresented = true
		w.waitState.HasPresented = true
		w.waitState.SemRev = 2
		w.waitState.Stable = true
		w.waitState.WaitersReady = true
		w.mu.Unlock()
		app.Post(func() { srv.OnResolveWaiters(w) })
		if err := <-done; err != nil {
			t.Fatalf("wait first frame err = %v", err)
		}

		// Close with AfterRev >= current rev returns ErrNotFound("window closed").
		w.mu.Lock()
		w.waitState.WaitersReady = false
		w.waitState.Stable = false
		w.mu.Unlock()
		closedErr := make(chan error, 1)
		go func() {
			_, err := c.Wait(agent.WaitParams{AfterRev: 2, TimeoutMS: 2000})
			closedErr <- err
		}()
		waitForWaiters(1)
		w.mu.Lock()
		w.info.Closed = true
		w.waitState.Closed = true
		w.mu.Unlock()
		app.Post(func() { srv.OnWindowRemoved(w) })
		if err := <-closedErr; agent.ErrorCode(err) != agent.ErrNotFound {
			t.Fatalf("closed wait err = %v, want ErrNotFound", err)
		}
	})

	t.Run("disconnect_25_sessions_no_leak", func(t *testing.T) {
		t.Parallel()
		app := newMockApp(false)
		defer app.stop()
		w := newMockWindow(1, "main")
		app.windows = []*mockWindow{w}
		srv, err := Attach(app)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = srv.Close() }()

		baseG := runtime.NumGoroutine()
		for i := range 25 {
			cc, sc := net.Pipe()
			srv.ServeConn(sc)
			c := agent.NewClient(cc, cc)
			if _, err := c.Hello(agent.HelloParams{Client: fmt.Sprintf("s-%d", i)}); err != nil {
				t.Fatal(err)
			}
			waitErr := make(chan error, 1)
			go func() {
				_, err := c.Wait(agent.WaitParams{AfterRev: 1, TimeoutMS: 60000})
				waitErr <- err
			}()
			waitUntil(t, time.Second, func() bool {
				ch := make(chan int, 1)
				if !app.Post(func() {
					if ws := srv.waiters[1]; ws != nil {
						ch <- len(ws.waiters)
						return
					}
					ch <- 0
				}) {
					return false
				}
				return <-ch == 1
			})
			_ = cc.Close()
			if err := <-waitErr; err == nil {
				t.Fatal("wait succeeded after disconnect")
			}
			waitUntil(t, time.Second, func() bool {
				srv.mu.Lock()
				sessions := len(srv.sessions)
				srv.mu.Unlock()
				ch := make(chan int, 1)
				if !app.Post(func() {
					if ws := srv.waiters[1]; ws != nil {
						ch <- len(ws.waiters)
						return
					}
					ch <- 0
				}) {
					return false
				}
				return sessions == 0 && <-ch == 0
			})
		}
		waitUntil(t, 2*time.Second, func() bool {
			return runtime.NumGoroutine() <= baseG+4
		})
	})

	t.Run("on_app_closing_defers_drain_when_in_handle", func(t *testing.T) {
		t.Parallel()
		app := newMockApp(false)
		defer app.stop()
		w := newMockWindow(1, "main")
		app.windows = []*mockWindow{w}
		srv, err := Attach(app)
		if err != nil {
			t.Fatal(err)
		}

		entered := make(chan struct{})
		release := make(chan struct{})
		w.mu.Lock()
		w.observeFn = func(bool, uint8) (corebridge.AgentObserveSnapshot, *corebridge.AgentError) {
			// Re-enter OnAppClosing on the UI thread while handle() is active.
			srv.OnAppClosing()
			srv.mu.Lock()
			stopped := srv.stopped
			srv.mu.Unlock()
			if !stopped {
				t.Error("expected server stopped after OnAppClosing")
			}
			close(entered)
			<-release
			return corebridge.AgentObserveSnapshot{
				Window: "main",
				Rev:    1,
				Frame:  1,
				Tree:   &corebridge.AgentNodeSnapshot{ID: "root", Role: "window"},
			}, nil
		}
		w.mu.Unlock()

		c := newPipeClient(t, srv)
		if _, err := c.Hello(agent.HelloParams{}); err != nil {
			t.Fatal(err)
		}
		// Seed a pending waiter on the same session so deferred closeUI cleans it.
		seeded := make(chan struct{})
		app.Post(func() {
			ws := srv.ensureWindowWaiters(1)
			var sess *session
			srv.mu.Lock()
			for s := range srv.sessions {
				sess = s
			}
			srv.mu.Unlock()
			ws.waiters = append(ws.waiters, &waiter{session: sess, done: func(uint64, bool) {}})
			close(seeded)
		})
		<-seeded

		obsDone := make(chan error, 1)
		go func() {
			_, err := c.Observe(agent.ObserveParams{})
			obsDone <- err
		}()
		<-entered
		app.rejectPost.Store(true)
		close(release)
		if err := <-obsDone; err != nil {
			t.Fatalf("in-flight observe should complete during deferred drain, got %v", err)
		}
		app.rejectPost.Store(false)
		waitLeft := make(chan int, 1)
		app.Post(func() {
			if ws := srv.waiters[1]; ws != nil {
				waitLeft <- len(ws.waiters)
				return
			}
			waitLeft <- 0
		})
		if got := <-waitLeft; got != 0 {
			t.Fatalf("expected waiter cleaned synchronously after deferred drain even when Post rejected, got %d", got)
		}
	})
}

func TestLimitsAndSlowPaths(t *testing.T) {
	t.Parallel()

	t.Run("replay_cache_bounds", func(t *testing.T) {
		t.Parallel()
		zero := newReplayCache(0)
		zero.put("a", replayEntry{})
		if _, ok := zero.get("a"); ok {
			t.Fatal("limit=0 cache stored an entry")
		}

		c := newReplayCache(maxAgentReplay)
		for i := range maxAgentReplay {
			c.put(fmt.Sprintf("k%d", i), replayEntry{agent.Response{ID: int64(i)}, agentIntent{}})
		}
		// Updating an existing key must not evict k0.
		c.put("k0", replayEntry{agent.Response{ID: 9999}, agentIntent{}})
		if e, ok := c.get("k0"); !ok || e.ID != 9999 {
			t.Fatalf("overwrite failed: %+v %v", e, ok)
		}
		// Inserting entry cap+1 evicts k0 (FIFO).
		c.put("overflow", replayEntry{agent.Response{ID: 10000}, agentIntent{}})
		if _, ok := c.get("k0"); ok {
			t.Fatal("expected k0 evicted at cap+1")
		}
		if _, ok := c.get("overflow"); !ok {
			t.Fatal("missing overflow entry")
		}
		c.reset()
		if _, ok := c.get("overflow"); ok {
			t.Fatal("entry survived reset")
		}
	})

	t.Run("budget_limits", func(t *testing.T) {
		t.Parallel()
		var b agentBudget
		for range maxAgentInFlight {
			if !b.accept() {
				t.Fatal("accept rejected within cap")
			}
		}
		if b.accept() {
			t.Fatal("accept allowed cap+1")
		}
		for range maxAgentResponses {
			if !b.enqueue(10) {
				t.Fatal("enqueue rejected within response cap")
			}
		}
		if b.enqueue(10) {
			t.Fatal("enqueue allowed response cap+1")
		}
		b = agentBudget{}
		if !b.enqueue(maxAgentResponseBytes) {
			t.Fatal("enqueue rejected exact byte cap")
		}
		if b.enqueue(1) {
			t.Fatal("enqueue allowed byte cap+1")
		}
		b.written(maxAgentResponseBytes)
		if b.responses != 0 || b.bytes != 0 || b.inFlight != -1 {
			t.Fatalf("unexpected budget after written: %+v", b)
		}
	})

	t.Run("backpressure_slow_peer", func(t *testing.T) {
		t.Parallel()
		for _, drainResponses := range []bool{false, true} {
			name, limit := "in-flight", maxAgentInFlight
			if drainResponses {
				name, limit = "responses", maxAgentResponses
			}
			t.Run(name, func(t *testing.T) {
				app := newMockApp(true)
				defer app.stop()
				var qmu sync.Mutex
				var queue []func()
				app.onPost = func(fn func()) bool {
					qmu.Lock()
					queue = append(queue, fn)
					qmu.Unlock()
					return true
				}
				srv, err := Attach(app)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = srv.Close() }()

				peer, serverConn := net.Pipe()
				defer func() { _ = peer.Close() }()
				defer func() { _ = serverConn.Close() }()
				_ = peer.SetDeadline(time.Now().Add(5 * time.Second))
				srv.ServeConn(serverConn)

				const line = "{\"id\":1,\"method\":\"windows\"}\n"
				send := func(n int) {
					t.Helper()
					if _, err := io.WriteString(peer, strings.Repeat(line, n)); err != nil {
						t.Fatal(err)
					}
				}
				take := func(n int) []func() {
					t.Helper()
					waitUntil(t, 3*time.Second, func() bool {
						qmu.Lock()
						defer qmu.Unlock()
						return len(queue) == n
					})
					qmu.Lock()
					out := queue
					queue = nil
					qmu.Unlock()
					return out
				}
				send(limit)
				work := take(limit)
				if drainResponses {
					work[0]()
					if _, err := peer.Read(make([]byte, 1)); err != nil {
						t.Fatal(err)
					}
					for _, fn := range work[1:] {
						fn()
					}
				}
				srv.mu.Lock()
				active := len(srv.sessions)
				srv.mu.Unlock()
				if active != 1 {
					t.Fatal("session closed at exact capacity")
				}
				send(1)
				if drainResponses {
					take(1)[0]()
				}
				waitUntil(t, 3*time.Second, func() bool {
					srv.mu.Lock()
					defer srv.mu.Unlock()
					return len(srv.sessions) == 0
				})
				if _, err := peer.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
					t.Fatalf("expected EOF at cap+1, got %v", err)
				}
			})
		}
	})

	t.Run("drain_waiters_cap_and_cap_plus_one", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name    string
			onClose bool
			limit   int
		}{
			{"normal_64_and_65", false, maxWaiterResolvePasses},
			{"closed_1024_and_1025", true, maxClosedWaiterPasses},
		} {
			t.Run(tc.name, func(t *testing.T) {
				app := newMockApp(true)
				defer app.stop()
				w := newMockWindow(1, "w")
				srv, err := Attach(app)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = srv.Close() }()

				var posted []func()
				app.onPost = func(fn func()) bool {
					posted = append(posted, fn)
					return true
				}
				ws := srv.ensureWindowWaiters(1)
				var resolved int
				var addNext func(remaining int)
				addNext = func(remaining int) {
					ws.waiters = append(ws.waiters, &waiter{
						done: func(uint64, bool) {
							resolved++
							if remaining > 0 {
								addNext(remaining - 1)
							}
						},
					})
				}
				addNext(tc.limit)
				srv.drainWaiters(1, ws, w, tc.onClose)
				if resolved != tc.limit || len(posted) != 1 {
					t.Fatalf("at limit: resolved=%d posted=%d, want %d/1", resolved, len(posted), tc.limit)
				}
				posted[0]()
				if resolved != tc.limit+1 || len(ws.waiters) != 0 {
					t.Fatalf("after continuation: resolved=%d remaining=%d", resolved, len(ws.waiters))
				}

				// When Post returns false at continuation, remaining waiters are cleared.
				app.onPost = func(func()) bool { return false }
				addNext(tc.limit)
				resolved = 0
				srv.drainWaiters(1, ws, w, tc.onClose)
				if len(ws.waiters) != 0 {
					t.Fatalf("expected remaining waiters cleared when Post fails, got %d", len(ws.waiters))
				}
			})
		}
	})

	t.Run("wait_timeout_diagnostics_and_start_specs", func(t *testing.T) {
		t.Parallel()
		w := newMockWindow(1, "w")
		w.waitState.Stable = false
		w.waitState.BusyTasks = 3
		msg := waitTimeoutMessage(w, &waiter{afterRev: 5, idle: true, tasks: true}, 2, 10*time.Millisecond)
		for _, sub := range []string{"rev is still 2", "frames are still pending", "3 background task(s)"} {
			if !strings.Contains(msg, sub) {
				t.Fatalf("missing %q in %q", sub, msg)
			}
		}
		w.waitState.Stable = true
		w.waitState.BusyTasks = 0
		if got := waitTimeoutMessage(w, &waiter{}, 2, 10*time.Millisecond); !strings.Contains(got, "condition not met") {
			t.Fatalf("unexpected fallback timeout msg: %q", got)
		}

		app := newMockApp(true)
		defer app.stop()
		srv, err := Attach(app)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = srv.Close() }()
		if err := srv.Start(""); err != nil {
			t.Fatalf("Start empty: %v", err)
		}
		if err := srv.Start("unix:"); err == nil {
			t.Fatal("Start(unix:) succeeded")
		}
		if err := srv.Start("tcp:127.0.0.1:0"); err == nil {
			t.Fatal("Start(tcp:...) succeeded")
		}
		// Observe error and screenshot error/nil image paths.
		app.windows = []*mockWindow{w}
		w.mu.Lock()
		w.observeFn = func(bool, uint8) (corebridge.AgentObserveSnapshot, *corebridge.AgentError) {
			return corebridge.AgentObserveSnapshot{}, &corebridge.AgentError{Code: corebridge.AgentErrFailed, Message: "obs boom"}
		}
		w.screenFn = func(bool, func(*image.RGBA, *corebridge.AgentError)) {
			// covered below
		}
		w.mu.Unlock()
		cErr := newPipeClient(t, srv)
		if _, err := cErr.Hello(agent.HelloParams{}); err != nil {
			t.Fatal(err)
		}
		if _, err := cErr.Observe(agent.ObserveParams{}); agent.ErrorCode(err) != agent.ErrFailed {
			t.Fatalf("observe error = %v", err)
		}
		w.mu.Lock()
		w.screenFn = func(_ bool, done func(*image.RGBA, *corebridge.AgentError)) {
			done(nil, &corebridge.AgentError{Code: corebridge.AgentErrFailed, Message: "shot boom"})
		}
		w.mu.Unlock()
		if _, err := cErr.Screenshot(agent.ScreenshotParams{}); agent.ErrorCode(err) != agent.ErrFailed {
			t.Fatalf("screenshot error = %v", err)
		}
		w.mu.Lock()
		w.screenFn = func(_ bool, done func(*image.RGBA, *corebridge.AgentError)) {
			done(nil, nil)
		}
		w.mu.Unlock()
		if _, err := cErr.Screenshot(agent.ScreenshotParams{}); agent.ErrorCode(err) != agent.ErrFailed {
			t.Fatalf("screenshot nil image = %v", err)
		}

		// Invalid InstanceID=0 is rejected on act/invoke/wait without panicking.
		wZero := newMockWindow(0, "zero")
		app.mu.Lock()
		app.windows = []*mockWindow{wZero}
		app.mu.Unlock()
		if _, err := cErr.Act(agent.ActParams{Window: "zero", Rev: 1, Target: "b", Op: agent.OpActivate}); agent.ErrorCode(err) != agent.ErrFailed {
			t.Fatalf("zero instance id act = %v", err)
		}
		if _, err := cErr.Wait(agent.WaitParams{Window: "zero", TimeoutMS: 20}); agent.ErrorCode(err) != agent.ErrFailed {
			t.Fatalf("zero instance id wait = %v", err)
		}
		// Malformed JSON line produces ErrBadRequest response without crashing session.
		pr, pw := io.Pipe()
		cr, cw := io.Pipe()
		srv.Serve(pr, cw)
		defer func() { _ = pw.Close() }()
		go func() {
			_, _ = io.WriteString(pw, "{bad json\n")
		}()
		buf := make([]byte, 512)
		n, err := cr.Read(buf)
		if err != nil && !errors.Is(err, io.EOF) {
			t.Fatalf("read bad json response: %v", err)
		}
		if !strings.Contains(string(buf[:n]), agent.ErrBadRequest) {
			t.Fatalf("expected bad_request for malformed line, got %q", buf[:n])
		}
		_ = cr.Close()

		// OnAppClosing sweeps stale waiters with inHandle==0 and coordinates cleanly with concurrent Close().
		appIdle := newMockApp(false)
		defer appIdle.stop()
		srvIdle, err := Attach(appIdle)
		if err != nil {
			t.Fatal(err)
		}
		idleTimer := time.AfterFunc(time.Minute, func() {})
		doneClose := make(chan struct{})
		appIdle.Post(func() {
			ws := srvIdle.ensureWindowWaiters(7)
			ws.waiters = append(ws.waiters, &waiter{timer: idleTimer, done: func(uint64, bool) {}})
			srvIdle.OnAppClosing()
			if len(srvIdle.waiters) != 0 {
				t.Errorf("expected stale waiters swept on OnAppClosing, got %d", len(srvIdle.waiters))
			}
			close(doneClose)
		})
		var wgClose sync.WaitGroup
		wgClose.Go(func() { _ = srvIdle.Close() })
		<-doneClose
		wgClose.Wait()
		if err := srvIdle.Start("unix:/tmp/after-close.sock"); err == nil {
			t.Fatal("Start after OnAppClosing succeeded")
		}
		if err := srvIdle.Start("stdio"); err == nil {
			t.Fatal("Start(stdio) after OnAppClosing succeeded")
		}

		// acceptLoop retries temporary timeout errors and always closes ln on exit.
		appFlaky := newMockApp(false)
		defer appFlaky.stop()
		srvFlaky, err := Attach(appFlaky)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = srvFlaky.Close() }()
		flaky := &flakyListener{failTimeoutCount: 2, finalErr: errors.New("fatal accept")}
		srvFlaky.acceptLoop(flaky)
		if flaky.acceptCalls.Load() != 3 || flaky.closeCalls.Load() != 1 {
			t.Fatalf("acceptLoop calls=%d close=%d, want 3/1", flaky.acceptCalls.Load(), flaky.closeCalls.Load())
		}
	})

	t.Run("stream_close_skips_std_and_dedups", func(t *testing.T) {
		t.Parallel()
		var closes atomic.Int32
		rw := &countingReadWriteCloser{closes: &closes}
		closeAgentStreams(rw, rw)
		if closes.Load() != 1 {
			t.Fatalf("shared closer closed %d times, want 1", closes.Load())
		}
		// os.Stdin / os.Stdout must never be closed.
		if !isStdFile(os.Stdin, os.Stdin) || !isStdFile(os.Stdout, os.Stdout) {
			t.Fatal("isStdFile failed to recognize std files")
		}
		closeAgentStreams(os.Stdin, os.Stdout)
	})
}

type countingReadWriteCloser struct {
	closes *atomic.Int32
}

func (c *countingReadWriteCloser) Read([]byte) (int, error)    { return 0, io.EOF }
func (c *countingReadWriteCloser) Write(p []byte) (int, error) { return len(p), nil }
func (c *countingReadWriteCloser) Close() error {
	c.closes.Add(1)
	return nil
}

type timeoutNetError struct{}

func (timeoutNetError) Error() string   { return "temporary timeout" }
func (timeoutNetError) Timeout() bool   { return true }
func (timeoutNetError) Temporary() bool { return true }

type flakyListener struct {
	failTimeoutCount int32
	finalErr         error
	acceptCalls      atomic.Int32
	closeCalls       atomic.Int32
}

func (l *flakyListener) Accept() (net.Conn, error) {
	n := l.acceptCalls.Add(1)
	if n <= l.failTimeoutCount {
		return nil, timeoutNetError{}
	}
	return nil, l.finalErr
}

func (l *flakyListener) Close() error {
	l.closeCalls.Add(1)
	return nil
}

func (l *flakyListener) Addr() net.Addr { return &net.UnixAddr{Name: "flaky", Net: "unix"} }

type stubCloseListener struct {
	closeErr   error
	closeCalls atomic.Int32
}

func (l *stubCloseListener) Accept() (net.Conn, error) { return nil, net.ErrClosed }
func (l *stubCloseListener) Close() error {
	l.closeCalls.Add(1)
	return l.closeErr
}
func (l *stubCloseListener) Addr() net.Addr { return &net.UnixAddr{Name: "stub", Net: "unix"} }

func TestR3CloseAndLifecycleHardening(t *testing.T) {
	t.Parallel()

	t.Run("once_close_listener_filters_err_closed", func(t *testing.T) {
		t.Parallel()
		closedInner := &stubCloseListener{closeErr: net.ErrClosed}
		ln := &onceCloseListener{Listener: closedInner}
		var wg sync.WaitGroup
		errs := make([]error, 2)
		for i := range 2 {
			wg.Go(func() { errs[i] = ln.Close() })
		}
		wg.Wait()
		if closedInner.closeCalls.Load() != 1 || errs[0] != nil || errs[1] != nil {
			t.Fatalf("closeCalls=%d errs=%v, want 1 / nil", closedInner.closeCalls.Load(), errs)
		}

		wantErr := errors.New("real close error")
		realInner := &stubCloseListener{closeErr: wantErr}
		ln2 := &onceCloseListener{Listener: realInner}
		if err := ln2.Close(); !errors.Is(err, wantErr) {
			t.Fatalf("first close err = %v, want %v", err, wantErr)
		}
		if err := ln2.Close(); !errors.Is(err, wantErr) || realInner.closeCalls.Load() != 1 {
			t.Fatalf("second close err = %v calls = %d", err, realInner.closeCalls.Load())
		}
	})

	t.Run("zero_value_and_reentrant_detach", func(t *testing.T) {
		t.Parallel()
		var zero Server
		if err := zero.Close(); err != nil {
			t.Fatalf("zero Server.Close() = %v", err)
		}
		zero.OnAppClosing()

		var srv *Server
		var detaches atomic.Int32
		app := &attachRaceApp{
			mockApp: newMockApp(false),
			attachFn: func(hook corebridge.AgentHook) (func(), error) {
				return func() {
					detaches.Add(1)
					if srv != nil {
						_ = srv.Close()
						srv.OnAppClosing()
					}
				}, nil
			},
		}
		defer app.stop()
		var err error
		srv, err = Attach(app)
		if err != nil {
			t.Fatal(err)
		}
		if err := srv.Close(); err != nil {
			t.Fatalf("reentrant Close = %v", err)
		}
		if detaches.Load() != 1 {
			t.Fatalf("detach ran %d times, want 1", detaches.Load())
		}
	})

	t.Run("inflight_listen_cancel_waits_for_close", func(t *testing.T) {
		t.Parallel()
		app := newMockApp(false)
		defer app.stop()
		srv, err := Attach(app)
		if err != nil {
			t.Fatal(err)
		}
		entered := make(chan struct{})
		release := make(chan struct{})
		stub := &stubCloseListener{}
		srv.listenSocketFn = func(string) (net.Listener, error) {
			close(entered)
			<-release
			return stub, nil
		}

		startErr := make(chan error, 1)
		go func() { startErr <- srv.Start("unix:/tmp/ignored.sock") }()
		<-entered

		closeDone := make(chan error, 1)
		go func() { closeDone <- srv.Close() }()
		waitUntil(t, time.Second, func() bool {
			srv.mu.Lock()
			defer srv.mu.Unlock()
			return srv.stopped
		})
		close(release)
		if err := <-closeDone; err != nil {
			t.Fatalf("Close = %v", err)
		}
		if stub.closeCalls.Load() != 1 {
			t.Fatalf("expected listener closed before Close returned, calls=%d", stub.closeCalls.Load())
		}
		srv.mu.Lock()
		leftLn := srv.listener
		srv.mu.Unlock()
		if leftLn != nil {
			t.Fatal("expected listener cleared after Close")
		}
		if err := <-startErr; err == nil {
			t.Fatal("expected canceled Start to return error")
		}
	})

	t.Run("concurrent_close_in_handle_and_app_closing_sweeps_waiters", func(t *testing.T) {
		t.Parallel()
		app := newMockApp(false)
		defer app.stop()
		w := newMockWindow(1, "main")
		app.windows = []*mockWindow{w}
		srv, err := Attach(app)
		if err != nil {
			t.Fatal(err)
		}
		entered := make(chan struct{})
		closed := make(chan struct{})
		handleDone := make(chan struct{})
		var sweptWhileInHandle atomic.Bool
		w.mu.Lock()
		w.observeFn = func(bool, uint8) (corebridge.AgentObserveSnapshot, *corebridge.AgentError) {
			defer close(handleDone)
			close(entered)
			<-closed
			// inHandle > 0 and sess.closed == true: sweepWaitersForDrain must drop it immediately.
			srv.sweepWaitersForDrain(false)
			sweptWhileInHandle.Store(len(srv.waiters) == 0)
			return corebridge.AgentObserveSnapshot{
				Window: "main",
				Rev:    1,
				Frame:  1,
				Tree:   &corebridge.AgentNodeSnapshot{ID: "root", Role: "window"},
			}, nil
		}
		w.mu.Unlock()

		c := newPipeClient(t, srv)
		if _, err := c.Hello(agent.HelloParams{}); err != nil {
			t.Fatal(err)
		}
		seeded := make(chan struct{})
		app.Post(func() {
			ws := srv.ensureWindowWaiters(1)
			var sess *session
			srv.mu.Lock()
			for s := range srv.sessions {
				sess = s
			}
			srv.mu.Unlock()
			ws.waiters = append(ws.waiters, &waiter{session: sess, timer: time.AfterFunc(time.Minute, func() {}), done: func(uint64, bool) {}})
			close(seeded)
		})
		<-seeded

		obsErr := make(chan error, 1)
		go func() {
			_, err := c.Observe(agent.ObserveParams{})
			obsErr <- err
		}()
		<-entered
		if err := srv.Close(); err != nil {
			t.Fatal(err)
		}
		close(closed)
		<-handleDone
		<-obsErr
		if !sweptWhileInHandle.Load() {
			t.Fatal("expected sweepWaitersForDrain to clear closed session waiter while inHandle > 0")
		}

		// Also verify handle() defer invokes closeUI() when sess.closed is true and drainPending == false.
		app2 := newMockApp(false)
		defer app2.stop()
		w2 := newMockWindow(2, "w2")
		app2.windows = []*mockWindow{w2}
		srv2, err := Attach(app2)
		if err != nil {
			t.Fatal(err)
		}
		entered2 := make(chan struct{})
		release2 := make(chan struct{})
		handleDone2 := make(chan struct{})
		w2.mu.Lock()
		w2.observeFn = func(bool, uint8) (corebridge.AgentObserveSnapshot, *corebridge.AgentError) {
			defer close(handleDone2)
			close(entered2)
			<-release2
			return corebridge.AgentObserveSnapshot{
				Window: "w2",
				Rev:    1,
				Frame:  1,
				Tree:   &corebridge.AgentNodeSnapshot{ID: "root", Role: "window"},
			}, nil
		}
		w2.mu.Unlock()
		c2 := newPipeClient(t, srv2)
		if _, err := c2.Hello(agent.HelloParams{}); err != nil {
			t.Fatal(err)
		}
		seeded2 := make(chan struct{})
		app2.Post(func() {
			ws := srv2.ensureWindowWaiters(2)
			var sess *session
			srv2.mu.Lock()
			for s := range srv2.sessions {
				sess = s
			}
			srv2.mu.Unlock()
			ws.waiters = append(ws.waiters, &waiter{session: sess, timer: time.AfterFunc(time.Minute, func() {}), done: func(uint64, bool) {}})
			close(seeded2)
		})
		<-seeded2
		obsErr2 := make(chan error, 1)
		go func() {
			_, err := c2.Observe(agent.ObserveParams{})
			obsErr2 <- err
		}()
		<-entered2
		app2.rejectPost.Store(true)
		if err := srv2.Close(); err != nil {
			t.Fatal(err)
		}
		close(release2)
		<-handleDone2
		<-obsErr2
		app2.rejectPost.Store(false)
		ch := make(chan int, 1)
		app2.Post(func() {
			if ws := srv2.waiters[2]; ws != nil {
				ch <- len(ws.waiters)
				return
			}
			ch <- 0
		})
		if got := <-ch; got != 0 {
			t.Fatalf("expected handle defer closeUI to clear waiter on closed session, got %d", got)
		}
	})
}

func TestToAgentNodeRelationAndProvenanceRedaction(t *testing.T) {
	t.Parallel()

	if got := toAgentNode(nil, true); got != nil {
		t.Fatalf("toAgentNode(nil) = %+v, want nil", got)
	}
	origLbl := []string{"lbl-1"}
	origDesc := []string{"desc-1"}
	src := &corebridge.AgentNodeSnapshot{
		ID:   "root",
		Role: "window",
		Children: []*corebridge.AgentNodeSnapshot{
			{
				ID:                  "lbl-priv",
				Role:                "textfield",
				Label:               "Secret label",
				Value:               "public-value",
				Description:         "public-desc",
				InlineSemantics:     []corebridge.AgentInlineSemanticSpan{{Start: 0, End: 6, Role: "code"}},
				LabelledBy:          origLbl,
				DescribedBy:         origDesc,
				LabelDerivedPrivate: true,
			},
			{
				ID:                        "desc-priv",
				Role:                      "textfield",
				Label:                     "public-label",
				Value:                     "public-value",
				Description:               "Secret desc",
				DescribedBy:               []string{"secret-help"},
				DescriptionDerivedPrivate: true,
			},
			{
				ID:                        "both-priv",
				Role:                      "textfield",
				Label:                     "Secret label",
				Value:                     "public-value",
				Description:               "Secret desc",
				LabelledBy:                []string{"s1"},
				DescribedBy:               []string{"s2"},
				LabelDerivedPrivate:       true,
				DescriptionDerivedPrivate: true,
			},
			{
				ID:          "self-priv",
				Role:        "textfield",
				Label:       "Own label",
				Value:       "Own value",
				Description: "Own desc",
				Private:     true,
				LabelledBy:  []string{"lbl-1"},
				DescribedBy: []string{"desc-1"},
			},
			{
				ID:                  "wv-derived",
				Role:                "webview",
				Label:               "Derived wv label",
				Value:               "https://secret.example",
				LabelDerivedPrivate: true,
			},
			{
				ID:          "public-rel",
				Role:        "button",
				Label:       "Save",
				Description: "Persist",
				LabelledBy:  []string{"__ambi_ad:public"},
				DescribedBy: []string{"save-desc"},
			},
		},
	}

	red := toAgentNode(src, true)
	origLbl[0] = "mutated"
	origDesc[0] = "mutated"

	lp := red.Find("lbl-priv")
	if lp.Label != "" || lp.InlineSemantics != nil || lp.Value != "public-value" || lp.Description != "public-desc" || lp.Private {
		t.Fatalf("lbl-priv unexpected redaction: %+v", lp)
	}
	if !slices.Equal(lp.LabelledBy, []string{"lbl-1"}) || !slices.Equal(lp.DescribedBy, []string{"desc-1"}) {
		t.Fatalf("lbl-priv relation slices not cloned/preserved: %+v", lp)
	}

	dp := red.Find("desc-priv")
	if dp.Description != "" || dp.Label != "public-label" || dp.Value != "public-value" || dp.Private {
		t.Fatalf("desc-priv unexpected redaction: %+v", dp)
	}
	if !slices.Equal(dp.DescribedBy, []string{"secret-help"}) {
		t.Fatalf("desc-priv lost DescribedBy: %+v", dp)
	}

	bp := red.Find("both-priv")
	if bp.Label != "" || bp.Description != "" || bp.Value != "public-value" || bp.Private {
		t.Fatalf("both-priv unexpected redaction: %+v", bp)
	}

	sp := red.Find("self-priv")
	if sp.Label != "" || sp.Value != "" || sp.Description != "" || !sp.Private {
		t.Fatalf("self-priv unexpected redaction: %+v", sp)
	}
	if !slices.Equal(sp.LabelledBy, []string{"lbl-1"}) || !slices.Equal(sp.DescribedBy, []string{"desc-1"}) {
		t.Fatalf("self-priv lost relation IDs: %+v", sp)
	}

	wv := red.Find("wv-derived")
	if wv.Label != "" || wv.Value != "" {
		t.Fatalf("wv-derived leaked label or value: %+v", wv)
	}

	pr := red.Find("public-rel")
	if pr.Label != "Save" || pr.Description != "Persist" ||
		!slices.Equal(pr.LabelledBy, []string{"__ambi_ad:public"}) ||
		!slices.Equal(pr.DescribedBy, []string{"save-desc"}) {
		t.Fatalf("public-rel unexpectedly modified: %+v", pr)
	}

	sens := toAgentNode(src, false)
	if sens.Find("lbl-priv").Label != "Secret label" || sens.Find("desc-priv").Description != "Secret desc" || sens.Find("wv-derived").Value != "https://secret.example" {
		t.Fatalf("sensitive view unexpectedly redacted derived/webview fields")
	}
}

func TestAgentObserveRelationsAndProvenanceRedactionRPC(t *testing.T) {
	t.Parallel()

	app := newMockApp(false)
	defer app.stop()
	app.maxCap = corebridge.AgentCapSensitive
	minVal, maxVal := 0.0, 100.0
	checked, expanded := false, true
	count, rc, cc, ri, ci, idx := 5, 2, 3, 0, 1, 0
	w := newMockWindow(1, "main")
	w.tree = &corebridge.AgentNodeSnapshot{
		ID:   "root",
		Role: "window",
		Children: []*corebridge.AgentNodeSnapshot{
			{
				ID:                        "field",
				Role:                      "textfield",
				Label:                     "Derived Secret Label",
				Value:                     "42",
				ValueText:                 "forty-two",
				Description:               "Derived Secret Help",
				Placeholder:               "Enter number",
				Min:                       &minVal,
				Max:                       &maxVal,
				Bounds:                    [4]float32{1, 2, 100, 30},
				Checked:                   &checked,
				Mixed:                     false,
				Expanded:                  &expanded,
				HasPopup:                  "listbox",
				Multiselectable:           false,
				Count:                     &count,
				RowCount:                  &rc,
				ColumnCount:               &cc,
				RowIndex:                  &ri,
				ColumnIndex:               &ci,
				Index:                     &idx,
				Level:                     1,
				Disabled:                  false,
				ReadOnly:                  false,
				Required:                  true,
				Invalid:                   false,
				Orientation:               "horizontal",
				SortDirection:             "ascending",
				Live:                      "polite",
				LiveAtomic:                true,
				Focused:                   true,
				Selected:                  false,
				Secure:                    false,
				Modal:                     false,
				Busy:                      false,
				Private:                   false,
				Actions:                   []string{agent.OpFocus},
				Options:                   []string{"a", "b"},
				InlineSemantics:           []corebridge.AgentInlineSemanticSpan{{Start: 0, End: 7, Role: "code"}},
				LabelledBy:                []string{"__ambi_ad:explicit", "lbl-node"},
				DescribedBy:               []string{"desc-node"},
				LabelDerivedPrivate:       true,
				DescriptionDerivedPrivate: true,
			},
		},
	}
	app.windows = []*mockWindow{w}

	srv, err := Attach(app)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()

	low := newPipeClient(t, srv)
	if _, err := low.Hello(agent.HelloParams{Capabilities: []string{agent.CapRead}}); err != nil {
		t.Fatal(err)
	}
	lowObs, err := low.Observe(agent.ObserveParams{})
	if err != nil {
		t.Fatal(err)
	}
	lowField := lowObs.Tree.Find("field")
	if lowField == nil {
		t.Fatal("missing field in low-priv observe")
	}
	if lowField.Label != "" || lowField.Description != "" || lowField.InlineSemantics != nil {
		t.Fatalf("low-priv leaked derived private text: %+v", lowField)
	}
	if lowField.Value != "42" || lowField.Private {
		t.Fatalf("low-priv altered host non-private fields: %+v", lowField)
	}
	if !slices.Equal(lowField.LabelledBy, []string{"__ambi_ad:explicit", "lbl-node"}) ||
		!slices.Equal(lowField.DescribedBy, []string{"desc-node"}) {
		t.Fatalf("low-priv altered relation IDs: %+v", lowField)
	}
	rawJSON, err := json.Marshal(lowField)
	if err != nil {
		t.Fatal(err)
	}
	jsStr := string(rawJSON)
	if strings.Contains(jsStr, "DerivedPrivate") || strings.Contains(jsStr, "derived_private") {
		t.Fatalf("internal provenance leaked into wire JSON: %s", jsStr)
	}
	if !strings.Contains(jsStr, `"labelled_by":["__ambi_ad:explicit","lbl-node"]`) ||
		!strings.Contains(jsStr, `"described_by":["desc-node"]`) {
		t.Fatalf("missing wire relation fields in %s", jsStr)
	}

	sens := newPipeClient(t, srv)
	if _, err := sens.Hello(agent.HelloParams{Capabilities: []string{agent.CapSensitive}}); err != nil {
		t.Fatal(err)
	}
	sensObs, err := sens.Observe(agent.ObserveParams{})
	if err != nil {
		t.Fatal(err)
	}
	sensField := sensObs.Tree.Find("field")
	if sensField == nil || sensField.Label != "Derived Secret Label" || sensField.Description != "Derived Secret Help" || len(sensField.InlineSemantics) != 1 {
		t.Fatalf("sensitive observe unexpectedly redacted: %+v", sensField)
	}
}
