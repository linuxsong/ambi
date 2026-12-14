//go:build !wasm && !android && !ios && !(linux && (amd64 || arm64))

package wgpunative

import "errors"

type vulkanDriverTable struct{}

func loadVulkanDrivers(uint32) vulkanDriverTable { return vulkanDriverTable{} }

func (vulkanDriverTable) lookupDriverID(adapterSnapshot) (uint32, bool) { return 0, false }

func checkWaylandDriverForAdapter(*procs, uintptr, uintptr, adapterSnapshot, vulkanDriverTable) (WaylandDriverInfo, error) {
	return WaylandDriverInfo{}, errors.New("Wayland is unavailable on this platform")
}
