// Package inputinject sends synthetic system input (keys, pointer, wheel)
// to a top-level window of another process, as a user would, for GUI tests
// and the representative loads (D1170).
//
// It posts through the system input APIs: CGEventPostToPid on macOS,
// SendInput on Windows and XTEST on X11. Other platforms, including
// Wayland, return ErrUnsupported. Only tests and load drivers use it; no
// production package may import it.
//
// Coordinates are logical window coordinates, as in agent.Node.Bounds. A
// Driver maps them to the screen from the window's content rectangle and
// the logical size passed to Locate.
//
// On Windows and X11 all pointer input moves the real cursor. On macOS the
// pointer events go to the window without the cursor, except Move with no
// button held, which hovers: AppKit takes such moves only while the real
// cursor is over the window, so Move warps the cursor there and Close puts
// it back (D1170).
package inputinject

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"time"
	"unicode/utf16"
)

var (
	// ErrUnsupported reports an input or platform the backend cannot inject.
	ErrUnsupported = errors.New("inputinject: not supported on this platform")
	// ErrNotTrusted reports that the system refused input injection to this
	// process (macOS Accessibility permission, a locked desktop).
	ErrNotTrusted = errors.New("inputinject: this process may not inject input")
	// ErrNoWindow reports that no top-level window of the process was found.
	ErrNoWindow = errors.New("inputinject: window not found")
	// ErrNotFrontmost reports that the window could not become the
	// foreground window, so key input would go elsewhere.
	ErrNotFrontmost = errors.New("inputinject: window could not become frontmost")
)

// Key is a key on a US keyboard. Letters and digits are their lowercase
// ASCII rune, such as Key('a') and Key('7'); the other keys have names.
type Key uint16

const (
	KeyTab Key = iota + 1
	KeyReturn
	KeyEscape
	KeyBackspace
	KeyDelete
	KeySpace
	KeyLeft
	KeyRight
	KeyUp
	KeyDown
	KeyHome
	KeyEnd
	KeyPageUp
	KeyPageDown
	KeyF10
	keyNamed // number of named keys + 1
)

// Char returns the key of letter or digit r, or 0.
func Char(r rune) Key {
	switch {
	case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
		return Key(r)
	case r >= 'A' && r <= 'Z':
		return Key(r - 'A' + 'a')
	}
	return 0
}

var keyNames = [keyNamed]string{KeyTab: "Tab", KeyReturn: "Return", KeyEscape: "Escape", KeyBackspace: "Backspace",
	KeyDelete: "Delete", KeySpace: "Space", KeyLeft: "Left", KeyRight: "Right", KeyUp: "Up", KeyDown: "Down",
	KeyHome: "Home", KeyEnd: "End", KeyPageUp: "PageUp", KeyPageDown: "PageDown", KeyF10: "F10"}

func (k Key) String() string {
	if k < keyNamed && keyNames[k] != "" {
		return keyNames[k]
	}
	if k != 0 && Char(rune(k)) == k {
		return string(rune(k))
	}
	return fmt.Sprintf("Key(%d)", uint16(k))
}

// Mods are modifier keys held while a key is pressed.
type Mods uint8

const (
	ModShift Mods = 1 << iota
	ModControl
	ModAlt
	ModMeta // Command on macOS, the Windows key, Super on X11
)

// Button is a mouse button.
type Button uint8

const (
	ButtonLeft Button = iota
	ButtonRight
	ButtonMiddle
)

// Phase is the phase of a precise (touchpad) scroll.
type Phase uint8

const (
	PhaseNone Phase = iota
	PhaseBegin
	PhaseChange
	PhaseEnd
	PhaseMomentumBegin
	PhaseMomentum
	PhaseMomentumEnd
)

// Rect is a rectangle in the backend's injection coordinates: points of the
// global display space on macOS, physical pixels of the virtual screen on
// Windows and pixels of the root window on X11.
type Rect struct{ X, Y, Width, Height float64 }

// backend is one platform's injection into one window. Positions are in
// injection coordinates.
type backend interface {
	// content returns the window's content rectangle. On macOS only the
	// frame is known, so it returns the frame and inFrame true.
	content() (r Rect, inFrame bool, err error)
	activate() error
	// move moves the pointer to (x, y) with buttons held. hover is set for
	// Driver.Move; the other pointer methods position the pointer with
	// hover false, and macOS then neither moves the cursor nor posts a
	// move without a held button, as its button and wheel events carry
	// their own location.
	move(x, y float64, held []Button, hover bool) error
	button(x, y float64, b Button, down bool) error
	wheel(x, y float64, dx, dy int) error
	scroll(x, y, dx, dy float64, phase Phase) error
	key(k Key, mods Mods, down bool) error
	text(r rune) error
	close()
}

// Driver sends input to one window. It is not safe for concurrent use.
type Driver struct {
	b      backend
	m      mapping
	x, y   float64 // last pointer position, injection coordinates
	held   []Button
	keyGap time.Duration
}

// Open finds a visible top-level window of process pid, waiting up to
// timeout for it to appear. A non-empty title must match the window title.
func Open(pid int, title string, timeout time.Duration) (*Driver, error) {
	deadline := time.Now().Add(timeout)
	for {
		b, err := open(pid, title)
		if err == nil {
			return &Driver{b: b, keyGap: 10 * time.Millisecond}, nil
		}
		if !errors.Is(err, ErrNoWindow) || time.Now().After(deadline) {
			return nil, err
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// Close releases held buttons, modifiers and the driver's system resources.
// On macOS it moves the real cursor back to where it was before the first
// Move.
func (d *Driver) Close() {
	for len(d.held) > 0 {
		last := len(d.held) - 1
		_ = d.release(d.held[last])
		// A persistent failure must not block cleanup of the other buttons.
		d.held = d.held[:last]
	}
	d.b.close()
}

// SetKeyGap sets the pause after each key or character, which lets the
// target take each event in its own frame (default 10 ms).
func (d *Driver) SetKeyGap(gap time.Duration) { d.keyGap = gap }

// Locate reads the window's content rectangle and maps logical coordinates
// to it, given the logical size of the window's content (the Bounds of the
// Agent tree's root). Call it again after the window moves or resizes.
// A failed Locate invalidates the previous mapping.
func (d *Driver) Locate(width, height float32) error {
	d.m = mapping{}
	r, inFrame, err := d.b.content()
	if err != nil {
		return err
	}
	d.m, err = newMapping(r, inFrame, float64(width), float64(height))
	return err
}

// Content returns the content rectangle found by the last Locate.
func (d *Driver) Content() Rect { return d.m.content }

// Scale returns injection units per logical unit found by the last Locate.
func (d *Driver) Scale() float64 { return d.m.scale }

// Activate brings the window to the foreground and gives it the keyboard.
func (d *Driver) Activate() error { return d.b.activate() }

// Move moves the pointer to logical point (x, y), dragging if a button is
// held. With no button held it hovers, which on macOS moves the real cursor
// (see the package documentation).
func (d *Driver) Move(x, y float32) error { return d.moveTo(x, y, true) }

func (d *Driver) moveTo(x, y float32, hover bool) error {
	if err := d.located(); err != nil {
		return err
	}
	sx, sy := d.m.screen(x, y)
	if err := d.b.move(sx, sy, d.held, hover); err != nil {
		return err
	}
	d.x, d.y = sx, sy
	return nil
}

func validateButton(b Button) error {
	if b > ButtonMiddle {
		return fmt.Errorf("%w: button %d", ErrUnsupported, b)
	}
	return nil
}

func validatePhase(phase Phase) error {
	if phase > PhaseMomentumEnd {
		return fmt.Errorf("%w: scroll phase %d", ErrUnsupported, phase)
	}
	return nil
}

// Press moves to (x, y) and presses button b.
func (d *Driver) Press(x, y float32, b Button) error {
	if err := validateButton(b); err != nil {
		return err
	}
	if err := d.moveTo(x, y, false); err != nil {
		return err
	}
	if err := d.b.button(d.x, d.y, b, true); err != nil {
		return err
	}
	d.held = append(d.held, b)
	return nil
}

// Release moves to (x, y) and releases button b. If the move fails while b
// is held, b is still released where the pointer last was.
func (d *Driver) Release(x, y float32, b Button) error {
	if err := validateButton(b); err != nil {
		return err
	}
	err := d.moveTo(x, y, false)
	if err != nil && !slices.Contains(d.held, b) {
		return err
	}
	return errors.Join(err, d.release(b))
}

// release releases button b at the last pointer position.
func (d *Driver) release(b Button) error {
	err := d.b.button(d.x, d.y, b, false)
	if i := slices.Index(d.held, b); i >= 0 {
		// Retry once at the same position. Keep a failed release for Close.
		if err != nil {
			if retry := d.b.button(d.x, d.y, b, false); retry != nil {
				return errors.Join(err, retry)
			}
		}
		d.held = slices.Delete(d.held, i, i+1)
	}
	return err
}

// Click presses and releases button b at (x, y).
func (d *Driver) Click(x, y float32, b Button) error {
	if err := d.Press(x, y, b); err != nil {
		return err
	}
	return d.Release(x, y, b)
}

// Drag moves to (x0, y0), presses the left button, moves to (x1, y1) in
// steps and releases there, pausing gap after each move, as a user's drag.
// If a move fails mid-drag, the button is released where the pointer last
// was.
func (d *Driver) Drag(x0, y0, x1, y1 float32, steps int, gap time.Duration) error {
	if err := d.moveTo(x0, y0, false); err != nil {
		return err
	}
	time.Sleep(gap)
	if err := d.Press(x0, y0, ButtonLeft); err != nil {
		return err
	}
	for i := 1; i <= steps; i++ {
		t := float32(i) / float32(steps)
		if err := d.moveTo(x0+(x1-x0)*t, y0+(y1-y0)*t, false); err != nil {
			return errors.Join(err, d.release(ButtonLeft))
		}
		time.Sleep(gap)
	}
	return d.Release(x1, y1, ButtonLeft)
}

// Wheel turns the mouse wheel at (x, y) by whole notches. Positive dy
// scrolls the content down (the wheel turns toward the user), positive dx
// scrolls it right.
func (d *Driver) Wheel(x, y float32, dx, dy int) error {
	if err := d.moveTo(x, y, false); err != nil {
		return err
	}
	return d.b.wheel(d.x, d.y, dx, dy)
}

// Scroll sends a precise (touchpad) scroll of dx, dy logical units at
// (x, y), with the same signs as Wheel. Only macOS supports it.
func (d *Driver) Scroll(x, y, dx, dy float32, phase Phase) error {
	if err := validatePhase(phase); err != nil {
		return err
	}
	if err := d.moveTo(x, y, false); err != nil {
		return err
	}
	return d.b.scroll(d.x, d.y, float64(dx)*d.m.scale, float64(dy)*d.m.scale, phase)
}

// Key presses and releases k while mods are held.
func (d *Driver) Key(k Key, mods Mods) error {
	if err := d.b.key(k, mods, true); err != nil {
		return err
	}
	err := d.b.key(k, mods, false)
	time.Sleep(d.keyGap)
	return err
}

// KeyDown presses mods and k without releasing them.
func (d *Driver) KeyDown(k Key, mods Mods) error { return d.b.key(k, mods, true) }

// KeyUp releases k and mods.
func (d *Driver) KeyUp(k Key, mods Mods) error { return d.b.key(k, mods, false) }

// Text types s one character at a time. X11 types only the Latin-1
// characters of the current keymap and returns ErrUnsupported for others.
func (d *Driver) Text(s string) error {
	for _, r := range s {
		if err := d.b.text(r); err != nil {
			return err
		}
		time.Sleep(d.keyGap)
	}
	return nil
}

// windowCloser is a backend that can close its window as the title bar's
// close button does.
type windowCloser interface{ closeWindow() error }

// CloseWindow asks the window to close as its title bar's close button
// does, without the pointer or the keyboard focus: AXPress on the close
// button on macOS, WM_CLOSE on Windows. Elsewhere it returns
// ErrUnsupported; on Linux, SIGTERM ends an ambi application gracefully.
func (d *Driver) CloseWindow() error {
	c, ok := d.b.(windowCloser)
	if !ok {
		return ErrUnsupported
	}
	return c.closeWindow()
}

func (d *Driver) located() error {
	if d.m.scale == 0 {
		return errors.New("inputinject: Locate before sending pointer input")
	}
	return nil
}

// mapping maps logical window coordinates to injection coordinates.
type mapping struct {
	content Rect
	scale   float64
}

func isFinite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

// newMapping maps a logical size onto rectangle r. With inFrame, r is the
// whole window frame and the content is its bottom part, under the title
// bar, as wide as the frame.
func newMapping(r Rect, inFrame bool, width, height float64) (mapping, error) {
	if !isFinite(width) || !isFinite(height) || !isFinite(r.Width) || !isFinite(r.Height) ||
		!isFinite(r.X) || !isFinite(r.Y) ||
		width <= 0 || height <= 0 || r.Width <= 0 || r.Height <= 0 {
		return mapping{}, fmt.Errorf("inputinject: cannot map logical %gx%g onto %+v", width, height, r)
	}
	scale := r.Width / width
	if !isFinite(scale) || scale <= 0 {
		return mapping{}, fmt.Errorf("inputinject: invalid scale %g for logical %gx%g and %+v", scale, width, height, r)
	}
	if inFrame {
		h := height * scale
		if !isFinite(h) || !(h <= r.Height+0.5) {
			return mapping{}, fmt.Errorf("inputinject: logical %gx%g at scale %g is taller than frame %+v", width, height, scale, r)
		}
		r.Y += r.Height - h
		r.Height = h
		if !isFinite(r.Y) || !isFinite(r.Height) {
			return mapping{}, fmt.Errorf("inputinject: non-finite frame mapping %+v", r)
		}
	} else {
		// Each client dimension may have rounded by half a pixel. The
		// implied scale ranges must overlap. Use the longer axis for
		// precision, especially for tall windows.
		scaleY := r.Height / height
		if !isFinite(scaleY) || scaleY <= 0 {
			return mapping{}, fmt.Errorf("inputinject: invalid vertical scale %g for logical %gx%g and %+v", scaleY, width, height, r)
		}
		// Guard against non-finite products or tolerance when multiplying huge finite sizes.
		diff := math.Abs(r.Width*height - r.Height*width)
		tol := (width + height) / 2
		if !isFinite(diff) || !isFinite(tol) || !(diff <= tol) {
			return mapping{}, fmt.Errorf("inputinject: inconsistent client scales %g and %g for logical %gx%g and %+v", scale, scaleY, width, height, r)
		}
		if height > width {
			scale = scaleY
		}
	}
	return mapping{content: r, scale: scale}, nil
}

// screen returns the injection position of logical point (x, y), rounded
// to whole units, as Windows and X11 take whole pixels, and kept inside the
// content. On macOS the units are points, two device pixels at 2x.
func (m mapping) screen(x, y float32) (float64, float64) {
	return snap(m.content.X+float64(x)*m.scale, m.content.X, m.content.Width),
		snap(m.content.Y+float64(y)*m.scale, m.content.Y, m.content.Height)
}

// snap rounds v to a whole unit within [start, start+size).
func snap(v, start, size float64) float64 {
	return max(math.Ceil(start), min(math.Round(v), math.Ceil(start+size)-1))
}

func utf16Units(r rune) []uint16 { return utf16.AppendRune(nil, r) }
