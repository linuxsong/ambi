//go:build linux && !android && (amd64 || arm64)

package x11

import (
	"image"
	"log"
	"os"
	"sync"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/accesskit"
	"github.com/linuxsong/ambi/internal/platform/atspi"
	"github.com/linuxsong/ambi/internal/platform/linuxdesktop"
)

type windowAccessibility struct {
	adapter         linuxdesktop.AccessibilityAdapter
	root            *platform.AXNode // Last semantic root staged while publishing.
	boundsDirty     bool
	boundsScheduled bool
}

var (
	_                         platform.Announcer                = (*window)(nil)
	_                         linuxdesktop.AccessibilityAdapter = (*accesskit.UnixAdapter)(nil)
	_                         linuxdesktop.BoundsAdapter        = (*accesskit.UnixAdapter)(nil)
	_                         linuxdesktop.AccessibilityAdapter = (*atspi.WindowAdapter)(nil)
	_                         linuxdesktop.BoundsAdapter        = (*atspi.WindowAdapter)(nil)
	accessKitUnavailable      sync.Once
	accessKitDisabledByBundle = accesskit.DisabledByBundle
	loadAccessKitLibrary      = accesskit.Load
)

func logAccessKitUnavailable(err error) {
	accessKitUnavailable.Do(func() { log.Printf("x11: AccessKit unavailable: %v", err) })
}

func loadWindowAccessKitForRequest(explicitAccessKit bool) *accesskit.Library {
	if accessKitDisabledByBundle() {
		if explicitAccessKit {
			logAccessKitUnavailable(accesskit.ErrDisabled)
		}
		return nil
	}
	library, err := loadAccessKitLibrary()
	if err != nil {
		logAccessKitUnavailable(err)
		return nil
	}
	return library
}

func (w *window) initAccessibility() {
	accessKit := os.Getenv("AMBI_ACCESSKIT")
	switch linuxdesktop.SelectLinuxA11yBackend(os.Getenv("AMBI_A11Y"), accessKit, os.Getenv("AMBI_ATSPI_NATIVE")) {
	case linuxdesktop.LinuxA11yDisabled:
		return
	case linuxdesktop.LinuxA11yNativeATSPI:
		adapter := atspi.NewWindowAdapter(w.h, float64(w.p.scale), w.p.Post, w.accessibilityPublicationChanged)
		if adapter == nil {
			return
		}
		w.accessibility = &windowAccessibility{adapter: adapter}
		return
	case linuxdesktop.LinuxA11yAccessKit:
		library := loadWindowAccessKitForRequest(accessKit == "1")
		if library == nil {
			return
		}
		adapter := library.NewUnixAdapter(w.h, float64(w.p.scale), w.p.Post, w.accessibilityPublicationChanged, linuxdesktop.ObserveATSPIListeners)
		if adapter == nil {
			return
		}
		w.accessibility = &windowAccessibility{adapter: adapter}
	}
}

// PublishesAccessibility implements platform.Window.
func (w *window) PublishesAccessibility() bool {
	return w.publishAccessibility
}

// SetAccessibility stages the committed tree for the end of the frame.
func (w *window) SetAccessibility(root *platform.AXNode) {
	if !w.publishAccessibility {
		return
	}
	state := w.accessibility
	state.root = root
	if root != nil && root.Label != w.title {
		// Keep the shared semantic tree immutable. The title belongs to the X11 window.
		titled := *root
		titled.Label = w.title
		root = &titled
	}
	state.adapter.SetRoot(root)
}

// Announce implements platform.Announcer via UnixAdapter's internal live-region
// status slot when AT-SPI publication is active.
func (w *window) Announce(message string, assertive bool) platform.AnnounceResult {
	if message == "" || w.closed || w.hidden {
		return platform.AnnounceNoListener
	}
	state := w.accessibility
	if state == nil || state.adapter == nil {
		return platform.AnnounceUnsupported
	}
	if !w.PublishesAccessibility() || !state.adapter.Publishes() {
		return platform.AnnounceNoListener
	}
	state.adapter.Announce(message, assertive)
	return platform.AnnounceDelivered
}

func (w *window) clearAccessibilityAnnouncements() {
	if w.accessibility != nil {
		w.accessibility.adapter.ClearAnnouncements()
	}
}

func (w *window) accessibilityPublicationChanged() {
	if w.accessibility == nil || w.closed {
		return
	}
	w.publishAccessibility = w.accessibility.adapter.Publishes()
	if w.publishAccessibility {
		w.accessibility.boundsDirty = true
		w.syncAccessibilityFocus()
	} else {
		w.accessibility.root = nil
	}
	if h, ok := w.h.(interface{ AccessibilityPublicationChanged() }); ok {
		h.AccessibilityPublicationChanged()
	} else {
		w.RequestFrame()
	}
}

func (w *window) syncAccessibilityFocus() {
	if w.accessibility != nil {
		w.accessibility.adapter.SetFocused(w.focused && w.isMapped() && !w.hidden)
	}
}

func (w *window) accessibilityGeometryChanged() {
	state := w.accessibility
	if state == nil {
		return
	}
	state.boundsDirty = true
	if state.boundsScheduled || !w.publishAccessibility {
		return
	}
	state.boundsScheduled = true
	w.p.Post(func() {
		if w.accessibility == state {
			state.boundsScheduled = false
			w.syncAccessibilityBounds()
		}
	})
}

func (w *window) syncAccessibilityBounds() {
	state := w.accessibility
	if state == nil || w.closed || !w.publishAccessibility || !state.boundsDirty {
		return
	}
	b, ok := state.adapter.(linuxdesktop.BoundsAdapter)
	if !ok {
		state.boundsDirty = false
		return
	}
	outer, inner, ok := w.accessibilityBounds()
	if ok {
		state.boundsDirty = false
		b.SetWindowBounds(outer, inner)
	}
}

func (w *window) accessibilityBounds() (outer, inner image.Rectangle, ok bool) {
	p := w.p
	var x, y int32
	var child uint64
	if p.x.translateCoordinates(p.dpy, w.id, p.root, 0, 0, &x, &y, &child) == 0 {
		return image.Rectangle{}, image.Rectangle{}, false
	}
	inner = image.Rect(int(x), int(y), int(x)+int(w.currentSize.w), int(y)+int(w.currentSize.h))
	outer = inner
	if p.atoms.netFrameExtents == 0 {
		p.atoms.netFrameExtents = p.x.internAtom(p.dpy, "_NET_FRAME_EXTENTS", 0)
	}
	if extents := p.property32(w.id, p.atoms.netFrameExtents, xaCardinal); len(extents) == 4 {
		outer.Min.X -= int(uint32(extents[0]))
		outer.Max.X += int(uint32(extents[1]))
		outer.Min.Y -= int(uint32(extents[2]))
		outer.Max.Y += int(uint32(extents[3]))
	}
	return outer, inner, true
}
