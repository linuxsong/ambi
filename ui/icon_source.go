package ui

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"math"
	"path/filepath"
	"sync/atomic"

	"github.com/linuxsong/ambi/internal/paint"
	"github.com/linuxsong/ambi/internal/svg"
)

var iconSourceIDs atomic.Uint64

// IconRenderingMode controls how a custom vector icon is colored.
type IconRenderingMode uint8

const (
	// IconRenderingTemplate draws the icon as a monochrome coverage mask
	// tinted by TextColor (default).
	IconRenderingTemplate IconRenderingMode = iota
	// IconRenderingOriginal preserves the SVG's own colors and resolves
	// "currentColor" to TextColor.
	IconRenderingOriginal
)

// IconSource describes a vector icon: a built-in IconName, a static SVG subset
// (SVGIcon), or a vector Path (PathIcon). The set of implementations is closed.
// A nil IconSource or a zero implementation value represents no icon.
type IconSource interface {
	isIconSource()
}

type svgIconKind uint8

const (
	svgIconNone svgIconKind = iota
	svgIconFile
	svgIconResource
	svgIconBytes
)

type iconSourceProblem uint8

const (
	iconProblemNone iconSourceProblem = iota
	iconProblemInvalidFile
	iconProblemInvalidResource
	iconProblemEmptyBytes
	iconProblemTooLarge
	iconProblemInvalidSVG
	iconProblemInvalidPath
	iconProblemUnsupportedFile
)

type svgIconKey struct {
	name       string
	version    string
	filesystem fs.FS
	identity   uint64
	kind       svgIconKind
	mode       IconRenderingMode
}

type svgIconInput struct {
	filesystem fs.FS
	compiled   *svg.Vector
	parseErr   error
}

// SVGIcon is a comparable value IconSource backed by static SVG bytes, an
// fs.FS resource, or a local file.
type SVGIcon struct {
	key     svgIconKey
	input   *svgIconInput
	problem iconSourceProblem
}

func (SVGIcon) isIconSource() {}

// Zero reports whether s is the uninitialized zero SVGIcon (meaning no icon).
func (s SVGIcon) Zero() bool {
	return s.key.kind == svgIconNone && s.problem == iconProblemNone
}

// WithVersion returns a copy of s with an explicit cache-busting version tag.
func (s SVGIcon) WithVersion(version string) SVGIcon {
	if s.Zero() {
		return s
	}
	s.key.version = version
	return s
}

// WithRenderingMode returns a copy of s with the specified IconRenderingMode.
func (s SVGIcon) WithRenderingMode(mode IconRenderingMode) SVGIcon {
	if s.Zero() {
		return s
	}
	s.key.mode = mode
	return s
}

// IconFromSVGBytes returns an SVGIcon compiled synchronously from static SVG
// bytes. Construct it outside Render and reuse the returned value across frames.
func IconFromSVGBytes(data []byte) SVGIcon {
	id := iconSourceIDs.Add(1)
	s := SVGIcon{key: svgIconKey{kind: svgIconBytes, identity: id}}
	switch {
	case len(data) == 0:
		s.problem = iconProblemEmptyBytes
		return s
	case len(data) > svg.DefaultMaxBytes:
		s.problem = iconProblemTooLarge
		return s
	}
	vec, err := svg.Parse(data)
	if err != nil {
		s.problem = iconProblemInvalidSVG
		s.input = &svgIconInput{parseErr: err}
		return s
	}
	s.input = &svgIconInput{compiled: vec}
	return s
}

// IconFromSVGResource returns an SVGIcon backed by name in filesystem. The
// filesystem must permit concurrent background reads. Construct it outside
// Render and reuse the returned value if filesystem is not comparable.
func IconFromSVGResource(filesystem fs.FS, name string) SVGIcon {
	s := SVGIcon{key: svgIconKey{kind: svgIconResource, name: name}}
	if filesystem == nil || !fs.ValidPath(name) {
		s.problem = iconProblemInvalidResource
		return s
	}
	if isSafelyComparable(filesystem) {
		s.key.filesystem = filesystem
	} else {
		s.key.identity = iconSourceIDs.Add(1)
		s.input = &svgIconInput{filesystem: filesystem}
	}
	return s
}

// IconFromSVGFile returns an SVGIcon backed by a local file path. On Web
// (js/wasm), loading fails with an error wrapping ErrUnsupported.
func IconFromSVGFile(filePath string) SVGIcon {
	s := SVGIcon{key: svgIconKey{kind: svgIconFile}}
	if svgFileUnsupported() {
		s.key.name = filePath
		s.problem = iconProblemUnsupportedFile
		return s
	}
	if filePath == "" {
		s.problem = iconProblemInvalidFile
		return s
	}
	s.key.name = filepath.Clean(filePath)
	return s
}

type pathIconKey struct {
	identity      uint64
	viewBoxWidth  float32
	viewBoxHeight float32
	mode          IconRenderingMode
	hasStroke     bool
}

type pathIconInput struct {
	path   paint.Path
	stroke paint.StrokeStyle
}

// PathIcon is a comparable value IconSource backed by a frozen vector Path.
type PathIcon struct {
	key     pathIconKey
	input   *pathIconInput
	problem iconSourceProblem
}

func (PathIcon) isIconSource() {}

// Zero reports whether p is the uninitialized zero PathIcon (meaning no icon).
func (p PathIcon) Zero() bool {
	return p.key.identity == 0 && p.problem == iconProblemNone
}

// WithRenderingMode returns a copy of p with the specified IconRenderingMode.
func (p PathIcon) WithRenderingMode(mode IconRenderingMode) PathIcon {
	if p.Zero() {
		return p
	}
	p.key.mode = mode
	return p
}

// WithStroke returns a copy of p drawn as a stroked outline instead of a fill.
func (p PathIcon) WithStroke(stroke Stroke) PathIcon {
	if p.Zero() || p.problem != iconProblemNone || p.input == nil {
		return p
	}
	w := float64(stroke.Width)
	if math.IsNaN(w) || math.IsInf(w, 0) {
		p.problem = iconProblemInvalidPath
		return p
	}
	if w == 0 {
		w = 1
	}
	var dash []float64
	if len(stroke.Dash) > 0 {
		dash = make([]float64, len(stroke.Dash))
		for i, d := range stroke.Dash {
			fd := float64(d)
			if math.IsNaN(fd) || math.IsInf(fd, 0) {
				p.problem = iconProblemInvalidPath
				return p
			}
			dash[i] = fd
		}
	}
	p.key.identity = iconSourceIDs.Add(1)
	p.key.hasStroke = true
	p.input = &pathIconInput{
		path: p.input.path,
		stroke: paint.StrokeStyle{
			Width: w,
			Cap:   paint.Cap(stroke.Cap),
			Join:  paint.Join(stroke.Join),
			Dash:  dash,
		},
	}
	return p
}

// IconFromPath returns a PathIcon from a frozen copy of path scaled inside the
// view box (viewBoxWidth, viewBoxHeight). Construct it outside Render and reuse
// the returned value across frames.
func IconFromPath(path *Path, viewBoxWidth, viewBoxHeight float32) PathIcon {
	id := iconSourceIDs.Add(1)
	if path == nil || !(viewBoxWidth > 0 && viewBoxHeight > 0) ||
		math.IsNaN(float64(viewBoxWidth)) || math.IsInf(float64(viewBoxWidth), 0) ||
		math.IsNaN(float64(viewBoxHeight)) || math.IsInf(float64(viewBoxHeight), 0) {
		return PathIcon{
			key:     pathIconKey{identity: id},
			problem: iconProblemInvalidPath,
		}
	}
	return PathIcon{
		key: pathIconKey{
			identity:      id,
			viewBoxWidth:  viewBoxWidth,
			viewBoxHeight: viewBoxHeight,
		},
		input: &pathIconInput{
			path: path.p.Clone(),
		},
	}
}

// normalizeIconSource collapses nil, IconName(0), and zero SVGIcon{}/PathIcon{}
// values to nil while keeping erroneous constructed sources (problem != 0) so
// OnError fires on build/commit.
func normalizeIconSource(src IconSource) IconSource {
	switch v := src.(type) {
	case nil:
		return nil
	case IconName:
		if v == 0 {
			return nil
		}
		return v
	case SVGIcon:
		if v.Zero() {
			return nil
		}
		return v
	case PathIcon:
		if v.Zero() {
			return nil
		}
		return v
	default:
		return nil
	}
}

func isAsyncSVGSource(src IconSource) bool {
	s, ok := src.(SVGIcon)
	return ok && s.problem == iconProblemNone && (s.key.kind == svgIconFile || s.key.kind == svgIconResource)
}

func iconProblemError(src IconSource) error {
	switch v := src.(type) {
	case SVGIcon:
		if v.input != nil && v.input.parseErr != nil {
			return v.input.parseErr
		}
		switch v.problem {
		case iconProblemInvalidFile:
			return fmt.Errorf("ui: empty SVG file path: %w", fs.ErrInvalid)
		case iconProblemInvalidResource:
			return fmt.Errorf("ui: invalid SVG resource (%q): %w", v.key.name, fs.ErrInvalid)
		case iconProblemEmptyBytes:
			return fmt.Errorf("ui: empty SVG bytes: %w", svg.ErrInvalidSVG)
		case iconProblemTooLarge:
			return fmt.Errorf("ui: SVG bytes exceed %d byte limit: %w", svg.DefaultMaxBytes, svg.ErrTooLarge)
		case iconProblemInvalidSVG:
			return fmt.Errorf("ui: invalid SVG bytes: %w", svg.ErrInvalidSVG)
		case iconProblemUnsupportedFile:
			return fmt.Errorf("ui: IconFromSVGFile(%q): %w", v.key.name, ErrUnsupported)
		}
	case PathIcon:
		if v.problem == iconProblemInvalidPath {
			return fmt.Errorf("ui: invalid PathIcon path or view box: %w", fs.ErrInvalid)
		}
	}
	return nil
}

func readBoundedSVG(ctx context.Context, r io.Reader) ([]byte, error) {
	reader := &imageReadContext{ctx: ctx, src: r}
	data, err := io.ReadAll(io.LimitReader(reader, int64(svg.DefaultMaxBytes)+1))
	if err != nil {
		return nil, err
	}
	if len(data) > svg.DefaultMaxBytes {
		return nil, fmt.Errorf("ui: SVG input exceeds %d bytes: %w", svg.DefaultMaxBytes, svg.ErrTooLarge)
	}
	return data, nil
}
