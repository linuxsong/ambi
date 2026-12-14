package ui

import (
	"errors"
	"fmt"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

// GPUStage identifies where a GPU failure happened.
type GPUStage int

const (
	// GPUStageLibrary indicates that wgpu-native was missing, had the wrong ABI
	// version or missing symbols, or failed to create a WebGPU instance.
	GPUStageLibrary GPUStage = iota + 1
	// GPUStageAdapter indicates that no usable adapter was available on the
	// platform backend after filtering and compatibility checks.
	GPUStageAdapter
	// GPUStageDevice indicates that every candidate adapter failed to create a
	// logical device or queue.
	GPUStageDevice
	// GPUStageSurface indicates that a window surface could not be created,
	// configured, or presented after bounded retries.
	GPUStageSurface
	// GPUStageDeviceLost indicates that the graphics device was lost during
	// execution and bounded recovery gave up.
	GPUStageDeviceLost
)

// String returns the canonical lowercase stage name.
func (s GPUStage) String() string {
	switch s {
	case GPUStageLibrary:
		return "library"
	case GPUStageAdapter:
		return "adapter"
	case GPUStageDevice:
		return "device"
	case GPUStageSurface:
		return "surface"
	case GPUStageDeviceLost:
		return "device-lost"
	default:
		return fmt.Sprintf("GPUStage(%d)", int(s))
	}
}

// GPUError reports a GPU failure at a specific stage. errors.Is(err, ErrNoRenderer)
// is true for every GPUError.
type GPUError struct {
	Stage GPUStage
	Err   error
}

// Error formats the stage and underlying cause.
func (e *GPUError) Error() string {
	if e == nil {
		return "<nil>"
	}
	if e.Err == nil {
		return "ui: gpu " + e.Stage.String() + " error"
	}
	return fmt.Sprintf("ui: gpu %s: %s", e.Stage.String(), e.Err.Error())
}

// Unwrap returns the underlying cause error.
func (e *GPUError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// Is matches ErrNoRenderer so callers checking errors.Is(err, ErrNoRenderer)
// continue to handle all GPU failures.
func (e *GPUError) Is(target error) bool {
	if e == nil {
		return false
	}
	return target == ErrNoRenderer
}

// SetGPUErrorDialog controls the built-in fatal GPU error dialog on desktop.
// Set it during app setup. Headless mode and AMBI_GPU_ERROR_DIALOG=0 take precedence.
func (a *App) SetGPUErrorDialog(enabled bool) {
	a.gpuErrorDialogOff = !enabled
}

func gpuStageFromWebGPU(stage webgpu.Stage) (GPUStage, bool) {
	switch stage {
	case webgpu.StageLibrary:
		return GPUStageLibrary, true
	case webgpu.StageAdapter:
		return GPUStageAdapter, true
	case webgpu.StageDevice:
		return GPUStageDevice, true
	case webgpu.StageSurface:
		return GPUStageSurface, true
	case webgpu.StageDeviceLost:
		return GPUStageDeviceLost, true
	default:
		return 0, false
	}
}

// wrapGPUError returns err as a *GPUError, preferring any existing *GPUError or
// inner webgpu.StageError over defaultStage.
func wrapGPUError(defaultStage GPUStage, err error) *GPUError {
	if err == nil {
		return nil
	}
	var existing *GPUError
	if errors.As(err, &existing) && existing != nil && existing.Stage != 0 {
		return existing
	}
	stage := defaultStage
	if ws, ok := webgpu.StageOf(err); ok {
		if mapped, ok := gpuStageFromWebGPU(ws); ok {
			stage = mapped
		}
	}
	if stage == 0 {
		stage = GPUStageDevice
	}
	return &GPUError{Stage: stage, Err: err}
}

func isGlobalStartupStage(stage GPUStage) bool {
	switch stage {
	case GPUStageLibrary, GPUStageAdapter, GPUStageDevice:
		return true
	default:
		return false
	}
}

func wrapOffscreenRenderError(deviceFailed bool, err error) error {
	if err == nil {
		return nil
	}
	if _, ok := webgpu.StageOf(err); ok {
		return wrapGPUError(GPUStageDevice, err)
	}
	if deviceFailed {
		return wrapGPUError(GPUStageDeviceLost, err)
	}
	// Preserve non-GPU argument errors (e.g. nil scene or invalid dimensions)
	// without falsely wrapping them as *GPUError / ErrNoRenderer.
	return err
}
