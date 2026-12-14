//go:build !unix

package main

import (
	"os"
	"os/exec"
)

// Without Unix process groups only the step's own process is stopped.
func setProcessGroup(*exec.Cmd) {}

func terminateProcessGroup(p *os.Process) error {
	if p == nil {
		return os.ErrProcessDone
	}
	return p.Kill()
}

func killProcessGroup(p *os.Process) {
	if p != nil {
		_ = p.Kill()
	}
}

func processGroupAlive(*os.Process) bool { return false }

func quitProcess(p *os.Process) error {
	if p == nil {
		return os.ErrProcessDone
	}
	return p.Kill()
}

func terminateProcess(p *os.Process) error {
	if p == nil {
		return os.ErrProcessDone
	}
	return p.Kill()
}

func maxRSSBytes(*os.ProcessState) uint64 { return 0 }
