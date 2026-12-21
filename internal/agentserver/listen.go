package agentserver

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

// Start enables the Agent protocol according to spec:
//
//	""            no transport started
//	stdio         serve one session on os.Stdin and os.Stdout
//	unix:<path>   listen on a private Unix socket, one session per connection
func (s *Server) Start(spec string) error {
	switch {
	case spec == "":
		return nil
	case spec == "stdio":
		s.Serve(os.Stdin, os.Stdout)
		return nil
	case strings.HasPrefix(spec, "unix:"):
		return s.listen(strings.TrimPrefix(spec, "unix:"))
	default:
		return fmt.Errorf("agentserver: AMBI_AGENT=%q: want stdio or unix:<path>", spec)
	}
}

func (s *Server) listen(path string) error {
	if path == "" {
		return errors.New("agentserver: unix socket path is empty")
	}
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return errors.New("agentserver: server closed")
	}
	if s.listener != nil {
		s.mu.Unlock()
		return errors.New("agentserver: listener already started")
	}
	s.mu.Unlock()

	ln, err := listenAgentSocket(path)
	if err != nil {
		return err
	}

	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		_ = ln.Close()
		return errors.New("agentserver: server closed")
	}
	if s.listener != nil {
		s.mu.Unlock()
		_ = ln.Close()
		return errors.New("agentserver: listener already started")
	}
	s.listener = ln
	s.mu.Unlock()

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			if !agentPeerAllowed(c) {
				_ = c.Close()
				continue
			}
			s.ServeConn(c)
		}
	}()
	return nil
}
