//go:build linux && !android && (amd64 || arm64)

package linuxdesktop

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

var _ platform.FatalMessageBox = (*Services)(nil)

// ShowFatalMessage implements platform.FatalMessageBox using zenity or kdialog
// with a bounded subprocess timeout, falling back to stderr when unavailable.
func (p *Services) ShowFatalMessage(title, message string) {
	showFatalDialogWith(title, message, defaultFatalDialogTimeout, os.Getenv, exec.LookPath, runFatalDialogCommand, os.Stderr)
}

func runFatalDialogCommand(ctx context.Context, path string, args []string) fatalDialogExecResult {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = 2 * time.Second
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		// Kill the entire process group so helper grandchildren cannot hold stderr open.
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return nil
		}
		return err
	}
	stderr := &limitedBuffer{max: maxFatalDialogStderrBytes}
	cmd.Stderr = stderr
	err := cmd.Run()
	res := fatalDialogExecResult{
		stderr:   stderr.String(),
		timedOut: errors.Is(ctx.Err(), context.DeadlineExceeded),
		err:      err,
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		res.exitCode = exitErr.ExitCode()
	}
	return res
}
