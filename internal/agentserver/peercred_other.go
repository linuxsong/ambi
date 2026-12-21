//go:build unix && !linux && !darwin && !freebsd && !dragonfly

package agentserver

import "errors"

func peerUIDFromFD(int) (int, error) {
	return -1, errors.New("agentserver: peer credential check unsupported on this unix target")
}
