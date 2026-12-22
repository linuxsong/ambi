package agentserver

import (
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	maxAcceptRetries   = 8
	acceptRetryBackoff = 5 * time.Millisecond
)

type onceCloseListener struct {
	net.Listener
	closeOnce sync.Once
	closeErr  error
}

func (l *onceCloseListener) Close() error {
	l.closeOnce.Do(func() {
		if err := l.Listener.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			l.closeErr = err
		}
	})
	return l.closeErr
}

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
	listenFn := s.listenSocketFn
	s.mu.Unlock()

	if listenFn == nil {
		listenFn = listenAgentSocket
	}
	ln, err := listenFn(path)
	if err != nil {
		s.mu.Lock()
		s.starting = false
		s.startDone = nil
		s.mu.Unlock()
		close(startDone)
		return err
	}

	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		// Close and unlink before releasing startDone waiters.
		_ = ln.Close()
		s.mu.Lock()
		s.starting = false
		s.startDone = nil
		s.mu.Unlock()
		close(startDone)
		return errors.New("agentserver: server closed")
	}
	s.transportStarted = true
	s.listener = ln
	s.starting = false
	s.startDone = nil
	s.mu.Unlock()
	close(startDone)

	go s.acceptLoop(ln)
	return nil
}

func (s *Server) clearListener(ln net.Listener) {
	s.mu.Lock()
	if s.listener == ln {
		s.listener = nil
	}
	s.mu.Unlock()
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
		_ = ln.Close()
		s.clearListener(ln)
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
