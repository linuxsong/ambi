package netimage

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/core"
)

type fakeTimeoutNetErr struct {
	msg     string
	timeout bool
}

func (e fakeTimeoutNetErr) Error() string   { return e.msg }
func (e fakeTimeoutNetErr) Timeout() bool   { return e.timeout }
func (e fakeTimeoutNetErr) Temporary() bool { return false }

type uncomparableWrapErr struct {
	tags  []string
	inner error
}

func (e uncomparableWrapErr) Error() string { return e.inner.Error() }
func (e uncomparableWrapErr) Unwrap() error { return e.inner }

func TestHTTPErrorNoUntrustedReasonPhrase(t *testing.T) {
	if got := formatHTTPStatus(http.StatusForbidden); got != "403 Forbidden" {
		t.Fatalf("formatHTTPStatus(403) = %q, want 403 Forbidden", got)
	}
	if got := formatHTTPStatus(599); got != "599" {
		t.Fatalf("formatHTTPStatus(599) = %q, want 599", got)
	}

	he := newHTTPError(http.StatusNotFound)
	if he.StatusCode != http.StatusNotFound || he.Status != "404 Not Found" {
		t.Fatalf("newHTTPError(404) = %+v", he)
	}
	if got := he.Error(); got != "netimage: http status 404 Not Found" {
		t.Fatalf("he.Error() = %q", got)
	}

	// Forged malicious Status string must never leak from Error().
	forged := &HTTPError{StatusCode: http.StatusForbidden, Status: "403 LEAKED_TOKEN=secret"}
	if got := forged.Error(); got != "netimage: http status 403 Forbidden" || strings.Contains(got, "LEAKED_TOKEN") {
		t.Fatalf("forged.Error() = %q, want sanitized status", got)
	}

	var nilErr *HTTPError
	if got := nilErr.Error(); got != "netimage: http status 0" {
		t.Fatalf("nil (*HTTPError).Error() = %q", got)
	}
}

func TestSanitizeURLStringAndErrorRecursive(t *testing.T) {
	urlCases := []struct {
		in   string
		want string
	}{
		{"https://cdn.example.com/private/photo.png?token=SECRET#frag", "https://cdn.example.com"},
		{"HTTP://Example.COM:8080/a?sig=xyz", "http://Example.COM:8080"},
		{"ftp://example.com/secret", "<redacted>"},
		{"", "<redacted>"},
		{"://bad", "<redacted>"},
		{"https://user:pass@example.com/a", "https://example.com"},
		{"https://bad%2fhost/a", "<redacted>"},
	}
	for _, tc := range urlCases {
		if got := sanitizeURLString(tc.in); got != tc.want {
			t.Errorf("sanitizeURLString(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	if got := sanitizeError(nil); got != nil {
		t.Fatalf("sanitizeError(nil) = %v", got)
	}

	secretURL := "https://cdn.example.com/img.png?sig=TOPSECRET"
	nested := &url.Error{
		Op:  "Get",
		URL: secretURL,
		Err: errors.Join(
			&url.Error{Op: "Redirect", URL: "https://other.example.com/x?token=NESTED", Err: ErrHostBlocked},
			errors.New("plain"),
		),
	}
	wrapped := fmt.Errorf("outer: %w", nested)
	clean := sanitizeError(wrapped)
	if strings.Contains(clean.Error(), "TOPSECRET") || strings.Contains(clean.Error(), "NESTED") {
		t.Fatalf("sanitized error leaked secret: %q", clean.Error())
	}
	if !errors.Is(clean, ErrHostBlocked) {
		t.Fatalf("sanitized error lost ErrHostBlocked: %v", clean)
	}

	// Clean error returns unmodified.
	alreadyClean := &url.Error{Op: "Get", URL: "https://cdn.example.com", Err: errors.New("eof")}
	if got := sanitizeError(alreadyClean); any(got) != any(alreadyClean) {
		t.Fatalf("already clean error was unnecessarily cloned")
	}

	// Typed nil *url.Error (direct and wrapped) must not panic and returns errNilURLError.
	var typedNil *url.Error
	if got := sanitizeError(typedNil); !errors.Is(got, errNilURLError) {
		t.Fatalf("sanitizeError(typedNil) = %v, want errNilURLError", got)
	}
	if got := sanitizeError(fmt.Errorf("wrap: %w", typedNil)); !errors.Is(got, errNilURLError) {
		t.Fatalf("sanitizeError(wrapped typedNil) = %v, want errNilURLError", got)
	}

	// Uncomparable error wrapper around *url.Error must not panic and must redact secret URL.
	uncomp := uncomparableWrapErr{
		tags: []string{"x"},
		inner: &url.Error{
			Op:  "Get",
			URL: "https://cdn.example.com/a?tok=SECRET",
			Err: errors.New("boom"),
		},
	}
	gotUncomp := sanitizeError(uncomp)
	if strings.Contains(gotUncomp.Error(), "SECRET") || !strings.Contains(gotUncomp.Error(), "boom") {
		t.Fatalf("sanitizeError(uncomparableWrapErr) = %q, want redacted URL preserving boom", gotUncomp.Error())
	}
}

func TestClassifyHTTPErrorTimeouts(t *testing.T) {
	bg := t.Context()
	if got := classifyHTTPError(bg, bg, nil); got != nil {
		t.Fatalf("classifyHTTPError(nil) = %v", got)
	}

	// Terminal sentinel errors pass through directly without wrapping as timeout.
	for _, sentinel := range []error{ErrClosed, ErrHostBlocked, ErrImageTooLarge, core.ErrUnsupported} {
		if got := classifyHTTPError(bg, bg, sentinel); !errors.Is(got, sentinel) {
			t.Fatalf("terminal error %v not preserved: %v", sentinel, got)
		}
	}

	// Parent context cancellation wins over reqCtx cancellation.
	parentCtx, parentCancel := context.WithCancel(bg)
	reqCtx, reqCancel := context.WithCancel(parentCtx)
	parentCancel()
	defer reqCancel()
	if got := classifyHTTPError(parentCtx, reqCtx, errors.New("broken pipe")); !errors.Is(got, context.Canceled) {
		t.Fatalf("parent cancel err = %v, want context.Canceled", got)
	}

	// Request deadline exceeded wraps underlying error with context.DeadlineExceeded.
	dlCtx, dlCancel := context.WithDeadline(bg, time.Unix(0, 0))
	defer dlCancel()
	baseErr := &url.Error{Op: "Get", URL: "https://cdn.example.com/a?tok=SECRET", Err: errors.New("read failed")}
	gotDL := classifyHTTPError(bg, dlCtx, baseErr)
	if !errors.Is(gotDL, context.DeadlineExceeded) {
		t.Fatalf("deadline err = %v, want context.DeadlineExceeded", gotDL)
	}
	if strings.Contains(gotDL.Error(), "SECRET") {
		t.Fatalf("deadline err leaked secret: %v", gotDL)
	}

	// Timeout net.Error wraps context.DeadlineExceeded and preserves net.Error.
	netTimeout := &url.Error{
		Op:  "Get",
		URL: "https://cdn.example.com/a?tok=SECRET2",
		Err: fakeTimeoutNetErr{msg: "i/o timeout", timeout: true},
	}
	gotNet := classifyHTTPError(bg, bg, netTimeout)
	if !errors.Is(gotNet, context.DeadlineExceeded) {
		t.Fatalf("net timeout err = %v, want context.DeadlineExceeded", gotNet)
	}
	var ne net.Error
	if !errors.As(gotNet, &ne) || !ne.Timeout() {
		t.Fatalf("net timeout err lost net.Error: %v", gotNet)
	}
	if strings.Contains(gotNet.Error(), "SECRET2") {
		t.Fatalf("net timeout err leaked secret: %v", gotNet)
	}

	// Non-timeout net.Error passes through sanitized without DeadlineExceeded.
	nonTimeout := fakeTimeoutNetErr{msg: "connection reset", timeout: false}
	gotOther := classifyHTTPError(bg, bg, nonTimeout)
	if errors.Is(gotOther, context.DeadlineExceeded) {
		t.Fatalf("non-timeout err unexpectedly wrapped DeadlineExceeded: %v", gotOther)
	}
}
