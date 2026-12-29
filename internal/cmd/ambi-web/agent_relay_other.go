//go:build !unix && !js

package main

import (
	"errors"
	"net"
)

func listenAgentSocket(string) (net.Listener, func(), error) {
	return nil, nil, errors.New("ambi-web: -agent-socket is only supported on Unix platforms")
}
