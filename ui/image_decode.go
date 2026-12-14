package ui

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"math"

	"golang.org/x/image/bmp"
	"golang.org/x/image/tiff"
	"golang.org/x/image/webp"

	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/svg"
)

const (
	// Match the renderer's texture limit (internal/gpu/offscreen.go).
	maxSourceImageSide       = 8192
	maxSourceImagePixels     = 32_000_000
	maxSourceSVGBytes        = 4 << 20 // 4 MiB hard cap for static SVG via ImageFromSource (ADR-068 §4.4.3)
	imageHeaderSniffBytes    = 21
	svgSniffLimit            = 4096
	maxConsecutiveEmptyReads = 100
)

type sourceImageFormat struct {
	name, magic string
	config      func(io.Reader) (image.Config, error)
	decode      func(io.Reader) (image.Image, error)
}

// Only these decoders are available to image sources, regardless of
// registrations made by clipboard codecs or applications.
var sourceImageFormats = [...]sourceImageFormat{
	{"PNG", "\x89PNG\r\n\x1a\n", png.DecodeConfig, png.Decode},
	{"JPEG", "\xff\xd8", jpeg.DecodeConfig, jpeg.Decode},
	{"GIF", "GIF87a", gif.DecodeConfig, gif.Decode},
	{"GIF", "GIF89a", gif.DecodeConfig, gif.Decode},
	{"WebP", "RIFF", webp.DecodeConfig, webp.Decode},
	{"BMP", "BM", bmp.DecodeConfig, bmp.Decode},
	{"TIFF", "II\x2a\x00", tiff.DecodeConfig, tiff.Decode},
	{"TIFF", "MM\x00\x2a", tiff.DecodeConfig, tiff.Decode},
}

func matchSourceImageFormat(prefix []byte) (*sourceImageFormat, bool) {
	for i := range sourceImageFormats {
		format := &sourceImageFormats[i]
		if !bytes.HasPrefix(prefix, []byte(format.magic)) {
			continue
		}
		if format.name == "WebP" {
			if len(prefix) < 12 || string(prefix[8:12]) != "WEBP" {
				return nil, false
			}
			// In extended WebP, VP8X is the first chunk. Its animation flag
			// declares an image outside the still WebP format we support.
			if len(prefix) >= imageHeaderSniffBytes && string(prefix[12:16]) == "VP8X" && prefix[20]&0x02 != 0 {
				return nil, false
			}
		}
		return format, true
	}
	return nil, false
}

type svgSniffState uint8

const (
	svgSniffNo svgSniffState = iota
	svgSniffMaybe
	svgSniffYes
)

func isASCIIWhitespace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n'
}

func isXMLNameStartChar(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || b == '_' || b >= 0x80
}

func isXMLNameChar(b byte) bool {
	return isXMLNameStartChar(b) || (b >= '0' && b <= '9') || b == '-' || b == '.'
}

// matchSVGRootName validates an XML QName ("svg" or "<prefix>:svg", case-insensitively
// on the local name to match internal/svg's parseXMLAST) from rest[start:].
// It returns svgSniffYes when a complete QName ends with local name "svg" and is
// followed by a valid delimiter, svgSniffMaybe when more bytes are needed before EOF,
// and svgSniffNo otherwise.
func matchSVGRootName(rest []byte, start int, eof, doctype bool) svgSniffState {
	if start >= len(rest) {
		if eof {
			return svgSniffNo
		}
		return svgSniffMaybe
	}
	if !isXMLNameStartChar(rest[start]) {
		return svgSniffNo
	}
	colonPos := -1
	j := start + 1
	for j < len(rest) {
		b := rest[j]
		if isXMLNameChar(b) {
			j++
			continue
		}
		if b == ':' {
			if colonPos >= 0 {
				return svgSniffNo
			}
			colonPos = j
			j++
			if j < len(rest) && !isXMLNameStartChar(rest[j]) {
				return svgSniffNo
			}
			continue
		}
		break
	}
	if j == len(rest) {
		if eof {
			return svgSniffNo
		}
		if colonPos >= 0 {
			local := rest[colonPos+1 : j]
			if asciiPrefixMatchPartial(local, "svg") {
				return svgSniffMaybe
			}
			return svgSniffNo
		}
		return svgSniffMaybe
	}
	delim := rest[j]
	if doctype {
		if !isASCIIWhitespace(delim) && delim != '[' && delim != '>' {
			return svgSniffNo
		}
	} else {
		if !isASCIIWhitespace(delim) && delim != '>' && delim != '/' {
			return svgSniffNo
		}
	}
	localStart := start
	if colonPos >= 0 {
		localStart = colonPos + 1
	}
	if asciiEqualFoldBytes(rest[localStart:j], "svg") {
		return svgSniffYes
	}
	return svgSniffNo
}

func asciiEqualFoldBytes(b []byte, wantLower string) bool {
	if len(b) != len(wantLower) {
		return false
	}
	for i := range len(wantLower) {
		c := b[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != wantLower[i] {
			return false
		}
	}
	return true
}

func asciiHasPrefixFold(b []byte, prefixLower string) bool {
	if len(b) < len(prefixLower) {
		return false
	}
	return asciiEqualFoldBytes(b[:len(prefixLower)], prefixLower)
}

func asciiPrefixMatchPartial(b []byte, fullLower string) bool {
	if len(b) > len(fullLower) {
		return false
	}
	return asciiEqualFoldBytes(b, fullLower[:len(b)])
}

// sniffSVGPrefix inspects a stream prefix to decide whether it begins a static
// SVG document (including optional UTF-8 BOM, whitespace, XML declarations,
// comments, or unsafe <!DOCTYPE svg>/<!ENTITY> declarations that svg.Parse must
// reject with ErrUnsafeXML) while rejecting non-SVG markup such as HTML early.
func sniffSVGPrefix(data []byte, eof bool) svgSniffState {
	i := 0
	// Optional UTF-8 BOM.
	if len(data) >= 3 && data[0] == 0xef && data[1] == 0xbb && data[2] == 0xbf {
		i = 3
	} else if !eof && len(data) > 0 && len(data) < 3 && data[0] == 0xef && (len(data) == 1 || data[1] == 0xbb) {
		return svgSniffMaybe
	}

	for {
		for i < len(data) && isASCIIWhitespace(data[i]) {
			i++
		}
		if i >= len(data) {
			if eof {
				return svgSniffNo
			}
			return svgSniffMaybe
		}
		if data[i] != '<' {
			return svgSniffNo
		}
		rest := data[i:]
		if len(rest) == 1 {
			if eof {
				return svgSniffNo
			}
			return svgSniffMaybe
		}
		switch rest[1] {
		case '?':
			// XML declaration or processing instruction: skip through "?>".
			end := bytes.Index(rest[2:], []byte("?>"))
			if end < 0 {
				if eof {
					return svgSniffNo
				}
				return svgSniffMaybe
			}
			i += 2 + end + 2
			continue

		case '!':
			// Comment <!-- ... --> or XML directive <!DOCTYPE svg / <!ENTITY.
			if bytes.HasPrefix(rest, []byte("<!--")) {
				end := bytes.Index(rest[4:], []byte("-->"))
				if end < 0 {
					if eof {
						return svgSniffNo
					}
					return svgSniffMaybe
				}
				i += 4 + end + 3
				continue
			}
			if !eof && len(rest) < 4 && bytes.HasPrefix([]byte("<!--"), rest) {
				return svgSniffMaybe
			}
			if asciiHasPrefixFold(rest, "<!entity") {
				return svgSniffYes
			}
			if !eof && len(rest) < len("<!entity") && asciiPrefixMatchPartial(rest, "<!entity") {
				return svgSniffMaybe
			}
			if asciiHasPrefixFold(rest, "<!doctype") {
				j := len("<!doctype")
				if j < len(rest) && !isASCIIWhitespace(rest[j]) {
					return svgSniffNo
				}
				for j < len(rest) && isASCIIWhitespace(rest[j]) {
					j++
				}
				return matchSVGRootName(rest, j, eof, true)
			}
			if !eof && len(rest) < len("<!doctype") && asciiPrefixMatchPartial(rest, "<!doctype") {
				return svgSniffMaybe
			}
			return svgSniffNo

		default:
			return matchSVGRootName(rest, 1, eof, false)
		}
	}
}

func looksLikeSVG(data []byte) bool {
	if len(data) > svgSniffLimit {
		return sniffSVGPrefix(data[:svgSniffLimit], false) == svgSniffYes
	}
	return sniffSVGPrefix(data, true) == svgSniffYes
}

func readBoundedImageStream(ctx context.Context, src io.Reader, sizeHint int64, preallocCap int) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	reader := &imageReadContext{ctx: ctx, src: src}
	var header [imageHeaderSniffBytes]byte
	n, err := io.ReadFull(reader, header[:])
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return nil, err
	}
	if n == 0 {
		return nil, fmt.Errorf("ui: image source: %w", image.ErrFormat)
	}
	eof := err == io.EOF || err == io.ErrUnexpectedEOF
	limit := maxImageEncodedBytes
	isSVG := false
	prefix := header[:n]

	if _, ok := matchSourceImageFormat(prefix); !ok {
		state := sniffSVGPrefix(prefix, eof)
		if state == svgSniffMaybe && !eof {
			probe := make([]byte, n, min(svgSniffLimit, 512))
			copy(probe, prefix)
			var chunk [512]byte
			for state == svgSniffMaybe && !eof && len(probe) < svgSniffLimit {
				want := min(len(chunk), svgSniffLimit-len(probe))
				m, readErr := reader.Read(chunk[:want])
				if ctxErr := ctx.Err(); ctxErr != nil {
					return nil, ctxErr
				}
				if m > 0 {
					probe = append(probe, chunk[:m]...)
				} else if readErr == nil {
					// imageReadContext bounds consecutive (0, nil) reads with io.ErrNoProgress.
					continue
				}
				if readErr == io.EOF {
					eof = true
				} else if readErr != nil {
					return nil, readErr
				}
				state = sniffSVGPrefix(probe, eof)
			}
			prefix = probe
		}
		if state != svgSniffYes {
			return nil, fmt.Errorf("ui: image source: %w", image.ErrFormat)
		}
		isSVG = true
		limit = maxSourceSVGBytes
		if sizeHint > int64(limit) {
			return nil, fmt.Errorf("ui: SVG image exceeds %d bytes: %w", limit, ErrImageTooLarge)
		}
	}

	if eof {
		out := make([]byte, len(prefix))
		copy(out, prefix)
		return out, nil
	}
	initial := 4 << 10
	if sizeHint > int64(len(prefix)) && preallocCap > initial {
		initial = max(initial, int(min(sizeHint, int64(min(preallocCap, limit)))))
	}
	var buf bytes.Buffer
	buf.Grow(initial)
	buf.Write(prefix)
	remaining := int64(limit - len(prefix) + 1)
	if _, err := io.Copy(&buf, io.LimitReader(reader, remaining)); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, err
	}
	if buf.Len() > limit {
		if isSVG {
			return nil, fmt.Errorf("ui: SVG image exceeds %d bytes: %w", limit, ErrImageTooLarge)
		}
		return nil, ErrImageTooLarge
	}
	return buf.Bytes(), nil
}

// imageDecodeReader preserves the input's random access and byte reads.
// Embedding a value keeps the reader and cancellation state in one allocation.
type imageDecodeReader struct {
	bytes.Reader
	ctx       context.Context
	byteReads uint
}

const imageDecodeByteCheckInterval = 4096

func (r *imageDecodeReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(p)
}

func (r *imageDecodeReader) ReadAt(p []byte, off int64) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.ReadAt(p, off)
}

func (r *imageDecodeReader) ReadByte() (byte, error) {
	// Byte readers can sit in a decompressor's inner loop. Check on the
	// first call and periodically, so each byte does not pay for ctx.Err.
	if r.byteReads%imageDecodeByteCheckInterval == 0 {
		if err := r.ctx.Err(); err != nil {
			return 0, err
		}
	}
	r.byteReads++
	return r.Reader.ReadByte()
}

func decodeSourceImage(ctx context.Context, data []byte, ignoreOrientation bool, scale float32) (*image.RGBA, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(data) > maxImageEncodedBytes {
		return nil, fmt.Errorf("ui: encoded image exceeds %d bytes: %w", maxImageEncodedBytes, ErrImageTooLarge)
	}
	if format, ok := matchSourceImageFormat(data); ok {
		return format.decodeRGBA(ctx, data, ignoreOrientation)
	}
	if looksLikeSVG(data) {
		return decodeSourceSVG(ctx, data, scale)
	}
	return nil, fmt.Errorf("ui: image source: %w", image.ErrFormat)
}

func decodeSourceSVG(ctx context.Context, data []byte, scale float32) (pixels *image.RGBA, err error) {
	defer func() {
		if failure := recover(); failure != nil {
			pixels = nil
			err = fmt.Errorf("ui: decoding SVG image: %v", failure)
		}
	}()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(data) > maxSourceSVGBytes {
		return nil, fmt.Errorf("ui: SVG image exceeds %d bytes: %w", maxSourceSVGBytes, ErrImageTooLarge)
	}
	vec, err := svg.ParseWithOptions(data, svg.Options{MaxBytes: maxSourceSVGBytes})
	if canceled := ctx.Err(); canceled != nil {
		return nil, canceled
	}
	if err != nil {
		if errors.Is(err, svg.ErrTooLarge) {
			return nil, fmt.Errorf("ui: decoding SVG image: %w: %w", ErrImageTooLarge, err)
		}
		return nil, fmt.Errorf("ui: decoding SVG image: %w", err)
	}
	nw, nh := vec.NaturalSize()
	s := float64(scale)
	if !(s > 0) || math.IsInf(s, 0) {
		s = 1
	}
	fw := math.Round(float64(nw) * s)
	fh := math.Round(float64(nh) * s)
	if nw > 0 && fw < 1 {
		fw = 1
	}
	if nh > 0 && fh < 1 {
		fh = 1
	}
	if math.IsNaN(fw) || math.IsInf(fw, 0) || math.IsNaN(fh) || math.IsInf(fh, 0) ||
		fw > maxSourceImageSide || fh > maxSourceImageSide || fw*fh > maxSourceImagePixels {
		return nil, fmt.Errorf("ui: decoded SVG size %.0fx%.0f: %w", fw, fh, ErrImageTooLarge)
	}
	physW, physH := int(fw), int(fh)
	if err := checkSourceImageSize(physW, physH); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rgba := vec.RasterizeRGBA(physW, physH, false, scene.Color{A: 1})
	if canceled := ctx.Err(); canceled != nil {
		return nil, canceled
	}
	if rgba == nil {
		return nil, fmt.Errorf("ui: rasterizing SVG image %dx%d: %w", physW, physH, ErrImageTooLarge)
	}
	return rgba, nil
}

func checkSourceImageSize(width, height int) error {
	if width <= 0 || height <= 0 {
		return fmt.Errorf("ui: invalid decoded image size %dx%d", width, height)
	}
	if width > maxSourceImageSide || height > maxSourceImageSide || width > maxSourceImagePixels/height {
		return fmt.Errorf("ui: decoded image size %dx%d: %w", width, height, ErrImageTooLarge)
	}
	return nil
}

func (format sourceImageFormat) decodeRGBA(ctx context.Context, data []byte, ignoreOrientation bool) (pixels *image.RGBA, err error) {
	defer func() {
		if failure := recover(); failure != nil {
			pixels = nil
			err = fmt.Errorf("ui: decoding %s image: %v", format.name, failure)
		}
	}()

	reader := &imageDecodeReader{ctx: ctx}
	reader.Reset(data)
	cfg, err := format.config(reader)
	if canceled := ctx.Err(); canceled != nil {
		return nil, canceled
	}
	if err != nil {
		return nil, fmt.Errorf("ui: reading %s image header: %w", format.name, err)
	}
	if err := checkSourceImageSize(cfg.Width, cfg.Height); err != nil {
		return nil, err
	}

	reader.Reset(data)
	src, err := format.decode(reader)
	// A decoder may wrap the read error. Return cancellation itself, and
	// check before allocating or converting the whole image.
	if canceled := ctx.Err(); canceled != nil {
		return nil, canceled
	}
	if err != nil {
		return nil, fmt.Errorf("ui: decoding %s image: %w", format.name, err)
	}
	bounds := src.Bounds()
	if err := checkSourceImageSize(bounds.Dx(), bounds.Dy()); err != nil {
		return nil, err
	}
	canvas := image.Rect(0, 0, cfg.Width, cfg.Height)
	if format.name == "GIF" {
		// gif.Decode validates the first frame against the logical screen
		// before allocating the frame and only decodes that frame.
		if !bounds.In(canvas) {
			return nil, fmt.Errorf("ui: GIF frame %v outside logical canvas %v", bounds, canvas)
		}
		dst := image.NewRGBA(canvas)
		draw.Draw(dst, bounds, src, bounds.Min, draw.Src)
		return dst, nil
	}
	if bounds.Size() != canvas.Size() {
		return nil, fmt.Errorf("ui: %s image header size %v differs from decoded size %v", format.name, canvas.Size(), bounds.Size())
	}
	if format.name == "JPEG" && !ignoreOrientation {
		if direction := jpegOrientation(data); direction > 1 {
			return orientJPEG(src, direction), nil
		}
	}
	if rgba, ok := src.(*image.RGBA); ok && bounds.Min == (image.Point{}) {
		return rgba, nil
	}
	dst := image.NewRGBA(canvas)
	draw.Draw(dst, canvas, src, bounds.Min, draw.Src)
	return dst, nil
}

// jpegOrientation reads the primary image's orientation from the first Exif
// APP1 segment before the first scan. JPEG validation belongs to image/jpeg.
func jpegOrientation(data []byte) int {
	if !bytes.HasPrefix(data, []byte("\xff\xd8")) {
		return 1
	}
	data = data[2:]
	for len(data) > 0 && data[0] == 0xff {
		for len(data) > 0 && data[0] == 0xff {
			data = data[1:]
		}
		if len(data) == 0 {
			break
		}
		marker := data[0]
		data = data[1:]
		switch {
		case marker == 0xda || marker == 0xd9: // SOS or EOI
			return 1
		case marker == 0x01 || marker >= 0xd0 && marker <= 0xd7:
			continue // TEM and restart markers don't carry a length
		case marker == 0 || marker == 0xd8 || len(data) < 2:
			return 1
		}
		size := int(binary.BigEndian.Uint16(data[:2]))
		if size < 2 || size > len(data) {
			break
		}
		payload := data[2:size]
		if marker == 0xe1 && bytes.HasPrefix(payload, []byte("Exif\x00\x00")) {
			return exifOrientation(payload[6:])
		}
		data = data[size:]
	}
	return 1
}

func exifOrientation(data []byte) int {
	if len(data) < 8 {
		return 1
	}
	var order binary.ByteOrder
	switch string(data[:4]) {
	case "II\x2a\x00":
		order = binary.LittleEndian
	case "MM\x00\x2a":
		order = binary.BigEndian
	default:
		return 1
	}
	offset := order.Uint32(data[4:8])
	if offset < 8 || offset > uint32(len(data)-2) {
		return 1
	}
	directory := data[offset:]
	entries := int(order.Uint16(directory[:2]))
	directory = directory[2:]
	// Validate the entries and the terminating next-IFD offset, without
	// following it. Thumbnail and nested directories have their own tags.
	const entrySize = 12
	if entries*entrySize+4 > len(directory) {
		return 1
	}
	for i := range entries {
		entry := directory[i*entrySize:][:entrySize]
		if order.Uint16(entry[:2]) != 0x0112 {
			continue
		}
		// The tag is precisely one SHORT, stored inline in the entry.
		if order.Uint16(entry[2:4]) != 3 || order.Uint32(entry[4:8]) != 1 {
			return 1
		}
		direction := int(order.Uint16(entry[8:10]))
		if direction >= 1 && direction <= 8 {
			return direction
		}
		return 1
	}
	return 1
}

func orientJPEG(src image.Image, direction int) *image.RGBA {
	b := src.Bounds()
	origin, size := b.Min, b.Size()
	stepX, stepY := image.Pt(1, 0), image.Pt(0, 1)
	switch direction {
	case 2, 3, 7, 8:
		origin.X, stepX.X = b.Max.X-1, -1
	}
	switch direction {
	case 3, 4, 6, 7:
		origin.Y, stepY.Y = b.Max.Y-1, -1
	}
	if direction >= 5 {
		size.X, size.Y = size.Y, size.X
		stepX, stepY = stepY, stepX
	}

	// Write straight into the final RGBA, avoiding an unrotated RGBA copy.
	sample := func(x, y int) color.RGBA64 {
		r, g, b, a := src.At(x, y).RGBA()
		return color.RGBA64{R: uint16(r), G: uint16(g), B: uint16(b), A: uint16(a)}
	}
	if fast, ok := src.(image.RGBA64Image); ok {
		sample = fast.RGBA64At
	}
	dst := image.NewRGBA(image.Rectangle{Max: size})
	for y := range size.Y {
		point := origin.Add(stepY.Mul(y))
		for x := range size.X {
			dst.SetRGBA64(x, y, sample(point.X, point.Y))
			point = point.Add(stepX)
		}
	}
	return dst
}
