//go:build js

package main

import (
	"errors"
	"fmt"
	"io"
)

var errUnsupportedOnJS = errors.New("ambi-web: CLI is unsupported on js/wasm")

func runCLI(_ []string, _, stderr io.Writer) int {
	_, _ = fmt.Fprintln(stderr, errUnsupportedOnJS)
	return 1
}
