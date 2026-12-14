//go:build linux && !android && (amd64 || arm64)

package wgpunative

import (
	"errors"
	"testing"
	"unsafe"
)

func TestMatchVulkanDriver(t *testing.T) {
	selected := vulkanDriver{
		key: vulkanAdapterKey{vendorID: 0x10005, deviceID: 42, adapterType: adapterTypeCPU,
			deviceName: "device", driverName: "driver", driverInfo: "build"},
		id: 13, version: 100,
	}
	for _, edit := range []func(*vulkanAdapterKey){
		func(k *vulkanAdapterKey) { k.vendorID++ }, func(k *vulkanAdapterKey) { k.deviceID++ },
		func(k *vulkanAdapterKey) { k.adapterType++ }, func(k *vulkanAdapterKey) { k.deviceName += "x" },
		func(k *vulkanAdapterKey) { k.driverName += "x" }, func(k *vulkanAdapterKey) { k.driverInfo += "x" },
	} {
		other := selected
		edit(&other.key)
		if _, err := matchVulkanDriver(selected.key, []vulkanDriver{other}); err == nil {
			t.Fatalf("matched different adapter %+v", other.key)
		}
		got, err := matchVulkanDriver(selected.key, []vulkanDriver{other, selected, selected})
		if err != nil || got != selected {
			t.Fatalf("matching identical driver reports: got %+v, err %v", got, err)
		}
	}
	for _, edit := range []func(*vulkanDriver){
		func(d *vulkanDriver) { d.id++ }, func(d *vulkanDriver) { d.version++ }, func(d *vulkanDriver) { d.id = 0 },
	} {
		other := selected
		edit(&other)
		if _, err := matchVulkanDriver(selected.key, []vulkanDriver{selected, other}); err == nil {
			t.Fatalf("accepted conflicting or unavailable driver properties %+v", other)
		}
	}
}

func TestWaylandDriverEligibility(t *testing.T) {
	for _, tc := range []struct {
		id   uint32
		name string
	}{{3, "RADV"}, {6, "ANV"}, {4, "NVIDIA"}, {13, "llvmpipe"}, {10000, "future driver"}} {
		t.Run(tc.name, func(t *testing.T) {
			key := vulkanAdapterKey{deviceName: "GPU", driverName: tc.name, driverInfo: "test build"}
			driver, err := matchVulkanDriver(key, []vulkanDriver{{key: key, id: tc.id, version: 1}})
			if err != nil {
				t.Fatal(err)
			}
			if err := driver.checkEligibility(nil); err != nil {
				t.Fatalf("identified driver: %v", err)
			}
			err = driver.checkEligibility(map[uint32]string{tc.id: "fixture hang"})
			var rejected *RejectedWaylandDriverError
			if !errors.As(err, &rejected) || rejected.ID != tc.id || rejected.Reason != "fixture hang" {
				t.Fatalf("rejected driver: %v", err)
			}
		})
	}
	if _, err := matchVulkanDriver(vulkanAdapterKey{}, nil); err == nil {
		t.Fatal("missing driver identity accepted")
	}
}

func TestWaylandMesaPresentMode(t *testing.T) {
	modes := []uint32{presentModeFifo, 3, 4}
	for _, tc := range []struct {
		driver         uint32
		override, want string
	}{
		{13, "", "FIFO"}, {13, "fifo", "FIFO"}, {13, "malformed", "FIFO"},
		{13, "relaxed", "FIFO"}, {13, "mailbox", "MAILBOX"}, {13, "immediate", "IMMEDIATE"},
		{4, "mailbox", "FIFO"},
	} {
		got := (vulkanDriver{id: tc.driver}).presentMode(tc.override, modes)
		if got != tc.want {
			t.Errorf("driver %d override %q = %s, want %s", tc.driver, tc.override, got, tc.want)
		}
	}
}

func TestWaylandMesaHeadlessOption(t *testing.T) {
	for _, value := range []string{"1", "y", "Y", "YeS", "t", "T", "TRUE"} {
		if !mesaOptionTrue(value) {
			t.Errorf("Mesa treats %q as true", value)
		}
	}
	for _, value := range []string{"", "0", "N", "no", "f", "FaLsE", "on", "2", " 1", "true "} {
		if mesaOptionTrue(value) {
			t.Errorf("Mesa treats %q as false", value)
		}
	}
}

func TestVulkanDriverPropertiesABI(t *testing.T) {
	// Vulkan-Headers 1.4.357.0 layout on Linux LP64 (x86-64 and AArch64).
	var app vkApplicationInfo
	var create vkInstanceCreateInfo
	var props vkPhysicalDeviceProperties2
	var driver vkDriverProperties
	for _, tc := range []struct {
		field     string
		got, want uintptr
	}{
		{"VkApplicationInfo", unsafe.Sizeof(app), 48},
		{"apiVersion", unsafe.Offsetof(app.apiVersion), 44},
		{"VkInstanceCreateInfo", unsafe.Sizeof(create), 64},
		{"pApplicationInfo", unsafe.Offsetof(create.application), 24},
		{"VkPhysicalDeviceProperties2", unsafe.Sizeof(props), 840},
		{"properties", unsafe.Offsetof(props.apiVersion), 16},
		{"deviceName", unsafe.Offsetof(props.deviceName), 36},
		{"VkPhysicalDeviceDriverProperties", unsafe.Sizeof(driver), 536},
		{"driverID", unsafe.Offsetof(driver.id), 16},
		{"driverName", unsafe.Offsetof(driver.name), 20},
		{"driverInfo", unsafe.Offsetof(driver.info), 276},
	} {
		if tc.got != tc.want {
			t.Errorf("%s = %d, want %d", tc.field, tc.got, tc.want)
		}
	}
}
