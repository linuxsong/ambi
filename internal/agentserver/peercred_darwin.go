//go:build darwin

package agentserver

import (
	"errors"

	"golang.org/x/sys/unix"
)

const peerCredSupported = true

func peerUIDFromFD(fd int) (int, error) {
	cred, err := unix.GetsockoptXucred(fd, unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
	if err != nil {
		return -1, err
	}
	if cred.Version != 0 {
		return -1, errors.New("agentserver: unexpected xucred version")
	}
	return int(cred.Uid), nil
}
