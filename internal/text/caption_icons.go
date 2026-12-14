package text

import (
	"image"
	"image/draw"
	"math"

	"github.com/linuxsong/ambi/internal/scene"
)

// CaptionIconSize is the logical side of a Windows caption symbol.
const CaptionIconSize = 10

// CaptionIconFace identifies the pixel-aligned Windows title bar glyphs.
const CaptionIconFace = IconFace - 1

const (
	gnomeCaptionIconFace = CaptionIconFace - 1
	gnomeCaptionIconSize = 16
)

const (
	IconWindows10Minimize Icon = iconCount + iota
	IconWindows10Maximize
	IconWindows10Restore
	IconWindows10Close
	IconWindows11Minimize
	IconWindows11Maximize
	IconWindows11Restore
	IconWindows11Close
	IconGNOMEMinimize
	IconGNOMEMaximize
	IconGNOMERestore
	IconGNOMEClose
)

// CaptionIconLogicalSize reports the side of a caption glyph's logical canvas.
func CaptionIconLogicalSize(icon Icon) float32 {
	if icon >= IconGNOMEMinimize && icon <= IconGNOMEClose {
		return gnomeCaptionIconSize
	}
	return CaptionIconSize
}

// CaptionGlyphKey returns a key for an icon at the final device scale. Size
// is the snapped square used for positioning. Two scales can give the same
// square but different strokes, radii or offsets. All three metrics change
// at multiples of 1/6 (half and third steps), so cache the scale in sixths
// alongside the three-bit icon index.
func CaptionGlyphKey(icon Icon, scale float32) scene.GlyphKey {
	s := float64(scale)
	if icon >= IconGNOMEMinimize && icon <= IconGNOMEClose {
		return scene.GlyphKey{
			Face:  gnomeCaptionIconFace,
			Glyph: uint32(icon - IconGNOMEMinimize),
			Size:  float32(math.Round(gnomeCaptionIconSize * s)),
		}
	}
	sixths := uint32(math.Floor(6 * s))
	return scene.GlyphKey{
		Face:  CaptionIconFace,
		Glyph: sixths<<3 | uint32(icon-IconWindows10Minimize),
		Size:  float32(math.Round(CaptionIconSize * s)),
	}
}

// Geometry follows chrome/browser/ui/views/frame/windows_icon_painter.cc
// and windows_caption_button.cc in Chromium. The restore offset is snapped
// for both versions so its straight edges stay aligned at fractional DPI.
func rasterizeCaptionIcon(key scene.GlyphKey) (*image.Alpha, int, int, bool) {
	if !(key.Size >= 1 && key.Size <= maxMask) {
		return nil, 0, 0, false
	}
	size := int(key.Size)
	sixths := int(key.Glyph >> 3)
	stroke := max(1, (sixths+3)/6) // round(scale)
	icon := IconWindows10Minimize + Icon(key.Glyph&7)
	mask := image.NewAlpha(image.Rect(0, 0, size, size))
	if icon == IconWindows10Minimize || icon == IconWindows11Minimize {
		top := (size - stroke) / 2
		draw.Draw(mask, image.Rect(0, top, size, top+stroke), image.Opaque, image.Point{}, draw.Src)
		return mask, 0, 0, true
	}

	distance := captionOutline(icon, float64(size), float64(stroke)/2, sixths)
	for y := range size {
		for x := range size {
			mask.Pix[y*mask.Stride+x] = captionCoverage(distance, float64(x), float64(y))
		}
	}
	return mask, 0, 0, true
}

// The proportions and silhouette reference Adwaita/symbolic/ui/window-*-symbolic.svg
// in the Adwaita icon theme. Draw the geometry from integer pixel dimensions
// so the horizontal and vertical strokes stay sharp at fractional scales.
func rasterizeGNOMECaptionIcon(key scene.GlyphKey) (*image.Alpha, int, int, bool) {
	if !(key.Size >= 1 && key.Size <= maxMask) || key.Glyph > uint32(IconGNOMEClose-IconGNOMEMinimize) {
		return nil, 0, 0, false
	}
	size := int(key.Size)
	scaled := func(logical float64) int {
		return int(math.Round(logical * float64(size) / gnomeCaptionIconSize))
	}
	icon := IconGNOMEMinimize + Icon(key.Glyph)
	side, stroke := max(1, scaled(9)), max(1, scaled(2))
	if icon == IconGNOMERestore {
		side = max(1, scaled(7))
	}
	start := (size - side) / 2
	box := image.Rect(start, start, start+side, start+side)
	mask := image.NewAlpha(image.Rect(0, 0, size, size))
	switch icon {
	case IconGNOMEMinimize:
		top := size/2 + scaled(2)
		draw.Draw(mask, image.Rect(box.Min.X, top, box.Max.X, top+stroke), image.Opaque, image.Point{}, draw.Src)
	case IconGNOMEMaximize, IconGNOMERestore:
		draw.Draw(mask, box, image.Opaque, image.Point{}, draw.Src)
		draw.Draw(mask, box.Inset(stroke), image.Transparent, image.Point{}, draw.Src)
	case IconGNOMEClose:
		sum := float64(box.Min.X + box.Max.X)
		distance := func(x, y float64) float64 {
			return min(math.Abs(x-y), math.Abs(x+y-sum))/math.Sqrt2 - float64(stroke)/2
		}
		for y := box.Min.Y; y < box.Max.Y; y++ {
			for x := box.Min.X; x < box.Max.X; x++ {
				mask.Pix[y*mask.Stride+x] = captionCoverage(distance, float64(x), float64(y))
			}
		}
	}
	return mask, 0, 0, true
}

// captionOutline returns the signed distance to the filled symbol, negative
// inside. A stroke is the band within halfStroke of its centerline.
func captionOutline(icon Icon, side, halfStroke float64, sixths int) func(x, y float64) float64 {
	if icon == IconWindows10Close || icon == IconWindows11Close {
		return func(x, y float64) float64 {
			return min(math.Abs(x-y), math.Abs(x+y-side))/math.Sqrt2 - halfStroke
		}
	}

	var radius float64
	if icon >= IconWindows11Minimize {
		radius = float64(sixths / 4) // floor(1.5 * scale)
	}
	center := side / 2
	front := captionSquare{x: center, y: center, half: center - halfStroke, radius: radius, topRightRadius: radius}
	if icon == IconWindows10Maximize || icon == IconWindows11Maximize {
		return func(x, y float64) float64 { return math.Abs(front.distance(x, y)) - halfStroke }
	}

	offset := float64(sixths / 3) // floor(2 * scale)
	front.x -= offset / 2
	front.y += offset / 2
	front.half -= offset / 2
	back := front
	back.x += offset
	back.y -= offset
	back.topRightRadius *= 2
	clipOutset := halfStroke // Windows 10 clips at the outer edge
	if icon == IconWindows11Restore {
		clipOutset = offset - halfStroke
	}
	return func(x, y float64) float64 {
		d := front.distance(x, y)
		frontStroke := math.Abs(d) - halfStroke
		backStroke := math.Abs(back.distance(x, y)) - halfStroke
		// Subtract the front silhouette from the back, then unite the strokes.
		return min(frontStroke, max(backStroke, clipOutset-d))
	}
}

// captionSquare describes the centerline of an inset stroke.
type captionSquare struct {
	x, y, half             float64
	radius, topRightRadius float64
}

// distance is signed distance to the centerline. Square corners use the
// larger axis distance for a miter; a rounded corner uses a quarter circle.
func (s captionSquare) distance(x, y float64) float64 {
	r := s.radius
	if x > s.x && y < s.y {
		r = s.topRightRadius
	}
	dx, dy := math.Abs(x-s.x)-s.half, math.Abs(y-s.y)-s.half
	if r == 0 || min(dx, dy) <= -r {
		return max(dx, dy)
	}
	return math.Hypot(dx+r, dy+r) - r
}

// captionCoverage samples the vector shape only at boundary pixels. Signed
// distance from the center beyond half the pixel diagonal covers all or none.
func captionCoverage(distance func(float64, float64) float64, x, y float64) uint8 {
	d := distance(x+0.5, y+0.5)
	if d <= -math.Sqrt2/2 {
		return 255
	}
	if d >= math.Sqrt2/2 {
		return 0
	}
	const samples = 8
	var inside int
	for sy := range samples {
		for sx := range samples {
			if distance(x+(float64(sx)+0.5)/samples, y+(float64(sy)+0.5)/samples) <= 0 {
				inside++
			}
		}
	}
	return uint8((inside*255 + samples*samples/2) / (samples * samples))
}
