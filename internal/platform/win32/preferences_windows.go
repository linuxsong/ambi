//go:build windows

package win32

import (
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	dwmKey               = `Software\Microsoft\Windows\DWM`
	winAccessibilityKey  = `Software\Microsoft\Accessibility`
	textScaleFactorValue = "TextScaleFactor"

	// WinRT IUISettings* vtable method slots after IInspectable (slots 0..5).
	uiSettings2GetTextScaleFactor        = 6
	uiSettings3GetColorValue             = 6
	uiSettings4GetAdvancedEffectsEnabled = 6
)

var (
	iidIUISettings2 = windows.GUID{Data1: 0xbad82401, Data2: 0x2721, Data3: 0x44f9, Data4: [8]byte{0xbb, 0x91, 0x2b, 0xb2, 0x28, 0xbe, 0x44, 0x2f}}
	iidIUISettings3 = windows.GUID{Data1: 0x03021be4, Data2: 0x5254, Data3: 0x4781, Data4: [8]byte{0x81, 0x94, 0x51, 0x68, 0xf7, 0xd0, 0x6d, 0x7b}}
	iidIUISettings4 = windows.GUID{Data1: 0x52bb3002, Data2: 0x919b, Data3: 0x4d6b, Data4: [8]byte{0x9b, 0x78, 0x8d, 0xd6, 0x6f, 0xf4, 0xb9, 0x3b}}

	prefsWaitCallback = syscall.NewCallback(prefsRegistryChanged)
)

var _ platform.SystemPreferencesSource = (*plat)(nil)
var _ platform.SystemHighContrastPaletteSource = (*plat)(nil)

type highContrastW struct {
	cbSize            uint32
	dwFlags           uint32
	lpszDefaultScheme uintptr
}

type winrtColor struct {
	A, R, G, B byte
}

type prefsRegistryWatch struct {
	mu            sync.Mutex
	accessibility *prefsKeyWatch
	personalize   *prefsKeyWatch
	scale         uint64
	stopped       bool
}

type prefsKeyWatch struct {
	key   registry.Key
	event windows.Handle
	wait  uintptr
}

func readWinRTUISettings() (accent [4]float32, hasAccent bool, textScale float32, reducedTransparency, hasTransparency bool) {
	releaseWinRT, err := acquireWinRTThread()
	if err != nil {
		return
	}
	defer releaseWinRT()

	uiObj, err := roActivateInstance("Windows.UI.ViewManagement.UISettings")
	if err != nil {
		return
	}
	defer uiObj.release()
	return readWinRTUISettingsFromObject(uiObj)
}

func readWinRTUISettingsFromObject(uiObj comObject) (accent [4]float32, hasAccent bool, textScale float32, reducedTransparency, hasTransparency bool) {
	if uiObj == 0 {
		return
	}
	if ui3 := uiObj.query(&iidIUISettings3); ui3 != 0 {
		defer ui3.release()
		var c winrtColor
		if hr := ui3.call(uiSettings3GetColorValue, 5 /* UIColorType_Accent */, uintptr(unsafe.Pointer(&c))); hr == 0 && c.A > 0 {
			accent = [4]float32{float32(c.R) / 255, float32(c.G) / 255, float32(c.B) / 255, 1}
			hasAccent = true
		}
	}
	if ui2 := uiObj.query(&iidIUISettings2); ui2 != 0 {
		defer ui2.release()
		var f float64
		if hr := ui2.call(uiSettings2GetTextScaleFactor, uintptr(unsafe.Pointer(&f))); hr == 0 && f > 0 {
			textScale = float32(f)
		}
	}
	if ui4 := uiObj.query(&iidIUISettings4); ui4 != 0 {
		defer ui4.release()
		var adv byte
		if hr := ui4.call(uiSettings4GetAdvancedEffectsEnabled, uintptr(unsafe.Pointer(&adv))); hr == 0 {
			reducedTransparency = adv == 0
			hasTransparency = true
		}
	}
	return
}

func readRegistryAccent() ([4]float32, bool) {
	k, err := registry.OpenKey(registry.CURRENT_USER, dwmKey, registry.QUERY_VALUE)
	if err != nil {
		return [4]float32{}, false
	}
	defer k.Close()
	v, kind, err := k.GetIntegerValue("AccentColor")
	if err != nil || kind != registry.DWORD {
		return [4]float32{}, false
	}
	a := byte(v >> 24)
	if a == 0 {
		return [4]float32{}, false
	}
	r := byte(v)
	g := byte(v >> 8)
	b := byte(v >> 16)
	return [4]float32{float32(r) / 255, float32(g) / 255, float32(b) / 255, 1}, true
}

func readRegistryTextScale() float32 {
	k, err := registry.OpenKey(registry.CURRENT_USER, winAccessibilityKey, registry.QUERY_VALUE)
	if err != nil {
		return 0
	}
	defer k.Close()
	v, _, err := k.GetIntegerValue(textScaleFactorValue)
	if err != nil || v == 0 {
		return 0
	}
	return float32(v) / 100.0
}

func readRegistryReducedTransparency() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, personalizeKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	v, _, err := k.GetIntegerValue("EnableTransparency")
	return err == nil && v == 0
}

func readHighContrast() bool {
	var hc highContrastW
	hc.cbSize = uint32(unsafe.Sizeof(hc))
	return call(procSystemParametersInfoW, spiGetHighContrast, uintptr(hc.cbSize), uintptr(unsafe.Pointer(&hc)), 0) != 0 &&
		hc.dwFlags&hcfHighContrastOn != 0
}

func colorRefToRGBA(c uint32) [4]float32 {
	return [4]float32{
		float32(byte(c)) / 255,
		float32(byte(c>>8)) / 255,
		float32(byte(c>>16)) / 255,
		1,
	}
}

// HighContrastColors returns the active Windows high-contrast system colors
// from GetSysColor for OS-integrated title bar chrome.
func (*plat) HighContrastColors() platform.SystemHighContrastColors {
	if !readHighContrast() {
		return platform.SystemHighContrastColors{}
	}
	return platform.SystemHighContrastColors{
		Active:        true,
		ButtonFace:    colorRefToRGBA(uint32(call(procGetSysColor, colorBtnFace))),
		ButtonText:    colorRefToRGBA(uint32(call(procGetSysColor, colorBtnText))),
		Highlight:     colorRefToRGBA(uint32(call(procGetSysColor, colorHighlight))),
		HighlightText: colorRefToRGBA(uint32(call(procGetSysColor, colorHighlightText))),
	}
}

func resolveWinRTOrRegistryTextScale(winrtScale float32, fallback func() float32) float32 {
	if winrtScale > 0 {
		return winrtScale
	}
	if fallback != nil {
		if ts := fallback(); ts > 0 {
			return ts
		}
	}
	return 1.0
}

// SystemPreferences implements platform.SystemPreferencesSource on Windows.
func (p *plat) SystemPreferences() platform.SystemPreferencesSnapshot {
	snap := platform.SystemPreferencesSnapshot{
		Dark:                p.DarkAppearance(),
		MotionMode:          p.MotionMode(false),
		TextScale:           1.0,
		DoubleClickInterval: p.DoubleClickInterval(),
		DragThreshold:       4.0,
		CaretBlinkInterval:  -1,
		FullKeyboardAccess:  true,
	}

	accent, hasAccent, ts, rt, hasRT := readWinRTUISettings()
	if !hasAccent {
		accent, hasAccent = readRegistryAccent()
	}
	snap.AccentRGBA, snap.HasAccent = accent, hasAccent
	snap.TextScale = resolveWinRTOrRegistryTextScale(ts, readRegistryTextScale)

	if hasRT {
		snap.ReducedTransparency = rt
	} else {
		snap.ReducedTransparency = readRegistryReducedTransparency()
	}

	snap.HighContrast = readHighContrast()
	snap.ForcedColors = snap.HighContrast

	var sr int32
	if call(procSystemParametersInfoW, spiGetScreenReader, 0, uintptr(unsafe.Pointer(&sr)), 0) != 0 && sr != 0 {
		snap.ScreenReaderActive = true
	}

	dpi := call(procGetDpiForSystem)
	if dpi == 0 {
		dpi = 96
	}
	cx := systemMetric(smCXDrag, uint32(dpi))
	cy := systemMetric(smCYDrag, uint32(dpi))
	if px := max(cx, cy); px > 0 {
		snap.DragThreshold = float32(px) / (float32(dpi) / 96.0)
	}

	blink := uint32(call(procGetCaretBlinkTime))
	if blink == ^uint32(0) {
		snap.CaretBlinkInterval = 0
	} else if blink > 0 {
		snap.CaretBlinkInterval = time.Duration(blink) * time.Millisecond
	}
	return snap
}

// WatchSystemPreferences implements platform.SystemPreferencesSource on Windows.
func (p *plat) WatchSystemPreferences(changed func()) {
	p.watchPrefs = changed
	if changed == nil {
		p.stopPrefsWatch()
		p.hasLastPref = false
		p.hasLastHCPalette = false
		return
	}
	p.startPrefsWatch(winAccessibilityKey, personalizeKey)
	p.lastPrefSnap = p.SystemPreferences()
	p.hasLastPref = true
	p.lastHCPalette = p.HighContrastColors()
	p.hasLastHCPalette = true
}

func (p *plat) notifyPrefsChanged() {
	if p.watchPrefs == nil {
		return
	}
	platform.NoteExternalEvent(platform.ExternalEventSystemPref)
	next := p.SystemPreferences()
	nextHC := p.HighContrastColors()
	if !p.hasLastPref || next != p.lastPrefSnap || !p.hasLastHCPalette || nextHC != p.lastHCPalette {
		p.lastPrefSnap = next
		p.hasLastPref = true
		p.lastHCPalette = nextHC
		p.hasLastHCPalette = true
		p.enterUI()
		p.watchPrefs()
		p.leaveUI()
	}
}

func (p *plat) startPrefsWatch(accessibility, personalize string) {
	if p.prefsWatch.Load() != nil {
		return
	}
	// Publish before arming either wait. A worker may start immediately,
	// but cannot inspect the subscriptions until both have been installed.
	w := &prefsRegistryWatch{}
	w.mu.Lock()
	defer w.mu.Unlock()
	p.prefsWatch.Store(w)
	w.accessibility = startPrefsKeyWatch(accessibility)
	if w.accessibility != nil {
		w.scale = readRegistryTextScaleInt(w.accessibility.key)
	}
	w.personalize = startPrefsKeyWatch(personalize)
	if w.accessibility == nil && w.personalize == nil {
		p.prefsWatch.Store(nil)
	}
}

func startPrefsKeyWatch(path string) *prefsKeyWatch {
	key, err := registry.OpenKey(registry.CURRENT_USER, path, registry.QUERY_VALUE|registry.NOTIFY)
	if err != nil {
		return nil
	}
	event, err := windows.CreateEvent(nil, 0, 0, nil)
	if err != nil {
		key.Close()
		return nil
	}
	wait := call(procCreateThreadpoolWait, prefsWaitCallback, 0, 0)
	if wait == 0 {
		windows.CloseHandle(event)
		key.Close()
		return nil
	}
	k := &prefsKeyWatch{key: key, event: event, wait: wait}
	if !k.arm() {
		k.close()
		return nil
	}
	return k
}

func readRegistryTextScaleInt(key registry.Key) uint64 {
	v, _, err := key.GetIntegerValue(textScaleFactorValue)
	if err != nil {
		return 0
	}
	return v
}

func (k *prefsKeyWatch) arm() bool {
	if err := windows.RegNotifyChangeKeyValue(windows.Handle(k.key), false,
		windows.REG_NOTIFY_CHANGE_LAST_SET|windows.REG_NOTIFY_THREAD_AGNOSTIC, k.event, true); err != nil {
		return false
	}
	call(procSetThreadpoolWait, k.wait, uintptr(k.event), 0)
	return true
}

func prefsRegistryChanged(_, _ uintptr, wait, _ uintptr) uintptr {
	return guardedUintptr(0, func() uintptr {
		return prefsRegistryChangedInner(wait)
	})
}

func prefsRegistryChangedInner(wait uintptr) uintptr {
	p := active.Load()
	if p == nil {
		return 0
	}
	w := p.prefsWatch.Load()
	if w == nil {
		return 0
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.stopped {
		return 0
	}
	platform.NoteExternalEvent(platform.ExternalEventSystemPref)
	personalize := w.personalize != nil && w.personalize.wait == wait
	switch {
	case personalize:
		w.personalize.arm()
	case w.accessibility != nil && w.accessibility.wait == wait:
		w.accessibility.arm()
		next := readRegistryTextScaleInt(w.accessibility.key)
		if next == w.scale {
			return 0
		}
		w.scale = next
	default:
		return 0
	}
	p.Post(func() {
		if p.prefsWatch.Load() != w {
			return
		}
		if personalize {
			p.appearanceChanged()
		}
		p.notifyPrefsChanged()
	})
	return 0
}

func (p *plat) stopPrefsWatch() {
	p.watchPrefs = nil
	w := p.prefsWatch.Swap(nil)
	if w == nil {
		return
	}
	w.mu.Lock()
	w.stopped = true
	w.mu.Unlock()
	// Workers already dispatched may need the mutex before they can exit.
	w.accessibility.close()
	w.personalize.close()
}

func (k *prefsKeyWatch) close() {
	if k == nil {
		return
	}
	call(procSetThreadpoolWait, k.wait, 0, 0)
	call(procWaitForThreadpoolWaitCallbacks, k.wait, 1)
	call(procCloseThreadpoolWait, k.wait)
	k.key.Close()
	windows.CloseHandle(k.event)
}
