package corebridge

import (
	"image"
	"testing"
)

type stubOffscreenRasterizer struct {
	released []uint64
	closed   bool
}

func (s *stubOffscreenRasterizer) RenderImage(any, any) (*image.RGBA, error) {
	return image.NewRGBA(image.Rect(0, 0, 2, 2)), nil
}

func (s *stubOffscreenRasterizer) ReleaseImages(keys []uint64) {
	s.released = append(s.released, keys...)
}

func (s *stubOffscreenRasterizer) Close() {
	s.closed = true
}

type stubScreenshotConfig struct {
	factory OffscreenRasterizerFactory
}

func (s *stubScreenshotConfig) HasOffscreenRasterizerFactory() bool {
	return s.factory != nil
}

func (s *stubScreenshotConfig) SetOffscreenRasterizerFactory(factory OffscreenRasterizerFactory) {
	s.factory = factory
}

type stubHeadlessScreenshotter struct {
	lastRedact bool
}

func (s *stubHeadlessScreenshotter) Screenshot(redactPrivate bool) (*image.RGBA, error) {
	s.lastRedact = redactPrivate
	return image.NewRGBA(image.Rect(0, 0, 4, 4)), nil
}

func TestScreenshotBridgeInterfaces(t *testing.T) {
	t.Parallel()

	var cfg OffscreenScreenshotConfig = &stubScreenshotConfig{}
	if cfg.HasOffscreenRasterizerFactory() {
		t.Fatal("expected no factory initially")
	}
	var created *stubOffscreenRasterizer
	cfg.SetOffscreenRasterizerFactory(func() OffscreenRasterizer {
		created = &stubOffscreenRasterizer{}
		return created
	})
	if !cfg.HasOffscreenRasterizerFactory() {
		t.Fatal("expected factory installed")
	}

	ras := cfg.(*stubScreenshotConfig).factory()
	img, err := ras.RenderImage(nil, nil)
	if err != nil || img.Bounds().Dx() != 2 || img.Bounds().Dy() != 2 {
		t.Fatalf("RenderImage = (%v, %v), want 2x2", img, err)
	}
	ras.ReleaseImages([]uint64{10, 20})
	ras.Close()
	if !created.closed || len(created.released) != 2 {
		t.Fatalf("unexpected rasterizer state: %+v", created)
	}

	var hs HeadlessScreenshotter = &stubHeadlessScreenshotter{}
	out, err := hs.Screenshot(true)
	if err != nil || out.Bounds().Dx() != 4 || !hs.(*stubHeadlessScreenshotter).lastRedact {
		t.Fatalf("HeadlessScreenshotter.Screenshot = (%v, %v)", out, err)
	}
}
