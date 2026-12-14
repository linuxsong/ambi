//go:build freebsd || dragonfly

package singleinstance

import (
	"errors"

	"golang.org/x/sys/unix"
)

func peerUIDFromFD(fd int) (int, error) {
	cred, err := unix.GetsockoptXucred(fd, 0, unix.LOCAL_PEERCRED)
	if err != nil {
		return -1, err
	}
	if cred.Version != 0 {
		return -1, errors.New("singleinstance: unexpected xucred version")
	}
	return int(cred.Uid), nil
}
