// Package corebridge connects ambi/core with sibling packages (ambi/dev and
// ambi/desktop) and internal/agentserver without introducing import cycles,
// leaking internal types in godoc, or holding global runtime state.
//
// This package is strictly stdlib-only and stores only a single stateless
// function table registered once by ambi/core during initialization.
package corebridge

import (
	"reflect"
	"sync/atomic"
)

// Extractor holds the stateless factory callbacks registered once by ambi/core.
// It must never capture global runtime instances or mutable state.
type Extractor struct {
	AppBridge    func(app any) AppHandle
	NewHeadless  func(cfg HeadlessConfig) HeadlessHandle
	EncodeLocale func(locale any) LocaleDTO
}

var registered atomic.Pointer[Extractor]

// Register installs the single stateless core runtime extractor.
// It panics if e is missing any callback or if an extractor is already registered.
func Register(e Extractor) {
	if e.AppBridge == nil || e.NewHeadless == nil || e.EncodeLocale == nil {
		panic("corebridge: incomplete extractor registration")
	}
	copied := e
	if !registered.CompareAndSwap(nil, &copied) {
		panic("corebridge: extractor already registered")
	}
}

// AppBridge returns an instance-scoped AppHandle bound to app.
// Nil and typed-nil values return nil even before Register is called.
// For non-nil values, AppBridge panics if Register has not been called yet.
// If app is non-nil but does not match the registered runtime type, the
// extractor returns nil.
func AppBridge(app any) AppHandle {
	if isNilInstance(app) {
		return nil
	}
	return loadExtractor().AppBridge(app)
}

// NewHeadless constructs a new headless window handle using the registered
// core runtime extractor. It panics if Register has not been called yet.
func NewHeadless(cfg HeadlessConfig) HeadlessHandle {
	return loadExtractor().NewHeadless(cfg)
}

// EncodeLocale converts a core.Locale value into a lossless LocaleDTO using
// the registered core runtime extractor. It panics if Register has not been
// called yet.
func EncodeLocale(locale any) LocaleDTO {
	return loadExtractor().EncodeLocale(locale)
}

func loadExtractor() *Extractor {
	ext := registered.Load()
	if ext == nil {
		panic("corebridge: core runtime not registered")
	}
	return ext
}

// isNilInstance reports whether v is an untyped nil or a typed nil for any
// nillable Go kind handled by the bridge contract.
func isNilInstance(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Map, reflect.Func, reflect.Chan:
		return rv.IsNil()
	default:
		return false
	}
}

// DeliverSecondInstance forwards a secondary-instance payload to app if its
// AppHandle implements ActivationBridge. Nil and typed-nil values return false.
func DeliverSecondInstance(app any, payload SecondInstancePayload) bool {
	ab, ok := AppBridge(app).(ActivationBridge)
	if !ok || isNilInstance(ab) {
		return false
	}
	return ab.DeliverSecondInstance(payload)
}
