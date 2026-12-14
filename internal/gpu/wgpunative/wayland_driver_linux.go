//go:build linux && !android && (amd64 || arm64)

package wgpunative

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"unsafe"

	"github.com/ebitengine/purego"
)

// wgpu-native v29 writes the Vulkan driverName and driverInfo to the vendor and
// description fields of WGPUAdapterInfo. It does not export VkPhysicalDevice.
type vulkanAdapterKey struct {
	vendorID, deviceID, adapterType    uint32
	deviceName, driverName, driverInfo string
}

type vulkanDriver struct {
	key         vulkanAdapterKey
	id, version uint32
}

type vulkanDriverTable struct {
	drivers []vulkanDriver
	err     error
}

func loadVulkanDrivers(backend uint32) vulkanDriverTable {
	if backend != backendVulkan {
		return vulkanDriverTable{}
	}
	drivers, err := enumerateVulkanDrivers()
	return vulkanDriverTable{drivers: drivers, err: err}
}

func (t vulkanDriverTable) lookupDriverID(snap adapterSnapshot) (uint32, bool) {
	if t.err != nil || len(t.drivers) == 0 || snap.backendType != backendVulkan {
		return 0, false
	}
	key := vulkanAdapterKey{
		vendorID: snap.vendorID, deviceID: snap.deviceID, adapterType: snap.adapterType,
		deviceName: snap.deviceName, driverName: snap.driverName, driverInfo: snap.description,
	}
	driver, err := matchVulkanDriver(key, t.drivers)
	if err != nil {
		return 0, false
	}
	return driver.id, true
}

// Add a VkDriverId only after reproducing a Wayland WSI failure on that driver.
var rejectedWaylandDrivers = map[uint32]string{}

func checkWaylandDriverForAdapter(fn *procs, adapter, surface uintptr, snap adapterSnapshot, table vulkanDriverTable) (WaylandDriverInfo, error) {
	if snap.backendType != backendVulkan {
		return WaylandDriverInfo{}, errors.New("wgpu did not select a Vulkan adapter")
	}
	key := vulkanAdapterKey{
		vendorID: snap.vendorID, deviceID: snap.deviceID, adapterType: snap.adapterType,
		deviceName: snap.deviceName, driverName: snap.driverName, driverInfo: snap.description,
	}
	candidates, err := table.drivers, table.err
	if err == nil && len(candidates) == 0 {
		candidates, err = enumerateVulkanDrivers()
	}
	if err != nil {
		return WaylandDriverInfo{}, fmt.Errorf("cannot identify driver: %w", err)
	}
	driver, err := matchVulkanDriver(key, candidates)
	if err != nil {
		return WaylandDriverInfo{}, err
	}
	var caps surfaceCapabilities
	if fn.surfaceGetCapabilities(surface, adapter, &caps) != statusSuccess {
		return WaylandDriverInfo{}, errors.New("cannot read surface present modes")
	}
	defer fn.surfaceCapsFreeMembers(caps)
	modes := unsafe.Slice(caps.presentModes, caps.presentModeCount)
	override := os.Getenv("MESA_VK_WSI_PRESENT_MODE")
	mode := driver.presentMode(override, modes)
	headlessOption := os.Getenv("MESA_VK_WSI_HEADLESS_SWAPCHAIN")
	headless := driver.usesMesaWSI() && mesaOptionTrue(headlessOption)
	info := WaylandDriverInfo{
		Present:                 true,
		DriverID:                driver.id,
		DriverVersion:           driver.version,
		DriverName:              key.driverName,
		DriverInfo:              key.driverInfo,
		PresentMode:             mode,
		MesaPresentModeOverride: override,
		MesaHeadlessSwapchain:   headless,
	}
	if headless {
		return info, fmt.Errorf("MESA_VK_WSI_HEADLESS_SWAPCHAIN=%q replaces Wayland presentation with a headless swapchain", headlessOption)
	}
	if !slices.Contains(modes, uint32(presentModeFifo)) {
		return info, errors.New("surface does not advertise FIFO")
	}
	if mode != "FIFO" {
		return info, fmt.Errorf("MESA_VK_WSI_PRESENT_MODE=%q selects %s; Wayland requires FIFO", override, mode)
	}
	return info, driver.checkEligibility(rejectedWaylandDrivers)
}

func (d vulkanDriver) checkEligibility(rejected map[uint32]string) error {
	if reason, ok := rejected[d.id]; ok {
		return &RejectedWaylandDriverError{ID: d.id, Name: d.key.driverName, Reason: reason}
	}
	return nil
}

// RejectedWaylandDriverError identifies an entry in the Wayland WSI denylist.
type RejectedWaylandDriverError struct {
	ID           uint32
	Name, Reason string
}

func (e *RejectedWaylandDriverError) Error() string {
	return fmt.Sprintf("Vulkan driverID %d (%s) rejected for Wayland: %s", e.ID, e.Name, e.Reason)
}

func matchVulkanDriver(key vulkanAdapterKey, candidates []vulkanDriver) (vulkanDriver, error) {
	var match vulkanDriver
	for _, candidate := range candidates {
		if candidate.key != key {
			continue
		}
		if candidate.id == 0 {
			return vulkanDriver{}, errors.New("VK_KHR_driver_properties unavailable")
		}
		if match.id != 0 && match != candidate {
			return vulkanDriver{}, fmt.Errorf("ambiguous Vulkan driver for %q (PCI %04x:%04x)", key.deviceName, key.vendorID, key.deviceID)
		}
		match = candidate
	}
	if match.id == 0 {
		return vulkanDriver{}, fmt.Errorf("no matching Vulkan driver for %q (PCI %04x:%04x, driver %q, info %q)", key.deviceName, key.vendorID, key.deviceID, key.driverName, key.driverInfo)
	}
	return match, nil
}

func (d vulkanDriver) presentMode(override string, modes []uint32) string {
	// mesa/src/vulkan/wsi/wsi_common.c ignores invalid names and modes not
	// supported by the surface. Other Vulkan implementations ignore this option.
	if d.usesMesaWSI() {
		for _, m := range []struct {
			option, name string
			value        uint32 // WGPUPresentMode in the pinned webgpu.h
		}{{"mailbox", "MAILBOX", 4}, {"immediate", "IMMEDIATE", 3}, {"relaxed", "FIFO_RELAXED", 2}} {
			if override == m.option && slices.Contains(modes, m.value) {
				return m.name
			}
		}
	}
	return "FIFO"
}

func (d vulkanDriver) usesMesaWSI() bool {
	switch d.id {
	case 3, 6, 13, 18, 19, 20, 22, 23, 24, 25, 26, 28, 29: // Mesa VkDriverId values in Vulkan-Headers 1.4.357
		return true
	}
	return false
}

// Mesa's debug_parse_bool_option compares whole strings and defaults to false
// for MESA_VK_WSI_HEADLESS_SWAPCHAIN.
func mesaOptionTrue(value string) bool {
	switch strings.ToLower(value) {
	case "1", "y", "yes", "t", "true":
		return true
	}
	return false
}

// Fields follow Vulkan's Linux LP64 ABI (x86-64 and AArch64). The unused tail of
// VkPhysicalDeviceProperties contains the UUID, limits and sparse properties.
type vkApplicationInfo struct {
	sType                     uint32
	next, applicationName     uintptr
	applicationVersion        uint32
	engineName                uintptr
	engineVersion, apiVersion uint32
}
type vkInstanceCreateInfo struct {
	sType          uint32
	next           uintptr
	flags          uint32
	application    *vkApplicationInfo
	layerCount     uint32
	layers         uintptr
	extensionCount uint32
	extensions     uintptr
}
type vkDriverProperties struct {
	sType       uint32
	next        uintptr
	id          uint32
	name, info  [256]byte
	conformance [4]byte
}
type vkPhysicalDeviceProperties2 struct {
	sType                                                     uint32
	next                                                      *vkDriverProperties
	apiVersion, driverVersion, vendorID, deviceID, deviceType uint32
	deviceName                                                [256]byte
	tail                                                      [548]byte
}

func enumerateVulkanDrivers() ([]vulkanDriver, error) {
	lib, err := openLibrary("libvulkan.so.1")
	if err != nil {
		return nil, err
	}
	defer closeLibrary(lib)
	var create func(*vkInstanceCreateInfo, uintptr, *uintptr) int32
	var destroy func(uintptr, uintptr)
	var enumerate func(uintptr, *uint32, *uintptr) int32
	var properties func(uintptr, *vkPhysicalDeviceProperties2)
	for _, proc := range []struct {
		name string
		fn   any
	}{
		{"vkCreateInstance", &create}, {"vkDestroyInstance", &destroy},
		{"vkEnumeratePhysicalDevices", &enumerate}, {"vkGetPhysicalDeviceProperties2", &properties},
	} {
		sym, err := librarySymbol(lib, proc.name)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", proc.name, err)
		}
		purego.RegisterFunc(proc.fn, sym)
	}
	app := vkApplicationInfo{apiVersion: 1<<22 | 2<<12} // VK_API_VERSION_1_2
	info := vkInstanceCreateInfo{sType: 1, application: &app}
	var instance uintptr
	if result := create(&info, 0, &instance); result != 0 {
		return nil, fmt.Errorf("vkCreateInstance: VkResult %d", result)
	}
	defer destroy(instance, 0)
	var count uint32
	if result := enumerate(instance, &count, nil); result != 0 {
		return nil, fmt.Errorf("vkEnumeratePhysicalDevices(count): VkResult %d", result)
	}
	if count == 0 {
		return nil, errors.New("Vulkan loader found no physical devices")
	}
	handles := make([]uintptr, count)
	if result := enumerate(instance, &count, &handles[0]); result != 0 {
		// An incomplete enumeration cannot prove a unique match across devices.
		return nil, fmt.Errorf("vkEnumeratePhysicalDevices: VkResult %d", result)
	}
	drivers := make([]vulkanDriver, 0, count)
	for _, handle := range handles[:count] {
		driver := vkDriverProperties{sType: 1000196000}
		props := vkPhysicalDeviceProperties2{sType: 1000059001, next: &driver}
		properties(handle, &props)
		drivers = append(drivers, vulkanDriver{
			key: vulkanAdapterKey{vendorID: props.vendorID, deviceID: props.deviceID,
				adapterType: vulkanAdapterType(props.deviceType), deviceName: vkString(props.deviceName[:]),
				driverName: vkString(driver.name[:]), driverInfo: vkString(driver.info[:])},
			id: driver.id, version: props.driverVersion,
		})
	}
	return drivers, nil
}

func vkString(s []byte) string {
	s, _, _ = bytes.Cut(s, []byte{0})
	return string(s)
}

func vulkanAdapterType(deviceType uint32) uint32 {
	// Both virtual and CPU devices map to WGPUAdapterType_CPU in v29.
	switch deviceType {
	case 1:
		return 2 // integrated GPU
	case 2:
		return 1 // discrete GPU
	case 3, 4:
		return adapterTypeCPU
	default:
		return 4 // unknown
	}
}
