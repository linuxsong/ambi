//go:build (darwin && !ios && arm64) || (linux && !android && (amd64 || arm64)) || (windows && amd64)

package ui

import (
	"testing"

	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/gpu/webgputest"
	"github.com/linuxsong/ambi/internal/scene"
)

func TestWgpuOffscreenWatchAttachment(t *testing.T) {
	ctx, err := gpu.NewContextWithQuota(webgputest.New(), gpu.NewAbandonedQuota())
	if err != nil {
		t.Fatal(err)
	}
	b := &contextGPUBackend{offscreen: ctx}
	defer b.reset()
	var sc scene.Scene
	sc.Reset(4, 4, scene.Color{})
	var watch gpu.RenderWatch
	for _, w := range []*gpu.RenderWatch{&watch, nil} {
		b.setRenderWatch(w)
		if _, err := b.renderImage(&sc, nil); err != nil {
			t.Fatal(err)
		}
		if stage, _, seq := watch.Snapshot(); stage != gpu.CallIdle || seq != 1 {
			t.Fatalf("attached = %t: stage %v, sequence %d, want idle at 1", w != nil, stage, seq)
		}
	}
}
