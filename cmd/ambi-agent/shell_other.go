//go:build !windows

package main

import "os/exec"

// shellCommand runs command with sh -c.
func shellCommand(command string) *exec.Cmd {
	return exec.Command("sh", "-c", command)
}
