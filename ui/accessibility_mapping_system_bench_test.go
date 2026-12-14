//go:build ambi_accesskit_bench && !wasm && !android && !ios

package ui_test

import (
	"os"
	"testing"

	"github.com/linuxsong/ambi/internal/platform/accesskit"
	"github.com/linuxsong/ambi/ui"
)

// BenchmarkAccessibleTextSystemFontEdit uses the M5 editor's text, layout
// and scale. System-font shaping can alter the subpixel width of a line
// after text before it moves. The binding case includes the cost per run
// of constructing and destroying a real native update.
func BenchmarkAccessibleTextSystemFontEdit(b *testing.B) {
	for _, scenario := range []string{"First", "Middle", "Last", "InsertBreak", "DeleteBreak", "Append"} {
		b.Run(scenario+"/Mapper", func(b *testing.B) {
			ui.MeasureTextAreaUpdate(b, 5000, scenario, true, accesskit.NewBenchmarkMapper())
		})
		b.Run(scenario+"/Binding", func(b *testing.B) {
			lib, err := accesskit.Load()
			if err != nil {
				if os.Getenv("AMBI_ACCESSKIT_LIB") != "" {
					b.Fatal(err)
				}
				b.Skip(err)
			}
			update, err := lib.BenchmarkNativeUpdate(2)
			if err != nil {
				b.Fatal(err)
			}
			ui.MeasureTextAreaUpdate(b, 5000, scenario, true, update)
		})
	}
}
