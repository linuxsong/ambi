package axplan

// Rect is an axis-aligned rectangle in logical coordinates.
type Rect struct {
	X, Y, W, H float32
}

func cleanFinite32(v float32) float32 {
	if !isFinite64(float64(v)) {
		return 0
	}
	return v
}

// CleanRect sanitizes (x, y, w, h) by rejecting NaN, Inf, non-positive sizes,
// and coordinates whose far edge overflows float32.
func CleanRect(x, y, w, h float32) (Rect, bool) {
	fx, fy, fw, fh := float64(x), float64(y), float64(w), float64(h)
	if !isFinite64(fx) || !isFinite64(fy) || !isFinite64(fw) || !isFinite64(fh) {
		return Rect{}, false
	}
	if fw <= 0 || fh <= 0 {
		return Rect{}, false
	}
	right := float32(fx + fw)
	bottom := float32(fy + fh)
	if !isFinite64(float64(right)) || !isFinite64(float64(bottom)) {
		return Rect{}, false
	}
	return Rect{X: x, Y: y, W: w, H: h}, true
}

// ClipRect intersects r and clip in float64 precision and returns the visible
// sub-rectangle, or (Rect{}, false) when either input is invalid or disjoint.
func ClipRect(r, clip Rect) (Rect, bool) {
	cr, ok := CleanRect(r.X, r.Y, r.W, r.H)
	if !ok {
		return Rect{}, false
	}
	cc, ok := CleanRect(clip.X, clip.Y, clip.W, clip.H)
	if !ok {
		return Rect{}, false
	}
	left := max(float64(cr.X), float64(cc.X))
	top := max(float64(cr.Y), float64(cc.Y))
	right := min(float64(cr.X)+float64(cr.W), float64(cc.X)+float64(cc.W))
	bottom := min(float64(cr.Y)+float64(cr.H), float64(cc.Y)+float64(cc.H))
	if right <= left || bottom <= top {
		return Rect{}, false
	}
	return CleanRect(float32(left), float32(top), float32(right-left), float32(bottom-top))
}

// EnterScroller transitions clip and accumulated scroll offset into a scroll
// container's content space (ADR-096, ADR-136 §4.6). When curHasClip is false,
// nodeRect itself seeds the child clip. Non-finite shifts sanitize to 0.
func EnterScroller(nodeRect Rect, shiftX, shiftY float32, curClip Rect, curHasClip bool, dx, dy float32) (childClip Rect, childVisible bool, nextDX, nextDY float32) {
	sx := cleanFinite32(shiftX)
	sy := cleanFinite32(shiftY)
	nextDX = cleanFinite32(dx + sx)
	nextDY = cleanFinite32(dy + sy)

	var visRect Rect
	var vis bool
	if curHasClip {
		visRect, vis = ClipRect(nodeRect, curClip)
	} else {
		visRect, vis = CleanRect(nodeRect.X, nodeRect.Y, nodeRect.W, nodeRect.H)
	}
	if !vis {
		return Rect{}, false, nextDX, nextDY
	}
	childClip, childVisible = CleanRect(visRect.X-sx, visRect.Y-sy, visRect.W, visRect.H)
	return childClip, childVisible, nextDX, nextDY
}
