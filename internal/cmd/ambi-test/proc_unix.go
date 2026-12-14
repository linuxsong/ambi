//go:build unix

package main

import (
	"errors"
	"os"
	"os/exec"
	"runtime"
	"syscall"
)

// setProcessGroup makes the command the leader of a new process group, so a
// step's whole process tree can be signalled.
func setProcessGroup(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
}

func terminateProcessGroup(p *os.Process) error {
	return signalProcessGroup(p, syscall.SIGTERM)
}

func killProcessGroup(p *os.Process) {
	_ = signalProcessGroup(p, syscall.SIGKILL)
}

// processGroupAlive reports whether any process of the group led by p
// remains.
func processGroupAlive(p *os.Process) bool {
	return p != nil && !errors.Is(syscall.Kill(-p.Pid, 0), syscall.ESRCH)
}

func signalProcessGroup(p *os.Process, sig syscall.Signal) error {
	if p == nil {
		return os.ErrProcessDone
	}
	err := syscall.Kill(-p.Pid, sig)
	if errors.Is(err, syscall.ESRCH) {
		return os.ErrProcessDone
	}
	return err
}

// quitProcess asks a test binary for a goroutine dump (SIGQUIT), as go test
// does with a binary that outlived its timeout.
func quitProcess(p *os.Process) error {
	if p == nil {
		return os.ErrProcessDone
	}
	return p.Signal(syscall.SIGQUIT)
}

// terminateProcess sends SIGTERM to p alone.
func terminateProcess(p *os.Process) error {
	if p == nil {
		return os.ErrProcessDone
	}
	return p.Signal(syscall.SIGTERM)
}

// maxRSSBytes returns the peak resident memory of an exited process.
func maxRSSBytes(ps *os.ProcessState) uint64 {
	if ps == nil {
		return 0
	}
	ru, ok := ps.SysUsage().(*syscall.Rusage)
	if !ok || ru.Maxrss <= 0 {
		return 0
	}
	if runtime.GOOS == "darwin" || runtime.GOOS == "ios" {
		return uint64(ru.Maxrss) // bytes
	}
	return uint64(ru.Maxrss) << 10 // KiB
}
