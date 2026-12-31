package nativedeps

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

func isHexSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, r := range s {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
			return false
		}
	}
	return true
}

func TestManifestIntegrity(t *testing.T) {
	all := All()
	if len(all) == 0 {
		t.Fatal("catalog is empty")
	}
	seenKeys := make(map[string]bool)
	for _, p := range all {
		key := p.Component + "@" + p.Target
		if seenKeys[key] {
			t.Fatalf("duplicate catalog entry %s", key)
		}
		seenKeys[key] = true
		if _, err := NormalizeTarget(p.Target); err != nil {
			t.Errorf("%s: invalid target: %v", key, err)
		}
		if !isHexSHA256(p.Archive.SHA256) {
			t.Errorf("%s: invalid archive sha256 %q", key, p.Archive.SHA256)
		}
		if !isHexSHA256(p.PrimarySHA256) {
			t.Errorf("%s: invalid primary sha256 %q", key, p.PrimarySHA256)
		}
		if !strings.HasPrefix(p.Archive.URL, "https://") {
			t.Errorf("%s: archive URL not https: %q", key, p.Archive.URL)
		}
		if p.Archive.Size <= 0 {
			t.Errorf("%s: archive Size must be positive, got %d", key, p.Archive.Size)
		}
		var sawPrimary bool
		seenPaths := make(map[string]bool)
		for _, f := range p.Files {
			if seenPaths[f.Path] {
				t.Errorf("%s: duplicate file path %q", key, f.Path)
			}
			seenPaths[f.Path] = true
			if f.Path == "" || strings.HasPrefix(f.Path, "/") || strings.Contains(f.Path, "..") || strings.Contains(f.Path, "\\") {
				t.Errorf("%s: invalid file path %q", key, f.Path)
			}
			if !isHexSHA256(f.SHA256) {
				t.Errorf("%s file %q: invalid sha256 %q", key, f.Path, f.SHA256)
			}
			if f.Size <= 0 {
				t.Errorf("%s file %q: Size must be positive, got %d", key, f.Path, f.Size)
			}
			sources := 0
			if f.ArchivePath != "" {
				sources++
				if strings.HasPrefix(f.ArchivePath, "/") || strings.Contains(f.ArchivePath, "..") || strings.Contains(f.ArchivePath, "\\") {
					t.Errorf("%s file %q: invalid archive path %q", key, f.Path, f.ArchivePath)
				}
			}
			if f.DownloadURL != "" {
				sources++
				if !strings.HasPrefix(f.DownloadURL, "https://") {
					t.Errorf("%s file %q: non-https URL %q", key, f.Path, f.DownloadURL)
				}
			}
			if f.Content != "" {
				sources++
				if int64(len(f.Content)) != f.Size {
					t.Errorf("%s file %q: content size = %d, want %d", key, f.Path, len(f.Content), f.Size)
				}
				sum := sha256.Sum256([]byte(f.Content))
				if got := hex.EncodeToString(sum[:]); got != f.SHA256 {
					t.Errorf("%s file %q: content sha256 mismatch: got %s, want %s", key, f.Path, got, f.SHA256)
				}
			}
			if sources != 1 {
				t.Errorf("%s file %q: expected exactly 1 source (ArchivePath/DownloadURL/Content), got %d", key, f.Path, sources)
			}
			if f.Path == p.PrimaryFile {
				sawPrimary = true
				if f.SHA256 != p.PrimarySHA256 {
					t.Errorf("%s: primary sha256 mismatch: file=%s, pkg=%s", key, f.SHA256, p.PrimarySHA256)
				}
			}
		}
		if !sawPrimary {
			t.Errorf("%s: primary file %q not listed in Files", key, p.PrimaryFile)
		}
	}
}

func TestVersionPinsMatchRuntimeLoaders(t *testing.T) {
	wgpuLoader, err := os.ReadFile("../gpu/wgpunative/loader.go")
	if err != nil {
		t.Fatal(err)
	}
	pin := regexp.MustCompile(`(?m)^const pinnedVersion uint32 = (0x[0-9a-f]+)\r?$`).FindSubmatch(wgpuLoader)
	if len(pin) != 2 {
		t.Fatal("wgpu loader pinnedVersion not found")
	}
	pkg, ok := Lookup(ComponentWGPU, "darwin/arm64")
	if !ok {
		t.Fatal("wgpu darwin/arm64 missing")
	}
	if pkg.Version != "v29.0.1.1" {
		t.Fatalf("unexpected wgpu version %q", pkg.Version)
	}
	// 0x1d000101 == v29.0.1.1
	if string(pin[1]) != "0x1d000101" {
		t.Fatalf("runtime wgpu loader pins %s, manifest expects 0x1d000101 (%s)", pin[1], pkg.Version)
	}

	akLoader, err := os.ReadFile("../platform/accesskit/loader.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"0.23.2", "+ambi.1"} {
		if !strings.Contains(string(akLoader), want) {
			t.Errorf("accesskit loader.go does not mention %q", want)
		}
	}
}

func TestNormalizeAndLookup(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want string
	}{
		{"darwin-arm64", "darwin/arm64"},
		{"darwin/arm64", "darwin/arm64"},
		{" linux-amd64 ", "linux/amd64"},
		{"linux/arm64", "linux/arm64"},
		{"windows-amd64", "windows/amd64"},
	} {
		got, err := NormalizeTarget(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("NormalizeTarget(%q) = (%q, %v), want %q", tc.in, got, err, tc.want)
		}
	}
	if _, err := NormalizeTarget("plan9/amd64"); err == nil {
		t.Error("expected error for unsupported target")
	}
	if pkgs, err := ForTarget("darwin-arm64"); err != nil || len(pkgs) != 1 || pkgs[0].Component != ComponentWGPU {
		t.Errorf("ForTarget(darwin-arm64) = (%+v, %v), want [wgpu]", pkgs, err)
	}
	for _, target := range Targets() {
		if pkg, ok := Lookup(ComponentWGPU, target); !ok || pkg.Optional {
			t.Errorf("Lookup(wgpu, %s) = (%+v, %v), want ok=true optional=false", target, pkg, ok)
		}
	}
	optWGPU := wgpuPackage("darwin/arm64", "a.zip", "0", 1, "lib/libwgpu_native.dylib", "libwgpu_native.dylib", "0", 1, "0", 1, "0", 1, true)
	if !optWGPU.Optional {
		t.Errorf("wgpuPackage(..., optional=true) did not set Optional=true")
	}
	if pkg, ok := Lookup(ComponentAccessKit, "darwin/arm64"); !ok || !pkg.Optional {
		t.Errorf("Lookup(accesskit, darwin/arm64) = (%+v, %v), want ok=true optional=true", pkg, ok)
	}
	for _, target := range []string{"linux-amd64", "linux-arm64"} {
		pkgs, err := ForTarget(target)
		if err != nil || len(pkgs) != 2 || pkgs[0].Component != ComponentWGPU || pkgs[1].Component != ComponentAccessKit {
			t.Errorf("ForTarget(%s) = (%+v, %v), want [wgpu accesskit]", target, pkgs, err)
		}
	}
	if pkgs, err := ForTarget("windows-amd64"); err != nil || len(pkgs) != 3 || pkgs[1].Component != ComponentAccessKit {
		t.Errorf("ForTarget(windows-amd64) = (%+v, %v), want 3 packages including accesskit", pkgs, err)
	}
}

func TestVerifyAndFindInstalled(t *testing.T) {
	root := t.TempDir()
	pkg, ok := Lookup(ComponentWebView2, "windows/amd64")
	if !ok {
		t.Fatal("missing webview2")
	}
	dir := InstallDir(root, pkg)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(root, "cmd", "app")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := FindInstalled(sub, ComponentWebView2, "windows/amd64", ""); got != "" {
		t.Fatalf("expected empty before file created, got %q", got)
	}
	loader := filepath.Join(dir, "WebView2Loader.dll")
	if err := os.WriteFile(loader, []byte("bad"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := FindInstalled(sub, ComponentWebView2, "windows/amd64", ""); got != loader {
		t.Fatalf("FindInstalled = %q, want %q", got, loader)
	}
	if err := VerifyDirectory(pkg, dir); err == nil {
		t.Fatal("expected VerifyDirectory error on mismatched digest")
	}
}

func TestMirrorURL(t *testing.T) {
	u, err := MirrorURL("https://example.com/a/b/foo.zip", "https://mirror.corp/deps/", "wgpu", "v29.0.1.1")
	if err != nil || u != "https://mirror.corp/deps/wgpu/v29.0.1.1/foo.zip" {
		t.Fatalf("MirrorURL = (%q, %v)", u, err)
	}
	if _, err := MirrorURL("https://example.com/a/foo.zip", "http://mirror.corp/deps", "wgpu", "v29.0.1.1"); err == nil {
		t.Fatal("expected rejection for insecure non-loopback HTTP mirror")
	}
	if u, err := MirrorURL("https://example.com/a/foo.zip", "http://127.0.0.1:8080/m", "wgpu", "v29.0.1.1"); err != nil || u != "http://127.0.0.1:8080/m/wgpu/v29.0.1.1/foo.zip" {
		t.Fatalf("loopback mirror failed: (%q, %v)", u, err)
	}
}

func TestRedactURLAndSanitizeError(t *testing.T) {
	cases := []struct {
		in   string
		want string
		bad  []string
	}{
		{
			in:   "https://alice:supersecret@mirror.corp/deps/wgpu.zip?token=tok123&v=1&X-Amz-Signature=sig999&api_key=key456&auth=abc&password=pw&secret=sec&hdnts=exp=123~hmac=deadbeef#fragsecret",
			want: "https://mirror.corp/deps/wgpu.zip",
			bad:  []string{"alice", "supersecret", "tok123", "sig999", "key456", "abc", "pw", "sec", "hdnts", "deadbeef", "v=1", "fragsecret"},
		},
		{
			in:   "https://ghp_onlyuser@mirror.corp/deps/a.zip?%74oken=encoded_secret&sig=123",
			want: "https://mirror.corp/deps/a.zip",
			bad:  []string{"ghp_onlyuser", "encoded_secret", "123", "sig"},
		},
		{
			in:   "http://user:pass@bad host/path?token=badtok&hdnts=cdn",
			want: "<invalid-url>",
			bad:  []string{"user", "pass", "bad host", "badtok", "hdnts", "cdn"},
		},
		{
			in:   "https://alice:pw?part#frag:badport@mirror.corp/deps",
			want: "<invalid-url>",
			bad:  []string{"alice", "pw", "part", "frag", "badport", "mirror.corp"},
		},
		{
			in:   "/relative/path?hdnts=secret_hmac&next=1#sec",
			want: "/relative/path",
			bad:  []string{"hdnts", "secret_hmac", "next", "sec"},
		},
		{
			in:   "/relative/redir?hdnts=secret%ZZ",
			want: "/relative/redir",
			bad:  []string{"hdnts", "secret", "%ZZ"},
		},
		{
			in:   "/rel%ZZ/redir?hdnts=secret",
			want: "<invalid-url>",
			bad:  []string{"hdnts", "secret", "%ZZ", "/rel", "/redir"},
		},
	}
	for _, tc := range cases {
		got := RedactURL(tc.in)
		if got != tc.want {
			t.Errorf("RedactURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
		for _, secret := range tc.bad {
			if strings.Contains(got, secret) {
				t.Errorf("RedactURL(%q) leaked %q in %q", tc.in, secret, got)
			}
		}
	}

	// MirrorURL error paths must never leak credentials or query params.
	badMirror := "http://bob:hunter2@insecure-mirror.corp/deps?token=t0k3n&secret=s3cr3t&hdnts=ak"
	_, err := MirrorURL("https://example.com/a.zip", badMirror, "wgpu", "v29.0.1.1")
	if err == nil {
		t.Fatal("expected MirrorURL error for insecure non-loopback mirror")
	}
	for _, secret := range []string{"bob", "hunter2", "t0k3n", "s3cr3t", "hdnts", "ak"} {
		if strings.Contains(err.Error(), secret) {
			t.Errorf("MirrorURL error leaked %q: %v", secret, err)
		}
	}

	// Malformed mirror URLs with unescaped delimiters or invalid ports must not leak creds/port fragments.
	malformedMirror := "https://alice:s3cr3t?x#y:badport@mirror.corp/deps"
	if _, merr := MirrorURL("https://example.com/a.zip", malformedMirror, "wgpu", "v29.0.1.1"); merr == nil {
		t.Fatal("expected MirrorURL error for malformed port/creds mirror")
	} else {
		for _, secret := range []string{"alice", "s3cr3t", "badport", "mirror.corp"} {
			if strings.Contains(merr.Error(), secret) {
				t.Errorf("malformed MirrorURL error leaked %q: %v", secret, merr)
			}
		}
		if !strings.Contains(merr.Error(), "<invalid-url>") {
			t.Errorf("malformed MirrorURL error missing <invalid-url>: %v", merr)
		}
	}

	// SanitizeError scrubs *url.Error, relative Location errors, and multi-layer wrapped errors while preserving errors.Is.
	raw := "https://u:p123@mirror.corp/deps/wgpu.zip?token=secret_tok&hdnts=ak_sig"
	sentinel := errors.New("dial tcp timeout")
	wrapped := fmt.Errorf("fetch %s: %w", raw, &url.Error{Op: "Get", URL: raw, Err: sentinel})
	sanitized := SanitizeError(wrapped, raw)
	if !errors.Is(sanitized, sentinel) {
		t.Fatalf("SanitizeError broke errors.Is unwrap: %v", sanitized)
	}
	var ue *url.Error
	if !errors.As(sanitized, &ue) {
		t.Fatalf("SanitizeError broke errors.As(*url.Error): %v", sanitized)
	}
	for _, secret := range []string{"u:", "p123", "secret_tok", "hdnts", "ak_sig"} {
		if strings.Contains(sanitized.Error(), secret) || strings.Contains(ue.URL, secret) {
			t.Errorf("SanitizeError leaked %q: err=%q ue.URL=%q", secret, sanitized.Error(), ue.URL)
		}
	}

	// Relative redirect Location parse errors inside *url.Error must emit a safe error classification.
	locErr := &url.Error{
		Op:  "Get",
		URL: "https://cdn.example/a.zip?hdnts=outer_tok",
		Err: fmt.Errorf(`failed to parse Location header "/redir?hdnts=inner_secret": invalid URL escape "%%ZZ"`),
	}
	locSan := SanitizeError(locErr)
	for _, secret := range []string{"hdnts", "outer_tok", "inner_secret", "/redir", "%ZZ"} {
		if strings.Contains(locSan.Error(), secret) {
			t.Errorf("Location sanitize leaked %q in %q", secret, locSan.Error())
		}
	}

	// Nested URL parse error must scrub both relative malformed URL and raw escape value.
	parseErr := &url.Error{
		Op:  "Get",
		URL: "https://u:p@cdn.example/a.zip?hdnts=outer",
		Err: &url.Error{Op: "parse", URL: "/rel%ZZ/redir?hdnts=nested", Err: url.EscapeError("%ZZ")},
	}
	parseSan := SanitizeError(parseErr)
	for _, secret := range []string{"u:", "hdnts", "outer", "nested", "%ZZ", "/rel", "/redir"} {
		if strings.Contains(parseSan.Error(), secret) {
			t.Errorf("nested parse sanitize leaked %q in %q", secret, parseSan.Error())
		}
	}
}

func TestVerifyDirectoryRejectsSymlinksAndSizeMismatch(t *testing.T) {
	payload := []byte("hello-world")
	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])
	pkg := Package{
		Component:     "wgpu",
		Target:        "linux/amd64",
		Version:       "v29.0.1.1",
		InstallSubdir: "wgpu/linux-amd64",
		PrimaryFile:   "sub/lib.so",
		PrimarySHA256: hexSum,
		Files: []File{
			{Path: "sub/lib.so", ArchivePath: "sub/lib.so", SHA256: hexSum, Size: int64(len(payload))},
		},
	}

	// Exact match succeeds.
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sub", "lib.so"), payload, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := VerifyDirectory(pkg, dir); err != nil {
		t.Fatalf("VerifyDirectory clean tree failed: %v", err)
	}

	// Size mismatch with wrong file size rejected.
	badSizePkg := pkg
	badSizePkg.Files = []File{{Path: "sub/lib.so", ArchivePath: "sub/lib.so", SHA256: hexSum, Size: int64(len(payload)) + 1}}
	if err := VerifyDirectory(badSizePkg, dir); err == nil || !strings.Contains(err.Error(), "size mismatch") {
		t.Fatalf("expected size mismatch error, got %v", err)
	}

	if runtime.GOOS == "windows" {
		return
	}

	// Symlink file pointing to a valid external copy must be rejected.
	outside := filepath.Join(t.TempDir(), "real.so")
	if err := os.WriteFile(outside, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	symFileDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(symFileDir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(symFileDir, "sub", "lib.so")); err != nil {
		t.Fatal(err)
	}
	if err := VerifyDirectory(pkg, symFileDir); err == nil || !strings.Contains(err.Error(), "symbolic link") {
		t.Fatalf("expected symlink file rejection, got %v", err)
	}

	// Symlink intermediate directory must be rejected.
	outsideSub := t.TempDir()
	if err := os.WriteFile(filepath.Join(outsideSub, "lib.so"), payload, 0o644); err != nil {
		t.Fatal(err)
	}
	symSubDir := t.TempDir()
	if err := os.Symlink(outsideSub, filepath.Join(symSubDir, "sub")); err != nil {
		t.Fatal(err)
	}
	if err := VerifyDirectory(pkg, symSubDir); err == nil || !strings.Contains(err.Error(), "symbolic link") {
		t.Fatalf("expected symlink subdir rejection, got %v", err)
	}

	// Symlink root dir must be rejected.
	symRoot := filepath.Join(t.TempDir(), "link-root")
	if err := os.Symlink(dir, symRoot); err != nil {
		t.Fatal(err)
	}
	if err := VerifyDirectory(pkg, symRoot); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("expected symlink root rejection, got %v", err)
	}
}

func TestVerifyFileExactRejectsDirectoryAndAcceptsRegularSymlink(t *testing.T) {
	dir := t.TempDir()
	payload := []byte("verified-bytes")
	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])

	if err := VerifyFileExact(dir, hexSum, int64(len(payload))); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("directory error = %v, want not a regular file", err)
	}

	filePath := filepath.Join(dir, "ok.bin")
	if err := os.WriteFile(filePath, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := VerifyFileExact(filePath, hexSum, int64(len(payload))); err != nil {
		t.Fatalf("regular file VerifyFileExact failed: %v", err)
	}
	if err := VerifyFileExact(filePath, hexSum, int64(len(payload))+1); err == nil || !strings.Contains(err.Error(), "size mismatch") {
		t.Fatalf("size mismatch error = %v, want size mismatch", err)
	}

	if runtime.GOOS == "windows" {
		return
	}
	linkPath := filepath.Join(dir, "ok.link")
	if err := os.Symlink(filePath, linkPath); err != nil {
		t.Fatal(err)
	}
	if err := VerifyFileExact(linkPath, hexSum, int64(len(payload))); err != nil {
		t.Fatalf("symlink to regular file VerifyFileExact failed: %v", err)
	}
}

func TestRedactInlineHTTPURLsCaseInsensitiveAndUTF8(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
		bad  []string
	}{
		{
			name: "mixed_case_scheme",
			in:   "fetch HtTpS://alice:pw@mirror.example/pkg.zip?token=sec#frag failed",
			want: "fetch https://mirror.example/pkg.zip failed",
			bad:  []string{"alice", "pw", "token", "sec", "frag"},
		},
		{
			name: "leading_expanding_utf8_char",
			in:   "İ HTTPS://u:p@h.example/x?k=1 done",
			want: "İ https://h.example/x done",
			bad:  []string{"u:p", "k=1"},
		},
		{
			name: "uppercase_without_credentials_no_loop",
			in:   "see HTTPS://host.example/path",
			want: "see https://host.example/path",
		},
		{
			name: "nested_and_multiple_urls",
			in:   "outer https://a.example/x?next=HTTP://u1:p1@b.example/y?k=2 and HtTp://u2:p2@c.example/z?t=3",
			want: "outer https://a.example/x and http://c.example/z",
			bad:  []string{"u1", "p1", "k=2", "u2", "p2", "t=3"},
		},
		{
			name: "nested_same_scheme_in_path",
			in:   "HTTPS://outer.example/https://alice:secret@inner.example/x",
			want: "https://outer.example/https://inner.example/x",
			bad:  []string{"alice", "secret"},
		},
		{
			name: "nested_same_scheme_in_query",
			in:   "HTTPS://outer.example/?k=1/https://alice:secret@inner.example/x",
			want: "https://outer.example/",
			bad:  []string{"alice", "secret", "k=1"},
		},
		{
			name: "shortened_url_adjacent_to_next_url",
			in:   "a https://u:p@ https://alice:secret@inner.example/x",
			want: "a https: https://inner.example/x",
			bad:  []string{"u:p", "alice", "secret"},
		},
		{
			name: "shortened_query_before_delimiter_and_url",
			in:   "https://?tok=1)https://alice:secret@inner.example/x",
			want: "https:)https://inner.example/x",
			bad:  []string{"tok=1", "alice", "secret"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := redactInlineHTTPURLs(tc.in)
			if got != tc.want {
				t.Fatalf("redactInlineHTTPURLs(%q) = %q, want %q", tc.in, got, tc.want)
			}
			for _, secret := range tc.bad {
				if strings.Contains(got, secret) {
					t.Fatalf("leaked %q in %q", secret, got)
				}
			}
		})
	}
}
