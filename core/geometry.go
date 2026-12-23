package core

import "math"

// Point represents a 2D position in logical pixels.
type Point struct{ X, Y float32 }

// Add returns the vector sum p + other.
func (p Point) Add(other Point) Point { return Point{X: p.X + other.X, Y: p.Y + other.Y} }

// Sub returns the vector difference p - other.
func (p Point) Sub(other Point) Point { return Point{X: p.X - other.X, Y: p.Y - other.Y} }

// Scale returns p multiplied by factor.
func (p Point) Scale(factor float32) Point { return Point{X: p.X * factor, Y: p.Y * factor} }

// Size represents a 2D extent in logical pixels.
type Size struct{ Width, Height float32 }

// Rect represents an axis-aligned rectangle in logical pixels with a top-left origin.
type Rect struct{ X, Y, Width, Height float32 }

func isFinite(v float32) bool {
	return !math.IsNaN(float64(v)) && !math.IsInf(float64(v), 0)
}

func isFiniteOrInf(v float32) bool {
	return v == v
}

func (r Rect) hasNaN() bool {
	return !isFiniteOrInf(r.X) || !isFiniteOrInf(r.Y) || !isFiniteOrInf(r.Width) || !isFiniteOrInf(r.Height)
}

// Empty reports whether r has non-positive area or contains NaN.
func (r Rect) Empty() bool {
	return r.hasNaN() || r.Width <= 0 || r.Height <= 0
}

// Center returns the center point of r.
func (r Rect) Center() Point {
	return Point{X: r.X + r.Width/2, Y: r.Y + r.Height/2}
}

// Contains reports whether p lies inside r (left and top inclusive, right and bottom exclusive).
func (r Rect) Contains(p Point) bool {
	return p.X >= r.X && p.Y >= r.Y && p.X < r.X+r.Width && p.Y < r.Y+r.Height
}

// Intersect returns the overlap of r and o, or an empty rectangle when disjoint or invalid.
func (r Rect) Intersect(o Rect) Rect {
	if r.Empty() || o.Empty() {
		return Rect{}
	}
	x0, y0 := max(r.X, o.X), max(r.Y, o.Y)
	x1, y1 := min(r.X+r.Width, o.X+o.Width), min(r.Y+r.Height, o.Y+o.Height)
	if !isFiniteOrInf(x0) || !isFiniteOrInf(y0) {
		return Rect{}
	}
	if !(x1 > x0 && y1 > y0) {
		return Rect{X: x0, Y: y0}
	}
	return Rect{X: x0, Y: y0, Width: x1 - x0, Height: y1 - y0}
}

// Union returns the smallest axis-aligned rectangle containing both r and o.
// Empty rectangles are ignored; if both are empty, Union returns the zero Rect.
func (r Rect) Union(o Rect) Rect {
	if r.Empty() {
		if o.Empty() {
			return Rect{}
		}
		return o
	}
	if o.Empty() {
		return r
	}
	x0, y0 := min(r.X, o.X), min(r.Y, o.Y)
	x1, y1 := max(r.X+r.Width, o.X+o.Width), max(r.Y+r.Height, o.Y+o.Height)
	res := Rect{X: x0, Y: y0, Width: x1 - x0, Height: y1 - y0}
	if res.hasNaN() {
		return Rect{}
	}
	return res
}

// Inset contracts r inward by amount on all four sides (or expands it when amount is negative).
// If contraction collapses an axis, that axis clamps to zero size at the midpoint.
// Non-finite inputs or overflowing results return the zero Rect.
func (r Rect) Inset(amount float32) Rect {
	if !isFinite(r.X) || !isFinite(r.Y) || !isFinite(r.Width) || !isFinite(r.Height) || !isFinite(amount) {
		return Rect{}
	}
	w := r.Width - 2*amount
	h := r.Height - 2*amount
	x := r.X + amount
	y := r.Y + amount
	if w <= 0 {
		x = r.X + r.Width/2
		w = 0
	}
	if h <= 0 {
		y = r.Y + r.Height/2
		h = 0
	}
	if !isFinite(x) || !isFinite(y) || !isFinite(w) || !isFinite(h) {
		return Rect{}
	}
	return Rect{X: x, Y: y, Width: w, Height: h}
}
