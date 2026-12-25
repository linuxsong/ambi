//go:build linux && !android && (amd64 || arm64)

package vulkannative

import (
	"fmt"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

// Device is a Stage 0A placeholder until RenderDevice lands in Stage 1A.
type Device struct{}

// Available reports whether the system Vulkan loader (libvulkan.so.1) can be
// loaded with the required global entry points.
func Available() bool {
	_, err := defaultVulkanLoader()
	return err == nil
}

// Open returns ErrUnsupported until Stage 1A implements Vulkan device creation.
func Open() (*Device, error) {
	dev, _, err := OpenWithOptions(OpenOptions{})
	return dev, err
}

// OpenWithOptions returns ErrUnsupported wrapped with StageAdapter during Stage 0A.
func OpenWithOptions(opts OpenOptions) (*Device, *OpenReport, error) {
	filter, maxInFlight := normalizeOpenOptions(opts)
	err := webgpu.WrapStage(
		webgpu.StageAdapter,
		fmt.Errorf("%w: %w: device creation lands in Stage 1A", webgpu.ErrNoAdapter, ErrUnsupported),
	)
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
