package browser

import (
	"errors"
	"fmt"
	"image"

	"github.com/linuxsong/ambi/internal/imagepolicy"
)

// ErrFallbackCPU requests decoding through the CPU image pipeline because the
// browser path cannot safely preserve the required orientation semantics.
var ErrFallbackCPU = errors.New("gpu/browser: external image requires CPU fallback")

// ExternalDecodeOptions controls browser-native image decoding.
type ExternalDecodeOptions struct {
	IgnoreOrientation bool
}

// PatchOp deletes [Start, End) from the encoded source, or replaces it with an
// equal-length Replacement. Unmodified source spans are read directly from the
// original byte view, so no full encoded-image copy is required.
type PatchOp struct {
	Start       uint32
	End         uint32
	Replacement []byte
}

type externalDecodePlan struct {
	format            imagepolicy.Format
	mime              string
	width             int
	height            int
	ignoreOrientation bool
	// allowSwapped accepts decoded dimensions with width and height exchanged.
	// requireSwapped additionally rejects the unswapped size: every EXIF
	// orientation the browser must apply is a 90-degree rotation (5..8).
	allowSwapped   bool
	requireSwapped bool
	// preserveOrientation tells the Worker that dropping imageOrientation
	// would upload an unrotated bitmap, so an unsupported option must fall back.
	preserveOrientation bool
	patchOps            []PatchOp
}

func prepareExternalDecode(data []byte, opts ExternalDecodeOptions) (externalDecodePlan, error) {
	if len(data) == 0 {
		return externalDecodePlan{}, image.ErrFormat
	}
	if len(data) > imagepolicy.MaxEncodedBytes {
		return externalDecodePlan{}, fmt.Errorf("%w: encoded payload is %d bytes, limit is %d", imagepolicy.ErrImageTooLarge, len(data), imagepolicy.MaxEncodedBytes)
	}
	format := imagepolicy.SniffFormat(data)
	if format == imagepolicy.FormatTIFF {
		return externalDecodePlan{}, fmt.Errorf("%w: tiff orientation requires CPU decoding", ErrFallbackCPU)
	}
	if !format.IsSupported() {
		return externalDecodePlan{}, image.ErrFormat
	}
	parsedFormat, width, height, err := imagepolicy.ParseHeaderDimensions(data)
	if errors.Is(err, imagepolicy.ErrMalformedContainer) || errors.Is(err, imagepolicy.ErrUnsupportedContainer) {
		return externalDecodePlan{}, fmt.Errorf("%w: %w", ErrFallbackCPU, err)
	}
	if err != nil {
		return externalDecodePlan{}, err
	}
	if parsedFormat != format {
		return externalDecodePlan{}, image.ErrFormat
	}
	if err := imagepolicy.CheckDimensions(width, height); err != nil {
		return externalDecodePlan{}, err
	}
	patchPlan, err := imagepolicy.PlanNeutralizeOrientation(data)
	if errors.Is(err, imagepolicy.ErrMalformedContainer) || errors.Is(err, imagepolicy.ErrUnsupportedContainer) {
		return externalDecodePlan{}, fmt.Errorf("%w: %w", ErrFallbackCPU, err)
	}
	if err != nil {
		return externalDecodePlan{}, err
	}
	honorJPEGOrientation := format == imagepolicy.FormatJPEG && !opts.IgnoreOrientation
	anySwap, allSwap := false, false
	if honorJPEGOrientation {
		anySwap, allSwap = jpegOrientationSwaps(data, patchPlan)
	}
	preserveOrientation := honorJPEGOrientation && len(patchPlan.Ops) > 0
	neutralize := format != imagepolicy.FormatJPEG || opts.IgnoreOrientation
	if !neutralize {
		patchPlan.Ops = nil
		patchPlan.OutputLen = patchPlan.InputLen
	}
	return externalDecodePlan{
		format:              format,
		mime:                externalImageMIME(format),
		width:               width,
		height:              height,
		ignoreOrientation:   opts.IgnoreOrientation,
		allowSwapped:        anySwap,
		requireSwapped:      allSwap,
		preserveOrientation: preserveOrientation,
		patchOps:            externalPatchOps(patchPlan),
	}, nil
}

// jpegOrientationSwaps reports whether any, and whether every, EXIF
// orientation the plan would neutralize is a 90-degree rotation (values 5..8)
// that exchanges width and height. Neither is true for an empty plan.
func jpegOrientationSwaps(data []byte, plan imagepolicy.PatchPlan) (anySwap, allSwap bool) {
	total, swapped := 0, 0
	for _, op := range plan.Ops {
		if op.End-op.Start != 2 || len(op.Replacement) != 2 || op.End > uint64(len(data)) {
			continue
		}
		value := uint16(data[op.Start])<<8 | uint16(data[op.Start+1])
		if op.Replacement[0] == 1 {
			value = uint16(data[op.Start+1])<<8 | uint16(data[op.Start])
		}
		total++
		if value >= 5 && value <= 8 {
			swapped++
		}
	}
	return swapped > 0, total > 0 && swapped == total
}

func externalImageMIME(format imagepolicy.Format) string {
	switch format {
	case imagepolicy.FormatPNG:
		return "image/png"
	case imagepolicy.FormatJPEG:
		return "image/jpeg"
	case imagepolicy.FormatGIF:
		return "image/gif"
	case imagepolicy.FormatWebP:
		return "image/webp"
	default:
		return "application/octet-stream"
	}
}

func externalPatchOps(plan imagepolicy.PatchPlan) []PatchOp {
	if len(plan.Ops) == 0 {
		return nil
	}
	ops := make([]PatchOp, len(plan.Ops))
	for i, op := range plan.Ops {
		ops[i] = PatchOp{Start: uint32(op.Start), End: uint32(op.End), Replacement: op.Replacement}
	}
	return ops
}

// validateDecodedDimensions checks the decoded bitmap size against the header.
// allowSwapped already covers requireSwapped, which only removes the unswapped
// size from the accepted set.
func (p externalDecodePlan) validateDecodedDimensions(width, height int) error {
	same := width == p.width && height == p.height
	swapped := width == p.height && height == p.width
	if (same && !p.requireSwapped) || (swapped && p.allowSwapped) {
		return nil
	}
	err := fmt.Errorf("%w: decoded dimensions %dx%d do not match header dimensions %dx%d", image.ErrFormat, width, height, p.width, p.height)
	if same && p.requireSwapped {
		// The browser ignored a rotating EXIF orientation instead of applying it.
		return fmt.Errorf("%w: browser did not apply EXIF orientation: %w", ErrFallbackCPU, err)
	}
	return err
}
