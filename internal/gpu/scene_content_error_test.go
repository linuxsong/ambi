package gpu

import (
	"errors"
	"image"
	"sync/atomic"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/gpu/webgputest"
	"github.com/linuxsong/ambi/internal/scene"
)

type midPrepareFaultDevice struct {
	*webgputest.Device
	faultCalls  atomic.Int32
	lostCalls   atomic.Int32
	lostOnCheck bool
	faultErr    error
}

func (d *midPrepareFaultDevice) Fault() error {
	if d.faultCalls.Add(1) > 1 && d.faultErr != nil {
		return d.faultErr
	}
	return d.Device.Fault()
}

func (d *midPrepareFaultDevice) DeviceLost() bool {
	if d.lostOnCheck && d.lostCalls.Add(1) > 1 {
		return true
	}
	return d.Device.DeviceLost()
}

func TestSceneContentErrorsStayOutOfSurfaceAndDeviceRecovery(t *testing.T) {
	assertHealthyContentErr := func(t *testing.T, err error, name string) {
		t.Helper()
		if err == nil {
			t.Fatalf("%s: Render succeeded, want ErrSceneContent", name)
		}
		if !errors.Is(err, ErrSceneContent) {
			t.Fatalf("%s: err = %v, want errors.Is(ErrSceneContent)", name, err)
		}
		if st, ok := webgpu.StageOf(err); ok {
			t.Fatalf("%s: healthy device wrapped scene content error as stage %v (%v)", name, st, err)
		}
	}

	t.Run("image_max_source_dim_passes_and_over_limit_fails_as_scene_content_without_poisoning_surface", func(t *testing.T) {
		c, d := recordingContext(t)
		s := recordingSurface(t, c, 64, 64)

		atMax := imageScene(scene.Image{
			Bounds:  scene.Rect{W: 32, H: 16},
			Src:     image.NewRGBA(image.Rect(0, 0, maxSourceImageDim, 1)),
			Key:     maxSourceImageDim,
			Opacity: 1,
		})
		if err := s.Render(atMax, nil); err != nil {
			t.Fatalf("%d image Render failed: %v", maxSourceImageDim, err)
		}

		wideOver := imageScene(scene.Image{
			Bounds:  scene.Rect{W: 32, H: 16},
			Src:     image.NewRGBA(image.Rect(0, 0, maxSourceImageDim+1, 1)),
			Key:     maxSourceImageDim + 1,
			Opacity: 1,
		})
		assertHealthyContentErr(t, s.Render(wideOver, nil), "surface_wide_over_max_source_dim")
		assertHealthyContentErr(t, func() error {
			_, err := c.RenderImage(wideOver, nil)
			return err
		}(), "offscreen_wide_over_max_source_dim")

		tallOver := imageScene(scene.Image{
			Bounds:  scene.Rect{W: 16, H: 32},
			Src:     image.NewRGBA(image.Rect(0, 0, 1, maxSourceImageDim+1)),
			Key:     maxSourceImageDim + 2,
			Opacity: 1,
		})
		assertHealthyContentErr(t, s.Render(tallOver, nil), "surface_tall_over_max_source_dim")

		if d.DeviceLost() || c.DeviceError() != nil {
			t.Fatalf("healthy content error corrupted device state: lost=%v fault=%v", d.DeviceLost(), c.DeviceError())
		}
		// Next valid frame recovers immediately on the same surface.
		if err := s.Render(surfaceFrame(), nil); err != nil {
			t.Fatalf("valid frame after scene content error failed: %v", err)
		}
	})

	t.Run("scene_validation_layers_glyph_atlas_and_empty_image", func(t *testing.T) {
		c, _ := recordingContext(t)
		s := recordingSurface(t, c, 64, 64)

		invalidScene := &scene.Scene{
			Width:     8,
			Height:    8,
			ClipMasks: []scene.ClipMask{{Parent: 0}},
			Clips:     []scene.Clip{{Rect: scene.Rect{W: 8, H: 8}, MaskIndex: 0}},
			Cmds:      []scene.Cmd{{Kind: scene.CmdClip, Start: 0, End: 1}},
		}
		assertHealthyContentErr(t, s.Render(invalidScene, nil), "validateScene")

		emptyImgScene := imageScene(scene.Image{
			Bounds:  scene.Rect{W: 16, H: 16},
			Src:     &image.RGBA{Rect: image.Rect(0, 0, 4, 4)},
			Key:     1,
			Opacity: 1,
		})
		assertHealthyContentErr(t, s.Render(emptyImgScene, nil), "empty_pixels_image")

		// Exceed maxLayerPages (>1024): 1025 layers of 4100x4100 each occupy their
		// own 8192x8192 page, exceeding maxLayerPages without creating GPU textures.
		sBig := recordingSurface(t, c, 4200, 4200)
		var layerSc scene.Scene
		layerSc.Reset(4200, 4200, black)
		for i := 0; i < maxLayerPages+1; i++ {
			layerSc.PushLayer(scene.Layer{Bounds: scene.Rect{X: 0, Y: 0, W: 4100, H: 4100}, Opacity: 0.5, Scale: 1})
			layerSc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 0, Y: 0, W: 4100, H: 4100}, Fill: white})
			layerSc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 1, Y: 1, W: 4000, H: 4000}, Fill: red})
			layerSc.PopLayer()
		}
		assertHealthyContentErr(t, sBig.Render(&layerSc, nil), "layer_pages_over_limit")

		// Single frame glyph budget larger than max atlas size.
		c.atlas.initial, c.atlas.max = 16, 16
		f := newFakeRaster()
		overAtlasScene := gridScene(f, 0, 10)
		assertHealthyContentErr(t, s.Render(overAtlasScene, f), "glyph_atlas_overflow")
	})

	t.Run("real_device_fault_and_loss_override_scene_content_classification", func(t *testing.T) {
		wideOver := imageScene(scene.Image{
			Bounds:  scene.Rect{W: 32, H: 16},
			Src:     image.NewRGBA(image.Rect(0, 0, maxSourceImageDim+1, 1)),
			Key:     9001,
			Opacity: 1,
		})

		t.Run("device_lost", func(t *testing.T) {
			c, d := recordingContext(t)
			s := recordingSurface(t, c, 64, 64)
			d.LoseDevice()
			err := s.Render(wideOver, nil)
			if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageDeviceLost {
				t.Fatalf("StageOf(err) = (%v, %v), want StageDeviceLost (err=%v)", st, ok, err)
			}
			_, offErr := c.RenderImage(wideOver, nil)
			if st, ok := webgpu.StageOf(offErr); !ok || st != webgpu.StageDeviceLost {
				t.Fatalf("offscreen under DeviceLost StageOf = (%v, %v), want StageDeviceLost (err=%v)", st, ok, offErr)
			}
			for _, badSc := range []*scene.Scene{
				nil,
				{Width: 0, Height: 64},
				{Width: maxImageSize + 1, Height: 1},
			} {
				_, scErr := c.RenderImage(badSc, nil)
				if st, ok := webgpu.StageOf(scErr); !ok || st != webgpu.StageDeviceLost {
					t.Fatalf("offscreen DeviceLost bad scene (%+v) StageOf = (%v, %v), want StageDeviceLost (err=%v)", badSc, st, ok, scErr)
				}
			}
		})

		t.Run("device_fault", func(t *testing.T) {
			c, d := recordingContext(t)
			s := recordingSurface(t, c, 64, 64)
			d.InjectFault(errors.New("hardware fault"))
			err := s.Render(wideOver, nil)
			if st, ok := webgpu.StageOf(err); !ok || (st != webgpu.StageDevice && st != webgpu.StageDeviceLost) {
				t.Fatalf("StageOf(err) = (%v, %v), want device fault stage (err=%v)", st, ok, err)
			}
			_, offErr := c.RenderImage(wideOver, nil)
			if st, ok := webgpu.StageOf(offErr); !ok || (st != webgpu.StageDevice && st != webgpu.StageDeviceLost) {
				t.Fatalf("offscreen under Fault StageOf = (%v, %v), want device fault stage (err=%v)", st, ok, offErr)
			}
			for _, badSc := range []*scene.Scene{
				nil,
				{Width: 0, Height: 64},
				{Width: maxImageSize + 1, Height: 1},
			} {
				_, scErr := c.RenderImage(badSc, nil)
				if st, ok := webgpu.StageOf(scErr); !ok || st != webgpu.StageDevice {
					t.Fatalf("offscreen Fault bad scene (%+v) StageOf = (%v, %v), want StageDevice (err=%v)", badSc, st, ok, scErr)
				}
			}
		})

		t.Run("mid_prepare_device_lost_and_fault_upgrade_offscreen_error", func(t *testing.T) {
			lostDev := &midPrepareFaultDevice{Device: webgputest.New(), lostOnCheck: true}
			cLost, err := NewContextWithQuota(lostDev, NewAbandonedQuota())
			if err != nil {
				t.Fatal(err)
			}
			defer cLost.Close()
			lostDev.faultCalls.Store(0)
			lostDev.lostCalls.Store(0)
			initLostFrame := cLost.cache.frame
			_, offLostErr := cLost.RenderImage(wideOver, nil)
			if cLost.cache.frame <= initLostFrame {
				t.Fatalf("mid-prepare lost did not enter prepare(): frame stayed %d", cLost.cache.frame)
			}
			if st, ok := webgpu.StageOf(offLostErr); !ok || st != webgpu.StageDeviceLost {
				t.Fatalf("mid-prepare lost StageOf = (%v, %v), want StageDeviceLost (err=%v)", st, ok, offLostErr)
			}

			faultDev := &midPrepareFaultDevice{Device: webgputest.New(), faultErr: errors.New("mid-prepare fault")}
			cFault, err := NewContextWithQuota(faultDev, NewAbandonedQuota())
			if err != nil {
				t.Fatal(err)
			}
			defer cFault.Close()
			faultDev.faultCalls.Store(0)
			initFaultFrame := cFault.cache.frame
			_, offFaultErr := cFault.RenderImage(wideOver, nil)
			if cFault.cache.frame <= initFaultFrame {
				t.Fatalf("mid-prepare fault did not enter prepare(): frame stayed %d", cFault.cache.frame)
			}
			if st, ok := webgpu.StageOf(offFaultErr); !ok || st != webgpu.StageDevice {
				t.Fatalf("mid-prepare fault StageOf = (%v, %v), want StageDevice (err=%v)", st, ok, offFaultErr)
			}
		})
	})
}
