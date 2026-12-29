package agentserver

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/corebridge"
)

func capName(c uint8) string {
	switch c {
	case corebridge.AgentCapRead:
		return agent.CapRead
	case corebridge.AgentCapInteract:
		return agent.CapInteract
	case corebridge.AgentCapMutate:
		return agent.CapMutate
	case corebridge.AgentCapSensitive:
		return agent.CapSensitive
	default:
		return fmt.Sprintf("unknown(%d)", c)
	}
}

func parseCapability(name string) (uint8, bool) {
	switch name {
	case agent.CapRead:
		return corebridge.AgentCapRead, true
	case agent.CapInteract:
		return corebridge.AgentCapInteract, true
	case agent.CapMutate:
		return corebridge.AgentCapMutate, true
	case agent.CapSensitive:
		return corebridge.AgentCapSensitive, true
	default:
		return 0, false
	}
}

func parseRawJSONString(raw []byte) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return "", false
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return "", false
	}
	return s, true
}

func windowPresented(w corebridge.AgentWindow) bool {
	if w == nil {
		return false
	}
	info := w.Info()
	return !info.Closed && info.HasPresented
}

func (sess *session) fail(req agent.Request, code, msg string) {
	sess.out(agent.Response{ID: req.ID, Error: &agent.Error{Code: code, Message: msg}})
}

func (sess *session) ok(req agent.Request, v any) {
	raw, err := json.Marshal(v)
	if err != nil {
		sess.fail(req, agent.ErrFailed, err.Error())
		return
	}
	sess.out(agent.Response{ID: req.ID, Result: raw})
}

func (sess *session) decode(req agent.Request, v any) bool {
	if len(req.Params) == 0 {
		return true
	}
	if err := json.Unmarshal(req.Params, v); err != nil {
		sess.fail(req, agent.ErrBadRequest, err.Error())
		return false
	}
	return true
}

func (sess *session) effectiveGranted() uint8 {
	liveMax, _ := sess.server.runtime.AgentCapabilities()
	return min(sess.granted, liveMax)
}

func (sess *session) require(c uint8) *agent.Error {
	if !sess.hello {
		return &agent.Error{Code: agent.ErrDenied, Message: "call hello first"}
	}
	if c > sess.effectiveGranted() {
		return &agent.Error{Code: agent.ErrDenied, Message: "requires capability " + capName(c)}
	}
	return nil
}

func (sess *session) requireOn(w corebridge.AgentWindow, c, hiddenMax uint8) *agent.Error {
	if e := sess.require(c); e != nil {
		return e
	}
	info := w.Info()
	if info.Hidden && c > hiddenMax {
		return &agent.Error{
			Code:    agent.ErrDenied,
			Message: fmt.Sprintf("window %s is hidden: capability is limited to %s", info.ID, capName(hiddenMax)),
		}
	}
	return nil
}

func (sess *session) windowList() []agent.WindowInfo {
	raw := sess.server.runtime.AgentWindows()
	out := make([]agent.WindowInfo, 0, len(raw))
	for _, info := range raw {
		if info.Closed {
			continue
		}
		out = append(out, agent.WindowInfo{
			ID:     info.ID,
			Title:  info.Title,
			Kind:   info.Kind,
			Hidden: info.Hidden,
			Parent: info.Parent,
			Modal:  info.Modal,
		})
	}
	return out
}

func (sess *session) actionsUpTo(maxCap uint8) []agent.ActionInfo {
	raw := sess.server.runtime.AgentActionsUpTo(maxCap)
	out := make([]agent.ActionInfo, 0, len(raw))
	for _, a := range raw {
		// Defensively filter even if the runtime returns higher-capability entries.
		if a.Capability > maxCap {
			continue
		}
		out = append(out, agent.ActionInfo{
			Name:       a.Name,
			Capability: capName(a.Capability),
			HasArg:     a.HasArg,
		})
	}
	return out
}

func (sess *session) handle(req agent.Request) {
	if sess.closed.Load() || sess.drainPending {
		return
	}
	sess.inHandle++
	defer func() {
		sess.inHandle--
		if sess.inHandle != 0 {
			return
		}
		if sess.drainPending {
			sess.server.maybeAdvanceSessionDrain(sess)
			return
		}
		if sess.closed.Load() {
			sess.closeUI()
		}
	}()
	if req.Method != "hello" {
		if e := sess.require(corebridge.AgentCapRead); e != nil {
			sess.fail(req, e.Code, e.Message)
			return
		}
	}
	switch req.Method {
	case "hello":
		sess.handleHello(req)
	case "windows":
		sess.handleWindows(req)
	case "observe":
		sess.handleObserve(req)
	case "screenshot":
		sess.handleScreenshot(req)
	case "wait":
		sess.handleWait(req)
	case "act":
		sess.handleAct(req)
	case "invoke":
		sess.handleInvoke(req)
	default:
		sess.fail(req, agent.ErrBadRequest, "unknown method "+req.Method)
	}
}

func (sess *session) handleHello(req agent.Request) {
	var p agent.HelloParams
	if !sess.decode(req, &p) {
		return
	}
	maxCap, _ := sess.server.runtime.AgentCapabilities()
	negotiated := corebridge.AgentCapRead
	for _, c := range p.Capabilities {
		if cp, ok := parseCapability(c); ok && cp <= maxCap && cp > negotiated {
			negotiated = cp
		}
	}
	if !sess.hello {
		sess.hello = true
		sess.granted = negotiated
	} else {
		sess.granted = min(sess.granted, negotiated)
	}
	effCap := sess.effectiveGranted()
	res := agent.HelloResult{
		Protocol: agent.Protocol,
		App:      sess.server.runtime.AppName(),
		Windows:  sess.windowList(),
		Actions:  sess.actionsUpTo(effCap),
	}
	for c := corebridge.AgentCapRead; c <= effCap; c++ {
		res.Granted = append(res.Granted, capName(c))
	}
	sess.ok(req, res)
}

func (sess *session) handleWindows(req agent.Request) {
	var p struct{}
	if !sess.decode(req, &p) {
		return
	}
	sess.ok(req, agent.WindowsResult{Windows: sess.windowList()})
}

func (sess *session) handleObserve(req agent.Request) {
	var p agent.ObserveParams
	if !sess.decode(req, &p) {
		return
	}
	w := sess.server.runtime.AgentWindow(p.Window)
	if !windowPresented(w) {
		sess.fail(req, agent.ErrNotFound, "no presented window")
		return
	}
	w.FlushDiscreteInput()
	if !windowPresented(w) {
		sess.fail(req, agent.ErrNotFound, "no presented window")
		return
	}
	effCap := sess.effectiveGranted()
	redactPrivate := effCap < corebridge.AgentCapSensitive
	snap, aerr := w.Observe(redactPrivate, effCap)
	if aerr != nil {
		sess.fail(req, aerr.Code, aerr.Message)
		return
	}
	if snap.Tree == nil {
		sess.fail(req, agent.ErrNotFound, "no presented window")
		return
	}
	tree := toAgentNode(snap.Tree, redactPrivate)
	if p.Root != "" {
		if tree = tree.Find(p.Root); tree == nil {
			sess.fail(req, agent.ErrNotFound, w.NoElementMessage(p.Root))
			return
		}
	}
	sess.ok(req, agent.ObserveResult{
		Window: snap.Window,
		Rev:    snap.Rev,
		Frame:  snap.Frame,
		Focus:  snap.Focus,
		Tree:   tree.Prune(p.MaxDepth),
		Busy:   snap.BusyTasks > 0,
		Tasks:  snap.BusyTasks,
	})
}

func (sess *session) handleScreenshot(req agent.Request) {
	var p agent.ScreenshotParams
	if !sess.decode(req, &p) {
		return
	}
	w := sess.server.runtime.AgentWindow(p.Window)
	if !windowPresented(w) {
		sess.fail(req, agent.ErrNotFound, "no presented window")
		return
	}
	w.FlushDiscreteInput()
	if !windowPresented(w) {
		sess.fail(req, agent.ErrNotFound, "no presented window")
		return
	}
	rev := w.WaitState().SemRev
	redactPrivate := sess.effectiveGranted() < corebridge.AgentCapSensitive
	w.Screenshot(redactPrivate, func(img *image.RGBA, aerr *corebridge.AgentError) {
		if sess.closed.Load() {
			return
		}
		if aerr != nil {
			sess.fail(req, aerr.Code, aerr.Message)
			return
		}
		if img == nil {
			sess.fail(req, agent.ErrFailed, "empty screenshot")
			return
		}
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			sess.fail(req, agent.ErrFailed, err.Error())
			return
		}
		b := img.Bounds()
		sess.ok(req, agent.ScreenshotResult{
			Rev:    rev,
			Width:  b.Dx(),
			Height: b.Dy(),
			PNG:    buf.Bytes(),
		})
	})
}

func (sess *session) handleWait(req agent.Request) {
	var p agent.WaitParams
	if !sess.decode(req, &p) {
		return
	}
	w := sess.server.runtime.AgentWindow(p.Window)
	if w == nil {
		sess.fail(req, agent.ErrNotFound, "no window")
		return
	}
	if w.Info().InstanceID == 0 {
		sess.fail(req, agent.ErrFailed, "invalid window instance id")
		return
	}
	timeout := time.Duration(p.TimeoutMS) * time.Millisecond
	if timeout <= 0 {
		timeout = defaultActTimeout
	}
	wt := &waiter{
		afterRev: p.AfterRev,
		idle:     p.Idle || p.Stable,
		tasks:    p.Idle,
		session:  sess,
	}
	wt.done = func(rev uint64, timedOut bool) {
		if timedOut {
			sess.fail(req, agent.ErrTimeout, waitTimeoutMessage(w, wt, rev, timeout))
			return
		}
		if w.Info().Closed && p.AfterRev != 0 && rev <= p.AfterRev {
			sess.fail(req, agent.ErrNotFound, "window closed")
			return
		}
		sess.ok(req, agent.WaitResult{Rev: rev})
	}
	sess.server.addWaiter(w, wt, timeout)
}

func (sess *session) handleAct(req agent.Request) {
	var p agent.ActParams
	if !sess.decode(req, &p) {
		return
	}
	valStr, valIsStr := parseRawJSONString(p.Value)
	op := agentOperation{window: p.Window, target: p.Target, name: p.Op, rev: p.Rev, arg: p.Value}
	preAuth := func(w corebridge.AgentWindow, busy bool) *agent.Error {
		_, hiddenMax := sess.server.runtime.AgentCapabilities()
		minCap := corebridge.AgentCapInteract
		if busy {
			minCap = max(minCap, w.BusyActRequiredCap(p.Rev, p.Target, p.Op))
		}
		return sess.requireOn(w, minCap, hiddenMax)
	}
	sess.once(req, p.RequestID, op, preAuth, func(w corebridge.AgentWindow) corebridge.AgentExecResult {
		_, hiddenMax := sess.server.runtime.AgentCapabilities()
		return w.Act(corebridge.AgentActRequest{
			Rev:           p.Rev,
			Target:        p.Target,
			Op:            p.Op,
			Value:         p.Value,
			ValueString:   valStr,
			ValueIsString: valIsStr,
			GrantedCap:    sess.effectiveGranted(),
			HiddenMaxCap:  hiddenMax,
		})
	}, nil)
}

func (sess *session) handleInvoke(req agent.Request) {
	var p agent.InvokeParams
	if !sess.decode(req, &p) {
		return
	}
	op := agentOperation{window: p.Window, target: p.Target, name: p.Action, arg: p.Arg}
	preAuth := func(w corebridge.AgentWindow, _ bool) *agent.Error {
		meta, ok := sess.server.runtime.AgentLookupAction(p.Action)
		if !ok {
			return nil
		}
		_, hiddenMax := sess.server.runtime.AgentCapabilities()
		return sess.requireOn(w, meta.Capability, hiddenMax)
	}
	sess.once(req, p.RequestID, op, preAuth, func(w corebridge.AgentWindow) corebridge.AgentExecResult {
		_, hiddenMax := sess.server.runtime.AgentCapabilities()
		return w.Invoke(corebridge.AgentInvokeRequest{
			Action:       p.Action,
			Arg:          p.Arg,
			DecodeArg:    json.Unmarshal,
			Target:       p.Target,
			GrantedCap:   sess.effectiveGranted(),
			HiddenMaxCap: hiddenMax,
		})
	}, func() corebridge.AgentExecResult {
		return sess.invokeApp(p)
	})
}

func (sess *session) invokeApp(p agent.InvokeParams) corebridge.AgentExecResult {
	meta, ok := sess.server.runtime.AgentLookupAction(p.Action)
	if !ok {
		return corebridge.AgentExecResult{Err: &corebridge.AgentError{
			Code:    corebridge.AgentErrNotFound,
			Message: "no action " + p.Action,
		}}
	}
	if e := sess.require(meta.Capability); e != nil {
		return corebridge.AgentExecResult{Err: &corebridge.AgentError{Code: e.Code, Message: e.Message}}
	}
	if blockerID, blocked := sess.server.runtime.AgentAppModalBlocker(); blocked {
		return corebridge.AgentExecResult{Err: &corebridge.AgentError{
			Code:    corebridge.AgentErrDisabled,
			Message: fmt.Sprintf("application is blocked by modal window %s", blockerID),
		}}
	}
	if p.Target != "" {
		return corebridge.AgentExecResult{Err: &corebridge.AgentError{
			Code:    corebridge.AgentErrNotFound,
			Message: "no window is open for target " + p.Target,
		}}
	}
	return sess.server.runtime.AgentInvokeApp(p.Action, p.Arg, json.Unmarshal)
}

func actOKResponse(id int64, rev uint64) agent.Response {
	raw, err := json.Marshal(agent.ActResult{OK: true, Rev: rev})
	if err != nil {
		return agent.Response{ID: id, Error: &agent.Error{Code: agent.ErrFailed, Message: err.Error()}}
	}
	return agent.Response{ID: id, Result: raw}
}

func (sess *session) once(
	req agent.Request,
	requestID string,
	operation agentOperation,
	preAuth func(w corebridge.AgentWindow, busy bool) *agent.Error,
	execFn func(w corebridge.AgentWindow) corebridge.AgentExecResult,
	noWindow func() corebridge.AgentExecResult,
) {
	w := sess.server.runtime.AgentWindow(operation.window)
	var instanceID uint64
	if w != nil {
		instanceID = w.Info().InstanceID
		if instanceID == 0 {
			sess.fail(req, agent.ErrFailed, "invalid window instance id")
			return
		}
	}
	pending, replayed := sess.beginOnce(req, requestID, operation, instanceID)
	if replayed {
		return
	}
	record := func(resp agent.Response, executed bool) {
		sess.finishOnce(requestID, pending, resp, executed)
	}

	if w == nil && operation.window == "" && noWindow != nil {
		res := noWindow()
		if res.Err != nil {
			record(agent.Response{ID: req.ID, Error: &agent.Error{Code: res.Err.Code, Message: res.Err.Message}}, res.Executed)
			return
		}
		record(actOKResponse(req.ID, 0), res.Executed)
		return
	}
	if !windowPresented(w) {
		record(agent.Response{ID: req.ID, Error: &agent.Error{Code: agent.ErrNotFound, Message: "no presented window"}}, false)
		return
	}
	busy := w.WaitState().BusyForAgent
	// Check authorization before BusyForAgent so denied callers never receive a transient busy failure.
	// On idle windows, act defers OpSetValue -> Mutate to core so ErrStale/ErrNotFound/ErrDisabled
	// take precedence over ErrDenied per ADR-004 and D3424 #1.
	if preAuth != nil {
		if e := preAuth(w, busy); e != nil {
			record(agent.Response{ID: req.ID, Error: e}, false)
			return
		}
	}
	if busy {
		// Transient busy rejections never enter the replay cache (WO12-R10-P0-07).
		record(agent.Response{ID: req.ID, Error: &agent.Error{Code: agent.ErrFailed, Message: "window is busy"}}, false)
		return
	}

	res := execFn(w)
	if res.Err != nil {
		record(agent.Response{ID: req.ID, Error: &agent.Error{Code: res.Err.Code, Message: res.Err.Message}}, res.Executed)
		return
	}
	sess.awaitExecSettlement(req, w, res, record)
}

func (sess *session) awaitExecSettlement(
	req agent.Request,
	w corebridge.AgentWindow,
	res corebridge.AgentExecResult,
	record func(resp agent.Response, executed bool),
) {
	timeout := sess.server.actTimeout
	wt := &waiter{
		afterGen:       res.NextGen,
		idle:           true,
		tasks:          false,
		execSettlement: true,
		session:        sess,
	}
	wt.done = func(rev uint64, timedOut bool) {
		if timedOut {
			record(agent.Response{ID: req.ID, Error: &agent.Error{
				Code:    agent.ErrTimeout,
				Message: waitTimeoutMessage(w, wt, rev, timeout),
			}}, false)
			return
		}
		st := w.WaitState()
		// A failed build consumes a generation while keeping the prior presented frame.
		// Check even if the window subsequently closed so failed commits never cache OK.
		if st.Gen >= res.NextGen && (!st.HasPresented || st.PresentedGen < res.NextGen) {
			record(agent.Response{ID: req.ID, Error: &agent.Error{
				Code:    agent.ErrFailed,
				Message: "the action may have run, but its frame failed to commit",
			}}, res.Executed)
			return
		}
		record(actOKResponse(req.ID, rev), res.Executed)
	}
	sess.server.addWaiter(w, wt, timeout)
}
