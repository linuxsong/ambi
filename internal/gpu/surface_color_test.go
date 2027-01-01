package gpu

import (
	"errors"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/gpu/webgputest"
	"github.com/linuxsong/ambi/internal/platform"
)

// nonColorConfigDevice wraps *webgputest.Device without embedding it so
// ConfigureSurfaceColor is NOT promoted and SurfaceColorConfigurator is truly hidden.
type nonColorConfigDevice struct {
	webgpu.RenderDevice
	sd   webgpu.SurfaceDevice
	caps webgpu.SurfaceCapabilities
}

func (d *nonColorConfigDevice) CreateSurface(t platform.SurfaceTarget) (webgpu.Surface, error) {
	return d.sd.CreateSurface(t)
}
func (d *nonColorConfigDevice) SurfaceCapabilities(h webgpu.Surface) webgpu.SurfaceCapabilities {
	d.sd.SurfaceCapabilities(h)
	return d.caps
}
func (d *nonColorConfigDevice) ConfigureSurface(h webgpu.Surface, cfg webgpu.SurfaceConfiguration) {
	d.sd.ConfigureSurface(h, cfg)
}
func (d *nonColorConfigDevice) UnconfigureSurface(h webgpu.Surface) { d.sd.UnconfigureSurface(h) }
func (d *nonColorConfigDevice) CurrentTexture(h webgpu.Surface) (webgpu.Texture, webgpu.SurfaceStatus) {
	return d.sd.CurrentTexture(h)
}
func (d *nonColorConfigDevice) Present(h webgpu.Surface) webgpu.SurfaceStatus {
	return d.sd.Present(h)
}
func (d *nonColorConfigDevice) ReleaseSurface(h webgpu.Surface) { d.sd.ReleaseSurface(h) }

var _ webgpu.Device = (*nonColorConfigDevice)(nil)

func configureCallCount(calls []webgputest.Call) int {
	n := 0
	for _, call := range calls {
		if call.Method == "ConfigureSurface" || call.Method == "ConfigureSurfaceColor" {
			n++
		}
	}
	return n
}

func TestSurfaceConfigureColorDefense1PrecheckAndDeferredApply(t *testing.T) {
	c, d := recordingContext(t)
	d.Strict = true
	d.SurfaceFormats = []webgpu.TextureFormat{
		webgpu.TextureFormatUndefined,
		webgpu.TextureFormatBGRA8Unorm,
		webgpu.TextureFormatRGBA16Float,
	}
	d.SurfaceColorSpaces = []webgpu.SurfaceColorSpace{
		webgpu.SurfaceColorSpaceSRGB,
		webgpu.SurfaceColorSpaceDisplayP3,
		webgpu.SurfaceColorSpaceExtendedLinearSRGB,
	}
	s, err := c.NewSurface(platform.SurfaceTarget{})
	if err != nil {
		t.Fatal(err)
	}
	if s.ColorSpace() != webgpu.SurfaceColorSpaceSRGB {
		t.Fatalf("initial ColorSpace = %v, want srgb", s.ColorSpace())
	}

	// Idempotent no-op before configure only checks device health and skips surface ops.
	d.Calls = nil
	if err := s.ConfigureColor(webgpu.TextureFormatBGRA8Unorm, webgpu.SurfaceColorSpaceSRGB); err != nil {
		t.Fatalf("idempotent ConfigureColor failed: %v", err)
	}
	for _, call := range d.Calls {
		if call.Method != "Fault" && call.Method != "DeviceLost" {
			t.Fatalf("idempotent ConfigureColor issued unexpected call: %+v", call)
		}
	}

	// Defense 1 rejects 8-bit format paired with ExtendedLinearSRGB, unsupported
	// format, and unsupported colorSpace with zero ConfigureSurface calls and zero fault.
	for _, tc := range []struct {
		name string
		fmt  webgpu.TextureFormat
		cs   webgpu.SurfaceColorSpace
		caps []webgpu.SurfaceColorSpace
	}{
		{"8bit_with_linear_hdr", webgpu.TextureFormatBGRA8Unorm, webgpu.SurfaceColorSpaceExtendedLinearSRGB, []webgpu.SurfaceColorSpace{webgpu.SurfaceColorSpaceSRGB, webgpu.SurfaceColorSpaceExtendedLinearSRGB}},
		{"rgba16_with_srgb", webgpu.TextureFormatRGBA16Float, webgpu.SurfaceColorSpaceSRGB, []webgpu.SurfaceColorSpace{webgpu.SurfaceColorSpaceSRGB, webgpu.SurfaceColorSpaceExtendedLinearSRGB}},
		{"rgba16_with_display_p3", webgpu.TextureFormatRGBA16Float, webgpu.SurfaceColorSpaceDisplayP3, []webgpu.SurfaceColorSpace{webgpu.SurfaceColorSpaceSRGB, webgpu.SurfaceColorSpaceDisplayP3, webgpu.SurfaceColorSpaceExtendedLinearSRGB}},
		{"undefined_format", webgpu.TextureFormatUndefined, webgpu.SurfaceColorSpaceSRGB, []webgpu.SurfaceColorSpace{webgpu.SurfaceColorSpaceSRGB}},
		{"unsupported_format", webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB, []webgpu.SurfaceColorSpace{webgpu.SurfaceColorSpaceSRGB, webgpu.SurfaceColorSpaceDisplayP3}},
		{"unsupported_colorspace", webgpu.TextureFormatBGRA8Unorm, webgpu.SurfaceColorSpaceDisplayP3, []webgpu.SurfaceColorSpace{webgpu.SurfaceColorSpaceSRGB}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d.SurfaceColorSpaces = tc.caps
			d.Calls = nil
			err := s.ConfigureColor(tc.fmt, tc.cs)
			if !errors.Is(err, ErrUnsupportedSurfaceColor) {
				t.Fatalf("got err=%v, want ErrUnsupportedSurfaceColor", err)
			}
			if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageSurface {
				t.Fatalf("stage=(%v,%v), want StageSurface", st, ok)
			}
			if got := configureCallCount(d.Calls); got != 0 {
				t.Fatalf("Defense 1 invoked ConfigureSurface %d times", got)
			}
			if d.Fault() != nil || c.DeviceError() != nil {
				t.Fatalf("Defense 1 poisoned device: %v", d.Fault())
			}
			if s.recovery != (surfaceRecovery{}) {
				t.Fatalf("Defense 1 mutated recovery: %+v", s.recovery)
			}
		})
	}

	// Genuine empty ColorSpaces slice (nil, not normalized by webgputest) must reject DisplayP3.
	t.Run("empty_caps_rejects_p3", func(t *testing.T) {
		ce, base := recordingContext(t)
		dev := &nonColorConfigDevice{
			RenderDevice: base,
			sd:           base,
			caps: webgpu.SurfaceCapabilities{
				Formats:    []webgpu.TextureFormat{webgpu.TextureFormatBGRA8Unorm},
				AlphaModes: []webgpu.AlphaMode{webgpu.AlphaModeOpaque},
			},
		}
		ce.setDeviceForTest(dev)
		se, err := ce.NewSurface(platform.SurfaceTarget{})
		if err != nil {
			t.Fatal(err)
		}
		base.Calls = nil
		err = se.ConfigureColor(webgpu.TextureFormatBGRA8Unorm, webgpu.SurfaceColorSpaceDisplayP3)
		if !errors.Is(err, ErrUnsupportedSurfaceColor) {
			t.Fatalf("got err=%v, want ErrUnsupportedSurfaceColor", err)
		}
		if got := configureCallCount(base.Calls); got != 0 {
			t.Fatalf("empty caps Defense 1 invoked ConfigureSurface %d times", got)
		}
		if base.Fault() != nil || se.recovery != (surfaceRecovery{}) {
			t.Fatalf("empty caps mutated fault=%v or recovery=%+v", base.Fault(), se.recovery)
		}
	})

	// Unconfigured surface records target colorSpace and defers ConfigureSurface
	// until Configure(width, height). If initial deferred P3 configure is rejected,
	// Configure must propagate error and leave surface unconfigured with 0x0 size.
	d.SurfaceColorSpaces = []webgpu.SurfaceColorSpace{webgpu.SurfaceColorSpaceSRGB, webgpu.SurfaceColorSpaceDisplayP3}
	d.Calls = nil
	if err := s.ConfigureColor(webgpu.TextureFormatBGRA8Unorm, webgpu.SurfaceColorSpaceDisplayP3); err != nil {
		t.Fatalf("deferred ConfigureColor failed: %v", err)
	}
	if s.ColorSpace() != webgpu.SurfaceColorSpaceDisplayP3 {
		t.Fatalf("pending ColorSpace = %v, want display-p3", s.ColorSpace())
	}
	if got := configureCallCount(d.Calls); got != 0 {
		t.Fatalf("deferred ConfigureColor configured backend early (%d calls)", got)
	}
	d.ConfigureSurfaceColorHook = func(_ webgpu.Surface, cfg webgpu.SurfaceConfiguration) error {
		if cfg.ColorSpace == webgpu.SurfaceColorSpaceDisplayP3 {
			return webgpu.ErrSurfaceConfigRejected
		}
		return nil
	}
	if err := s.Configure(64, 48); !errors.Is(err, webgpu.ErrSurfaceConfigRejected) {
		t.Fatalf("deferred initial P3 Configure err = %v, want ErrSurfaceConfigRejected", err)
	}
	if s.configured || s.width != 0 || s.height != 0 || d.Fault() != nil {
		t.Fatalf("rejected initial Configure mutated state: cfg=%v size=%dx%d fault=%v", s.configured, s.width, s.height, d.Fault())
	}
	d.ConfigureSurfaceColorHook = nil
	if err := s.Configure(64, 48); err != nil {
		t.Fatalf("Configure after deferred ConfigureColor failed: %v", err)
	}
	var sawP3 bool
	for _, call := range d.Calls {
		if call.Method == "ConfigureSurface" {
			cfg := call.Descriptor.(webgpu.SurfaceConfiguration)
			if cfg.ColorSpace == webgpu.SurfaceColorSpaceDisplayP3 && cfg.Width == 64 && cfg.Height == 48 {
				sawP3 = true
			}
		}
	}
	if !sawP3 {
		t.Fatalf("Configure did not send deferred DisplayP3 colorSpace: %+v", d.Calls)
	}
}

func TestIsValidSurfaceColorPair(t *testing.T) {
	for _, tc := range []struct {
		format webgpu.TextureFormat
		cs     webgpu.SurfaceColorSpace
		want   bool
	}{
		{webgpu.TextureFormatBGRA8Unorm, webgpu.SurfaceColorSpaceSRGB, true},
		{webgpu.TextureFormatBGRA8Unorm, webgpu.SurfaceColorSpaceDisplayP3, true},
		{webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB, true},
		{webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceDisplayP3, true},
		{webgpu.TextureFormatRGBA16Float, webgpu.SurfaceColorSpaceExtendedLinearSRGB, true},
		{webgpu.TextureFormatRGBA16Float, webgpu.SurfaceColorSpaceSRGB, false},
		{webgpu.TextureFormatRGBA16Float, webgpu.SurfaceColorSpaceDisplayP3, false},
		{webgpu.TextureFormatBGRA8Unorm, webgpu.SurfaceColorSpaceExtendedLinearSRGB, false},
		{webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceExtendedLinearSRGB, false},
		{webgpu.TextureFormatRGBA32Float, webgpu.SurfaceColorSpaceExtendedLinearSRGB, false},
	} {
		if got := isValidSurfaceColorPair(tc.format, tc.cs); got != tc.want {
			t.Errorf("isValidSurfaceColorPair(%v, %v) = %v, want %v", tc.format, tc.cs, got, tc.want)
		}
	}
}

func TestSurfaceConfigureColorDefense2AndDefense3(t *testing.T) {
	t.Run("defense2_rejected_keeps_healthy_device_and_prior_state", func(t *testing.T) {
		c, d := recordingContext(t)
		d.Strict = true
		d.SurfaceColorSpaces = []webgpu.SurfaceColorSpace{webgpu.SurfaceColorSpaceSRGB, webgpu.SurfaceColorSpaceDisplayP3}
		s := recordingSurface(t, c, 64, 48)
		s.recovery = surfaceRecovery{failures: 1, suboptimalSeen: true}
		d.ConfigureSurfaceColorHook = func(_ webgpu.Surface, cfg webgpu.SurfaceConfiguration) error {
			if cfg.ColorSpace == webgpu.SurfaceColorSpaceDisplayP3 {
				return webgpu.ErrSurfaceConfigRejected
			}
			return nil
		}

		err := s.ConfigureColor(webgpu.TextureFormatBGRA8Unorm, webgpu.SurfaceColorSpaceDisplayP3)
		if !errors.Is(err, webgpu.ErrSurfaceConfigRejected) {
			t.Fatalf("got err=%v, want ErrSurfaceConfigRejected", err)
		}
		if errors.Is(err, webgpu.ErrSurfaceConfigRecoveryFailed) {
			t.Fatalf("unexpected recovery-failed error: %v", err)
		}
		if d.Fault() != nil || c.DeviceError() != nil || d.DeviceLost() {
			t.Fatalf("Defense 2 poisoned shared device: fault=%v lost=%v", d.Fault(), d.DeviceLost())
		}
		if s.ColorSpace() != webgpu.SurfaceColorSpaceSRGB || s.Format() != webgpu.TextureFormatBGRA8Unorm || !s.configured {
			t.Fatalf("unexpected state after Defense 2 rejection: fmt=%v cs=%v cfg=%v", s.Format(), s.ColorSpace(), s.configured)
		}
		if s.recovery != (surfaceRecovery{failures: 1, suboptimalSeen: true}) {
			t.Fatalf("Defense 2 mutated surfaceRecovery: %+v", s.recovery)
		}
		if err := s.Render(surfaceFrame(), nil); err != nil {
			t.Fatalf("Render after Defense 2 rejection failed: %v", err)
		}
	})

	t.Run("defense3_recovery_failed_sets_reconfigure_pending_and_keeps_configured", func(t *testing.T) {
		c, d := recordingContext(t)
		d.Strict = true
		d.SurfaceColorSpaces = []webgpu.SurfaceColorSpace{webgpu.SurfaceColorSpaceSRGB, webgpu.SurfaceColorSpaceDisplayP3}
		s := recordingSurface(t, c, 64, 48)
		s.recovery = surfaceRecovery{failures: 2, suboptimalSeen: true}
		var sawP3 bool
		d.ConfigureSurfaceColorHook = func(_ webgpu.Surface, cfg webgpu.SurfaceConfiguration) error {
			if cfg.ColorSpace == webgpu.SurfaceColorSpaceDisplayP3 {
				sawP3 = true
				return webgpu.ErrSurfaceConfigRecoveryFailed
			}
			return nil
		}

		err := s.ConfigureColor(webgpu.TextureFormatBGRA8Unorm, webgpu.SurfaceColorSpaceDisplayP3)
		if !sawP3 || !errors.Is(err, webgpu.ErrSurfaceConfigRecoveryFailed) {
			t.Fatalf("sawP3=%v err=%v, want ErrSurfaceConfigRecoveryFailed", sawP3, err)
		}
		if d.Fault() != nil || d.DeviceLost() || s.Abandoned() {
			t.Fatalf("Defense 3 poisoned device or abandoned surface: fault=%v lost=%v ab=%v", d.Fault(), d.DeviceLost(), s.Abandoned())
		}
		// Critical invariant: configured must stay true alongside reconfigurePending=true.
		if !s.configured || !s.recovery.reconfigurePending {
			t.Fatalf("expected configured=true && reconfigurePending=true, got cfg=%v recovery=%+v", s.configured, s.recovery)
		}
		if s.recovery.failures != 2 || !s.recovery.suboptimalSeen {
			t.Fatalf("Defense 3 altered failures/suboptimalSeen: %+v", s.recovery)
		}
		if s.ColorSpace() != webgpu.SurfaceColorSpaceSRGB || s.Format() != webgpu.TextureFormatBGRA8Unorm {
			t.Fatalf("unexpected rollback state: fmt=%v cs=%v", s.Format(), s.ColorSpace())
		}

		// Next Render attempts deferred reconfigure; if recovery fails again,
		// surface must stay configured=true with reconfigurePending=true until a
		// subsequent frame succeeds.
		d.ConfigureSurfaceColorHook = func(_ webgpu.Surface, _ webgpu.SurfaceConfiguration) error {
			return webgpu.ErrSurfaceConfigRecoveryFailed
		}
		if err := s.Render(surfaceFrame(), nil); !errors.Is(err, webgpu.ErrSurfaceConfigRecoveryFailed) {
			t.Fatalf("Render during repeated recovery failure = %v, want ErrSurfaceConfigRecoveryFailed", err)
		}
		if !s.configured || !s.recovery.reconfigurePending {
			t.Fatalf("repeated recovery failure lost retry state: cfg=%v recovery=%+v", s.configured, s.recovery)
		}

		// Clearing hook lets the following Render complete deferred reconfigure with safe sRGB.
		d.ConfigureSurfaceColorHook = nil
		d.Calls = nil
		if err := s.Render(surfaceFrame(), nil); err != nil {
			t.Fatalf("Render after Defense 3 failed: %v", err)
		}
		if s.recovery.reconfigurePending {
			t.Fatal("reconfigurePending was not cleared after deferred reconfigure")
		}
		var reconfiguredSRGB bool
		for _, call := range d.Calls {
			if call.Method == "ConfigureSurface" {
				cfg := call.Descriptor.(webgpu.SurfaceConfiguration)
				if cfg.Format == webgpu.TextureFormatBGRA8Unorm && cfg.ColorSpace == webgpu.SurfaceColorSpaceSRGB && cfg.Width == 64 && cfg.Height == 48 {
					reconfiguredSRGB = true
				}
			}
		}
		if !reconfiguredSRGB {
			t.Fatalf("next Render did not reconfigure safe sRGB state: %+v", d.Calls)
		}

		// Configured resize rejection must propagate error without mutating width/height.
		d.ConfigureSurfaceColorHook = func(_ webgpu.Surface, _ webgpu.SurfaceConfiguration) error {
			return webgpu.ErrSurfaceConfigRejected
		}
		if err := s.Configure(128, 96); !errors.Is(err, webgpu.ErrSurfaceConfigRejected) {
			t.Fatalf("rejected resize err = %v, want ErrSurfaceConfigRejected", err)
		}
		if s.width != 64 || s.height != 48 || !s.configured || s.recovery.reconfigurePending {
			t.Fatalf("rejected resize mutated state: size=%dx%d cfg=%v recovery=%+v", s.width, s.height, s.configured, s.recovery)
		}

		// Configured resize recovery failure keeps configured=true, old size, and sets reconfigurePending.
		d.ConfigureSurfaceColorHook = func(_ webgpu.Surface, _ webgpu.SurfaceConfiguration) error {
			return webgpu.ErrSurfaceConfigRecoveryFailed
		}
		if err := s.Configure(128, 96); !errors.Is(err, webgpu.ErrSurfaceConfigRecoveryFailed) {
			t.Fatalf("recovery-failed resize err = %v, want ErrSurfaceConfigRecoveryFailed", err)
		}
		if s.width != 64 || s.height != 48 || !s.configured || !s.recovery.reconfigurePending {
			t.Fatalf("recovery-failed resize mutated state: size=%dx%d cfg=%v recovery=%+v", s.width, s.height, s.configured, s.recovery)
		}

		// Successful ConfigureColor clears reconfigurePending.
		d.ConfigureSurfaceColorHook = nil
		if err := s.ConfigureColor(webgpu.TextureFormatBGRA8Unorm, webgpu.SurfaceColorSpaceDisplayP3); err != nil {
			t.Fatalf("ConfigureColor after recovery-failed resize failed: %v", err)
		}
		if s.recovery.reconfigurePending {
			t.Fatal("successful ConfigureColor did not clear reconfigurePending")
		}
	})

	t.Run("fallback_and_success_and_device_errors", func(t *testing.T) {
		c, base := recordingContext(t)
		dev := &nonColorConfigDevice{
			RenderDevice: base,
			sd:           base,
			caps: webgpu.SurfaceCapabilities{
				Formats:     []webgpu.TextureFormat{webgpu.TextureFormatBGRA8Unorm, webgpu.TextureFormatRGBA8Unorm},
				AlphaModes:  []webgpu.AlphaMode{webgpu.AlphaModeOpaque},
				ColorSpaces: []webgpu.SurfaceColorSpace{webgpu.SurfaceColorSpaceSRGB, webgpu.SurfaceColorSpaceDisplayP3},
			},
		}
		if _, ok := any(dev).(webgpu.SurfaceColorConfigurator); ok {
			t.Fatal("nonColorConfigDevice must not satisfy SurfaceColorConfigurator")
		}
		c.setDeviceForTest(dev)
		s := recordingSurface(t, c, 32, 32)
		if err := s.ConfigureColor(webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceDisplayP3); err != nil {
			t.Fatalf("fallback ConfigureColor failed: %v", err)
		}
		if s.Format() != webgpu.TextureFormatRGBA8Unorm || s.ColorSpace() != webgpu.SurfaceColorSpaceDisplayP3 {
			t.Fatalf("unexpected state after success: fmt=%v cs=%v", s.Format(), s.ColorSpace())
		}
		// Empty ColorSpaces list still allows falling back to SRGB.
		dev.caps = webgpu.SurfaceCapabilities{
			Formats:    []webgpu.TextureFormat{webgpu.TextureFormatRGBA8Unorm},
			AlphaModes: []webgpu.AlphaMode{webgpu.AlphaModeOpaque},
		}
		if err := s.ConfigureColor(webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err != nil {
			t.Fatalf("ConfigureColor to SRGB with empty ColorSpaces failed: %v", err)
		}
		dev.caps = webgpu.SurfaceCapabilities{
			Formats:     []webgpu.TextureFormat{webgpu.TextureFormatRGBA8Unorm},
			AlphaModes:  []webgpu.AlphaMode{webgpu.AlphaModeOpaque},
			ColorSpaces: []webgpu.SurfaceColorSpace{webgpu.SurfaceColorSpaceSRGB, webgpu.SurfaceColorSpaceDisplayP3},
		}
		if err := s.ConfigureColor(webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceDisplayP3); err != nil {
			t.Fatalf("restore DisplayP3 failed: %v", err)
		}

		// Recreate rejects replacement surface that drops DisplayP3.
		dev.caps = webgpu.SurfaceCapabilities{
			Formats:     []webgpu.TextureFormat{webgpu.TextureFormatRGBA8Unorm},
			AlphaModes:  []webgpu.AlphaMode{webgpu.AlphaModeOpaque},
			ColorSpaces: []webgpu.SurfaceColorSpace{webgpu.SurfaceColorSpaceSRGB},
		}
		if err := s.recreate(nil); err == nil {
			t.Fatal("recreate succeeded after replacement surface dropped DisplayP3")
		}

		// Closed, faulted, and lost devices report standard device errors before pre-checks.
		c2, d2 := recordingContext(t)
		s2 := recordingSurface(t, c2, 16, 16)
		d2.SurfaceColorSpaces = []webgpu.SurfaceColorSpace{webgpu.SurfaceColorSpaceSRGB, webgpu.SurfaceColorSpaceDisplayP3}
		d2.ConfigureSurfaceColorHook = func(_ webgpu.Surface, _ webgpu.SurfaceConfiguration) error {
			d2.InjectFault(errors.New("fatal fault"))
			return webgpu.ErrSurfaceConfigRejected
		}
		if err := s2.ConfigureColor(webgpu.TextureFormatBGRA8Unorm, webgpu.SurfaceColorSpaceDisplayP3); err == nil || errors.Is(err, webgpu.ErrSurfaceConfigRejected) {
			t.Fatalf("faulted device should return device fault, got %v", err)
		}
		if err := s2.ConfigureColor(webgpu.TextureFormatBGRA8Unorm, webgpu.SurfaceColorSpaceDisplayP3); err == nil {
			t.Fatal("expected fault error on subsequent ConfigureColor")
		}

		c3, d3 := recordingContext(t)
		s3 := recordingSurface(t, c3, 16, 16)
		d3.SurfaceColorSpaces = []webgpu.SurfaceColorSpace{webgpu.SurfaceColorSpaceSRGB, webgpu.SurfaceColorSpaceDisplayP3}
		d3.LoseDevice()
		if err := s3.ConfigureColor(webgpu.TextureFormatBGRA8Unorm, webgpu.SurfaceColorSpaceDisplayP3); err == nil {
			t.Fatal("expected device-lost error")
		} else if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageDeviceLost {
			t.Fatalf("stage=(%v,%v), want StageDeviceLost", st, ok)
		}

		c4, d4 := recordingContext(t)
		s4 := recordingSurface(t, c4, 16, 16)
		d4.SurfaceColorSpaces = []webgpu.SurfaceColorSpace{webgpu.SurfaceColorSpaceSRGB, webgpu.SurfaceColorSpaceDisplayP3}
		d4.ConfigureSurfaceColorHook = func(_ webgpu.Surface, _ webgpu.SurfaceConfiguration) error {
			d4.LoseDevice()
			return webgpu.ErrSurfaceConfigRejected
		}
		if err := s4.ConfigureColor(webgpu.TextureFormatBGRA8Unorm, webgpu.SurfaceColorSpaceDisplayP3); err == nil {
			t.Fatal("expected device-lost error during configure")
		} else if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageDeviceLost {
			t.Fatalf("stage=(%v,%v), want StageDeviceLost", st, ok)
		}

		s4.Close()
		if err := s4.ConfigureColor(webgpu.TextureFormatBGRA8Unorm, webgpu.SurfaceColorSpaceSRGB); !errors.Is(err, ErrClosed) {
			t.Fatalf("closed surface returned %v, want ErrClosed", err)
		}
	})

	t.Run("caps_unavailable_and_exhausted_quota_and_colorspace_string", func(t *testing.T) {
		c, base := recordingContext(t)
		dev := &nonColorConfigDevice{
			RenderDevice: base,
			sd:           base,
			caps: webgpu.SurfaceCapabilities{
				Formats:     []webgpu.TextureFormat{webgpu.TextureFormatBGRA8Unorm},
				AlphaModes:  []webgpu.AlphaMode{webgpu.AlphaModeOpaque},
				ColorSpaces: []webgpu.SurfaceColorSpace{webgpu.SurfaceColorSpaceSRGB},
			},
		}
		c.setDeviceForTest(dev)
		s, err := c.NewSurface(platform.SurfaceTarget{})
		if err != nil {
			t.Fatal(err)
		}
		dev.caps = webgpu.SurfaceCapabilities{}
		if err := s.ConfigureColor(webgpu.TextureFormatBGRA8Unorm, webgpu.SurfaceColorSpaceDisplayP3); err == nil {
			t.Fatal("expected error when SurfaceCapabilities returns nil Formats")
		}
		c.abandoned.Add(MaxProcessAbandonedSurfaces + 1)
		if err := s.ConfigureColor(webgpu.TextureFormatBGRA8Unorm, webgpu.SurfaceColorSpaceDisplayP3); err == nil {
			t.Fatal("expected exhausted-quota error")
		} else if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageDeviceLost {
			t.Fatalf("stage=(%v,%v), want StageDeviceLost", st, ok)
		}
		if webgpu.SurfaceColorSpaceSRGB.String() != "srgb" ||
			webgpu.SurfaceColorSpaceDisplayP3.String() != "display-p3" ||
			webgpu.SurfaceColorSpaceExtendedLinearSRGB.String() != "extended-linear-srgb" ||
			webgpu.SurfaceColorSpace(99).String() != "unknown" {
			t.Fatal("unexpected SurfaceColorSpace.String() output")
		}
	})
}
