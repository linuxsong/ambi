package browser

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"testing"

	"github.com/linuxsong/ambi/internal/imagepolicy"
)

func TestPrepareExternalDecodeSupportedFormats(t *testing.T) {
	tests := []struct {
		name   string
		data   []byte
		format imagepolicy.Format
		mime   string
		width  int
		height int
	}{
		{name: "png", data: browserPNG(t, 5, 3), format: imagepolicy.FormatPNG, mime: "image/png", width: 5, height: 3},
		{name: "jpeg", data: browserJPEG(t, 4, 2), format: imagepolicy.FormatJPEG, mime: "image/jpeg", width: 4, height: 2},
		{name: "gif", data: browserGIF(t, 6, 4), format: imagepolicy.FormatGIF, mime: "image/gif", width: 6, height: 4},
		{name: "webp", data: browserWebP(0, 7, 5), format: imagepolicy.FormatWebP, mime: "image/webp", width: 7, height: 5},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			plan, err := prepareExternalDecode(test.data, ExternalDecodeOptions{})
			if err != nil {
				t.Fatalf("prepareExternalDecode: %v", err)
			}
			if plan.format != test.format || plan.mime != test.mime || plan.width != test.width || plan.height != test.height {
				t.Fatalf("plan = format %v mime %q size %dx%d", plan.format, plan.mime, plan.width, plan.height)
			}
			if len(plan.patchOps) != 0 {
				t.Fatalf("plain image patchOps = %+v, want none", plan.patchOps)
			}
		})
	}

	for _, test := range []struct {
		name string
		data []byte
	}{
		{name: "bmp", data: []byte("BM\x00\x00")},
		{name: "tiff", data: []byte("II\x2a\x00\x08\x00\x00\x00")},
	} {
		t.Run(test.name+"_fallback", func(t *testing.T) {
			_, err := prepareExternalDecode(test.data, ExternalDecodeOptions{})
			if !errors.Is(err, ErrFallbackCPU) {
				t.Fatalf("err = %v, want ErrFallbackCPU", err)
			}
		})
	}
}

func TestPrepareExternalDecodeRejectsInputs(t *testing.T) {
	animated := browserWebP(0x02, 2, 2)
	animatedByChunk := browserWebP(0, 2, 2, browserWebPChunk("ANIM", make([]byte, 6)))
	tests := []struct {
		name string
		data []byte
		want error
	}{
		{name: "empty", data: nil, want: image.ErrFormat},
		{name: "animated_webp_flag", data: animated, want: image.ErrFormat},
		{name: "animated_webp_chunk", data: animatedByChunk, want: image.ErrFormat},
		{name: "avif", data: []byte("\x00\x00\x00\x1cftypavif\x00\x00\x00\x00avif"), want: image.ErrFormat},
		{name: "heic", data: []byte("\x00\x00\x00\x18ftypheic\x00\x00\x00\x00mif1"), want: image.ErrFormat},
		{name: "unknown", data: []byte("not an image"), want: image.ErrFormat},
		{name: "too_wide", data: browserWebP(0, imagepolicy.MaxImageDimension+1, 1), want: imagepolicy.ErrImageTooLarge},
		{name: "too_many_pixels", data: browserWebP(0, 8001, 4000), want: imagepolicy.ErrImageTooLarge},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := prepareExternalDecode(test.data, ExternalDecodeOptions{})
			if !errors.Is(err, test.want) {
				t.Fatalf("err = %v, want %v", err, test.want)
			}
			if errors.Is(err, ErrFallbackCPU) {
				t.Fatalf("rejected input unexpectedly requested CPU fallback: %v", err)
			}
		})
	}

	oversized := make([]byte, imagepolicy.MaxEncodedBytes+1)
	if _, err := prepareExternalDecode(oversized, ExternalDecodeOptions{}); !errors.Is(err, imagepolicy.ErrImageTooLarge) {
		t.Fatalf("oversized encoded input err = %v", err)
	}
}

func TestPrepareExternalDecodeOrientationAndPatches(t *testing.T) {
	jpegOriented := browserJPEGWithEXIF(t, 6)
	for _, test := range []struct {
		name     string
		opts     ExternalDecodeOptions
		wantOps  bool
		validate bool
	}{
		{name: "jpeg_preserve_orientation", opts: ExternalDecodeOptions{}, wantOps: false},
		{name: "jpeg_neutralize_orientation", opts: ExternalDecodeOptions{IgnoreOrientation: true}, wantOps: true, validate: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			plan, err := prepareExternalDecode(jpegOriented, test.opts)
			if err != nil {
				t.Fatalf("prepareExternalDecode: %v", err)
			}
			if (len(plan.patchOps) > 0) != test.wantOps {
				t.Fatalf("patchOps = %+v, wantOps=%v", plan.patchOps, test.wantOps)
			}
			if test.validate {
				assertBrowserPatchMatchesPolicy(t, jpegOriented, plan.patchOps)
			}
		})
	}

	pngOriented := browserPNGWithEXIF(t)
	for _, ignore := range []bool{false, true} {
		plan, err := prepareExternalDecode(pngOriented, ExternalDecodeOptions{IgnoreOrientation: ignore})
		if err != nil || len(plan.patchOps) != 1 {
			t.Fatalf("PNG IgnoreOrientation=%v plan = (%+v, %v), want one patch", ignore, plan, err)
		}
		assertBrowserPatchMatchesPolicy(t, pngOriented, plan.patchOps)
	}

	webpOriented := browserWebP(0x08, 7, 5, browserWebPChunk("EXIF", []byte{1, 2, 3}))
	plan, err := prepareExternalDecode(webpOriented, ExternalDecodeOptions{})
	if err != nil {
		t.Fatalf("WebP prepareExternalDecode: %v", err)
	}
	if len(plan.patchOps) != 3 {
		t.Fatalf("WebP patchOps = %+v, want RIFF size, flags, and EXIF deletion", plan.patchOps)
	}
	assertBrowserPatchMatchesPolicy(t, webpOriented, plan.patchOps)

	gifData := browserGIF(t, 3, 2)
	plan, err = prepareExternalDecode(gifData, ExternalDecodeOptions{IgnoreOrientation: true})
	if err != nil || len(plan.patchOps) != 0 {
		t.Fatalf("GIF plan = (%+v, %v), want empty patch", plan, err)
	}
}

func TestPrepareExternalDecodeMalformedEXIFFallsBack(t *testing.T) {
	data := browserJPEGWithEXIF(t, 6)
	// APP1 starts after SOI and its four-byte marker/length prefix. The TIFF
	// signature begins after the six-byte Exif identifier.
	copy(data[12:16], "BAD!")
	for _, ignore := range []bool{false, true} {
		_, err := prepareExternalDecode(data, ExternalDecodeOptions{IgnoreOrientation: ignore})
		if !errors.Is(err, ErrFallbackCPU) || !errors.Is(err, imagepolicy.ErrMalformedContainer) {
			t.Fatalf("IgnoreOrientation=%v err = %v, want fallback wrapping malformed container", ignore, err)
		}
	}
}

func TestExternalDecodeDimensionVerification(t *testing.T) {
	jpegData := browserJPEG(t, 4, 2)
	jpegPlan, err := prepareExternalDecode(jpegData, ExternalDecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := jpegPlan.validateDecodedDimensions(4, 2); err != nil {
		t.Fatalf("JPEG normal dimensions: %v", err)
	}
	if err := jpegPlan.validateDecodedDimensions(2, 4); !errors.Is(err, image.ErrFormat) {
		t.Fatalf("unoriented JPEG swapped dimensions err = %v", err)
	}
	if err := jpegPlan.validateDecodedDimensions(3, 4); !errors.Is(err, image.ErrFormat) {
		t.Fatalf("JPEG mismatch err = %v", err)
	}
	rotatedPlan, err := prepareExternalDecode(browserJPEGWithEXIF(t, 6), ExternalDecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := rotatedPlan.validateDecodedDimensions(2, 4); err != nil {
		t.Fatalf("rotated JPEG swapped dimensions: %v", err)
	}
	// A browser that ignored the rotation must not be accepted silently.
	err = rotatedPlan.validateDecodedDimensions(4, 2)
	if !errors.Is(err, ErrFallbackCPU) || !errors.Is(err, image.ErrFormat) {
		t.Fatalf("rotated JPEG unswapped dimensions err = %v, want CPU fallback wrapping ErrFormat", err)
	}
	mirroredPlan, err := prepareExternalDecode(browserJPEGWithEXIF(t, 2), ExternalDecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := mirroredPlan.validateDecodedDimensions(2, 4); !errors.Is(err, image.ErrFormat) {
		t.Fatalf("mirrored JPEG swapped dimensions err = %v", err)
	}

	neutralPlan, err := prepareExternalDecode(jpegData, ExternalDecodeOptions{IgnoreOrientation: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := neutralPlan.validateDecodedDimensions(2, 4); !errors.Is(err, image.ErrFormat) {
		t.Fatalf("neutralized JPEG swapped dimensions err = %v", err)
	}
	if err := neutralPlan.validateDecodedDimensions(4, 2); err != nil {
		t.Fatalf("neutralized JPEG normal dimensions: %v", err)
	}

	pngPlan, err := prepareExternalDecode(browserPNG(t, 4, 2), ExternalDecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := pngPlan.validateDecodedDimensions(2, 4); !errors.Is(err, image.ErrFormat) {
		t.Fatalf("PNG swapped dimensions err = %v", err)
	}
}

func assertBrowserPatchMatchesPolicy(t *testing.T, src []byte, ops []PatchOp) {
	t.Helper()
	policyPlan, err := imagepolicy.PlanNeutralizeOrientation(src)
	if err != nil {
		t.Fatalf("PlanNeutralizeOrientation: %v", err)
	}
	want, err := imagepolicy.Apply(src, policyPlan)
	if err != nil {
		t.Fatalf("imagepolicy.Apply: %v", err)
	}
	got := make([]byte, 0, len(src))
	sourcePos := uint32(0)
	for _, op := range ops {
		got = append(got, src[sourcePos:op.Start]...)
		got = append(got, op.Replacement...)
		sourcePos = op.End
	}
	got = append(got, src[sourcePos:]...)
	if !bytes.Equal(got, want) {
		t.Fatalf("patched bytes differ from imagepolicy.Apply\ngot  %x\nwant %x", got, want)
	}
}

func browserPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, width, height))); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func browserJPEG(t *testing.T, width, height int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, width, height)), nil); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}
	return buf.Bytes()
}

func browserGIF(t *testing.T, width, height int) []byte {
	t.Helper()
	img := image.NewPaletted(image.Rect(0, 0, width, height), color.Palette{color.Black, color.White})
	var buf bytes.Buffer
	if err := gif.Encode(&buf, img, nil); err != nil {
		t.Fatalf("gif.Encode: %v", err)
	}
	return buf.Bytes()
}

func browserJPEGWithEXIF(t *testing.T, orientation uint16) []byte {
	t.Helper()
	base := browserJPEG(t, 4, 2)
	tiff := make([]byte, 26)
	copy(tiff, "II\x2a\x00")
	binary.LittleEndian.PutUint32(tiff[4:8], 8)
	binary.LittleEndian.PutUint16(tiff[8:10], 1)
	binary.LittleEndian.PutUint16(tiff[10:12], 0x0112)
	binary.LittleEndian.PutUint16(tiff[12:14], 3)
	binary.LittleEndian.PutUint32(tiff[14:18], 1)
	binary.LittleEndian.PutUint16(tiff[18:20], orientation)
	payload := append([]byte("Exif\x00\x00"), tiff...)
	segment := []byte{0xff, 0xe1, 0, 0}
	binary.BigEndian.PutUint16(segment[2:4], uint16(len(payload)+2))
	segment = append(segment, payload...)
	out := make([]byte, 0, len(base)+len(segment))
	out = append(out, base[:2]...)
	out = append(out, segment...)
	out = append(out, base[2:]...)
	return out
}

func browserPNGWithEXIF(t *testing.T) []byte {
	t.Helper()
	base := browserPNG(t, 4, 2)
	payload := []byte("II\x2a\x00\x08\x00\x00\x00")
	chunk := make([]byte, 12+len(payload))
	binary.BigEndian.PutUint32(chunk[:4], uint32(len(payload)))
	copy(chunk[4:8], "eXIf")
	copy(chunk[8:], payload)
	binary.BigEndian.PutUint32(chunk[8+len(payload):], crc32.ChecksumIEEE(chunk[4:8+len(payload)]))
	out := append([]byte(nil), base[:len(base)-12]...)
	out = append(out, chunk...)
	out = append(out, base[len(base)-12:]...)
	return out
}

func browserWebP(flags byte, width, height int, extraChunks ...[]byte) []byte {
	vp8x := make([]byte, 10)
	vp8x[0] = flags
	putUint24(vp8x[4:7], width-1)
	putUint24(vp8x[7:10], height-1)
	vp8 := make([]byte, 10)
	vp8[3], vp8[4], vp8[5] = 0x9d, 0x01, 0x2a
	binary.LittleEndian.PutUint16(vp8[6:8], 1)
	binary.LittleEndian.PutUint16(vp8[8:10], 1)
	chunks := [][]byte{browserWebPChunk("VP8X", vp8x), browserWebPChunk("VP8 ", vp8)}
	chunks = append(chunks, extraChunks...)
	size := 4
	for _, chunk := range chunks {
		size += len(chunk)
	}
	out := make([]byte, 12, 8+size)
	copy(out, "RIFF")
	binary.LittleEndian.PutUint32(out[4:8], uint32(size))
	copy(out[8:12], "WEBP")
	for _, chunk := range chunks {
		out = append(out, chunk...)
	}
	return out
}

func browserWebPChunk(kind string, payload []byte) []byte {
	chunk := make([]byte, 8+len(payload)+len(payload)%2)
	copy(chunk, kind)
	binary.LittleEndian.PutUint32(chunk[4:8], uint32(len(payload)))
	copy(chunk[8:], payload)
	return chunk
}

func putUint24(dst []byte, value int) {
	dst[0] = byte(value)
	dst[1] = byte(value >> 8)
	dst[2] = byte(value >> 16)
}

func TestPrepareExternalDecodeMalformedHeaderFallsBack(t *testing.T) {
	for name, data := range map[string][]byte{
		"webp_truncated_header": []byte("RIFF\x00\x00\x00\x00WEBPVP8 "),
		"webp_small_riff_size":  []byte("RIFF\x04\x00\x00\x00WEBPVP8 \x10\x00\x00\x00"),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := prepareExternalDecode(data, ExternalDecodeOptions{})
			if !errors.Is(err, ErrFallbackCPU) {
				t.Fatalf("err = %v, want ErrFallbackCPU", err)
			}
		})
	}
}

func TestPrepareExternalDecodeOrientationFlags(t *testing.T) {
	for _, test := range []struct {
		orientation                        uint16
		opts                               ExternalDecodeOptions
		preserve, allowSwapped, requireSwp bool
	}{
		{orientation: 1},
		{orientation: 2, preserve: true},
		{orientation: 4, preserve: true},
		{orientation: 5, preserve: true, allowSwapped: true, requireSwp: true},
		{orientation: 6, preserve: true, allowSwapped: true, requireSwp: true},
		{orientation: 8, preserve: true, allowSwapped: true, requireSwp: true},
		{orientation: 6, opts: ExternalDecodeOptions{IgnoreOrientation: true}},
	} {
		plan, err := prepareExternalDecode(browserJPEGWithEXIF(t, test.orientation), test.opts)
		if err != nil {
			t.Fatalf("orientation %d: %v", test.orientation, err)
		}
		if plan.preserveOrientation != test.preserve || plan.allowSwapped != test.allowSwapped || plan.requireSwapped != test.requireSwp {
			t.Errorf("orientation %d ignore=%v: preserve=%v allow=%v require=%v, want %v/%v/%v", test.orientation, test.opts.IgnoreOrientation,
				plan.preserveOrientation, plan.allowSwapped, plan.requireSwapped, test.preserve, test.allowSwapped, test.requireSwp)
		}
	}
	for _, data := range [][]byte{browserPNGWithEXIF(t), browserJPEG(t, 6, 3)} {
		plan, err := prepareExternalDecode(data, ExternalDecodeOptions{})
		if err != nil || plan.preserveOrientation || plan.requireSwapped {
			t.Fatalf("plain plan = (%+v, %v)", plan, err)
		}
	}
}

func TestExternalDecodeDimensionsMixedOrientations(t *testing.T) {
	// Two EXIF segments disagree (6 = rotate, 2 = mirror): either size is plausible.
	plan := externalDecodePlan{width: 4, height: 2, allowSwapped: true}
	if err := plan.validateDecodedDimensions(4, 2); err != nil {
		t.Fatal(err)
	}
	if err := plan.validateDecodedDimensions(2, 4); err != nil {
		t.Fatal(err)
	}
	// Square images are unambiguous whichever way the rotation is judged.
	square := externalDecodePlan{width: 3, height: 3, allowSwapped: true, requireSwapped: true}
	if err := square.validateDecodedDimensions(3, 3); err != nil {
		t.Fatal(err)
	}
}
