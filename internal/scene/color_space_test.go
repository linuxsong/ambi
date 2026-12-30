package scene

import (
	"image"
	"image/color"
	"testing"
	"unsafe"
)

func TestSceneImageSizeAndColorSpaceOffset(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) == 8 {
		if got := unsafe.Sizeof(Image{}); got != 104 {
			t.Fatalf("unsafe.Sizeof(Image{}) = %d, want 104", got)
		}
		if got := unsafe.Offsetof(Image{}.ColorSpace); got != 96 {
			t.Fatalf("unsafe.Offsetof(Image{}.ColorSpace) = %d, want 96", got)
		}
	} else {
		if got, want := unsafe.Offsetof(Image{}.ColorSpace), unsafe.Offsetof(Image{}.HostPrivate)+1; got != want {
			t.Fatalf("32-bit offsetof(Image.ColorSpace) = %d, want %d", got, want)
		}
	}
	if ColorSpaceSRGB != 0 || ColorSpaceDisplayP3 != 1 {
		t.Fatalf("unexpected ColorSpace enum values: sRGB=%d P3=%d", ColorSpaceSRGB, ColorSpaceDisplayP3)
	}
}

func TestSceneImageColorSpacePreservedAcrossAddCloneRedact(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 2, 2))
	src.SetRGBA(0, 0, color.RGBA{R: 255, A: 255})

	var s Scene
	s.Reset(64, 64, Color{A: 1})
	s.AddImage(Image{
		Bounds:     Rect{X: 2, Y: 3, W: 10, H: 10},
		Src:        src,
		Key:        10,
		Version:    1,
		Opacity:    1,
		ColorSpace: ColorSpaceDisplayP3,
	})
	s.AddImage(Image{
		Bounds:      Rect{X: 16, Y: 3, W: 10, H: 10},
		Src:         src,
		Key:         11,
		Version:     1,
		Opacity:     1,
		HostPrivate: true,
		ColorSpace:  ColorSpaceDisplayP3,
	})

	if len(s.Images) != 2 || s.Images[0].ColorSpace != ColorSpaceDisplayP3 || s.Images[1].ColorSpace != ColorSpaceDisplayP3 {
		t.Fatalf("AddImage lost ColorSpace: %+v", s.Images)
	}

	cloned := s.Clone()
	if len(cloned.Images) != 2 || cloned.Images[0].ColorSpace != ColorSpaceDisplayP3 || cloned.Images[1].ColorSpace != ColorSpaceDisplayP3 {
		t.Fatalf("Clone lost ColorSpace: %+v", cloned.Images)
	}

	redacted := s.Redacted()
	if len(redacted.Images) != 1 || redacted.Images[0].ColorSpace != ColorSpaceDisplayP3 {
		t.Fatalf("Redacted lost ColorSpace: %+v", redacted.Images)
	}
}
