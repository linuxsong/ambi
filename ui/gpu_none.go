//go:build !((darwin && !ios && arm64) || (linux && !android && (amd64 || arm64)) || (windows && amd64))

package ui

func newGPUBackend() gpuBackend { return nil }
