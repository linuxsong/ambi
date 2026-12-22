//go:build !unix && !windows

package agentserver

import (
	"testing"

	"github.com/linuxsong/ambi/agent"
)

func TestUnsupportedUnixSocketAndInMemoryServe(t *testing.T) {
	t.Parallel()
	if agentPeerAllowed(nil) {
		t.Fatal("expected agentPeerAllowed(nil) to be false")
	}
	app := newMockApp(false)
	defer app.stop()
	app.windows = []*mockWindow{newMockWindow(1, "main")}
	srv, err := Attach(app)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()

	if err := srv.Start("unix:/tmp/unsupported.sock"); err == nil {
		t.Fatal("expected unix socket Start to return unsupported error")
	}

	c := newPipeClient(t, srv)
	res, err := c.Hello(agent.HelloParams{Client: "wasm"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Protocol != agent.Protocol || len(res.Windows) != 1 {
		t.Fatalf("unexpected hello on non-unix target: %+v", res)
	}
}
