//go:build ambi_metrics && darwin && !ios

package core

import (
	"os"
	"time"

	"golang.org/x/sys/unix"
)

func processStartTime() time.Time {
	proc, err := unix.SysctlKinfoProc("kern.proc.pid", os.Getpid())
	if err != nil || proc.Proc.P_starttime.Sec <= 0 {
		return time.Time{}
	}
	return time.Unix(proc.Proc.P_starttime.Unix())
}
