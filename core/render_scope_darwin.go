//go:build darwin && !ios && arm64

package core

import "github.com/linuxsong/ambi/internal/platform/darwin"

func withRenderThreadAutoreleasePool(fn func()) {
	darwin.WithAutoreleasePool(fn)
}

func withRenderConfigureTransaction(fn func() error) error {
	return darwin.WithMetalConfigureTransaction(fn)
}

func flushRenderPendingTransaction() {
	darwin.FlushPendingTransaction()
}
