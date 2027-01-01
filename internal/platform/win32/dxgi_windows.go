//go:build windows

package win32

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	iidDXGIFactory1 = windows.GUID{Data1: 0x770aae78, Data2: 0xf26f, Data3: 0x4dba, Data4: [8]byte{0xa8, 0x29, 0x25, 0x3c, 0x83, 0xd1, 0xb3, 0x87}}
	iidDXGIOutput6  = windows.GUID{Data1: 0x068346e8, Data2: 0xaaec, Data3: 0x4b84, Data4: [8]byte{0xad, 0xd7, 0x13, 0x7f, 0x51, 0x3f, 0x77, 0xa1}}
)

const (
	dxgiFactory1EnumAdapters1 = 12
	dxgiAdapter1EnumOutputs   = 7
	dxgiOutput6GetDesc1       = 27
)

// DXGI_OUTPUT_DESC1 from dxgi1_6.h. Monitor is an HMONITOR.
type dxgiOutputDesc1 struct {
	deviceName            [32]uint16
	desktopCoordinates    rect
	attachedToDesktop     int32
	rotation              uint32
	monitor               uintptr
	bitsPerColor          uint32
	colorSpace            uint32
	redPrimary            [2]float32
	greenPrimary          [2]float32
	bluePrimary           [2]float32
	whitePoint            [2]float32
	minLuminance          float32
	maxLuminance          float32
	maxFullFrameLuminance float32
}

// Rebuild the enumeration on every HDR snapshot. A DXGI factory retains a
// snapshot of adapters that can go stale when a display is reconnected.
func queryDXGIHDRMaxLuminanceByMonitor() map[uintptr]dxgiOutputColorInfo {
	if procCreateDXGIFactory1.Find() != nil {
		return nil
	}
	factory := new(comObject)
	hr := call(procCreateDXGIFactory1, uintptr(unsafe.Pointer(&iidDXGIFactory1)), uintptr(unsafe.Pointer(factory)))
	if failed(uint32(hr)) || *factory == 0 {
		return nil
	}
	defer factory.release()
	outputs := make(map[uintptr]dxgiOutputColorInfo)
	for i := uintptr(0); ; i++ {
		adapter := new(comObject)
		if failed(factory.call(dxgiFactory1EnumAdapters1, i, uintptr(unsafe.Pointer(adapter)))) || *adapter == 0 {
			break
		}
		queryDXGIAdapterOutputs(*adapter, outputs)
	}
	return outputs
}

func queryDXGIAdapterOutputs(adapter comObject, outputs map[uintptr]dxgiOutputColorInfo) {
	defer adapter.release()
	for i := uintptr(0); ; i++ {
		output := new(comObject)
		if failed(adapter.call(dxgiAdapter1EnumOutputs, i, uintptr(unsafe.Pointer(output)))) || *output == 0 {
			return
		}
		queryDXGIOutputColor(*output, outputs)
	}
}

func queryDXGIOutputColor(output comObject, outputs map[uintptr]dxgiOutputColorInfo) {
	defer output.release()
	output6 := output.query(&iidDXGIOutput6)
	if output6 == 0 {
		return
	}
	defer output6.release()
	desc := new(dxgiOutputDesc1)
	if failed(output6.call(dxgiOutput6GetDesc1, uintptr(unsafe.Pointer(desc)))) || desc.monitor == 0 {
		return
	}
	prev, ok := outputs[desc.monitor]
	outputs[desc.monitor] = mergeDXGIOutputColor(prev, ok, dxgiOutputColorInfo{desc.colorSpace, desc.maxLuminance})
}
