//go:build windows

package win32

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// The message trace records the keyboard, input method, focus,
// move/size and clipboard rendering messages of the UI thread as Windows hooks see them, with the
// handler calls in between, and prints it when a GUI test fails or asks
// for it: the tests run in a virtual machine where nothing else can be
// looked at.

var (
	procCallNextHookEx      = user32.NewProc("CallNextHookEx")
	procSetWindowsHookExW   = user32.NewProc("SetWindowsHookExW")
	procUnhookWindowsHookEx = user32.NewProc("UnhookWindowsHookEx")
)

const (
	whGetMessage  = 3
	whCallWndProc = 4
	traceLimit    = 3000
)

var traceNames = map[uint32]string{
	0x0006: "ACTIVATE", 0x0007: "SETFOCUS", 0x0008: "KILLFOCUS", 0x0021: "MOUSEACTIVATE",
	0x0050: "INPUTLANGCHANGEREQUEST", 0x0051: "INPUTLANGCHANGE",
	0x0084: "NCHITTEST", 0x0086: "NCACTIVATE",
	0x00a0: "NCMOUSEMOVE", 0x00a1: "NCLBUTTONDOWN", 0x00a2: "NCLBUTTONUP", 0x00a3: "NCLBUTTONDBLCLK",
	0x00a4: "NCRBUTTONDOWN", 0x00a5: "NCRBUTTONUP", 0x00a6: "NCRBUTTONDBLCLK",
	0x0100: "KEYDOWN", 0x0101: "KEYUP", 0x0102: "CHAR", 0x0103: "DEADCHAR",
	0x0104: "SYSKEYDOWN", 0x0105: "SYSKEYUP", 0x0106: "SYSCHAR", 0x0107: "SYSDEADCHAR",
	0x010d: "IME_STARTCOMPOSITION", 0x010e: "IME_ENDCOMPOSITION", 0x010f: "IME_COMPOSITION",
	0x0112: "SYSCOMMAND", 0x0116: "INITMENU", 0x011f: "MENUSELECT", 0x0120: "MENUCHAR",
	0x0200: "MOUSEMOVE", 0x0201: "LBUTTONDOWN", 0x0202: "LBUTTONUP", 0x02a2: "NCMOUSELEAVE", 0x02a3: "MOUSELEAVE",
	0x0211: "ENTERMENULOOP", 0x0212: "EXITMENULOOP",
	0x0214: "SIZING", 0x0215: "CAPTURECHANGED", 0x0231: "ENTERSIZEMOVE", 0x0232: "EXITSIZEMOVE",
	0x0281: "IME_SETCONTEXT", 0x0282: "IME_NOTIFY", 0x0283: "IME_CONTROL", 0x0285: "IME_SELECT",
	0x0286: "IME_CHAR", 0x0288: "IME_REQUEST", 0x0290: "IME_KEYDOWN", 0x0291: "IME_KEYUP",
	0x0305: "RENDERFORMAT", 0x0306: "RENDERALLFORMATS", 0x0307: "DESTROYCLIPBOARD",
}

type messageTrace struct {
	start   time.Time
	keep    atomic.Bool // print even if the test passes
	mu      sync.Mutex
	lines   []string
	dropped int
}

var activeTrace atomic.Pointer[messageTrace]

// keepTrace prints the trace of the running test even if it passes, for
// a retried step whose first failure is worth seeing.
func keepTrace() {
	if tr := activeTrace.Load(); tr != nil {
		tr.keep.Store(true)
	}
}

func (tr *messageTrace) add(format string, args ...any) {
	if tr == nil {
		return
	}
	line := fmt.Sprintf("%9.3fms ", float64(time.Since(tr.start).Microseconds())/1000) + fmt.Sprintf(format, args...)
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if len(tr.lines) == traceLimit {
		tr.lines = tr.lines[1:]
		tr.dropped++
	}
	tr.lines = append(tr.lines, line)
}

// note adds a line to the trace of the running test, if any.
func note(format string, args ...any) { activeTrace.Load().add(format, args...) }

func traceMessage(kind string, hwnd uintptr, m uint32, wParam, lParam uintptr, time uint32) {
	if name, ok := traceNames[m]; ok {
		note("%-5s %#x %s w=%#x l=%#x t=%d", kind, hwnd, name, wParam, lParam, time)
	}
}

// cwpStruct is CWPSTRUCT.
type cwpStruct struct {
	lParam, wParam uintptr
	message        uint32
	hwnd           uintptr
}

var traceCallbacks = sync.OnceValues(func() (getMessage, callWndProc uintptr) {
	getMessage = windows.NewCallback(func(code, wParam, lParam uintptr) uintptr {
		if int32(code) >= 0 {
			m := (*msg)(addrPointer(lParam))
			kind := "peek"
			if wParam&pmRemove != 0 {
				kind = "get"
			}
			traceMessage(kind, m.hwnd, m.message, m.wParam, m.lParam, m.time)
		}
		return call(procCallNextHookEx, 0, code, wParam, lParam)
	})
	callWndProc = windows.NewCallback(func(code, wParam, lParam uintptr) uintptr {
		if int32(code) >= 0 {
			c := (*cwpStruct)(addrPointer(lParam))
			kind := "xsend" // from another thread
			if wParam != 0 {
				kind = "send"
			}
			traceMessage(kind, c.hwnd, c.message, c.wParam, c.lParam, 0)
		}
		return call(procCallNextHookEx, 0, code, wParam, lParam)
	})
	return getMessage, callWndProc
})

// startTrace hooks the calling thread, which must be the UI thread, and
// returns the function that unhooks it and prints the trace if t failed
// or keepTrace was called.
func startTrace(t *testing.T) (stop func()) {
	getMessage, callWndProc := traceCallbacks()
	thread := uintptr(windows.GetCurrentThreadId())
	hooks := []uintptr{
		call(procSetWindowsHookExW, whGetMessage, getMessage, 0, thread),
		call(procSetWindowsHookExW, whCallWndProc, callWndProc, 0, thread),
	}
	tr := &messageTrace{start: time.Now()}
	activeTrace.Store(tr)
	return func() {
		activeTrace.Store(nil)
		for _, h := range hooks {
			if h != 0 {
				call(procUnhookWindowsHookEx, h)
			}
		}
		if !t.Failed() && !tr.keep.Load() {
			return
		}
		tr.mu.Lock()
		defer tr.mu.Unlock()
		if hooks[0] == 0 || hooks[1] == 0 {
			t.Logf("message trace: SetWindowsHookExW failed (hooks %#x)", hooks)
		}
		t.Logf("message trace (%d earlier lines dropped):\n%s", tr.dropped, strings.Join(tr.lines, "\n"))
	}
}
