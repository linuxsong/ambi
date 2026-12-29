package netimage

import (
	"encoding/binary"
	"image"
	"image/color"
)

// jpegOrientation parses the EXIF Orientation tag (0x0112) from JPEG APP1
// segments. Returns 1..8 when found and valid, or 1 otherwise.
func jpegOrientation(data []byte) int {
	if len(data) < 4 || data[0] != 0xff || data[1] != 0xd8 {
		return 1
	}
	i := 2
	for i < len(data) {
		for i < len(data) && data[i] != 0xff {
			i++
		}
		for i < len(data) && data[i] == 0xff {
			i++
		}
		if i >= len(data) {
			return 1
		}
		marker := data[i]
		i++
		if marker == 0xd9 || marker == 0xda { // EOI or SOS
			return 1
		}
		if (marker >= 0xd0 && marker <= 0xd8) || marker == 0x01 || marker == 0x00 {
			continue
		}
		if i+2 > len(data) {
			return 1
		}
		segLen := int(binary.BigEndian.Uint16(data[i : i+2]))
		if segLen < 2 || i+segLen > len(data) {
			return 1
		}
		if marker == 0xe1 {
			if orient := parseEXIFOrientation(data[i+2 : i+segLen]); orient >= 1 && orient <= 8 {
				return orient
			}
		}
		i += segLen
	}
	return 1
}

func parseEXIFOrientation(payload []byte) int {
	if len(payload) < 14 || string(payload[:6]) != "Exif\x00\x00" {
		return 0
	}
	return parseEXIFTIFF(payload[6:])
}

func parseEXIFTIFF(tiffData []byte) int {
	if len(tiffData) < 10 {
		return 0
	}
	var bo binary.ByteOrder
	switch string(tiffData[:4]) {
	case "II\x2a\x00":
		bo = binary.LittleEndian
	case "MM\x00\x2a":
		bo = binary.BigEndian
	default:
		return 0
	}
	ifdOff := int64(bo.Uint32(tiffData[4:8]))
	if ifdOff < 8 || ifdOff+2 > int64(len(tiffData)) {
		return 0
	}
	return parseEXIFIFD(bo, tiffData, int(ifdOff))
}

func parseEXIFIFD(bo binary.ByteOrder, tiffData []byte, ifdOff int) int {
	if ifdOff < 0 || ifdOff+2 > len(tiffData) {
		return 0
	}
	numEntries := int(bo.Uint16(tiffData[ifdOff : ifdOff+2]))
	entries := tiffData[ifdOff+2:]
	for range numEntries {
		if len(entries) < 12 {
			return 0
		}
		if orient := parseEXIFOrientationEntry(bo, entries); orient != 0 {
			return orient
		}
		entries = entries[12:]
	}
	return 0
}

func parseEXIFOrientationEntry(bo binary.ByteOrder, entry []byte) int {
	if len(entry) < 12 {
		return 0
	}
	if bo.Uint16(entry[:2]) != 0x0112 {
		return 0
	}
	dt := bo.Uint16(entry[2:4])
	count := bo.Uint32(entry[4:8])
	if dt != 3 || count != 1 {
		return 0
	}
	val := int(bo.Uint16(entry[8:10]))
	if val >= 1 && val <= 8 {
		return val
	}
	return 0
}

// applyJPEGOrientation writes src directly into a canonical exact-capacity
// *image.RGBA oriented according to EXIF orientation 1..8 without allocating
// an intermediate RGBA copy.
func applyJPEGOrientation(src image.Image, orient int) *image.RGBA {
	if orient < 2 || orient > 8 {
		return toCanonicalRGBA(src)
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	dstW, dstH := w, h
	if orient >= 5 {
		dstW, dstH = h, w
	}
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	for sy := range h {
		for sx := range w {
			dx, dy := mapEXIFPoint(sx, sy, w, h, orient)
			r, g, bl, a := sampleRGBA8(src, b.Min.X+sx, b.Min.Y+sy)
			off := dy*dst.Stride + dx*4
			dst.Pix[off] = r
			dst.Pix[off+1] = g
			dst.Pix[off+2] = bl
			dst.Pix[off+3] = a
		}
	}
	return dst
}

func mapEXIFPoint(sx, sy, w, h, orient int) (dx, dy int) {
	switch orient {
	case 2:
		return w - 1 - sx, sy
	case 3:
		return w - 1 - sx, h - 1 - sy
	case 4:
		return sx, h - 1 - sy
	case 5:
		return sy, sx
	case 6:
		return h - 1 - sy, sx
	case 7:
		return h - 1 - sy, w - 1 - sx
	case 8:
		return sy, w - 1 - sx
	default:
		return sx, sy
	}
}

func sampleRGBA8(src image.Image, x, y int) (r, g, b, a uint8) {
	switch s := src.(type) {
	case *image.YCbCr:
		yi := s.YOffset(x, y)
		ci := s.COffset(x, y)
		r, g, b = color.YCbCrToRGB(s.Y[yi], s.Cb[ci], s.Cr[ci])
		return r, g, b, 0xff
	case *image.RGBA:
		i := s.PixOffset(x, y)
		return s.Pix[i], s.Pix[i+1], s.Pix[i+2], s.Pix[i+3]
	case *image.Gray:
		v := s.GrayAt(x, y).Y
		return v, v, v, 0xff
	default:
		c, _ := color.RGBAModel.Convert(src.At(x, y)).(color.RGBA)
		return c.R, c.G, c.B, c.A
	}
}
