//go:build windows

package main

import (
	"fmt"
	"math"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

type winRect struct {
	Left, Top, Right, Bottom int32
}

var (
	user32                 = windows.NewLazySystemDLL("user32.dll")
	kernel32               = windows.NewLazySystemDLL("kernel32.dll")
	procGetCurrentThreadID = kernel32.NewProc("GetCurrentThreadId")
	procEnumThreadWindows  = user32.NewProc("EnumThreadWindows")
	procGetWindowTextW     = user32.NewProc("GetWindowTextW")
	procGetWindowRect      = user32.NewProc("GetWindowRect")
	procGetClientRect      = user32.NewProc("GetClientRect")
	procGetDpiForWindow    = user32.NewProc("GetDpiForWindow")
	procSetWindowPos       = user32.NewProc("SetWindowPos")
	procIsWindowVisible    = user32.NewProc("IsWindowVisible")

	enumWinMu     sync.Mutex
	enumWinOnce   sync.Once
	enumWinCB     uintptr
	enumTargetWin string
	enumFoundHWND uintptr
)

func getEnumWinCallback() uintptr {
	enumWinOnce.Do(func() {
		enumWinCB = windows.NewCallback(func(hwnd, _ uintptr) uintptr {
			if vis, _, _ := procIsWindowVisible.Call(hwnd); vis == 0 {
				return 1
			}
			var buf [256]uint16
			n, _, _ := procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
			if n > 0 && windows.UTF16ToString(buf[:n]) == enumTargetWin {
				enumFoundHWND = hwnd
				return 0
			}
			return 1
		})
	})
	return enumWinCB
}

func resizeNativeWindow(title string, _ float32, width, height float32) error {
	tid, _, _ := procGetCurrentThreadID.Call()
	enumWinMu.Lock()
	enumTargetWin = title
	enumFoundHWND = 0
	procEnumThreadWindows.Call(tid, getEnumWinCallback(), 0)
	target := enumFoundHWND
	enumTargetWin = ""
	enumWinMu.Unlock()
	if target == 0 {
		return fmt.Errorf("windows window %q not found on current thread", title)
	}
	var wr, cr winRect
	if r, _, err := procGetWindowRect.Call(target, uintptr(unsafe.Pointer(&wr))); r == 0 {
		return fmt.Errorf("GetWindowRect: %w", err)
	}
	if r, _, err := procGetClientRect.Call(target, uintptr(unsafe.Pointer(&cr))); r == 0 {
		return fmt.Errorf("GetClientRect: %w", err)
	}
	chromeW := (wr.Right - wr.Left) - cr.Right
	chromeH := (wr.Bottom - wr.Top) - cr.Bottom

	dpi := float64(96)
	if err := procGetDpiForWindow.Find(); err == nil {
		if d, _, _ := procGetDpiForWindow.Call(target); d > 0 {
			dpi = float64(d)
		}
	}
	scale := dpi / 96.0
	physW := int32(math.Round(float64(width)*scale)) + chromeW
	physH := int32(math.Round(float64(height)*scale)) + chromeH
	const (
		swpNoMove     = 0x0002
		swpNoZOrder   = 0x0004
		swpNoActivate = 0x0010
	)
	if r, _, err := procSetWindowPos.Call(target, 0, 0, 0, uintptr(physW), uintptr(physH), swpNoMove|swpNoZOrder|swpNoActivate); r == 0 {
		return fmt.Errorf("SetWindowPos: %w", err)
	}
	return nil
}
