//go:build linux && !android && (amd64 || arm64)

package vulkannative

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestVKDebugUtilsCallbackGuardsFFIPanic(t *testing.T) {
	const envKey = "AMBI_TEST_VK_DEBUG_FFI_PANIC"
	if os.Getenv(envKey) == "1" {
		testDebugCallbackHook = func() {
			panic("vk-debug-ffi-boom")
		}
		_ = vkDebugUtilsCallback(0, 0, 0, 0)
		os.Exit(0)
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestVKDebugUtilsCallbackGuardsFFIPanic$")
	cmd.Env = append(os.Environ(), envKey+"=1")
	out, err := cmd.CombinedOutput()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 2 {
		t.Fatalf("err=%v (want exit code 2)\noutput:\n%s", err, out)
	}
	s := string(out)
	if !strings.Contains(s, "ambi: fatal panic in FFI callback") || !strings.Contains(s, "vk-debug-ffi-boom") {
		t.Fatalf("stderr missing header or panic value:\n%s", s)
	}
}
