//go:build windows && (amd64 || arm64)

package accesskit

import "sync"

// optLResult matches C struct accesskit_opt_lresult on 64-bit Windows:
//
//	struct accesskit_opt_lresult {
//	    bool has_value;
//	    // 7 bytes padding
//	    LRESULT value;
//	};
type optLResult struct {
	hasValue bool
	_        [7]byte
	value    uintptr
}

const (
	// windowsAdapterOptionRefuseNonClientSupport asks the Windows UIA provider
	// to include ProviderOptions_RefuseNonClientSupport so Overlay title bar
	// windows do not duplicate caption controls from the default non-client proxy.
	windowsAdapterOptionRefuseNonClientSupport uint32 = 1 << 0

	uiaRootObjectID int32 = -25 // UiaRootObjectId
	objIDClient     int32 = -4  // OBJID_CLIENT
)

type windowsCallbacks struct {
	activation uintptr
	factory    uintptr
	action     uintptr
}

type platformProcedures struct {
	newAdapter     func(hwnd uintptr, focused bool, action, userdata uintptr) uintptr
	freeAdapter    func(adapter uintptr)
	updateIfActive func(adapter, factory, userdata uintptr) uintptr
	updateFocus    func(adapter uintptr, focused bool) uintptr
	handleWMGetObj func(adapter, wParam, lParam, activation, userdata uintptr) optLResult
	raiseEvents    func(events uintptr)

	// Optional fork extension symbols for ProviderOptions::RefuseNonClientSupport
	// (ADR-030 Overlay title bar). Official accesskit-c 0.23.2 omits both symbols;
	// WindowsAdapter creation degrades cleanly to standard ServerSideProvider.
	setRefuseNonClientSupport func(adapter uintptr, refuse bool)
	newAdapterWithOptions     func(hwnd uintptr, focused bool, options uint32, action, userdata uintptr) uintptr

	callbackOnce sync.Once
	callbacks    windowsCallbacks
}

func (p *platformProcedures) table() []symbolBinding {
	return []symbolBinding{
		{"accesskit_windows_adapter_new", &p.newAdapter},
		{"accesskit_windows_adapter_free", &p.freeAdapter},
		{"accesskit_windows_adapter_update_if_active", &p.updateIfActive},
		{"accesskit_windows_adapter_update_window_focus_state", &p.updateFocus},
		{"accesskit_windows_adapter_handle_wm_getobject", &p.handleWMGetObj},
		{"accesskit_windows_queued_events_raise", &p.raiseEvents},
	}
}

func (p *platformProcedures) optionalTable() []symbolBinding {
	return []symbolBinding{
		{"accesskit_windows_adapter_set_refuse_non_client_support", &p.setRefuseNonClientSupport},
		{"accesskit_windows_adapter_new_with_options", &p.newAdapterWithOptions},
	}
}

// SupportsRefuseNonClientSupport reports whether the loaded accesskit.dll
// exports an optional hook for ProviderOptions::RefuseNonClientSupport.
func (l *Library) SupportsRefuseNonClientSupport() bool {
	return l != nil && (l.platform.setRefuseNonClientSupport != nil || l.platform.newAdapterWithOptions != nil)
}
