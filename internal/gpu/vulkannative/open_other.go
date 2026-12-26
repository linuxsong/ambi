//go:build !linux || android || (!amd64 && !arm64)

package vulkannative

import (
	"fmt"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

// Available reports whether the native Vulkan backend is supported on the
// current build target.
func Available() bool { return false }

// Device is a placeholder on targets that do not support the native Vulkan backend.
type Device struct{}

// Open returns ErrUnsupported wrapped with StageAdapter on non-linux desktop targets.
func Open() (*Device, error) {
	dev, _, err := OpenWithOptions(OpenOptions{})
	return dev, err
}

// OpenWithOptions returns ErrUnsupported wrapped with StageAdapter on non-linux desktop targets.
func OpenWithOptions(opts OpenOptions) (*Device, *OpenReport, error) {
	filter, maxInFlight := normalizeOpenOptions(opts)
	err := webgpu.WrapStage(webgpu.StageAdapter, fmt.Errorf("%w: %w", webgpu.ErrNoAdapter, ErrUnsupported))
	rep := &OpenReport{
		FormatVersion: DiagnosticReportVersion,
		Backend:       webgpu.BackendVulkan,
		AdapterFilter: filter,
		MaxInFlight:   maxInFlight,
		ErrorStage:    webgpu.StageAdapter,
		Error:         err.Error(),
	}
	return nil, rep, err
}
