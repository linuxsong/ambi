//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"log/slog"
	"math"
	"os"
	"slices"
	"strconv"
	"sync"

	"github.com/ebitengine/purego"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/linuxdesktop"
)

type cursorShape uint8

const (
	shapeDefault    cursorShape = 1
	shapePointer    cursorShape = 4
	shapeText       cursorShape = 9
	shapeGrab       cursorShape = 16
	shapeGrabbing   cursorShape = 17
	shapeEast       cursorShape = 18
	shapeNorth      cursorShape = 19
	shapeNorthEast  cursorShape = 20
	shapeNorthWest  cursorShape = 21
	shapeSouth      cursorShape = 22
	shapeSouthEast  cursorShape = 23
	shapeSouthWest  cursorShape = 24
	shapeWest       cursorShape = 25
	shapeEastWest   cursorShape = 26
	shapeNorthSouth cursorShape = 27
)

func platformCursorShape(cursor platform.Cursor) cursorShape {
	switch cursor {
	case platform.CursorPointer:
		return shapePointer
	case platform.CursorText:
		return shapeText
	case platform.CursorGrab:
		return shapeGrab
	case platform.CursorGrabbing:
		return shapeGrabbing
	case platform.CursorResizeEW:
		return shapeEastWest
	case platform.CursorResizeNS:
		return shapeNorthSouth
	default:
		return shapeDefault
	}
}

var edgeCursorShapes = [...]cursorShape{
	linuxdesktop.ResizeEdgeTop:         shapeNorth,
	linuxdesktop.ResizeEdgeBottom:      shapeSouth,
	linuxdesktop.ResizeEdgeLeft:        shapeWest,
	linuxdesktop.ResizeEdgeRight:       shapeEast,
	linuxdesktop.ResizeEdgeTopLeft:     shapeNorthWest,
	linuxdesktop.ResizeEdgeTopRight:    shapeNorthEast,
	linuxdesktop.ResizeEdgeBottomLeft:  shapeSouthWest,
	linuxdesktop.ResizeEdgeBottomRight: shapeSouthEast,
}

var cursorNames = [...]struct{ name, legacy string }{
	shapeDefault:    {"default", "left_ptr"},
	shapePointer:    {"pointer", "hand2"},
	shapeText:       {"text", "xterm"},
	shapeGrab:       {"grab", "openhand"},
	shapeGrabbing:   {"grabbing", "closedhand"},
	shapeEast:       {"e-resize", "right_side"},
	shapeNorth:      {"n-resize", "top_side"},
	shapeNorthEast:  {"ne-resize", "top_right_corner"},
	shapeNorthWest:  {"nw-resize", "top_left_corner"},
	shapeSouth:      {"s-resize", "bottom_side"},
	shapeSouthEast:  {"se-resize", "bottom_right_corner"},
	shapeSouthWest:  {"sw-resize", "bottom_left_corner"},
	shapeWest:       {"w-resize", "left_side"},
	shapeEastWest:   {"ew-resize", "sb_h_double_arrow"},
	shapeNorthSouth: {"ns-resize", "sb_v_double_arrow"},
}

type cursorState struct {
	shm, shapeManager     uintptr
	themes                map[cursorThemeKey]uintptr
	reportedCursorFailure bool
}

type seatCursor struct {
	cursorDevice, cursorSurface, cursorViewport uintptr
	pointerSerial                               uint32
	appliedShape                                cursorShape
	appliedTheme                                cursorThemeKey
	appliedScale                                float32
}

type cursorThemeKey struct {
	name   string
	pixels int32
}

type cursorLibrary struct {
	load    func(string, int32, uintptr) uintptr
	destroy func(uintptr)
	get     func(uintptr, string) *nativeCursor
	buffer  func(*nativeCursorImage) uintptr
}

type nativeCursor struct {
	count  uint32
	images **nativeCursorImage
	name   *byte
}

type nativeCursorImage struct {
	width, height, hotspotX, hotspotY, delay uint32
}

var loadCursorLibrary = sync.OnceValues(func() (*cursorLibrary, error) {
	lib, err := purego.Dlopen("libwayland-cursor.so.0", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return nil, err
	}
	c := new(cursorLibrary)
	for name, target := range map[string]any{
		"wl_cursor_theme_load": &c.load, "wl_cursor_theme_destroy": &c.destroy,
		"wl_cursor_theme_get_cursor": &c.get, "wl_cursor_image_get_buffer": &c.buffer,
	} {
		symbol, err := purego.Dlsym(lib, name)
		if err != nil {
			_ = purego.Dlclose(lib)
			return nil, err
		}
		purego.RegisterFunc(target, symbol)
	}
	return c, nil
})

func (w *window) SetCursor(cursor platform.Cursor) {
	w.cursor = cursor
	if !w.closed {
		w.applyCursorForSeats()
	}
}

func (w *window) applyCursorForSeats() {
	if w == nil || w.p == nil || w.p.input == nil || len(w.p.input.seats) == 0 {
		return
	}
	inp := w.p.input
	keys := make([]uint32, 0, len(inp.seats))
	for name := range inp.seats {
		keys = append(keys, name)
	}
	slices.Sort(keys)
	for _, name := range keys {
		if s := inp.seats[name]; s != nil && s.pointed == w {
			s.applyCursor()
		}
	}
}

func (s *inputSeat) canSendCursor() bool {
	return s.pointer != 0 && s.input != nil && s.p != nil && s.p.client != nil && !s.inputStopped() && !s.p.skipNativeCleanup()
}

func (w *window) resizeEdgeAt(x, y float32) linuxdesktop.ResizeEdge {
	if w.current.csd && !w.modalBlocked && !w.current.maximized && !w.current.fullscreen && w.options.Resizable {
		return linuxdesktop.ResizeEdgeAt(x, y, float32(w.width), float32(w.height))
	}
	return linuxdesktop.ResizeEdgeNone
}

func (s *inputSeat) bindCursorShape() {
	if s.pointer != 0 && s.p.shapeManager != 0 && s.cursorDevice == 0 {
		s.cursorDevice = s.p.create(s.p.shapeManager, 1, "wp_cursor_shape_device_v1", 0, s.pointer)
		s.appliedShape = 0
		s.applyCursor()
	}
}

func (s *inputSeat) releaseCursor() {
	s.p.release(s.cursorDevice, 0)
	s.p.release(s.cursorViewport, 0)
	s.p.release(s.cursorSurface, 0)
	s.seatCursor = seatCursor{}
}

func (s *inputSeat) applyCursor() {
	w := s.pointed
	if !w.acceptsVisibleInput() {
		s.appliedShape = 0
		return
	}
	if !s.canSendCursor() {
		return
	}
	edge := w.resizeEdgeAt(s.xPos, s.yPos)
	if edge != linuxdesktop.ResizeEdgeNone && w.handler != nil {
		region := w.handler.WindowRegionAt(s.xPos, s.yPos)
		if !w.acceptsVisibleInput() {
			s.appliedShape = 0
			return
		}
		if s.pointed != w || !s.canSendCursor() {
			return
		}
		if region == platform.WindowRegionClient || region == platform.WindowRegionMove {
			edge = w.resizeEdgeAt(s.xPos, s.yPos)
		} else {
			edge = linuxdesktop.ResizeEdgeNone
		}
	} else {
		edge = linuxdesktop.ResizeEdgeNone
	}
	shape := platformCursorShape(w.cursor)
	if edge != linuxdesktop.ResizeEdgeNone {
		shape = edgeCursorShapes[edge]
	}
	if s.cursorDevice != 0 {
		if s.appliedShape != shape {
			s.p.send(s.cursorDevice, 1, uintptr(s.pointerSerial), uintptr(shape))
			s.appliedShape = shape
		}
		return
	}
	s.applyThemeCursor(shape, w.scale)
}

func (p *Platform) cursorTheme(scale float32) cursorThemeKey {
	name := os.Getenv("XCURSOR_THEME")
	if name == "" {
		name = p.settings.CursorTheme
	}
	if name == "" {
		name = "default"
	}
	size, _ := strconv.Atoi(os.Getenv("XCURSOR_SIZE"))
	if size <= 0 || size > 256 {
		size = int(p.settings.CursorSize)
	}
	if size <= 0 || size > 256 {
		size = 24
	}
	return cursorThemeKey{name: name, pixels: int32(math.Round(float64(size) * float64(scale)))}
}

func (s *inputSeat) applyThemeCursor(shape cursorShape, scale float32) {
	p := s.p
	scale = max(1, scale)
	if p.viewporter == 0 {
		scale = float32(math.Ceil(float64(scale)))
	}
	requestedScale := scale
	key := p.cursorTheme(scale)
	if s.appliedShape == shape && s.appliedTheme == key && s.appliedScale == scale {
		return
	}
	lib, err := loadCursorLibrary()
	if err != nil || p.shm == 0 {
		p.cursorFailure(err)
		return
	}
	if p.themes == nil {
		p.themes = make(map[cursorThemeKey]uintptr)
	}
	theme, loaded := p.themes[key]
	if !loaded {
		theme = lib.load(key.name, key.pixels, p.shm)
		p.themes[key] = theme
	}
	if theme == 0 {
		p.cursorFailure(nil)
		return
	}
	names := cursorNames[shape]
	cursor := lib.get(theme, names.name)
	if cursor == nil {
		cursor = lib.get(theme, names.legacy)
	}
	if cursor == nil {
		cursor = lib.get(theme, cursorNames[shapeDefault].legacy)
	}
	if cursor == nil || cursor.count == 0 || cursor.images == nil {
		p.cursorFailure(nil)
		return
	}
	img := *cursor.images
	buffer := lib.buffer(img)
	if buffer == 0 {
		p.cursorFailure(nil)
		return
	}
	if s.cursorSurface == 0 {
		s.cursorSurface = p.create(p.compositor, 0, "wl_surface", 0)
		if s.cursorSurface == 0 {
			return
		}
		if p.viewporter != 0 {
			s.cursorViewport = p.create(p.viewporter, 1, "wp_viewport", 0, s.cursorSurface)
		}
	}
	bufferScale := uint32(scale)
	if s.cursorViewport == 0 && p.client.version(s.cursorSurface) < 3 {
		bufferScale = 1
	}
	if s.cursorViewport == 0 && (img.width%bufferScale != 0 || img.height%bufferScale != 0) {
		bufferScale = 1
	}
	if s.cursorViewport == 0 {
		scale = float32(bufferScale)
	} else {
		bufferScale = 1
	}
	logical := func(v uint32) uintptr { return uintptr(int32(math.Round(float64(v) / float64(scale)))) }
	width, height := max(1, logical(img.width)), max(1, logical(img.height))
	if s.cursorViewport != 0 {
		p.send(s.cursorViewport, 2, width, height)
	}
	if p.client.version(s.cursorSurface) >= 3 {
		p.send(s.cursorSurface, 8, uintptr(bufferScale))
	}
	p.send(s.pointer, 0, uintptr(s.pointerSerial), s.cursorSurface, logical(img.hotspotX), logical(img.hotspotY))
	p.send(s.cursorSurface, 1, buffer, 0, 0)
	p.send(s.cursorSurface, 2, 0, 0, width, height)
	p.send(s.cursorSurface, 6)
	s.appliedShape, s.appliedTheme, s.appliedScale = shape, key, requestedScale
}

func (p *Platform) cursorFailure(err error) {
	if !p.reportedCursorFailure {
		p.reportedCursorFailure = true
		slog.Warn("Wayland cursor theme unavailable", "error", err)
	}
}

func (p *Platform) closeCursorThemes() {
	if len(p.themes) == 0 {
		return
	}
	lib, _ := loadCursorLibrary()
	for _, theme := range p.themes {
		if theme != 0 {
			lib.destroy(theme)
		}
	}
	p.themes = nil
}
