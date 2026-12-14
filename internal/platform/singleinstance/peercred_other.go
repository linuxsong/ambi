//go:build unix && !linux && !darwin && !freebsd && !dragonfly

package singleinstance

import "errors"

func peerUIDFromFD(int) (int, error) {
	return -1, errors.New("singleinstance: peer credential check unsupported on this unix target")
}
