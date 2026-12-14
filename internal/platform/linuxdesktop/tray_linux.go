//go:build linux && !android && (amd64 || arm64)

package linuxdesktop

import (
	"fmt"
	"slices"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/sni"
)

var _ platform.TraySupport = (*Services)(nil)

// monitor returns the tray availability monitor, created on first use; it
// fails without a session bus.
func (p *Services) monitor() (*sni.Monitor, error) {
	if !p.trayInit {
		p.trayInit = true
		p.trayMonitor, p.trayErr = sni.NewMonitor(p.post, func(available bool) {
			if p.AppHandler != nil {
				p.AppHandler.TrayAvailableChanged(available)
			}
		})
	}
	return p.trayMonitor, p.trayErr
}

// TrayAvailable implements platform.TraySupport.
func (p *Services) TrayAvailable() bool {
	m, err := p.monitor()
	return err == nil && m.Available()
}

// NewTray implements platform.TraySupport with a StatusNotifierItem.
func (p *Services) NewTray(spec platform.TraySpec, h platform.TrayHandler) (platform.Tray, error) {
	if _, err := p.monitor(); err != nil {
		return nil, fmt.Errorf("%s: tray: %w", p.backend, err)
	}
	it, err := sni.New(spec, h, p.post)
	if err != nil {
		return nil, fmt.Errorf("%s: tray: %w", p.backend, err)
	}
	t := &tray{Item: it, p: p}
	p.trays = append(p.trays, t)
	return t, nil
}

type tray struct {
	*sni.Item
	p *Services
}

func (t *tray) Close() {
	t.Item.Close()
	t.p.trays = slices.DeleteFunc(t.p.trays, func(o *tray) bool { return o == t })
}

// closeTrays removes the status items and stops the monitor (shutdown).
func (p *Services) closeTrays() {
	for _, t := range slices.Clone(p.trays) {
		t.Close()
	}
	if p.trayMonitor != nil {
		p.trayMonitor.Close()
	}
}
