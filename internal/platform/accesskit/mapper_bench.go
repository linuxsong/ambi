//go:build ambi_accesskit_bench

package accesskit

import "github.com/linuxsong/ambi/internal/platform"

// NewBenchmarkMapper returns the same per-window Go update used by the
// native adapter, exposing only the number of nodes it would publish.
func NewBenchmarkMapper() func(*platform.AXNode, func(string) (platform.AccessibleText, bool)) int {
	var m mapper
	return func(root *platform.AXNode, text func(string) (platform.AccessibleText, bool)) int {
		return len(m.update(root, text).nodes)
	}
}
