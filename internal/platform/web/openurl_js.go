//go:build js && wasm

package web

import (
	"context"
	"syscall/js"

	"github.com/linuxsong/ambi/internal/platform"
)

// OpenURL implements platform.Launcher by validating rawURL against the Web
// scheme allowlist and forwarding it to the main-thread window.open / relay
// bridge under OutboundBarrier.
func (p *Platform) OpenURL(ctx context.Context, rawURL string, _ platform.Window, done func(error)) {
	if p == nil {
		return
	}
	h, ok := p.outbound.Begin(ctx, p.Post, done)
	if !ok {
		return
	}
	if err := validateWebOpenURL(rawURL); err != nil {
		h.Settle(err, p.Post)
		return
	}
	if p.state.Load() != platRunning {
		h.Settle(platform.ErrUnavailable, p.Post)
		return
	}
	reqID, epoch, err := p.openURL.allocate(h)
	if err != nil {
		h.Settle(err, p.Post)
		return
	}
	if cancelErr := p.outbound.Canceled(ctx); cancelErr != nil {
		if entry, taken := p.openURL.take(reqID); taken {
			entry.stop()
			entry.handle.Settle(cancelErr, p.Post)
		}
		return
	}
	if !p.callHostBool("openURL", float64(reqID), rawURL, float64(epoch)) {
		if entry, taken := p.openURL.take(reqID); taken {
			entry.stop()
			entry.handle.Settle(platform.ErrUnavailable, p.Post)
		}
		return
	}
	p.registerOpenURLCancel(ctx, reqID)
}

func (p *Platform) registerOpenURLCancel(ctx context.Context, reqID uint64) {
	if ctx == nil || ctx.Done() == nil {
		return
	}
	// Never take or settle here: once dispatched to the main thread, host
	// openURLResult is the single settlement authority so direct opens preserve
	// their real outcome and relay cancellations free main-thread slots before
	// invoking the user callback.
	stop := context.AfterFunc(ctx, func() {
		p.Post(func() {
			if p.state.Load() == platRunning && p.openURL.has(reqID) {
				p.callHostSafe("cancelOpenURL", float64(reqID))
			}
		})
	})
	p.openURL.bindCancel(reqID, stop)
}

func (p *Platform) handleJSOpenURL(args []js.Value) any {
	if p.state.Load() != platRunning || len(args) < 1 || !isHostObject(args[0]) {
		return nil
	}
	msg := args[0]
	kindVal := msg.Get("type")
	if kindVal.Type() != js.TypeString || kindVal.String() != "openURLResult" {
		return nil
	}
	reqID, ok := parseSafeJSUint(msg.Get("reqID"), 1)
	if !ok {
		return nil
	}
	errCodeVal, ok := parseSafeJSUint(msg.Get("errCode"), 0)
	errCode := OpenURLErrUnavailable
	if ok && errCodeVal <= 255 {
		errCode = uint8(errCodeVal)
	}
	entry, taken := p.openURL.take(reqID)
	if !taken {
		return nil
	}
	entry.stop()
	entry.handle.Settle(openURLErrorFromCode(errCode), p.Post)
	return nil
}

func (p *Platform) abortOpenURLOnSuspend() {
	entries := p.openURL.setSuspended(true, p.recoveryEpoch)
	for _, e := range entries {
		e.stop()
		e.handle.Settle(platform.ErrCanceled, p.Post)
	}
}
