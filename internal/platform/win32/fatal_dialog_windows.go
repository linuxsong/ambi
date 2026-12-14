//go:build windows

package win32

import (
	"fmt"
	"os"
	"runtime"
	"strings"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
)

var (
	_               platform.FatalMessageBox = (*plat)(nil)
	procMessageBoxW                          = user32.NewProc("MessageBoxW")
)

const (
	mbOK            uintptr = 0x00000000
	mbIconError     uintptr = 0x00000010
	mbSetForeground uintptr = 0x00010000
)

// ShowFatalMessage implements platform.FatalMessageBox using MessageBoxW
// without requiring GPU rendering or a comctl32 v6 manifest.
func (p *plat) ShowFatalMessage(title, message string) {
	if err := procMessageBoxW.Find(); err != nil {
		fmt.Fprintf(os.Stderr, "%s: %s\n", title, message)
		return
	}
	cleanTitle := strings.ReplaceAll(title, "\x00", " ")
	cleanMessage := strings.ReplaceAll(message, "\x00", " ")
	titlePtr, err1 := windows.UTF16PtrFromString(cleanTitle)
	msgPtr, err2 := windows.UTF16PtrFromString(cleanMessage)
	if err1 != nil || err2 != nil {
		fmt.Fprintf(os.Stderr, "%s: %s\n", title, message)
		return
	}
	r, _, _ := procMessageBoxW.Call(0, uintptr(unsafe.Pointer(msgPtr)), uintptr(unsafe.Pointer(titlePtr)), mbOK|mbIconError|mbSetForeground)
	runtime.KeepAlive(msgPtr)
	runtime.KeepAlive(titlePtr)
	if r == 0 {
		fmt.Fprintf(os.Stderr, "%s: %s\n", title, message)
	}
}
