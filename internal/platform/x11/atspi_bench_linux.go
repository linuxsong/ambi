//go:build ambi_atspi_bench && linux && !android && (amd64 || arm64)

package x11

import (
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

// BenchmarkFrame dispatches a pending frame on the X11 thread at a fixed
// refresh tick so frame work can be measured without sleeping between ticks.
func BenchmarkFrame(backend platform.Platform, now time.Time) {
	backend.(*plat).deliverFrames(now)
}

// BenchmarkIterations reads the event-loop counter on the X11 thread.
func BenchmarkIterations(backend platform.Platform) uint64 {
	return backend.(*plat).iterations
}
