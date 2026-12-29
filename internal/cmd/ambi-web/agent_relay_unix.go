//go:build unix && !js

package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"
)

func listenAgentSocket(socketPath string) (net.Listener, func(), error) {
	if socketPath == "" {
		return nil, nil, errors.New("ambi-web: empty -agent-socket path")
	}
	absPath, err := filepath.Abs(socketPath)
	if err != nil {
		return nil, nil, fmt.Errorf("ambi-web: resolve -agent-socket: %w", err)
	}
	parentInfo, err := os.Stat(filepath.Dir(absPath))
	if err != nil || !parentInfo.IsDir() {
		return nil, nil, fmt.Errorf("ambi-web: -agent-socket parent directory unavailable: %s", filepath.Dir(absPath))
	}
	if info, lErr := os.Lstat(absPath); lErr == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return nil, nil, fmt.Errorf("ambi-web: refusing to replace non-socket path %s", absPath)
		}
		dialer := net.Dialer{Timeout: 150 * time.Millisecond}
		if probe, dErr := dialer.DialContext(context.Background(), "unix", absPath); dErr == nil {
			_ = probe.Close()
			return nil, nil, fmt.Errorf("ambi-web: -agent-socket already in use: %s", absPath)
		}
		if rErr := os.Remove(absPath); rErr != nil && !errors.Is(rErr, os.ErrNotExist) {
			return nil, nil, fmt.Errorf("ambi-web: remove stale socket %s: %w", absPath, rErr)
		}
	} else if !errors.Is(lErr, os.ErrNotExist) {
		return nil, nil, fmt.Errorf("ambi-web: stat -agent-socket %s: %w", absPath, lErr)
	}

	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "unix", absPath)
	if err != nil {
		return nil, nil, fmt.Errorf("ambi-web: listen unix %s: %w", absPath, err)
	}
	if err := os.Chmod(absPath, 0o600); err != nil {
		_ = ln.Close()
		_ = os.Remove(absPath)
		return nil, nil, fmt.Errorf("ambi-web: chmod socket %s: %w", absPath, err)
	}
	cleanup := func() {
		_ = ln.Close()
		_ = os.Remove(absPath)
	}
	return ln, cleanup, nil
}
