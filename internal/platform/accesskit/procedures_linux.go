//go:build linux && !android && (amd64 || arm64)

package accesskit

import "sync"

type platformProcedures struct {
	newAdapter        func(activation, activationData, action, actionData, deactivation, deactivationData uintptr) uintptr
	freeAdapter       func(adapter uintptr)
	updateIfActive    func(adapter, factory, factoryData uintptr)
	updateWindowFocus func(adapter uintptr, focused bool)
	setWindowBounds   func(adapter uintptr, outer, inner rect)
	callbackOnce      sync.Once
	callbacks         unixCallbacks
}

func (p *platformProcedures) table() []symbolBinding {
	return []symbolBinding{
		{"accesskit_unix_adapter_new", &p.newAdapter},
		{"accesskit_unix_adapter_free", &p.freeAdapter},
		{"accesskit_unix_adapter_update_if_active", &p.updateIfActive},
		{"accesskit_unix_adapter_update_window_focus_state", &p.updateWindowFocus},
		{"accesskit_unix_adapter_set_root_window_bounds", &p.setWindowBounds},
	}
}

func (p *platformProcedures) optionalTable() []symbolBinding { return nil }
