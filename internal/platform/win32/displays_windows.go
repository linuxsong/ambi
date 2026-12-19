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

const (
	qdcOnlyActivePaths                = 0x00000002
	displayConfigPathInfoSize         = 72
	displayConfigModeInfoSize         = 64
	displayConfigSourceDeviceNameSize = 84
	displayConfigTargetDeviceNameSize = 420
	displayConfigAdvancedColorSize    = 32

	displayConfigDeviceInfoGetSourceName    = 1
	displayConfigDeviceInfoGetTargetName    = 2
	displayConfigDeviceInfoGetAdvancedColor = 9
)

// Displays implements platform.DisplayManager with logical projection separated
// from physical placement clamping.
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
	var pathCount, modeCount uint32
	if r, _, _ := syscall.SyscallN(procGetDisplayConfigBufferSizes.Addr(),
		qdcOnlyActivePaths, uintptr(unsafe.Pointer(&pathCount)), uintptr(unsafe.Pointer(&modeCount))); r != 0 || pathCount == 0 {
		return
	}
	paths := make([]byte, int(pathCount)*displayConfigPathInfoSize)
	modes := make([]byte, int(modeCount)*displayConfigModeInfoSize)
	r, _, _ := syscall.SyscallN(procQueryDisplayConfig.Addr(),
		qdcOnlyActivePaths,
		uintptr(unsafe.Pointer(&pathCount)), uintptr(unsafe.Pointer(&paths[0])),
		uintptr(unsafe.Pointer(&modeCount)), uintptr(unsafe.Pointer(&modes[0])),
		0)
	if r != 0 {
		return
	}
	for i := uint32(0); i < pathCount; i++ {
		off := int(i) * displayConfigPathInfoSize
		srcLUID := paths[off : off+8]
		srcID := paths[off+8 : off+12]
		dstLUID := paths[off+20 : off+28]
		dstID := paths[off+28 : off+32]
		gdi := queryDisplayConfigSourceName(srcLUID, srcID)
		if gdi == "" {
			continue
		}
		entry, exists := meta[gdi]
		if !exists {
			continue
		}
		if entry.friendlyName == "" {
			entry.friendlyName = queryDisplayConfigTargetName(dstLUID, dstID)
		}
		// Report HDR only when advanced color is both supported and enabled.
		if queryDisplayConfigHDREnabled(dstLUID, dstID) {
			entry.hdr = true
		}
		meta[gdi] = entry
	}
}

func initDisplayConfigHeader(buf []byte, infoType uint32, luid, id []byte) {
	binary.LittleEndian.PutUint32(buf[0:4], infoType)
	binary.LittleEndian.PutUint32(buf[4:8], uint32(len(buf)))
	copy(buf[8:16], luid)
	copy(buf[16:20], id)
}

func queryDisplayConfigSourceName(luid, id []byte) string {
	var buf [displayConfigSourceDeviceNameSize]byte
	initDisplayConfigHeader(buf[:], displayConfigDeviceInfoGetSourceName, luid, id)
	if r, _, _ := syscall.SyscallN(procDisplayConfigGetDeviceInfo.Addr(), uintptr(unsafe.Pointer(&buf[0]))); r != 0 {
		return ""
	}
	return utf16SliceToString(buf[20:84])
}

func queryDisplayConfigTargetName(luid, id []byte) string {
	var buf [displayConfigTargetDeviceNameSize]byte
	initDisplayConfigHeader(buf[:], displayConfigDeviceInfoGetTargetName, luid, id)
	if r, _, _ := syscall.SyscallN(procDisplayConfigGetDeviceInfo.Addr(), uintptr(unsafe.Pointer(&buf[0]))); r != 0 {
		return ""
	}
	return utf16SliceToString(buf[36:164])
}

func queryDisplayConfigHDREnabled(luid, id []byte) bool {
	var buf [displayConfigAdvancedColorSize]byte
	initDisplayConfigHeader(buf[:], displayConfigDeviceInfoGetAdvancedColor, luid, id)
	if r, _, _ := syscall.SyscallN(procDisplayConfigGetDeviceInfo.Addr(), uintptr(unsafe.Pointer(&buf[0]))); r != 0 {
		return false
	}
	flags := binary.LittleEndian.Uint32(buf[20:24])
	return flags&0x3 == 0x3
}

func utf16SliceToString(raw []byte) string {
	n := len(raw) / 2
	if n <= 0 {
		return ""
	}
	u := make([]uint16, 0, n)
	for i := range n {
		v := binary.LittleEndian.Uint16(raw[i*2 : i*2+2])
		if v == 0 {
			break
		}
		u = append(u, v)
	}
	return windows.UTF16ToString(u)
}
