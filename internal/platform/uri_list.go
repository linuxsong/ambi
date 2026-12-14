package platform

import (
	"bytes"
	"errors"
	"fmt"
	"net/url"
	"runtime"
	"strings"
)

// MaxDataPackageBytes bounds single-read non-image clipboard/DnD payloads (16 MiB).
const MaxDataPackageBytes = 16 << 20

// ErrDataTooLarge reports a clipboard or drag-and-drop payload that exceeds
// a size or item count limit.
var ErrDataTooLarge = errors.New("platform: payload exceeds size or item count limit")

// ValidateExternalURL verifies that raw is a syntactically valid RFC 3986 URI
// with a scheme of length at least 2 and is not a file: URI. Callers must apply
// an explicit scheme allowlist before opening untrusted URLs.
func ValidateExternalURL(raw string) error {
	if raw == "" {
		return errors.New("platform: OpenURL requires a non-empty URL")
	}
	if strings.TrimSpace(raw) != raw {
		return errors.New("platform: OpenURL rejects leading or trailing whitespace")
	}
	if hasASCIIControl(raw) {
		return errors.New("platform: OpenURL rejects ASCII control characters")
	}
	u, err := url.Parse(raw)
	if err != nil || !isValidScheme(u.Scheme) {
		return fmt.Errorf("platform: OpenURL invalid URL %q", raw)
	}
	if strings.EqualFold(u.Scheme, "file") {
		return errors.New("platform: OpenURL rejects file: URLs; use OpenFile instead")
	}
	return nil
}

// DecodeFileURI extracts the local filesystem path from a file:// URI with an
// empty or localhost host, rejecting remote hosts and malformed entries.
func DecodeFileURI(raw string) (string, bool) {
	return decodeFileURIForOS(raw, runtime.GOOS)
}

func decodeFileURIForOS(raw, goos string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || hasASCIIControl(trimmed) {
		return "", false
	}
	u, err := url.Parse(trimmed)
	if err != nil || !strings.EqualFold(u.Scheme, "file") {
		return "", false
	}
	if u.User != nil || (u.Host != "" && !strings.EqualFold(u.Host, "localhost")) {
		return "", false
	}
	// Check the decoded path before drive conversion so escaped separators
	// cannot introduce a UNC path or a Windows device prefix.
	if u.Path == "" || strings.HasPrefix(u.Path, "//") || hasASCIIControl(u.Path) {
		return "", false
	}
	if goos == "windows" && strings.Contains(u.Path, "\\") {
		return "", false
	}
	return localFileURIPath(u.Path, goos), true
}

func localFileURIPath(path, goos string) string {
	// Only the slash before an absolute drive letter belongs to the URI.
	// Remote authorities have already been rejected, including UNC hosts.
	if goos == "windows" && len(path) >= 4 && path[0] == '/' && isASCIIAlpha(path[1]) && path[2:4] == ":/" {
		return strings.ReplaceAll(path[1:], "/", "\\")
	}
	return path
}

// ParseURIList parses an RFC 2483 text/uri-list payload into local file paths
// (from file:// URIs on the local host) and remaining valid URIs. Remote
// file:// URIs, comments, and empty lines are discarded.
func ParseURIList(data []byte) (files []string, urls []string, err error) {
	if len(data) > MaxDataPackageBytes {
		return nil, nil, ErrDataTooLarge
	}
	if i := bytes.IndexByte(data, 0); i >= 0 {
		data = data[:i]
	}
	for _, rawLine := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") || hasASCIIControl(line) {
			continue
		}
		if path, ok := DecodeFileURI(line); ok {
			files = append(files, path)
			continue
		}
		u, parseErr := url.Parse(line)
		if parseErr != nil || !isValidScheme(u.Scheme) || strings.EqualFold(u.Scheme, "file") {
			continue
		}
		urls = append(urls, line)
	}
	return files, urls, nil
}

// ParseGnomeCopiedFiles parses an x-special/gnome-copied-files payload
// ("copy\nfile://..." or "cut\nfile://...") into local file paths.
func ParseGnomeCopiedFiles(data []byte) (files []string, isMove bool, err error) {
	if len(data) > MaxDataPackageBytes {
		return nil, false, ErrDataTooLarge
	}
	if i := bytes.IndexByte(data, 0); i >= 0 {
		data = data[:i]
	}
	lines := strings.Split(string(data), "\n")
	if len(lines) == 0 {
		return nil, false, nil
	}
	first := strings.TrimSpace(lines[0])
	switch first {
	case "cut":
		isMove = true
		lines = lines[1:]
	case "copy":
		lines = lines[1:]
	}
	for _, rawLine := range lines {
		if path, ok := DecodeFileURI(rawLine); ok {
			files = append(files, path)
		}
	}
	return files, isMove, nil
}

func hasASCIIControl(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

// isValidScheme checks RFC 3986 scheme syntax and requires at least 2 characters
// to avoid treating Windows drive letters (e.g. "C:\...") as schemes.
func isValidScheme(scheme string) bool {
	if len(scheme) < 2 {
		return false
	}
	for i := 0; i < len(scheme); i++ {
		c := scheme[i]
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		isDigit := c >= '0' && c <= '9'
		isExtra := c == '+' || c == '-' || c == '.'
		if i == 0 {
			if !isAlpha {
				return false
			}
		} else if !isAlpha && !isDigit && !isExtra {
			return false
		}
	}
	return true
}
