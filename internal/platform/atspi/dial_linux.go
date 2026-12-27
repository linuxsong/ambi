//go:build linux && !android && (amd64 || arm64)

package atspi

import (
	"context"

	"github.com/linuxsong/ambi/internal/platform/dbusconn"
)

// UnixEndpoint describes a parsed unix: D-Bus address candidate.
type UnixEndpoint = dbusconn.UnixEndpoint

// DialOptions configures a ManagedConn without allowing dbus.WithContext.
type DialOptions = dbusconn.DialOptions

// ManagedConn owns both the godbus connection and the underlying Unix socket.
type ManagedConn = dbusconn.ManagedConn

// ParseUnixBusAddress parses semicolon-separated D-Bus addresses and returns
// all valid unix: endpoints.
func ParseUnixBusAddress(raw string) ([]UnixEndpoint, error) {
	return dbusconn.ParseUnixBusAddress(raw)
}

// DialManagedUnix connects to the first reachable unix: endpoint in rawAddr
// using the shared managed Unix D-Bus transport.
func DialManagedUnix(handshakeCtx context.Context, rawAddr string, opts DialOptions) (*ManagedConn, error) {
	return dbusconn.DialManagedUnix(handshakeCtx, rawAddr, opts)
}
