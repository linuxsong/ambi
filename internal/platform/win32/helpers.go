package win32

import (
	"image"
	"math"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/image/draw"

	"github.com/linuxsong/ambi/internal/platform"
)

const (
	windows11Build = 22000
	// wheelDelta is one notch of a mouse wheel (WHEEL_DELTA).
	wheelDelta = 120
	// scrollLine is the logical distance of one wheel notch, as on X11.
	scrollLine = 40
	// frameInterval paces Handler.Frame when DwmFlush does not wait for a
	// composition (see the frame clock in platform_windows.go).
	frameInterval = time.Second / 60
	// minVSyncWait is the shortest DwmFlush that counts as having waited
	// for a composition; shorter ones returned at once.
	minVSyncWait = time.Millisecond
)

func windowControlStyleForBuild(build uint32) platform.WindowControlStyle {
	if build < windows11Build {
		return platform.WindowControlStyleWindows10
	}
	return platform.WindowControlStyleWindows11
}

// clickCounter assigns click counts to presses in one window. CS_DBLCLKS
// stops at double clicks and triple clicks select paragraphs, so the
// platform counts itself with the system's double-click time and
// rectangle.
type clickCounter struct {
	valid  bool
	button platform.PointerButton
	time   uint32 // GetMessageTime milliseconds (wraps)
	x, y   int32  // physical pixels
	count  int
}

// press records a press of b at physical (x, y) at time t and returns its
// click count: 1 for a new sequence, n+1 when the same button is pressed
// again within maxTime milliseconds and inside a slopX by slopY rectangle
// centered on the previous press.
//
//nolint:unparam // maxTime comes from GetDoubleClickTime in window_windows.go (Windows build tag).
func (c *clickCounter) press(b platform.PointerButton, t uint32, x, y int32, maxTime uint32, slopX, slopY int32) int {
	dx, dy := abs32(x-c.x), abs32(y-c.y)
	if c.valid && c.button == b && t-c.time <= maxTime && 2*dx <= slopX && 2*dy <= slopY {
		c.count++
	} else {
		c.count = 1
	}
	c.valid, c.button, c.time, c.x, c.y = true, b, t, x, y
	return c.count
}

func (c *clickCounter) reset() { c.valid = false }

type mouseCapture struct {
	buttons    platform.PointerButtons
	ncCapture  bool
	downClicks [platform.PointerButtonCount]int
	clicks     clickCounter
}

// cancel retires the full held-button chord first so nested input can establish
// a new capture cleanly, then emits a single whole-stream PointerCancel outside
// the hit tree.
func (c *mouseCapture) cancel(mods platform.Modifiers, send func(platform.PointerEvent) bool) {
	if c.buttons == 0 {
		return
	}
	c.buttons, c.ncCapture, c.downClicks = 0, false, [platform.PointerButtonCount]int{}
	c.clicks.reset()
	send(platform.PointerEvent{
		Phase:   platform.PointerCancel,
		Type:    platform.PointerMouse,
		Primary: true,
		X:       -1,
		Y:       -1,
		Button:  platform.PointerButtonNone,
		Buttons: 0,
		Mods:    mods,
	})
}

func abs32(v int32) int32 {
	if v < 0 {
		return -v
	}
	return v
}

// wheelScroll converts a WM_MOUSEWHEEL or WM_MOUSEHWHEEL delta to logical
// scroll deltas. A positive WM_MOUSEWHEEL delta turns the wheel away from
// the user, which reveals content further up (DY < 0); a positive
// WM_MOUSEHWHEEL delta tilts it right (DX > 0).
func wheelScroll(delta int16, horizontal bool) (dx, dy float32) {
	d := float32(delta) / wheelDelta * scrollLine
	if horizontal {
		return d, 0
	}
	return 0, -d
}

// scaleForDPI is the scale factor of a window or monitor DPI.
func scaleForDPI(dpi uint32) float32 {
	if dpi == 0 {
		return 1
	}
	return float32(dpi) / 96
}

// physical converts a logical length to whole physical pixels, at least 1.
func physical(logical, scale float32) int32 {
	v := float64(logical)*float64(scale) + 0.5
	if math.IsNaN(v) || v <= 1 {
		return 1
	}
	const maxPhys = 1 << 24
	if v >= maxPhys {
		return maxPhys
	}
	return int32(v)
}

// nextFrameDue returns when the frame after one that was due at due and
// delivered at now becomes due on the fallback timer using the default 60 Hz cadence.
func nextFrameDue(due, now time.Time) time.Time {
	return nextFrameDueFor(due, now, frameInterval)
}

// nextFrameDueFor returns the next fallback frame deadline for an arbitrary
// display refresh interval. Continuous frames keep a fixed cadence; after an
// idle period or an overrun of a whole interval the cadence restarts at now.
func nextFrameDueFor(due, now time.Time, interval time.Duration) time.Time {
	if interval <= 0 {
		interval = frameInterval
	}
	if now.Sub(due) >= interval {
		return now.Add(interval)
	}
	return due.Add(interval)
}

// toCRLF writes line breaks as CRLF, the line break that Windows programs
// expect on the clipboard. Existing CRLF pairs are kept.
func toCRLF(s string) string {
	if !strings.Contains(s, "\n") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + strings.Count(s, "\n"))
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' && (i == 0 || s[i-1] != '\r') {
			b.WriteByte('\r')
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func isControlRune(r rune) bool { return r < 0x20 || (r >= 0x7f && r < 0xa0) }

// sanitizeText drops control characters (Enter's "\r", Ctrl+letter codes,
// Backspace, Escape...) so only insertable text reaches KeyEvent.Text and
// Handler.Text.
func sanitizeText(s string) string {
	for _, r := range s {
		if isControlRune(r) {
			return strings.Map(func(r rune) rune {
				if isControlRune(r) {
					return -1
				}
				return r
			}, s)
		}
	}
	return s
}

// utf16Text joins the UTF-16 code units of WM_CHAR messages. A high
// surrogate waits for its low half; unpaired halves become U+FFFD.
type utf16Text struct {
	high uint16
}

// add appends the text that unit completes to b.
func (t *utf16Text) add(b []byte, unit uint16) []byte {
	switch {
	case unit >= 0xd800 && unit < 0xdc00:
		if t.high != 0 {
			b = utf8.AppendRune(b, utf8.RuneError)
		}
		t.high = unit
		return b
	case unit >= 0xdc00 && unit < 0xe000:
		if t.high == 0 {
			return utf8.AppendRune(b, utf8.RuneError)
		}
		r := (rune(t.high)-0xd800)<<10 | (rune(unit) - 0xdc00)
		t.high = 0
		return utf8.AppendRune(b, r+0x10000)
	}
	if t.high != 0 {
		b = utf8.AppendRune(b, utf8.RuneError)
		t.high = 0
	}
	return utf8.AppendRune(b, rune(unit))
}

// flush ends the text, turning a pending high surrogate into U+FFFD.
func (t *utf16Text) flush(b []byte) []byte {
	if t.high != 0 {
		t.high = 0
		return utf8.AppendRune(b, utf8.RuneError)
	}
	return b
}

// point is POINT.
type point struct{ x, y int32 }

// rect is RECT.
type rect struct{ left, top, right, bottom int32 }

func (r rect) width() int32  { return r.right - r.left }
func (r rect) height() int32 { return r.bottom - r.top }

func (r rect) intersect(o rect) rect {
	r.left, r.top = max(r.left, o.left), max(r.top, o.top)
	r.right, r.bottom = min(r.right, o.right), min(r.bottom, o.bottom)
	if r.right <= r.left || r.bottom <= r.top {
		r.right, r.bottom = r.left, r.top
	}
	return r
}

// visibleRect returns the part of a width×height client area at screen
// position origin that lies inside work (a monitor's work area), in
// logical pixels relative to the client area.
func visibleRect(origin point, width, height int32, work rect, scale float32) (x, y, w, h float32) {
	client := rect{origin.x, origin.y, origin.x + width, origin.y + height}
	v := client.intersect(work)
	return float32(v.left-origin.x) / scale, float32(v.top-origin.y) / scale,
		float32(v.width()) / scale, float32(v.height()) / scale
}

// textSpot is where the focused text field is: platform.TextInput's
// rectangle and caret, in logical client coordinates.
type textSpot struct {
	x, y, width, height         float32
	caretX, caretY, caretHeight float32
}

func spotOf(ti *platform.TextInput) textSpot {
	return textSpot{ti.X, ti.Y, ti.W, ti.H, ti.CaretX, ti.CaretY, ti.CaretH}
}

// caretRect returns the caret in physical pixels or, when it is unknown,
// the field.
func (s textSpot) caretRect(scale float32) rect {
	if s.caretHeight <= 0 {
		return s.fieldRect(scale)
	}
	return caretBox(s.caretX, s.caretY, s.caretHeight, scale)
}

// fieldRect returns the field in physical pixels.
func (s textSpot) fieldRect(scale float32) rect {
	return rect{roundPixel(s.x * scale), roundPixel(s.y * scale),
		roundPixel((s.x + s.width) * scale), roundPixel((s.y + s.height) * scale)}
}

// caretBox returns a one pixel wide caret at logical (x, y) of the given
// logical height, in physical pixels.
func caretBox(x, y, height, scale float32) rect {
	left, top := roundPixel(x*scale), roundPixel(y*scale)
	return rect{left, top, left + 1, max(top+1, roundPixel((y+height)*scale))}
}

func roundPixel(v float32) int32 { return int32(math.Floor(float64(v) + 0.5)) }

// compositionText converts an input method's composition (UTF-16) and its
// cursor (in code units; outside the text for its end) to UTF-8 and a
// byte offset.
func compositionText(units []uint16, cursor int) (s string, caret int) {
	s = string(utf16.Decode(units))
	if cursor < 0 || cursor > len(units) {
		return s, len(s)
	}
	return s, byteOffset(s, cursor)
}

// byteOffset returns the byte offset in s after its first n UTF-16 code
// units, on a character boundary: an offset inside a surrogate pair moves
// to its start, and one past the end gives len(s).
func byteOffset(s string, n int) int {
	for i, r := range s {
		size := utf16.RuneLen(r)
		if size < 0 {
			size = 1 // invalid UTF-8 decodes to U+FFFD
		}
		if n < size {
			return i
		}
		n -= size
	}
	return len(s)
}

// markedOffset returns the document offset of the code unit charPos
// (UTF-16) of st's composition; ok is false without a valid composition.
func markedOffset(st platform.TextState, charPos int) (offset int, ok bool) {
	if st.MarkStart < 0 || st.MarkStart > st.MarkEnd || st.MarkEnd > len(st.Text) {
		return 0, false
	}
	return st.MarkStart + byteOffset(st.Text[st.MarkStart:st.MarkEnd], charPos), true
}

func stripNUL(s string) string { return strings.ReplaceAll(s, "\x00", "") }

// filePatterns returns the patterns of a file dialog's filter ("*.log")
// for suffixes such as ".log". Leading dots are dropped; empty suffixes
// and ones a filter cannot hold (";" separates patterns) are skipped.
func filePatterns(suffixes []string) []string {
	var out []string
	for _, s := range suffixes {
		s = strings.TrimLeft(stripNUL(s), ".")
		if s != "" && !strings.Contains(s, ";") {
			out = append(out, "*."+s)
		}
	}
	return out
}

// truncateUTF16 returns s in UTF-16 without NULs, cut to at most n code
// units without splitting a surrogate pair.
func truncateUTF16(s string, n int) []uint16 {
	u := utf16.Encode([]rune(stripNUL(s)))
	if len(u) <= n {
		return u
	}
	if n > 0 && utf16.IsSurrogate(rune(u[n-1])) && u[n-1] < 0xdc00 {
		n-- // a high surrogate whose low half does not fit
	}
	return u[:n]
}

// iconBitmaps draws img scaled to fit a size×size square, centered, and
// returns the bitmaps of a 32-bit icon: the color bitmap as top-down BGRA
// rows with straight alpha, and the AND mask (1 bit per pixel, rows padded
// to 16 bits) that marks the fully transparent pixels. With template set,
// every pixel keeps its alpha and becomes white, or black when light is
// set (a template image on a light taskbar). ok is false without an image.
func iconBitmaps(img image.Image, size int, template, light bool) (color, mask []byte, ok bool) {
	if img == nil || img.Bounds().Empty() || size <= 0 {
		return nil, nil, false
	}
	b := img.Bounds()
	w, h := size, size
	if b.Dx() > b.Dy() {
		h = max(1, size*b.Dy()/b.Dx())
	} else {
		w = max(1, size*b.Dx()/b.Dy())
	}
	dst := image.NewNRGBA(image.Rect(0, 0, size, size))
	x0, y0 := (size-w)/2, (size-h)/2
	draw.CatmullRom.Scale(dst, image.Rect(x0, y0, x0+w, y0+h), img, b, draw.Src, nil)
	tint := byte(255)
	if light {
		tint = 0
	}
	color = make([]byte, 4*size*size)
	stride := (size + 15) / 16 * 2
	mask = make([]byte, stride*size)
	for y := range size {
		for x := range size {
			px := dst.Pix[y*dst.Stride+4*x:]
			if px[3] == 0 {
				mask[y*stride+x/8] |= 0x80 >> (x % 8)
				continue
			}
			c := color[4*(y*size+x):]
			c[0], c[1], c[2], c[3] = px[2], px[1], px[0], px[3]
			if template {
				c[0], c[1], c[2] = tint, tint, tint
			}
		}
	}
	return color, mask, true
}
