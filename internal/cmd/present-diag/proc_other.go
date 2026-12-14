//go:build !unix

package main

import "os/exec"

// ownProcessGroup keeps exec.CommandContext's default: cancellation kills
// the process.
func ownProcessGroup(*exec.Cmd) {}
