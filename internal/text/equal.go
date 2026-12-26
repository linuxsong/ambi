package text

import (
	"math"
	"slices"
)

func eqF32(a, b float32) bool {
	if a == b {
		return true
	}
	return math.IsNaN(float64(a)) && math.IsNaN(float64(b))
}

func eqF64(a, b float64) bool {
	if a == b {
		return true
	}
	return math.IsNaN(a) && math.IsNaN(b)
}

func runEqual(a, b Run) bool {
	return a.End == b.End &&
		a.Weight == b.Weight &&
		a.Mono == b.Mono &&
		a.Italic == b.Italic &&
		eqF32(a.Size, b.Size) &&
		a.Lang == b.Lang &&
		a.Family == b.Family &&
		eqF32(a.PadStart, b.PadStart) &&
		eqF32(a.PadEnd, b.PadEnd)
}

func styleEqual(a, b Style) bool {
	return eqF32(a.Size, b.Size) &&
		a.Weight == b.Weight &&
		a.Mono == b.Mono &&
		a.Italic == b.Italic &&
		a.BoldText == b.BoldText &&
		a.FallbackRightToLeft == b.FallbackRightToLeft &&
		eqF32(a.Scale, b.Scale) &&
		a.Lang == b.Lang &&
		a.Family == b.Family
}

func layoutOptionsEqual(a, b LayoutOptions) bool {
	return eqF32(a.MaxWidth, b.MaxWidth) &&
		a.Wrap == b.Wrap &&
		a.BreakWords == b.BreakWords &&
		a.NoHangTrailingSpace == b.NoHangTrailingSpace &&
		a.MaxLines == b.MaxLines &&
		a.Ellipsis == b.Ellipsis &&
		eqF32(a.LineHeight, b.LineHeight)
}

func glyphEqual(a, b Glyph) bool {
	return a.Face == b.Face &&
		a.ID == b.ID &&
		eqF32(a.X, b.X) &&
		eqF32(a.Y, b.Y) &&
		eqF32(a.Advance, b.Advance) &&
		a.rtl == b.rtl &&
		a.Cluster == b.Cluster &&
		a.Run == b.Run &&
		eqF32(a.Size, b.Size)
}

func lineExtraEqual(a, b *lineExtra) bool {
	if a == b {
		return true
	}
	if a == nil || b == nil || len(a.glyphAdv) != len(b.glyphAdv) {
		return false
	}
	for i := range a.glyphAdv {
		ag, bg := a.glyphAdv[i], b.glyphAdv[i]
		if !eqF32(ag.left, bg.left) ||
			!eqF32(ag.right, bg.right) ||
			!eqF32(ag.rawLeft, bg.rawLeft) ||
			!eqF32(ag.rawRight, bg.rawRight) {
			return false
		}
	}
	return true
}

func lineEqual(a, b *Line, checkSrc bool) bool {
	if a == b {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	if a.Start != b.Start ||
		a.End != b.End ||
		a.RightToLeft != b.RightToLeft ||
		a.hangingSpace != b.hangingSpace ||
		a.ellipsis != b.ellipsis ||
		!eqF32(a.Width, b.Width) ||
		!eqF32(a.InkLeft, b.InkLeft) ||
		!eqF32(a.InkRight, b.InkRight) ||
		!eqF32(a.GlyphLeft, b.GlyphLeft) ||
		!eqF32(a.GlyphRight, b.GlyphRight) ||
		!eqF32(a.Ascent, b.Ascent) ||
		!eqF32(a.Descent, b.Descent) ||
		!eqF64(a.top, b.top) ||
		!eqF32(a.Height, b.Height) ||
		!eqF32(a.Baseline, b.Baseline) ||
		!eqF32(a.above, b.above) ||
		!eqF32(a.startPen, b.startPen) ||
		(checkSrc && a.src != b.src) ||
		len(a.Glyphs) != len(b.Glyphs) ||
		!lineExtraEqual(a.extra, b.extra) {
		return false
	}
	for i := range a.Glyphs {
		if !glyphEqual(a.Glyphs[i], b.Glyphs[i]) {
			return false
		}
	}
	return true
}

// ParagraphEqual reports whether two laid-out paragraphs have identical
// exported and internal layout fields.
func ParagraphEqual(a, b *Paragraph) bool {
	return paragraphEqual(a, b, true)
}

func paragraphEqual(a, b *Paragraph, checkSrc bool) bool {
	if a == b {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	if !eqF32(a.Width, b.Width) ||
		!eqF32(a.Height, b.Height) ||
		!eqF32(a.LineHeight, b.LineHeight) ||
		a.Truncated != b.Truncated ||
		a.EmptyRightToLeft != b.EmptyRightToLeft ||
		!eqF32(a.Baseline, b.Baseline) ||
		a.truncHeadMask != b.truncHeadMask ||
		a.truncMask != b.truncMask ||
		!slices.Equal(a.truncSlow, b.truncSlow) ||
		len(a.Lines) != len(b.Lines) {
		return false
	}
	for i := range a.Lines {
		if !lineEqual(&a.Lines[i], &b.Lines[i], checkSrc) {
			return false
		}
	}
	return true
}

// BlocksEqual reports whether two Blocks hold semantically identical text,
// styling, options, paragraph structure, and laid-out paragraphs, ignoring
// runtime cache/stat fields (fs, gen, reshaped, rebroken, remapped, runBuf, sh).
func BlocksEqual(a, b *Blocks) bool {
	if a == b {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	if a.s != b.s ||
		len(a.runs) != len(b.runs) ||
		!styleEqual(a.st, b.st) ||
		!layoutOptionsEqual(a.opt, b.opt) ||
		!eqF32(a.width, b.width) ||
		!eqF64(a.height, b.height) ||
		a.lines != b.lines ||
		len(a.paras) != len(b.paras) {
		return false
	}
	for i := range a.runs {
		if !runEqual(a.runs[i], b.runs[i]) {
			return false
		}
	}
	for i := range a.paras {
		ap, bp := &a.paras[i], &b.paras[i]
		if ap.start != bp.start ||
			!eqF64(ap.top, bp.top) ||
			!eqF64(ap.height, bp.height) ||
			ap.run != bp.run ||
			ap.nRuns != bp.nRuns ||
			!paragraphEqual(ap.p, bp.p, false) {
			return false
		}
	}
	return true
}
