package ui

import (
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
)

// startAgent enables the Agent protocol according to AMBI_AGENT:
//
//	stdio         serve one session on stdin/stdout
//	unix:<path>   listen on a private Unix socket, one session per connection
func (a *App) startAgent(spec string) error {
	switch {
	case spec == "":
		return nil
	case spec == "stdio":
		a.serveAgent(os.Stdin, os.Stdout)
		return nil
	case strings.HasPrefix(spec, "unix:"):
		return a.listenAgent(strings.TrimPrefix(spec, "unix:"))
	}
	return fmt.Errorf("ui: AMBI_AGENT=%q: want stdio or unix:<path>", spec)
}

// listenAgent serves connections after the platform has secured the socket.
func (a *App) listenAgent(path string) error {
	if path == "" {
		return errors.New("ui: AMBI_AGENT unix socket path is empty")
	}
	l, err := listenAgentSocket(path)
	if err != nil {
		return err
	}
	a.agentListener = l
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			if !agentPeerAllowed(c) {
				_ = c.Close()
				continue
			}
			a.serveAgentConn(c)
		}
	}()
	return nil
}

// serveAgentConn serves one session on a connection and closes it when the
// client goes away.
func (a *App) serveAgentConn(c net.Conn) {
	a.serveAgentWithClose(c, c, func() { _ = c.Close() })
}
