//go:build !unix && !windows

package singleinstance

import (
	"net"

	"github.com/linuxsong/ambi/internal/platform"
)

func verifyPeerUID(net.Conn) error { return nil }

// Acquire is unsupported on targets without local IPC/locking (such as js/wasm).
func Acquire(string, ForwardPayload, func(ForwardPayload)) (Lock, bool, error) {
	return nil, false, platform.ErrUnsupported
}
