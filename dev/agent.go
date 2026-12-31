package dev

import (
	"context"
	"errors"
	"io"
	"net"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/internal/agentserver"
	"github.com/linuxsong/ambi/internal/corebridge"
)

var (
	errNilAgentServer         = errors.New("dev: agent server is nil")
	errHeadlessAgentReentrant = errors.New("dev: Headless.Agent client cannot be called reentrantly on the UI thread")
)

type agentConfig struct{}

// AgentOption configures an AgentServer created by AttachAgent.
type AgentOption func(*agentConfig)

// AgentServer exposes an Agent protocol server attached to a *core.App.
type AgentServer struct {
	srv *agentserver.Server
}

// AttachAgent attaches an Agent protocol server to app and installs the
// software offscreen screenshot rasterizer factory when none is configured.
func AttachAgent(app *core.App, opts ...AgentOption) (*AgentServer, error) {
	_ = opts
	bridge := corebridge.AppBridge(app)
	srv, err := agentserver.Attach(bridge)
	if err != nil {
		return nil, err
	}
	ensureSoftwareScreenshotFactory(bridge)
	return &AgentServer{srv: srv}, nil
}

// Start activates the transport described by spec ("", "stdio", or "unix:<path>").
func (s *AgentServer) Start(spec string) error {
	if s == nil || s.srv == nil {
		return errNilAgentServer
	}
	return s.srv.Start(spec)
}

// Serve attaches an in-process Agent protocol session to r and w.
func (s *AgentServer) Serve(r io.Reader, w io.Writer) {
	if s == nil || s.srv == nil {
		return
	}
	s.srv.Serve(r, w)
}

// ServeConn serves one Agent protocol session on c and closes c on teardown.
func (s *AgentServer) ServeConn(c net.Conn) {
	if s == nil || s.srv == nil {
		if c != nil {
			_ = c.Close()
		}
		return
	}
	s.srv.ServeConn(c)
}

// Close stops accepting new sessions, detaches the server from its App, and
// closes all active sessions.
func (s *AgentServer) Close() error {
	if s == nil || s.srv == nil {
		return nil
	}
	return s.srv.Close()
}

func callRecoverDev(fn func()) (recovered any) {
	defer func() {
		recovered = recover()
	}()
	fn()
	return nil
}

func closedAgentClient() *agent.Client {
	r, w := io.Pipe()
	_ = r.Close()
	_ = w.Close()
	client := agent.NewClient(r, w)
	_ = client.Close()
	return client
}

type headlessAgentTransport struct {
	w   *io.PipeWriter
	ext corebridge.HeadlessAgentExt
}

func (t *headlessAgentTransport) Write(p []byte) (int, error) {
	return t.w.Write(p)
}

func (t *headlessAgentTransport) Close() error {
	return t.w.Close()
}

func (t *headlessAgentTransport) CanCall() error {
	if !t.ext.IsUIThread() {
		return nil
	}
	if !t.ext.AppCanAttach() {
		return nil
	}
	if !t.ext.CanPumpInline() {
		return errHeadlessAgentReentrant
	}
	return nil
}

func waitResponseBlocking(ctx context.Context, ch <-chan agent.Response) (agent.Response, bool, error) {
	select {
	case resp, ok := <-ch:
		return resp, ok, nil
	case <-ctx.Done():
		return agent.Response{}, false, ctx.Err()
	}
}

func (t *headlessAgentTransport) WaitResponse(ctx context.Context, ch <-chan agent.Response) (agent.Response, bool, error) {
	if !t.ext.IsUIThread() {
		return waitResponseBlocking(ctx, ch)
	}
	wakeCh := t.ext.ExtWakeCh()
	for {
		if !t.ext.AppCanAttach() {
			return waitResponseBlocking(ctx, ch)
		}
		select {
		case resp, ok := <-ch:
			return resp, ok, nil
		case <-ctx.Done():
			return agent.Response{}, false, ctx.Err()
		default:
		}
		if t.ext.PumpAppOnce() {
			continue
		}
		select {
		case resp, ok := <-ch:
			return resp, ok, nil
		case <-ctx.Done():
			return agent.Response{}, false, ctx.Err()
		case <-wakeCh:
		}
	}
}

func (h *Headless) ensureAgentServer(ext corebridge.HeadlessAgentExt) (*agentserver.Server, bool) {
	if !ext.AppCanAttach() {
		return nil, false
	}
	if h.agentSrv != nil {
		return h.agentSrv, true
	}
	bridge := corebridge.AppBridge(h.App())
	srv, err := agentserver.Attach(bridge)
	if err != nil {
		return nil, false
	}
	ensureSoftwareScreenshotFactory(bridge)
	h.agentSrv = srv
	return srv, true
}

// Agent returns an independent in-process *agent.Client attached to h's App.
// UI-thread-only; returned *agent.Client is goroutine-safe. Reuses M1.8b-1's
// software rasterizer factory. For nil/zero/closed h or unattachable App,
// returns an already-closed non-nil *agent.Client (never nil).
func (h *Headless) Agent() *agent.Client {
	if h.isNil() || h.closed {
		return closedAgentClient()
	}
	ext, ok := h.handle.(corebridge.HeadlessAgentExt)
	if !ok {
		return closedAgentClient()
	}
	srv, ok := h.ensureAgentServer(ext)
	if !ok {
		return closedAgentClient()
	}
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	srv.Serve(c2sR, s2cW)
	return agent.NewClient(s2cR, &headlessAgentTransport{w: c2sW, ext: ext})
}

func drainHeadlessAgentServer(handle corebridge.HeadlessHandle, srv *agentserver.Server) any {
	ext, ok := handle.(corebridge.HeadlessAgentExt)
	if !ok {
		return nil
	}
	return callRecoverDev(func() {
		ext.AfterCloseFinalize(srv.DrainClose)
	})
}
