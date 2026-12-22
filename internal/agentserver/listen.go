package agentserver

import (
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"time"
)

const (
	maxAcceptRetries   = 8
	acceptRetryBackoff = 5 * time.Millisecond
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
		return s.startStdio()
	case strings.HasPrefix(spec, "unix:"):
		return s.listen(strings.TrimPrefix(spec, "unix:"))
	default:
		return fmt.Errorf("agentserver: AMBI_AGENT=%q: want stdio or unix:<path>", spec)
	}
}

func (s *Server) startStdio() error {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return errors.New("agentserver: server closed")
	}
	if s.starting || s.transportStarted {
		s.mu.Unlock()
		return errors.New("agentserver: transport already started")
	}
	s.transportStarted = true
	s.mu.Unlock()
	s.Serve(os.Stdin, os.Stdout)
	return nil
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
	if s.starting || s.transportStarted {
		s.mu.Unlock()
		return errors.New("agentserver: transport already started")
	}
	startDone := make(chan struct{})
	s.starting = true
	s.startDone = startDone
	s.mu.Unlock()

	ln, err := listenAgentSocket(path)

	s.mu.Lock()
	s.starting = false
	s.startDone = nil
	close(startDone)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	if s.stopped {
		s.mu.Unlock()
		_ = ln.Close()
		return errors.New("agentserver: server closed")
	}
	s.transportStarted = true
	s.listener = ln
	s.mu.Unlock()

	go s.acceptLoop(ln)
	return nil
}

func (s *Server) isStopped() bool {
	s.mu.Lock()
	stopped := s.stopped
	s.mu.Unlock()
	return stopped
}

func isRetryableAcceptError(err error) bool {
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return true
	}
	return isRetryableAcceptErrno(err)
}

func (s *Server) acceptLoop(ln net.Listener) {
	defer func() {
		s.mu.Lock()
		if s.listener == ln {
			s.listener = nil
		}
		s.mu.Unlock()
		_ = ln.Close()
	}()
	retries := 0
	for {
		c, err := ln.Accept()
		if err != nil {
			if isRetryableAcceptError(err) && !s.isStopped() && retries < maxAcceptRetries {
				retries++
				time.Sleep(acceptRetryBackoff)
				continue
			}
			return
		}
		retries = 0
		if !agentPeerAllowed(c) {
			_ = c.Close()
			continue
		}
		s.ServeConn(c)
	}
}
