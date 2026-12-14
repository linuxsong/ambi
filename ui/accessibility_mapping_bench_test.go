//go:build ambi_accesskit_bench

package ui_test

import (
	"strconv"
	"testing"

	"github.com/linuxsong/ambi/internal/platform/accesskit"
	"github.com/linuxsong/ambi/ui"
)

// BenchmarkAccessibleTextUpdate times the real text snapshot and its Go
// mapping after a frame has presented. Run with -benchtime=20x to bound the
// untimed layout work on the 5000-line document.
func BenchmarkAccessibleTextUpdate(b *testing.B) {
	for _, lines := range []int{50, 5000} {
		for _, scenario := range []string{"First", "Middle", "Last", "InsertBreak", "DeleteBreak", "Unrelated", "Unchanged", "SnapshotHit"} {
			b.Run(strconv.Itoa(lines)+"/"+scenario, func(b *testing.B) {
				ui.MeasureTextAreaUpdate(b, lines, scenario, false, accesskit.NewBenchmarkMapper())
			})
		}
	}
}
