package uibridge

import "sync/atomic"

// PathSink receives path commands during construction of an immutable sealed path.
type PathSink interface {
	MoveTo(x, y float32)
	LineTo(x, y float32)
	QuadTo(cx, cy, x, y float32)
	CubicTo(c1x, c1y, c2x, c2y, x, y float32)
	Close()
}

// SealedPath is an opaque handle to a completed immutable path owned by ui.
type SealedPath any

// SealedColor represents sRGB straight-alpha RGBA components across packages.
type SealedColor struct {
	R, G, B, A float32
}

// PathDerivedStats reports derived path cache diagnostics for a window.
type PathDerivedStats struct {
	BoundsHits      uint64
	BoundsMisses    uint64
	BoundsFallbacks uint64
	KeyHits         uint64
	KeyMisses       uint64
	KeyFallbacks    uint64
	CommandScans    uint64
	Disqualified    uint64
	Evictions       uint64
	ActiveSlots     int
	CapacitySlots   int
	Bytes           int
	PathOutlines    int
	PathRasters     int
	IDExhausted     bool
}

// PathCacheStats reports pixel and geometry-index cache diagnostics for a window.
type PathCacheStats struct {
	Outlines        int
	PathRasters     int
	GradientRasters int
	TileRasters     int
	PixelBytes      int
	GridBytes       int
	Entries         int
	Evictions       int
	GridReleases    int
	GridRebuilds    int
}

// SealedPathOps holds the callbacks registered by ui for sealed path creation,
// drawing, and window-level derived cache inspection.
type SealedPathOps struct {
	NewSealedPath                func(verbsCap, argsCap int, build func(PathSink)) SealedPath
	FillSealedColor              func(painter any, path SealedPath, color SealedColor)
	FillSealedLinearGradient     func(painter any, path SealedPath, x0, y0, x1, y1 float32, c0, c1 SealedColor)
	StrokeSealedColor            func(painter any, path SealedPath, width float32, lineCap, lineJoin uint8, color SealedColor)
	SetWindowDerivedCacheEnabled func(h any, enabled bool)
	WindowDerivedCacheStats      func(h any) PathDerivedStats
	WindowPathCacheStats         func(h any) PathCacheStats
	WindowResetDerivedCache      func(h any)
	DerivedMinCommands           int
}

var (
	sealedPathOps      SealedPathOps
	derivedMinCommands atomic.Int64
)

// RegisterSealedPath registers ui's sealed-path and derived-cache operations.
func RegisterSealedPath(ops SealedPathOps) {
	mu.Lock()
	defer mu.Unlock()
	sealedPathOps = ops
	derivedMinCommands.Store(int64(ops.DerivedMinCommands))
}

func currentSealedPathOps() SealedPathOps {
	mu.RLock()
	ops := sealedPathOps
	mu.RUnlock()
	return ops
}

// NewSealedPath builds an immutable sealed path using preallocated capacity.
func NewSealedPath(verbsCap, argsCap int, build func(PathSink)) SealedPath {
	ops := currentSealedPathOps()
	if ops.NewSealedPath == nil {
		return nil
	}
	return ops.NewSealedPath(verbsCap, argsCap, build)
}

// FillSealedColor fills a sealed path on painter using a solid sRGB color.
func FillSealedColor(painter any, path SealedPath, color SealedColor) {
	ops := currentSealedPathOps()
	if ops.FillSealedColor == nil {
		return
	}
	ops.FillSealedColor(painter, path, color)
}

// FillSealedLinearGradient fills a sealed path on painter with a two-stop linear gradient.
func FillSealedLinearGradient(painter any, path SealedPath, x0, y0, x1, y1 float32, c0, c1 SealedColor) {
	ops := currentSealedPathOps()
	if ops.FillSealedLinearGradient == nil {
		return
	}
	ops.FillSealedLinearGradient(painter, path, x0, y0, x1, y1, c0, c1)
}

// StrokeSealedColor strokes a sealed path on painter using a solid sRGB color.
func StrokeSealedColor(painter any, path SealedPath, width float32, lineCap, lineJoin uint8, color SealedColor) {
	ops := currentSealedPathOps()
	if ops.StrokeSealedColor == nil {
		return
	}
	ops.StrokeSealedColor(painter, path, width, lineCap, lineJoin, color)
}

// SetWindowDerivedCacheEnabled toggles path derived caching on a window or Headless harness.
func SetWindowDerivedCacheEnabled(h any, enabled bool) {
	ops := currentSealedPathOps()
	if ops.SetWindowDerivedCacheEnabled != nil {
		ops.SetWindowDerivedCacheEnabled(h, enabled)
	}
}

// WindowDerivedCacheStats returns a snapshot of the window's path derived cache stats.
func WindowDerivedCacheStats(h any) PathDerivedStats {
	ops := currentSealedPathOps()
	if ops.WindowDerivedCacheStats == nil {
		return PathDerivedStats{}
	}
	return ops.WindowDerivedCacheStats(h)
}

// WindowPathCacheStats returns a snapshot of the window's path pixel/tile cache stats.
func WindowPathCacheStats(h any) PathCacheStats {
	ops := currentSealedPathOps()
	if ops.WindowPathCacheStats == nil {
		return PathCacheStats{}
	}
	return ops.WindowPathCacheStats(h)
}

// WindowResetDerivedCache invokes resetPathDerivedCache on a window or Headless harness.
func WindowResetDerivedCache(h any) {
	ops := currentSealedPathOps()
	if ops.WindowResetDerivedCache != nil {
		ops.WindowResetDerivedCache(h)
	}
}

// PathDerivedMinCommands returns the minimum path command count threshold
// required before a sealed path enters the derived cache.
func PathDerivedMinCommands() int {
	return int(derivedMinCommands.Load())
}
