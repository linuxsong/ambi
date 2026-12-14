//go:build windows

package win32

import (
	"fmt"
	"math"
	"runtime"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

type fakeUISettingsState struct {
	enableUI2    bool
	enableUI3    bool
	enableUI4    bool
	failSlot6    bool
	textScale    float64
	accent       winrtColor
	advEffects   byte
	slot6Calls   int
	wrongSlotHit int

	pin  runtime.Pinner
	root uintptr
	sub2 uintptr
	sub3 uintptr
	sub4 uintptr
	vt0  [9]uintptr
	vt2  [9]uintptr
	vt3  [9]uintptr
	vt4  [9]uintptr
}

var (
	fakeUIMu     sync.Mutex
	fakeUIs      = make(map[uintptr]*fakeUISettingsState)
	fakeUICBOnce sync.Once

	cbFakeQI      uintptr
	cbFakeAddRef  uintptr
	cbFakeRelease uintptr
	cbFakeStub    uintptr
	cbFakeGetTS   uintptr
	cbFakeWrongTS uintptr
	cbFakeColor   uintptr
	cbFakeAdv     uintptr
)

func initFakeUICallbacks() {
	fakeUICBOnce.Do(func() {
		cbFakeQI = syscall.NewCallback(func(this, iidPtr, outPtr uintptr) uintptr {
			if outPtr == 0 || iidPtr == 0 {
				return uintptr(hrPointer)
			}
			*(*uintptr)(addrPointer(outPtr)) = 0
			fakeUIMu.Lock()
			st := fakeUIs[this]
			fakeUIMu.Unlock()
			if st == nil {
				return uintptr(hrNoInterface)
			}
			iid := *(*windows.GUID)(addrPointer(iidPtr))
			switch iid {
			case iidIUnknown:
				*(*uintptr)(addrPointer(outPtr)) = st.root
				return 0
			case iidIUISettings2:
				if st.enableUI2 {
					*(*uintptr)(addrPointer(outPtr)) = st.sub2
					return 0
				}
			case iidIUISettings3:
				if st.enableUI3 {
					*(*uintptr)(addrPointer(outPtr)) = st.sub3
					return 0
				}
			case iidIUISettings4:
				if st.enableUI4 {
					*(*uintptr)(addrPointer(outPtr)) = st.sub4
					return 0
				}
			}
			return uintptr(hrNoInterface)
		})
		cbFakeAddRef = syscall.NewCallback(func(this uintptr) uintptr { return 2 })
		cbFakeRelease = syscall.NewCallback(func(this uintptr) uintptr { return 1 })
		cbFakeStub = syscall.NewCallback(func(this uintptr) uintptr { return uintptr(hrNoInterface) })
		cbFakeGetTS = syscall.NewCallback(func(this, outFloatPtr uintptr) uintptr {
			fakeUIMu.Lock()
			st := fakeUIs[this]
			fakeUIMu.Unlock()
			if st == nil || outFloatPtr == 0 {
				return uintptr(hrPointer)
			}
			st.slot6Calls++
			if st.failSlot6 {
				return 0x80004005 // E_FAIL
			}
			*(*float64)(addrPointer(outFloatPtr)) = st.textScale
			return 0
		})
		cbFakeWrongTS = syscall.NewCallback(func(this, outFloatPtr uintptr) uintptr {
			fakeUIMu.Lock()
			st := fakeUIs[this]
			fakeUIMu.Unlock()
			if st != nil {
				st.wrongSlotHit++
			}
			return 0x80004005
		})
		cbFakeColor = syscall.NewCallback(func(this, colorType, outColorPtr uintptr) uintptr {
			fakeUIMu.Lock()
			st := fakeUIs[this]
			fakeUIMu.Unlock()
			if st == nil || outColorPtr == 0 {
				return uintptr(hrPointer)
			}
			*(*winrtColor)(addrPointer(outColorPtr)) = st.accent
			return 0
		})
		cbFakeAdv = syscall.NewCallback(func(this, outBytePtr uintptr) uintptr {
			fakeUIMu.Lock()
			st := fakeUIs[this]
			fakeUIMu.Unlock()
			if st == nil || outBytePtr == 0 {
				return uintptr(hrPointer)
			}
			*(*byte)(addrPointer(outBytePtr)) = st.advEffects
			return 0
		})
	})
}

func (s *fakeUISettingsState) install(t *testing.T) comObject {
	t.Helper()
	initFakeUICallbacks()
	s.vt0 = [9]uintptr{cbFakeQI, cbFakeAddRef, cbFakeRelease, cbFakeStub, cbFakeStub, cbFakeStub, cbFakeStub, cbFakeStub, cbFakeStub}
	s.vt2 = [9]uintptr{cbFakeQI, cbFakeAddRef, cbFakeRelease, cbFakeStub, cbFakeStub, cbFakeStub, cbFakeGetTS, cbFakeWrongTS, cbFakeWrongTS}
	s.vt3 = [9]uintptr{cbFakeQI, cbFakeAddRef, cbFakeRelease, cbFakeStub, cbFakeStub, cbFakeStub, cbFakeColor, cbFakeWrongTS, cbFakeWrongTS}
	s.vt4 = [9]uintptr{cbFakeQI, cbFakeAddRef, cbFakeRelease, cbFakeStub, cbFakeStub, cbFakeStub, cbFakeAdv, cbFakeWrongTS, cbFakeWrongTS}

	obj0 := new(uintptr)
	obj2 := new(uintptr)
	obj3 := new(uintptr)
	obj4 := new(uintptr)
	s.pin.Pin(&s.vt0[0])
	s.pin.Pin(&s.vt2[0])
	s.pin.Pin(&s.vt3[0])
	s.pin.Pin(&s.vt4[0])
	s.pin.Pin(obj0)
	s.pin.Pin(obj2)
	s.pin.Pin(obj3)
	s.pin.Pin(obj4)

	*obj0 = uintptr(unsafe.Pointer(&s.vt0[0]))
	*obj2 = uintptr(unsafe.Pointer(&s.vt2[0]))
	*obj3 = uintptr(unsafe.Pointer(&s.vt3[0]))
	*obj4 = uintptr(unsafe.Pointer(&s.vt4[0]))

	s.root = uintptr(unsafe.Pointer(obj0))
	s.sub2 = uintptr(unsafe.Pointer(obj2))
	s.sub3 = uintptr(unsafe.Pointer(obj3))
	s.sub4 = uintptr(unsafe.Pointer(obj4))

	fakeUIMu.Lock()
	for _, ptr := range []uintptr{s.root, s.sub2, s.sub3, s.sub4} {
		fakeUIs[ptr] = s
	}
	fakeUIMu.Unlock()

	t.Cleanup(func() {
		fakeUIMu.Lock()
		for _, ptr := range []uintptr{s.root, s.sub2, s.sub3, s.sub4} {
			delete(fakeUIs, ptr)
		}
		fakeUIMu.Unlock()
		s.pin.Unpin()
	})
	return comObject(s.root)
}

func TestWinRTIUISettings2TextScaleSlot6AndRegistryFallback(t *testing.T) {
	if uiSettings2GetTextScaleFactor != 6 {
		t.Fatalf("uiSettings2GetTextScaleFactor = %d, want 6", uiSettings2GetTextScaleFactor)
	}

	okState := &fakeUISettingsState{
		enableUI2:  true,
		enableUI3:  true,
		enableUI4:  true,
		textScale:  1.75,
		accent:     winrtColor{A: 255, R: 0, G: 120, B: 215},
		advEffects: 0,
	}
	uiObj := okState.install(t)
	accent, hasAccent, ts, rt, hasRT := readWinRTUISettingsFromObject(uiObj)
	if okState.wrongSlotHit != 0 {
		t.Fatalf("IUISettings2 called wrong vtable slot (wrongSlotHit=%d)", okState.wrongSlotHit)
	}
	if okState.slot6Calls != 1 {
		t.Fatalf("slot6Calls = %d, want 1", okState.slot6Calls)
	}
	if ts != 1.75 {
		t.Fatalf("readWinRTUISettingsFromObject textScale = %v, want 1.75", ts)
	}
	if !hasAccent || math.Abs(float64(accent[2]-float32(215)/255)) > 1e-6 {
		t.Fatalf("unexpected WinRT accent: (%v, has=%v)", accent, hasAccent)
	}
	if !hasRT || !rt {
		t.Fatalf("unexpected ReducedTransparency: (%v, has=%v)", rt, hasRT)
	}
	if got := resolveWinRTOrRegistryTextScale(ts, func() float32 {
		t.Fatal("registry fallback should not run when WinRT succeeds")
		return 1.2
	}); got != 1.75 {
		t.Fatalf("resolveWinRTOrRegistryTextScale = %v, want 1.75", got)
	}

	failState := &fakeUISettingsState{
		enableUI2: true,
		failSlot6: true,
		textScale: 1.75,
	}
	failObj := failState.install(t)
	_, _, failTS, _, _ := readWinRTUISettingsFromObject(failObj)
	if failState.wrongSlotHit != 0 || failState.slot6Calls != 1 {
		t.Fatalf("slot6 failure probe mismatch: slot6=%d wrong=%d", failState.slot6Calls, failState.wrongSlotHit)
	}
	if failTS != 0 {
		t.Fatalf("failed IUISettings2::get_TextScaleFactor returned %v, want 0", failTS)
	}
	if got := resolveWinRTOrRegistryTextScale(failTS, func() float32 { return 1.4 }); got != 1.4 {
		t.Fatalf("registry fallback returned %v, want 1.4", got)
	}
}

func TestWin32ColorRefToRGBA(t *testing.T) {
	got := colorRefToRGBA(0x00ff8040) // B=0xff, G=0x80, R=0x40
	want := [4]float32{float32(0x40) / 255, float32(0x80) / 255, 1, 1}
	if got != want {
		t.Fatalf("colorRefToRGBA = %v, want %v", got, want)
	}
}

func TestPrefsRegistryWatchPersonalize(t *testing.T) {
	// Exercise the real thread-pool waits without changing any user settings.
	tempKey := func(name string) (string, registry.Key) {
		t.Helper()
		path := fmt.Sprintf("Software\\AmbiTest-%s-%d", name, time.Now().UnixNano())
		key, exists, err := registry.CreateKey(registry.CURRENT_USER, path, registry.SET_VALUE)
		if err != nil {
			t.Fatal(err)
		}
		if exists {
			key.Close()
			t.Fatalf("test key already exists: %s", path)
		}
		t.Cleanup(func() {
			key.Close()
			if err := registry.DeleteKey(registry.CURRENT_USER, path); err != nil {
				t.Error(err)
			}
		})
		return path, key
	}
	scalePath, scale := tempKey("Accessibility")
	themePath, theme := tempKey("Personalize")
	p := &plat{}
	if !active.CompareAndSwap(nil, p) {
		t.Fatal("another platform is active")
	}
	defer active.CompareAndSwap(p, nil)
	defer p.stopPrefsWatch()
	p.startPrefsWatch(scalePath, themePath)
	var appearances, snapshots int
	p.watch = func() { appearances++ }
	p.watchPrefs = func() { snapshots++ }

	change := func(key registry.Key, name string, value uint32) {
		t.Helper()
		if err := key.SetDWordValue(name, value); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			p.mu.Lock()
			posted := len(p.queue) != 0
			p.mu.Unlock()
			if posted {
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatalf("no UI post for %s", name)
	}
	change(theme, "AppsUseLightTheme", 0)
	if appearances != 0 || snapshots != 0 {
		t.Fatal("registry worker invoked UI callbacks directly")
	}
	p.runPosted()
	if appearances != 1 || snapshots != 1 {
		t.Fatalf("theme notifications = %d, snapshots = %d, want 1 each", appearances, snapshots)
	}
	change(scale, textScaleFactorValue, 125)
	p.runPosted()
	if appearances != 1 {
		t.Fatal("text scale change triggered an appearance callback")
	}
	change(theme, "EnableTransparency", 0)
	p.stopPrefsWatch()
	p.startPrefsWatch(scalePath+"-missing", themePath)
	p.runPosted()
	if appearances != 1 {
		t.Fatal("a stale post survived replacing the watch")
	}
	change(theme, "AppsUseLightTheme", 1)
	p.runPosted()
	if appearances != 2 {
		t.Fatal("missing accessibility key disabled the theme watch")
	}
}
