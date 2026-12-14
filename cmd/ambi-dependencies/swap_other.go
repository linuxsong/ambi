//go:build !(darwin && !ios) && !(linux && !android)

package main

import "os"

func swapDirsAtomic(_ *os.Root, _, _ string) (bool, error) {
	return false, errAtomicSwapUnsupported
}
