// Package webglyph defines the pure standard-library contract between
// internal/text and web platform glyph providers (ADR-084 Stage 3A-1).
// It has zero repository dependencies and never imports syscall/js.
package webglyph

import (
	"math"
	"unicode/utf8"
)

// MaxDimensionPx is the hard upper bound on the width and height of a single
// rasterized glyph or cluster bitmap in physical pixels.
const MaxDimensionPx = 1024

// MaxCoordPx bounds finite bearing and advance coordinates so integer pixel
// conversions (floor/ceil to int or int32) cannot overflow on 32-bit or
// 64-bit targets.
const MaxCoordPx = 1 << 20

// Style describes the font selection and physical-pixel sizing for a web glyph
// rasterization request. SizePx already includes display scaling and must not
// be multiplied by DPR again.
type Style struct {
	FontStack []string
	SizePx    float32
	Weight    uint16
	Italic    bool
	Lang      string
	DPR       float32
}

// ColorMode selects the pixel representation required from a Provider.
type ColorMode uint8

const (
	ColorModeMono ColorMode = iota
	ColorModeColor
)

// Request describes one text cluster run to rasterize via a web platform glyph
// provider. ClusterStarts holds Go's authoritative UAX #29 grapheme cluster
// byte offsets within Text (strictly increasing, starting at 0, and strictly
// less than len(Text)).
type Request struct {
	Style         Style
	Text          string
	ClusterStarts []uint32
	RightToLeft   bool
	ColorMode     ColorMode
}

// Status reports the explicit five-state outcome of a Rasterize call.
// StatusPending means the font or glyph source is not yet ready and must never
// be negatively cached or committed to a scene.
type Status uint8

const (
	StatusReady Status = iota
	StatusPending
	StatusNoInk
	StatusTooLarge
	StatusRejected
)

// Result holds the tightly packed row-major raster payload and cluster advance
// prefixes of a Request. When Color is false, Pixels holds 8-bit alpha coverage
// (Width * Height bytes). When Color is true, Pixels holds premultiplied RGBA
// (Width * Height * 4 bytes). BearingX is the horizontal offset from the pen
// position to the bitmap left edge (+x right, physical px). BearingY is the
// vertical offset from the baseline to the bitmap top edge (+y up, physical px).
// Ascent and Descent are font metrics in physical px, positive above and below
// the alphabetic baseline respectively.
// ClusterPrefixes accumulates in reading order, has length len(ClusterStarts)+1,
// starts at 0, is monotonically non-decreasing, and ends at Advance.
type Result struct {
	Pixels          []byte
	Width           int
	Height          int
	BearingX        float32
	BearingY        float32
	Ascent          float32
	Descent         float32
	Advance         float32
	ClusterPrefixes []float32
	Color           bool
	Status          Status
}

// Provider rasterizes web system fallback glyphs or color emoji runs.
// Implementations must be safe for concurrent use, and returned Pixels and
// ClusterPrefixes slices must not be retained or mutated by subsequent calls.
// An archived epoch may continue calling its original Provider for
// re-rasterization after provider replacement or clearing until FontSystem.Close.
type Provider interface {
	Rasterize(Request) Result
}

// ValidRequest reports whether req satisfies the structural preconditions for a
// web glyph rasterization request.
func ValidRequest(req Request) bool {
	if req.Text == "" || !utf8.ValidString(req.Text) || !isPositiveFinite(req.Style.SizePx) {
		return false
	}
	if !isFinite(req.Style.DPR) || req.Style.DPR < 0 {
		return false
	}
	if req.ColorMode > ColorModeColor {
		return false
	}
	if len(req.ClusterStarts) == 0 || req.ClusterStarts[0] != 0 {
		return false
	}
	textLen := uint64(len(req.Text))
	for i, start := range req.ClusterStarts {
		if uint64(start) >= textLen || !utf8.RuneStart(req.Text[start]) {
			return false
		}
		if i > 0 && start <= req.ClusterStarts[i-1] {
			return false
		}
	}
	return true
}

// ValidateResult reports whether res is a valid, drawable StatusReady payload
// for req. Non-ready statuses, non-finite or out-of-range metrics, non-positive
// or oversized dimensions (> MaxDimensionPx), mismatched pixel buffer lengths,
// and invalid or non-monotonic cluster prefixes are rejected atomically.
func ValidateResult(req Request, res Result) bool {
	if res.Status != StatusReady || !ValidRequest(req) {
		return false
	}
	if res.Width <= 0 || res.Height <= 0 || res.Width > MaxDimensionPx || res.Height > MaxDimensionPx {
		return false
	}
	bpp := int64(1)
	if res.Color {
		bpp = 4
	}
	wantPixels := int64(res.Width) * int64(res.Height) * bpp
	if int64(len(res.Pixels)) != wantPixels {
		return false
	}
	if !isSafeCoord(res.BearingX) || !isSafeCoord(res.BearingY) || !isSafeCoord(res.Advance) || res.Advance < 0 {
		return false
	}
	if !isSafeCoord(res.Ascent) || !isSafeCoord(res.Descent) || res.Ascent < 0 || res.Descent < 0 || (res.Ascent == 0 && res.Descent == 0) {
		return false
	}
	if (req.ColorMode == ColorModeMono) == res.Color {
		return false
	}
	return validClusterPrefixes(res.ClusterPrefixes, len(req.ClusterStarts), res.Advance)
}

func validClusterPrefixes(prefixes []float32, clusterCount int, advance float32) bool {
	if len(prefixes) != clusterCount+1 {
		return false
	}
	if !isFinite(prefixes[0]) || prefixes[0] != 0 {
		return false
	}
	for i := 1; i < len(prefixes); i++ {
		if !isFinite(prefixes[i]) || prefixes[i] < prefixes[i-1] {
			return false
		}
	}
	return prefixes[len(prefixes)-1] == advance
}

func isFinite(v float32) bool {
	f := float64(v)
	return !math.IsNaN(f) && !math.IsInf(f, 0)
}

func isPositiveFinite(v float32) bool {
	return v > 0 && isFinite(v)
}

func isSafeCoord(v float32) bool {
	return isFinite(v) && math.Abs(float64(v)) <= MaxCoordPx
}
