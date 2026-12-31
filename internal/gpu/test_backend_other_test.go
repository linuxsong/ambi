//go:build !wasm && !android && !ios && !(darwin && arm64) && !(windows && (amd64 || arm64)) && !(linux && (amd64 || arm64))

package gpu

import (
	"fmt"
	"runtime"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

func openNativeTestDevice(tb testing.TB) webgpu.RenderDevice {
	tb.Helper()
	skipOrRequireGPU(tb, fmt.Errorf("native GPU backend unsupported on %s/%s", runtime.GOOS, runtime.GOARCH))
	return nil
}
