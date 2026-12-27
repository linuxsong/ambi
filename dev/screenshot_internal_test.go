package dev

import (
	"errors"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
)

type plainAppHandleStub struct {
	corebridge.AppHandle
}

type configAppHandleStub struct {
	corebridge.AppHandle
	factory  corebridge.OffscreenRasterizerFactory
	setCalls int
}

func (s *configAppHandleStub) HasOffscreenRasterizerFactory() bool {
	return s.factory != nil
}

func (s *configAppHandleStub) SetOffscreenRasterizerFactory(factory corebridge.OffscreenRasterizerFactory) {
	s.setCalls++
	s.factory = factory
}

type plainHeadlessHandleStub struct {
	corebridge.HeadlessHandle
}

func TestScreenshotInternalGuards(t *testing.T) {
	// 1. ensureSoftwareScreenshotFactory: nil bridge, non-config stub, fresh install, and already-installed skip.
	ensureSoftwareScreenshotFactory(nil)
	ensureSoftwareScreenshotFactory(&plainAppHandleStub{})

	cfg := &configAppHandleStub{}
	ensureSoftwareScreenshotFactory(cfg)
	if cfg.setCalls != 1 || cfg.factory == nil {
		t.Fatalf("expected single factory install, setCalls=%d factory=%v", cfg.setCalls, cfg.factory)
	}
	// Invoking the installed factory yields a live, closable swscreenshot rasterizer.
	ras := cfg.factory()
	if ras == nil {
		t.Fatal("installed factory returned nil OffscreenRasterizer")
	}
	ras.Close()

	// Second call skips because HasOffscreenRasterizerFactory is already true.
	ensureSoftwareScreenshotFactory(cfg)
	if cfg.setCalls != 1 {
		t.Fatalf("second ensureSoftwareScreenshotFactory unexpectedly replaced factory: setCalls=%d", cfg.setCalls)
	}

	// 2. (*Headless).screenshot: nil receiver, zero-value Headless, and non-HeadlessScreenshotter handle.
	var nilH *Headless
	if _, err := nilH.Screenshot(); !errors.Is(err, errNilHeadless) {
		t.Fatalf("nil.Screenshot err = %v, want errNilHeadless", err)
	}
	if _, err := (&Headless{}).ScreenshotRedacted(); !errors.Is(err, errNilHeadless) {
		t.Fatalf("zero.ScreenshotRedacted err = %v, want errNilHeadless", err)
	}
	unsupported := &Headless{handle: &plainHeadlessHandleStub{}}
	if _, err := unsupported.Screenshot(); !errors.Is(err, errScreenshotUnsupported) {
		t.Fatalf("unsupported.Screenshot err = %v, want errScreenshotUnsupported", err)
	}
	if _, err := unsupported.ScreenshotRedacted(); !errors.Is(err, errScreenshotUnsupported) {
		t.Fatalf("unsupported.ScreenshotRedacted err = %v, want errScreenshotUnsupported", err)
	}
}
