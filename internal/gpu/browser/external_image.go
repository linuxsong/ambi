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
	allowSwapped      bool
	patchOps          []PatchOp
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
	if errors.Is(err, imagepolicy.ErrUnsupportedContainer) {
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
	allowSwapped := format == imagepolicy.FormatJPEG && !opts.IgnoreOrientation && jpegSwapsDimensions(data, patchPlan)
	neutralize := format != imagepolicy.FormatJPEG || opts.IgnoreOrientation
	if !neutralize {
		patchPlan.Ops = nil
		patchPlan.OutputLen = patchPlan.InputLen
	}
	return externalDecodePlan{
		format:            format,
		mime:              externalImageMIME(format),
		width:             width,
		height:            height,
		ignoreOrientation: opts.IgnoreOrientation,
		allowSwapped:      allowSwapped,
		patchOps:          externalPatchOps(patchPlan),
	}, nil
}

func jpegSwapsDimensions(data []byte, plan imagepolicy.PatchPlan) bool {
	for _, op := range plan.Ops {
		if op.End-op.Start != 2 || len(op.Replacement) != 2 || op.End > uint64(len(data)) {
			continue
		}
		value := uint16(data[op.Start])<<8 | uint16(data[op.Start+1])
		if op.Replacement[0] == 1 {
			value = uint16(data[op.Start+1])<<8 | uint16(data[op.Start])
		}
		if value >= 5 && value <= 8 {
			return true
		}
	}
	return false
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

func (p externalDecodePlan) validateDecodedDimensions(width, height int) error {
	if width == p.width && height == p.height {
		return nil
	}
	if p.allowSwapped && width == p.height && height == p.width {
		return nil
	}
	return fmt.Errorf("%w: decoded dimensions %dx%d do not match header dimensions %dx%d", image.ErrFormat, width, height, p.width, p.height)
}
