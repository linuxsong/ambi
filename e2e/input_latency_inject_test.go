package e2e

import (
	"testing"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/inputinject"
)

// injectLatency sends the input latency test's input through the shared
// injection driver (D1170).
type injectLatency struct {
	t *testing.T
	d *inputinject.Driver
}

func openLatencyDriver(t *testing.T, a *app) latencyDriver {
	t.Helper()
	d := a.injector(t)
	mustInject(t, d.Activate())
	return injectLatency{t, d}
}

func (l injectLatency) move(n *agent.Node) {
	x, y := center(n)
	mustInject(l.t, l.d.Move(x, y))
}

func (l injectLatency) click(n *agent.Node) { clickNode(l.t, l.d, n) }

func (l injectLatency) wheelDown(n *agent.Node) {
	x, y := center(n)
	mustInject(l.t, l.d.Wheel(x, y, 0, 1))
}

func (l injectLatency) text(s string) { mustInject(l.t, l.d.Text(s)) }

func (l injectLatency) enter() { mustInject(l.t, l.d.Key(inputinject.KeyReturn, 0)) }
