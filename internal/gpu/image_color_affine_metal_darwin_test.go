//go:build darwin && arm64 && !ios

package gpu

import "testing"

func TestMetalColorSpaceAndAffineTiles(t *testing.T) {
	runColorSpaceAndAffineGPUSuite(t, "metalnative", newMetalTestContext)
}
