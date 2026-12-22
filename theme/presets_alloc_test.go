//go:build !ambi_dev && !race

package theme_test

import "testing"

func TestStylePresetsZeroAllocs(t *testing.T) {
	presets := allStylePresets()
	// Warm up each lazy once cache before measuring allocations.
	for _, p := range presets {
		_ = p.build()
	}
	for _, p := range presets {
		allocs := testing.AllocsPerRun(100, func() {
			_ = p.build()
		})
		if allocs != 0 {
			t.Errorf("%s allocated %v allocs/op, want 0", p.name, allocs)
		}
	}
}
