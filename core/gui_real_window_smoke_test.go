//go:build !js && !android && !ios

package core

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/testexcl"
)

const (
	realSmokeChildEnv = "AMBI_CORE_REAL_SMOKE_CHILD"
	guiTestScopeEnv   = "AMBI_GUI_TEST_SCOPE"
)

func TestMain(m *testing.M) {
	if scenario := os.Getenv(realSmokeChildEnv); scenario != "" {
		runtime.LockOSThread()
		os.Exit(runRealWindowSmokeChild(scenario))
	}
	os.Exit(m.Run())
}

func runRealWindowSmokeChild(scenario string) int {
	switch scenario {
	case "hidden_lifecycle":
		return runHiddenLifecycleSmoke()
	case "hidden_go_panic":
		return runHiddenPanicSmoke(false)
	case "hidden_ffi_panic":
		return runHiddenPanicSmoke(true)
	case "visible_presented":
		return runVisiblePresentedSmoke()
	default:
		fmt.Fprintf(os.Stderr, "unknown smoke scenario %q\n", scenario)
		return 10
	}
}

func runHiddenLifecycleSmoke() int {
	var onClosedCnt atomic.Int32
	var postRan atomic.Bool
	err := Run(AppOptions{
		Identity: AppIdentity{ID: "dev.ambi.smoke.hidden", Name: "AmbiSmokeHidden", Version: "0.1"},
	}, func(app *App) error {
		w, err := app.OpenWindow(WindowOptions{
			Title:  "Hidden Smoke",
			Width:  240,
			Height: 160,
			Hidden: true,
			OnClosed: func() {
				onClosedCnt.Add(1)
			},
		}, Div(Text("Hidden")))
		if err != nil {
			return err
		}
		if w.Visible() || w.Closed() || w.ID() == 0 {
			return fmt.Errorf("unexpected hidden window state: vis=%v closed=%v id=%d", w.Visible(), w.Closed(), w.ID())
		}
		go func() {
			time.Sleep(15 * time.Millisecond)
			if !app.Post(func() {
				postRan.Store(true)
				w.Close()
			}) {
				fmt.Fprintln(os.Stderr, "UNEXPECTED_POST_REJECTED")
			}
		}()
		return nil
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "hidden_lifecycle Run failed: %v\n", err)
		return 11
	}
	if !postRan.Load() || onClosedCnt.Load() != 1 {
		fmt.Fprintf(os.Stderr, "hidden_lifecycle mismatch: postRan=%v onClosed=%d\n", postRan.Load(), onClosedCnt.Load())
		return 12
	}
	fmt.Fprintln(os.Stderr, "HIDDEN_LIFECYCLE_OK")
	return 0
}

func runHiddenPanicSmoke(viaPost bool) int {
	var onClosedCnt atomic.Int32
	var recovered any
	func() {
		defer func() {
			recovered = recover()
		}()
		err := Run(AppOptions{
			Identity: AppIdentity{ID: "dev.ambi.smoke.panic", Name: "AmbiSmokePanic", Version: "0.1"},
		}, func(app *App) error {
			_, err := app.OpenWindow(WindowOptions{
				Title:  "Panic Smoke",
				Width:  200,
				Height: 120,
				Hidden: true,
				OnClosed: func() {
					onClosedCnt.Add(1)
					fmt.Fprintln(os.Stderr, "UNEXPECTED_ON_CLOSED")
				},
			}, Div())
			if err != nil {
				return err
			}
			if !viaPost {
				panic("core-smoke-go-panic")
			}
			app.Post(func() {
				panic("core-smoke-ffi-panic")
			})
			return nil
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "panic smoke Run error: %v\n", err)
			os.Exit(13)
		}
	}()

	if onClosedCnt.Load() != 0 {
		fmt.Fprintf(os.Stderr, "OnClosed ran during panic unwind: %d\n", onClosedCnt.Load())
		return 14
	}
	// On native FFI callback paths (macOS setup/Post, Windows Post), the FFI
	// boundary prints the original stack trace and calls os.Exit(2) directly
	// without returning here. Pure Go stack paths (Win32 setup, Linux setup/Post)
	// bubble up the original Go panic value cleanly.
	if viaPost {
		if recovered != "core-smoke-ffi-panic" {
			fmt.Fprintf(os.Stderr, "unexpected Post panic value: %#v\n", recovered)
			return 15
		}
		fmt.Fprintln(os.Stderr, "HIDDEN_FFI_PANIC_OK")
		return 0
	}
	if recovered != "core-smoke-go-panic" {
		fmt.Fprintf(os.Stderr, "unexpected setup panic value: %#v\n", recovered)
		return 16
	}
	fmt.Fprintln(os.Stderr, "HIDDEN_GO_PANIC_OK")
	return 0
}

func runVisiblePresentedSmoke() int {
	var onClosedCnt atomic.Int32
	var presentedAfterResize uint64
	var presentedAfterReactivate uint64
	var firstPresented uint64
	var firstPhysW, firstPhysH int
	var resizedPhysW, resizedPhysH int
	var resizedSize Size
	var shotW, shotH int
	var shotNonZero bool
	var shotSample [4]uint8
	var shotColorMatched bool
	var smokeErr error
	wantResize := Size{Width: 360, Height: 240}
	runDoneCh := make(chan struct{})

	err := Run(AppOptions{
		Identity: AppIdentity{ID: "dev.ambi.smoke.visible", Name: "AmbiSmokeVisible", Version: "0.1"},
	}, func(app *App) error {
		label := NewState("Initial")
		bgColor := NewState(RGB(0x224466))
		w, err := app.OpenWindow(WindowOptions{
			Title:  "Visible GPU Smoke",
			Width:  280,
			Height: 180,
			Hidden: false,
			OnClosed: func() {
				onClosedCnt.Add(1)
			},
		}, Func(func(cx *Cx) Element {
			return Div(Text(label.Get(cx))).Style(NewStyle().Width(360).Height(240).Background(bgColor.Get(cx)).Build())
		}))
		if err != nil {
			return err
		}

		go func() {
			deadline := time.Now().Add(8 * time.Second)
			step := 0
			var postResizeBase uint64
			var postHideBase uint64
			shotPending := false
		pollLoop:
			for time.Now().Before(deadline) {
				doneCh := make(chan bool, 1)
				ok := app.Post(func() {
					if w.Closed() || w.host == nil {
						doneCh <- true
						return
					}
					switch step {
					case 0:
						if w.host.presentedFrames > 0 {
							firstPresented = w.host.presentedFrames
							firstPhysW, firstPhysH = w.host.physWidth, w.host.physHeight
							w.SetSize(wantResize)
							step = 1
						}
						doneCh <- false
					case 1:
						curSize := w.Size()
						physChanged := w.host.physWidth != firstPhysW || w.host.physHeight != firstPhysH
						if curSize == wantResize && physChanged {
							postResizeBase = w.host.presentedFrames
							label.Set("Resized")
							step = 2
						}
						doneCh <- false
					case 2:
						if w.host.presentedFrames > postResizeBase && w.host.presentDirty == 0 {
							presentedAfterResize = w.host.presentedFrames
							resizedSize = w.Size()
							resizedPhysW, resizedPhysH = w.host.physWidth, w.host.physHeight
							// Exercise Hide -> dirty mutation while hidden -> Activate recovery.
							postHideBase = w.host.presentedFrames
							w.Hide()
							label.Set("Reactivated")
							bgColor.Set(RGB(0xCC4422))
							w.Activate()
							step = 3
						}
						doneCh <- false
					case 3:
						if w.host.presentedFrames > postHideBase && w.host.presentDirty == 0 {
							presentedAfterReactivate = w.host.presentedFrames
							if !shotPending {
								shotPending = true
								w.screenshotForAgent(false, func(img *image.RGBA, aerr *corebridge.AgentError) {
									if aerr != nil {
										smokeErr = fmt.Errorf("real-window screenshot failed: %s", aerr.Message)
									} else if img != nil {
										shotW, shotH = img.Bounds().Dx(), img.Bounds().Dy()
										for _, b := range img.Pix {
											if b != 0 {
												shotNonZero = true
												break
											}
										}
										if shotW > 0 && shotH > 0 {
											px := img.RGBAAt(shotW/2, (shotH*3)/4)
											shotSample = [4]uint8{px.R, px.G, px.B, px.A}
											absDiff := func(a, b uint8) uint8 {
												if a >= b {
													return a - b
												}
												return b - a
											}
											shotColorMatched = absDiff(px.R, 0xCC) <= 8 &&
												absDiff(px.G, 0x44) <= 8 &&
												absDiff(px.B, 0x22) <= 8 &&
												px.A == 0xFF
										}
									}
									w.Close()
								})
							}
							step = 4
						}
						doneCh <- false
					case 4:
						doneCh <- false
					}
				})
				if !ok {
					return
				}
				rem := time.Until(deadline)
				if rem <= 0 {
					break pollLoop
				}
				timer := time.NewTimer(rem)
				select {
				case done := <-doneCh:
					timer.Stop()
					if done {
						return
					}
				case <-runDoneCh:
					timer.Stop()
					return
				case <-timer.C:
					break pollLoop
				}
				time.Sleep(16 * time.Millisecond)
			}
			app.Post(func() {
				smokeErr = fmt.Errorf("timed out waiting for visible GPU presentation/resize/screenshot (step=%d first=%d afterResize=%d afterReactivate=%d size=%+v phys=%dx%d->%dx%d dirty=%d)",
					step, firstPresented, presentedAfterResize, presentedAfterReactivate, w.Size(), firstPhysW, firstPhysH, w.host.physWidth, w.host.physHeight, w.host.presentDirty)
				w.Close()
			})
		}()
		return nil
	})
	close(runDoneCh)
	if err != nil {
		fmt.Fprintf(os.Stderr, "visible_presented Run failed: %v\n", err)
		return 20
	}
	if smokeErr != nil {
		fmt.Fprintf(os.Stderr, "visible_presented failed: %v\n", smokeErr)
		return 21
	}
	physChanged := resizedPhysW != firstPhysW || resizedPhysH != firstPhysH
	if firstPresented == 0 || presentedAfterResize <= firstPresented || presentedAfterReactivate <= presentedAfterResize || resizedSize != wantResize || !physChanged || shotW <= 0 || shotH <= 0 || !shotNonZero || !shotColorMatched || onClosedCnt.Load() != 1 {
		fmt.Fprintf(os.Stderr, "visible_presented assertions failed: first=%d afterResize=%d afterReactivate=%d size=%+v phys=%dx%d->%dx%d shot=%dx%d(nonZero=%v sample=%v matched=%v) onClosed=%d\n",
			firstPresented, presentedAfterResize, presentedAfterReactivate, resizedSize, firstPhysW, firstPhysH, resizedPhysW, resizedPhysH, shotW, shotH, shotNonZero, shotSample, shotColorMatched, onClosedCnt.Load())
		return 22
	}
	fmt.Fprintf(os.Stderr, "VISIBLE_PRESENTED_OK:%d->%d->%d phys=%dx%d->%dx%d shot=%dx%d rgba=%v\n",
		firstPresented, presentedAfterResize, presentedAfterReactivate, firstPhysW, firstPhysH, resizedPhysW, resizedPhysH, shotW, shotH, shotSample)
	return 0
}

func spawnRealSmokeChild(t *testing.T, scenario string, timeout time.Duration) (string, int, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^$")
	env := make([]string, 0, len(os.Environ())+1)
	for _, entry := range os.Environ() {
		if strings.HasPrefix(entry, realSmokeChildEnv+"=") {
			continue
		}
		env = append(env, entry)
	}
	env = append(env, realSmokeChildEnv+"="+scenario)
	cmd.Env = env
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	if ctx.Err() != nil {
		return stderr.String(), -1, fmt.Errorf("smoke child %s timed out after %v: %w", scenario, timeout, ctx.Err())
	}
	if err == nil {
		return stderr.String(), 0, nil
	}
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		return stderr.String(), exitErr.ExitCode(), nil
	}
	return stderr.String(), -1, err
}

func requireGUITestScope(t *testing.T, wantScope string) {
	t.Helper()
	if os.Getenv("AMBI_GUI_TESTS") != "1" {
		t.Skip("set AMBI_GUI_TESTS=1 to run Tier 2 real-window smoke tests")
	}
	if scope := strings.TrimSpace(os.Getenv(guiTestScopeEnv)); scope != "" && scope != wantScope {
		t.Skipf("skipping %s real-window smoke test under %s=%q", wantScope, guiTestScopeEnv, scope)
	}
}

func TestGUIRealWindowHiddenLifecycleAndPanicSmoke(t *testing.T) {
	testexcl.Exclusive(t)
	requireGUITestScope(t, "hidden")

	// Cross-OS panic behavior matrix (ADR-127 §6.3, D4723):
	//  - macOS: setup() runs inside applicationDidFinishLaunching: (ObjC FFI)
	//    and Post() runs inside CFRunLoopSource (ObjC FFI) -> both exit(2).
	//  - Windows: setup() runs on Go's Run stack -> recoverable Go panic;
	//    Post() runs inside helperProc (Win32 FFI) -> exit(2).
	//  - Linux (X11/Wayland): both setup() and Post() run on Go's Run loop ->
	//    recoverable Go panics.
	setupExits2 := runtime.GOOS == "darwin"
	postExits2 := runtime.GOOS == "darwin" || runtime.GOOS == "windows"

	type smokeCase struct {
		name     string
		scenario string
		wantCode int
		wantSubs []string
	}
	cases := []smokeCase{
		{
			name:     "HiddenLifecycle",
			scenario: "hidden_lifecycle",
			wantCode: 0,
			wantSubs: []string{"HIDDEN_LIFECYCLE_OK"},
		},
	}
	if setupExits2 {
		cases = append(cases, smokeCase{
			name:     "HiddenSetupPanicDirectExit",
			scenario: "hidden_go_panic",
			wantCode: 2,
			wantSubs: []string{"ambi: fatal panic in FFI callback", "core-smoke-go-panic", "runHiddenPanicSmoke"},
		})
	} else {
		cases = append(cases, smokeCase{
			name:     "HiddenSetupPanicRecoverableGo",
			scenario: "hidden_go_panic",
			wantCode: 0,
			wantSubs: []string{"HIDDEN_GO_PANIC_OK"},
		})
	}
	if postExits2 {
		cases = append(cases, smokeCase{
			name:     "HiddenPostPanicDirectExit",
			scenario: "hidden_ffi_panic",
			wantCode: 2,
			wantSubs: []string{"ambi: fatal panic in FFI callback", "core-smoke-ffi-panic", "runHiddenPanicSmoke"},
		})
	} else {
		cases = append(cases, smokeCase{
			name:     "HiddenPostPanicRecoverableGo",
			scenario: "hidden_ffi_panic",
			wantCode: 0,
			wantSubs: []string{"HIDDEN_FFI_PANIC_OK"},
		})
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stderr, code, err := spawnRealSmokeChild(t, tc.scenario, 10*time.Second)
			if err != nil {
				t.Fatalf("spawn %s: %v\nstderr:\n%s", tc.scenario, err, stderr)
			}
			if code != tc.wantCode {
				t.Fatalf("%s exit=%d, want %d\nstderr:\n%s", tc.scenario, code, tc.wantCode, stderr)
			}
			for _, sub := range tc.wantSubs {
				if !strings.Contains(stderr, sub) {
					t.Fatalf("%s stderr missing %q\nstderr:\n%s", tc.scenario, sub, stderr)
				}
			}
			if strings.Contains(stderr, "UNEXPECTED_") {
				t.Fatalf("%s emitted unexpected marker:\n%s", tc.scenario, stderr)
			}
		})
	}
}

func TestGUIRealWindowVisiblePresentedFramesSmoke(t *testing.T) {
	testexcl.Exclusive(t)
	requireGUITestScope(t, "visible")

	stderr, code, err := spawnRealSmokeChild(t, "visible_presented", 10*time.Second)
	if err != nil {
		t.Fatalf("spawn visible_presented: %v\nstderr:\n%s", err, stderr)
	}
	if code != 0 || !strings.Contains(stderr, "VISIBLE_PRESENTED_OK:") {
		t.Fatalf("visible_presented exit=%d\nstderr:\n%s", code, stderr)
	}
}
