//go:build js && wasm

package web

import (
	"bufio"
	"io"
	"strings"
	"syscall/js"
	"testing"
	"time"
)

type mockAgentHost struct {
	*mockHost
	onAgent   js.Value
	sentLines []struct {
		connID uint64
		line   string
	}
	closedIDs []uint64
	sendOK    bool
}

func newMockAgentHost(t *testing.T) *mockAgentHost {
	t.Helper()
	base := newMockHost(map[string]any{
		"width":      640,
		"height":     480,
		"scale":      1,
		"physWidth":  640,
		"physHeight": 480,
		"focused":    true,
		"docVisible": true,
	})
	mah := &mockAgentHost{mockHost: base, sendOK: true}
	add := func(name string, fn func(args []js.Value) any) {
		f := js.FuncOf(func(_ js.Value, args []js.Value) any { return fn(args) })
		mah.funcs = append(mah.funcs, f)
		mah.obj.Set(name, f)
	}
	add("setAgentHandler", func(args []js.Value) any {
		mah.onAgent = args[0]
		return nil
	})
	add("agentSend", func(args []js.Value) any {
		if !mah.sendOK {
			return false
		}
		mah.sentLines = append(mah.sentLines, struct {
			connID uint64
			line   string
		}{connID: uint64(args[0].Float()), line: args[1].String()})
		return true
	})
	add("agentClose", func(args []js.Value) any {
		mah.closedIDs = append(mah.closedIDs, uint64(args[0].Float()))
		return nil
	})
	return mah
}

func jsAgentMsg(typ string, connID uint64, line string) js.Value {
	obj := js.Global().Get("Object").New()
	obj.Set("type", typ)
	obj.Set("connID", float64(connID))
	if line != "" {
		obj.Set("line", line)
	}
	return obj
}

func TestPlatformAgentBridgeWasm(t *testing.T) {
	// nil receiver safety.
	var nilPlat *Platform
	nilPlat.SetAgentSessionHandler(nil)

	mah := newMockAgentHost(t)
	defer mah.release()

	p := newWithHost(mah.obj)
	eofSeen := make(chan struct{}, 2)
	agentHandler := func(conn io.ReadWriteCloser) {
		defer func() { _ = conn.Close() }()
		scanner := bufio.NewScanner(conn)
		scanner.Buffer(make([]byte, 1024), maxAgentLineBytes+1)
		for scanner.Scan() {
			line := scanner.Text()
			if _, err := io.WriteString(conn, line+"\n"); err != nil {
				break
			}
		}
		eofSeen <- struct{}{}
	}

	err := p.Run(func() {
		// Late registration during ready() must still bind setAgentHandler.
		p.SetAgentSessionHandler(agentHandler)
		if mah.onAgent.Type() != js.TypeFunction {
			t.Fatal("expected setAgentHandler to be bound when handler installed during Run")
		}
		if p.LiveJSFuncs() != 5 {
			t.Fatalf("LiveJSFuncs during Run = %d, want 5", p.LiveJSFuncs())
		}
		// Invalid inputs are ignored safely without panicking.
		mah.onAgent.Invoke()
		mah.onAgent.Invoke(js.Global().Get("Object").New())
		badType := js.Global().Get("Object").New()
		badType.Set("type", "agentOpen")
		badType.Set("connID", 0)
		mah.onAgent.Invoke(badType)
		mah.onAgent.Invoke(jsAgentMsg("unknown", 1, ""))

		// Round-trip echo on conn 1.
		mah.onAgent.Invoke(jsAgentMsg("agentOpen", 1, ""))
		mah.onAgent.Invoke(jsAgentMsg("agentLine", 1, `{"id":"1","method":"hello"}`))
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) && len(mah.sentLines) < 1 {
			time.Sleep(5 * time.Millisecond)
		}
		if len(mah.sentLines) != 1 || mah.sentLines[0].connID != 1 || mah.sentLines[0].line != `{"id":"1","method":"hello"}` {
			t.Fatalf("unexpected sentLines: %+v", mah.sentLines)
		}

		// Oversized line fails closed and sends agentClose.
		oversized := strings.Repeat("x", maxAgentLineBytes+3)
		mah.onAgent.Invoke(jsAgentMsg("agentLine", 1, oversized))
		select {
		case <-eofSeen:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for conn 1 EOF after oversized line")
		}
		if len(mah.closedIDs) == 0 || mah.closedIDs[len(mah.closedIDs)-1] != 1 {
			t.Fatalf("expected agentClose(1), got %v", mah.closedIDs)
		}

		// Open conn 2, then duplicate open reclaims conn 2 and sends agentClose(2).
		mah.onAgent.Invoke(jsAgentMsg("agentOpen", 2, ""))
		mah.onAgent.Invoke(jsAgentMsg("agentOpen", 2, ""))
		select {
		case <-eofSeen:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for duplicate conn 2 EOF")
		}
		// Reopen conn 2 and keep its reader blocked so teardown unblocks it with io.EOF.
		mah.onAgent.Invoke(jsAgentMsg("agentOpen", 2, ""))

		// Explicit agentClose from JS closes conn 3 cleanly.
		mah.onAgent.Invoke(jsAgentMsg("agentOpen", 3, ""))
		mah.onAgent.Invoke(jsAgentMsg("agentClose", 3, ""))
		select {
		case <-eofSeen:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for conn 3 EOF")
		}

		// Missing line string fails closed.
		mah.onAgent.Invoke(jsAgentMsg("agentOpen", 4, ""))
		badLine := jsAgentMsg("agentLine", 4, "")
		mah.onAgent.Invoke(badLine)
		select {
		case <-eofSeen:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for conn 4 EOF")
		}

		p.Quit()
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-eofSeen:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for conn 2 EOF on teardown")
	}
	if p.LiveJSFuncs() != 0 {
		t.Fatalf("LiveJSFuncs after Run = %d, want 0", p.LiveJSFuncs())
	}
	// SetAgentSessionHandler while platRunning but before installJSFuncs must not consume agentHandlerBound.
	earlyPlat := newWithHost(mah.obj)
	earlyPlat.state.Store(platRunning)
	earlyPlat.SetAgentSessionHandler(agentHandler)
	earlyPlat.installJSFuncs()
	earlyPlat.bindAgentHandlerIfRunning()
	if !earlyPlat.agentHandlerBound || mah.onAgent.Type() != js.TypeFunction {
		earlyPlat.releaseJSFuncs()
		t.Fatal("expected late bindAgentHandlerIfRunning to succeed once jsFuncs installed")
	}
	earlyPlat.releaseJSFuncs()
	if earlyPlat.agentHandlerBound {
		t.Fatal("releaseJSFuncs must reset agentHandlerBound")
	}

	// agentOpen after shutdown closes immediately.
	before := len(mah.closedIDs)
	p.handleJSAgent([]js.Value{jsAgentMsg("agentOpen", 99, "")})
	if len(mah.closedIDs) != before+1 || mah.closedIDs[len(mah.closedIDs)-1] != 99 {
		t.Fatalf("expected post-shutdown agentClose(99), got %v", mah.closedIDs)
	}
}
