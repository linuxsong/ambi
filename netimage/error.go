package netimage

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/linuxsong/ambi/core"
)

var (
	// ErrImageTooLarge indicates that the encoded payload, image dimensions,
	// pixel count, or decoded working set exceeds the loader's safety limits.
	ErrImageTooLarge = errors.New("netimage: image exceeds resource limits")
	// ErrHostBlocked indicates that the target host, redirect destination,
	// resolved IP address, or configured environment proxy was blocked by
	// HostPolicy.
	ErrHostBlocked = errors.New("netimage: host blocked by host policy")
	// ErrClosed indicates that the Loader has been closed.
	ErrClosed = errors.New("netimage: loader is closed")

	errTooManyRedirects = errors.New("netimage: stopped after 10 redirects")
	errNilResponse      = errors.New("netimage: transport returned nil response")
	errNilResponseBody  = errors.New("netimage: transport returned nil response body")
	errCGIHTTPProxy     = errors.New("netimage: refusing to use HTTP_PROXY in CGI environment")
	errNilURLError      = errors.New("netimage: nil url error")
)

// HTTPError represents a non-200 HTTP response status. Status and Error() are
// constructed strictly from StatusCode and standard http.StatusText so
// untrusted server reason phrases and URLs are never exposed.
type HTTPError struct {
	StatusCode int
	Status     string
}

func formatHTTPStatus(code int) string {
	if text := http.StatusText(code); text != "" {
		return strconv.Itoa(code) + " " + text
	}
	return strconv.Itoa(code)
}

func newHTTPError(code int) *HTTPError {
	return &HTTPError{
		StatusCode: code,
		Status:     formatHTTPStatus(code),
	}
}

// Error returns a sanitized HTTP status description derived strictly from
// e.StatusCode.
func (e *HTTPError) Error() string {
	if e == nil {
		return "netimage: http status 0"
	}
	return "netimage: http status " + formatHTTPStatus(e.StatusCode)
}

func sanitizeURLString(raw string) string {
	if raw == "" {
		return "<redacted>"
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "<redacted>"
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || u.Host == "" {
		return "<redacted>"
	}
	host := u.Host
	if hasDisallowedHostBytes(host) || strings.ContainsRune(host, '@') {
		return "<redacted>"
	}
	return scheme + "://" + host
}

func sanitizeError(err error) error {
	clean, _ := sanitizeErrorChanged(err)
	return clean
}

func sanitizeErrorChanged(err error) (error, bool) {
	if err == nil {
		return nil, false
	}
	var ue *url.Error
	if errors.As(err, &ue) && any(err) == any(ue) {
		if ue == nil {
			return errNilURLError, true
		}
		sanitizedURL := sanitizeURLString(ue.URL)
		inner, innerChanged := sanitizeErrorChanged(ue.Err)
		if sanitizedURL == ue.URL && !innerChanged {
			return ue, false
		}
		return &url.Error{
			Op:  ue.Op,
			URL: sanitizedURL,
			Err: inner,
		}, true
	}
	if multi, ok := err.(interface{ Unwrap() []error }); ok {
		return sanitizeMultiError(err, multi.Unwrap())
	}
	if single, ok := err.(interface{ Unwrap() error }); ok {
		inner, changed := sanitizeErrorChanged(single.Unwrap())
		if !changed {
			return err, false
		}
		return inner, true
	}
	return err, false
}

func sanitizeMultiError(orig error, errs []error) (error, bool) {
	changed := false
	out := make([]error, len(errs))
	for i, sub := range errs {
		clean, subChanged := sanitizeErrorChanged(sub)
		out[i] = clean
		if subChanged {
			changed = true
		}
	}
	if !changed {
		return orig, false
	}
	return errors.Join(out...), true
}

func classifyHTTPError(parentCtx, reqCtx context.Context, err error) error {
	if err == nil {
		return nil
	}
	clean := sanitizeError(err)
	if isTerminalNetimageError(clean) {
		return clean
	}
	if parentCtx != nil && parentCtx.Err() != nil {
		if errors.Is(clean, parentCtx.Err()) {
			return clean
		}
		if reqCtx != nil && reqCtx.Err() != nil {
			return parentCtx.Err()
		}
	}
	if reqCtx != nil && errors.Is(reqCtx.Err(), context.DeadlineExceeded) {
		return wrapDeadlineExceeded(clean)
	}
	var netErr net.Error
	if errors.As(clean, &netErr) && netErr.Timeout() {
		return wrapDeadlineExceeded(clean)
	}
	return clean
}

func isTerminalNetimageError(err error) bool {
	return errors.Is(err, ErrClosed) ||
		errors.Is(err, ErrHostBlocked) ||
		errors.Is(err, ErrImageTooLarge) ||
		errors.Is(err, core.ErrUnsupported)
}

func wrapDeadlineExceeded(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return fmt.Errorf("netimage: request timed out: %w", errors.Join(context.DeadlineExceeded, err))
}
