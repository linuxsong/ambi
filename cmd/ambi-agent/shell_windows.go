package main

import (
	"os"
	"os/exec"
	"syscall"
)

// shellCommand runs command with cmd.exe, the Windows counterpart of sh -c.
// cmd.exe does not unquote arguments the way exec.Command quotes them, so
// the command line is given whole: /s /c "..." runs the text as typed, and
// /d skips the AutoRun commands from the registry.
func shellCommand(command string) *exec.Cmd {
	shell := os.Getenv("ComSpec")
	if shell == "" {
		shell = "cmd.exe"
	}
	cmd := exec.Command(shell)
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `"` + shell + `" /d /s /c "` + command + `"`}
	return cmd
}
