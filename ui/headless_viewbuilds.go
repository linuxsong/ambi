//go:build ambi_metrics

package ui

import "github.com/linuxsong/ambi/internal/uibridge"

func init() {
	uibridge.RegisterViewBuilds(func(h any) int {
		hw, ok := h.(*Headless)
		if !ok || hw == nil {
			return -1
		}
		var n int
		hw.do(func() { n = hw.w.rebuiltViews })
		return n
	})
}
