//go:build linux && !android && (amd64 || arm64)

package atspi

import (
	"testing"

	"github.com/linuxsong/ambi/internal/platform/linuxdesktop"
)

func TestTargetPubState(t *testing.T) {
	cases := []struct {
		name       string
		hasWindows bool
		status     linuxdesktop.ATSPIStatus
		want       PubState
	}{
		{
			name:       "no_windows",
			hasWindows: false,
			status:     linuxdesktop.ATSPIStatus{SessionReady: true, IsEnabled: true, BusAddress: "unix:path=/a", RegistryReady: true, RegistryOwner: ":1.1", ListenerCount: 1},
			want:       PubDisconnected,
		},
		{
			name:       "disabled",
			hasWindows: true,
			status:     linuxdesktop.ATSPIStatus{SessionReady: true, IsEnabled: false, BusAddress: "unix:path=/a", RegistryReady: true, RegistryOwner: ":1.1", ListenerCount: 2},
			want:       PubDisconnected,
		},
		{
			name:       "registry_not_ready",
			hasWindows: true,
			status:     linuxdesktop.ATSPIStatus{SessionReady: true, IsEnabled: true, BusAddress: "unix:path=/a", RegistryReady: false, RegistryOwner: ":1.1", ListenerCount: 1},
			want:       PubDisconnected,
		},
		{
			name:       "registry_ready_without_owner",
			hasWindows: true,
			status:     linuxdesktop.ATSPIStatus{SessionReady: true, IsEnabled: true, BusAddress: "unix:path=/a", RegistryReady: true, RegistryOwner: "", ListenerCount: 1},
			want:       PubDisconnected,
		},
		{
			name:       "empty_bus_address",
			hasWindows: true,
			status:     linuxdesktop.ATSPIStatus{SessionReady: true, IsEnabled: true, BusAddress: "", RegistryReady: true, RegistryOwner: ":1.1", ListenerCount: 1},
			want:       PubDisconnected,
		},
		{
			name:       "pending_zero_listeners",
			hasWindows: true,
			status:     linuxdesktop.ATSPIStatus{SessionReady: true, IsEnabled: true, BusAddress: "unix:path=/a", RegistryReady: true, RegistryOwner: ":1.1", ListenerCount: 0},
			want:       PubPending,
		},
		{
			name:       "pending_negative_listeners",
			hasWindows: true,
			status:     linuxdesktop.ATSPIStatus{SessionReady: true, IsEnabled: true, BusAddress: "unix:path=/a", RegistryReady: true, RegistryOwner: ":1.1", ListenerCount: -1},
			want:       PubPending,
		},
		{
			name:       "active",
			hasWindows: true,
			status:     linuxdesktop.ATSPIStatus{SessionReady: true, IsEnabled: true, BusAddress: "unix:path=/a", RegistryReady: true, RegistryOwner: ":1.1", ListenerCount: 1},
			want:       PubActive,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := TargetPubState(tc.hasWindows, tc.status); got != tc.want {
				t.Fatalf("TargetPubState(%v, %+v) = %v, want %v", tc.hasWindows, tc.status, got, tc.want)
			}
		})
	}
}
