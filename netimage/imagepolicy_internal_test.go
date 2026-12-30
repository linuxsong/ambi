package netimage

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"testing"

	"golang.org/x/image/webp"

	"github.com/linuxsong/ambi/internal/imagepolicy"
)

func wrapWebPChunks(chunks ...[]byte) []byte {
	bodyLen := 4 // "WEBP"
	for _, ch := range chunks {
		bodyLen += len(ch)
	}
	out := make([]byte, 0, 8+bodyLen)
	out = append(out, "RIFF"...)
	var u32 [4]byte
	binary.LittleEndian.PutUint32(u32[:], uint32(bodyLen))
	out = append(out, u32[:]...)
	out = append(out, "WEBP"...)
	for _, ch := range chunks {
		out = append(out, ch...)
	}
	return out
}

func makeWebPTestChunk(fourCC string, payload []byte) []byte {
	pad := len(payload) & 1
	out := make([]byte, 8+len(payload)+pad)
	copy(out[0:4], fourCC)
	binary.LittleEndian.PutUint32(out[4:8], uint32(len(payload)))
	copy(out[8:8+len(payload)], payload)
	return out
}

func makeVP8XTestChunk(flags byte, w, h int) []byte {
	var payload [10]byte
	payload[0] = flags
	w1, h1 := uint32(w-1), uint32(h-1)
	payload[4], payload[5], payload[6] = byte(w1), byte(w1>>8), byte(w1>>16)
	payload[7], payload[8], payload[9] = byte(h1), byte(h1>>8), byte(h1>>16)
	return makeWebPTestChunk("VP8X", payload[:])
}

func TestImagePolicyWebPStripDecodesWithXImage(t *testing.T) {
	vp8lChunk := minimalStaticWebP1x1()[12:]
	wantPx := color.RGBA{R: 0x11, G: 0x22, B: 0x33, A: 0xff}

	// Build real decodable VP8X WebPs with EXIF before and after VP8L, odd/even EXIF,
	// ICCP/XMP metadata flags preserved, and dirty EXIF flag without chunk.
	cases := []struct {
		name      string
		data      []byte
		wantFlags byte
	}{
		{
			name:      "simple_vp8l_passthrough",
			data:      minimalStaticWebP1x1(),
			wantFlags: 0,
		},
		{
			name: "vp8x_multi_exif_odd_and_even_with_iccp_xmp",
			data: wrapWebPChunks(
				makeVP8XTestChunk(0x20|0x08|0x04, 1, 1),
				makeWebPTestChunk("ICCP", []byte{0x01, 0x02, 0x03, 0x04}),
				makeWebPTestChunk("EXIF", []byte{0x49, 0x49, 0x2a}), // odd size -> 1B 0x00 pad
				vp8lChunk,
				makeWebPTestChunk("EXIF", []byte("Exif\x00\x00\x00\x00")), // even size
				makeWebPTestChunk("XMP ", []byte("<x/>")),
			),
			wantFlags: 0x20 | 0x04,
		},
		{
			name: "vp8x_dirty_exif_flag_without_chunk",
			data: wrapWebPChunks(
				makeVP8XTestChunk(0x08|0x04, 1, 1),
				vp8lChunk,
				makeWebPTestChunk("XMP ", []byte("<x/>")),
			),
			wantFlags: 0x04,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if fmtName, ok := sniffSupportedImageFormat(tc.data); !ok || fmtName != "webp" {
				t.Fatalf("sniffSupportedImageFormat = (%q, %v), want (webp, true)", fmtName, ok)
			}
			plan, err := imagepolicy.PlanNeutralizeOrientation(tc.data)
			if err != nil {
				t.Fatalf("PlanNeutralizeOrientation err = %v", err)
			}
			out, err := imagepolicy.Apply(tc.data, plan)
			if err != nil {
				t.Fatalf("Apply err = %v", err)
			}
			if bytes.Contains(out, []byte("EXIF")) {
				t.Fatal("patched WebP still contains EXIF chunk")
			}
			if string(tc.data[12:16]) == "VP8X" && out[20] != tc.wantFlags {
				t.Fatalf("patched VP8X flags = 0x%02x, want 0x%02x", out[20], tc.wantFlags)
			}
			img, err := webp.Decode(bytes.NewReader(out))
			if err != nil {
				t.Fatalf("webp.Decode(patched) err = %v", err)
			}
			gotPx := color.RGBAModel.Convert(img.At(0, 0)).(color.RGBA)
			if gotPx != wantPx {
				t.Fatalf("decoded pixel = %+v, want %+v", gotPx, wantPx)
			}
		})
	}
}

func TestImagePolicyJPEGNeutralizeWithNetimageEXIF(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 3, 2))
	src.SetRGBA(0, 0, color.RGBA{R: 255, A: 255})
	src.SetRGBA(2, 0, color.RGBA{G: 255, A: 255})
	src.SetRGBA(0, 1, color.RGBA{B: 255, A: 255})
	src.SetRGBA(2, 1, color.RGBA{R: 255, G: 255, A: 255})
	var raw bytes.Buffer
	if err := jpeg.Encode(&raw, src, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}
	ctx := t.Context()
	for _, le := range []bool{true, false} {
		for orient := uint16(1); orient <= 8; orient++ {
			withEXIF := injectJPEGEXIFOrientation(raw.Bytes(), le, orient)
			plan, err := imagepolicy.PlanNeutralizeOrientation(withEXIF)
			if err != nil {
				t.Fatalf("le=%v orient=%d PlanNeutralizeOrientation err = %v", le, orient, err)
			}
			patched, err := imagepolicy.Apply(withEXIF, plan)
			if err != nil {
				t.Fatalf("le=%v orient=%d Apply err = %v", le, orient, err)
			}
			if got := jpegOrientation(patched); got != 1 {
				t.Fatalf("le=%v orient=%d jpegOrientation(patched) = %d, want 1", le, orient, got)
			}
			gotDecoded, err := decodeImageBytes(ctx, patched, false)
			if err != nil {
				t.Fatalf("le=%v orient=%d decodeImageBytes(patched) err = %v", le, orient, err)
			}
			wantDecoded, err := decodeImageBytes(ctx, withEXIF, true)
			if err != nil {
				t.Fatalf("le=%v orient=%d decodeImageBytes(orig, ignore) err = %v", le, orient, err)
			}
			if gotDecoded.Rect != wantDecoded.Rect || !bytes.Equal(gotDecoded.Pix, wantDecoded.Pix) {
				t.Fatalf("le=%v orient=%d decoded mismatch: rect %v vs %v", le, orient, gotDecoded.Rect, wantDecoded.Rect)
			}
		}
	}
}
