//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"log"
	"os"
	"sync"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/accesskit"
	"github.com/linuxsong/ambi/internal/platform/atspi"
	"github.com/linuxsong/ambi/internal/platform/linuxdesktop"
)

var (
	_ platform.Announcer                = (*window)(nil)
	_ linuxdesktop.AccessibilityAdapter = (*accesskit.UnixAdapter)(nil)
	_ linuxdesktop.AccessibilityAdapter = (*atspi.WindowAdapter)(nil)
)

type windowAccessibility struct {
	adapter linuxdesktop.AccessibilityAdapter
	root    *platform.AXNode // Last semantic root staged while publishing.
}

var (
	accessKitUnavailable      sync.Once
	accessKitDisabledByBundle = accesskit.DisabledByBundle
	loadAccessKitLibrary      = accesskit.Load
)

func logAccessKitUnavailable(err error) {
	accessKitUnavailable.Do(func() { log.Printf("wayland: AccessKit unavailable: %v", err) })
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
		// ADR-039 §6.4: Wayland exposes window- and parent-relative AT-SPI
		// coordinates in logical surface pixels and omits root screen bounds.
		adapter := atspi.NewWindowAdapter(w.handler, 1, w.p.Post, w.accessibilityPublicationChanged)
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
		// ADR-039 §6.4: Wayland exposes window- and parent-relative AT-SPI
		// coordinates in logical surface pixels and omits root screen bounds.
		adapter := library.NewUnixAdapter(w.handler, 1, w.p.Post, w.accessibilityPublicationChanged, linuxdesktop.ObserveATSPIListeners)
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
		// Keep the shared semantic tree immutable. The title belongs to the Wayland window.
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

func (w *window) accessibilityPublicationChanged() {
	if w.accessibility == nil || w.closed {
		return
	}
	w.publishAccessibility = w.accessibility.adapter.Publishes()
	if w.publishAccessibility {
		w.syncAccessibilityFocus()
	} else {
		w.accessibility.root = nil
	}
	if h, ok := w.handler.(interface{ AccessibilityPublicationChanged() }); ok {
		h.AccessibilityPublicationChanged()
	} else {
		w.RequestFrame()
	}
}

func (w *window) syncAccessibilityFocus() {
	if w.accessibility != nil {
		w.accessibility.adapter.SetFocused(w.focused && !w.hidden && !w.closed)
	}
}

func (w *window) closeAccessibility() {
	w.publishAccessibility = false
	w.focused = false
	if state := w.accessibility; state != nil {
		w.accessibility = nil
		state.root = nil
		state.adapter.Close()
	}
}
