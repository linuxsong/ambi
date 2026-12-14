//go:build darwin && !ios && (amd64 || arm64)

package inputinject

import (
	"slices"
	"testing"
)

func TestMacModifierFlagsOnRollback(t *testing.T) {
	keyEvent, setFlags, post, release := mac.keyEvent, mac.setFlags, mac.postToPid, mac.release
	t.Cleanup(func() {
		mac.keyEvent, mac.setFlags, mac.postToPid, mac.release = keyEvent, setFlags, post, release
	})
	// Fail allocation of the main key after two modifiers. No event
	// reaches the host, and the previously held Shift must stay down.
	type event struct {
		code  uint16
		down  bool
		flags uint64
	}
	var got []event
	mac.keyEvent = func(_ uintptr, code uint16, down bool) uintptr {
		if code == macKeys[KeyReturn] {
			return 0
		}
		got = append(got, event{code: code, down: down})
		return uintptr(len(got))
	}
	mac.setFlags = func(ev uintptr, flags uint64) { got[ev-1].flags = flags }
	mac.postToPid = func(int32, uintptr) {}
	mac.release = func(uintptr) {}
	w := &macWindow{mods: ModShift}
	err := w.key(KeyReturn, ModShift|ModControl|ModMeta, true)
	want := []event{
		{59, true, macFlags(ModShift | ModControl)},
		{55, true, macFlags(ModShift | ModControl | ModMeta)},
		{55, false, macFlags(ModShift | ModControl)},
		{59, false, macFlags(ModShift)},
	}
	if err == nil || w.mods != ModShift || !slices.Equal(got, want) {
		t.Fatalf("error = %v, held = %v, events = %v, want %v", err, w.mods, got, want)
	}
}
