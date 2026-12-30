//go:build darwin && arm64 && !ios

package metalnative

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestMetalNativeCompletionCallbacksFatalFFIExit2(t *testing.T) {
	const envKey = "AMBI_TEST_METALNATIVE_FFI_MODE"
	if mode := os.Getenv(envKey); mode != "" {
		id := deviceRegistry.nextID.Add(1)
		d := &Device{
			id:      id,
			epoch:   id,
			closeCh: make(chan struct{}),
		}
		d.inFlight.init(2)
		d.present.init(2)
		d.present.pending = append(d.present.pending, pendingPresent{
			seq:      7,
			drawable: 0x1111,
			cb:       0x2222,
		})
		deviceRegistry.mu.Lock()
		deviceRegistry.devices[id] = d
		deviceRegistry.mu.Unlock()

		switch mode {
		case "cmdbuf-bg":
			gate := func(uint64, uint64, uint64, <-chan struct{}) {
				panic("metal-cmdbuf-ffi-boom")
			}
			testCompletionGate.Store(&gate)
			done := make(chan struct{})
			go func() {
				onCmdBufCompleted(&completionBlockLiteral{devID: id, epoch: id, seq: 1}, 0)
				close(done)
			}()
			<-done
		case "present-bg":
			testSurfaceHooks.Store(&surfaceTestHooks{
				beforePresentFinish: func() {
					panic("metal-present-ffi-boom")
				},
			})
			done := make(chan struct{})
			go func() {
				onPresentCmdBufCompleted(&completionBlockLiteral{devID: id, epoch: id, seq: 7}, 0)
				close(done)
			}()
			<-done
		}
		os.Exit(0)
	}

	for _, tc := range []struct {
		mode string
		want string
	}{
		{"cmdbuf-bg", "metal-cmdbuf-ffi-boom"},
		{"present-bg", "metal-present-ffi-boom"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestMetalNativeCompletionCallbacksFatalFFIExit2$")
			cmd.Env = append(os.Environ(), envKey+"="+tc.mode)
			out, err := cmd.CombinedOutput()
			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) || exitErr.ExitCode() != 2 {
				t.Fatalf("mode %s: err=%v (want exit code 2)\noutput:\n%s", tc.mode, err, out)
			}
			s := string(out)
			if !strings.Contains(s, "ambi: fatal panic in FFI callback") || !strings.Contains(s, tc.want) {
				t.Fatalf("mode %s: stderr missing header or panic value %q:\n%s", tc.mode, tc.want, s)
			}
		})
	}
}
