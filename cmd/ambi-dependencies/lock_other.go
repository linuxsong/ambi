//go:build !(darwin && !ios) && !(linux && !android) && !windows

package main

import (
	"errors"
	"os"
)

func tryLockFileOS(_ *os.File) (bool, error) { return false, errors.ErrUnsupported }

func unlockFileOS(_ *os.File) error { return nil }
