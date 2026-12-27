//go:build linux && !android && (amd64 || arm64)

package atspi

import "github.com/linuxsong/ambi/internal/platform/linuxdesktop"

// PubState represents the D1643 three-state AT-SPI2 publication lifecycle.
type PubState uint8

const (
	PubDisconnected PubState = iota
	PubPending
	PubActive
)

// TargetPubState derives the target publication state from window presence and
// the shared linuxdesktop AT-SPI status snapshot.
func TargetPubState(hasWindows bool, status linuxdesktop.ATSPIStatus) PubState {
	if !hasWindows || !status.IsEnabled || !status.RegistryReady || status.RegistryOwner == "" || status.BusAddress == "" {
		return PubDisconnected
	}
	if status.ListenerCount > 0 {
		return PubActive
	}
	return PubPending
}
