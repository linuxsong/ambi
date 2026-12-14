//go:build darwin && !ios && arm64

package darwin

import (
	"runtime"
	"strings"
	"testing"

	"github.com/ebitengine/purego/objc"
)

func TestWebEvalResult(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatal(err)
	}
	t.Run("null", func(t *testing.T) {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		withPool(func() {
			for _, value := range []objc.ID{0, send(class("NSNull"), "null")} {
				if got, err := webEvalResult(value); err != nil || got != "null" {
					t.Errorf("null result = %q, %v", got, err)
				}
			}
		})
	})
	// Account for both JSON quotes. In the last case the limit falls one
	// byte into a three-byte UTF-8 character.
	for _, tc := range []struct {
		name   string
		fill   int
		suffix string
	}{
		{"cap", maxStringLength - 2, ""},
		{"cap+1", maxStringLength - 1, ""},
		{"multibyte", maxStringLength - 2, "界"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			withPool(func() {
				input := strings.Repeat("x", tc.fill) + tc.suffix
				got, err := webEvalResult(nsString(input))
				if len(input)+2 > maxStringLength {
					if err == nil || !strings.Contains(err.Error(), "64 MiB") || got != "" {
						t.Fatalf("oversize result: len=%d err=%v", len(got), err)
					}
					return
				}
				if err != nil || len(got) != maxStringLength || got[0] != '"' || got[len(got)-1] != '"' || got[1:len(got)-1] != input {
					t.Fatalf("incomplete result: len=%d err=%v", len(got), err)
				}
			})
		})
	}
}
