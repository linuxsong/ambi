//go:build windows && (amd64 || arm64)

package gpu

import "testing"

func TestD3D11ColorSpaceAndAffineTiles(t *testing.T) {
	runColorSpaceAndAffineGPUSuite(t, "d3d11native", newD3D11TestContext)
}
