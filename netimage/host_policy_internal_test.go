package netimage

import (
	"errors"
	"io/fs"
	"net/netip"
	"net/url"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/core"
)

func TestCheckTransportHostPolicyMatrix(t *testing.T) {
	cases := []struct {
		name         string
		policy       HostPolicy
		defaultTr    bool
		supportsPub  bool
		wantErrUnSup bool
	}{
		{"any_default_supported", HostPolicyAny, true, true, false},
		{"any_default_unsupported", HostPolicyAny, true, false, false},
		{"any_custom_unsupported", HostPolicyAny, false, false, false},
		{"public_default_supported", HostPolicyPublicOnly, true, true, false},
		{"public_custom_unsupported", HostPolicyPublicOnly, false, false, false},
		{"public_default_unsupported", HostPolicyPublicOnly, true, false, true},
		{"unknown_default_unsupported", HostPolicy(99), true, false, true},
		{"unknown_custom_unsupported", HostPolicy(99), false, false, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := checkTransportHostPolicy(tc.policy, tc.defaultTr, tc.supportsPub)
			if tc.wantErrUnSup {
				if !errors.Is(err, core.ErrUnsupported) {
					t.Fatalf("err = %v, want core.ErrUnsupported", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected err = %v", err)
			}
		})
	}

	if got := HostPolicyAny.String(); got != "HostPolicyAny" {
		t.Fatalf("HostPolicyAny.String() = %q", got)
	}
	if got := HostPolicyPublicOnly.String(); got != "HostPolicyPublicOnly" {
		t.Fatalf("HostPolicyPublicOnly.String() = %q", got)
	}
	if got := HostPolicy(7).String(); got != "HostPolicy(7)" {
		t.Fatalf("HostPolicy(7).String() = %q", got)
	}
}

func TestIsPublicRoutableAddrTable(t *testing.T) {
	cases := []struct {
		raw  string
		want bool
	}{
		{"", false},
		{"fe80::1%eth0", false},
		{"127.0.0.1", false},
		{"10.0.0.1", false},
		{"172.16.0.1", false},
		{"192.168.1.1", false},
		{"169.254.169.254", false},
		{"224.0.0.1", false},
		{"0.0.0.0", false},
		{"0.1.2.3", false},
		{"100.64.0.1", false},
		{"100.127.255.254", false},
		{"100.128.0.1", true},
		{"192.0.0.1", false},
		{"192.0.2.1", false},
		{"192.88.99.1", false},
		{"198.18.0.1", false},
		{"198.19.255.254", false},
		{"198.20.0.1", true},
		{"198.51.100.1", false},
		{"203.0.113.1", false},
		{"240.0.0.1", false},
		{"255.255.255.255", false},
		{"1.1.1.1", true},
		{"8.8.8.8", true},
		{"93.184.216.34", true},
		{"::ffff:127.0.0.1", false},
		{"::ffff:10.1.2.3", false},
		{"::ffff:1.1.1.1", true},
		{"::", false},
		{"::1", false},
		{"fc00::1", false},
		{"fe80::1", false},
		{"ff02::1", false},
		{"100::1", false},
		{"2001::1", false},
		{"2001:2::1", false},
		{"2001:10::1", false},
		{"2001:20::1", false},
		{"2001:db8::1", false},
		{"2002::1", false},
		{"3fff::1", false},
		{"3fff:fff::1", false},
		{"3fff:1000::1", true},
		{"2606:2800:220:1:248:1893:25c8:1946", true},
	}

	for _, tc := range cases {
		var addr netip.Addr
		if tc.raw != "" {
			var err error
			addr, err = netip.ParseAddr(tc.raw)
			if err != nil {
				t.Fatalf("ParseAddr(%q) err = %v", tc.raw, err)
			}
		}
		if got := isPublicRoutableAddr(addr); got != tc.want {
			t.Errorf("isPublicRoutableAddr(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}

func TestValidateURLHostPolicyAndWHATWG(t *testing.T) {
	uLoop, _, err := canonicalizeURL("http://127.0.0.1:8080/a.png")
	if err != nil {
		t.Fatalf("canonicalizeURL loopback err = %v", err)
	}
	if err := validateURLHostPolicy(uLoop, HostPolicyAny); err != nil {
		t.Fatalf("HostPolicyAny rejected loopback: %v", err)
	}
	if err := validateURLHostPolicy(nil, HostPolicyPublicOnly); !errors.Is(err, ErrHostBlocked) {
		t.Fatalf("nil URL err = %v, want ErrHostBlocked", err)
	}

	cases := []struct {
		rawURL  string
		blocked bool
	}{
		{"https://example.com/a.png", false},
		{"https://sub.example.com./a.png", false},
		{"https://1.1.1.1/a.png", false},
		{"https://[2606:2800:220:1:248:1893:25c8:1946]/a.png", false},
		{"http://localhost/a.png", true},
		{"http://foo.localhost/a.png", true},
		{"http://127.0.0.1/a.png", true},
		{"http://[::1]/a.png", true},
		{"http://[2001:db8::1]/a.png", true},
		{"http://2130706433/a.png", true},
		{"http://0x7f000001/a.png", true},
		{"http://0177.0.0.1/a.png", true},
		{"http://127.1/a.png", true},
		{"http://0x7f.1/a.png", true},
		{"http://127.0x0.1/a.png", true},
		{"http://example.0x/a.png", true},
		{"http://example.1234/a.png", true},
		{"https://münchen.example/a.png", true},
		{"https://ex_ample.com/a.png", true},
	}

	for _, tc := range cases {
		u, _, err := canonicalizeURL(tc.rawURL)
		if err != nil {
			t.Fatalf("canonicalizeURL(%q) err = %v", tc.rawURL, err)
		}
		got := validateURLHostPolicy(u, HostPolicyPublicOnly)
		if tc.blocked && !errors.Is(got, ErrHostBlocked) {
			t.Errorf("validateURLHostPolicy(%q) = %v, want ErrHostBlocked", tc.rawURL, got)
		}
		if !tc.blocked && got != nil {
			t.Errorf("validateURLHostPolicy(%q) = %v, want nil", tc.rawURL, got)
		}
	}

	if err := validateURLHostPolicy(&url.URL{Scheme: "https", Host: "example.com."}, HostPolicyPublicOnly); err != nil {
		t.Fatalf("trailing dot public domain err = %v", err)
	}
	if err := validateURLHostPolicy(&url.URL{Scheme: "https", Host: ""}, HostPolicyPublicOnly); !errors.Is(err, ErrHostBlocked) {
		t.Fatalf("empty host err = %v, want ErrHostBlocked", err)
	}
	if !isNumericOrHexIPv4Label("") {
		t.Fatal("empty label must be blocked")
	}
}

func TestControlPublicIPOnlyTable(t *testing.T) {
	cases := []struct {
		addr    string
		blocked bool
	}{
		{"1.1.1.1:443", false},
		{"[2606:2800:220:1:248:1893:25c8:1946]:443", false},
		{"127.0.0.1:8080", true},
		{"10.0.0.5:80", true},
		{"[::1]:8080", true},
		{"[2001:db8::1]:443", true},
		{"not-a-hostport", true},
		{"example.com:443", true},
		{"[fe80::1%eth0]:443", true},
	}

	for _, tc := range cases {
		err := controlPublicIPOnly("tcp", tc.addr, nil)
		if tc.blocked && !errors.Is(err, ErrHostBlocked) {
			t.Errorf("controlPublicIPOnly(%q) = %v, want ErrHostBlocked", tc.addr, err)
		}
		if !tc.blocked && err != nil {
			t.Errorf("controlPublicIPOnly(%q) = %v, want nil", tc.addr, err)
		}
	}
}

func TestCanonicalizeURLAndOrigin(t *testing.T) {
	validCases := []struct {
		in         string
		wantURL    string
		wantOrigin string
	}{
		{"HTTP://Example.COM:80/a.png?k=1#frag", "http://example.com/a.png?k=1", "http://example.com"},
		{"https://Example.COM.:0443/p", "https://example.com/p", "https://example.com"},
		{"http://example.com:/p", "http://example.com/p", "http://example.com"},
		{"http://example.com:008080/p", "http://example.com:8080/p", "http://example.com:8080"},
		// Neon P2-2: IPv6 bracket preservation across empty/default/explicit ports.
		{"http://[2001:0DB8::1]/img.png", "http://[2001:db8::1]/img.png", "http://[2001:db8::1]"},
		{"http://[2001:db8::1]:/img.png", "http://[2001:db8::1]/img.png", "http://[2001:db8::1]"},
		{"http://[2001:db8::1]:80/img.png", "http://[2001:db8::1]/img.png", "http://[2001:db8::1]"},
		{"https://[2001:db8::1]:00443/img.png", "https://[2001:db8::1]/img.png", "https://[2001:db8::1]"},
		{"https://[2001:db8::1]:08443/img.png", "https://[2001:db8::1]:8443/img.png", "https://[2001:db8::1]:8443"},
	}

	for _, tc := range validCases {
		u, gotStr, err := canonicalizeURL(tc.in)
		if err != nil {
			t.Fatalf("canonicalizeURL(%q) err = %v", tc.in, err)
		}
		if gotStr != tc.wantURL {
			t.Errorf("canonicalizeURL(%q) = %q, want %q", tc.in, gotStr, tc.wantURL)
		}
		if gotOrigin := urlOrigin(u); gotOrigin != tc.wantOrigin {
			t.Errorf("urlOrigin(%q) = %q, want %q", tc.in, gotOrigin, tc.wantOrigin)
		}
		roundTrip, err := url.Parse(gotStr)
		if err != nil {
			t.Fatalf("url.Parse(%q) round-trip err = %v", gotStr, err)
		}
		if roundTrip.String() != tc.wantURL {
			t.Errorf("round-trip url.Parse(%q) = %q, want %q", gotStr, roundTrip.String(), tc.wantURL)
		}
	}

	invalidCases := []string{
		"",
		" https://example.com/a.png",
		"https://example.com/a.png ",
		"ftp://example.com/a.png",
		"https://user:pass@example.com/a.png",
		"https://example.com%2f/a.png",
		"https://example.com\\/a.png",
		"https://.example.com/a.png",
		"https://example..com/a.png",
		"https://example.com../a.png",
		"https://./a.png",
		"https://example.com:0/a.png",
		"https://example.com:65536/a.png",
		"https://example.com:abc/a.png",
		"https://[1.2.3.4]/a.png",
		"https://[::1%25eth0]/a.png",
		"https://[::1]bad/a.png",
		"https://[]/a.png",
		"https://bad[host]/a.png",
		"https:///only-path",
		"http:opaque",
	}

	for _, raw := range invalidCases {
		if _, _, err := canonicalizeURL(raw); !errors.Is(err, fs.ErrInvalid) {
			t.Errorf("canonicalizeURL(%q) err = %v, want fs.ErrInvalid", raw, err)
		}
	}

	if _, err := canonicalizeParsedURL(nil); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("canonicalizeParsedURL(nil) = %v, want fs.ErrInvalid", err)
	}
	if _, err := canonicalizeParsedURL(&url.URL{Scheme: "http", Host: "2001:db8::1"}); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("unbracketed IPv6 in parsed URL err = %v, want fs.ErrInvalid", err)
	}
	if _, err := canonicalizeParsedURL(&url.URL{Scheme: "http", Host: "bad\thost"}); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("tab in host err = %v, want fs.ErrInvalid", err)
	}
	if _, err := canonicalizeParsedURL(&url.URL{Scheme: "http", Opaque: "x", Host: "example.com"}); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("opaque URL err = %v, want fs.ErrInvalid", err)
	}
	if got := urlOrigin(nil); got != "" {
		t.Fatalf("urlOrigin(nil) = %q, want empty", got)
	}
}

func TestResolveEnvProxySnapshot(t *testing.T) {
	mustURL := func(raw string) *url.URL {
		t.Helper()
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatalf("url.Parse(%q) err = %v", raw, err)
		}
		return u
	}

	cases := []struct {
		name      string
		snap      envProxySnapshot
		reqURL    *url.URL
		policy    HostPolicy
		wantProxy string
		wantErr   error
	}{
		{
			name:   "nil_url",
			snap:   envProxySnapshot{httpProxy: "http://proxy.local:8080"},
			reqURL: nil,
			policy: HostPolicyAny,
		},
		{
			name:      "http_bare_hostport_gets_http_scheme",
			snap:      envProxySnapshot{httpProxy: "proxy.local:8080"},
			reqURL:    mustURL("http://example.com/a.png"),
			policy:    HostPolicyAny,
			wantProxy: "http://proxy.local:8080",
		},
		{
			name:      "https_uses_https_proxy",
			snap:      envProxySnapshot{httpsProxy: "https://secure-proxy.local:8443"},
			reqURL:    mustURL("https://example.com/a.png"),
			policy:    HostPolicyAny,
			wantProxy: "https://secure-proxy.local:8443",
		},
		{
			name:   "localhost_bypasses_proxy",
			snap:   envProxySnapshot{httpProxy: "http://proxy.local:8080"},
			reqURL: mustURL("http://localhost:9000/a.png"),
			policy: HostPolicyAny,
		},
		{
			name:   "ipv4_loopback_bypasses_proxy",
			snap:   envProxySnapshot{httpProxy: "http://proxy.local:8080"},
			reqURL: mustURL("http://127.0.0.1:9000/a.png"),
			policy: HostPolicyAny,
		},
		{
			name:   "ipv6_loopback_bypasses_proxy",
			snap:   envProxySnapshot{httpProxy: "http://proxy.local:8080"},
			reqURL: mustURL("http://[::1]:9000/a.png"),
			policy: HostPolicyAny,
		},
		{
			name:   "no_proxy_star_bypasses_all",
			snap:   envProxySnapshot{httpProxy: "http://proxy.local:8080", noProxy: "foo.com, *"},
			reqURL: mustURL("http://example.com/a.png"),
			policy: HostPolicyAny,
		},
		{
			name:   "no_proxy_ipv4_cidr_matches",
			snap:   envProxySnapshot{httpProxy: "http://proxy.local:8080", noProxy: "198.51.100.0/24"},
			reqURL: mustURL("http://198.51.100.42/a.png"),
			policy: HostPolicyAny,
		},
		{
			name:   "no_proxy_ipv6_cidr_matches",
			snap:   envProxySnapshot{httpProxy: "http://proxy.local:8080", noProxy: "2001:db8::/32"},
			reqURL: mustURL("http://[2001:db8::9]/a.png"),
			policy: HostPolicyAny,
		},
		{
			name:      "no_proxy_4in6_prefix_lt_96_does_not_bypass_ipv4",
			snap:      envProxySnapshot{httpProxy: "http://proxy.local:8080", noProxy: "::ffff:10.0.0.0/80"},
			reqURL:    mustURL("http://1.1.1.1/a.png"),
			policy:    HostPolicyAny,
			wantProxy: "http://proxy.local:8080",
		},
		{
			name:   "no_proxy_4in6_prefix_ge_96_matches_ipv4",
			snap:   envProxySnapshot{httpProxy: "http://proxy.local:8080", noProxy: "::ffff:198.51.100.0/120"},
			reqURL: mustURL("http://198.51.100.42/a.png"),
			policy: HostPolicyAny,
		},
		{
			name:      "no_proxy_4in6_prefix_ge_96_does_not_match_other_ipv4",
			snap:      envProxySnapshot{httpProxy: "http://proxy.local:8080", noProxy: "::ffff:198.51.100.0/120"},
			reqURL:    mustURL("http://1.1.1.1/a.png"),
			policy:    HostPolicyAny,
			wantProxy: "http://proxy.local:8080",
		},
		{
			name:   "no_proxy_ip_with_port_matches_only_matching_port",
			snap:   envProxySnapshot{httpProxy: "http://proxy.local:8080", noProxy: "1.1.1.1:8080,[2606:2800:220:1:248:1893:25c8:1946]:443"},
			reqURL: mustURL("http://1.1.1.1:8080/a.png"),
			policy: HostPolicyAny,
		},
		{
			name:      "no_proxy_ip_with_port_does_not_match_other_port",
			snap:      envProxySnapshot{httpProxy: "http://proxy.local:8080", noProxy: "1.1.1.1:8080"},
			reqURL:    mustURL("http://1.1.1.1/a.png"),
			policy:    HostPolicyAny,
			wantProxy: "http://proxy.local:8080",
		},
		{
			name:   "no_proxy_domain_matches_exact_and_subdomain",
			snap:   envProxySnapshot{httpProxy: "http://proxy.local:8080", noProxy: "foo.com"},
			reqURL: mustURL("http://foo.com/a.png"),
			policy: HostPolicyAny,
		},
		{
			name:   "no_proxy_domain_matches_subdomain",
			snap:   envProxySnapshot{httpProxy: "http://proxy.local:8080", noProxy: "foo.com"},
			reqURL: mustURL("http://a.foo.com/a.png"),
			policy: HostPolicyAny,
		},
		{
			name:      "no_proxy_leading_dot_excludes_apex",
			snap:      envProxySnapshot{httpProxy: "http://proxy.local:8080", noProxy: ".foo.com"},
			reqURL:    mustURL("http://foo.com/a.png"),
			policy:    HostPolicyAny,
			wantProxy: "http://proxy.local:8080",
		},
		{
			name:   "no_proxy_leading_dot_matches_subdomain",
			snap:   envProxySnapshot{httpProxy: "http://proxy.local:8080", noProxy: ".foo.com"},
			reqURL: mustURL("http://sub.foo.com/a.png"),
			policy: HostPolicyAny,
		},
		{
			name:      "no_proxy_wildcard_dot_excludes_apex",
			snap:      envProxySnapshot{httpProxy: "http://proxy.local:8080", noProxy: "*.foo.com:80"},
			reqURL:    mustURL("http://foo.com/a.png"),
			policy:    HostPolicyAny,
			wantProxy: "http://proxy.local:8080",
		},
		{
			name:   "no_proxy_wildcard_dot_with_default_port_matches_subdomain",
			snap:   envProxySnapshot{httpProxy: "http://proxy.local:8080", noProxy: "*.foo.com:80"},
			reqURL: mustURL("http://sub.foo.com/a.png"),
			policy: HostPolicyAny,
		},
		{
			name:      "no_proxy_domain_port_mismatch_uses_proxy",
			snap:      envProxySnapshot{httpProxy: "http://proxy.local:8080", noProxy: "foo.com:8080"},
			reqURL:    mustURL("http://foo.com/a.png"),
			policy:    HostPolicyAny,
			wantProxy: "http://proxy.local:8080",
		},
		{
			name:    "cgi_blocks_http_proxy_under_any",
			snap:    envProxySnapshot{httpProxy: "http://secret-proxy:8080", cgi: true},
			reqURL:  mustURL("http://example.com/a.png"),
			policy:  HostPolicyAny,
			wantErr: errCGIHTTPProxy,
		},
		{
			name:    "cgi_blocks_http_proxy_before_no_proxy_bypass",
			snap:    envProxySnapshot{httpProxy: "http://proxy", noProxy: "example.com", cgi: true},
			reqURL:  mustURL("http://example.com/a.png"),
			policy:  HostPolicyAny,
			wantErr: errCGIHTTPProxy,
		},
		{
			name:   "malformed_proxy_ignored_under_any",
			snap:   envProxySnapshot{httpProxy: "http://"},
			reqURL: mustURL("http://example.com/a.png"),
			policy: HostPolicyAny,
		},
		{
			name:    "public_only_fails_closed_even_for_malformed_proxy",
			snap:    envProxySnapshot{httpProxy: "http://"},
			reqURL:  mustURL("http://example.com/a.png"),
			policy:  HostPolicyPublicOnly,
			wantErr: ErrHostBlocked,
		},
		{
			name:    "public_only_fails_closed_even_in_cgi",
			snap:    envProxySnapshot{httpProxy: "http://proxy.local:8080", cgi: true},
			reqURL:  mustURL("http://example.com/a.png"),
			policy:  HostPolicyPublicOnly,
			wantErr: errCGIHTTPProxy,
		},
		{
			name:   "public_only_allows_direct_when_no_proxy_matches",
			snap:   envProxySnapshot{httpsProxy: "http://proxy.local:8080", noProxy: "example.com"},
			reqURL: mustURL("https://example.com/a.png"),
			policy: HostPolicyPublicOnly,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := resolveEnvProxy(tc.snap, tc.reqURL, tc.policy)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
				if strings.Contains(err.Error(), "secret-proxy") {
					t.Fatalf("error leaked proxy string: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected err = %v", err)
			}
			gotStr := ""
			if got != nil {
				gotStr = got.String()
			}
			if gotStr != tc.wantProxy {
				t.Fatalf("proxy = %q, want %q", gotStr, tc.wantProxy)
			}
		})
	}
}

func TestNormalizeOptionsClampingAndFailClosed(t *testing.T) {
	def := normalizeOptions(Options{})
	if def.hostPolicy != HostPolicyAny {
		t.Fatalf("default hostPolicy = %v, want HostPolicyAny", def.hostPolicy)
	}
	if def.timeout != 30*time.Second || def.responseHeaderTimeout != 15*time.Second {
		t.Fatalf("default timeouts = (%v, %v), want (30s, 15s)", def.timeout, def.responseHeaderTimeout)
	}
	if def.maxConcurrent != 6 || def.maxConcurrentPerHost != 4 {
		t.Fatalf("default concurrency = (%d, %d), want (6, 4)", def.maxConcurrent, def.maxConcurrentPerHost)
	}
	wantDecode := max(1, min(2, runtime.GOMAXPROCS(0)-1))
	if def.maxConcurrentDecode != wantDecode {
		t.Fatalf("default maxConcurrentDecode = %d, want %d", def.maxConcurrentDecode, wantDecode)
	}
	if def.decodedCacheBytes != 64<<20 || def.encodedCacheBytes != 16<<20 {
		t.Fatalf("default caches = (%d, %d)", def.decodedCacheBytes, def.encodedCacheBytes)
	}
	if def.userAgent != "ambi/0" {
		t.Fatalf("default userAgent = %q", def.userAgent)
	}

	custom := normalizeOptions(Options{
		HostPolicy:           HostPolicy(42),
		Timeout:              7 * time.Second,
		MaxConcurrent:        2,
		MaxConcurrentPerHost: 10,
		MaxConcurrentDecode:  5,
		DecodedCacheBytes:    -1,
		EncodedCacheBytes:    -5,
		UserAgent:            "custom/1",
	})
	if custom.hostPolicy != HostPolicyPublicOnly {
		t.Fatalf("unknown HostPolicy = %v, want HostPolicyPublicOnly", custom.hostPolicy)
	}
	if custom.timeout != 7*time.Second || custom.responseHeaderTimeout != 7*time.Second {
		t.Fatalf("explicit short timeout = (%v, %v), want (7s, 7s)", custom.timeout, custom.responseHeaderTimeout)
	}
	longTimeout := normalizeOptions(Options{Timeout: 60 * time.Second})
	if longTimeout.timeout != 60*time.Second || longTimeout.responseHeaderTimeout != defaultResponseHeaderTimeout {
		t.Fatalf("explicit long timeout = (%v, %v), want (60s, %v)", longTimeout.timeout, longTimeout.responseHeaderTimeout, defaultResponseHeaderTimeout)
	}
	if custom.maxConcurrent != 2 || custom.maxConcurrentPerHost != 2 {
		t.Fatalf("clamped per-host = (%d, %d), want (2, 2)", custom.maxConcurrent, custom.maxConcurrentPerHost)
	}
	if custom.maxConcurrentDecode != 5 {
		t.Fatalf("maxConcurrentDecode = %d, want 5", custom.maxConcurrentDecode)
	}
	if custom.decodedCacheBytes != 0 || custom.encodedCacheBytes != 0 {
		t.Fatalf("negative cache bytes = (%d, %d), want (0, 0)", custom.decodedCacheBytes, custom.encodedCacheBytes)
	}
	if custom.userAgent != "custom/1" {
		t.Fatalf("userAgent = %q, want custom/1", custom.userAgent)
	}

	var req Request
	WithVersion("v2")(&req)
	WithEmbeddedOrientation(false)(&req)
	if req.Version != "v2" || !req.IgnoreOrientation {
		t.Fatalf("req after options = %+v", req)
	}
	WithEmbeddedOrientation(true)(&req)
	if req.IgnoreOrientation {
		t.Fatalf("WithEmbeddedOrientation(true) left IgnoreOrientation=true")
	}
}
