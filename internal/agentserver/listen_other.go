//go:build !unix && !windows

package agentserver

import (
	"fmt"
	"net"
	"runtime"
)

func agentPeerAllowed(net.Conn) bool { return false }

func listenAgentSocket(string) (net.Listener, error) {
	return nil, fmt.Errorf("agentserver: AMBI_AGENT unix sockets are not supported on %s: the socket cannot be restricted to its owner", runtime.GOOS)
}
