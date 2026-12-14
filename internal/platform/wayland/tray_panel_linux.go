//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"errors"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

var (
	_ platform.TrayPanelSupport        = (*Platform)(nil)
	_ platform.TrayPanel               = (*trayPanel)(nil)
	_ platform.TrayPanelAnchoredSizing = (*trayPanel)(nil)
	_ platform.TrayPanelAsyncResize    = (*trayPanel)(nil)
	_ platform.DeferredDestroy         = (*trayPanel)(nil)
	_ platform.PresentationController  = (*trayPanel)(nil)
)

type trayPanel struct {
	*window
	owner       *waylandTray
	panelWidth  float32
	panelHeight float32
}

// NewTrayPanel implements platform.TrayPanelSupport with an undecorated,
// fixed-size xdg_toplevel surface kept unmapped until ShowAtTray.
func (p *Platform) NewTrayPanel(tr platform.Tray, opts platform.TrayPanelOptions, h platform.Handler) (platform.TrayPanel, error) {
	if h == nil {
		return nil, errors.New("wayland: NewTrayPanel requires a handler")
	}
	p.mu.Lock()
	dead := p.dead
	p.mu.Unlock()
	if dead || p.shuttingDown || p.quit.Load() || p.display == 0 {
		return nil, errors.New("wayland: NewTrayPanel called when platform stopped")
	}
	owner, ok := tr.(*waylandTray)
	if !ok || owner == nil || owner.closed || owner.p != p {
		return nil, errors.New("wayland: NewTrayPanel requires an open wayland tray")
	}

	pw, ph := normalizeTrayPanelSize(opts.Width, opts.Height)
	cw, ch := float32(ceilTrayPanelDimension(pw)), float32(ceilTrayPanelDimension(ph))
	tp := &trayPanel{
		owner:       owner,
		panelWidth:  cw,
		panelHeight: ch,
	}
	w, err := p.newToplevelWindow(platform.WindowOptions{
		Title:     "ambi tray panel",
		Width:     cw,
		Height:    ch,
		Resizable: false,
		Hidden:    true,
	}, h, tp)
	if err != nil {
		return nil, err
	}
	tp.window = w
	owner.setPanel(tp)
	return tp, nil
}

// ShowAtTray implements platform.TrayPanel.
func (tp *trayPanel) ShowAtTray(_ *platform.TrayAnchor) {
	if tp.closed {
		return
	}
	if tp.owner != nil {
		tp.owner.clearSuppressToggle()
	}
	tp.activateSurface()
	if !tp.closed {
		tp.RequestFrame()
	}
}

// HidePanel implements platform.TrayPanel.
func (tp *trayPanel) HidePanel() {
	if tp.closed || tp.hidden {
		return
	}
	tp.pacing.pending = false
	tp.pacing.repaint = false
	tp.hideSurface()
}

// SetContentSize implements platform.TrayPanel.
func (tp *trayPanel) SetContentSize(width, height float32) {
	if tp.closed {
		return
	}
	pw, ph := normalizeTrayPanelSize(width, height)
	tp.panelWidth, tp.panelHeight = pw, ph
	tp.width, tp.height = ceilTrayPanelDimension(pw), ceilTrayPanelDimension(ph)
	tp.reconcileSizeLimits(false)
	if !tp.hidden && !tp.closed {
		tp.updateSize()
		if !tp.closed {
			tp.RequestFrame()
		}
	}
}

// SetContentSizeAt implements platform.TrayPanelAnchoredSizing.
func (tp *trayPanel) SetContentSizeAt(width, height float32, _ *platform.TrayAnchor) {
	tp.SetContentSize(width, height)
}

// AsyncResizeReceipts implements platform.TrayPanelAsyncResize.
func (tp *trayPanel) AsyncResizeReceipts() bool { return true }

func (tp *trayPanel) detachOwner() {
	if tp.owner != nil {
		o := tp.owner
		tp.owner = nil
		if o.panel == tp {
			o.setPanel(nil)
		}
	}
}

func (tp *trayPanel) armOwnerSuppress(d time.Duration) {
	if tp.owner != nil && !tp.owner.closed {
		tp.owner.armSuppressToggle(d)
	}
}
