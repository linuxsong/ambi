//go:build ambimetalcompare && darwin && arm64 && !ios

package metalprobe

import "testing"

func TestMetalAgainstWGPU(t *testing.T) {
	withMetal(t, func(m metal) {
		c := baseline(t)
		defer c.Close()
		for name, sc := range fixtures() {
			compare(t, name+"/metal-wgpu", m.render(t, sc), renderBaseline(t, c, sc))
		}
	})
}
