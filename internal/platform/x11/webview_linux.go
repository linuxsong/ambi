//go:build linux && !android && (amd64 || arm64)

package x11

import (
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/linuxwpe"
)

var (
	_ platform.WebsiteData        = (*plat)(nil)
	_ platform.HostSupport        = (*window)(nil)
	_ platform.HostCompositing    = (*window)(nil)
	_ platform.HostInputForwarder = (*window)(nil)
)

func (p *plat) ensureWPE() *linuxwpe.Manager {
	if p.wpe == nil {
		p.wpe = linuxwpe.NewManager(p.Post)
		// Bind storage before even a windowless ClearWebsiteData can probe WPE.
		setup := p.wpe.NewWindowHosts(linuxwpe.WindowCallbacks{})
		if err := setup.HostCommand("", p.identity); err != nil {
			p.wpe.Close()
		}
		setup.Close()
		p.wpe.SetClipboard(linuxwpe.ClipboardCallbacks{
			ReadText:  p.ReadClipboard,
			WriteText: p.WriteClipboard,
		})
	}
	return p.wpe
}

// ClearWebsiteData implements platform.WebsiteData via the application's
// WebKitNetworkSession when WPEPlatform 2.54.3+ is available.
func (p *plat) ClearWebsiteData(done func(error)) {
	p.ensureWPE().ClearWebsiteData(done)
}

func (w *window) ensureWebHosts() *linuxwpe.WindowHosts {
	if w.webHosts == nil && w.p != nil {
		w.webHosts = w.p.ensureWPE().NewWindowHosts(linuxwpe.WindowCallbacks{
			Post:    w.p.Post,
			Scale:   func() float32 { return w.p.scale },
			Live:    func() bool { return !w.closed && !w.p.isDead() },
			Handler: func() platform.Handler { return w.h },
		})
	}
	return w.webHosts
}

func (w *window) closeWebHosts() {
	if w.webHosts != nil {
		w.webHosts.Close()
		w.webHosts = nil
	}
}

func (w *window) SupportsHost(kind platform.HostKind) bool {
	if w.closed || w.p.isDead() || kind != platform.HostWebView {
		return false
	}
	return w.ensureWebHosts().SupportsHost(kind)
}

func (w *window) HostIsComposited(kind platform.HostKind) bool {
	if w.closed || w.p.isDead() || kind != platform.HostWebView {
		return false
	}
	return w.ensureWebHosts().HostIsComposited(kind)
}

func (w *window) SyncHosts(specs []platform.HostSpec) {
	if w.closed || w.p.isDead() {
		return
	}
	if len(specs) == 0 && w.webHosts == nil {
		return
	}
	w.ensureWebHosts().SyncHosts(specs)
}

func (w *window) HostCommand(id string, cmd any) error {
	if w.closed || w.p.isDead() || w.webHosts == nil {
		return platform.ErrUnsupported
	}
	return w.webHosts.HostCommand(id, cmd)
}

func (w *window) HostSnapshot(id string) platform.HostImage {
	if w.closed || w.p.isDead() || w.webHosts == nil {
		return platform.HostImage{}
	}
	return w.webHosts.HostSnapshot(id)
}

func (w *window) HostPointer(id string, ev platform.PointerEvent) bool {
	if w.closed || w.p.isDead() || w.webHosts == nil {
		return false
	}
	return w.webHosts.HostPointer(id, ev)
}

func (w *window) HostScroll(id string, ev platform.ScrollEvent) bool {
	if w.closed || w.p.isDead() || w.webHosts == nil {
		return false
	}
	return w.webHosts.HostScroll(id, ev)
}

func (w *window) HostKey(id string, ev platform.KeyEvent) bool {
	if w.closed || w.p.isDead() || w.webHosts == nil {
		return false
	}
	return w.webHosts.HostKey(id, ev)
}

func (w *window) HostIME(id string, ev platform.HostIMEEvent) bool {
	if w.closed || w.p.isDead() || w.webHosts == nil {
		return false
	}
	return w.webHosts.HostIME(id, ev)
}
