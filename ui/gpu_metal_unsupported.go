//go:build ambi_metal_native && !(darwin && !ios && arm64)

package ui

const _ = ambi_metal_native_is_only_supported_on_darwin_arm64
