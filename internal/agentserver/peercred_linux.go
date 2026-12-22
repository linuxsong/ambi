//go:build linux

package agentserver

import "golang.org/x/sys/unix"

const peerCredSupported = true

func peerUIDFromFD(fd int) (int, error) {
	cred, err := unix.GetsockoptUcred(fd, unix.SOL_SOCKET, unix.SO_PEERCRED)
	if err != nil {
		return -1, err
	}
	return int(cred.Uid), nil
}
