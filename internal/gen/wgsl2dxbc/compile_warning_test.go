package main

import (
	"strings"
	"testing"
)

func TestD3DCompileWarningError(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string
	}{
		{name: "nil"},
		{name: "empty", raw: ""},
		{name: "nul", raw: "\x00\x00"},
		{name: "whitespace", raw: " \t\r\n"},
		{name: "mixed_trailing_padding", raw: " \t\x00\r\n\x00"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := d3dCompileWarningError("fragment", "fs_image", []byte(tc.raw)); err != nil {
				t.Fatalf("empty diagnostics rejected: %v", err)
			}
		})
	}

	const warning = "warning X4000: use of potentially uninitialized variable"
	err := d3dCompileWarningError("fragment", "fs_image", []byte(warning+"\r\n\x00 \t"))
	if err == nil {
		t.Fatal("non-empty compiler warning was accepted")
	}
	for _, want := range []string{"D3DCompile(fragment:fs_image)", "succeeded with compiler warnings", warning} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}
}
