//go:build !(darwin && !ios && arm64 && ambi_metal_native)

package ui

func maybeRunMetalNativeGUIChild() {}
