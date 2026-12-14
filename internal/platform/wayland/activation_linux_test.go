//go:build linux && !android && (amd64 || arm64)

package wayland

import "testing"

func TestSingleInstanceStartupActivationToken(t *testing.T) {
	token := "startup-token"
	prev := startupActivationToken.Swap(&token)
	t.Cleanup(func() { startupActivationToken.Store(prev) })

	if got := PeekStartupActivationToken(); got != token {
		t.Fatalf("forward payload token = %q, want %q", got, token)
	}
	if got := TakeStartupActivationToken(); got != token {
		t.Fatalf("first present token = %q, want %q", got, token)
	}
	if PeekStartupActivationToken() != "" || TakeStartupActivationToken() != "" {
		t.Fatal("consumed startup token remained available")
	}
}
