//go:build linux && !android && (amd64 || arm64)

package accesskit

import (
	"slices"
	"testing"
)

func TestUnixProductionSymbols(t *testing.T) {
	var lib Library
	want := []string{
		"accesskit_unix_adapter_new",
		"accesskit_unix_adapter_free",
		"accesskit_unix_adapter_update_if_active",
		"accesskit_unix_adapter_update_window_focus_state",
		"accesskit_unix_adapter_set_root_window_bounds",
	}
	var got []string
	for _, binding := range append(lib.common.table(), lib.platform.table()...) {
		if binding.name == "accesskit_unix_adapter_debug" {
			t.Fatal("the production loader binds the debug symbol")
		}
	}
	for _, binding := range lib.platform.table() {
		got = append(got, binding.name)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("Unix symbols = %v, want %v", got, want)
	}
}
