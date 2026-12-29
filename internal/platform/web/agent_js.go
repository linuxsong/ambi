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
// for each JSON-Lines Agent session opened by the main thread. A nil handler
// rejects new sessions fail-closed.
func (p *Platform) SetAgentSessionHandler(fn func(io.ReadWriteCloser)) {
	if p == nil {
		return
	}
	p.agent.setHandler(fn)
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
		if !p.agent.pushLine(connID, []byte(lineVal.String())) {
			p.sendAgentClose(connID)
		}
	case "agentClose":
		p.agent.handleClose(connID)
	default:
	}
	return nil
}
