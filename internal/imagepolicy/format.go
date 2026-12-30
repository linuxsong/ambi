// Package imagepolicy provides stdlib-only image container sniffing, shared
// input admission constants, and zero-reencode orientation neutralization plans
// reusable across desktop Go and js/wasm workers.
package imagepolicy

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"math"
)

const (
	// MaxEncodedBytes limits encoded image payloads to 32 MiB.
	// This input admission limit is decoupled from GPU texture dimension limits.
	MaxEncodedBytes = 32 << 20
	// SniffHeaderBytes is the prefix length required to classify all supported
	// and explicitly rejected container formats, including WebP VP8X flags at byte 20.
	SniffHeaderBytes = 21
	// MaxImageDimension limits either pixel side to 8192 px at input decode time.
	MaxImageDimension = 8192
	// MaxImagePixels limits total decoded pixels to 32,000,000 (32 MP).
	MaxImagePixels = 32_000_000
)

var (
	// ErrImageTooLarge indicates an image exceeds dimension or pixel limits.
	ErrImageTooLarge = errors.New("imagepolicy: image too large")
	// ErrMalformedContainer indicates container framing or EXIF metadata is corrupt.
	ErrMalformedContainer = errors.New("imagepolicy: malformed container")
	// ErrUnsupportedContainer indicates a recognized container is not handled by an operation.
	ErrUnsupportedContainer = errors.New("imagepolicy: unsupported container")
	// ErrInvalidPatchPlan indicates a PatchPlan violates ordering, bounds, or length invariants.
	ErrInvalidPatchPlan = errors.New("imagepolicy: invalid patch plan")
)

// Format identifies a sniffed image container format.
type Format uint8

const (
	FormatUnknown Format = iota
	FormatPNG
	FormatJPEG
	FormatGIF
	FormatWebP
	FormatBMP
	FormatTIFF
)

// String returns the canonical lowercase format name, or "" for FormatUnknown.
func (f Format) String() string {
	switch f {
	case FormatPNG:
		return "png"
	case FormatJPEG:
		return "jpeg"
	case FormatGIF:
		return "gif"
	case FormatWebP:
		return "webp"
	case FormatBMP:
		return "bmp"
	case FormatTIFF:
		return "tiff"
	default:
		return ""
	}
}

// IsSupported reports whether f is one of the six allowed input container formats.
func (f Format) IsSupported() bool {
	return f >= FormatPNG && f <= FormatTIFF
}

// SniffFormat classifies hdr using at most SniffHeaderBytes (21 bytes).
// Animated WebP (VP8X animation bit 0x02), truncated VP8X headers, AVIF, HEIC,
// and unknown containers return FormatUnknown.
func SniffFormat(hdr []byte) Format {
	if len(hdr) >= 8 && string(hdr[:8]) == pngSignature {
		return FormatPNG
	}
	if len(hdr) >= 2 && hdr[0] == 0xff && hdr[1] == 0xd8 {
		return FormatJPEG
	}
	if len(hdr) >= 6 && (string(hdr[:6]) == "GIF87a" || string(hdr[:6]) == "GIF89a") {
		return FormatGIF
	}
	if len(hdr) >= 2 && hdr[0] == 'B' && hdr[1] == 'M' {
		return FormatBMP
	}
	if len(hdr) >= 4 && (string(hdr[:4]) == "II\x2a\x00" || string(hdr[:4]) == "MM\x00\x2a") {
		return FormatTIFF
	}
	return sniffStaticWebP(hdr)
}

func sniffStaticWebP(hdr []byte) Format {
	if len(hdr) < 16 || string(hdr[:4]) != "RIFF" || string(hdr[8:12]) != "WEBP" {
		return FormatUnknown
	}
	switch string(hdr[12:16]) {
	case "VP8 ", "VP8L":
		return FormatWebP
	case "VP8X":
		if len(hdr) < SniffHeaderBytes || hdr[20]&webpFlagAnimation != 0 {
			return FormatUnknown
		}
		return FormatWebP
	default:
		return FormatUnknown
	}
}

// CheckDimensions validates pixel dimensions against positive bounds,
// MaxImageDimension, and MaxImagePixels without integer overflow.
func CheckDimensions(width, height int) error {
	if width <= 0 || height <= 0 {
		return image.ErrFormat
	}
	if width > MaxImageDimension || height > MaxImageDimension {
		return ErrImageTooLarge
	}
	if int64(width)*int64(height) > MaxImagePixels {
		return ErrImageTooLarge
	}
	return nil
}

// ParseHeaderDimensions extracts pixel dimensions without decoding full pixel
// planes. Like png/jpeg/gif.DecodeConfig, it accepts header prefixes without
// requiring full container lengths; full framing and zero-pad validation are
// enforced by PlanNeutralizeOrientation. It supports PNG, JPEG, GIF, and static
// WebP using stdlib parsers and RFC 9649 WebP header parsing. BMP and TIFF
// return ErrUnsupportedContainer so callers inspect them with x/image/{bmp,tiff}
// where available.
func ParseHeaderDimensions(data []byte) (format Format, width, height int, err error) {
	format = SniffFormat(data)
	switch format {
	case FormatPNG:
		cfg, cfgErr := png.DecodeConfig(bytes.NewReader(data))
		return format, cfg.Width, cfg.Height, cfgErr
	case FormatJPEG:
		cfg, cfgErr := jpeg.DecodeConfig(bytes.NewReader(data))
		return format, cfg.Width, cfg.Height, cfgErr
	case FormatGIF:
		cfg, cfgErr := gif.DecodeConfig(bytes.NewReader(data))
		return format, cfg.Width, cfg.Height, cfgErr
	case FormatWebP:
		w, h, webpErr := parseWebPHeaderDimensions(data)
		return format, w, h, webpErr
	case FormatBMP, FormatTIFF:
		return format, 0, 0, fmt.Errorf("%w: %s header parsing requires external decoder", ErrUnsupportedContainer, format)
	default:
		return FormatUnknown, 0, 0, image.ErrFormat
	}
}

func parseWebPHeaderDimensions(data []byte) (width, height int, err error) {
	if len(data) < 20 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
		return 0, 0, fmt.Errorf("%w: truncated webp header", ErrMalformedContainer)
	}
	riffSize := uint64(binary.LittleEndian.Uint32(data[4:8]))
	chunkSize := uint64(binary.LittleEndian.Uint32(data[16:20]))
	if riffSize < 12+chunkSize+(chunkSize&1) {
		return 0, 0, fmt.Errorf("%w: webp RIFF size %d smaller than primary chunk %d", ErrMalformedContainer, riffSize, chunkSize)
	}
	switch string(data[12:16]) {
	case "VP8X":
		if len(data) < 30 || chunkSize != 10 {
			return 0, 0, fmt.Errorf("%w: invalid VP8X header", ErrMalformedContainer)
		}
		if data[20]&webpFlagAnimation != 0 {
			return 0, 0, fmt.Errorf("%w: animated webp is not supported", image.ErrFormat)
		}
		width = 1 + int(uint32(data[24])|uint32(data[25])<<8|uint32(data[26])<<16)
		height = 1 + int(uint32(data[27])|uint32(data[28])<<8|uint32(data[29])<<16)
		if uint64(width)*uint64(height) > math.MaxUint32 {
			return 0, 0, fmt.Errorf("%w: VP8X canvas pixel count %dx%d exceeds uint32", ErrMalformedContainer, width, height)
		}
		return width, height, nil
	case "VP8L":
		if len(data) < 25 || chunkSize < 5 || data[20] != 0x2f {
			return 0, 0, fmt.Errorf("%w: invalid VP8L header", ErrMalformedContainer)
		}
		bits := binary.LittleEndian.Uint32(data[21:25])
		if bits>>29 != 0 {
			return 0, 0, fmt.Errorf("%w: invalid VP8L version bits %d", ErrMalformedContainer, bits>>29)
		}
		width = 1 + int(bits&0x3fff)
		height = 1 + int((bits>>14)&0x3fff)
		return width, height, nil
	case "VP8 ":
		if len(data) < 30 || chunkSize < 10 {
			return 0, 0, fmt.Errorf("%w: invalid VP8 header", ErrMalformedContainer)
		}
		if data[20]&0x01 != 0 || data[23] != 0x9d || data[24] != 0x01 || data[25] != 0x2a {
			return 0, 0, fmt.Errorf("%w: invalid VP8 keyframe header", ErrMalformedContainer)
		}
		width = int(binary.LittleEndian.Uint16(data[26:28]) & 0x3fff)
		height = int(binary.LittleEndian.Uint16(data[28:30]) & 0x3fff)
		if width == 0 || height == 0 {
			return 0, 0, fmt.Errorf("%w: VP8 zero dimension %dx%d", ErrMalformedContainer, width, height)
		}
		return width, height, nil
	default:
		return 0, 0, fmt.Errorf("%w: unknown webp primary chunk", ErrMalformedContainer)
	}
}
