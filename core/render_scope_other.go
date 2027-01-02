//go:build !(darwin && !ios && arm64)

package core

func withRenderThreadAutoreleasePool(fn func()) {
	if fn != nil {
		fn()
	}
}

func withRenderConfigureTransaction(fn func() error) error {
	if fn == nil {
		return nil
	}
	return fn()
}

func flushRenderPendingTransaction() {}
