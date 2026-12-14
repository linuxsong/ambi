//go:build !darwin || ios || !arm64

package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "appkit-wait: macOS on arm64 only")
	os.Exit(2)
}
