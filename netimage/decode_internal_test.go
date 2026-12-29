package netimage

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"strings"
	"testing"

	"golang.org/x/image/bmp"
	"golang.org/x/image/tiff"
)

type chunkedReader struct {
	data  []byte
	off   int
	chunk int
	reads int
}

func (r *chunkedReader) Read(p []byte) (int, error) {
	r.reads++
	if r.off >= len(r.data) {
		return 0, io.EOF
	}
	lim := min(len(p), r.chunk)
	n := copy(p[:lim], r.data[r.off:])
	r.off += n
	return n, nil
}

type zeroReadsReader struct {
	prefix []byte
	sent   bool
}

func (r *zeroReadsReader) Read(p []byte) (int, error) {
	if !r.sent && len(r.prefix) > 0 {
		r.sent = true
		return copy(p, r.prefix), nil
	}
	return 0, nil
}

type syntheticPNGBuilder struct {
	buf bytes.Buffer
}

func (b *syntheticPNGBuilder) writeChunk(typ string, payload []byte) {
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(payload)))
	b.buf.Write(lenBuf[:])
	b.buf.WriteString(typ)
	b.buf.Write(payload)
	crc := crc32.NewIEEE()
	_, _ = crc.Write([]byte(typ))
	_, _ = crc.Write(payload)
	var crcBuf [4]byte
	binary.BigEndian.PutUint32(crcBuf[:], crc.Sum32())
	b.buf.Write(crcBuf[:])
}

func makeSyntheticPNGHeader(w, h uint32, bitDepth, colorType, interlace byte, trns []byte) []byte {
	var b syntheticPNGBuilder
	b.buf.WriteString("\x89PNG\r\n\x1a\n")
	var ihdr [13]byte
	binary.BigEndian.PutUint32(ihdr[0:4], w)
	binary.BigEndian.PutUint32(ihdr[4:8], h)
	ihdr[8] = bitDepth
	ihdr[9] = colorType
	ihdr[12] = interlace
	b.writeChunk("IHDR", ihdr[:])
	if trns != nil {
		b.writeChunk("tRNS", trns)
	}
	b.writeChunk("IDAT", []byte{0x78, 0x9c, 0x03, 0x00, 0x00, 0x00, 0x00, 0x01})
	b.writeChunk("IEND", nil)
	return b.buf.Bytes()
}

type tiffIFDEntry struct {
	tag   uint16
	dt    uint16
	count uint32
	val   uint32
	extra []byte
}

func buildSyntheticTIFF(le bool, entries []tiffIFDEntry) []byte {
	var bo binary.ByteOrder = binary.LittleEndian
	hdr := "II\x2a\x00"
	if !le {
		bo = binary.BigEndian
		hdr = "MM\x00\x2a"
	}
	var out bytes.Buffer
	out.WriteString(hdr)
	var u32 [4]byte
	bo.PutUint32(u32[:], 8)
	out.Write(u32[:])

	var u16 [2]byte
	bo.PutUint16(u16[:], uint16(len(entries)))
	out.Write(u16[:])

	extraStart := 8 + 2 + len(entries)*12 + 4
	var extraBuf bytes.Buffer
	for _, e := range entries {
		var raw [12]byte
		bo.PutUint16(raw[0:2], e.tag)
		bo.PutUint16(raw[2:4], e.dt)
		bo.PutUint32(raw[4:8], e.count)
		if len(e.extra) > 0 {
			off := uint32(extraStart + extraBuf.Len())
			bo.PutUint32(raw[8:12], off)
			extraBuf.Write(e.extra)
		} else {
			if e.dt == 3 && e.count == 1 {
				bo.PutUint16(raw[8:10], uint16(e.val))
			} else {
				bo.PutUint32(raw[8:12], e.val)
			}
		}
		out.Write(raw[:])
	}
	out.Write([]byte{0, 0, 0, 0}) // next IFD = 0
	out.Write(extraBuf.Bytes())
	return out.Bytes()
}

func makeShortsBytes(le bool, vals ...uint16) []byte {
	var bo binary.ByteOrder = binary.LittleEndian
	if !le {
		bo = binary.BigEndian
	}
	out := make([]byte, len(vals)*2)
	for i, v := range vals {
		bo.PutUint16(out[2*i:2*i+2], v)
	}
	return out
}

// minimalStaticWebP1x1 returns a valid 1x1 lossless VP8L static WebP encoding
// RGBA(0x11, 0x22, 0x33, 0xff).
func minimalStaticWebP1x1() []byte {
	// VP8L bitstream:
	// signature: 0x2f
	// 14-bit width-1=0, 14-bit height-1=0, 1-bit alpha=1, 3-bit version=0 -> 0x10000000
	// transform=0, color_cache=0, meta_prefix=0 (3 bits of 0)
	// 5 single-symbol simple Huffman codes (each: is_simple=1, num_symbols-1=0, is_first_8bits=1, 8-bit sym):
	//   G = 0x22, R = 0x11, B = 0x33, A = 0xff, dist = 0x00
	// 1 pixel requires 0 bits since every tree has 1 symbol!
	var bits []byte
	var cur uint64
	var nbits uint
	push := func(val uint64, n uint) {
		cur |= val << nbits
		nbits += n
		for nbits >= 8 {
			bits = append(bits, byte(cur&0xff))
			cur >>= 8
			nbits -= 8
		}
	}
	push(0x2f, 8)
	push(0, 14) // width-1 = 0 -> 1
	push(0, 14) // height-1 = 0 -> 1
	push(1, 1)  // alpha_is_used = 1
	push(0, 3)  // version = 0
	push(0, 1)  // no transforms
	push(0, 1)  // no color cache
	push(0, 1)  // no meta prefix
	for _, sym := range []uint64{0x22, 0x11, 0x33, 0xff, 0x00} {
		push(1, 1)   // simple code
		push(0, 1)   // 1 symbol
		push(1, 1)   // 8-bit symbol
		push(sym, 8) // symbol value
	}
	if nbits > 0 {
		bits = append(bits, byte(cur&0xff))
	}
	if len(bits)%2 == 1 {
		bits = append(bits, 0)
	}
	var out bytes.Buffer
	out.WriteString("RIFF")
	var u32 [4]byte
	binary.LittleEndian.PutUint32(u32[:], uint32(4+8+len(bits)))
	out.Write(u32[:])
	out.WriteString("WEBP")
	out.WriteString("VP8L")
	binary.LittleEndian.PutUint32(u32[:], uint32(len(bits)))
	out.Write(u32[:])
	out.Write(bits)
	return out.Bytes()
}

func makeValidPNG(t *testing.T, w, h int, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode err = %v", err)
	}
	return buf.Bytes()
}

func TestReadBoundedImageStreamLimitsAndSniff(t *testing.T) {
	ctx := t.Context()

	// ContentLength > 32 MiB rejects immediately without reading.
	if _, err := readBoundedImageStream(ctx, bytes.NewReader(nil), maxEncodedBytes+1); !errors.Is(err, ErrImageTooLarge) {
		t.Fatalf("contentLength > 32MiB err = %v, want ErrImageTooLarge", err)
	}

	// 21B early sniff rejects HTML/SVG/AVIF/animated WebP without draining body.
	nonImagePayloads := [][]byte{
		append([]byte("<html>not an image</html>"), bytes.Repeat([]byte("a"), 1024)...),
		append([]byte("<svg xmlns='http://www.w3.org/2000/svg'></svg>"), bytes.Repeat([]byte("b"), 1024)...),
		// Animated WebP (VP8X with animation flag 0x02 at byte 20).
		append([]byte{'R', 'I', 'F', 'F', 0x20, 0, 0, 0, 'W', 'E', 'B', 'P', 'V', 'P', '8', 'X', 10, 0, 0, 0, 0x02}, bytes.Repeat([]byte("c"), 1024)...),
		// Short VP8X (< 21B).
		[]byte{'R', 'I', 'F', 'F', 0x10, 0, 0, 0, 'W', 'E', 'B', 'P', 'V', 'P', '8', 'X', 10, 0},
	}
	for i, payload := range nonImagePayloads {
		cr := &chunkedReader{data: payload, chunk: 64}
		if _, err := readBoundedImageStream(ctx, cr, int64(len(payload))); !errors.Is(err, image.ErrFormat) {
			t.Fatalf("case %d err = %v, want image.ErrFormat", i, err)
		}
		if cr.off > sniffHeaderBytes {
			t.Fatalf("case %d read %d bytes, expected early stop at <= %d", i, cr.off, sniffHeaderBytes)
		}
	}

	// Static VP8X (animation bit 0x02 clear) passes sniffer.
	vp8xStatic := []byte{'R', 'I', 'F', 'F', 0x20, 0, 0, 0, 'W', 'E', 'B', 'P', 'V', 'P', '8', 'X', 10, 0, 0, 0, 0x10}
	if fmtName, ok := sniffSupportedImageFormat(vp8xStatic); !ok || fmtName != "webp" {
		t.Fatalf("static VP8X sniff = (%q, %v), want (webp, true)", fmtName, ok)
	}

	// 2-byte JPEG SOI (FF D8) passes sniffer per ADR-045 and fails in jpeg decoder (not sniffer).
	truncJPEG := []byte{0xff, 0xd8}
	if fmtName, ok := sniffSupportedImageFormat(truncJPEG); !ok || fmtName != "jpeg" {
		t.Fatalf("2-byte JPEG SOI sniff = (%q, %v), want (jpeg, true)", fmtName, ok)
	}
	gotTruncJPEG, err := readBoundedImageStream(ctx, bytes.NewReader(truncJPEG), int64(len(truncJPEG)))
	if err != nil || !bytes.Equal(gotTruncJPEG, truncJPEG) {
		t.Fatalf("readBoundedImageStream(FF D8) = (%x, %v), want (ffd8, nil)", gotTruncJPEG, err)
	}
	if _, err := decodeImageBytes(ctx, gotTruncJPEG, false); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("decodeImageBytes(FF D8) err = %v, want io.ErrUnexpectedEOF (decoder error, not image.ErrFormat)", err)
	}

	// Initial allocation cap at 512 KiB even if ContentLength claims 30 MiB.
	smallPNG := makeValidPNG(t, 2, 2, color.RGBA{R: 1, G: 2, B: 3, A: 255})
	gotSmall, err := readBoundedImageStream(ctx, bytes.NewReader(smallPNG), 30<<20)
	if err != nil {
		t.Fatalf("small PNG read err = %v", err)
	}
	if cap(gotSmall) > initialReadCap {
		t.Fatalf("cap(gotSmall) = %d, want <= %d", cap(gotSmall), initialReadCap)
	}

	// 100 consecutive empty reads return io.ErrNoProgress (both prefix and body and probe stages).
	if _, err := readBoundedImageStream(ctx, &zeroReadsReader{}, -1); !errors.Is(err, io.ErrNoProgress) {
		t.Fatalf("prefix empty reads err = %v, want io.ErrNoProgress", err)
	}
	if _, err := readBoundedImageStream(ctx, &zeroReadsReader{prefix: append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 13)...)}, -1); !errors.Is(err, io.ErrNoProgress) {
		t.Fatalf("body empty reads err = %v, want io.ErrNoProgress", err)
	}

	// Exact 32 MiB succeeds with cap <= 32 MiB; 32 MiB + 1 B fails via probe with ErrImageTooLarge.
	exact32 := make([]byte, maxEncodedBytes)
	copy(exact32, "\x89PNG\r\n\x1a\n")
	got32, err := readBoundedImageStream(ctx, bytes.NewReader(exact32), -1)
	if err != nil {
		t.Fatalf("exact 32 MiB err = %v", err)
	}
	if len(got32) != maxEncodedBytes || cap(got32) > maxEncodedBytes {
		t.Fatalf("exact 32 MiB len=%d cap=%d, want len==%d cap<=%d", len(got32), cap(got32), maxEncodedBytes, maxEncodedBytes)
	}

	over32 := io.MultiReader(bytes.NewReader(exact32), bytes.NewReader([]byte{0x42}))
	if _, err := readBoundedImageStream(ctx, over32, -1); !errors.Is(err, ErrImageTooLarge) {
		t.Fatalf("32 MiB + 1 B err = %v, want ErrImageTooLarge", err)
	}

	probeEmpty := io.MultiReader(bytes.NewReader(exact32), &zeroReadsReader{})
	if _, err := readBoundedImageStream(ctx, probeEmpty, -1); !errors.Is(err, io.ErrNoProgress) {
		t.Fatalf("probe empty reads err = %v, want io.ErrNoProgress", err)
	}

	// Canceled context exits immediately.
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := readBoundedImageStream(cctx, bytes.NewReader(smallPNG), int64(len(smallPNG))); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled read err = %v, want context.Canceled", err)
	}
}

func TestParseTIFFFirstIFDBudgetInfoAndBombs(t *testing.T) {
	// 1. Error classification matrix: malformed -> FormatError, unsupported -> UnsupportedError, limits -> ErrImageTooLarge.
	var fmtErr tiff.FormatError
	var unsupErr tiff.UnsupportedError

	// Bad magic & truncated IFD & unsorted tags & zero-size & tile < 8 & malicious tile -> tiff.FormatError.
	badMagic := []byte("NOTATIFF")
	if _, err := parseTIFFFirstIFDBudgetInfo(badMagic); !errors.As(err, &fmtErr) || errors.Is(err, ErrImageTooLarge) {
		t.Fatalf("bad magic err = %v, want tiff.FormatError", err)
	}
	oobIFD := []byte{'I', 'I', 0x2a, 0x00, 0xff, 0xff, 0, 0}
	if _, err := parseTIFFFirstIFDBudgetInfo(oobIFD); !errors.As(err, &fmtErr) {
		t.Fatalf("oob IFD err = %v, want tiff.FormatError", err)
	}
	unsortedTags := buildSyntheticTIFF(true, []tiffIFDEntry{
		{tag: tiffTagImageLength, dt: 4, count: 1, val: 16},
		{tag: tiffTagImageWidth, dt: 4, count: 1, val: 16},
	})
	if _, err := parseTIFFFirstIFDBudgetInfo(unsortedTags); !errors.As(err, &fmtErr) {
		t.Fatalf("unsorted tags err = %v, want tiff.FormatError", err)
	}
	smallTile := buildSyntheticTIFF(true, []tiffIFDEntry{
		{tag: tiffTagImageWidth, dt: 4, count: 1, val: 64},
		{tag: tiffTagImageLength, dt: 4, count: 1, val: 64},
		{tag: tiffTagBitsPerSample, dt: 3, count: 1, val: 8},
		{tag: tiffTagCompression, dt: 3, count: 1, val: tiffCompNone},
		{tag: tiffTagPhotometricInterpretation, dt: 3, count: 1, val: tiffPhotoBlackIsZero},
		{tag: tiffTagTileWidth, dt: 4, count: 1, val: 4},
		{tag: tiffTagTileLength, dt: 4, count: 1, val: 4},
	})
	if _, err := parseTIFFFirstIFDBudgetInfo(smallTile); !errors.As(err, &fmtErr) {
		t.Fatalf("tile < 8 err = %v, want tiff.FormatError", err)
	}
	maliciousTile := buildSyntheticTIFF(true, []tiffIFDEntry{
		{tag: tiffTagImageWidth, dt: 4, count: 1, val: 64},
		{tag: tiffTagImageLength, dt: 4, count: 1, val: 64},
		{tag: tiffTagBitsPerSample, dt: 3, count: 1, val: 8},
		{tag: tiffTagCompression, dt: 3, count: 1, val: tiffCompDeflate},
		{tag: tiffTagPhotometricInterpretation, dt: 3, count: 1, val: tiffPhotoBlackIsZero},
		{tag: tiffTagTileWidth, dt: 4, count: 1, val: 2048},
		{tag: tiffTagTileLength, dt: 4, count: 1, val: 2048},
	})
	if _, err := parseTIFFFirstIFDBudgetInfo(maliciousTile); !errors.As(err, &fmtErr) {
		t.Fatalf("malicious tile err = %v, want tiff.FormatError", err)
	}

	// Unsupported compression (JPEG 7), 32-bit BitsPerSample, unknown photometric -> tiff.UnsupportedError.
	jpegCompTIFF := buildSyntheticTIFF(true, []tiffIFDEntry{
		{tag: tiffTagImageWidth, dt: 4, count: 1, val: 64},
		{tag: tiffTagImageLength, dt: 4, count: 1, val: 64},
		{tag: tiffTagBitsPerSample, dt: 3, count: 1, val: 8},
		{tag: tiffTagCompression, dt: 3, count: 1, val: 7},
		{tag: tiffTagPhotometricInterpretation, dt: 3, count: 1, val: tiffPhotoBlackIsZero},
	})
	if _, err := parseTIFFFirstIFDBudgetInfo(jpegCompTIFF); !errors.As(err, &unsupErr) || errors.Is(err, ErrImageTooLarge) {
		t.Fatalf("JPEG compression TIFF err = %v, want tiff.UnsupportedError", err)
	}
	bps32TIFF := buildSyntheticTIFF(true, []tiffIFDEntry{
		{tag: tiffTagImageWidth, dt: 4, count: 1, val: 64},
		{tag: tiffTagImageLength, dt: 4, count: 1, val: 64},
		{tag: tiffTagBitsPerSample, dt: 3, count: 1, val: 32},
		{tag: tiffTagCompression, dt: 3, count: 1, val: tiffCompNone},
		{tag: tiffTagPhotometricInterpretation, dt: 3, count: 1, val: tiffPhotoBlackIsZero},
	})
	if _, err := parseTIFFFirstIFDBudgetInfo(bps32TIFF); !errors.As(err, &unsupErr) {
		t.Fatalf("32-bit TIFF err = %v, want tiff.UnsupportedError", err)
	}
	cmykTIFF := buildSyntheticTIFF(true, []tiffIFDEntry{
		{tag: tiffTagImageWidth, dt: 4, count: 1, val: 64},
		{tag: tiffTagImageLength, dt: 4, count: 1, val: 64},
		{tag: tiffTagBitsPerSample, dt: 3, count: 1, val: 8},
		{tag: tiffTagCompression, dt: 3, count: 1, val: tiffCompNone},
		{tag: tiffTagPhotometricInterpretation, dt: 3, count: 1, val: 5},
	})
	if _, err := parseTIFFFirstIFDBudgetInfo(cmykTIFF); !errors.As(err, &unsupErr) {
		t.Fatalf("CMYK TIFF err = %v, want tiff.UnsupportedError", err)
	}

	// BitsPerSample present with count==0 must return tiff.FormatError (not default 1-bit or ErrImageTooLarge).
	zeroCountBPS := buildSyntheticTIFF(true, []tiffIFDEntry{
		{tag: tiffTagImageWidth, dt: 4, count: 1, val: 64},
		{tag: tiffTagImageLength, dt: 4, count: 1, val: 64},
		{tag: tiffTagBitsPerSample, dt: 3, count: 0, val: 0},
		{tag: tiffTagCompression, dt: 3, count: 1, val: tiffCompNone},
		{tag: tiffTagPhotometricInterpretation, dt: 3, count: 1, val: tiffPhotoBlackIsZero},
	})
	if _, err := parseTIFFFirstIFDBudgetInfo(zeroCountBPS); !errors.As(err, &fmtErr) || errors.Is(err, ErrImageTooLarge) {
		t.Fatalf("count=0 BitsPerSample parse err = %v, want tiff.FormatError", err)
	}
	if _, err := decodeImageBytes(t.Context(), zeroCountBPS, false); !errors.As(err, &fmtErr) || errors.Is(err, ErrImageTooLarge) {
		t.Fatalf("count=0 BitsPerSample decode err = %v, want tiff.FormatError", err)
	}

	// BitsPerSample omitted defaults to 1-bit grayscale per TIFF spec.
	omittedBPS := buildSyntheticTIFF(true, []tiffIFDEntry{
		{tag: tiffTagImageWidth, dt: 4, count: 1, val: 64},
		{tag: tiffTagImageLength, dt: 4, count: 1, val: 64},
		{tag: tiffTagCompression, dt: 3, count: 1, val: tiffCompNone},
		{tag: tiffTagPhotometricInterpretation, dt: 3, count: 1, val: tiffPhotoBlackIsZero},
	})
	if info1, err := parseTIFFFirstIFDBudgetInfo(omittedBPS); err != nil || info1.bpp != 1 {
		t.Fatalf("omitted BitsPerSample = (%+v, %v), want bpp=1", info1, err)
	}

	// 2. Baseline TIFF omitting RowsPerStrip falls back to single strip (blockHeight == height).
	// Exercise big-endian (MM) TIFF header here as well.
	omittedRPS := buildSyntheticTIFF(false, []tiffIFDEntry{
		{tag: tiffTagImageWidth, dt: 4, count: 1, val: 128},
		{tag: tiffTagImageLength, dt: 4, count: 1, val: 96},
		{tag: tiffTagBitsPerSample, dt: 3, count: 1, val: 8},
		{tag: tiffTagCompression, dt: 3, count: 1, val: tiffCompNone},
		{tag: tiffTagPhotometricInterpretation, dt: 3, count: 1, val: tiffPhotoBlackIsZero},
	})
	info, err := parseTIFFFirstIFDBudgetInfo(omittedRPS)
	if err != nil {
		t.Fatalf("omitted RowsPerStrip err = %v", err)
	}
	if info.blockHeight != 96 || info.blocksDown != 1 {
		t.Fatalf("omitted RowsPerStrip geometry = (%d, %d), want (96, 1)", info.blockHeight, info.blocksDown)
	}
	if err := checkTIFFWorksetBudget(omittedRPS); err != nil {
		t.Fatalf("small omitted RowsPerStrip rejected: %v", err)
	}

	// 3. 8-bit RGB Deflate TIFF 8192x3906 tile 2048x2049 with 32 MiB encoded capacity -> 282.43 MiB > 256 MiB.
	tiledBomb := buildSyntheticTIFF(true, []tiffIFDEntry{
		{tag: tiffTagImageWidth, dt: 4, count: 1, val: 8192},
		{tag: tiffTagImageLength, dt: 4, count: 1, val: 3906},
		{tag: tiffTagBitsPerSample, dt: 3, count: 3, extra: makeShortsBytes(true, 8, 8, 8)},
		{tag: tiffTagCompression, dt: 3, count: 1, val: tiffCompDeflate},
		{tag: tiffTagPhotometricInterpretation, dt: 3, count: 1, val: tiffPhotoRGB},
		{tag: tiffTagTileWidth, dt: 4, count: 1, val: 2048},
		{tag: tiffTagTileLength, dt: 4, count: 1, val: 2049},
	})
	tiledWith32MiBCap := make([]byte, len(tiledBomb), maxEncodedBytes)
	copy(tiledWith32MiBCap, tiledBomb)
	if err := checkTIFFWorksetBudget(tiledWith32MiBCap); !errors.Is(err, ErrImageTooLarge) {
		t.Fatalf("8-bit RGB tiled Deflate 8192x3906 err = %v, want ErrImageTooLarge", err)
	}

	// 4. Four single-strip Deflate bombs rejected with 0 pixel allocation.
	bombs := []struct {
		name    string
		entries []tiffIFDEntry
	}{
		{
			name: "gray8_8192x3904",
			entries: []tiffIFDEntry{
				{tag: tiffTagImageWidth, dt: 4, count: 1, val: 8192},
				{tag: tiffTagImageLength, dt: 4, count: 1, val: 3904},
				{tag: tiffTagBitsPerSample, dt: 3, count: 1, val: 8},
				{tag: tiffTagCompression, dt: 3, count: 1, val: tiffCompDeflate},
				{tag: tiffTagPhotometricInterpretation, dt: 3, count: 1, val: tiffPhotoBlackIsZero},
			},
		},
		{
			name: "palette16_4096x4096",
			entries: []tiffIFDEntry{
				{tag: tiffTagImageWidth, dt: 4, count: 1, val: 4096},
				{tag: tiffTagImageLength, dt: 4, count: 1, val: 4096},
				{tag: tiffTagBitsPerSample, dt: 3, count: 1, val: 16},
				{tag: tiffTagCompression, dt: 3, count: 1, val: tiffCompDeflate},
				{tag: tiffTagPhotometricInterpretation, dt: 3, count: 1, val: tiffPhotoPaletted},
			},
		},
		{
			name: "rgba64_4000x3250",
			entries: []tiffIFDEntry{
				{tag: tiffTagImageWidth, dt: 4, count: 1, val: 4000},
				{tag: tiffTagImageLength, dt: 4, count: 1, val: 3250},
				{tag: tiffTagBitsPerSample, dt: 3, count: 4, extra: makeShortsBytes(true, 16, 16, 16, 16)},
				{tag: tiffTagCompression, dt: 3, count: 1, val: tiffCompDeflate},
				{tag: tiffTagPhotometricInterpretation, dt: 3, count: 1, val: tiffPhotoRGB},
				{tag: tiffTagExtraSamples, dt: 3, count: 1, val: 1},
			},
		},
		{
			name: "gray16_8000x4000",
			entries: []tiffIFDEntry{
				{tag: tiffTagImageWidth, dt: 4, count: 1, val: 8000},
				{tag: tiffTagImageLength, dt: 4, count: 1, val: 4000},
				{tag: tiffTagBitsPerSample, dt: 3, count: 1, val: 16},
				{tag: tiffTagCompression, dt: 3, count: 1, val: tiffCompDeflate},
				{tag: tiffTagPhotometricInterpretation, dt: 3, count: 1, val: tiffPhotoBlackIsZero},
			},
		},
	}
	for _, tc := range bombs {
		raw := buildSyntheticTIFF(true, tc.entries)
		if err := checkTIFFWorksetBudget(raw); !errors.Is(err, ErrImageTooLarge) {
			t.Errorf("single-strip Deflate bomb %s err = %v, want ErrImageTooLarge", tc.name, err)
		}
	}

	// 5. High-block-count IFD table span (N = 501,311 -> <= 9.57 MiB).
	ifdSpan, ok := tiffIFDTablesSpan(501_311)
	if !ok || ifdSpan > 10<<20 {
		t.Fatalf("tiffIFDTablesSpan(501311) = (%d, %v), want <= 10 MiB", ifdSpan, ok)
	}

	// Uncompressed large block (>= 10 MiB) and PackBits scratch formulas.
	if scr, ok := tiffBlockScratchBytes(tiffCompNone, 12<<20, 4<<20); !ok || scr < 20<<20 {
		t.Fatalf("cNone >= 10MiB scratch = (%d, %v), want >= 20 MiB", scr, ok)
	}
	if scr, ok := tiffBlockScratchBytes(tiffCompPackBits, 1<<20, 1<<20); !ok || scr <= 4<<20 {
		t.Fatalf("packbits scratch = (%d, %v)", scr, ok)
	}
}

func TestCheckDecodeWorksetBudgetBoundaries(t *testing.T) {
	// Dimension and pixel ceilings: 8192/8193, 32MP/32MP+1.
	if err := checkImageDimensions(8192, 1); err != nil {
		t.Fatalf("8192x1 err = %v", err)
	}
	if err := checkImageDimensions(8193, 1); !errors.Is(err, ErrImageTooLarge) {
		t.Fatalf("8193x1 err = %v, want ErrImageTooLarge", err)
	}
	if err := checkImageDimensions(8000, 4000); err != nil {
		t.Fatalf("8000x4000 (32MP) err = %v", err)
	}
	if err := checkImageDimensions(8001, 4000); !errors.Is(err, ErrImageTooLarge) {
		t.Fatalf("8001x4000 (>32MP) err = %v, want ErrImageTooLarge", err)
	}

	with32MiBCap := func(raw []byte) []byte {
		buf := make([]byte, len(raw), maxEncodedBytes)
		copy(buf, raw)
		return buf
	}

	// Codex P2-3: 16-bit Gray16 5000x4000 (enc = 32 MiB):
	// without tRNS -> ~146.45 MiB (allowed); with 2B tRNS -> ~260.89 MiB (rejected).
	grayNoTRNS := with32MiBCap(makeSyntheticPNGHeader(5000, 4000, 16, 0, 0, nil))
	grayCfg := image.Config{Width: 5000, Height: 4000, ColorModel: color.Gray16Model}
	if err := checkDecodeWorksetBudget("png", grayCfg, grayNoTRNS, false); err != nil {
		t.Fatalf("Gray16 5000x4000 without tRNS err = %v, want nil", err)
	}
	grayWithTRNS := with32MiBCap(makeSyntheticPNGHeader(5000, 4000, 16, 0, 0, []byte{0x00, 0x00}))
	if err := checkDecodeWorksetBudget("png", grayCfg, grayWithTRNS, false); !errors.Is(err, ErrImageTooLarge) {
		t.Fatalf("Gray16 5000x4000 with 2B tRNS err = %v, want ErrImageTooLarge", err)
	}

	// Bad tRNS length (3 bytes) must not trigger ErrImageTooLarge; png.Decode reports png.FormatError.
	badTRNS := makeSyntheticPNGHeader(2, 2, 16, 0, 0, []byte{0x00, 0x01, 0x02})
	if pngGray16HasValidTRNS(badTRNS) {
		t.Fatal("pngGray16HasValidTRNS returned true for 3-byte tRNS")
	}
	var pngFmtErr png.FormatError
	if _, err := decodeImageBytes(t.Context(), badTRNS, false); !errors.As(err, &pngFmtErr) {
		t.Fatalf("bad tRNS PNG err = %v, want png.FormatError", err)
	}

	// Truncated 24B PNG and invalid interlace=2 PNG return native errors (not ErrImageTooLarge).
	truncPNG := makeSyntheticPNGHeader(2, 2, 8, 6, 0, nil)[:24]
	if _, err := decodeImageBytes(t.Context(), truncPNG, false); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("truncated 24B PNG err = %v, want io.ErrUnexpectedEOF", err)
	}
	badInterlacePNG := makeSyntheticPNGHeader(2, 2, 8, 6, 2, nil)
	if _, err := decodeImageBytes(t.Context(), badInterlacePNG, false); !errors.As(err, &pngFmtErr) {
		t.Fatalf("interlace=2 PNG err = %v, want png.FormatError", err)
	}

	// 16-bit Adam7 PNG boundaries with 32 MiB encoded capacity:
	// 6147x3182 -> 268,525,568 B (> 256 MiB, rejected);
	// 8192x2386 -> 255.95 MiB (allowed); 8192x2387 -> 256.08 MiB (rejected).
	adam7Cases := []struct {
		w, h    uint32
		wantErr bool
	}{
		{6147, 3182, true},
		{8192, 2386, false},
		{8192, 2387, true},
	}
	for _, tc := range adam7Cases {
		raw := with32MiBCap(makeSyntheticPNGHeader(tc.w, tc.h, 16, 6, 1, nil))
		cfg := image.Config{Width: int(tc.w), Height: int(tc.h), ColorModel: color.NRGBA64Model}
		err := checkDecodeWorksetBudget("png", cfg, raw, false)
		if tc.wantErr && !errors.Is(err, ErrImageTooLarge) {
			t.Errorf("Adam7 %dx%d err = %v, want ErrImageTooLarge", tc.w, tc.h, err)
		}
		if !tc.wantErr && err != nil {
			t.Errorf("Adam7 %dx%d err = %v, want nil", tc.w, tc.h, err)
		}
	}

	// 16-bit non-interlaced RGBA64 PNG boundaries with 32 MiB encoded capacity:
	// 3673x5328 -> 268,402,688 B (allowed); 3673x5329 -> 268,443,648 B (rejected).
	nonInterlacedOK := with32MiBCap(makeSyntheticPNGHeader(3673, 5328, 16, 2, 0, nil))
	if err := checkDecodeWorksetBudget("png", image.Config{Width: 3673, Height: 5328, ColorModel: color.RGBA64Model}, nonInterlacedOK, false); err != nil {
		t.Fatalf("RGBA64 3673x5328 err = %v, want nil", err)
	}
	nonInterlacedOver := with32MiBCap(makeSyntheticPNGHeader(3673, 5329, 16, 2, 0, nil))
	if err := checkDecodeWorksetBudget("png", image.Config{Width: 3673, Height: 5329, ColorModel: color.RGBA64Model}, nonInterlacedOver, false); !errors.Is(err, ErrImageTooLarge) {
		t.Fatalf("RGBA64 3673x5329 err = %v, want ErrImageTooLarge", err)
	}

	// 8-bit NRGBAModel PNG pre-decode 256 MiB guard:
	// 8000x4000 (32 MP) with 32 MiB cap -> 276.14 MiB > 256 MiB (rejected pre-decode);
	// same 8000x4000 with 1 MiB cap -> 245.14 MiB <= 256 MiB (allowed).
	nrgba8Over := with32MiBCap(makeSyntheticPNGHeader(8000, 4000, 8, 6, 0, nil))
	if _, err := decodeImageBytes(t.Context(), nrgba8Over, false); !errors.Is(err, ErrImageTooLarge) {
		t.Fatalf("8-bit NRGBAModel 8000x4000 (32 MiB cap) err = %v, want ErrImageTooLarge", err)
	}
	nrgba8SmallRaw := makeSyntheticPNGHeader(8000, 4000, 8, 6, 0, nil)
	nrgba8Small := make([]byte, len(nrgba8SmallRaw), 1<<20)
	copy(nrgba8Small, nrgba8SmallRaw)
	if err := checkDecodeWorksetBudget("png", image.Config{Width: 8000, Height: 4000, ColorModel: color.NRGBAModel}, nrgba8Small, false); err != nil {
		t.Fatalf("8-bit NRGBAModel 8000x4000 (1 MiB cap) err = %v, want nil", err)
	}

	// Pre-decode JPEG SOF guard: progressive 4:4:4 8000x4000, progressive 4:2:0, 4-comp CMYK/YCCK, 1-comp, flex subsampling.
	prog444 := makeSyntheticJPEGHeader(0xc2, 8000, 4000, []byte{0x11, 0x11, 0x11}, false)
	if _, err := decodeImageBytes(t.Context(), prog444, false); !errors.Is(err, ErrImageTooLarge) {
		t.Fatalf("8000x4000 progressive 4:4:4 JPEG err = %v, want ErrImageTooLarge", err)
	}
	prog420 := makeSyntheticJPEGHeader(0xc2, 8000, 4000, []byte{0x22, 0x11, 0x11}, false)
	if err := checkDecodeWorksetBudget("jpeg", image.Config{Width: 8000, Height: 4000, ColorModel: color.YCbCrModel}, prog420, false); err != nil {
		t.Fatalf("8000x4000 progressive 4:2:0 JPEG small cap err = %v, want nil", err)
	}
	if err := checkDecodeWorksetBudget("jpeg", image.Config{Width: 8000, Height: 4000, ColorModel: color.YCbCrModel}, with32MiBCap(prog420), false); !errors.Is(err, ErrImageTooLarge) {
		t.Fatalf("8000x4000 progressive 4:2:0 JPEG 32 MiB cap err = %v, want ErrImageTooLarge", err)
	}

	// 4-comp CMYK/YCCK JPEG: 8000x4000 baseline with 16 MiB cap exceeds 256 MiB (~260 MiB);
	// 8000x4000 progressive 4-comp rejects even with small cap; 8000x4000 baseline with 1 MiB cap passes.
	cmykBaseRaw := makeSyntheticJPEGHeader(0xc0, 8000, 4000, []byte{0x11, 0x11, 0x11, 0x11}, true)
	cmykBase16M := make([]byte, len(cmykBaseRaw), 16<<20)
	copy(cmykBase16M, cmykBaseRaw)
	if _, err := decodeImageBytes(t.Context(), cmykBase16M, false); !errors.Is(err, ErrImageTooLarge) {
		t.Fatalf("8000x4000 4-comp baseline JPEG (16 MiB cap) err = %v, want ErrImageTooLarge", err)
	}
	if err := checkDecodeWorksetBudget("jpeg", image.Config{Width: 8000, Height: 4000, ColorModel: color.CMYKModel}, cmykBaseRaw, false); err != nil {
		t.Fatalf("8000x4000 4-comp baseline JPEG small cap err = %v, want nil", err)
	}
	cmykProg := makeSyntheticJPEGHeader(0xc2, 8000, 4000, []byte{0x11, 0x11, 0x11, 0x11}, true)
	if _, err := decodeImageBytes(t.Context(), cmykProg, false); !errors.Is(err, ErrImageTooLarge) {
		t.Fatalf("8000x4000 4-comp progressive JPEG err = %v, want ErrImageTooLarge", err)
	}
	// 4-comp 4:2:0 CMYK where applyBlack passes (ycbcr+black+cmyk = 213 MiB) but CMYK->RGBA convert exceeds 256 MiB with 16 MiB cap.
	cmyk420Raw := makeSyntheticJPEGHeader(0xc0, 8000, 4000, []byte{0x22, 0x11, 0x11, 0x22}, true)
	cmyk42016M := make([]byte, len(cmyk420Raw), 16<<20)
	copy(cmyk42016M, cmyk420Raw)
	if err := checkDecodeWorksetBudget("jpeg", image.Config{Width: 8000, Height: 4000, ColorModel: color.CMYKModel}, cmyk42016M, false); !errors.Is(err, ErrImageTooLarge) {
		t.Fatalf("8000x4000 4-comp 4:2:0 JPEG (16 MiB cap) err = %v, want ErrImageTooLarge", err)
	}

	// Simultaneous progressive + applyBlack 4-comp CMYK/YCCK 5000x4000 4:2:0 (~315.12 MiB > 256 MiB).
	cmykProg420 := makeSyntheticJPEGHeader(0xc2, 5000, 4000, []byte{0x22, 0x11, 0x11, 0x22}, true)
	if _, err := decodeImageBytes(t.Context(), cmykProg420, false); !errors.Is(err, ErrImageTooLarge) {
		t.Fatalf("5000x4000 progressive 4-comp 4:2:0 JPEG err = %v, want ErrImageTooLarge", err)
	}

	// Simultaneous progressive + convertToRGB 3-comp RGB 6000x4000 4:2:0 (~263.22 MiB > 256 MiB):
	// both 'R','G','B' component IDs and APP14 Adobe transform=0 (before or after SOF) must be
	// rejected pre-decode, while a paired 6000x4000 progressive 4:2:0 JFIF YCbCr (~171.67 MiB) passes.
	rgbProgIDs := makeSyntheticRGBJPEGHeader(0xc2, 6000, 4000, []byte{0x22, 0x11, 0x11}, 0)
	if _, err := decodeImageBytes(t.Context(), rgbProgIDs, false); !errors.Is(err, ErrImageTooLarge) {
		t.Fatalf("6000x4000 progressive RGB ('R','G','B') JPEG err = %v, want ErrImageTooLarge", err)
	}
	rgbProgAdobe := makeSyntheticRGBJPEGHeader(0xc2, 6000, 4000, []byte{0x22, 0x11, 0x11}, 1)
	if _, err := decodeImageBytes(t.Context(), rgbProgAdobe, false); !errors.Is(err, ErrImageTooLarge) {
		t.Fatalf("6000x4000 progressive RGB (APP14 transform=0) JPEG err = %v, want ErrImageTooLarge", err)
	}
	rgbProgPostSOFApp14 := makeSyntheticRGBJPEGHeader(0xc2, 6000, 4000, []byte{0x22, 0x11, 0x11}, 2)
	if err := checkJPEGWorksetBudget(rgbProgPostSOFApp14, false); !errors.Is(err, ErrImageTooLarge) {
		t.Fatalf("6000x4000 progressive RGB (post-SOF APP14) err = %v, want ErrImageTooLarge", err)
	}
	ycbcrProg6000 := makeSyntheticJPEGHeader(0xc2, 6000, 4000, []byte{0x22, 0x11, 0x11}, false)
	if err := checkJPEGWorksetBudget(ycbcrProg6000, false); err != nil {
		t.Fatalf("6000x4000 progressive JFIF YCbCr 4:2:0 err = %v, want nil", err)
	}

	// Go 1.27 processApp0Marker parity: a subsequent non-JFIF APP0 ("JFXX\x00") clears jfif=false,
	// so both APP14(transform=0) and 'R','G','B' component IDs trigger the RGB progressive peak guard.
	app0JFIF := []byte{0xff, 0xe0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0, 1, 1, 0, 0, 1, 0, 1, 0, 0}
	app0JFXX := []byte{0xff, 0xe0, 0x00, 0x08, 'J', 'F', 'X', 'X', 0, 0x10}
	app14RGB := []byte{0xff, 0xee, 0x00, 0x0e, 'A', 'd', 'o', 'b', 'e', 0, 100, 0, 0, 0, 0, 0}
	jfifThenJFXXAdobe := insertAfterJPEGSOI(rgbProgAdobe, append(append([]byte(nil), app0JFIF...), app0JFXX...))
	if err := checkJPEGWorksetBudget(jfifThenJFXXAdobe, false); !errors.Is(err, ErrImageTooLarge) {
		t.Fatalf("6000x4000 JFIF+JFXX+APP14(0) progressive JPEG err = %v, want ErrImageTooLarge", err)
	}
	jfifThenJFXXRGBIDs := insertAfterJPEGSOI(rgbProgIDs, append(append([]byte(nil), app0JFIF...), app0JFXX...))
	if err := checkJPEGWorksetBudget(jfifThenJFXXRGBIDs, false); !errors.Is(err, ErrImageTooLarge) {
		t.Fatalf("6000x4000 JFIF+JFXX+'R','G','B' progressive JPEG err = %v, want ErrImageTooLarge", err)
	}

	// Post-SOS APP14(transform=0) and post-SOS APP0("JFXX\x00") (separated by entropy data,
	// 0xff 0x00 byte stuffing, and RST0) must still be scanned until EOI.
	entropyPadding := []byte{0x12, 0x34, 0xff, 0x00, 0x56, 0xff, 0xd0, 0x78}
	baseProgNoJFIF := makeSyntheticProg6000x4000JPEG([]byte{1, 2, 3}, nil, append(append([]byte(nil), entropyPadding...), app14RGB...), true)
	if err := checkJPEGWorksetBudget(baseProgNoJFIF, false); !errors.Is(err, ErrImageTooLarge) {
		t.Fatalf("6000x4000 post-SOS APP14(0) progressive JPEG err = %v, want ErrImageTooLarge", err)
	}
	postSOSJFXX := makeSyntheticProg6000x4000JPEG([]byte{'R', 'G', 'B'}, app0JFIF, append(append([]byte(nil), entropyPadding...), app0JFXX...), true)
	if err := checkJPEGWorksetBudget(postSOSJFXX, false); !errors.Is(err, ErrImageTooLarge) {
		t.Fatalf("6000x4000 post-SOS APP0(JFXX) clearing JFIF err = %v, want ErrImageTooLarge", err)
	}

	// Fail-closed after SOS: truncated trailing marker (next+2 > len), bad trailing segment length,
	// or bogus duplicate SOF after SOS must preserve the parsed SOF and still reject with ErrImageTooLarge.
	postSOSTruncLen := makeSyntheticProg6000x4000JPEG([]byte{'R', 'G', 'B'}, nil, []byte{0xaa, 0xff, 0xee, 0x00}, false)
	if err := checkJPEGWorksetBudget(postSOSTruncLen, false); !errors.Is(err, ErrImageTooLarge) {
		t.Fatalf("6000x4000 post-SOS truncated segment len err = %v, want ErrImageTooLarge", err)
	}
	postSOSBadLen := makeSyntheticProg6000x4000JPEG([]byte{'R', 'G', 'B'}, nil, []byte{0xaa, 0xff, 0xee, 0x01, 0x00}, true)
	if err := checkJPEGWorksetBudget(postSOSBadLen, false); !errors.Is(err, ErrImageTooLarge) {
		t.Fatalf("6000x4000 post-SOS OOB segment len err = %v, want ErrImageTooLarge", err)
	}
	bogusSOF := []byte{0xff, 0xc0, 0x00, 0x0b, 8, 0, 1, 0, 1, 1, 1, 0x11, 0}
	postSOSBogusSOF := makeSyntheticProg6000x4000JPEG([]byte{'R', 'G', 'B'}, nil, bogusSOF, true)
	if err := checkJPEGWorksetBudget(postSOSBogusSOF, false); !errors.Is(err, ErrImageTooLarge) {
		t.Fatalf("6000x4000 post-SOS bogus SOF err = %v, want ErrImageTooLarge", err)
	}
	// Duplicate SOF after SOS must break out of the outer scan loop (break scan):
	// (1) trailing APP0(JFIF) after bogus SOF must NOT clear isRGB on an RGB JPEG;
	postSOSBogusThenJFIF := makeSyntheticProg6000x4000JPEG([]byte{'R', 'G', 'B'}, nil, append(append([]byte(nil), bogusSOF...), app0JFIF...), true)
	if err := checkJPEGWorksetBudget(postSOSBogusThenJFIF, false); !errors.Is(err, ErrImageTooLarge) {
		t.Fatalf("6000x4000 RGB post-SOS bogusSOF+JFIF err = %v, want ErrImageTooLarge", err)
	}
	// (2) trailing APP0(JFXX)+APP14(RGB) after bogus SOF must NOT flip a JFIF YCbCr JPEG to RGB;
	// budget check passes and decodeImageBytes reports native jpeg.FormatError.
	postSOSBogusThenRGB := append(append(append([]byte(nil), bogusSOF...), app0JFXX...), app14RGB...)
	ycbcrPostSOSBogus := makeSyntheticProg6000x4000JPEG([]byte{1, 2, 3}, app0JFIF, postSOSBogusThenRGB, true)
	if err := checkJPEGWorksetBudget(ycbcrPostSOSBogus, false); err != nil {
		t.Fatalf("6000x4000 JFIF YCbCr post-SOS bogusSOF+JFXX+APP14 err = %v, want nil", err)
	}
	var jpgFmtErr jpeg.FormatError
	if _, err := decodeImageBytes(t.Context(), ycbcrPostSOSBogus, false); !errors.As(err, &jpgFmtErr) || errors.Is(err, ErrImageTooLarge) {
		t.Fatalf("6000x4000 JFIF YCbCr post-SOS bogusSOF decode err = %v, want jpeg.FormatError", err)
	}

	// Baseline 3-comp RGB 8000x4000 4:2:0 (16 MiB cap) + EXIF Orientation 6:
	// ignoreOrientation=false hits dual-RGBA peak (~260.14 MiB > 256 MiB); ignoreOrientation=true passes (~183.85 MiB).
	rgbBaseOrientRaw := injectJPEGEXIFOrientation(
		makeSyntheticRGBJPEGHeader(0xc0, 8000, 4000, []byte{0x22, 0x11, 0x11}, 0),
		true, 6,
	)
	rgbBaseOrient16M := make([]byte, len(rgbBaseOrientRaw), 16<<20)
	copy(rgbBaseOrient16M, rgbBaseOrientRaw)
	if _, err := decodeImageBytes(t.Context(), rgbBaseOrient16M, false); !errors.Is(err, ErrImageTooLarge) {
		t.Fatalf("8000x4000 baseline RGB + EXIF orient=6 (16 MiB cap) err = %v, want ErrImageTooLarge", err)
	}
	if err := checkJPEGWorksetBudget(rgbBaseOrient16M, true); err != nil {
		t.Fatalf("8000x4000 baseline RGB + ignoreOrientation=true err = %v, want nil", err)
	}
	rgbSmallBase := makeSyntheticRGBJPEGHeader(0xc0, 64, 64, []byte{0x11, 0x11, 0x11}, 1)
	if err := checkJPEGWorksetBudget(rgbSmallBase, false); err != nil {
		t.Fatalf("64x64 baseline RGB JPEG err = %v, want nil", err)
	}

	// 1-comp grayscale JPEG, flex subsampling JPEG, non-standard ratio, and malformed/truncated JPEG SOF handling.
	grayJPEG := makeSyntheticJPEGHeader(0xc0, 64, 64, []byte{0x22}, false)
	if err := checkJPEGWorksetBudget(grayJPEG, false); err != nil {
		t.Fatalf("1-comp JPEG budget err = %v", err)
	}
	flexJPEG := makeSyntheticJPEGHeader(0xc0, 64, 64, []byte{0x22, 0x21, 0x11}, false)
	if err := checkJPEGWorksetBudget(flexJPEG, false); err != nil {
		t.Fatalf("flex subsampling JPEG budget err = %v", err)
	}
	nonDivJPEG := makeSyntheticJPEGHeader(0xc0, 64, 64, []byte{0x44, 0x11, 0x11}, false)
	if err := checkJPEGWorksetBudget(nonDivJPEG, false); err != nil {
		t.Fatalf("non-standard ratio 0x44 JPEG budget err = %v", err)
	}
	if _, ok := parseJPEGSOFInfo([]byte{0x00, 0x01}); ok {
		t.Fatal("non-JPEG parsed SOF")
	}
	if _, ok := parseJPEGSOFInfo([]byte{0xff, 0xd8, 0xff, 0xd0, 0xff, 0xd9}); ok {
		t.Fatal("EOI-only JPEG parsed SOF")
	}
	if _, ok := parseJPEGSOFInfo([]byte{0xff, 0xd8, 0xff, 0xe0}); ok {
		t.Fatal("truncated segment len parsed SOF")
	}
	if _, ok := parseJPEGSOFInfo([]byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x01}); ok {
		t.Fatal("short segment len parsed SOF")
	}
	if _, ok := parseJPEGSOFInfo([]byte{0xff, 0xd8, 0x00, 0xff, 0xff}); ok {
		t.Fatal("dangling 0xff parsed SOF")
	}
	if _, ok := parseJPEGSOFInfo([]byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x02}); ok {
		t.Fatal("APP0-only EOF JPEG parsed SOF")
	}
	// Duplicate SOF and invalid SOF payload inside marker stream must reject cleanly.
	dupSOF := []byte{
		0xff, 0xd8,
		0xff, 0xc0, 0x00, 0x0b, 8, 0, 1, 0, 1, 1, 1, 0x11, 0,
		0xff, 0xc0, 0x00, 0x0b, 8, 0, 1, 0, 1, 1, 1, 0x11, 0,
		0xff, 0xd9,
	}
	if _, ok := parseJPEGSOFInfo(dupSOF); ok {
		t.Fatal("duplicate SOF JPEG parsed SOF")
	}
	badSOFInStream := []byte{
		0xff, 0xd8,
		0xff, 0xc0, 0x00, 0x0e, 8, 0, 1, 0, 1, 2, 1, 0x11, 0, 2, 0x11, 0,
		0xff, 0xd9,
	}
	if _, ok := parseJPEGSOFInfo(badSOFInStream); ok {
		t.Fatal("2-comp SOF inside stream parsed SOF")
	}
	if _, ok := decodeJPEGSOFSegment([]byte{8, 0}, false); ok {
		t.Fatal("short SOF payload succeeded")
	}
	if _, ok := decodeJPEGSOFSegment([]byte{8, 0, 1, 0, 1, 2, 1, 0x11, 0, 2, 0x11, 0}, false); ok {
		t.Fatal("2-comp SOF payload succeeded")
	}
	if _, ok := decodeJPEGSOFSegment([]byte{8, 0, 1, 0, 1, 3, 1, 0x00, 0, 2, 0x11, 0, 3, 0x11, 0}, false); ok {
		t.Fatal("zero hv SOF payload succeeded")
	}
	if isStandardJPEGSubsampling(jpegSOFInfo{
		nComp: 3, maxH: 3, maxV: 1,
		comps: [4]jpegCompInfo{{3, 1}, {2, 1}, {2, 1}},
	}) {
		t.Fatal("non-divisible sampling reported as standard")
	}
	if err := checkJPEGWorksetBudget([]byte{0xff, 0xd8, 0xff, 0xd9}, false); err != nil {
		t.Fatalf("no-SOF JPEG should defer to jpeg.Decode, got %v", err)
	}
	if err := verifyPeakBudget(math.MaxInt64, 1); !errors.Is(err, ErrImageTooLarge) {
		t.Fatalf("verifyPeakBudget overflow err = %v, want ErrImageTooLarge", err)
	}

	// Post-decode workset budget: legal 8000x4000 4:2:0 YCbCr with 32 MiB encoded cap MUST pass (~199.85 MiB <= 256 MiB),
	// NYCbCrA accounts for all 4 actual plane caps, and forceAlloc prevents canonical RGBA short-circuiting.
	ycbcr32MP := image.NewYCbCr(image.Rect(0, 0, 8000, 4000), image.YCbCrSubsampleRatio420)
	enc32M := make([]byte, 16, maxEncodedBytes)
	if err := checkPostDecodeWorksetBudget(enc32M, ycbcr32MP, 8000, 4000, false); err != nil {
		t.Fatalf("8000x4000 4:2:0 YCbCr with 32 MiB encoded cap err = %v, want nil", err)
	}
	nycbcra := image.NewNYCbCrA(image.Rect(0, 0, 64, 64), image.YCbCrSubsampleRatio420)
	if err := checkPostDecodeWorksetBudget(enc32M, nycbcra, 64, 64, false); err != nil {
		t.Fatalf("64x64 4:2:0 NYCbCrA err = %v, want nil", err)
	}
	if err := checkPostDecodeWorksetBudget(enc32M, nycbcra, 9000, 1, false); !errors.Is(err, ErrImageTooLarge) {
		t.Fatalf("oversized targetW post-decode err = %v, want ErrImageTooLarge", err)
	}
	canonSmallRGBA := image.NewRGBA(image.Rect(0, 0, 8, 8))
	if err := checkPostDecodeWorksetBudget(enc32M, canonSmallRGBA, 8, 8, false); err != nil {
		t.Fatalf("canonical RGBA forceAlloc=false err = %v, want nil", err)
	}
	if err := checkPostDecodeWorksetBudget(enc32M, canonSmallRGBA, 8, 8, true); err != nil {
		t.Fatalf("canonical small RGBA forceAlloc=true err = %v, want nil", err)
	}
	virtual32MPRGBA := &image.RGBA{Rect: image.Rect(0, 0, 8000, 4000), Stride: 8000 * 4}
	enc16M := make([]byte, 16, 16<<20)
	if err := checkPostDecodeWorksetBudget(enc16M, virtual32MPRGBA, 8000, 4000, true); !errors.Is(err, ErrImageTooLarge) {
		t.Fatalf("8000x4000 RGBA forceAlloc=true (16 MiB cap) err = %v, want ErrImageTooLarge", err)
	}
	if alignPage64(0) != 0 {
		t.Fatalf("alignPage64(0) = %d, want 0", alignPage64(0))
	}

	// Overflow guards in safeAdd64/safeMul64/safeAlignPage64.
	if _, ok := safeAdd64(math.MaxInt64, 1); ok {
		t.Fatal("safeAdd64 overflow not caught")
	}
	if _, ok := safeMul64(math.MaxInt64, 2); ok {
		t.Fatal("safeMul64 overflow not caught")
	}
	if _, ok := safeAlignPage64(math.MaxInt64); ok {
		t.Fatal("safeAlignPage64 overflow not caught")
	}
}

func TestDecodeAllSixFormatsAndTIFFReadAt(t *testing.T) {
	ctx := t.Context()
	src := image.NewRGBA(image.Rect(0, 0, 4, 3))
	for y := range 3 {
		for x := range 4 {
			src.SetRGBA(x, y, color.RGBA{R: 0x20, G: 0x40, B: 0x80, A: 0xff})
		}
	}

	encodeAll := func(name string, enc func(io.Writer, image.Image) error) []byte {
		var buf bytes.Buffer
		if err := enc(&buf, src); err != nil {
			t.Fatalf("encode %s err = %v", name, err)
		}
		return buf.Bytes()
	}

	pngBytes := encodeAll("png", png.Encode)
	jpegBytes := encodeAll("jpeg", func(w io.Writer, im image.Image) error {
		return jpeg.Encode(w, im, &jpeg.Options{Quality: 95})
	})
	gifBytes := encodeAll("gif", func(w io.Writer, im image.Image) error {
		return gif.Encode(w, im, nil)
	})
	bmpBytes := encodeAll("bmp", bmp.Encode)
	tiffBytes := encodeAll("tiff", func(w io.Writer, im image.Image) error {
		return tiff.Encode(w, im, &tiff.Options{Compression: tiff.Deflate})
	})
	webpBytes := minimalStaticWebP1x1()

	cases := []struct {
		name string
		data []byte
		w, h int
	}{
		{"png", pngBytes, 4, 3},
		{"jpeg", jpegBytes, 4, 3},
		{"gif", gifBytes, 4, 3},
		{"bmp", bmpBytes, 4, 3},
		{"tiff", tiffBytes, 4, 3},
		{"webp", webpBytes, 1, 1},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := decodeImageBytes(ctx, tc.data, false)
			if err != nil {
				t.Fatalf("decodeImageBytes(%s) err = %v", tc.name, err)
			}
			if !isCanonicalRGBA(got) {
				t.Fatalf("decodeImageBytes(%s) returned non-canonical RGBA", tc.name)
			}
			if got.Rect.Dx() != tc.w || got.Rect.Dy() != tc.h {
				t.Fatalf("size = %dx%d, want %dx%d", got.Rect.Dx(), got.Rect.Dy(), tc.w, tc.h)
			}
		})
	}

	// Verify WebP pixel value matches exact encoded RGBA(0x11, 0x22, 0x33, 0xff).
	gotWebP, err := decodeImageBytes(ctx, webpBytes, false)
	if err != nil {
		t.Fatalf("decode webp err = %v", err)
	}
	if px := gotWebP.RGBAAt(0, 0); px != (color.RGBA{R: 0x11, G: 0x22, B: 0x33, A: 0xff}) {
		t.Fatalf("webp pixel = %+v, want {17 34 51 255}", px)
	}

	// Verify x/image/tiff reads directly via decodeReader.ReadAt (zero full-buffer Read copy).
	dr := newDecodeReader(ctx, tiffBytes)
	tiffImg, err := tiff.Decode(dr)
	if err != nil {
		t.Fatalf("tiff.Decode(decodeReader) err = %v", err)
	}
	if dr.off != 0 || tiffImg.Bounds().Dx() != 4 || tiffImg.Bounds().Dy() != 3 {
		t.Fatalf("tiff.Decode via ReaderAt: dr.off=%d bounds=%v, want off=0 bounds=4x3", dr.off, tiffImg.Bounds())
	}
	var readAtBuf [4]byte
	n, err := dr.ReadAt(readAtBuf[:], 0)
	if err != nil || n != 4 {
		t.Fatalf("ReadAt(0) = (%d, %v)", n, err)
	}
	if _, err := dr.ReadAt(readAtBuf[:], -1); err == nil {
		t.Fatal("ReadAt(-1) must return error")
	}
	if n, err := dr.ReadAt(nil, int64(len(tiffBytes)+10)); err != nil || n != 0 {
		t.Fatalf("ReadAt(empty, past-EOF) = (%d, %v), want (0, nil)", n, err)
	}
	if _, err := dr.ReadAt(readAtBuf[:], int64(len(tiffBytes)+10)); !errors.Is(err, io.EOF) {
		t.Fatalf("ReadAt(past-EOF) err = %v, want io.EOF", err)
	}

	// RLE-compressed BMP preserves bmp.ErrUnsupported.
	rleBMP := make([]byte, 54)
	rleBMP[0], rleBMP[1] = 'B', 'M'
	binary.LittleEndian.PutUint32(rleBMP[2:6], 54)
	binary.LittleEndian.PutUint32(rleBMP[10:14], 54)
	binary.LittleEndian.PutUint32(rleBMP[14:18], 40) // DIB header size
	binary.LittleEndian.PutUint32(rleBMP[18:22], 2)  // width
	binary.LittleEndian.PutUint32(rleBMP[22:26], 2)  // height
	binary.LittleEndian.PutUint16(rleBMP[26:28], 1)  // planes
	binary.LittleEndian.PutUint16(rleBMP[28:30], 8)  // bpp
	binary.LittleEndian.PutUint32(rleBMP[30:34], 1)  // BI_RLE8
	if _, err := decodeImageBytes(ctx, rleBMP, false); !errors.Is(err, bmp.ErrUnsupported) {
		t.Fatalf("RLE BMP err = %v, want bmp.ErrUnsupported", err)
	}

	// Non-canonical *image.RGBA (non-zero Min) is copied to canonical RGBA.
	sub := image.NewRGBA(image.Rect(0, 0, 4, 4)).SubImage(image.Rect(1, 1, 3, 3))
	canon := toCanonicalRGBA(sub)
	if !isCanonicalRGBA(canon) || canon.Rect != image.Rect(0, 0, 2, 2) {
		t.Fatalf("toCanonicalRGBA(sub) = %+v, want canonical 2x2", canon.Rect)
	}

	// Offset sub-rectangle GIF first frame composes onto transparent logical canvas (ADR-045:183,376).
	gifPal := color.Palette{
		color.RGBA{R: 0, G: 0, B: 0, A: 0},
		color.RGBA{R: 255, G: 0, B: 0, A: 255},
	}
	subFrame := image.NewPaletted(image.Rect(2, 1, 5, 4), gifPal)
	for y := 1; y < 4; y++ {
		for x := 2; x < 5; x++ {
			subFrame.SetColorIndex(x, y, 1)
		}
	}
	var gifCanvasBuf bytes.Buffer
	if err := gif.EncodeAll(&gifCanvasBuf, &gif.GIF{
		Image: []*image.Paletted{subFrame},
		Delay: []int{0},
		Config: image.Config{
			ColorModel: gifPal,
			Width:      8,
			Height:     6,
		},
	}); err != nil {
		t.Fatalf("gif.EncodeAll err = %v", err)
	}
	gotGIF, err := decodeImageBytes(ctx, gifCanvasBuf.Bytes(), false)
	if err != nil {
		t.Fatalf("decode offset GIF err = %v", err)
	}
	if !isCanonicalRGBA(gotGIF) || gotGIF.Rect != image.Rect(0, 0, 8, 6) {
		t.Fatalf("offset GIF bounds = %v, want canonical 8x6 logical canvas", gotGIF.Rect)
	}
	if px := gotGIF.RGBAAt(0, 0); px != (color.RGBA{}) {
		t.Fatalf("offset GIF outside pixel (0,0) = %+v, want transparent {0 0 0 0}", px)
	}
	if px := gotGIF.RGBAAt(7, 5); px != (color.RGBA{}) {
		t.Fatalf("offset GIF outside pixel (7,5) = %+v, want transparent {0 0 0 0}", px)
	}
	if px := gotGIF.RGBAAt(2, 1); px != (color.RGBA{R: 255, G: 0, B: 0, A: 255}) {
		t.Fatalf("offset GIF inside pixel (2,1) = %+v, want red", px)
	}
	if px := gotGIF.RGBAAt(4, 3); px != (color.RGBA{R: 255, G: 0, B: 0, A: 255}) {
		t.Fatalf("offset GIF inside pixel (4,3) = %+v, want red", px)
	}
}

func makeSyntheticJPEGHeader(sofMarker byte, w, h uint16, hv []byte, adobeCMYK bool) []byte {
	var out bytes.Buffer
	out.Write([]byte{0xff, 0xd8}) // SOI
	if adobeCMYK {
		// APP14 Adobe marker (length 14 = 2 + 12) with transform = 2 (YCCK).
		out.Write([]byte{0xff, 0xee, 0x00, 0x0e, 'A', 'd', 'o', 'b', 'e', 0, 100, 0, 0, 0, 0, 2})
	} else {
		// APP0 JFIF marker (length 16).
		out.Write([]byte{0xff, 0xe0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0, 1, 1, 0, 0, 1, 0, 1, 0, 0})
	}
	// SOF segment.
	segLen := uint16(2 + 6 + 3*len(hv))
	out.Write([]byte{0xff, sofMarker, byte(segLen >> 8), byte(segLen)})
	out.Write([]byte{8, byte(h >> 8), byte(h & 0xff), byte(w >> 8), byte(w & 0xff), byte(len(hv))})
	for i, factor := range hv {
		out.Write([]byte{byte(i + 1), factor, 0})
	}
	// Minimal SOS marker so jpeg.DecodeConfig stops cleanly after SOF.
	sosLen := uint16(2 + 4 + 2*len(hv))
	out.Write([]byte{0xff, 0xda, byte(sosLen >> 8), byte(sosLen), byte(len(hv))})
	for i := range hv {
		out.Write([]byte{byte(i + 1), 0})
	}
	out.Write([]byte{0, 63, 0, 0xff, 0xd9})
	return out.Bytes()
}

// makeSyntheticRGBJPEGHeader builds a 3-component non-JFIF RGB JPEG header.
// adobeMode: 0 = 'R','G','B' component IDs, 1 = APP14 Adobe transform=0 before SOF,
// 2 = APP14 Adobe transform=0 after SOF and before SOS.
func makeSyntheticRGBJPEGHeader(sofMarker byte, w, h uint16, hv []byte, adobeMode int) []byte {
	var out bytes.Buffer
	out.Write([]byte{0xff, 0xd8}) // SOI (no JFIF)
	compIDs := []byte{'R', 'G', 'B'}
	app14 := []byte{0xff, 0xee, 0x00, 0x0e, 'A', 'd', 'o', 'b', 'e', 0, 100, 0, 0, 0, 0, 0}
	if adobeMode > 0 {
		compIDs = []byte{1, 2, 3}
	}
	if adobeMode == 1 {
		out.Write(app14)
	}
	segLen := uint16(2 + 6 + 3*len(hv))
	out.Write([]byte{0xff, sofMarker, byte(segLen >> 8), byte(segLen)})
	out.Write([]byte{8, byte(h >> 8), byte(h & 0xff), byte(w >> 8), byte(w & 0xff), byte(len(hv))})
	for i, factor := range hv {
		out.Write([]byte{compIDs[i], factor, 0})
	}
	if adobeMode == 2 {
		out.Write(app14)
	}
	sosLen := uint16(2 + 4 + 2*len(hv))
	out.Write([]byte{0xff, 0xda, byte(sosLen >> 8), byte(sosLen), byte(len(hv))})
	for i := range hv {
		out.Write([]byte{compIDs[i], 0})
	}
	out.Write([]byte{0, 63, 0, 0xff, 0xd9})
	return out.Bytes()
}

func insertAfterJPEGSOI(jpegData, seg []byte) []byte {
	out := make([]byte, 0, len(jpegData)+len(seg))
	out = append(out, jpegData[:2]...)
	out = append(out, seg...)
	out = append(out, jpegData[2:]...)
	return out
}

func makeSyntheticProg6000x4000JPEG(compIDs, preSOF, postSOS []byte, withEOI bool) []byte {
	const (
		w uint16 = 6000
		h uint16 = 4000
	)
	hv := []byte{0x22, 0x11, 0x11}
	var out bytes.Buffer
	out.Write([]byte{0xff, 0xd8}) // SOI
	out.Write(preSOF)
	segLen := uint16(2 + 6 + 3*len(hv))
	out.Write([]byte{0xff, 0xc2, byte(segLen >> 8), byte(segLen)})
	out.Write([]byte{8, byte(h >> 8), byte(h & 0xff), byte(w >> 8), byte(w & 0xff), byte(len(hv))})
	for i, factor := range hv {
		out.Write([]byte{compIDs[i], factor, 0})
	}
	sosLen := uint16(2 + 4 + 2*len(hv))
	out.Write([]byte{0xff, 0xda, byte(sosLen >> 8), byte(sosLen), byte(len(hv))})
	for i := range hv {
		out.Write([]byte{compIDs[i], 0})
	}
	out.Write([]byte{0, 63, 0})
	out.Write(postSOS)
	if withEOI {
		out.Write([]byte{0xff, 0xd9})
	}
	return out.Bytes()
}

func injectJPEGEXIFOrientation(jpegData []byte, le bool, orient uint16) []byte {
	var bo binary.ByteOrder = binary.LittleEndian
	hdr := "II\x2a\x00"
	if !le {
		bo = binary.BigEndian
		hdr = "MM\x00\x2a"
	}
	var app1 bytes.Buffer
	app1.WriteString("Exif\x00\x00")
	app1.WriteString(hdr)
	var u32 [4]byte
	bo.PutUint32(u32[:], 8)
	app1.Write(u32[:])
	var u16 [2]byte
	bo.PutUint16(u16[:], 1) // 1 IFD entry
	app1.Write(u16[:])
	var entry [12]byte
	bo.PutUint16(entry[0:2], 0x0112) // Orientation
	bo.PutUint16(entry[2:4], 3)      // SHORT
	bo.PutUint32(entry[4:8], 1)      // count = 1
	bo.PutUint16(entry[8:10], orient)
	app1.Write(entry[:])
	app1.Write([]byte{0, 0, 0, 0})

	segLen := uint16(app1.Len() + 2)
	var out bytes.Buffer
	out.Write(jpegData[:2]) // SOI
	out.Write([]byte{0xff, 0xe1})
	binary.BigEndian.PutUint16(u16[:], segLen)
	out.Write(u16[:])
	out.Write(app1.Bytes())
	out.Write(jpegData[2:])
	return out.Bytes()
}

func TestJPEGEXIFOrientations1To8(t *testing.T) {
	// 3x2 asymmetric image with distinct color in (0,0) = Red and (2,1) = Blue.
	src := image.NewRGBA(image.Rect(0, 0, 3, 2))
	src.SetRGBA(0, 0, color.RGBA{R: 255, G: 0, B: 0, A: 255})
	src.SetRGBA(1, 0, color.RGBA{R: 0, G: 255, B: 0, A: 255})
	src.SetRGBA(2, 0, color.RGBA{R: 255, G: 255, B: 0, A: 255})
	src.SetRGBA(0, 1, color.RGBA{R: 0, G: 255, B: 255, A: 255})
	src.SetRGBA(1, 1, color.RGBA{R: 255, G: 0, B: 255, A: 255})
	src.SetRGBA(2, 1, color.RGBA{R: 0, G: 0, B: 255, A: 255})

	// Test direct orientation mapping 1..8 against exact expected coordinates of (0,0).
	expected := []struct {
		orient     int
		w, h       int
		redX, redY int
	}{
		{1, 3, 2, 0, 0},
		{2, 3, 2, 2, 0},
		{3, 3, 2, 2, 1},
		{4, 3, 2, 0, 1},
		{5, 2, 3, 0, 0},
		{6, 2, 3, 1, 0},
		{7, 2, 3, 1, 2},
		{8, 2, 3, 0, 2},
	}

	var baseJPEG bytes.Buffer
	if err := jpeg.Encode(&baseJPEG, src, &jpeg.Options{Quality: 100}); err != nil {
		t.Fatalf("jpeg.Encode err = %v", err)
	}

	for _, tc := range expected {
		got := applyJPEGOrientation(src, tc.orient)
		if !isCanonicalRGBA(got) {
			t.Fatalf("orient %d returned non-canonical RGBA", tc.orient)
		}
		if got.Rect.Dx() != tc.w || got.Rect.Dy() != tc.h {
			t.Fatalf("orient %d size = %dx%d, want %dx%d", tc.orient, got.Rect.Dx(), got.Rect.Dy(), tc.w, tc.h)
		}
		if px := got.RGBAAt(tc.redX, tc.redY); px != (color.RGBA{R: 255, A: 255}) {
			t.Fatalf("orient %d pixel at (%d,%d) = %+v, want red", tc.orient, tc.redX, tc.redY, px)
		}

		// Verify both little-endian and big-endian EXIF APP1 parsing + decodeImageBytes integration.
		for _, le := range []bool{true, false} {
			withEXIF := injectJPEGEXIFOrientation(baseJPEG.Bytes(), le, uint16(tc.orient))
			if parsed := jpegOrientation(withEXIF); parsed != tc.orient {
				t.Fatalf("jpegOrientation(le=%v, orient=%d) = %d", le, tc.orient, parsed)
			}
			decoded, err := decodeImageBytes(t.Context(), withEXIF, false)
			if err != nil {
				t.Fatalf("decodeImageBytes(orient=%d) err = %v", tc.orient, err)
			}
			if decoded.Rect.Dx() != tc.w || decoded.Rect.Dy() != tc.h {
				t.Fatalf("decoded(orient=%d) size = %dx%d, want %dx%d", tc.orient, decoded.Rect.Dx(), decoded.Rect.Dy(), tc.w, tc.h)
			}
			// IgnoreOrientation keeps raw 3x2 dimensions.
			ignored, err := decodeImageBytes(t.Context(), withEXIF, true)
			if err != nil {
				t.Fatalf("decodeImageBytes(ignore, orient=%d) err = %v", tc.orient, err)
			}
			if ignored.Rect.Dx() != 3 || ignored.Rect.Dy() != 2 {
				t.Fatalf("ignored(orient=%d) size = %dx%d, want 3x2", tc.orient, ignored.Rect.Dx(), ignored.Rect.Dy())
			}
		}
	}

	// Malformed, count!=1, or missing EXIF safely defaults to 1.
	if got := jpegOrientation([]byte{0x00, 0x01}); got != 1 {
		t.Fatalf("non-JPEG orientation = %d, want 1", got)
	}
	if got := jpegOrientation(baseJPEG.Bytes()); got != 1 {
		t.Fatalf("no-EXIF JPEG orientation = %d, want 1", got)
	}
	count3EXIF := injectJPEGEXIFOrientationWithCount(baseJPEG.Bytes(), 3, 6)
	if got := jpegOrientation(count3EXIF); got != 1 {
		t.Fatalf("EXIF orientation with count=3 returned %d, want 1 (must reject count!=1)", got)
	}

	// Stuffed 0xff 0x00 marker bytes before APP1 must be skipped without aborting scan.
	withEXIF6 := injectJPEGEXIFOrientation(baseJPEG.Bytes(), true, 6)
	withStuffedZero := make([]byte, 0, len(withEXIF6)+2)
	withStuffedZero = append(withStuffedZero, 0xff, 0xd8, 0xff, 0x00)
	withStuffedZero = append(withStuffedZero, withEXIF6[2:]...)
	if got := jpegOrientation(withStuffedZero); got != 6 {
		t.Fatalf("jpegOrientation with 0xff 0x00 stuffing = %d, want 6", got)
	}
}

func injectJPEGEXIFOrientationWithCount(jpegData []byte, count uint32, valOrLowOffset uint16) []byte {
	var app1 bytes.Buffer
	app1.WriteString("Exif\x00\x00II\x2a\x00")
	var u32 [4]byte
	binary.LittleEndian.PutUint32(u32[:], 8)
	app1.Write(u32[:])
	var u16 [2]byte
	binary.LittleEndian.PutUint16(u16[:], 1)
	app1.Write(u16[:])
	var entry [12]byte
	binary.LittleEndian.PutUint16(entry[0:2], 0x0112)
	binary.LittleEndian.PutUint16(entry[2:4], 3)
	binary.LittleEndian.PutUint32(entry[4:8], count)
	binary.LittleEndian.PutUint16(entry[8:10], valOrLowOffset)
	app1.Write(entry[:])
	app1.Write([]byte{0, 0, 0, 0})

	var out bytes.Buffer
	out.Write(jpegData[:2])
	out.Write([]byte{0xff, 0xe1})
	binary.BigEndian.PutUint16(u16[:], uint16(app1.Len()+2))
	out.Write(u16[:])
	out.Write(app1.Bytes())
	out.Write(jpegData[2:])
	return out.Bytes()
}

func TestDecodeRecoverPanicAndCancel(t *testing.T) {
	// decodeWithRecover catches panics and returns nil image + error.
	img, err := decodeWithRecover(func() (*image.RGBA, error) {
		panic("boom decoder")
	})
	if img != nil || err == nil || !strings.Contains(err.Error(), "boom decoder") {
		t.Fatalf("decodeWithRecover(panic) = (%v, %v)", img, err)
	}

	// Normal success path passes through cleanly.
	want := image.NewRGBA(image.Rect(0, 0, 1, 1))
	got, err := decodeWithRecover(func() (*image.RGBA, error) {
		return want, nil
	})
	if err != nil || got != want {
		t.Fatalf("decodeWithRecover(ok) = (%v, %v)", got, err)
	}

	// decodeReader checks context cancellation every 4096 ReadByte calls.
	ctx, cancel := context.WithCancel(t.Context())
	dr := newDecodeReader(ctx, make([]byte, 10_000))
	for i := range 4096 {
		if _, err := dr.ReadByte(); err != nil {
			t.Fatalf("ReadByte(%d) unexpected err = %v", i, err)
		}
	}
	cancel()
	if _, err := dr.ReadByte(); !errors.Is(err, context.Canceled) {
		t.Fatalf("ReadByte at 4096 boundary err = %v, want context.Canceled", err)
	}

	// Already-canceled context cancels decodeImageBytes before decoding.
	smallPNG := makeValidPNG(t, 2, 2, color.RGBA{R: 10, G: 20, B: 30, A: 255})
	if _, err := decodeImageBytes(ctx, smallPNG, false); !errors.Is(err, context.Canceled) {
		t.Fatalf("decodeImageBytes(canceled) err = %v, want context.Canceled", err)
	}
}
