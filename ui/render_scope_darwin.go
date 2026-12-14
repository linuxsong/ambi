//go:build darwin && !ios && arm64

package ui

import "github.com/linuxsong/ambi/internal/platform/darwin"

func withRenderThreadScope(fn func()) {
	darwin.WithAutoreleasePool(fn)
}

func withRenderConfigureScope(fn func() error) error {
	return darwin.WithMetalConfigureTransaction(fn)
}

func flushRenderTransaction() {
	darwin.FlushPendingTransaction()
}
