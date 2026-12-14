//go:build darwin && !ios && arm64

package darwin

import (
	"fmt"
	"os"

	"github.com/linuxsong/ambi/internal/platform"
)

var _ platform.FatalMessageBox = (*app)(nil)

// ShowFatalMessage implements platform.FatalMessageBox with a critical NSAlert
// on the main thread without using the GPU.
func (a *app) ShowFatalMessage(title, message string) {
	if !isMainThread() {
		fmt.Fprintf(os.Stderr, "%s: %s\n", title, message)
		return
	}
	withPool(func() {
		alert := send(send(class("NSAlert"), "alloc"), "init")
		if alert == 0 {
			fmt.Fprintf(os.Stderr, "%s: %s\n", title, message)
			return
		}
		defer send(alert, "release")
		const nsAlertStyleCritical uint64 = 2
		send(alert, "setAlertStyle:", nsAlertStyleCritical)
		send(alert, "setMessageText:", nsString(title))
		send(alert, "setInformativeText:", nsString(message))
		send(alert, "addButtonWithTitle:", nsString("OK"))
		if a.nsApp != 0 {
			send(a.nsApp, "activateIgnoringOtherApps:", true)
		}
		a.enterCallback()
		defer a.leaveCallback()
		send(alert, "runModal")
	})
}
