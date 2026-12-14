package linuxdesktop

import (
	"bytes"
	"errors"
	"path"
	"strings"

	"github.com/linuxsong/ambi/internal/platform"
)

// FileTransferMIME is the MIME type carried by XDG Document Portal file
// transfers on Wayland drag-and-drop and clipboard offers. (X11 drag-and-drop
// resolves files via XDND text/uri-list and x-special/gnome-copied-files.)
const FileTransferMIME = "application/vnd.portal.filetransfer"

const maxFileTransferKeyBytes = 4096

var errInvalidTransferKey = errors.New("linuxdesktop: invalid FileTransfer portal key")

// ParsePortalFileTransferKey trims NUL/whitespace framing from a received
// application/vnd.portal.filetransfer payload and validates that it is a single
// non-empty token.
func ParsePortalFileTransferKey(raw []byte) (string, error) {
	if i := bytes.IndexByte(raw, 0); i >= 0 {
		raw = raw[:i]
	}
	if len(raw) > maxFileTransferKeyBytes {
		return "", errInvalidTransferKey
	}
	key := strings.TrimSpace(string(raw))
	if key == "" || strings.ContainsRune(key, '\x00') {
		return "", errInvalidTransferKey
	}
	for i := 0; i < len(key); i++ {
		c := key[i]
		if c < 0x20 || c == 0x7f {
			return "", errInvalidTransferKey
		}
	}
	return key, nil
}

// NormalizePortalTransferredPaths converts paths returned by
// org.freedesktop.portal.FileTransfer.RetrieveFiles into clean, deduplicated
// local filesystem paths.
func NormalizePortalTransferredPaths(paths []string) []string {
	if len(paths) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(paths))
	out := make([]string, 0, len(paths))
	for _, raw := range paths {
		if hasControlRune(raw) {
			continue
		}
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		if strings.HasPrefix(strings.ToLower(p), "file://") {
			decoded, ok := platform.DecodeFileURI(p)
			if !ok || !strings.HasPrefix(decoded, "/") || hasControlRune(decoded) {
				continue
			}
			p = path.Clean(decoded)
		} else {
			if !strings.HasPrefix(p, "/") {
				continue
			}
			p = path.Clean(p)
		}
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	return out
}

func hasControlRune(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}
