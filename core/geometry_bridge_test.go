package core

import (
	"context"
	"sync"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
)

func TestGeometryBridge(t *testing.T) {
	t.Run("nil_typed_nil_wrong_type_cross_app_and_open_closed_read", func(t *testing.T) {
		var nilHandle *appBridgeHandle
		if dto, ok := nilHandle.WindowGeometry(nil); ok || dto != (corebridge.WindowGeometryDTO{}) {
			t.Fatalf("nil handle WindowGeometry = (%+v, %v), want zero/false", dto, ok)
		}
		emptyHandle := &appBridgeHandle{}
		if dto, ok := emptyHandle.WindowGeometry(nil); ok || dto != (corebridge.WindowGeometryDTO{}) {
			t.Fatalf("nil app handle WindowGeometry = (%+v, %v), want zero/false", dto, ok)
		}

		app1 := NewApp()
		defer app1.closeApp()
		app2 := NewApp()
		defer app2.closeApp()

		hc1 := newHeadlessCore(corebridge.HeadlessConfig{
			App:    app1,
			Width:  640,
			Height: 480,
			Root:   Div().Style(NewStyle().Width(50).Height(50).Build()),
		})
		defer hc1.Close()

		hc2 := newHeadlessCore(corebridge.HeadlessConfig{
			App:    app2,
			Width:  500,
			Height: 400,
			Root:   Div().Style(NewStyle().Width(50).Height(50).Build()),
		})
		defer hc2.Close()

		gb, ok := corebridge.AppBridge(app1).(corebridge.GeometryBridge)
		if !ok {
			t.Fatal("AppBridge(app1) must implement corebridge.GeometryBridge")
		}

		var typedNilWin *Window
		for _, bad := range []any{nil, typedNilWin, "not-a-window", 42, hc2.win} {
			if dto, gotOK := gb.WindowGeometry(bad); gotOK || dto != (corebridge.WindowGeometryDTO{}) {
				t.Fatalf("WindowGeometry(%#v) = (%+v, %v), want zero/false", bad, dto, gotOK)
			}
		}

		// Live headless window derives normal size from viewport & limits and never reports Minimized.
		hc1.win.SetSizeLimits(Size{Width: 300, Height: 200}, Size{Width: 500, Height: 350})
		hc1.SetWindowState(uint8(WindowStateMaximized))
		hc1.Resize(1200, 900, 1)
		hc1.SetWindowState(uint8(WindowStateMinimized))

		got, ok := gb.WindowGeometry(hc1.win)
		want := corebridge.WindowGeometryDTO{
			Placement:    "",
			NormalWidth:  500,
			NormalHeight: 350,
			State:        uint8(WindowStateMaximized),
		}
		if !ok || got != want {
			t.Fatalf("open headless WindowGeometry = (%+v, %v), want (%+v, true)", got, ok, want)
		}

		// Closed window remains readable with frozen DTO.
		hc1.Close()
		gotClosed, ok := gb.WindowGeometry(hc1.win)
		if !ok || gotClosed != want {
			t.Fatalf("closed headless WindowGeometry = (%+v, %v), want (%+v, true)", gotClosed, ok, want)
		}
	})

	t.Run("owns_app_headless_close_keeps_frozen_dto_readable", func(t *testing.T) {
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:  700,
			Height: 500,
			State:  uint8(WindowStateMaximized),
			Root:   Div().Style(NewStyle().Width(50).Height(50).Build()),
		})
		app := hc.app
		win := hc.win
		gb, ok := corebridge.AppBridge(app).(corebridge.GeometryBridge)
		if !ok {
			t.Fatal("AppBridge(ownsApp) must implement corebridge.GeometryBridge")
		}

		win.SetSizeLimits(Size{Width: 200, Height: 150}, Size{Width: 480, Height: 360})
		hc.Resize(1280, 720, 1)
		hc.SetWindowState(uint8(WindowStateMinimized))

		// Closing an ownsApp headless window also closes app; WindowGeometry MUST NOT gate on isAlive().
		hc.Close()
		if app.isAlive() {
			t.Fatal("expected ownsApp headless Close() to close app")
		}
		got, ok := gb.WindowGeometry(win)
		want := corebridge.WindowGeometryDTO{
			Placement:    "",
			NormalWidth:  480,
			NormalHeight: 360,
			State:        uint8(WindowStateMaximized),
		}
		if !ok || got != want {
			t.Fatalf("ownsApp closed WindowGeometry = (%+v, %v), want (%+v, true)", got, ok, want)
		}
	})

	t.Run("native_window_open_and_closed_read_without_calling_platform_getters", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var gw *fakeGeometryRealWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			gw = newFakeGeometryRealWindow(plat, opts, h)
			gw.state = platform.WindowStateMaximized
			gw.normalW, gw.normalH = 820, 610
			gw.placement = "mac:v1:bridge"
			return gw, nil
		}

		app := NewApp()
		var win *Window
		var bridge corebridge.GeometryBridge
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			var werr error
			win, werr = a.OpenWindow(WindowOptions{Width: 640, Height: 480}, Div())
			if werr != nil {
				return werr
			}
			var ok bool
			bridge, ok = corebridge.AppBridge(a).(corebridge.GeometryBridge)
			if !ok {
				t.Fatal("real AppBridge must implement GeometryBridge")
			}

			stateBefore := gw.stateCalls
			normBefore := gw.normalSizeCalls
			placeBefore := gw.placementCalls
			got, ok := bridge.WindowGeometry(win)
			want := corebridge.WindowGeometryDTO{
				Placement:    "mac:v1:bridge",
				NormalWidth:  820,
				NormalHeight: 610,
				State:        uint8(WindowStateMaximized),
			}
			if !ok || got != want {
				t.Fatalf("native WindowGeometry = (%+v, %v), want (%+v, true)", got, ok, want)
			}
			if gw.stateCalls != stateBefore || gw.normalSizeCalls != normBefore || gw.placementCalls != placeBefore {
				t.Fatal("WindowGeometry must read core snapshot without calling platform getters")
			}
			win.Close()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}

		stateBefore := gw.stateCalls
		normBefore := gw.normalSizeCalls
		placeBefore := gw.placementCalls
		got, ok := bridge.WindowGeometry(win)
		want := corebridge.WindowGeometryDTO{
			Placement:    "mac:v1:bridge",
			NormalWidth:  820,
			NormalHeight: 610,
			State:        uint8(WindowStateMaximized),
		}
		if !ok || got != want {
			t.Fatalf("closed native WindowGeometry = (%+v, %v), want (%+v, true)", got, ok, want)
		}
		if gw.stateCalls != stateBefore || gw.normalSizeCalls != normBefore || gw.placementCalls != placeBefore {
			t.Fatal("closed WindowGeometry must not call platform getters")
		}
	})

	t.Run("off_ui_thread_panics_under_ambi_dev_or_race", func(t *testing.T) {
		if unsafe.Sizeof(threadGuard{}) == 0 {
			t.Skip("UI-thread check active only under ambi_dev or race builds")
		}
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root:   Div().Style(NewStyle().Width(50).Height(50).Build()),
		})
		defer hc.Close()
		gb := corebridge.AppBridge(hc.app).(corebridge.GeometryBridge)

		var pv any
		var wg sync.WaitGroup
		wg.Go(func() {
			defer func() { pv = recover() }()
			_, _ = gb.WindowGeometry(hc.win)
		})
		wg.Wait()
		want := lifecyclePhaseError{op: "App.WindowGeometry", phase: "non-UI thread"}
		if pv != want {
			t.Fatalf("off-UI-thread WindowGeometry panic = %#v, want %#v", pv, want)
		}
	})

	t.Run("background_goroutine_reads_via_run_sync", func(t *testing.T) {
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:  520,
			Height: 380,
			State:  uint8(WindowStateFullScreen),
			Root:   Div().Style(NewStyle().Width(50).Height(50).Build()),
		})
		defer hc.Close()
		ah := corebridge.AppBridge(hc.app)
		gb := ah.(corebridge.GeometryBridge)

		done := make(chan struct{})
		var got corebridge.WindowGeometryDTO
		var gotOK bool
		var runErr error
		go func() {
			defer close(done)
			runErr = ah.RunSync(context.Background(), func() {
				got, gotOK = gb.WindowGeometry(hc.win)
			})
		}()

		for {
			select {
			case <-done:
				if runErr != nil {
					t.Fatalf("RunSync error: %v", runErr)
				}
				want := corebridge.WindowGeometryDTO{
					NormalWidth:  520,
					NormalHeight: 380,
					State:        uint8(WindowStateFullScreen),
				}
				if !gotOK || got != want {
					t.Fatalf("RunSync WindowGeometry = (%+v, %v), want (%+v, true)", got, gotOK, want)
				}
				return
			case <-hc.ExtWakeCh():
				hc.Frame()
			}
		}
	})

	t.Run("headless_config_on_geometry_change_type_check_panics_before_app_init", func(t *testing.T) {
		var typedNil func(*Cx)
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:            400,
			Height:           300,
			Root:             Div(),
			OnGeometryChange: typedNil,
		})
		hc.Close()

		var pv any
		func() {
			defer func() { pv = recover() }()
			_ = newHeadlessCore(corebridge.HeadlessConfig{
				App:              "bad-app-must-not-be-validated-first",
				OnGeometryChange: func() {},
			})
		}()
		const want = "core: HeadlessConfig.OnGeometryChange must be func(*core.Cx)"
		if pv != want {
			t.Fatalf("invalid OnGeometryChange panic = %#v, want %q", pv, want)
		}
	})
}
