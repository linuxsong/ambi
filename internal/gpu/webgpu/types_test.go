package webgpu

import "testing"

func TestIsValidSurfaceColorPair(t *testing.T) {
	for _, tc := range []struct {
		format TextureFormat
		cs     SurfaceColorSpace
		want   bool
	}{
		{TextureFormatBGRA8Unorm, SurfaceColorSpaceSRGB, true},
		{TextureFormatBGRA8Unorm, SurfaceColorSpaceDisplayP3, true},
		{TextureFormatRGBA8Unorm, SurfaceColorSpaceSRGB, true},
		{TextureFormatRGBA8Unorm, SurfaceColorSpaceDisplayP3, true},
		{TextureFormatRGBA16Float, SurfaceColorSpaceExtendedLinearSRGB, true},
		{TextureFormatRGBA16Float, SurfaceColorSpaceSRGB, false},
		{TextureFormatRGBA16Float, SurfaceColorSpaceDisplayP3, false},
		{TextureFormatBGRA8Unorm, SurfaceColorSpaceExtendedLinearSRGB, false},
		{TextureFormatRGBA8Unorm, SurfaceColorSpaceExtendedLinearSRGB, false},
		{TextureFormatUndefined, SurfaceColorSpaceSRGB, false},
		{TextureFormatR8Unorm, SurfaceColorSpaceSRGB, false},
		{TextureFormatRGBA8Unorm, SurfaceColorSpace(255), false},
		{TextureFormatRGBA32Float, SurfaceColorSpaceExtendedLinearSRGB, false},
	} {
		if got := IsValidSurfaceColorPair(tc.format, tc.cs); got != tc.want {
			t.Errorf("IsValidSurfaceColorPair(%v, %v) = %v, want %v", tc.format, tc.cs, got, tc.want)
		}
	}
}
