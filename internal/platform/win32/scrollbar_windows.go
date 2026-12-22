//go:build windows

package win32

import (
	"sync"
	"syscall"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const accessibilityKey = `Control Panel\Accessibility`
const dynamicScrollbars = "DynamicScrollbars"

var (
	procCreateThreadpoolWait           = kernel32.NewProc("CreateThreadpoolWait")
	procSetThreadpoolWait              = kernel32.NewProc("SetThreadpoolWait")
	procWaitForThreadpoolWaitCallbacks = kernel32.NewProc("WaitForThreadpoolWaitCallbacks")
	procCloseThreadpoolWait            = kernel32.NewProc("CloseThreadpoolWait")
	scrollbarWaitCallback              = syscall.NewCallback(scrollbarRegistryChanged)
)

type scrollbarRegistryWatch struct {
	key   registry.Key
	event windows.Handle
	wait  uintptr

	mu         sync.Mutex // serializes arm, reads and shutdown with workers
	preference platform.ScrollbarPreference
	stopped    bool
}

func parseScrollbarPreference(value uint64, kind uint32, err error) platform.ScrollbarPreference {
	if err == nil && kind == registry.DWORD && value == 0 {
		return platform.ScrollbarAlways
	}
	return platform.ScrollbarAutoHide
}

func readScrollbarPreference(key registry.Key) platform.ScrollbarPreference {
	return parseScrollbarPreference(key.GetIntegerValue(dynamicScrollbars))
}

// ScrollbarPreference implements platform.ScrollbarPreferences. Windows
// hides scrollbars by default, including when the preference cannot be read.
func (p *plat) ScrollbarPreference() platform.ScrollbarPreference {
	if p.scrollbarWatch.Load() != nil {
		return p.scrollbarValue
	}
	key, err := registry.OpenKey(registry.CURRENT_USER, accessibilityKey, registry.QUERY_VALUE)
	if err != nil {
		return platform.ScrollbarAutoHide
	}
	defer key.Close()
	return readScrollbarPreference(key)
}

// WatchScrollbarPreference implements platform.ScrollbarPreferences. Arm
// before reading the initial value, so a concurrent change cannot be lost.
func (p *plat) WatchScrollbarPreference(changed func()) {
	p.scrollbarChanged = changed
	if changed == nil {
		p.stopScrollbarWatch()
		return
	}
	if p.scrollbarWatch.Load() != nil {
		return
	}
	key, err := registry.OpenKey(registry.CURRENT_USER, accessibilityKey, registry.QUERY_VALUE|registry.NOTIFY)
	if err != nil {
		return
	}
	event, err := windows.CreateEvent(nil, 0, 0, nil) // one signal per change
	if err != nil {
		key.Close()
		return
	}
	wait := call(procCreateThreadpoolWait, scrollbarWaitCallback, 0, 0)
	if wait == 0 {
		windows.CloseHandle(event)
		key.Close()
		return
	}
	w := &scrollbarRegistryWatch{key: key, event: event, wait: wait}
	w.mu.Lock()
	p.scrollbarWatch.Store(w)
	w.arm()
	w.preference = readScrollbarPreference(key)
	p.scrollbarValue = w.preference
	w.mu.Unlock()
}

// arm registers the one-shot registry notification, then waits for its
// event without blocking the UI thread. The worker thread can change at each
// notification, so Windows must not tie the registration to that thread.
func (w *scrollbarRegistryWatch) arm() {
	if err := windows.RegNotifyChangeKeyValue(windows.Handle(w.key), false,
		windows.REG_NOTIFY_CHANGE_LAST_SET|windows.REG_NOTIFY_THREAD_AGNOSTIC, w.event, true); err == nil {
		call(procSetThreadpoolWait, w.wait, uintptr(w.event), 0)
	}
}

// scrollbarRegistryChanged runs in the Windows thread pool. Re-arm before
// reading the setting again, and only publish the result from the UI thread.
func scrollbarRegistryChanged(_, _ uintptr, wait, _ uintptr) uintptr {
	return guardedUintptr(0, func() uintptr {
		return scrollbarRegistryChangedInner(wait)
	})
}

func scrollbarRegistryChangedInner(wait uintptr) uintptr {
	p := active.Load()
	if p == nil {
		return 0
	}
	w := p.scrollbarWatch.Load()
	if w == nil || w.wait != wait {
		return 0
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.stopped {
		return 0
	}
	w.arm()
	value := readScrollbarPreference(w.key)
	if value != w.preference {
		w.preference = value
		p.Post(func() {
			if p.scrollbarWatch.Load() == w && p.scrollbarChanged != nil {
				p.scrollbarValue = value
				p.scrollbarChanged()
			}
		})
	}
	return 0
}

func (p *plat) stopScrollbarWatch() {
	p.scrollbarChanged = nil
	w := p.scrollbarWatch.Swap(nil)
	if w == nil {
		return
	}
	w.mu.Lock()
	w.stopped = true
	call(procSetThreadpoolWait, w.wait, 0, 0)
	w.mu.Unlock()
	// Do not hold either mutex while waiting for queued workers to finish.
	call(procWaitForThreadpoolWaitCallbacks, w.wait, 1)
	call(procCloseThreadpoolWait, w.wait)
	w.key.Close()
	windows.CloseHandle(w.event)
}

var _ platform.ScrollbarPreferences = (*plat)(nil)
