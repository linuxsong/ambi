//go:build unix && !linux && !darwin && !freebsd

package agentserver

import "errors"

const peerCredSupported = false

func peerUIDFromFD(int) (int, error) {
	return -1, errors.New("agentserver: peer credential check unsupported on this unix target")
}
