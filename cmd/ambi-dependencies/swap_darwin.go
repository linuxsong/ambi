//go:build darwin && !ios

package main

import (
	"errors"
	"os"
	"runtime"

	"golang.org/x/sys/unix"
)

// swapDirsAtomic atomically exchanges two directories inside compRoot using
// Darwin renameatx_np(..., RENAME_SWAP). If the underlying filesystem does not
// support RENAME_SWAP, it returns (false, errAtomicSwapUnsupported).
func swapDirsAtomic(compRoot *os.Root, aName, bName string) (bool, error) {
	dirF, err := compRoot.Open(".")
	if err != nil {
		return false, err
	}
	defer dirF.Close()

	fd := int(dirF.Fd())
	err = unix.RenameatxNp(fd, aName, fd, bName, unix.RENAME_SWAP)
	runtime.KeepAlive(dirF)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EINVAL) {
		return false, errAtomicSwapUnsupported
	}
	return false, err
}
