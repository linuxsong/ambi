package main

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"slices"
	"strings"

	"github.com/linuxsong/ambi/ui"
)

// CopyErrors copies "Errors by endpoint" as a picture and as tab-separated
// text in one clipboard entry: image editors and chat apps paste the
// picture, spreadsheets and editors the table.
var CopyErrors = ui.NewAction("dash.copy_errors", ui.Interact)

// Size of the copied picture, in pixels.
const (
	copyWidth   = 600
	copyHeight  = 300
	copyPadding = 20
)

func (d *Dashboard) copyErrors(cx *ui.Cx) error {
	counts := d.endpointErrors()
	var table strings.Builder
	table.WriteString("endpoint\terrors\n")
	for e, name := range endpoints {
		fmt.Fprintf(&table, "%s\t%.0f\n", name, counts[e])
	}
	th := cx.Theme()
	pkg := ui.DataPackage{Text: table.String(), Image: barImage(counts, th.Surface, th.Danger, th.Border)}
	if err := cx.App().WriteClipboard(pkg); err != nil {
		// Where the clipboard exchanges only text, copy the table.
		pkg.Image = nil
		return cx.App().WriteClipboard(pkg)
	}
	return nil
}

// barImage draws counts as bars over a baseline. ambi does not capture
// elements as images, so the dashboard draws the picture itself; the
// clipboard encodes it as PNG off the UI thread.
func barImage(counts []float64, background, bar, axis ui.Color) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, copyWidth, copyHeight))
	fill := func(r image.Rectangle, c ui.Color) {
		draw.Draw(img, r, image.NewUniform(nrgba(c)), image.Point{}, draw.Src)
	}
	fill(img.Bounds(), background)
	top := max(slices.Max(counts), 1)
	slot := (copyWidth - 2*copyPadding) / len(counts)
	base := copyHeight - copyPadding
	for i, v := range counts {
		x := copyPadding + i*slot
		height := int(v / top * float64(base-copyPadding))
		fill(image.Rect(x+slot/8, base-height, x+slot-slot/8, base), bar)
	}
	fill(image.Rect(copyPadding, base, copyWidth-copyPadding, base+1), axis)
	return img
}

func nrgba(c ui.Color) color.NRGBA {
	return color.NRGBA{uint8(c.R*255 + 0.5), uint8(c.G*255 + 0.5), uint8(c.B*255 + 0.5), uint8(c.A*255 + 0.5)}
}
