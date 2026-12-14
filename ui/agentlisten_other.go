//go:build !unix && !windows

package ui

import (
	"fmt"
	"net"
	"runtime"
)

const ownerOnlySockets = false

func agentPeerAllowed(net.Conn) bool { return false }

func listenAgentSocket(string) (net.Listener, error) {
	return nil, fmt.Errorf("ui: AMBI_AGENT unix sockets are not supported on %s: the socket cannot be restricted to its owner", runtime.GOOS)
}
