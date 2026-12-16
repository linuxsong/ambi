package gpu

import (
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/gpu/webgputest"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

func recordingSurface(t *testing.T, c *Context, width, height int) *Surface {
	t.Helper()
	s, err := c.NewSurface(platform.SurfaceTarget{})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Configure(width, height); err != nil {
		t.Fatal(err)
	}
	return s
}

func surfaceFrame() *scene.Scene {
	var frame scene.Scene
	frame.Reset(32, 32, black)
	frame.AddQuad(scene.Quad{Bounds: scene.Rect{W: 4, H: 4}, Fill: white})
	return &frame
}

// lifecycle includes surface and queue operations whose order matters for
// recovery. It preserves the order relative to command and texture release.
func lifecycle(calls []webgputest.Call) []string {
	var names []string
	for _, call := range calls {
		switch call.Method {
		case "CreateSurface", "ConfigureSurface", "UnconfigureSurface", "ReleaseSurface", "CurrentTexture", "Present", "ReleaseTexture", "ReleaseTextureView", "Submit", "ReleaseCommandBuffer":
			names = append(names, call.Method)
		}
	}
	return names
}

func TestDeviceSurfaceRecovery(t *testing.T) {
	success := []string{"CurrentTexture", "Submit", "ReleaseCommandBuffer", "Present", "ReleaseTextureView", "ReleaseTexture"}
	for _, tc := range []struct {
		name          string
		status        webgpu.SurfaceStatus
		before, after []string
	}{
		{"outdated", webgpu.SurfaceStatusOutdated, []string{"CurrentTexture", "ReleaseTexture", "ConfigureSurface"}, nil},
		{"lost", webgpu.SurfaceStatusLost, []string{"CurrentTexture", "ReleaseTexture", "UnconfigureSurface", "ReleaseSurface", "CreateSurface", "ConfigureSurface"}, nil},
		{"suboptimal", webgpu.SurfaceStatusSuboptimal, nil, []string{"ConfigureSurface"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, d := recordingContext(t)
			s := recordingSurface(t, c, 32, 32)
			initial := s.nativeHandle()
			d.Acquisitions = []webgputest.Acquisition{{Status: tc.status, WithTexture: true}}
			d.Calls = nil
			if err := s.Render(surfaceFrame(), nil); err != nil {
				t.Fatal(err)
			}
			want := slices.Concat(tc.before, success, tc.after)
			if got := lifecycle(d.Calls); !slices.Equal(got, want) {
				t.Fatalf("surface calls %v, want %v", got, want)
			}
			if (initial != s.nativeHandle()) != (tc.status == webgpu.SurfaceStatusLost) {
				t.Fatalf("surface changed from %d to %d", initial, s.nativeHandle())
			}
			if tc.status == webgpu.SurfaceStatusSuboptimal {
				d.Acquisitions = []webgputest.Acquisition{{Status: tc.status}}
				d.Calls = nil
				if err := s.Render(surfaceFrame(), nil); err != nil || !slices.Equal(lifecycle(d.Calls), success) {
					t.Fatalf("second suboptimal: %v, %v", err, lifecycle(d.Calls))
				}
			}
		})
	}
}

func TestDeviceSkippedFramesFlushWrites(t *testing.T) {
	c, d := recordingContext(t)
	s := recordingSurface(t, c, 32, 32)
	for _, status := range []webgpu.SurfaceStatus{webgpu.SurfaceStatusTimeout, webgpu.SurfaceStatusOccluded, webgpu.SurfaceStatusOccluded} {
		d.Acquisitions = []webgputest.Acquisition{{Status: status}}
		d.Calls = nil
		err := s.Render(surfaceFrame(), nil)
		if !errors.Is(err, ErrSkipped) || errors.Is(err, ErrOccluded) != (status == webgpu.SurfaceStatusOccluded) {
			t.Fatalf("status %d: %v", status, err)
		}
		var (
			writesBeforeAcquire int
			afterAcquire        []string
			seenAcquire         bool
		)
		for _, call := range d.Calls {
			switch call.Method {
			case "WriteBuffer":
				if seenAcquire {
					afterAcquire = append(afterAcquire, call.Method)
				} else {
					writesBeforeAcquire++
				}
			case "CurrentTexture":
				seenAcquire = true
				afterAcquire = append(afterAcquire, call.Method)
			case "Submit", "Present":
				afterAcquire = append(afterAcquire, call.Method)
			}
			if call.Method == "Submit" && call.Handle != 0 {
				t.Fatalf("submitted command %d while skipped", call.Handle)
			}
		}
		if writesBeforeAcquire == 0 || !slices.Equal(afterAcquire, []string{"CurrentTexture", "Submit"}) {
			t.Fatalf("skipped frame writes=%d afterAcquire=%v", writesBeforeAcquire, afterAcquire)
		}
	}
	if stats := c.Stats(); stats.Frames != 0 || stats.WriteFlushes != 3 {
		t.Fatalf("skipped frames: %+v", stats)
	}
	d.InjectFault(errors.New("device fault"))
	d.Calls = nil
	c.flushWrites()
	if len(lifecycle(d.Calls)) != 0 {
		t.Fatalf("flush after fault: %v", d.Calls)
	}
}

func TestDeviceFailedEncodingIsNotSubmitted(t *testing.T) {
	c, d := recordingContext(t)
	encoder := d.CreateCommandEncoder()
	defer d.ReleaseCommandEncoder(encoder)
	// Native Finish can report validation and return a nonzero error object.
	d.FailCreation = d.Creations + 1
	d.Calls = nil
	if err := c.submit(encoder); err == nil {
		t.Fatal("invalid command submitted")
	}
	if got := lifecycle(d.Calls); !slices.Equal(got, []string{"ReleaseCommandBuffer"}) || c.Stats().Frames != 0 {
		t.Fatalf("invalid encoding: %v", got)
	}
}

func TestDeviceConfigureAfterLoss(t *testing.T) {
	c, d := recordingContext(t)
	s := recordingSurface(t, c, 32, 32)
	d.LoseDevice()
	d.Calls = nil
	if err := s.Configure(48, 48); err == nil {
		t.Fatal("configured lost device")
	}
	if len(lifecycle(d.Calls)) != 0 {
		t.Fatalf("configuration touched the device: %v", d.Calls)
	}
	if err := s.Configure(0, 0); err != nil {
		t.Fatal(err)
	}
	if err := s.Render(surfaceFrame(), nil); err == nil || errors.Is(err, ErrSkipped) {
		t.Fatalf("unconfigured lost device: %v", err)
	}
}

func TestDeviceAcquiredTextureFault(t *testing.T) {
	for _, mode := range []string{"validation", "loss", "submission", "present"} {
		t.Run(mode, func(t *testing.T) {
			c, d := recordingContext(t)
			s := recordingSurface(t, c, 32, 32)
			handle := s.nativeHandle()
			frame := surfaceFrame()
			prepareFrame(t, c, frame, nil)
			texture, _ := d.CurrentTexture(handle)
			switch mode {
			case "validation":
				d.InjectFault(errors.New("validation"))
			case "loss":
				d.LoseDevice()
			case "submission":
				d.FailSubmission = d.Submissions + 1
			case "present":
				d.PresentStatus = webgpu.SurfaceStatusError
			}
			d.Calls = nil
			if err := s.present(texture, frame, nil); err == nil {
				t.Fatal("faulty frame presented")
			}
			wantAbandoned := mode == "loss" || mode == "present"
			if s.Abandoned() != wantAbandoned {
				t.Fatalf("abandoned %v", s.Abandoned())
			}
			var want []string
			switch mode {
			case "validation":
				want = []string{"ReleaseTexture"}
			case "submission":
				want = []string{"Submit", "ReleaseCommandBuffer", "ReleaseTextureView", "ReleaseTexture"}
			case "present":
				want = []string{"Submit", "ReleaseCommandBuffer", "Present", "ReleaseTextureView"}
			}
			if got := lifecycle(d.Calls); !slices.Equal(got, want) {
				t.Fatalf("calls %v, want %v", got, want)
			}
			d.Calls = nil
			if wantAbandoned {
				if err := s.Render(frame, nil); err == nil || errors.Is(err, ErrSkipped) {
					t.Fatalf("reused abandoned surface: %v", err)
				}
				if err := s.Configure(64, 64); err == nil {
					t.Fatal("configured abandoned surface")
				}
				if d.Abandoned[handle] != texture {
					t.Fatal("wrong abandoned pair")
				}
			}
			s.Close()
			if wantAbandoned && len(lifecycle(d.Calls)) != 0 {
				t.Fatalf("abandoned surface used: %v", d.Calls)
			}
		})
	}
}

type hookPresentFrame struct {
	before func()
}

func (h hookPresentFrame) BeforePresent() {
	if h.before != nil {
		h.before()
	}
}

func TestSurfaceValidatorAbortsBeforeAcquireRetryAndPresent(t *testing.T) {
	t.Run("before_acquire", func(t *testing.T) {
		c, d := recordingContext(t)
		s := recordingSurface(t, c, 32, 32)
		d.Calls = nil
		flushes0 := c.Stats().WriteFlushes
		beforePresentCalls := 0
		s.SetNextPresentation(hookPresentFrame{before: func() { beforePresentCalls++ }})
		s.SetNextValidator(func() bool { return false })

		err := s.Render(surfaceFrame(), nil)
		if !errors.Is(err, ErrRevoked) || !errors.Is(err, ErrSkipped) {
			t.Fatalf("err = %v, want ErrRevoked (wrapping ErrSkipped)", err)
		}
		if got := lifecycle(d.Calls); slices.Contains(got, "CurrentTexture") || slices.Contains(got, "Present") {
			t.Fatalf("unexpected WSI calls before acquire: %v", got)
		}
		if beforePresentCalls != 0 {
			t.Fatalf("BeforePresent called %d times, want 0", beforePresentCalls)
		}
		if c.Stats().WriteFlushes != flushes0+1 {
			t.Fatalf("WriteFlushes = %d, want %d", c.Stats().WriteFlushes, flushes0+1)
		}
		if len(d.Violations) != 0 {
			t.Fatalf("strict violations: %v", d.Violations)
		}
	})

	t.Run("before_retry_acquire", func(t *testing.T) {
		c, d := recordingContext(t)
		s := recordingSurface(t, c, 32, 32)
		d.Acquisitions = []webgputest.Acquisition{{Status: webgpu.SurfaceStatusOutdated, WithTexture: true}}
		d.Calls = nil
		checks := 0
		beforePresentCalls := 0
		s.SetNextPresentation(hookPresentFrame{before: func() { beforePresentCalls++ }})
		s.SetNextValidator(func() bool {
			checks++
			return checks == 1 // valid before first acquire, revoked before retry
		})

		err := s.Render(surfaceFrame(), nil)
		if !errors.Is(err, ErrRevoked) {
			t.Fatalf("err = %v, want ErrRevoked", err)
		}
		acquires := 0
		for _, call := range d.Calls {
			if call.Method == "CurrentTexture" {
				acquires++
			}
			if call.Method == "Present" {
				t.Fatal("Present called after retry revocation")
			}
		}
		if acquires != 1 {
			t.Fatalf("CurrentTexture calls = %d, want 1", acquires)
		}
		if beforePresentCalls != 0 {
			t.Fatalf("BeforePresent called %d times, want 0", beforePresentCalls)
		}
		if len(d.Violations) != 0 {
			t.Fatalf("strict violations: %v", d.Violations)
		}
	})

	t.Run("after_submit_before_present", func(t *testing.T) {
		c, d := recordingContext(t)
		s := recordingSurface(t, c, 32, 32)
		d.Calls = nil
		checks := 0
		beforePresentCalls := 0
		s.SetNextPresentation(hookPresentFrame{before: func() { beforePresentCalls++ }})
		s.SetNextValidator(func() bool {
			checks++
			// Check 1: before acquire; Check 2: before encode; Check 3: before Present.
			return checks < 3
		})

		err := s.Render(surfaceFrame(), nil)
		if !errors.Is(err, ErrRevoked) {
			t.Fatalf("err = %v, want ErrRevoked", err)
		}
		got := lifecycle(d.Calls)
		if slices.Contains(got, "Present") {
			t.Fatalf("Present called despite revocation: %v", got)
		}
		if !slices.Contains(got, "Submit") || !slices.Contains(got, "ReleaseTexture") {
			t.Fatalf("expected submit & clean texture release, got %v", got)
		}
		if beforePresentCalls != 0 {
			t.Fatalf("BeforePresent called %d times, want 0", beforePresentCalls)
		}
		c.Close()
		if len(d.Violations) != 0 {
			t.Fatalf("strict violations after Close: %v", d.Violations)
		}
	})
}

type hookDevice struct {
	*webgputest.Device
	onCurrentTexture func(webgpu.Surface) (webgpu.Texture, webgpu.SurfaceStatus, bool)
	onCreateShader   func(webgpu.ShaderModuleDescriptor)
	onConfigure      func(webgpu.Surface, webgpu.SurfaceConfiguration)
	onRelease        func(webgpu.Surface)
	onPresent        func(webgpu.Surface)
	lostOnly         bool
}

func (h *hookDevice) CreateShaderModule(desc webgpu.ShaderModuleDescriptor) webgpu.ShaderModule {
	if h.onCreateShader != nil {
		h.onCreateShader(desc)
	}
	return h.Device.CreateShaderModule(desc)
}

func (h *hookDevice) DeviceLost() bool {
	if h.lostOnly {
		return true
	}
	return h.Device.DeviceLost()
}

func (h *hookDevice) CurrentTexture(s webgpu.Surface) (webgpu.Texture, webgpu.SurfaceStatus) {
	if h.onCurrentTexture != nil {
		if tex, st, handled := h.onCurrentTexture(s); handled {
			return tex, st
		}
	}
	return h.Device.CurrentTexture(s)
}

func (h *hookDevice) ConfigureSurface(s webgpu.Surface, cfg webgpu.SurfaceConfiguration) {
	if h.onConfigure != nil {
		h.onConfigure(s, cfg)
	}
	h.Device.ConfigureSurface(s, cfg)
}

func (h *hookDevice) ReleaseSurface(s webgpu.Surface) {
	if h.onRelease != nil {
		h.onRelease(s)
	}
	h.Device.ReleaseSurface(s)
}

func (h *hookDevice) Present(s webgpu.Surface) webgpu.SurfaceStatus {
	if h.onPresent != nil {
		h.onPresent(s)
	}
	return h.Device.Present(s)
}

func TestSurfaceSuboptimalPresentRevokedSkipsReconfigure(t *testing.T) {
	base := webgputest.New()
	base.Strict = true
	revoked := false
	dev := &hookDevice{
		Device: base,
		onPresent: func(webgpu.Surface) {
			// Revoke right as Present finishes so the post-Present Suboptimal
			// reconfigure check must see the revocation and skip ConfigureSurface.
			revoked = true
		},
	}
	c, err := NewContextWithQuota(dev, NewAbandonedQuota())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)

	s := recordingSurface(t, c, 32, 32)
	base.Acquisitions = []webgputest.Acquisition{{Status: webgpu.SurfaceStatusSuboptimal, WithTexture: true}}
	base.Calls = nil
	s.SetNextValidator(func() bool {
		return !revoked
	})

	if err := s.Render(surfaceFrame(), nil); err != nil {
		t.Fatalf("Suboptimal Render with post-Present revocation returned %v, want nil", err)
	}
	got := lifecycle(base.Calls)
	want := []string{"CurrentTexture", "Submit", "ReleaseCommandBuffer", "Present", "ReleaseTextureView", "ReleaseTexture"}
	if !slices.Equal(got, want) {
		t.Fatalf("calls after post-Present revocation = %v, want %v (must not call ConfigureSurface)", got, want)
	}
	if s.recovery.suboptimalSeen {
		t.Fatal("expected suboptimalSeen reset when reconfigure skipped due to revocation")
	}
	if len(base.Violations) != 0 {
		t.Fatalf("strict violations: %v", base.Violations)
	}
}

func TestSurfaceCurrentTextureRechecksDeviceLossBeforeAcquire(t *testing.T) {
	t.Run("before_first_acquire_after_validator", func(t *testing.T) {
		c, d := recordingContext(t)
		s := recordingSurface(t, c, 32, 32)
		d.Calls = nil
		s.SetNextValidator(func() bool {
			// Simulate spontaneous device loss occurring after prepare() and
			// right before CurrentTexture().
			d.LoseDevice()
			return true
		})

		err := s.Render(surfaceFrame(), nil)
		if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageDeviceLost {
			t.Fatalf("err stage = (%v, %v), want StageDeviceLost (err=%v)", st, ok, err)
		}
		if got := lifecycle(d.Calls); slices.Contains(got, "CurrentTexture") {
			t.Fatalf("CurrentTexture was called despite pre-acquire device loss: %v", got)
		}
		if len(d.Violations) != 0 {
			t.Fatalf("strict violations: %v", d.Violations)
		}
	})

	t.Run("before_retry_acquire_after_outdated_configure", func(t *testing.T) {
		c, d := recordingContext(t)
		s := recordingSurface(t, c, 32, 32)
		d.Acquisitions = []webgputest.Acquisition{{Status: webgpu.SurfaceStatusOutdated}}
		d.Calls = nil
		checks := 0
		s.SetNextValidator(func() bool {
			checks++
			// Check 1: before first acquire -> healthy;
			// Check 2: before actionReconfigure Configure -> healthy;
			// Check 3: right before retry CurrentTexture -> device lost!
			if checks == 3 {
				d.LoseDevice()
			}
			return true
		})

		err := s.Render(surfaceFrame(), nil)
		if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageDeviceLost {
			t.Fatalf("retry err stage = (%v, %v), want StageDeviceLost (err=%v)", st, ok, err)
		}
		acquires := 0
		for _, call := range d.Calls {
			if call.Method == "CurrentTexture" {
				acquires++
			}
		}
		if acquires != 1 {
			t.Fatalf("CurrentTexture calls = %d, want 1 (retry acquire must be blocked)", acquires)
		}
		if len(d.Violations) != 0 {
			t.Fatalf("strict violations: %v", d.Violations)
		}
	})

	t.Run("device_lost_without_fault_blocked_before_acquire", func(t *testing.T) {
		base := webgputest.New()
		base.Strict = true
		dev := &hookDevice{Device: base}
		c, err := NewContextWithQuota(dev, NewAbandonedQuota())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(c.Close)
		s := recordingSurface(t, c, 32, 32)
		base.Calls = nil
		s.SetNextValidator(func() bool {
			dev.lostOnly = true
			return true
		})

		err = s.Render(surfaceFrame(), nil)
		if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageDeviceLost {
			t.Fatalf("lostOnly err stage = (%v, %v), want StageDeviceLost (err=%v)", st, ok, err)
		}
		if got := lifecycle(base.Calls); slices.Contains(got, "CurrentTexture") {
			t.Fatalf("CurrentTexture called despite DeviceLost() == true: %v", got)
		}
		dev.lostOnly = false
	})
}

func TestSurfaceConfigurePostPipelineValidator(t *testing.T) {
	t.Run("positive_initial_configure", func(t *testing.T) {
		c, d := recordingContext(t)
		s, err := c.NewSurface(platform.SurfaceTarget{})
		if err != nil {
			t.Fatal(err)
		}
		d.Calls = nil
		valid := true
		s.SetNextValidator(func() bool { return valid })
		if err := s.Configure(64, 48); err != nil {
			t.Fatalf("positive Configure = %v", err)
		}
		var cfgCalls int
		for _, call := range d.Calls {
			if call.Method == "ConfigureSurface" {
				cfgCalls++
			}
		}
		if cfgCalls != 1 || !s.configured || s.width != 64 || s.height != 48 {
			t.Fatalf("cfgCalls=%d configured=%v size=%dx%d, want 1/true/64x48", cfgCalls, s.configured, s.width, s.height)
		}
	})

	t.Run("revoked_after_pipelines_skips_configure", func(t *testing.T) {
		base := webgputest.New()
		base.Strict = true
		valid := true
		dev := &hookDevice{
			Device: base,
			onCreateShader: func(webgpu.ShaderModuleDescriptor) {
				// Simulate slot revocation happening after pipelines() starts
				// and before ConfigureSurface is entered.
				valid = false
			},
		}
		c, err := NewContextWithQuota(dev, NewAbandonedQuota())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(c.Close)
		s, err := c.NewSurface(platform.SurfaceTarget{})
		if err != nil {
			t.Fatal(err)
		}
		s.width, s.height = 32, 32
		base.Calls = nil
		s.SetNextValidator(func() bool { return valid })
		err = s.Configure(64, 48)
		if !errors.Is(err, ErrRevoked) {
			t.Fatalf("post-pipeline revoked Configure = %v, want ErrRevoked", err)
		}
		if got := lifecycle(base.Calls); slices.Contains(got, "ConfigureSurface") {
			t.Fatalf("ConfigureSurface called despite post-pipeline revocation: %v", got)
		}
		if s.configured || s.width != 32 || s.height != 32 {
			t.Fatalf("surface mutated on revoked Configure: configured=%v size=%dx%d", s.configured, s.width, s.height)
		}
	})

	t.Run("zero_size_revoked_skips_unconfigure", func(t *testing.T) {
		c, d := recordingContext(t)
		s := recordingSurface(t, c, 32, 32)
		d.Calls = nil
		s.SetNextValidator(func() bool { return false })
		if err := s.Configure(0, 0); !errors.Is(err, ErrRevoked) {
			t.Fatalf("revoked Configure(0,0) = %v, want ErrRevoked", err)
		}
		if got := lifecycle(d.Calls); len(got) != 0 {
			t.Fatalf("unexpected native calls on revoked Configure(0,0): %v", got)
		}
		if !s.configured || s.width != 32 || s.height != 32 {
			t.Fatalf("surface state mutated: configured=%v size=%dx%d", s.configured, s.width, s.height)
		}
	})

	t.Run("device_lost_after_pipelines_precedes_configure", func(t *testing.T) {
		base := webgputest.New()
		base.Strict = true
		dev := &hookDevice{
			Device: base,
			onCreateShader: func(webgpu.ShaderModuleDescriptor) {
				base.LoseDevice()
			},
		}
		c, err := NewContextWithQuota(dev, NewAbandonedQuota())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(c.Close)
		s, err := c.NewSurface(platform.SurfaceTarget{})
		if err != nil {
			t.Fatal(err)
		}
		base.Calls = nil
		s.SetNextValidator(func() bool { return true })
		err = s.Configure(40, 40)
		if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageDeviceLost {
			t.Fatalf("err stage = (%v, %v), want StageDeviceLost (err=%v)", st, ok, err)
		}
		if got := lifecycle(base.Calls); slices.Contains(got, "ConfigureSurface") {
			t.Fatalf("ConfigureSurface called after DeviceLost: %v", got)
		}
	})

	t.Run("recreate_checks_validator_before_configure", func(t *testing.T) {
		baseD := webgputest.New()
		baseD.Strict = true
		var valid atomic.Bool
		valid.Store(true)
		var createCalls atomic.Int32
		d := &hookCreateSurfaceDevice{
			Device: baseD,
			onCreate: func() {
				createCalls.Add(1)
				// Revoke while replacement handle CreateSurface is running.
				valid.Store(false)
			},
		}
		c, err := NewContextWithQuota(d, NewAbandonedQuota())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		s := recordingSurface(t, c, 32, 32)
		baseD.Acquisitions = []webgputest.Acquisition{{Status: webgpu.SurfaceStatusLost}}
		baseD.Calls = nil
		createCalls.Store(0)
		valid.Store(true)
		s.SetNextValidator(func() bool { return valid.Load() })
		if err := s.Render(surfaceFrame(), nil); !errors.Is(err, ErrRevoked) {
			t.Fatalf("recreate with post-create revocation = %v, want ErrRevoked", err)
		}
		if createCalls.Load() != 1 {
			t.Fatalf("CreateSurface calls during recreate = %d, want 1", createCalls.Load())
		}
		got := lifecycle(baseD.Calls)
		if !slices.Contains(got, "CreateSurface") {
			t.Fatalf("expected CreateSurface during recreate, got calls=%v", got)
		}
		if slices.Contains(got, "ConfigureSurface") {
			t.Fatalf("ConfigureSurface called during revoked recreate: %v", got)
		}
	})

	t.Run("recreate_abandoned_during_old_surface_release", func(t *testing.T) {
		c, d := recordingContext(t)
		s := recordingSurface(t, c, 32, 32)
		old := s.nativeHandle()
		d.Acquisitions = []webgputest.Acquisition{{Status: webgpu.SurfaceStatusLost}}
		d.Calls = nil
		c.setDeviceForTest(&hookDevice{Device: d, onRelease: func(h webgpu.Surface) {
			if h != old {
				return
			}
			// Hold the render thread in ReleaseSurface until the UI gives up
			// waiting for it and abandons the target.
			done := make(chan struct{})
			go func() {
				s.Abandon()
				close(done)
			}()
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Error("Abandon blocked behind ReleaseSurface")
			}
		}})
		err := s.Render(surfaceFrame(), nil)
		if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageSurface {
			t.Fatalf("Render = %v, want surface failure", err)
		}
		if got := lifecycle(d.Calls); !slices.Contains(got, "ReleaseSurface") || slices.Contains(got, "CreateSurface") {
			t.Fatalf("expected release without replacement, got %v", got)
		}
		if !s.Abandoned() || c.AbandonedSurfaces() != 0 {
			t.Fatalf("abandoned=%v count=%d, want abandoned without a leaked handle", s.Abandoned(), c.AbandonedSurfaces())
		}
	})

	t.Run("concurrent_recreate_and_abandon_race", func(t *testing.T) {
		// Compete Surface.recreate() against UI Abandon() across many iterations
		// and verify conservation (released + abandoned == created), zero double
		// releases, and race-free Abandon() against Context.Close().
		const iters = 32
		for i := range iters {
			iterQ := NewAbandonedQuota()
			iterD := webgputest.New()
			iterC, err := NewContextWithQuota(iterD, iterQ)
			if err != nil {
				t.Fatal(err)
			}
			s := recordingSurface(t, iterC, 16, 16)
			iterD.Calls = nil
			start := make(chan struct{})
			var wg sync.WaitGroup
			wg.Add(2)
			go func() {
				defer wg.Done()
				<-start
				_ = s.recreate(nil)
			}()
			go func() {
				defer wg.Done()
				<-start
				s.Abandon()
				s.Abandon()
			}()
			close(start)
			wg.Wait()

			creates := 0
			releasedByHandle := map[uint64]int{}
			for _, call := range iterD.Calls {
				switch call.Method {
				case "CreateSurface":
					creates++
				case "ReleaseSurface":
					releasedByHandle[call.Handle]++
					if releasedByHandle[call.Handle] > 1 {
						t.Fatalf("iter %d: double ReleaseSurface on handle %d: %+v", i, call.Handle, iterD.Calls)
					}
				}
			}
			createdHandles := 1 + creates
			delta := iterQ.Count() + len(releasedByHandle)
			if delta != createdHandles || iterQ.Count() > 1 {
				t.Fatalf("iter %d: abandoned(%d)+released(%d)=%d != created(%d) (calls=%+v)",
					i, iterQ.Count(), len(releasedByHandle), delta, createdHandles, iterD.Calls)
			}

			// Verify fixed Surface.abandonedQuota remains race-free when Abandon()
			// overlaps Context.Close() resetting *Context.
			afterCount := iterQ.Count()
			closeStart := make(chan struct{})
			wg.Add(2)
			go func() { defer wg.Done(); <-closeStart; iterC.Close() }()
			go func() { defer wg.Done(); <-closeStart; s.Abandon() }()
			close(closeStart)
			wg.Wait()
			if iterQ.Count() != afterCount {
				t.Fatalf("iter %d: Abandon after Close changed count %d -> %d", i, afterCount, iterQ.Count())
			}
		}
	})

	t.Run("recreate_abandoned_exhausts_17_before_blocking_device_lost_probe", func(t *testing.T) {
		q := NewAbandonedQuota()
		q.Add(MaxProcessAbandonedSurfaces)
		baseD := webgputest.New()
		baseD.Strict = true
		enterCreate := make(chan struct{})
		unblockCreate := make(chan struct{})
		unblockProbe := make(chan struct{})
		unblockSubmit := make(chan struct{})
		var createOnce, unblockOnce, probeOnce, submitOnce sync.Once
		unlockCreate := func() { unblockOnce.Do(func() { close(unblockCreate) }) }
		unlockProbe := func() { probeOnce.Do(func() { close(unblockProbe) }) }
		unlockSubmit := func() { submitOnce.Do(func() { close(unblockSubmit) }) }
		var blockNextCreate atomic.Bool
		d := &hookCreateSurfaceDevice{
			Device:        baseD,
			unblockProbe:  unblockProbe,
			unblockSubmit: unblockSubmit,
			onCreate: func() {
				if blockNextCreate.Load() {
					createOnce.Do(func() { close(enterCreate) })
					<-unblockCreate
				}
			},
		}
		c, err := NewContextWithQuota(d, q)
		if err != nil {
			t.Fatal(err)
		}
		var renderWG sync.WaitGroup
		defer func() {
			unlockCreate()
			unlockProbe()
			unlockSubmit()
			renderWG.Wait()
			c.Close()
		}()

		s := recordingSurface(t, c, 32, 32)
		baseD.Acquisitions = []webgputest.Acquisition{{Status: webgpu.SurfaceStatusLost}}
		blockNextCreate.Store(true)

		renderDone := make(chan error, 1)
		renderWG.Add(1)
		go func() {
			defer renderWG.Done()
			renderDone <- s.Render(surfaceFrame(), nil)
		}()

		select {
		case <-enterCreate:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for recreate CreateSurface")
		}

		// Arm blocking DeviceLost() probe and blocking flush Submit(0) only after
		// recreate enters CreateSurface, then abandon and unblock CreateSurface.
		d.blockProbe.Store(true)
		d.blockFlushSubmit.Store(true)
		s.Abandon()
		if q.Count() != MaxProcessAbandonedSurfaces {
			t.Fatalf("quota count before replacement handle returns = %d, want %d", q.Count(), MaxProcessAbandonedSurfaces)
		}
		unlockCreate()

		var renderErr error
		select {
		case renderErr = <-renderDone:
		case <-time.After(2 * time.Second):
			t.Fatal("recreate blocked inside DeviceLost() probe or flush Submit(0) instead of accounting to 17 and short-circuiting")
		}
		if st, ok := webgpu.StageOf(renderErr); !ok || st != webgpu.StageDeviceLost {
			t.Fatalf("Render stage = (%v, %v), want StageDeviceLost (err=%v)", st, ok, renderErr)
		}
		if q.Count() != MaxProcessAbandonedSurfaces+1 {
			t.Fatalf("quota count after recreate abandon = %d, want %d", q.Count(), MaxProcessAbandonedSurfaces+1)
		}
		if calls := d.blockedProbeCalls.Load(); calls != 0 {
			t.Fatalf("DeviceLost() probe called %d times after exhaustion, want 0", calls)
		}
		if submits := d.blockedFlushCalls.Load(); submits != 0 {
			t.Fatalf("flushWrites Submit(0) called %d times after exhaustion, want 0", submits)
		}
	})

	t.Run("presentFrameChecked_defer_upgrades_StageDevice_to_StageDeviceLost", func(t *testing.T) {
		q := NewAbandonedQuota()
		baseD := webgputest.New()
		baseD.Strict = true
		d := &deferredDeviceLostProbeDevice{Device: baseD}
		d.failEncoder.Store(true)
		c, err := NewContextWithQuota(d, q)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()

		s := recordingSurface(t, c, 32, 32)
		baseD.Acquisitions = []webgputest.Acquisition{{Status: webgpu.SurfaceStatusOptimal}}

		renderErr := s.Render(surfaceFrame(), nil)
		if st, ok := webgpu.StageOf(renderErr); !ok || st != webgpu.StageDeviceLost {
			t.Fatalf("Render stage = (%v, %v), want StageDeviceLost when defer DeviceLost observes loss (err=%v)", st, ok, renderErr)
		}
		if probes := d.probeCount.Load(); probes != 2 {
			t.Fatalf("DeviceLost() probes after encoder failure = %d, want 2 (initial StageDevice check + defer discard check)", probes)
		}
		if q.Count() != 1 {
			t.Fatalf("abandoned count = %d, want 1", q.Count())
		}
		if len(baseD.Violations) != 0 {
			t.Fatalf("Strict violations = %v", baseD.Violations)
		}
	})

	t.Run("presentFrameChecked_revoked_with_device_lost_returns_StageDeviceLost_not_ErrRevoked", func(t *testing.T) {
		q := NewAbandonedQuota()
		baseD := webgputest.New()
		baseD.Strict = true
		c, err := NewContextWithQuota(baseD, q)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()

		s := recordingSurface(t, c, 32, 32)
		baseD.Acquisitions = []webgputest.Acquisition{{Status: webgpu.SurfaceStatusOptimal}}
		calls := 0
		s.SetNextValidator(func() bool {
			calls++
			if calls == 2 {
				// Lose device right as presentation is revoked after texture acquisition.
				baseD.LoseDevice()
				return false
			}
			return true
		})

		renderErr := s.Render(surfaceFrame(), nil)
		if st, ok := webgpu.StageOf(renderErr); !ok || st != webgpu.StageDeviceLost {
			t.Fatalf("Render stage = (%v, %v), want StageDeviceLost (err=%v)", st, ok, renderErr)
		}
		if errors.Is(renderErr, ErrRevoked) || errors.Is(renderErr, ErrSkipped) {
			t.Fatalf("Render error still wraps ErrRevoked/ErrSkipped: %v", renderErr)
		}
		if calls != 2 {
			t.Fatalf("validator checks = %d, want 2 (pre-acquire + inside presentFrameChecked)", calls)
		}
		if q.Count() != 1 {
			t.Fatalf("abandoned count = %d, want 1", q.Count())
		}
		if len(baseD.Violations) != 0 {
			t.Fatalf("Strict violations = %v", baseD.Violations)
		}
	})

	t.Run("zero_handle_abandon_counts_zero_and_concurrent_abandon_close_race", func(t *testing.T) {
		q := NewAbandonedQuota()
		d := webgputest.New()
		c, err := NewContextWithQuota(d, q)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()

		zero := &Surface{c: c}
		zero.Abandon()
		if !zero.Abandoned() || q.Count() != 0 {
			t.Fatalf("zero-handle abandon = (abandoned=%v, count=%d), want (true, 0)", zero.Abandoned(), q.Count())
		}

		// Atomic competition between Abandon() and Close() never double-counts or double-releases.
		const iters = 32
		totalAccountedOrReleased := 0
		for range iters {
			iterQ := NewAbandonedQuota()
			iterD := webgputest.New()
			iterC, err := NewContextWithQuota(iterD, iterQ)
			if err != nil {
				t.Fatal(err)
			}
			s := recordingSurface(t, iterC, 16, 16)
			iterD.Calls = nil
			start := make(chan struct{})
			var wg sync.WaitGroup
			wg.Add(2)
			go func() { defer wg.Done(); <-start; s.Abandon() }()
			go func() { defer wg.Done(); <-start; s.Close() }()
			close(start)
			wg.Wait()
			releases := 0
			for _, call := range iterD.Calls {
				if call.Method == "ReleaseSurface" {
					releases++
				}
			}
			delta := iterQ.Count() + releases
			iterC.Close()
			if delta != 1 {
				t.Fatalf("Abandon/Close race accounted+released delta = %d, want 1", delta)
			}
			totalAccountedOrReleased += delta
		}
		if totalAccountedOrReleased != iters {
			t.Fatalf("total accounted+released = %d, want %d", totalAccountedOrReleased, iters)
		}
	})
}

type hookCreateSurfaceDevice struct {
	*webgputest.Device
	onCreate          func()
	blockProbe        atomic.Bool
	unblockProbe      chan struct{}
	blockedProbeCalls atomic.Int32
	blockFlushSubmit  atomic.Bool
	unblockSubmit     chan struct{}
	blockedFlushCalls atomic.Int32
}

func (d *hookCreateSurfaceDevice) CreateSurface(target platform.SurfaceTarget) (webgpu.Surface, error) {
	if d.onCreate != nil {
		d.onCreate()
	}
	return d.Device.CreateSurface(target)
}

func (d *hookCreateSurfaceDevice) DeviceLost() bool {
	if d.blockProbe.Load() {
		d.blockedProbeCalls.Add(1)
		<-d.unblockProbe
	}
	return d.Device.DeviceLost()
}

func (d *hookCreateSurfaceDevice) Submit(command webgpu.CommandBuffer) {
	if command == 0 && d.blockFlushSubmit.Load() {
		d.blockedFlushCalls.Add(1)
		<-d.unblockSubmit
	}
	d.Device.Submit(command)
}

type deferredDeviceLostProbeDevice struct {
	*webgputest.Device
	failEncoder atomic.Bool
	armProbe    atomic.Bool
	probeCount  atomic.Int32
}

func (d *deferredDeviceLostProbeDevice) CreateCommandEncoder() webgpu.CommandEncoder {
	if d.failEncoder.Swap(false) {
		d.Device.InjectFault(errors.New("encoder failure before device loss surfaces"))
		d.armProbe.Store(true)
		return 0
	}
	return d.Device.CreateCommandEncoder()
}

func (d *deferredDeviceLostProbeDevice) DeviceLost() bool {
	if d.armProbe.Load() && d.probeCount.Add(1) == 2 {
		d.Device.LoseDevice()
		return true
	}
	return d.Device.DeviceLost()
}

type replacementCapsDevice struct {
	*webgputest.Device
	caps webgpu.SurfaceCapabilities
}

func (d *replacementCapsDevice) SurfaceCapabilities(h webgpu.Surface) webgpu.SurfaceCapabilities {
	d.Device.SurfaceCapabilities(h)
	return d.caps
}

func TestSurfaceRecreateCapabilities(t *testing.T) {
	bgra := []webgpu.TextureFormat{webgpu.TextureFormatBGRA8Unorm}
	rgba := []webgpu.TextureFormat{webgpu.TextureFormatRGBA8Unorm}
	opaque := []webgpu.AlphaMode{webgpu.AlphaModeOpaque}
	for _, tc := range []struct {
		name       string
		initial    []webgpu.AlphaMode
		formats    []webgpu.TextureFormat
		modes      []webgpu.AlphaMode
		compatible bool
	}{
		{"format_changed", opaque, rgba, opaque, false},
		{"opaque_removed", opaque, bgra, nil, false},
		{"auto_alias", nil, bgra, opaque, true},
		{"auto_filtered_modes", nil, bgra, nil, true},
		{"query_failed", opaque, nil, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, d := recordingContext(t)
			dev := &replacementCapsDevice{d, webgpu.SurfaceCapabilities{Formats: bgra, AlphaModes: tc.initial}}
			c.setDeviceForTest(dev)
			s := recordingSurface(t, c, 32, 32)
			old := s.nativeHandle()
			dev.caps = webgpu.SurfaceCapabilities{Formats: tc.formats, AlphaModes: tc.modes}
			d.Acquisitions = []webgputest.Acquisition{{Status: webgpu.SurfaceStatusLost}}
			d.Calls = nil
			err := s.Render(surfaceFrame(), nil)
			if tc.compatible {
				if err != nil {
					t.Fatal(err)
				}
			} else {
				if stage, ok := webgpu.StageOf(err); !ok || stage != webgpu.StageSurface {
					t.Fatalf("want surface error, got %v", err)
				}
				if err := s.Configure(64, 64); err == nil {
					t.Fatal("resize reused an incompatible surface")
				}
			}
			var queried uint64
			configures, acquisitions := 0, 0
			for _, call := range d.Calls {
				switch call.Method {
				case "SurfaceCapabilities":
					queried = call.Handle
				case "ConfigureSurface":
					configures++
					cfg := call.Descriptor.(webgpu.SurfaceConfiguration)
					if call.Handle != queried || cfg.AlphaMode != webgpu.AlphaModeAuto || cfg.Format != bgra[0] {
						t.Fatalf("unexpected configuration: %+v", call)
					}
				case "CurrentTexture":
					acquisitions++
				}
			}
			want := 0
			if tc.compatible {
				want = 1
			}
			if queried == 0 || queried == uint64(old) || configures != want || acquisitions != 1+want {
				t.Fatalf("query=%d old=%d configures=%d acquisitions=%d", queried, old, configures, acquisitions)
			}
		})
	}
}
