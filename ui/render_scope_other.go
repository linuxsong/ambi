//go:build !(darwin && !ios && arm64)

package ui

func withRenderThreadScope(fn func()) {
	if fn != nil {
		fn()
	}
}

func withRenderConfigureScope(fn func() error) error {
	if fn == nil {
		return nil
	}
	return fn()
}

func flushRenderTransaction() {}
