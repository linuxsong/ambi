package web

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestValidateWebViewConfig(t *testing.T) {
	cases := []struct {
		name string
		cfg  any
		want error
	}{
		{name: "nil", cfg: nil, want: nil},
		{name: "zero value", cfg: platform.WebViewConfig{}, want: nil},
		{name: "typed nil pointer", cfg: (*platform.WebViewConfig)(nil), want: nil},
		{name: "zero pointer", cfg: &platform.WebViewConfig{}, want: nil},
		{name: "script value", cfg: platform.WebViewConfig{Script: "console.log(1)"}, want: platform.ErrUnsupported},
		{name: "ephemeral value", cfg: platform.WebViewConfig{Ephemeral: true}, want: platform.ErrUnsupported},
		{name: "script pointer", cfg: &platform.WebViewConfig{Script: "x"}, want: platform.ErrUnsupported},
		{name: "ephemeral pointer", cfg: &platform.WebViewConfig{Ephemeral: true}, want: platform.ErrUnsupported},
		{name: "unknown type", cfg: "bad", want: platform.ErrUnsupported},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateWebViewConfig(tc.cfg)
			if !errors.Is(err, tc.want) || (tc.want == nil && err != nil) {
				t.Fatalf("validateWebViewConfig(%#v) = %v, want %v", tc.cfg, err, tc.want)
			}
		})
	}
}

func TestValidateWebViewURLAndOriginGoldenVectors(t *testing.T) {
	cases := []struct {
		name       string
		raw        string
		allowFn    func(string) bool
		wantOrigin string
		wantErr    error
	}{
		// Positive isomorphic subset (including UTF-8 path/query/fragment).
		{name: "http default port", raw: "http://Example.COM:80/a?b=1", wantOrigin: "http://example.com"},
		{name: "https default port", raw: "https://example.com:443/path", wantOrigin: "https://example.com"},
		{name: "http custom port", raw: "http://127.0.0.1:8080/child.html", wantOrigin: "http://127.0.0.1:8080"},
		{name: "ipv6 default port", raw: "http://[::1]:80/test", wantOrigin: "http://[::1]"},
		{name: "ipv6 custom port", raw: "https://[::1]:8443/test", wantOrigin: "https://[::1]:8443"},
		{name: "ipv6 canonical", raw: "https://[2001:db8::1]/doc", wantOrigin: "https://[2001:db8::1]"},
		{name: "utf8 path query frag", raw: "https://example.com/文档?q=你好#节", wantOrigin: "https://example.com"},
		{name: "percent encoded path", raw: "http://sub-1.example.com/a%20b?c=%E4%BD%A0", wantOrigin: "http://sub-1.example.com"},
		// Rejected schemes, syntax, userinfo, non-canonical IPs, punycode, WHATWG numeric labels, ports.
		{name: "empty", raw: "", wantErr: errWebViewInvalidURL},
		{name: "javascript", raw: "javascript:alert(1)", wantErr: errWebViewInvalidURL},
		{name: "vbscript", raw: "vbscript:msgbox(1)", wantErr: errWebViewInvalidURL},
		{name: "file", raw: "file:///etc/passwd", wantErr: errWebViewInvalidURL},
		{name: "data", raw: "data:text/html,<h1>hi</h1>", wantErr: errWebViewInvalidURL},
		{name: "blob", raw: "blob:https://example.com/123", wantErr: errWebViewInvalidURL},
		{name: "about", raw: "about:blank", wantErr: errWebViewInvalidURL},
		{name: "single slash", raw: "http:/example.com", wantErr: errWebViewInvalidURL},
		{name: "no slash", raw: "http:example.com", wantErr: errWebViewInvalidURL},
		{name: "triple slash", raw: "https:///nohost", wantErr: errWebViewInvalidURL},
		{name: "missing host", raw: "https://", wantErr: errWebViewInvalidURL},
		{name: "userinfo", raw: "https://user:pass@example.com/", wantErr: errWebViewInvalidURL},
		{name: "percent in host", raw: "https://exa%6dple.com/", wantErr: errWebViewInvalidURL},
		{name: "backslash", raw: "https://example.com\\path", wantErr: errWebViewInvalidURL},
		{name: "bad percent hex", raw: "https://example.com/%ZZ", wantErr: errWebViewInvalidURL},
		{name: "short percent", raw: "https://example.com/%2", wantErr: errWebViewInvalidURL},
		{name: "control char", raw: "https://example.com/\nfoo", wantErr: errWebViewInvalidURL},
		{name: "space", raw: "https://example.com/ bad", wantErr: errWebViewInvalidURL},
		{name: "mapped ipv6 dotted", raw: "http://[::ffff:127.0.0.1]/", wantErr: errWebViewInvalidURL},
		{name: "mapped ipv6 hex", raw: "http://[::ffff:7f00:1]/", wantErr: errWebViewInvalidURL},
		{name: "ipv6 non canonical zero", raw: "http://[2001:0db8::1]/", wantErr: errWebViewInvalidURL},
		{name: "ipv6 uppercase", raw: "http://[2001:DB8::1]/", wantErr: errWebViewInvalidURL},
		{name: "ipv6 zone", raw: "http://[fe80::1%25eth0]/", wantErr: errWebViewInvalidURL},
		{name: "ipv6 empty", raw: "http://[]/", wantErr: errWebViewInvalidURL},
		{name: "ipv6 trailing garbage", raw: "http://[::1]extra/", wantErr: errWebViewInvalidURL},
		{name: "ipv6 unclosed", raw: "http://[::1/", wantErr: errWebViewInvalidURL},
		{name: "hex host bare 0x", raw: "http://0x/", wantErr: errWebViewInvalidURL},
		{name: "hex host", raw: "http://0x7f000001/", wantErr: errWebViewInvalidURL},
		{name: "short ipv4", raw: "http://127.1/", wantErr: errWebViewInvalidURL},
		{name: "octal ipv4", raw: "http://0177.0.0.1/", wantErr: errWebViewInvalidURL},
		{name: "decimal ipv4", raw: "http://2130706433/", wantErr: errWebViewInvalidURL},
		{name: "numeric tld", raw: "http://foo.123/", wantErr: errWebViewInvalidURL},
		{name: "hex tld", raw: "http://foo.0x1a/", wantErr: errWebViewInvalidURL},
		{name: "leading zero tld", raw: "http://foo.09/", wantErr: errWebViewInvalidURL},
		{name: "port zero", raw: "http://127.0.0.1:0/", wantErr: errWebViewInvalidURL},
		{name: "port leading zero", raw: "http://127.0.0.1:0080/", wantErr: errWebViewInvalidURL},
		{name: "port empty", raw: "http://127.0.0.1:/", wantErr: errWebViewInvalidURL},
		{name: "port overflow", raw: "http://127.0.0.1:65536/", wantErr: errWebViewInvalidURL},
		{name: "port alpha", raw: "http://127.0.0.1:abc/", wantErr: errWebViewInvalidURL},
		{name: "double colon", raw: "http://127.0.0.1:80:90/", wantErr: errWebViewInvalidURL},
		{name: "empty host with port", raw: "http://:80/", wantErr: errWebViewInvalidURL},
		{name: "punycode label", raw: "http://xn--bcher-kva.example/", wantErr: errWebViewInvalidURL},
		{name: "leading hyphen", raw: "http://-bad.example/", wantErr: errWebViewInvalidURL},
		{name: "trailing hyphen", raw: "http://bad-.example/", wantErr: errWebViewInvalidURL},
		{name: "empty label", raw: "http://a..b.example/", wantErr: errWebViewInvalidURL},
		{name: "leading dot", raw: "http://.example/", wantErr: errWebViewInvalidURL},
		{name: "trailing dot", raw: "http://example./", wantErr: errWebViewInvalidURL},
		{name: "underscore host", raw: "http://a_b.example/", wantErr: errWebViewInvalidURL},
		{name: "too long", raw: "https://example.com/" + strings.Repeat("a", MaxWebViewURLBytes), wantErr: errWebViewInvalidURL},
		{name: "invalid utf8", raw: "https://example.com/\xff", wantErr: errWebViewInvalidURL},
		{name: "policy blocks even valid https", raw: "https://example.com/a", allowFn: func(string) bool { return false }, wantErr: errWebViewNavigationDenied},
		{name: "policy allows valid https", raw: "https://example.com/a", allowFn: func(string) bool { return true }, wantOrigin: "https://example.com"},
		{name: "policy cannot allow javascript", raw: "javascript:alert(1)", allowFn: func(string) bool { return true }, wantErr: errWebViewInvalidURL},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotURL, gotOrigin, err := validateWebViewURL(tc.raw, tc.allowFn)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if gotURL != tc.raw || gotOrigin != tc.wantOrigin {
				t.Fatalf("got (%q, %q), want (%q, %q)", gotURL, gotOrigin, tc.raw, tc.wantOrigin)
			}
		})
	}
}

func TestWebHostStatePlanSyncDiffAndLimits(t *testing.T) {
	var s webHostState

	// Empty steady-state emits nothing.
	if _, send, rej := s.planSync(nil, true, 0); send || len(rej) != 0 {
		t.Fatalf("empty planSync: send=%t rej=%v", send, rej)
	}
	// Hidden window preserves both spec visible and focus level, reporting windowVisible=false on the patch.
	var hid webHostState
	if p, send, _ := hid.planSync([]platform.HostSpec{
		{ID: "h1", Kind: platform.HostWebView, Rect: platform.Rect{W: 100, H: 100}, Clip: platform.Rect{W: 100, H: 100}, Mode: platform.HostLive, Focus: true},
	}, false, 0); !send || p.windowVisible || !p.upserts[0].visible || !p.upserts[0].focus {
		t.Fatalf("hidden window planSync unexpected: send=%t patch=%+v", send, p)
	}

	// Ignore unknown kind, empty ID, oversized ID, and duplicate IDs.
	specs := []platform.HostSpec{
		{ID: "bad-kind", Kind: 99, Rect: platform.Rect{W: 100, H: 100}, Clip: platform.Rect{W: 100, H: 100}, Mode: platform.HostLive},
		{ID: "", Kind: platform.HostWebView},
		{ID: strings.Repeat("x", MaxHostIDBytes+1), Kind: platform.HostWebView},
		{ID: "v1", Kind: platform.HostWebView, Rect: platform.Rect{X: 10, Y: 20, W: 200, H: 150}, Clip: platform.Rect{X: 0, Y: 0, W: 160, H: 170}, Mode: platform.HostLive, Order: 3, Focus: true},
		{ID: "v1", Kind: platform.HostWebView, Rect: platform.Rect{X: 999, Y: 999, W: 10, H: 10}, Clip: platform.Rect{W: 10, H: 10}, Mode: platform.HostHidden},
		{ID: "v-cutout", Kind: platform.HostWebView, Rect: platform.Rect{X: 0, Y: 0, W: 100, H: 100}, Clip: platform.Rect{X: 0, Y: 0, W: 100, H: 100}, Mode: platform.HostLive, Cutout: platform.Rect{X: 20, Y: 20, W: 40, H: 40}},
		{ID: "v-snap", Kind: platform.HostWebView, Rect: platform.Rect{X: 0, Y: 0, W: 100, H: 100}, Clip: platform.Rect{X: 0, Y: 0, W: 100, H: 100}, Mode: platform.HostSnapshot},
		{ID: "v-bad-mode", Kind: platform.HostWebView, Rect: platform.Rect{X: 0, Y: 0, W: 100, H: 100}, Clip: platform.Rect{X: 0, Y: 0, W: 100, H: 100}, Mode: 99},
	}
	patch, send, rej := s.planSync(specs, true, 0)
	if !send || len(rej) != 0 || patch.syncSeq != 1 || len(patch.upserts) != 4 {
		t.Fatalf("initial planSync: send=%t rej=%v patch=%+v", send, rej, patch)
	}
	u0 := patch.upserts[0]
	if u0.id != "v1" || u0.gen != 1 || !u0.visible || !u0.focus || u0.clipX != 10 || u0.clipY != 20 || u0.clipW != 150 || u0.clipH != 150 {
		t.Fatalf("unexpected v1 upsert: %+v", u0)
	}
	if !patch.upserts[1].cutoutHidden || patch.upserts[1].visible {
		t.Fatalf("cutout host should be hidden: %+v", patch.upserts[1])
	}
	if patch.upserts[2].visible || patch.upserts[2].mode != platform.HostSnapshot {
		t.Fatalf("snapshot host should be hidden: %+v", patch.upserts[2])
	}
	if patch.upserts[3].visible || patch.upserts[3].mode != platform.HostHidden {
		t.Fatalf("invalid mode should normalize to HostHidden: %+v", patch.upserts[3])
	}

	// Second identical sync emits no patch.
	if _, send, _ := s.planSync(specs, true, 0); send {
		t.Fatal("expected no patch on identical steady-state sync")
	}

	// Focus level change true -> false emits an update.
	specsMoved := []platform.HostSpec{
		{ID: "v1", Kind: platform.HostWebView, Rect: platform.Rect{X: 30, Y: 20, W: 200, H: 150}, Clip: platform.Rect{X: 30, Y: 20, W: 200, H: 150}, Mode: platform.HostLive, Order: 3, Focus: true},
	}
	patch, send, _ = s.planSync(specsMoved, true, 0)
	if !send || len(patch.upserts) != 1 || !patch.upserts[0].focus || len(patch.removes) != 3 {
		t.Fatalf("unexpected diff patch: send=%t patch=%+v", send, patch)
	}
	specsMoved[0].Focus = false
	patch, send, _ = s.planSync(specsMoved, true, 0)
	if !send || len(patch.upserts) != 1 || patch.upserts[0].focus {
		t.Fatalf("focus falling edge should emit focus=false: send=%t patch=%+v", send, patch)
	}

	// Disjoint clip hides host cleanly.
	specsClipped := []platform.HostSpec{
		{ID: "v1", Kind: platform.HostWebView, Rect: platform.Rect{X: 0, Y: 0, W: 50, H: 50}, Clip: platform.Rect{X: 100, Y: 100, W: 50, H: 50}, Mode: platform.HostLive},
	}
	patch, send, _ = s.planSync(specsClipped, true, 0)
	if !send || patch.upserts[0].visible || patch.upserts[0].clipW != 0 {
		t.Fatalf("disjoint clip should hide host: %+v", patch)
	}

	// Window visibility toggles emit lightweight windowVisible patches without resending upserts.
	patch, send = s.setWindowVisible(true, 0)
	if send || len(patch.upserts) != 0 {
		t.Fatalf("same window visibility should be no-op: %+v", patch)
	}
	specsLive := []platform.HostSpec{
		{ID: "v1", Kind: platform.HostWebView, Rect: platform.Rect{W: 100, H: 100}, Clip: platform.Rect{W: 100, H: 100}, Mode: platform.HostLive},
	}
	s.planSync(specsLive, true, 0)
	patch, send = s.setWindowVisible(false, 0)
	if !send || patch.windowVisible || len(patch.upserts) != 0 || len(patch.removes) != 0 {
		t.Fatalf("setWindowVisible(false) unexpected: send=%t patch=%+v", send, patch)
	}
	patch, send = s.setWindowVisible(true, 0)
	if !send || !patch.windowVisible || len(patch.upserts) != 0 || len(patch.removes) != 0 {
		t.Fatalf("setWindowVisible(true) unexpected: send=%t patch=%+v", send, patch)
	}
	// planSync with unchanged specs but flipped windowVisible still emits the new flag.
	patch, send, _ = s.planSync(specsLive, false, 0)
	if !send || patch.windowVisible || len(patch.upserts) != 0 || len(patch.removes) != 0 {
		t.Fatalf("planSync windowVisible flip unexpected: send=%t patch=%+v", send, patch)
	}
	s.planSync(specsLive, true, 0)

	// Rejected config emits ErrUnsupported once with gen and removes any prior live DOM entry.
	specsReject := []platform.HostSpec{
		{ID: "v1", Kind: platform.HostWebView, Rect: platform.Rect{W: 100, H: 100}, Clip: platform.Rect{W: 100, H: 100}, Mode: platform.HostLive, Config: platform.WebViewConfig{Ephemeral: true}},
	}
	oldGen := s.entries["v1"].gen
	patch, send, rej = s.planSync(specsReject, true, 0)
	if !send || len(patch.removes) != 1 || patch.removes[0] != "v1" || len(rej) != 1 || !errors.Is(rej[0].event.Err, platform.ErrUnsupported) {
		t.Fatalf("reject transition unexpected: send=%t patch=%+v rej=%+v", send, patch, rej)
	}
	if s.entries["v1"].gen <= oldGen || rej[0].gen != s.entries["v1"].gen {
		t.Fatalf("expected bumped gen on config transition: old=%d new=%d rejGen=%d", oldGen, s.entries["v1"].gen, rej[0].gen)
	}
	if _, send, rej := s.planSync(specsReject, true, 0); send || len(rej) != 0 {
		t.Fatalf("repeated rejected sync should stay silent: send=%t rej=%+v", send, rej)
	}

	// Transition back to valid config allocates a newer generation.
	rejGen := s.entries["v1"].gen
	patch, send, rej = s.planSync(specsLive, true, 0)
	if !send || len(rej) != 0 || len(patch.upserts) != 1 || patch.upserts[0].gen <= rejGen {
		t.Fatalf("recover from rejected unexpected: send=%t patch=%+v rej=%+v", send, patch, rej)
	}

	// New rejected host emits once and takeClearAll ignores rejected-only tables.
	var sr webHostState
	_, send, rej = sr.planSync([]platform.HostSpec{
		{ID: "rej", Kind: platform.HostWebView, Config: platform.WebViewConfig{Script: "alert(1)"}},
	}, true, 0)
	if send || len(rej) != 1 || !errors.Is(rej[0].event.Err, platform.ErrUnsupported) || rej[0].gen == 0 {
		t.Fatalf("new rejected host unexpected: send=%t rej=%+v", send, rej)
	}
	if _, clearSend := sr.takeClearAll(0); clearSend {
		t.Fatal("rejected-only table must not emit clearAll")
	}

	// Cap boundary test: deduplicate before truncating to MaxWebViewHosts, then full-cap same-frame replacement.
	var capped webHostState
	many := make([]platform.HostSpec, MaxWebViewHosts+2)
	many[0] = platform.HostSpec{ID: "h-000", Kind: platform.HostWebView, Rect: platform.Rect{W: 10, H: 10}, Clip: platform.Rect{W: 10, H: 10}, Mode: platform.HostLive}
	many[1] = many[0] // duplicate before cap must not consume a slot
	for i := 1; i <= MaxWebViewHosts; i++ {
		many[i+1] = platform.HostSpec{
			ID:   fmt.Sprintf("h-%03d", i),
			Kind: platform.HostWebView,
			Rect: platform.Rect{W: 10, H: 10},
			Clip: platform.Rect{W: 10, H: 10},
			Mode: platform.HostLive,
		}
	}
	patch, send, _ = capped.planSync(many, true, 0)
	if !send || len(patch.upserts) != MaxWebViewHosts || len(capped.entries) != MaxWebViewHosts {
		t.Fatalf("cap enforcement failed: upserts=%d entries=%d want=%d", len(patch.upserts), len(capped.entries), MaxWebViewHosts)
	}
	// Replace h-000 with h-064 at full capacity (remove-before-add must succeed).
	replaced := make([]platform.HostSpec, MaxWebViewHosts)
	copy(replaced, many[2:MaxWebViewHosts+2])
	patch, send, _ = capped.planSync(replaced, true, 0)
	if !send || len(patch.removes) != 1 || patch.removes[0] != "h-000" || len(patch.upserts) != 1 || patch.upserts[0].id != "h-064" || len(capped.entries) != MaxWebViewHosts {
		t.Fatalf("full-cap same-frame replace failed: send=%t removes=%v upserts=%v len=%d", send, patch.removes, patch.upserts, len(capped.entries))
	}
	clearPatch, clearSend := capped.takeClearAll(0)
	if !clearSend || !clearPatch.clearAll || !clearPatch.windowVisible || len(capped.entries) != 0 {
		t.Fatalf("takeClearAll failed: send=%t patch=%+v entries=%d", clearSend, clearPatch, len(capped.entries))
	}
	var hiddenClear webHostState
	hiddenClear.planSync([]platform.HostSpec{
		{ID: "h-hidden", Kind: platform.HostWebView, Rect: platform.Rect{W: 10, H: 10}, Clip: platform.Rect{W: 10, H: 10}, Mode: platform.HostLive},
	}, false, 0)
	hiddenPatch, hiddenSend := hiddenClear.takeClearAll(0)
	if !hiddenSend || !hiddenPatch.clearAll || hiddenPatch.windowVisible || len(hiddenClear.entries) != 0 {
		t.Fatalf("hidden takeClearAll failed: send=%t patch=%+v entries=%d", hiddenSend, hiddenPatch, len(hiddenClear.entries))
	}
}

func TestWebHostStateRecoveryEpoch(t *testing.T) {
	var s webHostState
	spec := []platform.HostSpec{
		{ID: "v1", Kind: platform.HostWebView, Rect: platform.Rect{W: 80, H: 60}, Clip: platform.Rect{W: 80, H: 60}, Mode: platform.HostLive},
	}

	// Empty state updates recoveryEpoch before early return so no epoch is lost without hosts.
	if _, send, _ := s.planSync(nil, true, 2); send || s.recoveryEpoch != 2 || !s.hasWinVis {
		t.Fatalf("empty planSync epoch update failed: send=%t epoch=%d hasWinVis=%t", send, s.recoveryEpoch, s.hasWinVis)
	}
	if _, send := s.setWindowVisible(false, 3); send || s.recoveryEpoch != 3 || s.windowVisible {
		t.Fatalf("empty setWindowVisible epoch update failed: send=%t epoch=%d vis=%t", send, s.recoveryEpoch, s.windowVisible)
	}
	if _, send := s.takeClearAll(4); send || s.recoveryEpoch != 4 {
		t.Fatalf("empty takeClearAll epoch update failed: send=%t epoch=%d", send, s.recoveryEpoch)
	}

	// Mounting host carries current recoveryEpoch.
	patch, send, _ := s.planSync(spec, false, 4)
	if !send || patch.windowVisible || patch.recoveryEpoch != 4 || len(patch.upserts) != 1 {
		t.Fatalf("initial epoch planSync failed: send=%t patch=%+v", send, patch)
	}

	// Same (windowVisible, recoveryEpoch) deduplicates; epoch-only change emits lightweight patch.
	if _, send := s.setWindowVisible(false, 4); send {
		t.Fatal("same (windowVisible, recoveryEpoch) must be no-op")
	}
	patch, send = s.setWindowVisible(false, 5)
	if !send || patch.windowVisible || patch.recoveryEpoch != 5 || len(patch.upserts) != 0 || len(patch.removes) != 0 {
		t.Fatalf("epoch-only setWindowVisible failed: send=%t patch=%+v", send, patch)
	}
	if _, send := s.setWindowVisible(false, 5); send {
		t.Fatal("repeated (false, 5) must be deduplicated")
	}

	// planSync with unchanged specs and windowVisible but newer recoveryEpoch emits lightweight patch.
	patch, send, _ = s.planSync(spec, false, 6)
	if !send || patch.windowVisible || patch.recoveryEpoch != 6 || len(patch.upserts) != 0 || len(patch.removes) != 0 {
		t.Fatalf("epoch-only planSync failed: send=%t patch=%+v", send, patch)
	}

	// takeClearAll echoes the latest recoveryEpoch.
	clearPatch, clearSend := s.takeClearAll(7)
	if !clearSend || !clearPatch.clearAll || clearPatch.windowVisible || clearPatch.recoveryEpoch != 7 {
		t.Fatalf("takeClearAll epoch echo failed: send=%t patch=%+v", clearSend, clearPatch)
	}
}

func TestWebHostStateCommandsAndInboundEvents(t *testing.T) {
	var s webHostState
	s.planSync([]platform.HostSpec{
		{ID: "v1", Kind: platform.HostWebView, Rect: platform.Rect{W: 100, H: 100}, Clip: platform.Rect{W: 100, H: 100}, Mode: platform.HostLive},
		{ID: "rej", Kind: platform.HostWebView, Config: platform.WebViewConfig{Ephemeral: true}},
	}, true, 0)

	// Missing and rejected targets.
	if _, _, err := s.resolveNavigateTarget("missing"); !errors.Is(err, errWebViewNotFound) {
		t.Fatalf("missing nav err = %v", err)
	}
	if _, _, err := s.resolveNavigateTarget("rej"); !errors.Is(err, platform.ErrUnsupported) {
		t.Fatalf("rejected nav err = %v", err)
	}
	if _, err := s.planPostMessage("missing", "hi"); !errors.Is(err, errWebViewNotFound) {
		t.Fatalf("missing post err = %v", err)
	}
	if _, err := s.planPostMessage("rej", "hi"); !errors.Is(err, platform.ErrUnsupported) {
		t.Fatalf("rejected post err = %v", err)
	}
	if _, err := s.planPostMessage("v1", "hi"); !errors.Is(err, errWebViewNoOrigin) {
		t.Fatalf("no-origin post err = %v", err)
	}

	// Commit navigate and validate message limits.
	entry, gen, err := s.resolveNavigateTarget("v1")
	if err != nil {
		t.Fatal(err)
	}
	navCmd, err := s.commitNavigate("v1", entry, gen, "http://127.0.0.1:8080/child.html", "http://127.0.0.1:8080")
	if err != nil || navCmd.cmd != "navigate" || navCmd.targetOrigin != "http://127.0.0.1:8080" {
		t.Fatalf("commitNavigate = (%+v, %v)", navCmd, err)
	}
	if _, err := s.commitNavigate("v1", entry, gen+1, "http://127.0.0.1:8080/stale", "http://127.0.0.1:8080"); !errors.Is(err, platform.ErrCanceled) {
		t.Fatalf("stale commitNavigate err = %v, want ErrCanceled", err)
	}
	if _, err := s.planPostMessage("v1", string([]byte{0xff})); !errors.Is(err, errWebViewMessageInvalid) {
		t.Fatalf("invalid utf8 post err = %v", err)
	}
	if _, err := s.planPostMessage("v1", strings.Repeat("a", MaxWebViewMessageBytes+1)); !errors.Is(err, errWebViewMessageTooLarge) {
		t.Fatalf("oversized post err = %v", err)
	}
	// Oversized payload with trailing invalid UTF-8 must report size error first (O(1) length check).
	if _, err := s.planPostMessage("v1", strings.Repeat("a", MaxWebViewMessageBytes)+"\xff"); !errors.Is(err, errWebViewMessageTooLarge) {
		t.Fatalf("oversized+invalid utf8 post err = %v, want errWebViewMessageTooLarge", err)
	}
	postCmd, err := s.planPostMessage("v1", "ping")
	if err != nil || postCmd.cmd != "postMessage" || postCmd.targetOrigin != "http://127.0.0.1:8080" || postCmd.data != "ping" {
		t.Fatalf("planPostMessage = (%+v, %v)", postCmd, err)
	}

	// Inbound event guards including about: and control characters.
	if _, _, ok := s.resolveInboundEvent(webHostWireEvent{hostID: "", gen: gen, kind: platform.WebViewEventFocusIn}); ok {
		t.Fatal("empty id must be rejected")
	}
	if _, _, ok := s.resolveInboundEvent(webHostWireEvent{hostID: "v1", gen: gen + 1, kind: platform.WebViewEventFocusIn}); ok {
		t.Fatal("stale gen must be rejected")
	}
	if _, _, ok := s.resolveInboundEvent(webHostWireEvent{hostID: "rej", gen: s.entries["rej"].gen, kind: platform.WebViewEventFocusIn}); ok {
		t.Fatal("rejected host event must be rejected")
	}
	if _, _, ok := s.resolveInboundEvent(webHostWireEvent{hostID: "v1", gen: gen, kind: platform.WebViewEventLoad, url: strings.Repeat("a", MaxWebViewURLBytes+1)}); ok {
		t.Fatal("oversized load url must be rejected")
	}
	for _, badLoad := range []string{"", "about:blank", "ABOUT:BLANK", "http://127.0.0.1:8080/\nfoo"} {
		if _, _, ok := s.resolveInboundEvent(webHostWireEvent{hostID: "v1", gen: gen, kind: platform.WebViewEventLoad, url: badLoad}); ok {
			t.Fatalf("bad load url %q must be rejected", badLoad)
		}
	}
	if _, ev, ok := s.resolveInboundEvent(webHostWireEvent{hostID: "v1", gen: gen, kind: platform.WebViewEventLoad, url: "http://127.0.0.1:8080/child.html"}); !ok || ev.Kind != platform.WebViewEventLoad {
		t.Fatalf("valid load rejected: ok=%t ev=%+v", ok, ev)
	}
	if _, _, ok := s.resolveInboundEvent(webHostWireEvent{hostID: "v1", gen: gen, kind: platform.WebViewEventMessage, origin: "null", data: "x"}); ok {
		t.Fatal("null origin must be rejected")
	}
	if _, _, ok := s.resolveInboundEvent(webHostWireEvent{hostID: "v1", gen: gen, kind: platform.WebViewEventMessage, origin: "http://evil.example", data: "x"}); ok {
		t.Fatal("mismatched origin must be rejected")
	}
	if _, _, ok := s.resolveInboundEvent(webHostWireEvent{hostID: "v1", gen: gen, kind: platform.WebViewEventMessage, origin: "http://127.0.0.1:8080", data: strings.Repeat("b", MaxWebViewMessageBytes+1)}); ok {
		t.Fatal("oversized message must be rejected")
	}
	if id, ev, ok := s.resolveInboundEvent(webHostWireEvent{hostID: "v1", gen: gen, kind: platform.WebViewEventMessage, origin: "http://127.0.0.1:8080", data: "pong"}); !ok || id != "v1" || ev.Data != "pong" || ev.Origin != "http://127.0.0.1:8080" {
		t.Fatalf("valid message rejected: ok=%t id=%q ev=%+v", ok, id, ev)
	}
	if _, _, ok := s.resolveInboundEvent(webHostWireEvent{hostID: "v1", gen: gen, kind: platform.WebViewEventFocusOut, delta: 2}); ok {
		t.Fatal("invalid delta must be rejected")
	}
	if _, ev, ok := s.resolveInboundEvent(webHostWireEvent{hostID: "v1", gen: gen, kind: platform.WebViewEventFocusOut, delta: -1}); !ok || ev.Delta != -1 {
		t.Fatalf("valid focusOut rejected: ok=%t ev=%+v", ok, ev)
	}
	if _, _, ok := s.resolveInboundEvent(webHostWireEvent{hostID: "v1", gen: gen, kind: platform.WebViewEventEval}); ok {
		t.Fatal("unsupported event kind must be rejected")
	}

	// Close emits close cmd once and subsequent close is idempotent.
	if cmd, send := s.planClose("v1"); !send || cmd.cmd != "close" || cmd.gen != gen {
		t.Fatalf("planClose(v1) = (%+v, %t)", cmd, send)
	}
	if _, send := s.planClose("v1"); send {
		t.Fatal("second planClose(v1) must be no-op")
	}
	if _, send := s.planClose("rej"); send {
		t.Fatal("planClose(rej) must not emit DOM close")
	}
	if len(s.entries) != 0 {
		t.Fatalf("expected empty entries, got %d", len(s.entries))
	}

	// Generation exhaustion guard must not emit removes before allocGen fails.
	var exh webHostState
	exh.nextGen = maxSafeJSInt
	if _, ok := exh.allocGen(); ok {
		t.Fatal("expected allocGen failure at maxSafeJSInt")
	}
	exh.syncSeq = maxSafeJSInt
	if _, ok := exh.allocSyncSeq(); ok {
		t.Fatal("expected allocSyncSeq failure at maxSafeJSInt")
	}
	if _, send := exh.setWindowVisible(false, 0); send {
		t.Fatal("empty setWindowVisible should not send")
	}
	exh.nextGen = 0
	exh.entries = map[string]*webHostEntry{"a": {id: "a", gen: 1, hasWire: true, mode: platform.HostLive, rect: platform.Rect{W: 10, H: 10}, clip: platform.Rect{W: 10, H: 10}}}
	if _, send := exh.setWindowVisible(true, 0); send {
		t.Fatal("syncSeq exhausted setWindowVisible should not send")
	}
	if _, send := exh.takeClearAll(0); send {
		t.Fatal("syncSeq exhausted takeClearAll should not send")
	}
	exh.nextGen = maxSafeJSInt
	if _, send, _ := exh.planSync([]platform.HostSpec{{ID: "b", Kind: platform.HostWebView}}, true, 0); send {
		t.Fatal("gen exhausted createEntry should not send")
	}
	exh.entries = map[string]*webHostEntry{"a": {id: "a", gen: 1, hasWire: true, mode: platform.HostLive, rect: platform.Rect{W: 10, H: 10}, clip: platform.Rect{W: 10, H: 10}}}
	if patch, send, _ := exh.planSync([]platform.HostSpec{{ID: "a", Kind: platform.HostWebView, Config: platform.WebViewConfig{Ephemeral: true}}}, true, 0); send || len(patch.removes) != 0 {
		t.Fatalf("gen exhausted updateExistingEntry must not emit removes: send=%t patch=%+v", send, patch)
	}
}
