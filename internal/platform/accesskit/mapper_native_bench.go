//go:build ambi_accesskit_bench && !wasm && !android && !ios

package accesskit

import "github.com/linuxsong/ambi/internal/platform"

// BenchmarkNativeUpdate maps a frame and constructs and frees the C update
// without creating an adapter or dispatching platform notifications.
func (lib *Library) BenchmarkNativeUpdate(scale float64) (func(*platform.AXNode, func(string) (platform.AccessibleText, bool)) int, error) {
	var free func(uintptr)
	if err := bindSymbol(lib.handle, symbolBinding{"accesskit_tree_update_free", &free}); err != nil {
		return nil, err
	}
	var m mapper
	return func(root *platform.AXNode, text func(string) (platform.AccessibleText, bool)) int {
		update := m.update(root, text)
		free(lib.common.makeUpdate(update, scale))
		return len(update.nodes)
	}, nil
}
