//go:build js && wasm

package web

import (
	"io"
	"syscall/js"
)

func (p *Platform) initAgentBridge() {
	p.agent.sendLine = p.sendAgentLine
	p.agent.sendClose = p.sendAgentClose
}

// SetAgentSessionHandler installs the handler invoked in a dedicated goroutine
// for each JSON-Lines Agent session opened by the main thread. Ownership of
// conn transfers to fn, which must close conn when done (e.g. synchronously via
// defer conn.Close(), or asynchronously via agentserver.Server.Serve); the
// platform closes conn only if fn panics. A nil handler rejects new sessions
// fail-closed.
func (p *Platform) SetAgentSessionHandler(fn func(io.ReadWriteCloser)) {
	if p == nil {
		return
	}
	p.agent.setHandler(fn)
	if fn != nil {
		p.bindAgentHandlerIfRunning()
	}
}

func (p *Platform) hasAgentHandler() bool {
	p.agent.mu.Lock()
	ok := p.agent.handler != nil
	p.agent.mu.Unlock()
	return ok
}

func (p *Platform) bindAgentHandlerIfRunning() {
	p.mu.Lock()
	if p.state.Load() == platRunning && !p.quitRequested.Load() && !p.agentHandlerBound && len(p.jsFuncs) > 4 {
		p.agentHandlerBound = true
		// worker.mjs setAgentHandler only stores the callback and schedules drain without re-entering Go.
		p.callHostSafe("setAgentHandler", p.jsFuncs[4])
	}
	p.mu.Unlock()
}

func (p *Platform) sendAgentLine(connID uint64, line string) bool {
	return p.callHostBool("agentSend", float64(connID), line)
}

func (p *Platform) sendAgentClose(connID uint64) {
	p.callHostSafe("agentClose", float64(connID))
}

func (p *Platform) handleJSAgent(args []js.Value) any {
	if len(args) < 1 || !isHostObject(args[0]) {
		return nil
	}
	msg := args[0]
	typeVal := msg.Get("type")
	if typeVal.Type() != js.TypeString {
		return nil
	}
	connID, ok := parseSafeJSUint(msg.Get("connID"), 1)
	if !ok {
		return nil
	}
	kind := typeVal.String()
	if p.state.Load() != platRunning || p.quitRequested.Load() {
		if kind == "agentOpen" {
			p.sendAgentClose(connID)
		}
		return nil
	}
	switch kind {
	case "agentOpen":
		if !p.agent.openConn(connID) {
			p.sendAgentClose(connID)
		}
	case "agentLine":
		lineVal := msg.Get("line")
		if lineVal.Type() != js.TypeString {
			p.agent.handleClose(connID)
			p.sendAgentClose(connID)
			return nil
		}
		_ = p.agent.pushLine(connID, []byte(lineVal.String()))
	case "agentClose":
		p.agent.handleClose(connID)
	default:
	}
	return nil
}
