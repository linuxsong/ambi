//go:build !darwin || !arm64 || ios

package metalnative

import (
	"fmt"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

// Available reports whether the native Metal backend is supported on the
// current build target.
func Available() bool { return false }

// Device is a placeholder on targets that do not support the native Metal backend.
type Device struct{}

// Open returns ErrUnsupported wrapped with StageAdapter on non-darwin/arm64 targets.
func Open() (*Device, error) {
	dev, _, err := OpenWithOptions(OpenOptions{})
	return dev, err
}

// OpenWithOptions returns ErrUnsupported wrapped with StageAdapter on non-darwin/arm64 targets.
func OpenWithOptions(opts OpenOptions) (*Device, *OpenReport, error) {
	err := webgpu.WrapStage(webgpu.StageAdapter, fmt.Errorf("%w: %w", webgpu.ErrNoAdapter, ErrUnsupported))
	rep := &OpenReport{
		FormatVersion: DiagnosticReportVersion,
		Backend:       webgpu.BackendMetal,
		AdapterFilter: resolveAdapterFilter(opts).raw,
		MaxInFlight:   normalizeMaxInFlight(opts.MaxInFlight),
		ErrorStage:    webgpu.StageAdapter,
		Error:         err.Error(),
	}
	return nil, rep, err
}
