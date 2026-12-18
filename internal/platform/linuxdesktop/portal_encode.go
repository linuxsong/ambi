package linuxdesktop

import (
	"fmt"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/platform"
)

// PortalFilterRule matches one pattern inside a Portal FileChooser filter:
// Kind 0 is a glob pattern (for example "*.md"), kind 1 is a MIME type.
type PortalFilterRule struct {
	Kind    uint32
	Pattern string
}

// PortalFileFilter mirrors XDG Desktop Portal's (sa(us)) FileChooser filter entry.
type PortalFileFilter struct {
	Label string
	Rules []PortalFilterRule
}

// FormatX11ParentWindow encodes an X11 window XID into the XDG Desktop Portal
// parent_window identifier ("x11:<hex-xid>"). It returns "" when xid is 0.
func FormatX11ParentWindow(xid uint64) string {
	if xid == 0 {
		return ""
	}
	return fmt.Sprintf("x11:%x", xid)
}

// FormatWaylandParentWindow encodes an exported xdg-foreign handle into the
// XDG Desktop Portal parent_window identifier ("wayland:<handle>"). Empty,
// bare-prefix, non-UTF-8, or NUL-containing handles return "".
func FormatWaylandParentWindow(handle string) string {
	if handle == "" || !utf8.ValidString(handle) || strings.ContainsRune(handle, 0) {
		return ""
	}
	if suffix, ok := strings.CutPrefix(handle, "wayland:"); ok {
		if suffix == "" {
			return ""
		}
		return handle
	}
	return "wayland:" + handle
}

func sanitizePortalParentWindow(parent string) string {
	if parent == "" || !utf8.ValidString(parent) || strings.ContainsRune(parent, 0) {
		return ""
	}
	if parent == "wayland:" || parent == "x11:" {
		return ""
	}
	return parent
}

// sanitizeSender converts a D-Bus unique connection name (e.g. ":1.42") into
// the sender component expected by /org/freedesktop/portal/desktop/request/<sender>/<token>.
func sanitizeSender(uniqueName string) string {
	s := strings.TrimPrefix(uniqueName, ":")
	s = strings.ReplaceAll(s, ".", "_")
	return s
}

// portalRequestPath builds the predictable org.freedesktop.portal.Request path
// before invoking a portal method so the Response signal subscription cannot race.
func portalRequestPath(uniqueName, token string) string {
	return fmt.Sprintf("/org/freedesktop/portal/desktop/request/%s/%s", sanitizeSender(uniqueName), token)
}

// portalRequestMatcher returns the D-Bus match rule for a portal Request object.
func portalRequestMatcher(reqPath string) string {
	return fmt.Sprintf("type='signal',interface='org.freedesktop.portal.Request',member='Response',path='%s'", reqPath)
}

// sanitizeToken ensures handle_token contains only ASCII letters, digits, or underscores.
func sanitizeToken(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range raw {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "ambi_req"
	}
	return b.String()
}

// encodeFileChooserFilters converts suffixes like ".md" or "txt" into XDG
// FileChooser glob filters. Invalid or empty entries are skipped.
func encodeFileChooserFilters(suffixes []string) []PortalFileFilter {
	var rules []PortalFilterRule
	var labels []string
	for _, raw := range suffixes {
		ext := strings.TrimSpace(raw)
		ext = strings.TrimPrefix(ext, "*.")
		ext = strings.TrimPrefix(ext, ".")
		if ext == "" || strings.ContainsRune(ext, 0) || strings.ContainsRune(ext, '/') {
			continue
		}
		rules = append(rules, PortalFilterRule{Kind: 0, Pattern: "*." + ext})
		labels = append(labels, "*."+ext)
	}
	if len(rules) == 0 {
		return nil
	}
	return []PortalFileFilter{{
		Label: strings.Join(labels, ", "),
		Rules: rules,
	}}
}

// encodePortalPath encodes a filesystem path as the NUL-terminated byte array
// required by XDG FileChooser "current_folder".
func encodePortalPath(dir string) []byte {
	if dir == "" || strings.ContainsRune(dir, 0) {
		return nil
	}
	clean := path.Clean(dir)
	out := make([]byte, len(clean)+1)
	copy(out, clean)
	return out
}

func decodeFileURIs(uris []string) []string {
	var out []string
	for _, raw := range uris {
		if p, ok := platform.DecodeFileURI(raw); ok {
			out = append(out, p)
		}
	}
	return out
}
