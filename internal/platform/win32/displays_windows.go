//go:build windows

package win32

import (
	"encoding/binary"
	"runtime"
	"slices"
	"syscall"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
)

var _ platform.DisplayManager = (*plat)(nil)
var _ platform.WindowDisplay = (*window)(nil)

// Displays implements platform.DisplayManager with logical projection separated
// from physical placement clamping. WM_DISPLAYCHANGE covers topology and HDR
// toggles. Win32 does not notify us during live SDR brightness slider drags,
// so each Displays call reads current white levels and headroom.
func (p *plat) Displays() []platform.DisplayInfo {
	if p == nil {
		return nil
	}
	raw := queryWin32Displays()
	meta := queryWin32DisplayMeta(raw)
	return win32LogicalDisplays(raw, meta)
}

// WatchDisplays implements platform.DisplayManager. Passing nil stops notifying
// and is idempotent.
func (p *plat) WatchDisplays(changed func()) {
	if p == nil {
		return
	}
	p.watchDisplays = changed
	if changed == nil {
		p.displayRefreshQueued = false
	}
}

func (p *plat) queueDisplayTopologyChange() {
	if p == nil || p.shuttingDown {
		return
	}
	platform.NoteExternalEvent(platform.ExternalEventSystemPref)
	if p.displayRefreshQueued {
		return
	}
	p.displayRefreshQueued = true
	p.Post(p.flushDisplayTopologyChange)
}

func (p *plat) flushDisplayTopologyChange() {
	if p == nil || p.shuttingDown {
		return
	}
	p.displayRefreshQueued = false
	hasWatcher := p.watchDisplays != nil
	for _, w := range slices.Clone(p.order) {
		if w.panel != nil || w.closed {
			continue
		}
		w.refreshDisplayOwnership(!hasWatcher)
	}
	if hasWatcher {
		p.watchDisplays()
	}
}

// DisplayID implements platform.WindowDisplay.
func (w *window) DisplayID() string {
	if w == nil || w.closed || w.panel != nil {
		return ""
	}
	return w.lastDisplayID
}

func (w *window) queueDisplayOwnershipSync() {
	if w == nil || w.closed || w.panel != nil || w.p == nil || w.p.shuttingDown {
		return
	}
	if w.displaySyncQueued {
		return
	}
	w.displaySyncQueued = true
	w.p.Post(w.flushDisplayOwnershipSync)
}

func (w *window) flushDisplayOwnershipSync() {
	if w == nil {
		return
	}
	w.displaySyncQueued = false
	if w.closed || w.panel != nil || w.p == nil || w.p.shuttingDown {
		return
	}
	w.refreshDisplayOwnership(true)
}

func (w *window) resolveCurrentDisplayID() string {
	if w.closed || w.panel != nil || w.hwnd == 0 {
		return ""
	}
	if w.hidden || w.minimized || call(procIsIconic, w.hwnd) != 0 {
		return win32KeepOrClearHiddenDisplay(w.lastDisplayID, queryWin32Displays())
	}
	hmon := call(procMonitorFromWindow, w.hwnd, monitorNearest)
	if hmon == 0 {
		return ""
	}
	mi := monitorInfoExW{size: uint32(unsafe.Sizeof(monitorInfoExW{}))}
	if call(procGetMonitorInfoW, hmon, uintptr(unsafe.Pointer(&mi))) == 0 {
		return ""
	}
	return windows.UTF16ToString(mi.device[:])
}

func (w *window) refreshDisplayOwnership(notify bool) {
	if w == nil || w.closed || w.panel != nil || w.hwnd == 0 {
		return
	}
	nextID := w.resolveCurrentDisplayID()
	if nextID == w.lastDisplayID {
		return
	}
	w.lastDisplayID = nextID
	if !notify || !w.ready {
		return
	}
	if dh, ok := w.h.(platform.DisplayHandler); ok {
		w.p.enterUI()
		dh.DisplayChanged(nextID)
		w.p.leaveUI()
	}
}

func queryWin32DisplayMeta(displays []win32Display) map[string]win32DisplayMeta {
	if len(displays) == 0 {
		return nil
	}
	meta := make(map[string]win32DisplayMeta, len(displays))
	var dm [devModeWSize]byte
	for _, d := range displays {
		if d.device == "" {
			continue
		}
		var m win32DisplayMeta
		if hz, ok := queryDeviceRefreshHz(d.device, &dm); ok {
			m.refreshRateHz = hz
		}
		meta[d.device] = m
	}
	mergeDisplayConfigMeta(meta)
	mergeWin32HDRHeadroom(displays, meta, queryDXGIHDRMaxLuminanceByMonitor)
	return meta
}

func queryDeviceRefreshHz(device string, dm *[devModeWSize]byte) (float32, bool) {
	if procEnumDisplaySettingsW.Find() != nil {
		return 0, false
	}
	ptr, err := windows.UTF16PtrFromString(device)
	if err != nil {
		return 0, false
	}
	initDevModeWBuffer(dm)
	r, _, _ := syscall.SyscallN(procEnumDisplaySettingsW.Addr(),
		uintptr(unsafe.Pointer(ptr)), uintptr(enumCurrentSettings), uintptr(unsafe.Pointer(&dm[0])))
	runtime.KeepAlive(ptr)
	runtime.KeepAlive(dm)
	if r == 0 {
		return 0, false
	}
	fields := binary.LittleEndian.Uint32(dm[devModeWFieldsOffset : devModeWFieldsOffset+4])
	freq := binary.LittleEndian.Uint32(dm[devModeWDisplayFreqOff : devModeWDisplayFreqOff+4])
	if freq <= 1 || (fields != 0 && fields&dmFieldDisplayFreq == 0) {
		return 0, false
	}
	return float32(freq), true
}

func mergeDisplayConfigMeta(meta map[string]win32DisplayMeta) {
	if procGetDisplayConfigBufferSizes.Find() != nil ||
		procQueryDisplayConfig.Find() != nil ||
		procDisplayConfigGetDeviceInfo.Find() != nil {
		return
	}
	for _, path := range queryActiveDisplayPaths() {
		mergeDisplayConfigPath(meta, path, queryDisplayConfigDeviceInfo)
	}
}

func queryActiveDisplayPaths() []displayConfigPath {
	const qdcOnlyActivePaths = 0x00000002
	const displayConfigModeInfoSize = 64

	// A hotplug between sizing and enumeration invalidates both counts.
	for range 4 {
		var pathCount, modeCount uint32
		r := call(procGetDisplayConfigBufferSizes, qdcOnlyActivePaths,
			uintptr(unsafe.Pointer(&pathCount)), uintptr(unsafe.Pointer(&modeCount)))
		if r != 0 || pathCount == 0 || modeCount == 0 {
			return nil
		}
		paths := make([]displayConfigPath, pathCount)
		modes := make([][displayConfigModeInfoSize]byte, modeCount)
		r = call(procQueryDisplayConfig, qdcOnlyActivePaths,
			uintptr(unsafe.Pointer(&pathCount)), uintptr(unsafe.Pointer(&paths[0])),
			uintptr(unsafe.Pointer(&modeCount)), uintptr(unsafe.Pointer(&modes[0])), 0)
		if r == uintptr(windows.ERROR_INSUFFICIENT_BUFFER) {
			continue
		}
		if r != 0 {
			return nil
		}
		return paths[:pathCount]
	}
	return nil
}

func queryDisplayConfigDeviceInfo(buf []byte) bool {
	return call(procDisplayConfigGetDeviceInfo, uintptr(unsafe.Pointer(&buf[0]))) == 0
}
