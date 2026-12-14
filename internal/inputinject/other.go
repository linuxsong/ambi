//go:build !windows && !(((darwin && !ios) || (linux && !android)) && (amd64 || arm64))

package inputinject

// ModPrimary is the platform's command modifier: Command on macOS, Control
// elsewhere.
const ModPrimary = ModControl

func open(int, string) (backend, error) { return nil, ErrUnsupported }
