package web

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestWebOpenURLValidationAllowlistAndRejections(t *testing.T) {
	validCases := []struct {
		name string
		url  string
	}{
		{name: "https_basic", url: "https://example.com/path?a=1#frag"},
		{name: "http_ip_port", url: "http://127.0.0.1:8080/target"},
		{name: "https_uppercase_scheme", url: "HTTPS://Example.COM:443/doc"},
		{name: "https_ipv6", url: "https://[::1]:8443/v6"},
		{name: "http_ipv6_no_port", url: "http://[2001:db8::1]/index"},
		{name: "https_max_length_exact", url: "https://example.com/" + strings.Repeat("a", maxOpenURLBytes-len("https://example.com/"))},
		{name: "mailto_basic", url: "mailto:user@example.com?subject=Hello"},
		{name: "tel_basic", url: "tel:+1-555-0100"},
	}
	for _, tc := range validCases {
		t.Run("allow/"+tc.name, func(t *testing.T) {
			if err := validateWebOpenURL(tc.url); err != nil {
				t.Fatalf("validateWebOpenURL(%q) = %v, want nil", tc.url, err)
			}
		})
	}

	rejectedCases := []struct {
		name string
		url  string
	}{
		{name: "empty", url: ""},
		{name: "leading_space", url: " https://example.com"},
		{name: "ascii_control", url: "https://example.com/\x00bad"},
		{name: "unicode_c1_control", url: "https://example.com/\u0085bad"},
		{name: "invalid_utf8", url: "https://example.com/\xff"},
		{name: "over_max_length", url: "https://example.com/" + strings.Repeat("a", maxOpenURLBytes)},
		{name: "missing_scheme", url: "example.com/path"},
		{name: "file_scheme", url: "file:///etc/passwd"},
		{name: "javascript_scheme", url: "javascript:alert(1)"},
		{name: "javascript_mixed_case", url: "JaVaScRiPt:alert(1)"},
		{name: "data_scheme", url: "data:text/html,<script>alert(1)</script>"},
		{name: "blob_scheme", url: "blob:https://example.com/uuid"},
		{name: "about_scheme", url: "about:blank"},
		{name: "vbscript_scheme", url: "vbscript:msgbox(1)"},
		{name: "filesystem_scheme", url: "filesystem:https://example.com/temporary/a.txt"},
		{name: "http_opaque_no_slashes", url: "https:example.com"},
		{name: "http_empty_host", url: "https:///only-path"},
		{name: "http_backslash_authority", url: `https://evil.com\@good.com/`},
		{name: "http_backslash_bare_host", url: `https://evil.com\foo`},
		{name: "http_port_zero", url: "https://example.com:0/path"},
		{name: "http_port_leading_zero", url: "https://example.com:080/path"},
		{name: "http_port_overflow", url: "https://example.com:65536/path"},
		{name: "http_port_too_long", url: "https://example.com:123456/path"},
		{name: "http_port_empty_colon", url: "https://example.com:/path"},
		{name: "http_port_non_digit", url: "https://example.com:8a/path"},
		{name: "http_double_colon_host", url: "https://example.com:80:90/path"},
		{name: "http_empty_name_with_port", url: "https://:8080/path"},
		{name: "http_dot_host", url: "https://./path"},
		{name: "http_dotdot_host", url: "https://../path"},
		{name: "http_percent_encoded_percent_in_host", url: "https://exa%25mple.com/"},
		{name: "http_percent_encoded_c1_in_host", url: "https://exa%C2%85mple.com/"},
		{name: "http_percent_encoded_ctl_in_host", url: "https://exa%01mple.com/"},
		{name: "http_invalid_percent_escape", url: "https://example.com/%zz"},
		{name: "http_ipv6_missing_bracket", url: "https://[::1/path"},
		{name: "http_ipv6_empty_brackets", url: "https://[]/path"},
		{name: "http_ipv6_bad_tail", url: "https://[::1]bad/path"},
		{name: "http_ipv6_bad_port", url: "https://[::1]:0/path"},
		{name: "http_ipv6_empty_colon", url: "https://[::1]:/path"},
		{name: "http_ipv6_zone", url: "https://[fe80::1%25en0]/path"},
		{name: "http_ipv6_invalid_addr", url: "https://[not-ipv6]/path"},
		{name: "mailto_empty", url: "mailto:"},
		{name: "mailto_slashes_authority", url: "mailto://user@example.com"},
		{name: "mailto_path_form", url: "mailto:/user@example.com"},
		{name: "mailto_only_query", url: "mailto:?subject=hi"},
		{name: "tel_empty", url: "tel:"},
		{name: "tel_slashes", url: "tel://+15550100"},
		{name: "tel_single_slash", url: "tel:/123"},
	}
	for _, tc := range rejectedCases {
		t.Run("reject/"+tc.name, func(t *testing.T) {
			err := validateWebOpenURL(tc.url)
			if err == nil {
				t.Fatalf("validateWebOpenURL(%q) = nil, want rejection error", tc.url)
			}
			if errors.Is(err, platform.ErrUnsupported) {
				t.Fatalf("validateWebOpenURL(%q) wrapped ErrUnsupported (%v), want explicit rejection", tc.url, err)
			}
		})
	}

	unsupportedCases := []string{
		"slack://open?team=T1",
		"myapp://action/view",
		"ftp://files.example.com/pub",
		"custom+proto:opaque-target",
	}
	for _, raw := range unsupportedCases {
		t.Run("unsupported/"+raw, func(t *testing.T) {
			err := validateWebOpenURL(raw)
			if !errors.Is(err, platform.ErrUnsupported) {
				t.Fatalf("validateWebOpenURL(%q) = %v, want wrapped ErrUnsupported", raw, err)
			}
		})
	}
}

func TestWebOpenURLHostHelpersDirectBoundaries(t *testing.T) {
	if isValidOpenURLHost("") {
		t.Fatal("empty host must be invalid")
	}
	if isValidOpenURLHost("[") {
		t.Fatal("unclosed ipv6 host must be invalid")
	}
	if isValidOpenURLHost("[::1]extra") {
		t.Fatal("ipv6 host with invalid tail must be invalid")
	}
	if isValidOpenURLHost("[fe80::1%en0]") {
		t.Fatal("ipv6 host with zone id must be invalid")
	}
	if isValidOpenURLHost("example.com:80:443") {
		t.Fatal("host with extra colon must be invalid")
	}
	if isValidOpenURLPort("12a") {
		t.Fatal("non-digit port must be invalid")
	}
	if !isValidOpenURLHost("[::1]:8443") {
		t.Fatal("canonical ipv6 host with port must be valid")
	}
	if isValidOpenURLHostName("bad\x01host") {
		t.Fatal("host containing ASCII control character must be invalid")
	}
	if isValidOpenURLHostName("bad%host") {
		t.Fatal("host containing percent character must be invalid")
	}
}

func TestWebOpenURLErrorCodeMapping(t *testing.T) {
	cases := []struct {
		code    uint8
		wantErr error
	}{
		{code: OpenURLErrNone, wantErr: nil},
		{code: OpenURLErrAborted, wantErr: platform.ErrCanceled},
		{code: OpenURLErrUnavailable, wantErr: platform.ErrUnavailable},
		{code: OpenURLErrInvalid, wantErr: errOpenURLRejected},
		{code: OpenURLErrUnsupported, wantErr: platform.ErrUnsupported},
		{code: 99, wantErr: platform.ErrUnavailable},
	}
	for _, tc := range cases {
		got := openURLErrorFromCode(tc.code)
		if tc.wantErr == nil {
			if got != nil {
				t.Fatalf("openURLErrorFromCode(%d) = %v, want nil", tc.code, got)
			}
			continue
		}
		if !errors.Is(got, tc.wantErr) {
			t.Fatalf("openURLErrorFromCode(%d) = %v, want %v", tc.code, got, tc.wantErr)
		}
	}
}

func TestWebOpenURLStateCapacityExhaustionAndLifecycle(t *testing.T) {
	t.Run("capacity_64_and_release", func(t *testing.T) {
		var s webOpenURLState
		ids := make([]uint64, 0, maxPendingOpenURL)
		for i := range maxPendingOpenURL {
			id, epoch, err := s.allocate(nil)
			if err != nil {
				t.Fatalf("allocate #%d failed: %v", i, err)
			}
			if id != uint64(i+1) || epoch != 0 {
				t.Fatalf("allocate = (%d, epoch=%d), want (%d, 0)", id, epoch, i+1)
			}
			ids = append(ids, id)
		}
		if !s.has(ids[0]) || s.has(999999) {
			t.Fatalf("unexpected has() result: first=%v missing=%v", s.has(ids[0]), s.has(999999))
		}
		if s.pendingCount() != maxPendingOpenURL {
			t.Fatalf("pendingCount = %d, want %d", s.pendingCount(), maxPendingOpenURL)
		}
		if _, _, err := s.allocate(nil); !errors.Is(err, platform.ErrUnavailable) {
			t.Fatalf("65th allocate err = %v, want ErrUnavailable", err)
		}
		// Taking one frees a slot for the next monotonic reqID.
		e, ok := s.take(ids[0])
		if !ok || e.reqID != ids[0] {
			t.Fatalf("take(%d) = (%v, %v)", ids[0], e, ok)
		}
		if s.has(ids[0]) {
			t.Fatal("has() must return false after take()")
		}
		if _, ok := s.take(ids[0]); ok {
			t.Fatal("second take of same reqID must fail")
		}
		nextID, _, err := s.allocate(nil)
		if err != nil || nextID != maxPendingOpenURL+1 {
			t.Fatalf("post-free allocate = (%d, %v), want (%d, nil)", nextID, err, maxPendingOpenURL+1)
		}
	})

	t.Run("reqid_safe_js_int_exhaustion", func(t *testing.T) {
		s := webOpenURLState{nextReqID: maxSafeJSInt}
		if _, _, err := s.allocate(nil); !errors.Is(err, platform.ErrUnavailable) {
			t.Fatalf("allocate at maxSafeJSInt err = %v, want ErrUnavailable", err)
		}
	})

	t.Run("bind_cancel_and_teardown_preserves_outbound_ownership", func(t *testing.T) {
		var barrier platform.OutboundBarrier
		var s webOpenURLState
		var delivered []error
		post := func(fn func()) { fn() }

		h1, ok := barrier.Begin(context.Background(), post, func(err error) { delivered = append(delivered, err) })
		if !ok || h1 == nil {
			t.Fatal("barrier.Begin failed")
		}
		id1, _, err := s.allocate(h1)
		if err != nil {
			t.Fatal(err)
		}
		var stopped1 atomic.Int32
		if !s.bindCancel(id1, func() bool { stopped1.Add(1); return true }) {
			t.Fatal("bindCancel on active entry returned false")
		}

		// bindCancel on a missing reqID must immediately invoke stop.
		var stoppedMissing atomic.Int32
		if s.bindCancel(999, func() bool { stoppedMissing.Add(1); return true }) {
			t.Fatal("bindCancel on missing entry returned true")
		}
		if stoppedMissing.Load() != 1 {
			t.Fatalf("missing bindCancel stopped = %d, want 1", stoppedMissing.Load())
		}

		// clearForTeardown stops cancel hooks and clears pending without settling h1.
		s.clearForTeardown()
		if stopped1.Load() != 1 || s.pendingCount() != 0 {
			t.Fatalf("clearForTeardown: stopped1=%d pending=%d", stopped1.Load(), s.pendingCount())
		}
		if len(delivered) != 0 || barrier.PendingCount() != 1 {
			t.Fatalf("clearForTeardown settled OutboundHandle prematurely: delivered=%v pending=%d", delivered, barrier.PendingCount())
		}
		// Calling clearForTeardown when empty is a safe no-op.
		s.clearForTeardown()
		barrier.DrainOnShutdown(nil)
		if len(delivered) != 1 || !errors.Is(delivered[0], platform.ErrCanceled) {
			t.Fatalf("DrainOnShutdown delivered = %v, want [ErrCanceled]", delivered)
		}
	})

	t.Run("bfcache_suspend_resume_fifo_epoch_and_rejection", func(t *testing.T) {
		var s webOpenURLState
		id1, ep1, err := s.allocate(nil)
		if err != nil || ep1 != 0 {
			t.Fatalf("allocate #1 = (%d, ep=%d, err=%v)", id1, ep1, err)
		}
		id2, ep2, err := s.allocate(nil)
		if err != nil || ep2 != 0 {
			t.Fatalf("allocate #2 = (%d, ep=%d, err=%v)", id2, ep2, err)
		}
		var stops atomic.Int32
		s.bindCancel(id1, func() bool { stops.Add(1); return true })
		s.bindCancel(id2, func() bool { stops.Add(1); return true })

		detached := s.setSuspended(true, 0)
		if len(detached) != 2 || detached[0].reqID != id1 || detached[1].reqID != id2 {
			t.Fatalf("detached order = %+v, want [%d %d]", detached, id1, id2)
		}
		for _, e := range detached {
			e.stop()
		}
		if stops.Load() != 2 || s.pendingCount() != 0 {
			t.Fatalf("stops=%d pending=%d", stops.Load(), s.pendingCount())
		}
		if _, _, err := s.allocate(nil); !errors.Is(err, platform.ErrCanceled) {
			t.Fatalf("allocate while suspended = %v, want ErrCanceled", err)
		}
		if extra := s.setSuspended(false, 2); len(extra) != 0 {
			t.Fatalf("resume returned unexpected entries: %d", len(extra))
		}
		id3, ep3, err := s.allocate(nil)
		if err != nil || id3 != id2+1 || ep3 != 2 {
			t.Fatalf("allocate after resume = (%d, ep=%d, err=%v), want (%d, ep=2, nil)", id3, ep3, err, id2+1)
		}
	})

	t.Run("concurrent_allocate_cancel_and_take_race_free", func(t *testing.T) {
		var s webOpenURLState
		var wg sync.WaitGroup
		var settled atomic.Int64

		for range 32 {
			wg.Go(func() {
				ctx, cancel := context.WithCancel(context.Background())
				id, _, err := s.allocate(nil)
				if err != nil {
					cancel()
					return
				}
				stop := context.AfterFunc(ctx, func() {
					if e, ok := s.take(id); ok {
						e.stop()
						settled.Add(1)
					}
				})
				s.bindCancel(id, stop)
				// Race between cancel and direct take.
				go cancel()
				if e, ok := s.take(id); ok {
					e.stop()
					settled.Add(1)
				}
			})
		}
		wg.Wait()
		s.clearForTeardown()
		if s.pendingCount() != 0 {
			t.Fatalf("pendingCount after concurrent test = %d, want 0", s.pendingCount())
		}
		if settled.Load() == 0 {
			t.Fatal("expected concurrent completions > 0")
		}
	})
}
