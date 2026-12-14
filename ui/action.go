package ui

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"

	"github.com/linuxsong/ambi/agent"
)

// Capability classifies what an action can do; Agent sessions are granted a
// maximum capability.
type Capability uint8

// Capability levels, from least to most powerful. An Agent session granted
// a level may also use every level below it.
const (
	// Read observes the UI without changing it.
	Read Capability = iota
	// Interact changes only view state (focus, scrolling, selection,
	// filters), not application data.
	Interact
	// Mutate changes application data. It is the default maximum for
	// Agent sessions (see App.SetAgentCapability).
	Mutate
	// Sensitive is for destructive or privileged actions; Agents get it
	// only if the application raises the maximum.
	Sensitive
)

// String returns the protocol name of c (agent.CapRead, ...).
func (c Capability) String() string {
	switch c {
	case Read:
		return agent.CapRead
	case Interact:
		return agent.CapInteract
	case Mutate:
		return agent.CapMutate
	}
	return agent.CapSensitive
}

func parseCapability(s string) (Capability, bool) {
	switch s {
	case agent.CapRead:
		return Read, true
	case agent.CapInteract:
		return Interact, true
	case agent.CapMutate:
		return Mutate, true
	case agent.CapSensitive:
		return Sensitive, true
	}
	return 0, false
}

// ActionDescriptor identifies a declared action (*Action or *ActionOf[T])
// without exposing its concrete payload type.
type ActionDescriptor interface {
	Name() string
	actionMeta() *actionMeta
}

// ActionCall is an action ready to dispatch: an *Action, or ActionOf.With(v).
type ActionCall interface {
	// Name returns the action name.
	Name() string
	actionName() string
	actionCap() Capability
	actionArg() any
	actionMeta() *actionMeta
}

// ActionHandler binds an action to a function; register it with DivElement.On.
type ActionHandler struct {
	name string
	meta *actionMeta
	run  func(cx *Cx, arg any) error
}

type actionMeta struct {
	name   string
	cap    Capability
	argTyp reflect.Type // nil for actions without an argument
	decode func(json.RawMessage) (any, error)
}

func actionMetaOfCall(c ActionCall) *actionMeta {
	if c == nil {
		return nil
	}
	return c.actionMeta()
}

// conflictedActionMeta marks an action name mounted with conflicting descriptors
// in the same frame so frame.mountedActions is order-independent across full
// and incremental builds and never exposes either descriptor on App.actions.
var conflictedActionMeta = &actionMeta{}

type actionSourceMarker uint8

const (
	skipBindingsSource actionSourceMarker = iota + 1
	skipMenusSource
)

type windowAction struct {
	meta *actionMeta
	seq  uint64
}

type actionRegistry struct {
	active     map[string]*actionMeta
	registered map[string]*actionMeta
	bindings   map[string]*actionMeta
	menus      map[string]*actionMeta
	nextSeq    uint64
}

func (a *App) ensureActions() *actionRegistry {
	if a.actions == nil {
		a.actions = &actionRegistry{active: make(map[string]*actionMeta)}
	}
	return a.actions
}

// resolveAction returns the active descriptor for name, ignoring any source
// matching skip (skipBindingsSource, skipMenusSource, *Tray, or *windowRuntime).
func (a *App) resolveAction(name string, skip any) *actionMeta {
	r := a.actions
	if r != nil {
		if m := r.registered[name]; m != nil {
			return m
		}
	}
	if h, ok := a.handlers[name]; ok && h.meta != nil {
		return h.meta
	}
	if r != nil {
		if skip != skipBindingsSource {
			if m := r.bindings[name]; m != nil {
				return m
			}
		}
		if skip != skipMenusSource {
			if m := r.menus[name]; m != nil {
				return m
			}
		}
	}
	for _, t := range a.trays {
		if t != skip && !t.closed {
			if m := t.actions[name]; m != nil {
				return m
			}
		}
	}
	var best windowAction
	a.eachRuntime(func(w *windowRuntime) {
		if w == skip || w.closed {
			return
		}
		if wa, ok := w.mountedActions[name]; ok && (best.meta == nil || wa.seq < best.seq) {
			best = wa
		}
	})
	return best.meta
}

func (a *App) recomputeAction(name string) {
	m := a.resolveAction(name, nil)
	if m == nil {
		if a.actions != nil {
			delete(a.actions.active, name)
		}
		return
	}
	a.ensureActions().active[name] = m
}

func (a *App) recomputeActionMaps(oldMap, newMap map[string]*actionMeta) {
	for name := range oldMap {
		if newMap[name] == nil {
			a.recomputeAction(name)
		}
	}
	for name, meta := range newMap {
		if oldMap[name] != meta {
			a.recomputeAction(name)
		}
	}
}

func (a *App) replaceActionSource(dst *map[string]*actionMeta, next map[string]*actionMeta) {
	old := *dst
	if len(old) == 0 && len(next) == 0 {
		return
	}
	if len(next) == 0 {
		next = nil
	}
	*dst = next
	a.recomputeActionMaps(old, next)
}

// RegisterActions registers action descriptors at application scope so Agents
// can discover and invoke them even when not currently mounted in a window
// tree, key binding, or menu. Conflicting definitions for the same action name
// are reported to the application error channel.
func (a *App) RegisterActions(actions ...ActionDescriptor) {
	var errs []error
	for _, act := range actions {
		if act == nil {
			continue
		}
		meta := act.actionMeta()
		if meta == nil {
			continue
		}
		if err := a.checkScopedAction(meta, nil, nil); err != nil {
			errs = append(errs, err)
			continue
		}
		r := a.ensureActions()
		if r.registered == nil {
			r.registered = make(map[string]*actionMeta)
		}
		r.registered[meta.name] = meta
		a.recomputeAction(meta.name)
	}
	for _, err := range errs {
		a.reportError(err)
	}
}

func (a *App) syncBindingsActions(metas map[string]*actionMeta, replace bool) {
	if len(metas) == 0 && (!replace || a.actions == nil || len(a.actions.bindings) == 0) {
		return
	}
	r := a.ensureActions()
	if replace {
		a.replaceActionSource(&r.bindings, metas)
		return
	}
	if r.bindings == nil {
		r.bindings = make(map[string]*actionMeta, len(metas))
	}
	for name, m := range metas {
		r.bindings[name] = m
		a.recomputeAction(name)
	}
}

func (a *App) syncMenuActions(next map[string]*actionMeta) {
	if len(next) == 0 && (a.actions == nil || len(a.actions.menus) == 0) {
		return
	}
	a.replaceActionSource(&a.ensureActions().menus, next)
}

func (a *App) syncTrayActions(t *Tray, next map[string]*actionMeta) {
	old := t.actions
	if len(old) == 0 && len(next) == 0 {
		return
	}
	if len(next) == 0 {
		next = nil
	}
	t.actions = next
	a.recomputeActionMaps(old, next)
}

func (a *App) removeWindowActions(w *windowRuntime) {
	if w == nil || len(w.mountedActions) == 0 {
		return
	}
	old := w.mountedActions
	w.mountedActions = nil
	for name := range old {
		a.recomputeAction(name)
	}
}

func sameWindowActions(old map[string]windowAction, mounted map[string]*actionMeta) bool {
	valid := 0
	for name, meta := range mounted {
		if name == "" || meta == nil || meta == conflictedActionMeta {
			continue
		}
		valid++
		if wa, ok := old[name]; !ok || wa.meta != meta {
			return false
		}
	}
	return valid == len(old)
}

func (a *App) syncWindowActions(w *windowRuntime, mounted map[string]*actionMeta) []error {
	if w == nil || w.closed || sameWindowActions(w.mountedActions, mounted) {
		return nil
	}
	old := w.mountedActions
	var next map[string]windowAction
	var errs []error
	for name, meta := range mounted {
		if name == "" || meta == nil || meta == conflictedActionMeta {
			continue
		}
		if next == nil {
			next = make(map[string]windowAction, len(mounted))
		}
		prev, unchanged := old[name]
		unchanged = unchanged && prev.meta == meta
		seq := prev.seq
		if !unchanged {
			r := a.ensureActions()
			r.nextSeq++
			seq = r.nextSeq
			if other := a.resolveAction(name, w); other != nil && other != meta {
				errs = append(errs, fmt.Errorf("ui: conflicting definitions for action %q", name))
			}
		}
		next[name] = windowAction{meta: meta, seq: seq}
	}
	w.mountedActions = next
	for name := range old {
		if next[name].meta == nil {
			a.recomputeAction(name)
		}
	}
	for name, wa := range next {
		if old[name].meta != wa.meta {
			a.recomputeAction(name)
		}
	}
	return errs
}

func (a *App) lookupAction(name string) *actionMeta {
	if a.actions == nil {
		return nil
	}
	return a.actions.active[name]
}

func (a *App) unchangedSourceAction(skip any, meta *actionMeta) bool {
	if skip == nil || a.lookupAction(meta.name) != meta {
		return false
	}
	if s, ok := skip.(*Tray); ok {
		return s != nil && !s.closed && s.actions[meta.name] == meta
	}
	return a.actions != nil && (skip == skipBindingsSource && a.actions.bindings[meta.name] == meta ||
		skip == skipMenusSource && a.actions.menus[meta.name] == meta)
}

func (a *App) checkScopedAction(meta *actionMeta, skip any, seen map[string]*actionMeta) error {
	if meta == nil {
		return nil
	}
	if meta.name == "" {
		return errors.New("ui: action has no name")
	}
	if seen != nil {
		if prev := seen[meta.name]; prev != nil && prev != meta {
			return fmt.Errorf("ui: conflicting definitions for action %q", meta.name)
		}
	}
	if !a.unchangedSourceAction(skip, meta) {
		if existing := a.resolveAction(meta.name, skip); existing != nil && existing != meta {
			return fmt.Errorf("ui: conflicting definitions for action %q", meta.name)
		}
	}
	if seen != nil {
		seen[meta.name] = meta
	}
	return nil
}

func (a *App) actionsUpTo(maxCap Capability) []agent.ActionInfo {
	if a.actions == nil || len(a.actions.active) == 0 {
		return nil
	}
	out := make([]agent.ActionInfo, 0, len(a.actions.active))
	for _, m := range a.actions.active {
		if m != nil && m.cap <= maxCap {
			out = append(out, agent.ActionInfo{Name: m.name, Capability: m.cap.String(), HasArg: m.argTyp != nil})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Action is a named action without an argument. Declare actions as package
// variables or locally; actions become discoverable on an App when bound or
// mounted in a tree (by convention "area.verb").
type Action struct{ meta *actionMeta }

// NewAction returns a named action descriptor.
func NewAction(name string, c Capability) *Action {
	return &Action{meta: &actionMeta{name: name, cap: c}}
}

// Name returns the action name, or "" when a is nil.
func (a *Action) Name() string {
	if a == nil || a.meta == nil {
		return ""
	}
	return a.meta.name
}

func (a *Action) actionName() string {
	if a == nil || a.meta == nil {
		return ""
	}
	return a.meta.name
}

func (a *Action) actionCap() Capability {
	if a == nil || a.meta == nil {
		return Read
	}
	return a.meta.cap
}

func (a *Action) actionArg() any { return nil }
func (a *Action) actionMeta() *actionMeta {
	if a == nil {
		return nil
	}
	return a.meta
}

// Handle returns a handler for this action.
func (a *Action) Handle(fn func(cx *Cx) error) ActionHandler {
	if a == nil || a.meta == nil || fn == nil {
		return invalidActionHandler(a.actionMeta())
	}
	return ActionHandler{name: a.meta.name, meta: a.meta, run: func(cx *Cx, _ any) error { return fn(cx) }}
}

func invalidActionHandler(meta *actionMeta) ActionHandler {
	h := ActionHandler{meta: meta, run: func(*Cx, any) error { return errors.New("ui: invalid action handler") }}
	if meta != nil {
		h.name = meta.name
	}
	return h
}

// ActionOf is a named action carrying an argument of type T. T must be JSON
// encodable so Agents can supply it.
type ActionOf[T any] struct{ meta *actionMeta }

// NewActionOf returns a named action descriptor with an argument of type T.
func NewActionOf[T any](name string, c Capability) *ActionOf[T] {
	meta := &actionMeta{name: name, cap: c, argTyp: reflect.TypeFor[T]()}
	meta.decode = func(raw json.RawMessage) (any, error) {
		if rawArgMissing(meta.argTyp, raw) {
			return nil, actionArgError{fmt.Errorf("action %s: missing argument: %w", name, ErrInvalidInput)}
		}
		var v T
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, actionArgError{fmt.Errorf("action %s: bad argument: %w", name, err)}
		}
		return typedActionArg[T]{v}, nil
	}
	return &ActionOf[T]{meta: meta}
}

// Name returns the action name, or "" when a is nil.
func (a *ActionOf[T]) Name() string {
	if a == nil || a.meta == nil {
		return ""
	}
	return a.meta.name
}

func (a *ActionOf[T]) actionMeta() *actionMeta {
	if a == nil {
		return nil
	}
	return a.meta
}

// Keep local and already decoded values distinct from wire JSON, even
// when T is any, json.RawMessage, or a nil interface.
type typedActionArg[T any] struct{ value T }

// Keep invalid calls inspectable without a nil meta, which would bypass
// registration checks and match handlers by name alone.
var unnamedActionMeta = &actionMeta{}

// With returns a call of this action with argument v.
func (a *ActionOf[T]) With(v T) ActionCall {
	if a.Name() == "" {
		return argCall{meta: unnamedActionMeta}
	}
	return argCall{meta: a.meta, arg: typedActionArg[T]{v}}
}

type actionArgError struct{ err error }

func (e actionArgError) Error() string { return e.err.Error() }
func (e actionArgError) Unwrap() error { return e.err }

func nullableKind(t reflect.Type) bool {
	if t == nil {
		return false
	}
	switch t.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Map, reflect.Interface:
		return true
	}
	return false
}

func rawArgMissing(argTyp reflect.Type, raw json.RawMessage) bool {
	if argTyp == nil {
		return false
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return true
	}
	return bytes.Equal(trimmed, []byte("null")) && !nullableKind(argTyp)
}

// Handle returns a handler for this action.
func (a *ActionOf[T]) Handle(fn func(cx *Cx, v T) error) ActionHandler {
	if a.Name() == "" {
		return invalidActionHandler(unnamedActionMeta)
	}
	if fn == nil {
		return invalidActionHandler(a.actionMeta())
	}
	return ActionHandler{name: a.meta.name, meta: a.meta, run: func(cx *Cx, arg any) error {
		if raw, ok := arg.(json.RawMessage); ok {
			var err error
			arg, err = a.meta.decode(raw)
			if err != nil {
				return err
			}
		}
		switch v := arg.(type) {
		case typedActionArg[T]:
			return fn(cx, v.value)
		case nil:
			return actionArgError{fmt.Errorf("action %s: missing argument: %w", a.meta.name, ErrInvalidInput)}
		}
		return actionArgError{fmt.Errorf("action %s: argument has type %T", a.meta.name, arg)}
	}}
}

type argCall struct {
	meta *actionMeta
	arg  any
}

func (c argCall) Name() string            { return c.meta.name }
func (c argCall) actionName() string      { return c.meta.name }
func (c argCall) actionCap() Capability   { return c.meta.cap }
func (c argCall) actionArg() any          { return c.arg }
func (c argCall) actionMeta() *actionMeta { return c.meta }

// rawCall is an action invoked by name (Agent) with a JSON argument.
type rawCall struct {
	meta *actionMeta
	arg  json.RawMessage
}

func (c rawCall) Name() string          { return c.meta.name }
func (c rawCall) actionName() string    { return c.meta.name }
func (c rawCall) actionCap() Capability { return c.meta.cap }
func (c rawCall) actionArg() any {
	if len(c.arg) == 0 {
		return nil
	}
	return c.arg
}
func (c rawCall) actionMeta() *actionMeta { return c.meta }

// prepare decodes exactly once, before dispatch can dismiss a layer.
func (c rawCall) prepare() (ActionCall, error) {
	if c.meta.decode == nil {
		return c, nil
	}
	arg, err := c.meta.decode(c.arg)
	if err != nil {
		return nil, err
	}
	return argCall{meta: c.meta, arg: arg}, nil
}

// ErrInvalidInput marks an action error caused by the user's input (a form
// value that fails validation) that the app already shows to the user.
// Wrap it, e.g. fmt.Errorf("%w: amount must be positive", ui.ErrInvalidInput):
// the action still fails (Agents get "failed" with the message), but the
// error is not reported to OnError.
var ErrInvalidInput = errors.New("invalid input")

// ErrNoHandler is returned when no element on the dispatch path handles an action.
type ErrNoHandler struct {
	Action string // the action name
}

// Error implements error.
func (e ErrNoHandler) Error() string { return "ui: no handler for action " + e.Action }
