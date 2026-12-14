package main

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/image/draw"
)

func windowsIcons(path string) (icons [][]byte, group []byte, err error) {
	if !strings.EqualFold(filepath.Ext(path), ".png") {
		return nil, nil, fmt.Errorf("Windows icon %s: want a square .png", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	if _, err := pngSize(data); err != nil {
		return nil, nil, err
	}
	src, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, nil, fmt.Errorf("Windows icon %s: %w", path, err)
	}
	sizes := [...]int{16, 20, 24, 32, 40, 48, 64, 256}
	group = make([]byte, 6+14*len(sizes)) // GRPICONDIR and packed GRPICONDIRENTRYs
	littleEndian.PutUint16(group[2:], 1)  // icon, not cursor
	littleEndian.PutUint16(group[4:], uint16(len(sizes)))
	for i, size := range sizes {
		img := image.NewNRGBA(image.Rect(0, 0, size, size))
		draw.CatmullRom.Scale(img, img.Bounds(), src, src.Bounds(), draw.Src, nil)
		var icon []byte
		if size == 256 {
			var encoded bytes.Buffer
			if err := png.Encode(&encoded, iconPNG{img}); err != nil {
				return nil, nil, err
			}
			icon = encoded.Bytes()
		} else {
			icon = iconDIB(img)
		}
		icons = append(icons, icon)
		entry := group[6+14*i:]
		entry[0], entry[1] = byte(size), byte(size) // 0 denotes 256
		littleEndian.PutUint16(entry[4:], 1)        // planes
		littleEndian.PutUint16(entry[6:], 32)       // bits per pixel
		littleEndian.PutUint32(entry[8:], uint32(len(icon)))
		littleEndian.PutUint16(entry[12:], uint16(i+1)) // RT_ICON ID
	}
	return icons, group, nil
}

// PNG icon resources use 32-bit RGBA even when every pixel is opaque.
// Override Opaque to keep the PNG encoder from dropping the alpha channel.
type iconPNG struct{ *image.NRGBA }

func (iconPNG) Opaque() bool { return false }

// iconDIB writes a BITMAPINFOHEADER followed by bottom-up BGRA pixels and
// the bottom-up 1-bit transparency mask. Mask scanlines are DWORD aligned.
func iconDIB(img *image.NRGBA) []byte {
	size := img.Bounds().Dx()
	maskStride := (size + 31) / 32 * 4
	maskOffset := 40 + size*size*4
	dib := make([]byte, maskOffset+size*maskStride)
	littleEndian.PutUint32(dib, 40)
	littleEndian.PutUint32(dib[4:], uint32(size))
	littleEndian.PutUint32(dib[8:], uint32(2*size)) // combined XOR and AND height
	littleEndian.PutUint16(dib[12:], 1)
	littleEndian.PutUint16(dib[14:], 32)
	for y := range size {
		row := size - 1 - y
		for x := range size {
			c := img.NRGBAAt(x, y)
			dst := dib[40+4*(row*size+x):]
			dst[0], dst[1], dst[2], dst[3] = c.B, c.G, c.R, c.A
			if c.A == 0 {
				dib[maskOffset+row*maskStride+x/8] |= 0x80 >> (x % 8)
			}
		}
	}
	return dib
}
