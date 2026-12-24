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

var unnamedActionMeta = &actionMeta{}

func isEmptyActionCall(c ActionCall) bool {
	return c == nil || c.actionMeta() == nil || c.actionMeta().name == ""
}

type actionRegistry struct {
	active     map[string]*actionMeta
	registered map[string]*actionMeta
	bindings   map[string]*actionMeta
}

func (a *App) ensureActions() *actionRegistry {
	if a.actions == nil {
		a.actions = &actionRegistry{active: make(map[string]*actionMeta)}
	}
	return a.actions
}

func (a *App) resolveAction(name string, skipBindings bool) *actionMeta {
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
	if !skipBindings && a.actions != nil {
		if m := a.actions.bindings[name]; m != nil {
			return m
		}
	}
	return nil
}

func (a *App) recomputeAction(name string) {
	m := a.resolveAction(name, false)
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

func (a *App) checkScopedAction(meta *actionMeta, skipBindings bool, seen map[string]*actionMeta) error {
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
	if existing := a.resolveAction(meta.name, skipBindings); existing != nil && existing != meta {
		return fmt.Errorf("core: conflicting definitions for action %q", meta.name)
	}
	if seen != nil {
		seen[meta.name] = meta
	}
	return nil
}

// RegisterActions registers application-scoped action descriptors so they are
// validated against conflicts even without key bindings or handlers.
func (a *App) RegisterActions(actions ...ActionDescriptor) {
	if a == nil {
		return
	}
	checkWriteAllowed(a, "App.RegisterActions")
	for _, act := range actions {
		if act == nil {
			continue
		}
		meta := act.actionMeta()
		if meta == nil {
			continue
		}
		if err := a.checkScopedAction(meta, false, nil); err != nil {
			a.recordAppError(err)
			continue
		}
		r := a.ensureActions()
		if r.registered == nil {
			r.registered = make(map[string]*actionMeta)
		}
		r.registered[meta.name] = meta
		a.recomputeAction(meta.name)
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
	if err := a.checkScopedAction(h.meta, false, nil); err != nil {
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
