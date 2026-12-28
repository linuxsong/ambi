package core

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"
)

// Capability classifies what an action is allowed to do.
type Capability uint8

const (
	// Read observes UI state without mutating it.
	Read Capability = iota
	// Interact changes view state only (focus, selection, scrolling, filters).
	Interact
	// Mutate changes application data.
	Mutate
	// Sensitive covers destructive or privileged actions.
	Sensitive
)

// String returns the canonical protocol name for c.
func (c Capability) String() string {
	switch c {
	case Read:
		return "read"
	case Interact:
		return "interact"
	case Mutate:
		return "mutate"
	default:
		return "sensitive"
	}
}

// ActionDescriptor identifies a declared action (*Action or *ActionOf[T])
// without exposing its concrete argument type.
type ActionDescriptor interface {
	Name() string
	actionMeta() *actionMeta
}

// ActionCall is an action invocation carrying optional typed argument data.
type ActionCall interface {
	Name() string
	actionName() string
	actionCap() Capability
	actionArg() any
	actionMeta() *actionMeta
}

// ActionHandler binds an action descriptor to an executable handler callback.
type ActionHandler struct {
	name string
	meta *actionMeta
	run  func(cx *Cx, arg any) error
}

func (h ActionHandler) valid() bool {
	return h.meta != nil && h.meta.name != "" && h.run != nil
}

func (h ActionHandler) validateError() error {
	if h.meta != nil && h.meta.name == "" {
		return errors.New("core: action has no name")
	}
	return errors.New("core: invalid action handler")
}

type actionMeta struct {
	name   string
	cap    Capability
	argTyp reflect.Type
	decode func(raw []byte, decodeArg func(raw []byte, dst any) error) (any, error)
}

type actionSkip struct {
	bindings bool
	win      *Window
}

type windowAction struct {
	meta *actionMeta
	seq  uint64
}

var (
	unnamedActionMeta    = &actionMeta{}
	conflictedActionMeta = &actionMeta{}
)

func isEmptyActionCall(c ActionCall) bool {
	return c == nil || c.actionMeta() == nil || c.actionMeta().name == ""
}

func isValidMountedAction(name string, meta *actionMeta) bool {
	return name != "" && meta != nil && meta != conflictedActionMeta
}

func actionCallMeta(c ActionCall) *actionMeta {
	if isEmptyActionCall(c) {
		return nil
	}
	return c.actionMeta()
}

func actionDescriptorMeta(desc ActionDescriptor) *actionMeta {
	if desc == nil {
		return nil
	}
	meta := desc.actionMeta()
	if meta == nil || meta.name == "" {
		return nil
	}
	return meta
}

func interactHasActions(ic *interactCold) bool {
	return ic != nil && (ic.declaredAction != nil || !isEmptyActionCall(ic.actionCall) || len(ic.actionHandlers) > 0 || len(ic.wrapActionHandlers) > 0)
}

func actionHandlersMetaEqual(a, b []ActionHandler) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].meta != b[i].meta || a[i].valid() != b[i].valid() {
			return false
		}
	}
	return true
}

type actionRegistry struct {
	active       map[string]*actionMeta
	registered   map[string]*actionMeta
	bindings     map[string]*actionMeta
	nextSeq      uint64
	reportedErrs []error
	reportBase   int
}

func (a *App) ensureActions() *actionRegistry {
	if a.actions == nil {
		a.actions = &actionRegistry{active: make(map[string]*actionMeta)}
	}
	return a.actions
}

func (a *App) resolveAction(name string, skip actionSkip) *actionMeta {
	if a == nil {
		return nil
	}
	if r := a.actions; r != nil {
		if m := r.registered[name]; m != nil {
			return m
		}
	}
	if h, ok := a.actionHandlers[name]; ok && h.meta != nil {
		return h.meta
	}
	if !skip.bindings && a.actions != nil {
		if m := a.actions.bindings[name]; m != nil {
			return m
		}
	}
	var best windowAction
	for _, w := range a.windows {
		if w == nil || w == skip.win || w.closed || len(w.mountedActions) == 0 {
			continue
		}
		wa, ok := w.mountedActions[name]
		if !ok || !isValidMountedAction(name, wa.meta) {
			continue
		}
		if best.meta == nil || wa.seq < best.seq {
			best = wa
		}
	}
	return best.meta
}

func (a *App) lookupAction(name string) *actionMeta {
	if a == nil || a.actions == nil {
		return nil
	}
	return a.actions.active[name]
}

func (a *App) unchangedSourceAction(skip actionSkip, meta *actionMeta) bool {
	if a == nil || meta == nil || !skip.bindings || a.actions == nil {
		return false
	}
	return a.actions.bindings[meta.name] == meta && a.lookupAction(meta.name) == meta
}

func (a *App) recomputeAction(name string) {
	m := a.resolveAction(name, actionSkip{})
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
	for name, meta := range metas {
		r.bindings[name] = meta
		a.recomputeAction(name)
	}
}

func (a *App) checkScopedAction(meta *actionMeta, skip actionSkip, seen map[string]*actionMeta) error {
	if meta == nil {
		return nil
	}
	if meta.name == "" {
		return errors.New("core: action has no name")
	}
	if seen != nil {
		if prev := seen[meta.name]; prev != nil && prev != meta {
			return fmt.Errorf("core: conflicting definitions for action %q", meta.name)
		}
	}
	if existing := a.resolveAction(meta.name, skip); existing != nil && existing != meta && !a.unchangedSourceAction(skip, meta) {
		return fmt.Errorf("core: conflicting definitions for action %q", meta.name)
	}
	if seen != nil {
		seen[meta.name] = meta
	}
	return nil
}

func recordMountedActionMeta(meta *actionMeta, mounted *map[string]*actionMeta, errs *[]error) {
	if meta == nil || meta.name == "" {
		return
	}
	if *mounted == nil {
		*mounted = make(map[string]*actionMeta)
	}
	prev, ok := (*mounted)[meta.name]
	if !ok {
		(*mounted)[meta.name] = meta
		return
	}
	if prev == meta || prev == conflictedActionMeta {
		return
	}
	(*mounted)[meta.name] = conflictedActionMeta
	*errs = append(*errs, fmt.Errorf("core: conflicting definitions for action %q", meta.name))
}

func walkMountedActions(n *RenderNode, mounted *map[string]*actionMeta, errs *[]error) {
	if n == nil || n.flags&(flagDead|flagHidden) != 0 {
		return
	}
	if n.isOverlayHost() {
		if ov := n.overlayCold(); ov == nil || ov.state != overlayActive {
			return
		}
	}
	if n.cold != nil && n.cold.interact != nil {
		ic := n.cold.interact
		if ic.declaredAction != nil {
			recordMountedActionMeta(ic.declaredAction, mounted, errs)
		}
		if !isEmptyActionCall(ic.actionCall) {
			recordMountedActionMeta(ic.actionCall.actionMeta(), mounted, errs)
		}
		for _, h := range ic.actionHandlers {
			if h.valid() {
				recordMountedActionMeta(h.meta, mounted, errs)
			}
		}
		for _, h := range ic.wrapActionHandlers {
			if h.valid() {
				recordMountedActionMeta(h.meta, mounted, errs)
			}
		}
	}
	for _, ch := range n.children {
		walkMountedActions(ch, mounted, errs)
	}
}

func collectWindowMountedActions(root *RenderNode) (map[string]*actionMeta, []error) {
	var mounted map[string]*actionMeta
	var errs []error
	walkMountedActions(root, &mounted, &errs)
	return mounted, errs
}

func sameWindowActions(old map[string]windowAction, mounted map[string]*actionMeta) bool {
	validCount := 0
	for name, meta := range mounted {
		if !isValidMountedAction(name, meta) {
			continue
		}
		validCount++
		wa, ok := old[name]
		if !ok || wa.meta != meta {
			return false
		}
	}
	return validCount == len(old)
}

func (a *App) syncWindowActions(win *Window, mounted map[string]*actionMeta) []error {
	if a == nil || !a.isAlive() || win == nil || win.closed {
		return nil
	}
	old := win.mountedActions
	if sameWindowActions(old, mounted) {
		return nil
	}
	var next map[string]windowAction
	var errs []error
	for name, meta := range mounted {
		if !isValidMountedAction(name, meta) {
			continue
		}
		if prev, ok := old[name]; ok && prev.meta == meta {
			if next == nil {
				next = make(map[string]windowAction)
			}
			next[name] = prev
			continue
		}
		if other := a.resolveAction(name, actionSkip{win: win}); other != nil && other != meta {
			errs = append(errs, fmt.Errorf("core: conflicting definitions for action %q", name))
		}
		r := a.ensureActions()
		r.nextSeq++
		if next == nil {
			next = make(map[string]windowAction)
		}
		next[name] = windowAction{meta: meta, seq: r.nextSeq}
	}
	win.mountedActions = next
	for name := range old {
		if _, ok := next[name]; !ok {
			a.recomputeAction(name)
		}
	}
	for name, wa := range next {
		if prev, ok := old[name]; !ok || prev.meta != wa.meta {
			a.recomputeAction(name)
		}
	}
	return errs
}

func (a *App) removeWindowActions(win *Window) {
	if win == nil {
		return
	}
	old := win.mountedActions
	win.mountedActions = nil
	if a == nil || !a.isAlive() || len(old) == 0 {
		return
	}
	for name := range old {
		a.recomputeAction(name)
	}
}

func (w *Window) syncMountedActions(root *RenderNode) {
	if w == nil || w.closed || w.app == nil || !w.app.isAlive() || w.pipeline == nil || w.pipeline.tree == nil || !w.pipeline.tree.actionsDirty {
		return
	}
	w.pipeline.tree.actionsDirty = false
	mounted, sameWinErrs := collectWindowMountedActions(root)
	crossErrs := w.app.syncWindowActions(w, mounted)
	for _, err := range sameWinErrs {
		if w.closed || !w.app.isAlive() {
			return
		}
		w.reportWindowError(err)
	}
	for _, err := range crossErrs {
		if w.closed || !w.app.isAlive() {
			return
		}
		w.reportWindowError(err)
	}
}

// RegisterActions registers application-scoped action descriptors so they are
// validated against conflicts even without key bindings or handlers.
func (a *App) RegisterActions(actions ...ActionDescriptor) {
	if a == nil {
		return
	}
	checkWriteAllowed(a, "App.RegisterActions")
	if !a.isAlive() {
		return
	}
	var errs []error
	for _, act := range actions {
		if act == nil {
			continue
		}
		meta := act.actionMeta()
		if meta == nil {
			continue
		}
		if err := a.checkScopedAction(meta, actionSkip{}, nil); err != nil {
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
		if !a.isAlive() {
			break
		}
		a.recordAppError(err)
	}
}

// On registers an application-scoped action handler. Invalid handlers or
// handlers whose action name conflicts with another descriptor instance are
// rejected and recorded in diagnostics without mutating existing registrations.
func (a *App) On(h ActionHandler) {
	if a == nil {
		return
	}
	checkWriteAllowed(a, "App.On")
	if !h.valid() {
		a.recordAppError(h.validateError())
		return
	}
	if err := a.checkScopedAction(h.meta, actionSkip{}, nil); err != nil {
		a.recordAppError(err)
		return
	}
	if a.actionHandlers == nil {
		a.actionHandlers = make(map[string]ActionHandler)
	}
	a.actionHandlers[h.name] = h
	a.recomputeAction(h.name)
}

// Action is a named action descriptor without an argument.
// Methods on *Action are nil-safe.
type Action struct{ meta *actionMeta }

// NewAction returns a named action descriptor without panicking on empty names
// so actions may be declared as package variables.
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

func (a *Action) actionName() string { return a.Name() }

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

// Handle returns an ActionHandler binding a to fn.
func (a *Action) Handle(fn func(cx *Cx) error) ActionHandler {
	if a.Name() == "" {
		return ActionHandler{meta: unnamedActionMeta}
	}
	if fn == nil {
		return ActionHandler{name: a.meta.name, meta: a.meta}
	}
	return ActionHandler{
		name: a.meta.name,
		meta: a.meta,
		run: func(cx *Cx, _ any) error {
			return fn(cx)
		},
	}
}

// ActionOf is a named action descriptor carrying an argument of type T.
// Methods on *ActionOf[T] are nil-safe.
type ActionOf[T any] struct{ meta *actionMeta }

// NewActionOf returns a named action descriptor with an argument of type T.
// Empty names do not panic so descriptors may be declared as package variables.
func NewActionOf[T any](name string, c Capability) *ActionOf[T] {
	meta := &actionMeta{name: name, cap: c, argTyp: reflect.TypeFor[T]()}
	meta.decode = func(raw []byte, decodeArg func(raw []byte, dst any) error) (any, error) {
		if rawArgMissing(meta.argTyp, raw) {
			return nil, actionArgError{fmt.Errorf("action %s: missing argument: %w", name, ErrInvalidInput)}
		}
		if decodeArg == nil {
			return nil, actionArgError{fmt.Errorf("action %s: missing decoder: %w", name, ErrInvalidInput)}
		}
		var v T
		if err := decodeArg(raw, &v); err != nil {
			return nil, actionArgError{fmt.Errorf("action %s: bad argument: %w", name, err)}
		}
		return typedActionArg[T]{value: v}, nil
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

// typedActionArg keeps typed local and decoded arguments distinct from raw payloads.
type typedActionArg[T any] struct{ value T }

// With returns an ActionCall invoking a with argument v.
func (a *ActionOf[T]) With(v T) ActionCall {
	if a.Name() == "" {
		return argCall{meta: unnamedActionMeta}
	}
	return argCall{meta: a.meta, arg: typedActionArg[T]{value: v}}
}

// Handle returns an ActionHandler binding a to fn.
func (a *ActionOf[T]) Handle(fn func(cx *Cx, v T) error) ActionHandler {
	if a.Name() == "" {
		return ActionHandler{meta: unnamedActionMeta}
	}
	if fn == nil {
		return ActionHandler{name: a.meta.name, meta: a.meta}
	}
	return ActionHandler{
		name: a.meta.name,
		meta: a.meta,
		run: func(cx *Cx, arg any) error {
			switch v := arg.(type) {
			case typedActionArg[T]:
				return fn(cx, v.value)
			case nil:
				return actionArgError{fmt.Errorf("action %s: missing argument: %w", a.meta.name, ErrInvalidInput)}
			default:
				return actionArgError{fmt.Errorf("action %s: argument has type %T", a.meta.name, arg)}
			}
		},
	}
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
	default:
		return false
	}
}

func rawArgMissing(argTyp reflect.Type, raw []byte) bool {
	if argTyp == nil {
		return false
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return true
	}
	return bytes.Equal(trimmed, []byte("null")) && !nullableKind(argTyp)
}

// ErrInvalidInput marks an action error caused by invalid user or caller input.
var ErrInvalidInput = errors.New("invalid input")

// ErrNoHandler reports that no handler on the dispatch path handled an action.
type ErrNoHandler struct {
	Action string
}

// Error implements error.
func (e ErrNoHandler) Error() string {
	return "core: no handler for action " + e.Action
}

var (
	_ ActionDescriptor = (*Action)(nil)
	_ ActionCall       = (*Action)(nil)
	_ ActionDescriptor = (*ActionOf[int])(nil)
	_ ActionCall       = argCall{}
)
