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
	relinkGen   uint64
	panelWidth  float32
	panelHeight float32
}

func (tp *trayPanel) isClosed() bool {
	return tp == nil || tp.window == nil || tp.window.closed
}

func clearTrayPanel(t *waylandTray) {
	if t == nil {
		return
	}
	t.panel = nil
	t.clearSuppressToggle()
}

func detachPanel(tp *trayPanel) {
	if tp == nil || tp.owner == nil {
		return
	}
	prev := tp.owner
	tp.owner = nil
	tp.relinkGen++
	if prev.panel == tp {
		prev.panel = nil
	}
	prev.clearSuppressToggle()
}

// relinkPanel is the sole mutator of trayPanel.owner and its tray.panel mirror
// cache. Passing target==nil detaches tp; passing tp==nil clears target and
// detaches target.panel only if target still owns it.
func relinkPanel(target *waylandTray, tp *trayPanel) {
	if target == nil {
		detachPanel(tp)
		return
	}
	if old := target.panel; old != nil && old != tp {
		if old.owner == target {
			detachPanel(old)
		}
		clearTrayPanel(target)
	}
	if tp == nil {
		clearTrayPanel(target)
		return
	}
	if tp.owner != nil && tp.owner != target {
		detachPanel(tp)
	}
	changed := tp.owner != target || target.panel != tp
	tp.owner = target
	target.panel = tp
	if changed {
		tp.relinkGen++
	}
	target.clearSuppressToggle()
}

type panelFocusLoss struct {
	panel    *trayPanel
	owner    *waylandTray
	suppress time.Duration
	gen      uint64
}

func (tp *trayPanel) prepareFocusLoss(suppress time.Duration) panelFocusLoss {
	if tp.isClosed() || tp.window.hidden || tp.owner == nil || tp.owner.closed || suppress <= 0 {
		return panelFocusLoss{}
	}
	return panelFocusLoss{
		panel:    tp,
		owner:    tp.owner,
		suppress: suppress,
		gen:      tp.relinkGen,
	}
}

func (loss panelFocusLoss) commit() trayFocusLoss {
	if loss.suppress <= 0 || loss.panel.isClosed() || !loss.panel.window.hidden || loss.panel.window.focused {
		return trayFocusLoss{}
	}
	if loss.owner == nil || loss.owner.closed || loss.panel.owner != loss.owner ||
		loss.panel.relinkGen != loss.gen || loss.owner.livePanel() != loss.panel {
		return trayFocusLoss{}
	}
	loss.owner.armSuppressToggle(loss.suppress)
	return trayFocusLoss{
		deadline: &loss.owner.suppressToggleUntil,
		armed:    loss.owner.suppressToggleUntil,
	}
}

// NewTrayPanel implements platform.TrayPanelSupport with an undecorated,
// fixed-size xdg_toplevel surface kept unmapped until ShowAtTray.
func (p *Platform) NewTrayPanel(tr platform.Tray, opts platform.TrayPanelOptions, h platform.Handler) (platform.TrayPanel, error) {
	if h == nil {
		return nil, errors.New("wayland: NewTrayPanel requires a handler")
	}
	if p.isQuitting() || p.display == 0 {
		return nil, errors.New("wayland: NewTrayPanel called when platform stopped")
	}
	owner, ok := tr.(*waylandTray)
	if !ok || owner == nil || owner.closed || owner.p != p {
		return nil, errors.New("wayland: NewTrayPanel requires an open wayland tray")
	}

	pw, ph := normalizeTrayPanelSize(opts.Width, opts.Height)
	cw, ch := float32(ceilTrayPanelDimension(pw)), float32(ceilTrayPanelDimension(ph))
	tp := &trayPanel{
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
	relinkPanel(owner, tp)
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
	newW, newH := ceilTrayPanelDimension(pw), ceilTrayPanelDimension(ph)
	if newW != tp.width || newH != tp.height {
		tp.width, tp.height = newW, newH
		tp.notifyGen++
	}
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
	relinkPanel(nil, tp)
}

func (tp *trayPanel) armOwnerSuppress(d time.Duration) {
	if tp.owner != nil && !tp.owner.closed {
		tp.owner.armSuppressToggle(d)
	}
}
