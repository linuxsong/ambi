package imagepolicy

import (
	"fmt"
	"image"
	"slices"
)

// ByteOp represents either a byte-range deletion or an equal-length in-place
// replacement within an encoded container. Insertions are disallowed so callers
// can assemble output buffers from source slices without full copies.
type ByteOp struct {
	Start       uint64
	End         uint64
	Replacement []byte
}

// PatchPlan is a validated sequence of non-overlapping ByteOps ordered by
// ascending Start offset. NewPatchPlan defensively clones ops and replacement
// slices; callers must not mutate a PatchPlan after construction, and Apply
// re-validates it before materializing output.
type PatchPlan struct {
	InputLen  uint64
	OutputLen uint64
	Ops       []ByteOp
}

// NewPatchPlan validates ops against inputLen, clones ops and replacement byte
// slices, and computes OutputLen.
func NewPatchPlan(inputLen uint64, ops []ByteOp) (PatchPlan, error) {
	outputLen, err := validateOps(inputLen, ops)
	if err != nil {
		return PatchPlan{}, err
	}
	var cloned []ByteOp
	if len(ops) > 0 {
		cloned = make([]ByteOp, len(ops))
		for i, op := range ops {
			cloned[i] = ByteOp{
				Start:       op.Start,
				End:         op.End,
				Replacement: slices.Clone(op.Replacement),
			}
		}
	}
	return PatchPlan{
		InputLen:  inputLen,
		OutputLen: outputLen,
		Ops:       cloned,
	}, nil
}

// Validate verifies all structural invariants of p, including OutputLen.
func (p PatchPlan) Validate() error {
	wantOutputLen, err := validateOps(p.InputLen, p.Ops)
	if err != nil {
		return err
	}
	if p.OutputLen != wantOutputLen {
		return fmt.Errorf("%w: output length %d does not match expected %d", ErrInvalidPatchPlan, p.OutputLen, wantOutputLen)
	}
	return nil
}

func validateOps(inputLen uint64, ops []ByteOp) (uint64, error) {
	var prevEnd uint64
	var deleted uint64
	for i, op := range ops {
		if op.Start >= op.End {
			return 0, fmt.Errorf("%w: op %d has empty or inverted range [%d, %d)", ErrInvalidPatchPlan, i, op.Start, op.End)
		}
		if op.End > inputLen {
			return 0, fmt.Errorf("%w: op %d range [%d, %d) exceeds input length %d", ErrInvalidPatchPlan, i, op.Start, op.End, inputLen)
		}
		if i > 0 && op.Start < prevEnd {
			return 0, fmt.Errorf("%w: op %d starts at %d before previous end %d", ErrInvalidPatchPlan, i, op.Start, prevEnd)
		}
		span := op.End - op.Start
		if len(op.Replacement) > 0 {
			if uint64(len(op.Replacement)) != span {
				return 0, fmt.Errorf("%w: op %d replacement length %d != range span %d", ErrInvalidPatchPlan, i, len(op.Replacement), span)
			}
		} else {
			deleted += span
		}
		prevEnd = op.End
	}
	return inputLen - deleted, nil
}

// Apply validates plan against len(src) and materializes the patched bytes in a
// single allocation of plan.OutputLen bytes.
func Apply(src []byte, plan PatchPlan) ([]byte, error) {
	if err := plan.Validate(); err != nil {
		return nil, err
	}
	if uint64(len(src)) != plan.InputLen {
		return nil, fmt.Errorf("%w: source length %d != plan input length %d", ErrInvalidPatchPlan, len(src), plan.InputLen)
	}
	out := make([]byte, int(plan.OutputLen))
	var srcPos, dstPos uint64
	for _, op := range plan.Ops {
		dstPos += uint64(copy(out[dstPos:], src[srcPos:op.Start]))
		if len(op.Replacement) > 0 {
			dstPos += uint64(copy(out[dstPos:], op.Replacement))
		}
		srcPos = op.End
	}
	copy(out[dstPos:], src[srcPos:])
	return out, nil
}

// PlanNeutralizeOrientation builds a zero-reencode PatchPlan that neutralizes
// embedded EXIF orientation according to sniffed container bytes (never MIME or
// filename). Fail-closed validation covers the container framing needed to
// locate patch offsets safely: JPEG markers through the first SOS header
// (leaving entropy-coded scan data and trailing bytes such as Motion Photo
// payloads intact), PNG chunk framing with leading IHDR and trailing IEND, and
// WebP RIFF/chunk bounds with zero odd-size padding. Full pixel-stream decoding
// and secondary semantic/CRC validation remain the responsibility of downstream
// decoders.
//
// Callers enforce MaxEncodedBytes at read time. GIF and BMP carry no embedded
// EXIF orientation and return an empty plan. TIFF returns
// ErrUnsupportedContainer because TIFF orientation is not routed through
// browser createImageBitmap neutralization.
func PlanNeutralizeOrientation(data []byte) (PatchPlan, error) {
	switch SniffFormat(data) {
	case FormatJPEG:
		return planJPEGNeutralizeOrientation(data)
	case FormatPNG:
		return planPNGStripEXIF(data)
	case FormatWebP:
		return planWebPStripEXIF(data)
	case FormatGIF, FormatBMP:
		return NewPatchPlan(uint64(len(data)), nil)
	case FormatTIFF:
		return PatchPlan{}, fmt.Errorf("%w: tiff orientation neutralization is not supported", ErrUnsupportedContainer)
	default:
		return PatchPlan{}, image.ErrFormat
	}
}
