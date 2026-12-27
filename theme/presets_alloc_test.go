//go:build !ambi_dev && !race

package theme_test

import (
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/theme"
)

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

func TestComponentStylesPresetsZeroAllocs(t *testing.T) {
	presets := []struct {
		name  string
		build func() *core.ComponentStyles
	}{
		{"DefaultComponentStyles", theme.DefaultComponentStyles},
		{"CompactComponentStyles", theme.CompactComponentStyles},
		{"HighContrastComponentStyles", theme.HighContrastComponentStyles},
	}
	// Warm up each lazy once cache before measuring allocations.
	for _, p := range presets {
		if p.build() == nil {
			t.Fatalf("%s returned nil", p.name)
		}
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
