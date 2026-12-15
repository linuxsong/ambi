//go:build ambimetalbench && ambimetalcompare && ((darwin && arm64) || linux) && !ios && !android

package metalprobe

import (
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/gpu/wgpunative"
)

func init() {
	openers["wgpu"] = func(t testing.TB, times *startup) webgpu.Device {
		start := time.Now()
		lib, err := wgpunative.Load()
		if err != nil {
			t.Fatal(err)
		}
		times.Load = time.Since(start)
		start = time.Now()
		dev, err := wgpunative.Open(lib, nil)
		if err != nil {
			t.Fatal(err)
		}
		times.Device = time.Since(start)
		return dev
	}
}
