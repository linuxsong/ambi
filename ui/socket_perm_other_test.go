//go:build !unix

package ui

import "testing"

func skipIfSandboxSocketBlocked(*testing.T, error) {}
