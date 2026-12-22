//go:build unix

package main

import (
	"os/exec"
	"sync"
	"syscall"
)

// shellCommand runs command with sh -c in its own process group so teardown
// can kill background children and grandchildren together.
func shellCommand(command string) *exec.Cmd {
	cmd := exec.Command("sh", "-c", command) //nolint:noctx // Terminated via process group in startShellProcess.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return cmd
}

// startShellProcess starts cmd and returns an idempotent stop function that
// kills the entire process group before reaping cmd to avoid PID reuse.
func startShellProcess(cmd *exec.Cmd) (func(), error) {
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			if cmd.Process != nil && cmd.Process.Pid > 0 {
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			}
			_ = cmd.Wait()
		})
	}, nil
}
