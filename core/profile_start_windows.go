//go:build ambi_metrics && windows

package core

import (
	"time"

	"golang.org/x/sys/windows"
)

func processStartTime() time.Time {
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(windows.CurrentProcess(), &created, &exited, &kernel, &user); err != nil {
		return time.Time{}
	}
	return filetimeToTime(created.LowDateTime, created.HighDateTime)
}
