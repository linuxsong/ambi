//go:build (darwin && !ios && arm64) || (linux && !android && (amd64 || arm64)) || (windows && amd64)

package ui

import (
	"image"
	"image/color"
	"testing"
)

func TestLinearGradientTilesGPUMatchesCPUReference(t *testing.T) {
	red, blue := RGB(0xff0000), RGB(0x0000ff)
	mkView := func(forceCPU bool) View {
		grad := func(x0, y0, x1, y1 float32, c0, c1 Color, off0, off1 float32) Gradient {
			if forceCPU {
				midOff := (off0 + off1) * 0.5
				mid := Color{
					R: (c0.R*c0.A + c1.R*c1.A) * 0.5,
					G: (c0.G*c0.A + c1.G*c1.A) * 0.5,
					B: (c0.B*c0.A + c1.B*c1.A) * 0.5,
					A: (c0.A + c1.A) * 0.5,
				}
				if mid.A > 0 {
					mid.R /= mid.A
					mid.G /= mid.A
					mid.B /= mid.A
				}
				return LinearGradient(x0, y0, x1, y1, Stop(off0, c0), Stop(midOff, mid), Stop(off1, c1))
			}
			return LinearGradient(x0, y0, x1, y1, Stop(off0, c0), Stop(off1, c1))
		}
		return newView(func(*Cx) Element {
			return Div().Width(200).Height(160).Radius(16).OverflowHidden().Background(White).Child(
				Canvas(func(p *Painter) {
					// 1. Color -> transparent over white background.
					p.FillPath(rectPath(8, 8, 88, 60), grad(8, 8, 96, 8, RGB(0x2563eb), RGBA(0x2563eb, 0), 0, 1))
					// 2. Custom offset range [0.25, 0.75].
					p.FillPath(rectPath(104, 8, 88, 60), grad(104, 8, 192, 68, red, blue, 0.25, 0.75))
					// 3. Affine rotate + non-uniform scale inside rounded clip.
					p.Save()
					p.Translate(48, 96)
					p.Rotate(0.35)
					p.Scale(1.8, 0.9)
					p.FillPath(rectPath(-20, -16, 60, 40), grad(-20, 0, 40, 24, RGBA(0x10b981, 0.9), RGBA(0x7c3aed, 0.6), 0, 1))
					p.Restore()
				}).Width(200).Height(160).Opacity(0.85),
			)
		})
	}
	hGPU := NewHeadless(mkView(false), HeadlessOptions{Width: 200, Height: 160, Scale: 2})
	defer hGPU.Close()
	hCPU := NewHeadless(mkView(true), HeadlessOptions{Width: 200, Height: 160, Scale: 2})
	defer hCPU.Close()
	if len(sceneOf(hGPU).GradMasks) == 0 || len(sceneOf(hGPU).Images) != 0 {
		t.Fatalf("expected GPU GradMasks path, got gradMasks=%d images=%d", len(sceneOf(hGPU).GradMasks), len(sceneOf(hGPU).Images))
	}
	if len(sceneOf(hCPU).Images) == 0 || len(sceneOf(hCPU).GradMasks) != 0 {
		t.Fatalf("expected CPU 3-stop Images path, got images=%d gradMasks=%d", len(sceneOf(hCPU).Images), len(sceneOf(hCPU).GradMasks))
	}
	imgGPU := renderHeadlessOffscreen(t, hGPU)
	imgCPU := renderHeadlessOffscreen(t, hCPU)
	maxDiff := 0
	var worstPt image.Point
	var worstA, worstB color.RGBA
	abs := func(v int) int {
		if v < 0 {
			return -v
		}
		return v
	}
	b := imgGPU.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			a, c := imgGPU.RGBAAt(x, y), imgCPU.RGBAAt(x, y)
			d := max(abs(int(a.R)-int(c.R)), abs(int(a.G)-int(c.G)), abs(int(a.B)-int(c.B)), abs(int(a.A)-int(c.A)))
			if d > maxDiff {
				maxDiff, worstPt, worstA, worstB = d, image.Pt(x, y), a, c
			}
		}
	}
	if maxDiff > 1 {
		t.Fatalf("GPU 2-stop GradMask vs CPU reference maxDiff=%d > 1 at %v: gpu=%v cpu=%v", maxDiff, worstPt, worstA, worstB)
	}
}
