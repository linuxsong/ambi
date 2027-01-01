package main

import (
	"bytes"
	"fmt"
	"unicode"
)

func d3dCompileWarningError(stage, entry string, raw []byte) error {
	msg := bytes.TrimRightFunc(raw, func(r rune) bool {
		return r == 0 || unicode.IsSpace(r)
	})
	if len(msg) == 0 {
		return nil
	}
	return fmt.Errorf("D3DCompile(%s:%s) succeeded with compiler warnings: %s", stage, entry, msg)
}
