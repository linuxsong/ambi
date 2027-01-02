package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/nativedeps"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func newTestHTTPClient(h http.Handler) *http.Client {
	return &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			resp := rec.Result()
			// Populate ContentLength as net/http client expects when Content-Length header is present.
			if cl := resp.Header.Get("Content-Length"); cl != "" {
				fmt.Sscanf(cl, "%d", &resp.ContentLength)
			}
			resp.Request = req
			return resp, nil
		}),
		CheckRedirect: defaultHTTPClient().CheckRedirect,
	}
}

func sha256Hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func makeLargeDummyBytes(size int, seed byte) []byte {
	out := make([]byte, size)
	// Linear congruential pattern so deflate cannot collapse the payload.
	x := uint32(seed)*1664525 + 1013904223
	for i := range out {
		x = x*1664525 + 1013904223
		out[i] = byte(x >> 24)
	}
	return out
}

func buildTestZip(t *testing.T, entries map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func buildTestTarGz(t *testing.T, entries map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	for name, data := range entries {
		if err := tw.WriteHeader(&tar.Header{
			Name: name,
			Mode: 0o644,
			Size: int64(len(data)),
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type rangeServerSpy struct {
	mu            sync.Mutex
	data          []byte
	etag          string
	rejectHead    bool
	rangeMode     string // "normal", "501", "200", "etag-flip"
	requests      int
	bytesSent     int64
	rangeHeaders  []string
	sawSuffixByte bool
}

func (s *rangeServerSpy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests++
	if r.Method == http.MethodHead && s.rejectHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	rangeHdr := r.Header.Get("Range")
	if rangeHdr != "" {
		s.rangeHeaders = append(s.rangeHeaders, rangeHdr)
		if strings.HasPrefix(rangeHdr, "bytes=-") {
			s.sawSuffixByte = true
			http.Error(w, "negative suffix range unsupported", http.StatusNotImplemented)
			return
		}
		if s.rangeMode == "501" {
			http.Error(w, "range disabled", http.StatusNotImplemented)
			return
		}
		if s.rangeMode == "etag-flip" && s.requests >= 3 {
			s.etag = `"v2"`
		}
		if s.rangeMode != "200" {
			spec := strings.TrimPrefix(rangeHdr, "bytes=")
			parts := strings.SplitN(spec, "-", 2)
			var start, end int64
			fmt.Sscanf(parts[0], "%d", &start)
			fmt.Sscanf(parts[1], "%d", &end)
			if start < 0 || end >= int64(len(s.data)) || end < start {
				w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
				return
			}
			if s.etag != "" {
				w.Header().Set("ETag", s.etag)
			}
			chunk := s.data[start : end+1]
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(s.data)))
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(chunk)))
			w.WriteHeader(http.StatusPartialContent)
			if r.Method != http.MethodHead {
				w.Write(chunk)
				s.bytesSent += int64(len(chunk))
			}
			return
		}
	}
	if s.etag != "" {
		w.Header().Set("ETag", s.etag)
	}
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(s.data)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		w.Write(s.data)
		s.bytesSent += int64(len(s.data))
	}
}

func TestHTTPRangeZipOnDemandAndClosedRanges(t *testing.T) {
	// Include a huge incompressible payload for another platform so we prove
	// the selective Range reader fetches only a tiny fraction of the archive.
	otherPlatformPayload := makeLargeDummyBytes(1600*1024, 7)
	dylibBytes := []byte("macho-dylib-payload-for-accesskit")
	mitBytes := []byte("MIT license text")
	zipBytes := buildTestZip(t, map[string][]byte{
		"pkg/lib/windows/x86_64/other.dll":  otherPlatformPayload,
		"pkg/lib/macos/arm64/libtest.dylib": dylibBytes,
		"pkg/LICENSE-MIT":                   mitBytes,
	})

	spy := &rangeServerSpy{data: zipBytes, etag: `"v1"`, rangeMode: "normal"}
	client := newTestHTTPClient(spy)

	root := t.TempDir()
	pkg := nativedeps.Package{
		Component:     "accesskit",
		Target:        "darwin/arm64",
		Version:       "0.23.2",
		InstallSubdir: "accesskit/darwin-arm64",
		PrimaryFile:   "libtest.dylib",
		PrimarySHA256: sha256Hex(dylibBytes),
		Archive: nativedeps.Source{
			URL:    "https://range.test/accesskit.zip",
			SHA256: sha256Hex(zipBytes),
			Size:   int64(len(zipBytes)),
			Format: nativedeps.FormatZip,
		},
		Files: []nativedeps.File{
			{Path: "libtest.dylib", ArchivePath: "pkg/lib/macos/arm64/libtest.dylib", SHA256: sha256Hex(dylibBytes), Executable: true},
			{Path: "LICENSE-MIT", ArchivePath: "pkg/LICENSE-MIT", SHA256: sha256Hex(mitBytes)},
			{Path: "VERSION", Content: "0.23.2\n", SHA256: sha256Hex([]byte("0.23.2\n"))},
		},
	}

	var stdout bytes.Buffer
	cfg := managerConfig{RootDir: root, CacheDir: t.TempDir(), Stdout: &stdout, Stderr: io.Discard, HTTPClient: client}
	if err := cfg.installPackage(context.Background(), pkg); err != nil {
		t.Fatal(err)
	}
	if spy.sawSuffixByte {
		t.Fatal("sent unsupported suffix byte range (bytes=-N)")
	}
	if len(spy.rangeHeaders) == 0 {
		t.Fatal("expected HTTP Range requests, got none")
	}
	for _, hdr := range spy.rangeHeaders {
		if !strings.HasPrefix(hdr, "bytes=") || strings.HasPrefix(hdr, "bytes=-") {
			t.Errorf("unexpected Range header %q", hdr)
		}
	}
	if spy.bytesSent >= int64(len(zipBytes))/4 {
		t.Errorf("expected selective Range transfer << archive size: sent %d of %d bytes", spy.bytesSent, len(zipBytes))
	}
	if err := nativedeps.VerifyDirectory(pkg, nativedeps.InstallDir(root, pkg)); err != nil {
		t.Fatalf("installed dir verification failed: %v", err)
	}
}

func TestHTTPRangeCacheBoundaryAndSlowPath(t *testing.T) {
	// Total size = (maxRangeChunks + 3) * rangeChunkSize so we verify:
	// - exact cap chunk caching (0 evictions)
	// - cap+1 eviction
	// - read size == rangeChunkSize (fast path) vs rangeChunkSize+1 (slow path)
	totalChunks := maxRangeChunks + 3
	payload := makeLargeDummyBytes(totalChunks*rangeChunkSize+512, 13)
	spy := &rangeServerSpy{data: payload, etag: `"v1"`, rangeMode: "normal"}
	client := newTestHTTPClient(spy)

	ra, err := newHTTPRangeReaderAt(context.Background(), client, "https://range.test/blob.bin")
	if err != nil {
		t.Fatal(err)
	}

	buf := make([]byte, rangeChunkSize)
	// Fill cache to exact capacity (maxRangeChunks chunks): zero evictions.
	for i := range maxRangeChunks {
		n, err := ra.ReadAt(buf, int64(i)*rangeChunkSize)
		if err != nil || n != rangeChunkSize {
			t.Fatalf("chunk %d: n=%d err=%v", i, n, err)
		}
		if !bytes.Equal(buf, payload[i*rangeChunkSize:(i+1)*rangeChunkSize]) {
			t.Fatalf("chunk %d content mismatch", i)
		}
	}
	if ra.stats.CacheEvictions != 0 {
		t.Fatalf("at cap (%d): evictions = %d, want 0", maxRangeChunks, ra.stats.CacheEvictions)
	}
	// Re-read cached chunks: must all hit without HTTP requests.
	reqBefore := ra.stats.Requests
	for i := range maxRangeChunks {
		if _, err := ra.ReadAt(buf, int64(i)*rangeChunkSize); err != nil {
			t.Fatal(err)
		}
	}
	if ra.stats.Requests != reqBefore || ra.stats.CacheHits != maxRangeChunks {
		t.Fatalf("expected %d cache hits with 0 extra requests, got hits=%d requests=%d",
			maxRangeChunks, ra.stats.CacheHits, ra.stats.Requests-reqBefore)
	}

	// Read cap+1 chunk: must evict exactly one entry.
	if _, err := ra.ReadAt(buf, int64(maxRangeChunks)*rangeChunkSize); err != nil {
		t.Fatal(err)
	}
	if ra.stats.CacheEvictions != 1 {
		t.Fatalf("at cap+1: evictions = %d, want 1", ra.stats.CacheEvictions)
	}
	if ra.stats.SlowPathReads != 0 {
		t.Fatalf("chunk-sized reads triggered slow path unexpectedly: %d", ra.stats.SlowPathReads)
	}

	// Verify chunk 0 was evicted and re-fetches correctly.
	if n, err := ra.ReadAt(buf, 0); err != nil || n != rangeChunkSize || !bytes.Equal(buf, payload[:rangeChunkSize]) {
		t.Fatalf("re-read evicted chunk 0 failed: n=%d err=%v", n, err)
	}

	// Slow path: read rangeChunkSize + 1 bytes at once.
	bigBuf := make([]byte, rangeChunkSize+1)
	n, err := ra.ReadAt(bigBuf, 1234)
	if err != nil || n != len(bigBuf) {
		t.Fatalf("slow path ReadAt: n=%d err=%v", n, err)
	}
	if !bytes.Equal(bigBuf, payload[1234:1234+len(bigBuf)]) {
		t.Fatal("slow path data mismatch")
	}
	if ra.stats.SlowPathReads != 1 {
		t.Fatalf("slow path count = %d, want 1", ra.stats.SlowPathReads)
	}

	// Tail EOF check beyond archive end on both fast and slow paths.
	tailBuf := make([]byte, 1024)
	n, err = ra.ReadAt(tailBuf, int64(len(payload))-100)
	if n != 100 || err != io.EOF {
		t.Fatalf("tail ReadAt = (%d, %v), want (100, io.EOF)", n, err)
	}
	if !bytes.Equal(tailBuf[:100], payload[len(payload)-100:]) {
		t.Fatal("tail data mismatch")
	}
	bigTail := make([]byte, rangeChunkSize+50)
	n, err = ra.ReadAt(bigTail, int64(len(payload))-rangeChunkSize)
	if n != rangeChunkSize || err != io.EOF {
		t.Fatalf("slow path tail ReadAt = (%d, %v), want (%d, io.EOF)", n, err, rangeChunkSize)
	}
}

func TestHTTPRangeFallbacks(t *testing.T) {
	bin := []byte("library payload")
	zipBytes := buildTestZip(t, map[string][]byte{"lib/demo.dll": bin})
	pkg := nativedeps.Package{
		Component:     "wgpu",
		Target:        "windows/amd64",
		Version:       "v29.0.1.1",
		InstallSubdir: "wgpu/windows-amd64",
		PrimaryFile:   "demo.dll",
		PrimarySHA256: sha256Hex(bin),
		Archive: nativedeps.Source{
			URL:    "https://range.test/wgpu.zip",
			SHA256: sha256Hex(zipBytes),
			Format: nativedeps.FormatZip,
		},
		Files: []nativedeps.File{
			{Path: "demo.dll", ArchivePath: "lib/demo.dll", SHA256: sha256Hex(bin), Executable: true},
		},
	}

	for _, tc := range []struct {
		name       string
		rejectHead bool
		rangeMode  string
	}{
		{"range-501-fallback", false, "501"},
		{"range-200-ignored-fallback", false, "200"},
		{"head-405-uses-get-0-0", true, "normal"},
		{"etag-change-fallback", false, "etag-flip"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spy := &rangeServerSpy{
				data:       zipBytes,
				etag:       `"v1"`,
				rejectHead: tc.rejectHead,
				rangeMode:  tc.rangeMode,
			}
			root := t.TempDir()
			cache := t.TempDir()
			cfg := managerConfig{
				RootDir:    root,
				CacheDir:   cache,
				Stdout:     io.Discard,
				Stderr:     io.Discard,
				HTTPClient: newTestHTTPClient(spy),
			}
			if err := cfg.installPackage(context.Background(), pkg); err != nil {
				t.Fatalf("%s: installPackage failed: %v", tc.name, err)
			}
			if err := nativedeps.VerifyDirectory(pkg, nativedeps.InstallDir(root, pkg)); err != nil {
				t.Fatalf("%s: VerifyDirectory failed: %v", tc.name, err)
			}
		})
	}
}

func TestDigestMismatchZeroResidue(t *testing.T) {
	good := []byte("good payload")
	bad := []byte("tampered payload")
	badZip := buildTestZip(t, map[string][]byte{"lib/demo.so": bad})

	spy := &rangeServerSpy{data: badZip, etag: `"bad"`, rangeMode: "normal"}
	root := t.TempDir()
	cache := t.TempDir()
	pkg := nativedeps.Package{
		Component:     "wgpu",
		Target:        "linux/amd64",
		Version:       "v29.0.1.1",
		InstallSubdir: "wgpu/linux-amd64",
		PrimaryFile:   "demo.so",
		PrimarySHA256: sha256Hex(good),
		Archive: nativedeps.Source{
			URL:    "https://range.test/wgpu.zip",
			SHA256: sha256Hex(badZip),
			Format: nativedeps.FormatZip,
		},
		Files: []nativedeps.File{
			{Path: "demo.so", ArchivePath: "lib/demo.so", SHA256: sha256Hex(good), Executable: true},
		},
	}

	cfg := managerConfig{
		RootDir:    root,
		CacheDir:   cache,
		Stdout:     io.Discard,
		Stderr:     io.Discard,
		HTTPClient: newTestHTTPClient(spy),
	}
	if err := cfg.installPackage(context.Background(), pkg); err == nil {
		t.Fatal("expected SHA-256 mismatch error")
	}
	dest := filepath.Join(nativedeps.InstallDir(root, pkg), "demo.so")
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatalf("tampered binary left behind at %s: %v", dest, err)
	}
}

func TestInsecureHTTPRejectedAndRedirectChecked(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/redirect", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://insecure.example/payload.zip", http.StatusFound)
	})
	client := newTestHTTPClient(mux)
	cfg := managerConfig{RootDir: t.TempDir(), Stdout: io.Discard, Stderr: io.Discard, HTTPClient: client}
	if _, _, err := cfg.downloadToTempAndVerify(context.Background(), "https://mirror.test/redirect", sha256Hex([]byte("x"))); err == nil || !strings.Contains(err.Error(), "non-HTTPS") {
		t.Fatalf("expected non-HTTPS redirect rejection, got %v", err)
	}
}

func TestCLIRejectsPositionalArgumentsBeforeResolvingPackages(t *testing.T) {
	original := packageResolver
	t.Cleanup(func() { packageResolver = original })
	for _, args := range [][]string{
		{"list", "-json", "junk"},
		{"path", "-target", "linux/amd64", "accesskit"},
		{"verify", "linux-arm64"},
		{"download", "junk", "-offline"},
		{"install", "-force", "--", "junk"},
		{"help", "junk"},
	} {
		t.Run(args[0], func(t *testing.T) {
			packageResolver = func(target, components string) ([]nativedeps.Package, error) {
				t.Fatalf("resolved packages for invalid arguments %q", args)
				return nil, nil
			}
			var out bytes.Buffer
			err := runCLI(t.Context(), args, &out, io.Discard)
			if err == nil || !strings.Contains(err.Error(), "unexpected positional arguments") || out.Len() != 0 {
				t.Fatalf("runCLI(%q) = %v, stdout %q", args, err, out.String())
			}
		})
	}
}

func TestCLIMirrorTarGzDownloadOfflineFromVerifyPathList(t *testing.T) {
	soBytes := []byte("elf-so-payload")
	licBytes := []byte("apache-license")
	extraNotice := []byte("downloaded-notice")
	tarBytes := buildTestTarGz(t, map[string][]byte{
		"./libaccesskit.so": soBytes,
		"LICENSE-APACHE":    licBytes,
	})

	mirrorMux := http.NewServeMux()
	mirrorMux.HandleFunc("/accesskit/0.23.2+ambi.1/ak.tar.gz", func(w http.ResponseWriter, r *http.Request) {
		w.Write(tarBytes)
	})
	mirrorMux.HandleFunc("/accesskit/0.23.2+ambi.1/NOTICE.txt", func(w http.ResponseWriter, r *http.Request) {
		w.Write(extraNotice)
	})

	origClient := newHTTPClient
	newHTTPClient = func() *http.Client { return newTestHTTPClient(mirrorMux) }
	t.Cleanup(func() { newHTTPClient = origClient })

	testPkg := nativedeps.Package{
		Component:     "accesskit",
		Target:        "linux/amd64",
		Version:       "0.23.2+ambi.1",
		InstallSubdir: "accesskit/linux-amd64",
		PrimaryFile:   "libaccesskit.so",
		PrimarySHA256: sha256Hex(soBytes),
		Archive: nativedeps.Source{
			URL:    "https://upstream.invalid/releases/ak.tar.gz",
			SHA256: sha256Hex(tarBytes),
			Format: nativedeps.FormatTarGz,
		},
		Files: []nativedeps.File{
			{Path: "libaccesskit.so", ArchivePath: "libaccesskit.so", SHA256: sha256Hex(soBytes), Executable: true},
			{Path: "LICENSE-APACHE", ArchivePath: "LICENSE-APACHE", SHA256: sha256Hex(licBytes)},
			{Path: "NOTICE.txt", DownloadURL: "https://upstream.invalid/raw/NOTICE.txt", SHA256: sha256Hex(extraNotice)},
			{Path: "VERSION", Content: "0.23.2+ambi.1\n", SHA256: sha256Hex([]byte("0.23.2+ambi.1\n"))},
		},
	}

	origResolver := packageResolver
	packageResolver = func(targetSpec, compSpec string) ([]nativedeps.Package, error) {
		return []nativedeps.Package{testPkg}, nil
	}
	t.Cleanup(func() { packageResolver = origResolver })

	cacheDir := t.TempDir()
	t.Setenv("AMBI_DEPENDENCIES_CACHE", cacheDir)
	t.Setenv("AMBI_DEPENDENCIES_MIRROR", "https://mirror.test")

	// 1. Download offline bundle via mirror.
	downloadOut := t.TempDir()
	var stdout, stderr bytes.Buffer
	if err := runCLI(context.Background(), []string{"download", "-target", "linux-amd64", "-o", downloadOut}, &stdout, &stderr); err != nil {
		t.Fatalf("download failed: %v (stderr=%s)", err, stderr.String())
	}

	// 2. Offline install using -from pointing to downloaded mirror dir, with network disabled.
	t.Setenv("AMBI_DEPENDENCIES_MIRROR", "")
	newHTTPClient = func() *http.Client {
		return newTestHTTPClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "network disabled", http.StatusServiceUnavailable)
		}))
	}
	rootDir := t.TempDir()
	stdout.Reset()
	if err := runCLI(context.Background(), []string{"install", "-offline", "-target", "linux-amd64", "-from", downloadOut, "-dir", rootDir}, &stdout, &stderr); err != nil {
		t.Fatalf("offline install failed: %v", err)
	}

	// 3. verify, path, and list -json.
	stdout.Reset()
	if err := runCLI(context.Background(), []string{"verify", "-target", "linux-amd64", "-dir", rootDir}, &stdout, &stderr); err != nil {
		t.Fatalf("verify failed: %v", err)
	}
	stdout.Reset()
	if err := runCLI(context.Background(), []string{"path", "-target", "linux-amd64", "-components", "accesskit", "-dir", rootDir}, &stdout, &stderr); err != nil {
		t.Fatalf("path failed: %v", err)
	}
	wantPath := filepath.Join(nativedeps.InstallDir(rootDir, testPkg), "libaccesskit.so")
	if strings.TrimSpace(stdout.String()) != wantPath {
		t.Fatalf("path output = %q, want %q", strings.TrimSpace(stdout.String()), wantPath)
	}

	stdout.Reset()
	if err := runCLI(context.Background(), []string{"list", "-json", "-dir", rootDir}, &stdout, &stderr); err != nil {
		t.Fatalf("list -json failed: %v", err)
	}
	var listed []struct {
		Component string `json:"component"`
		Installed bool   `json:"installed"`
		Verified  bool   `json:"verified"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &listed); err != nil || len(listed) != 1 || !listed[0].Installed || !listed[0].Verified {
		t.Fatalf("list -json unexpected: %s (err=%v)", stdout.String(), err)
	}

	// 3b. Missing or tampered non-primary manifest file (e.g. LICENSE-APACHE) must fail
	// default path without printing a path to stdout, while path -verify=false still
	// succeeds, and restoring the file recovers path.
	licensePath := filepath.Join(nativedeps.InstallDir(rootDir, testPkg), "LICENSE-APACHE")
	origLicense, err := os.ReadFile(licensePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(licensePath); err != nil {
		t.Fatal(err)
	}
	var pathErrOut bytes.Buffer
	if err := runCLI(context.Background(), []string{"path", "-target", "linux-amd64", "-components", "accesskit", "-dir", rootDir}, &pathErrOut, &stderr); err == nil || !strings.Contains(err.Error(), "LICENSE-APACHE") {
		t.Fatalf("expected path failure mentioning LICENSE-APACHE when license missing, got err=%v", err)
	}
	if pathErrOut.Len() != 0 {
		t.Fatalf("expected empty stdout on path failure, got %q", pathErrOut.String())
	}
	stdout.Reset()
	if err := runCLI(context.Background(), []string{"path", "-verify=false", "-target", "linux-amd64", "-components", "accesskit", "-dir", rootDir}, &stdout, &stderr); err != nil {
		t.Fatalf("path -verify=false failed when license missing: %v", err)
	}
	if strings.TrimSpace(stdout.String()) != wantPath {
		t.Fatalf("path -verify=false output = %q, want %q", strings.TrimSpace(stdout.String()), wantPath)
	}
	if err := os.WriteFile(licensePath, []byte("tampered"), 0o644); err != nil {
		t.Fatal(err)
	}
	pathErrOut.Reset()
	if err := runCLI(context.Background(), []string{"path", "-target", "linux-amd64", "-components", "accesskit", "-dir", rootDir}, &pathErrOut, &stderr); err == nil || !strings.Contains(err.Error(), "LICENSE-APACHE") {
		t.Fatalf("expected path failure mentioning LICENSE-APACHE when license tampered, got err=%v", err)
	}
	if pathErrOut.Len() != 0 {
		t.Fatalf("expected empty stdout on tampered path failure, got %q", pathErrOut.String())
	}
	if err := os.WriteFile(licensePath, origLicense, 0o644); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	if err := runCLI(context.Background(), []string{"path", "-target", "linux-amd64", "-components", "accesskit", "-dir", rootDir}, &stdout, &stderr); err != nil {
		t.Fatalf("path failed after restoring license: %v", err)
	}
	if strings.TrimSpace(stdout.String()) != wantPath {
		t.Fatalf("path output after restoring license = %q, want %q", strings.TrimSpace(stdout.String()), wantPath)
	}

	// 4. Tamper with installed file: verify and path must fail.
	if err := os.WriteFile(wantPath, []byte("corrupted"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runCLI(context.Background(), []string{"verify", "-target", "linux-amd64", "-dir", rootDir}, &stdout, &stderr); err == nil {
		t.Fatal("expected verify failure on corrupted file")
	}
	if err := runCLI(context.Background(), []string{"path", "-target", "linux-amd64", "-components", "accesskit", "-dir", rootDir}, &stdout, &stderr); err == nil {
		t.Fatal("expected path verification failure on corrupted file")
	}
}

func TestUnsupportedHostTarget(t *testing.T) {
	original := hostTarget
	t.Cleanup(func() { hostTarget = original })
	t.Chdir(t.TempDir())
	t.Setenv("AMBI_DEPENDENCIES_CACHE", t.TempDir())
	for _, host := range []string{"freebsd/amd64", "linux/386"} {
		hostTarget = host
		for _, args := range [][]string{
			{"install", "-dry-run", "-offline"}, {"download", "-dry-run", "-offline"},
			{"verify"}, {"path"}, {"list"},
		} {
			var stdout bytes.Buffer
			err := runCLI(t.Context(), args, &stdout, io.Discard)
			if err == nil || !strings.Contains(err.Error(), "unsupported") || !strings.Contains(err.Error(), host) || stdout.Len() != 0 {
				t.Errorf("%v on %s: output %q, error %v, want unsupported host and no output", args, host, stdout.String(), err)
			}
		}
		var stdout bytes.Buffer
		err := runCLI(t.Context(), []string{"list", "-target", "linux-arm64"}, &stdout, io.Discard)
		if err != nil || !strings.Contains(stdout.String(), "linux/arm64") {
			t.Errorf("explicit target on %s: output %q, error %v", host, stdout.String(), err)
		}
	}
}

func TestResolvePackagesAndRootDir(t *testing.T) {
	allRequired, err := resolvePackages("all", "")
	if err != nil {
		t.Fatal(err)
	}
	// darwin/arm64 (wgpu), linux/amd64 (wgpu+accesskit), linux/arm64 (wgpu+accesskit), windows/amd64 (wgpu+accesskit+webview2) = 8
	if len(allRequired) != 8 {
		t.Fatalf("resolvePackages(all) returned %d packages, want 8", len(allRequired))
	}
	macDefault, err := resolvePackages("darwin-arm64", "")
	if err != nil || len(macDefault) != 1 || macDefault[0].Component != nativedeps.ComponentWGPU {
		t.Fatalf("default darwin-arm64 packages = (%+v, %v), want [wgpu]", macDefault, err)
	}
	macAK, err := resolvePackages("darwin-arm64", "accesskit")
	if err != nil || len(macAK) != 1 || !macAK[0].Optional || macAK[0].PrimaryFile != "libaccesskit.dylib" {
		t.Fatalf("explicit darwin accesskit failed: %+v, err=%v", macAK, err)
	}
	winAK, err := resolvePackages("windows-amd64", "accesskit")
	if err != nil || len(winAK) != 1 || winAK[0].PrimaryFile != "accesskit.dll" {
		t.Fatalf("explicit windows accesskit failed: %+v, err=%v", winAK, err)
	}
	if _, err := resolvePackages("linux-amd64", "webview2"); err == nil {
		t.Fatal("expected error for webview2 on linux-amd64")
	}
	if _, err := resolvePackages("darwin-arm64", "unknown"); err == nil {
		t.Fatal("expected error for unknown component")
	}

	root, err := resolveRootDir("")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("resolveRootDir(%q) missing go.mod: %v", root, err)
	}
}

func TestDownloadAndArchiveLimitsPreventExhaustion(t *testing.T) {
	t.Run("rejects_oversized_full_download_and_content_length_mismatch", func(t *testing.T) {
		good := []byte("exact-10-b")
		zipBytes := buildTestZip(t, map[string][]byte{"lib/demo.so": good})
		// Server ignores expected size and sends extra trailing payload without Content-Length.
		oversized := append(append([]byte(nil), zipBytes...), bytes.Repeat([]byte("A"), 1024)...)

		client := newTestHTTPClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodHead {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			// Return 200 OK (no Range) with oversized streaming body.
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(oversized)
		}))

		pkg := nativedeps.Package{
			Component:     "wgpu",
			Target:        "linux/amd64",
			Version:       "v29.0.1.1",
			InstallSubdir: "wgpu/linux-amd64",
			PrimaryFile:   "demo.so",
			PrimarySHA256: sha256Hex(good),
			Archive: nativedeps.Source{
				URL:    "https://limit.test/wgpu.zip",
				SHA256: sha256Hex(zipBytes),
				Size:   int64(len(zipBytes)),
				Format: nativedeps.FormatZip,
			},
			Files: []nativedeps.File{
				{Path: "demo.so", ArchivePath: "lib/demo.so", SHA256: sha256Hex(good), Size: int64(len(good))},
			},
		}
		cfg := managerConfig{RootDir: t.TempDir(), CacheDir: "", Stdout: io.Discard, Stderr: io.Discard, HTTPClient: client}
		err := cfg.installPackage(context.Background(), pkg)
		if err == nil || !errors.Is(err, errArchiveLimit) {
			t.Fatalf("expected errArchiveLimit for oversized stream, got %v", err)
		}

		// Mismatched Content-Length must fail fast.
		clClient := newTestHTTPClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodHead || r.Header.Get("Range") != "" {
				w.WriteHeader(http.StatusNotImplemented)
				return
			}
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(zipBytes)+500))
			w.WriteHeader(http.StatusOK)
		}))
		cfg.HTTPClient = clClient
		err = cfg.installPackage(context.Background(), pkg)
		if err == nil || !errors.Is(err, errArchiveLimit) {
			t.Fatalf("expected errArchiveLimit for Content-Length mismatch, got %v", err)
		}
	})

	t.Run("rejects_zip_member_size_mismatch_and_bomb", func(t *testing.T) {
		actualBomb := bytes.Repeat([]byte("Z"), 64*1024)
		zipBytes := buildTestZip(t, map[string][]byte{"lib/demo.so": actualBomb})

		pkg := nativedeps.Package{
			Component:     "wgpu",
			Target:        "linux/amd64",
			Version:       "v29.0.1.1",
			InstallSubdir: "wgpu/linux-amd64",
			PrimaryFile:   "demo.so",
			PrimarySHA256: sha256Hex(actualBomb),
			Archive: nativedeps.Source{
				URL:    "https://bomb.test/wgpu.zip",
				SHA256: sha256Hex(zipBytes),
				Size:   int64(len(zipBytes)),
				Format: nativedeps.FormatZip,
			},
			Files: []nativedeps.File{
				// Claimed pinned size is only 16 bytes, while member is 64 KiB.
				{Path: "demo.so", ArchivePath: "lib/demo.so", SHA256: sha256Hex(actualBomb), Size: 16},
			},
		}
		fromDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(fromDir, "wgpu.zip"), zipBytes, 0o644); err != nil {
			t.Fatal(err)
		}
		cfg := managerConfig{RootDir: t.TempDir(), FromPath: fromDir, DisableNet: true, Stdout: io.Discard, Stderr: io.Discard}
		err := cfg.installPackage(context.Background(), pkg)
		if err == nil || !errors.Is(err, errArchiveLimit) {
			t.Fatalf("expected errArchiveLimit for member size mismatch, got %v", err)
		}
	})

	t.Run("rejects_zip_and_targz_entry_count_cap_and_cap_plus_one", func(t *testing.T) {
		targetPayload := []byte("payload")
		buildZipWithEntries := func(n int) []byte {
			var buf bytes.Buffer
			zw := zip.NewWriter(&buf)
			w, _ := zw.Create("lib/demo.so")
			_, _ = w.Write(targetPayload)
			for i := 1; i < n; i++ {
				_, _ = zw.Create(fmt.Sprintf("extra/%d.txt", i))
			}
			_ = zw.Close()
			return buf.Bytes()
		}

		// Exact cap (maxArchiveEntries) succeeds.
		capZip := buildZipWithEntries(maxArchiveEntries)
		capRoot := t.TempDir()
		snapDir := t.TempDir()
		stageRoot, _ := os.OpenRoot(capRoot)
		defer stageRoot.Close()
		_ = snapDir
		capFile := filepath.Join(t.TempDir(), "cap.zip")
		_ = os.WriteFile(capFile, capZip, 0o644)
		f, _ := os.Open(capFile)
		files := []nativedeps.File{{Path: "demo.so", ArchivePath: "lib/demo.so", SHA256: sha256Hex(targetPayload), Size: int64(len(targetPayload))}}
		if err := extractArchiveFromHandle(f, int64(len(capZip)), nativedeps.FormatZip, files, stageRoot); err != nil {
			f.Close()
			t.Fatalf("exact cap (%d) zip failed: %v", maxArchiveEntries, err)
		}
		f.Close()

		// cap+1 must be rejected.
		overZip := buildZipWithEntries(maxArchiveEntries + 1)
		overFile := filepath.Join(t.TempDir(), "over.zip")
		_ = os.WriteFile(overFile, overZip, 0o644)
		f2, _ := os.Open(overFile)
		defer f2.Close()
		overRoot := t.TempDir()
		overStage, _ := os.OpenRoot(overRoot)
		defer overStage.Close()
		if err := extractArchiveFromHandle(f2, int64(len(overZip)), nativedeps.FormatZip, files, overStage); err == nil || !errors.Is(err, errArchiveLimit) {
			t.Fatalf("cap+1 (%d) zip err = %v, want errArchiveLimit", maxArchiveEntries+1, err)
		}

		// tar.gz with > maxArchiveEntries before target must also be rejected.
		var tgBuf bytes.Buffer
		gw := gzip.NewWriter(&tgBuf)
		tw := tar.NewWriter(gw)
		for i := range maxArchiveEntries + 1 {
			_ = tw.WriteHeader(&tar.Header{Name: fmt.Sprintf("extra/%d", i), Mode: 0o644, Size: 0})
		}
		_ = tw.WriteHeader(&tar.Header{Name: "lib/demo.so", Mode: 0o644, Size: int64(len(targetPayload))})
		_, _ = tw.Write(targetPayload)
		_ = tw.Close()
		_ = gw.Close()
		tgStageDir := t.TempDir()
		tgStage, _ := os.OpenRoot(tgStageDir)
		defer tgStage.Close()
		if err := extractTarGzMembers(bytes.NewReader(tgBuf.Bytes()), files, tgStage); err == nil || !errors.Is(err, errArchiveLimit) {
			t.Fatalf("cap+1 tar.gz err = %v, want errArchiveLimit", err)
		}
	})

	t.Run("operation_timeout_enforced", func(t *testing.T) {
		client := &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				select {
				case <-req.Context().Done():
					return nil, req.Context().Err()
				case <-time.After(500 * time.Millisecond):
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("late")), Request: req}, nil
				}
			}),
		}
		cfg := managerConfig{
			RootDir:    t.TempDir(),
			Stdout:     io.Discard,
			Stderr:     io.Discard,
			HTTPClient: client,
			Timeout:    25 * time.Millisecond,
		}
		pkg := nativedeps.Package{
			Component:     "wgpu",
			Target:        "linux/amd64",
			Version:       "v29.0.1.1",
			InstallSubdir: "wgpu/linux-amd64",
			PrimaryFile:   "demo.so",
			PrimarySHA256: sha256Hex([]byte("x")),
			Archive:       nativedeps.Source{URL: "https://slow.test/wgpu.tar.gz", SHA256: sha256Hex([]byte("x")), Size: 1, Format: nativedeps.FormatTarGz},
			Files:         []nativedeps.File{{Path: "demo.so", ArchivePath: "demo.so", SHA256: sha256Hex([]byte("x")), Size: 1}},
		}
		if err := cfg.installPackage(context.Background(), pkg); err == nil || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected deadline exceeded, got %v", err)
		}
	})
}

func TestRangeProtocolAndDirectoryBudgetRejection(t *testing.T) {
	payload := []byte("hello-range")
	zipBytes := buildTestZip(t, map[string][]byte{"lib/demo.so": payload})

	t.Run("missing_or_mismatched_content_range_on_206_hard_fails", func(t *testing.T) {
		for _, tc := range []struct {
			name          string
			contentRanges []string
			extraBody     bool
		}{
			{"missing_content_range", nil, false},
			{"duplicate_content_range", []string{fmt.Sprintf("bytes 0-%d/%d", len(zipBytes)-1, len(zipBytes)), fmt.Sprintf("bytes 0-0/%d", len(zipBytes))}, false},
			{"extra_spaces_after_unit", []string{fmt.Sprintf("bytes  0-%d/%d", len(zipBytes)-1, len(zipBytes))}, false},
			{"wrong_byte_span", []string{fmt.Sprintf("bytes 0-1/%d", len(zipBytes))}, false},
			{"wrong_total", []string{"bytes 0-0/999999"}, false},
			{"oversized_206_body", []string{fmt.Sprintf("bytes 0-%d/%d", len(zipBytes)-1, len(zipBytes))}, true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				fullCalled := false
				client := newTestHTTPClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method == http.MethodHead {
						w.Header().Set("Content-Length", fmt.Sprintf("%d", len(zipBytes)))
						w.WriteHeader(http.StatusOK)
						return
					}
					if r.Header.Get("Range") == "" {
						fullCalled = true
						w.WriteHeader(http.StatusOK)
						_, _ = w.Write(zipBytes)
						return
					}
					for _, cr := range tc.contentRanges {
						w.Header().Add("Content-Range", cr)
					}
					w.WriteHeader(http.StatusPartialContent)
					_, _ = w.Write(zipBytes)
					if tc.extraBody {
						_, _ = w.Write([]byte("extra"))
					}
				}))
				pkg := nativedeps.Package{
					Component:     "wgpu",
					Target:        "linux/amd64",
					Version:       "v29.0.1.1",
					InstallSubdir: "wgpu/linux-amd64",
					PrimaryFile:   "demo.so",
					PrimarySHA256: sha256Hex(payload),
					Archive:       nativedeps.Source{URL: "https://range.test/wgpu.zip", SHA256: sha256Hex(zipBytes), Size: int64(len(zipBytes)), Format: nativedeps.FormatZip},
					Files:         []nativedeps.File{{Path: "demo.so", ArchivePath: "lib/demo.so", SHA256: sha256Hex(payload), Size: int64(len(payload))}},
				}
				cfg := managerConfig{RootDir: t.TempDir(), Stdout: io.Discard, Stderr: io.Discard, HTTPClient: client}
				err := cfg.installPackage(context.Background(), pkg)
				if err == nil || !errors.Is(err, errRangeProtocol) {
					t.Fatalf("%s: expected errRangeProtocol, got %v", tc.name, err)
				}
				if fullCalled {
					t.Fatalf("%s: invalid 206 must hard-fail rather than falling back to full download", tc.name)
				}
			})
		}

		// Case-insensitive RFC 9110 "Bytes" unit must be accepted on HTTP 206.
		clientCase := newTestHTTPClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodHead {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			rng := strings.TrimPrefix(r.Header.Get("Range"), "bytes=")
			sStr, eStr, _ := strings.Cut(rng, "-")
			var start, end int
			_, _ = fmt.Sscanf(sStr, "%d", &start)
			_, _ = fmt.Sscanf(eStr, "%d", &end)
			if end >= len(zipBytes) {
				end = len(zipBytes) - 1
			}
			w.Header().Set("Content-Range", fmt.Sprintf("Bytes %d-%d/%d", start, end, len(zipBytes)))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(zipBytes[start : end+1])
		}))
		pkgCase := nativedeps.Package{
			Component:     "wgpu",
			Target:        "linux/amd64",
			Version:       "v29.0.1.1",
			InstallSubdir: "wgpu/linux-amd64",
			PrimaryFile:   "demo.so",
			PrimarySHA256: sha256Hex(payload),
			Archive:       nativedeps.Source{URL: "https://range.test/case.zip", SHA256: sha256Hex(zipBytes), Size: int64(len(zipBytes)), Format: nativedeps.FormatZip},
			Files:         []nativedeps.File{{Path: "demo.so", ArchivePath: "lib/demo.so", SHA256: sha256Hex(payload), Size: int64(len(payload))}},
		}
		cfgCase := managerConfig{RootDir: t.TempDir(), Stdout: io.Discard, Stderr: io.Discard, HTTPClient: clientCase}
		if err := cfgCase.installPackage(context.Background(), pkgCase); err != nil {
			t.Fatalf("RFC 9110 uppercase Bytes Content-Range rejected: %v", err)
		}

		// Full-archive GET returning 206 Partial Content instead of 200 OK must be rejected.
		client206Full := newTestHTTPClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-0/%d", len(zipBytes)))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(zipBytes[:1])
		}))
		cfg206 := managerConfig{RootDir: t.TempDir(), Stdout: io.Discard, Stderr: io.Discard, HTTPClient: client206Full}
		if err := cfg206.downloadPackage(context.Background(), pkgCase, t.TempDir()); err == nil || !strings.Contains(err.Error(), "HTTP 206") {
			t.Fatalf("expected full GET HTTP 206 rejection, got %v", err)
		}
	})

	t.Run("range_directory_scan_exceeding_budget_hard_fails", func(t *testing.T) {
		// Build a syntactically valid ZIP with a > 4 MiB Central Directory (8,500 entries
		// with ~520-byte names => >4.4 MiB CD, still <= maxArchiveEntries) so zip.NewReader
		// scans past maxZipDirectoryBytes and triggers errRangeBudgetExceeded.
		var bigCDBuf bytes.Buffer
		zw := zip.NewWriter(&bigCDBuf)
		longPad := strings.Repeat("x", 500)
		for i := range 8500 {
			_, err := zw.Create(fmt.Sprintf("dir/%05d-%s.txt", i, longPad))
			if err != nil {
				t.Fatal(err)
			}
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		bigCDZip := bigCDBuf.Bytes()
		spy := &rangeServerSpy{data: bigCDZip, etag: `"cd"`, rangeMode: "normal"}
		client := newTestHTTPClient(spy)

		_, _, err := openRemoteZip(context.Background(), client, "https://range.test/hugecd.zip", int64(len(bigCDZip)))
		if err == nil || !errors.Is(err, errRangeBudgetExceeded) {
			t.Fatalf("expected errRangeBudgetExceeded for oversized ZIP directory scan, got %v", err)
		}

		// Also verify entry count cap+1 on a compact ZIP with 10,001 short entries.
		var manyBuf bytes.Buffer
		zw2 := zip.NewWriter(&manyBuf)
		for i := range maxArchiveEntries + 1 {
			_, _ = zw2.Create(fmt.Sprintf("f/%d", i))
		}
		_ = zw2.Close()
		manyZip := manyBuf.Bytes()
		spy2 := &rangeServerSpy{data: manyZip, etag: `"many"`, rangeMode: "normal"}
		if _, _, err := openRemoteZip(context.Background(), newTestHTTPClient(spy2), "https://range.test/many.zip", int64(len(manyZip))); err == nil || !errors.Is(err, errRangeBudgetExceeded) {
			t.Fatalf("expected errRangeBudgetExceeded for >maxArchiveEntries remote ZIP, got %v", err)
		}
	})
}

func TestThirdPartySymlinkEscapeAndTOCTOUAndAtomicPublish(t *testing.T) {
	bin := []byte("native-lib-v2")
	oldBin := []byte("native-lib-v1-good")
	lic := []byte("MIT")

	makeZipFor := func(lib []byte) []byte {
		return buildTestZip(t, map[string][]byte{
			"lib/demo.so": lib,
			"LICENSE":     lic,
		})
	}
	makePkg := func(lib []byte, zipBytes []byte) nativedeps.Package {
		return nativedeps.Package{
			Component:     "wgpu",
			Target:        "linux/amd64",
			Version:       "v29.0.1.1",
			InstallSubdir: "wgpu/linux-amd64",
			PrimaryFile:   "demo.so",
			PrimarySHA256: sha256Hex(lib),
			Archive:       nativedeps.Source{URL: "https://pkg.test/wgpu.zip", SHA256: sha256Hex(zipBytes), Size: int64(len(zipBytes)), Format: nativedeps.FormatZip},
			Files: []nativedeps.File{
				{Path: "demo.so", ArchivePath: "lib/demo.so", SHA256: sha256Hex(lib), Size: int64(len(lib)), Executable: true},
				{Path: "include/LICENSE", ArchivePath: "LICENSE", SHA256: sha256Hex(lic), Size: int64(len(lic))},
			},
		}
	}

	if runtime.GOOS != "windows" {
		t.Run("rejects_symlink_dirs_under_third_party", func(t *testing.T) {
			zipBytes := makeZipFor(bin)
			pkg := makePkg(bin, zipBytes)
			fromDir := t.TempDir()
			_ = os.WriteFile(filepath.Join(fromDir, "wgpu.zip"), zipBytes, 0o644)

			// 1. third_party itself is a symlink pointing outside RootDir (even with valid files inside).
			outside := t.TempDir()
			outsideTarget := filepath.Join(outside, "wgpu", "linux-amd64")
			_ = os.MkdirAll(filepath.Join(outsideTarget, "include"), 0o755)
			_ = os.WriteFile(filepath.Join(outsideTarget, "demo.so"), bin, 0o755)
			_ = os.WriteFile(filepath.Join(outsideTarget, "include", "LICENSE"), lic, 0o644)

			root := t.TempDir()
			if err := os.Symlink(outside, filepath.Join(root, "third_party")); err != nil {
				t.Fatal(err)
			}
			cfg := managerConfig{RootDir: root, FromPath: fromDir, DisableNet: true, Stdout: io.Discard, Stderr: io.Discard}
			if err := cfg.installPackage(context.Background(), pkg); err == nil || !strings.Contains(err.Error(), "symlink") {
				t.Fatalf("expected symlink rejection when third_party is symlink, got %v", err)
			}

			// 2. third_party/wgpu/linux-amd64 is a symlink to outside empty dir: must never write outside.
			root2 := t.TempDir()
			outsideEmpty := t.TempDir()
			_ = os.MkdirAll(filepath.Join(root2, "third_party", "wgpu"), 0o755)
			if err := os.Symlink(outsideEmpty, filepath.Join(root2, "third_party", "wgpu", "linux-amd64")); err != nil {
				t.Fatal(err)
			}
			cfg2 := managerConfig{RootDir: root2, FromPath: fromDir, DisableNet: true, Force: true, Stdout: io.Discard, Stderr: io.Discard}
			if err := cfg2.installPackage(context.Background(), pkg); err == nil || !strings.Contains(err.Error(), "symlink") {
				t.Fatalf("expected symlink rejection on component target dir, got %v", err)
			}
			entries, _ := os.ReadDir(outsideEmpty)
			if len(entries) != 0 {
				t.Fatalf("symlink escape wrote files outside install root: %v", entries)
			}
		})
	}

	t.Run("snapshot_eliminates_toctou_after_verification", func(t *testing.T) {
		zipBytes := makeZipFor(bin)
		src := nativedeps.Source{URL: "https://pkg.test/wgpu.zip", SHA256: sha256Hex(zipBytes), Size: int64(len(zipBytes)), Format: nativedeps.FormatZip}
		fromDir := t.TempDir()
		archivePath := filepath.Join(fromDir, "wgpu.zip")
		_ = os.WriteFile(archivePath, zipBytes, 0o644)

		snapDir := t.TempDir()
		snapRoot, _ := os.OpenRoot(snapDir)
		defer snapRoot.Close()
		cfg := managerConfig{FromPath: fromDir}
		pkg := makePkg(bin, zipBytes)
		snapFile, snapSize, _, found, err := cfg.resolveLocalOrCachedSnapshot(pkg, src, snapRoot, "snap")
		if err != nil || !found {
			t.Fatalf("resolveLocalOrCachedSnapshot = (%v, %v)", found, err)
		}
		defer snapFile.Close()

		// Tamper the original archive on disk AFTER verification/snapshotting.
		if err := os.WriteFile(archivePath, []byte("evil-tampered-bytes"), 0o644); err != nil {
			t.Fatal(err)
		}

		// Extraction consumes the verified private snapshot handle and still succeeds cleanly.
		stageDir := t.TempDir()
		stageRoot, _ := os.OpenRoot(stageDir)
		defer stageRoot.Close()
		if err := extractArchiveFromHandle(snapFile, snapSize, nativedeps.FormatZip, pkg.Files, stageRoot); err != nil {
			t.Fatalf("snapshot extraction failed after source file was mutated: %v", err)
		}
		if err := nativedeps.VerifyRootDirectory(pkg, stageRoot); err != nil {
			t.Fatalf("snapshot extracted files failed verification: %v", err)
		}
	})

	t.Run("atomic_publish_preserves_previous_install_on_failure_and_cross_fs_verifies", func(t *testing.T) {
		root := t.TempDir()
		oldZip := makeZipFor(oldBin)
		oldPkg := makePkg(oldBin, oldZip)
		fromDir := t.TempDir()
		_ = os.WriteFile(filepath.Join(fromDir, "wgpu.zip"), oldZip, 0o644)
		cfg := managerConfig{RootDir: root, FromPath: fromDir, DisableNet: true, Stdout: io.Discard, Stderr: io.Discard}
		if err := cfg.installPackage(context.Background(), oldPkg); err != nil {
			t.Fatalf("initial install failed: %v", err)
		}

		// Simulate a second update whose staged directory fails verification before promotion.
		wsRoot, _ := os.OpenRoot(root)
		defer wsRoot.Close()
		compRoot, _ := ensureNoSymlinkRoot(wsRoot, "third_party/wgpu")
		defer compRoot.Close()
		badStageDir := t.TempDir()
		_ = os.WriteFile(filepath.Join(badStageDir, "demo.so"), []byte("corrupt-new"), 0o755)
		_ = os.MkdirAll(filepath.Join(badStageDir, "include"), 0o755)
		_ = os.WriteFile(filepath.Join(badStageDir, "include", "LICENSE"), lic, 0o644)
		badStageRoot, _ := os.OpenRoot(badStageDir)
		defer badStageRoot.Close()

		newPkg := makePkg(bin, makeZipFor(bin))
		if err := publishPackageAtomically(compRoot, "linux-amd64", badStageRoot, newPkg); err == nil {
			t.Fatal("expected publishPackageAtomically to fail on corrupt staged artifact")
		}
		// Previous complete installation must remain completely intact.
		if err := nativedeps.VerifyInstalled(root, oldPkg); err != nil {
			t.Fatalf("previous valid install was corrupted after failed publish: %v", err)
		}

		// Verified streaming into target os.Root must reject mismatched digest with zero residue and honor valid handle streams.
		dstDir := t.TempDir()
		dstRoot, err := os.OpenRoot(dstDir)
		if err != nil {
			t.Fatal(err)
		}
		defer dstRoot.Close()
		if err := writeReaderToRootVerified(dstRoot, "dst.bin", bytes.NewReader(bin), sha256Hex(oldBin), int64(len(oldBin)), 0o644); err == nil {
			t.Fatal("expected writeReaderToRootVerified to reject mismatched digest")
		}
		if entries, _ := os.ReadDir(dstDir); len(entries) != 0 {
			t.Fatalf("mismatched stream left residue files in target root: %v", entries)
		}
		if err := writeReaderToRootVerified(dstRoot, "dst.bin", bytes.NewReader(bin), sha256Hex(bin), int64(len(bin)), 0o644); err != nil {
			t.Fatalf("valid writeReaderToRootVerified failed: %v", err)
		}

		// Network downloadPackage must stage and publish through open os.Root handles.
		dlZip := makeZipFor(bin)
		dlPkg := makePkg(bin, dlZip)
		dlClient := newTestHTTPClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(dlZip)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(dlZip)
		}))
		dlOut := t.TempDir()
		dlCfg := managerConfig{MirrorURL: "", Stdout: io.Discard, Stderr: io.Discard, HTTPClient: dlClient}
		if err := dlCfg.downloadPackage(context.Background(), dlPkg, dlOut); err != nil {
			t.Fatalf("downloadPackage failed: %v", err)
		}
		gotOut, err := os.ReadFile(filepath.Join(dlOut, dlPkg.Component, dlPkg.Version, "wgpu.zip"))
		if err != nil || !bytes.Equal(gotOut, dlZip) {
			t.Fatalf("downloaded archive mismatch: (%d, %v)", len(gotOut), err)
		}
	})

	t.Run("atomic_exchange_and_unsupported_fallback", func(t *testing.T) {
		oldZip := makeZipFor(oldBin)
		oldPkg := makePkg(oldBin, oldZip)
		newZip := makeZipFor(bin)
		newPkg := makePkg(bin, newZip)

		fromOld := t.TempDir()
		_ = os.WriteFile(filepath.Join(fromOld, "wgpu.zip"), oldZip, 0o644)
		fromNew := t.TempDir()
		_ = os.WriteFile(filepath.Join(fromNew, "wgpu.zip"), newZip, 0o644)

		if runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
			root := t.TempDir()
			cfgOld := managerConfig{RootDir: root, FromPath: fromOld, DisableNet: true, Force: true, Stdout: io.Discard, Stderr: io.Discard}
			if err := cfgOld.installPackage(context.Background(), oldPkg); err != nil {
				t.Fatalf("seed install failed: %v", err)
			}
			stopRead := make(chan struct{})
			readErrs := make(chan error, 1)
			go func() {
				installDir := nativedeps.InstallDir(root, oldPkg)
				primaryPath := filepath.Join(installDir, oldPkg.PrimaryFile)
				for {
					select {
					case <-stopRead:
						readErrs <- nil
						return
					default:
						data, rerr := os.ReadFile(primaryPath)
						if rerr != nil {
							readErrs <- fmt.Errorf("reader saw transient gap during atomic exchange: %w", rerr)
							return
						}
						if !bytes.Equal(data, oldBin) && !bytes.Equal(data, bin) {
							readErrs <- fmt.Errorf("reader observed torn content: %q", data)
							return
						}
					}
				}
			}()

			cfgNew := managerConfig{RootDir: root, FromPath: fromNew, DisableNet: true, Force: true, Stdout: io.Discard, Stderr: io.Discard}
			for i := range 3 {
				cur := &cfgNew
				curPkg := newPkg
				if i%2 == 1 {
					cur = &cfgOld
					curPkg = oldPkg
				}
				if err := cur.installPackage(context.Background(), curPkg); err != nil {
					close(stopRead)
					<-readErrs
					t.Fatalf("round %d atomic install swap failed: %v", i, err)
				}
			}
			close(stopRead)
			if rerr := <-readErrs; rerr != nil {
				t.Fatal(rerr)
			}
			if err := nativedeps.VerifyInstalled(root, newPkg); err != nil {
				t.Fatalf("final swapped install invalid: %v", err)
			}
			// No leftover staging directories must remain under third_party/wgpu.
			if entries, _ := os.ReadDir(filepath.Join(root, "third_party", "wgpu")); len(entries) != 1 || entries[0].Name() != "linux-amd64" {
				t.Fatalf("unexpected residue under component root: %v", entries)
			}
		}

		// Simulate unsupported atomic swap platform/filesystem: ensure old install is preserved on errors
		// and rollback failure is reported explicitly instead of swallowed.
		origSwap := swapDirsFn
		swapDirsFn = func(_ *os.Root, _, _ string) (bool, error) {
			return false, errAtomicSwapUnsupported
		}
		t.Cleanup(func() { swapDirsFn = origSwap })

		rootFallback := t.TempDir()
		cfgSeed := managerConfig{RootDir: rootFallback, FromPath: fromOld, DisableNet: true, Stdout: io.Discard, Stderr: io.Discard}
		if err := cfgSeed.installPackage(context.Background(), oldPkg); err != nil {
			t.Fatalf("seed fallback install failed: %v", err)
		}

		wsRoot, _ := os.OpenRoot(rootFallback)
		defer wsRoot.Close()
		compRoot, _ := ensureNoSymlinkRoot(wsRoot, "third_party/wgpu")
		defer compRoot.Close()

		newStageDir := t.TempDir()
		_ = os.WriteFile(filepath.Join(newStageDir, "demo.so"), bin, 0o755)
		_ = os.MkdirAll(filepath.Join(newStageDir, "include"), 0o755)
		_ = os.WriteFile(filepath.Join(newStageDir, "include", "LICENSE"), lic, 0o644)
		newStageRoot, _ := os.OpenRoot(newStageDir)
		defer newStageRoot.Close()

		// 1. Failing to move existing dir to backup preserves old dir intact.
		origRename := renameWithinRootFn
		renameWithinRootFn = func(r *os.Root, oldname, newname string) error {
			if oldname == "linux-amd64" {
				return errors.New("simulated locked target dir")
			}
			return r.Rename(oldname, newname)
		}
		if err := publishPackageAtomically(compRoot, "linux-amd64", newStageRoot, newPkg); err == nil || !strings.Contains(err.Error(), "existing directory preserved") {
			renameWithinRootFn = origRename
			t.Fatalf("expected backup failure error preserving target dir, got %v", err)
		}
		renameWithinRootFn = origRename
		if err := nativedeps.VerifyInstalled(rootFallback, oldPkg); err != nil {
			t.Fatalf("old installation damaged after backup failure: %v", err)
		}

		// 2. Promote failure with rollback failure reports both errors explicitly.
		renameWithinRootFn = func(r *os.Root, oldname, newname string) error {
			if strings.HasPrefix(oldname, ".staging-") {
				return errors.New("simulated promote error")
			}
			if strings.HasPrefix(oldname, ".backup-") {
				return errors.New("simulated rollback error")
			}
			return r.Rename(oldname, newname)
		}
		errBoth := publishPackageAtomically(compRoot, "linux-amd64", newStageRoot, newPkg)
		renameWithinRootFn = origRename
		if errBoth == nil || !strings.Contains(errBoth.Error(), "simulated promote error") || !strings.Contains(errBoth.Error(), "simulated rollback error") {
			t.Fatalf("expected combined promote+rollback error, got %v", errBoth)
		}

		// Restore clean seed via .backup-* cleanup and verify fallback success path also works.
		for _, ent := range func() []os.DirEntry { e, _ := os.ReadDir(filepath.Join(rootFallback, "third_party", "wgpu")); return e }() {
			if strings.HasPrefix(ent.Name(), ".backup-") {
				_ = compRoot.Rename(ent.Name(), "linux-amd64")
			}
		}
		if err := publishPackageAtomically(compRoot, "linux-amd64", newStageRoot, newPkg); err != nil {
			t.Fatalf("unsupported-swap fallback publish failed: %v", err)
		}
		if err := nativedeps.VerifyInstalled(rootFallback, newPkg); err != nil {
			t.Fatalf("fallback published dir invalid: %v", err)
		}

		// 3. Interrupted fallback leaving missing target and one verified .backup-* dir must auto-recover on next lock acquisition.
		recoverRootDir := t.TempDir()
		cfgSeedRecover := managerConfig{RootDir: recoverRootDir, FromPath: fromOld, DisableNet: true, Stdout: io.Discard, Stderr: io.Discard}
		if err := cfgSeedRecover.installPackage(context.Background(), oldPkg); err != nil {
			t.Fatalf("seed recovery install failed: %v", err)
		}
		compDir := filepath.Join(recoverRootDir, "third_party", "wgpu")
		if err := os.Rename(filepath.Join(compDir, "linux-amd64"), filepath.Join(compDir, ".backup-linux-amd64-interrupted")); err != nil {
			t.Fatal(err)
		}
		var recOut bytes.Buffer
		cfgRecover := managerConfig{RootDir: recoverRootDir, DisableNet: true, Stdout: &recOut, Stderr: io.Discard}
		if err := cfgRecover.installPackage(context.Background(), oldPkg); err != nil {
			t.Fatalf("installPackage interrupted backup recovery failed: %v", err)
		}
		if err := nativedeps.VerifyInstalled(recoverRootDir, oldPkg); err != nil {
			t.Fatalf("recovered install invalid: %v", err)
		}
		if !strings.Contains(recOut.String(), "recovered interrupted") {
			t.Fatalf("expected recovery log line, got: %q", recOut.String())
		}

		// Cross-version upgrade interruption: oldPkg backup must restore even when retrying offline with newPkg whose archive is missing.
		if err := os.Rename(filepath.Join(compDir, "linux-amd64"), filepath.Join(compDir, ".backup-linux-amd64-upgrade")); err != nil {
			t.Fatal(err)
		}
		if err := cfgRecover.installPackage(context.Background(), newPkg); err == nil {
			t.Fatal("expected offline error for missing newPkg archive")
		}
		if err := nativedeps.VerifyInstalled(recoverRootDir, oldPkg); err != nil {
			t.Fatalf("cross-version interrupted upgrade did not preserve/restore oldPkg: %v", err)
		}
	})

	t.Run("concurrent_component_installs_serialized", func(t *testing.T) {
		zipBytes := makeZipFor(bin)
		pkg := makePkg(bin, zipBytes)
		fromDir := t.TempDir()
		_ = os.WriteFile(filepath.Join(fromDir, "wgpu.zip"), zipBytes, 0o644)
		root := t.TempDir()

		var wg sync.WaitGroup
		errs := make(chan error, 4)
		for range 4 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				cfg := managerConfig{RootDir: root, FromPath: fromDir, DisableNet: true, Force: true, Stdout: io.Discard, Stderr: io.Discard}
				errs <- cfg.installPackage(context.Background(), pkg)
			}()
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatalf("concurrent install failed: %v", err)
			}
		}
		if err := nativedeps.VerifyInstalled(root, pkg); err != nil {
			t.Fatalf("installed dir invalid after concurrent installs: %v", err)
		}
	})

	t.Run("component_lock_edges", func(t *testing.T) {
		locksDir := t.TempDir()
		locksRoot, err := os.OpenRoot(locksDir)
		if err != nil {
			t.Fatal(err)
		}
		defer locksRoot.Close()

		// 0. Pre-canceled context must immediately return context.Canceled and must NOT acquire the lock.
		canceledKey := t.TempDir() + "|pre-canceled"
		preCanceledCtx, cancelPre := context.WithCancel(context.Background())
		cancelPre()
		if _, err := acquireComponentLock(preCanceledCtx, locksRoot, canceledKey, "precancel.lock"); !errors.Is(err, context.Canceled) {
			t.Fatalf("pre-canceled ctx = %v, want context.Canceled", err)
		}
		unlockAfterCancel, err := acquireComponentLock(context.Background(), locksRoot, canceledKey, "precancel.lock")
		if err != nil {
			t.Fatalf("expected lock to remain unheld after pre-canceled call, got: %v", err)
		}
		unlockAfterCancel()

		// 1. In-process contention on the same key must strictly honor ctx deadline and keep lock file stable.
		inProcKey := t.TempDir() + "|inproc-busy"
		unlockA, err := acquireComponentLock(context.Background(), locksRoot, inProcKey, "inproc.lock")
		if err != nil {
			t.Fatal(err)
		}
		ctxB, cancelB := context.WithTimeout(context.Background(), 25*time.Millisecond)
		defer cancelB()
		if _, err := acquireComponentLock(ctxB, locksRoot, inProcKey, "inproc.lock"); err == nil || !errors.Is(err, context.DeadlineExceeded) {
			unlockA()
			t.Fatalf("expected in-process lock contention to return deadline exceeded, got: %v", err)
		}
		unlockA()
		// After unlock, lock file remains stably reusable without unlink inode races.
		if _, statErr := os.Lstat(filepath.Join(locksDir, "inproc.lock")); statErr != nil {
			t.Fatalf("stable lock file should not be unlinked after unlock: %v", statErr)
		}
		unlockA2, err := acquireComponentLock(context.Background(), locksRoot, inProcKey, "inproc.lock")
		if err != nil {
			t.Fatalf("re-acquire after release failed: %v", err)
		}
		unlockA2()

		// 2. Real cross-process kernel lock test (flock on Unix, LockFileEx on Windows) + crash auto-release.
		if runtime.GOOS == "darwin" || runtime.GOOS == "linux" || runtime.GOOS == "windows" {
			readyFile := filepath.Join(t.TempDir(), "child.locked")
			cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcessLock$")
			cmd.Env = append(os.Environ(),
				"AMBI_DEPS_LOCK_HELPER=1",
				"AMBI_DEPS_LOCK_DIR="+locksDir,
				"AMBI_DEPS_LOCK_NAME=process.lock",
				"AMBI_DEPS_LOCK_READY="+readyFile,
			)
			stdinPipe, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				_ = stdinPipe.Close()
				if cmd.Process != nil {
					_ = cmd.Process.Kill()
				}
				_ = cmd.Wait()
			})

			deadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) {
				if _, err := os.Stat(readyFile); err == nil {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			if _, err := os.Stat(readyFile); err != nil {
				t.Fatalf("child helper never acquired OS lock: %v", err)
			}

			// Use a distinct in-process key so we prove OS-level flock/LockFileEx blocks across processes.
			waitCtx, cancelWait := context.WithTimeout(context.Background(), 60*time.Millisecond)
			defer cancelWait()
			if _, err := acquireComponentLock(waitCtx, locksRoot, t.TempDir()+"|cross-proc-parent", "process.lock"); err == nil || !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("expected OS kernel lock deadline exceeded while child holds lock, got: %v", err)
			}

			// Kill child abruptly (without clean unlock or unlinking): kernel must auto-release lock on process exit.
			if err := cmd.Process.Kill(); err != nil {
				t.Fatal(err)
			}
			_ = cmd.Wait()
			unlockAfterKill, err := acquireComponentLock(context.Background(), locksRoot, t.TempDir()+"|cross-proc-parent-after-kill", "process.lock")
			if err != nil {
				t.Fatalf("kernel failed to release OS lock after child termination: %v", err)
			}
			unlockAfterKill()
		}

		// 3. Symlink lock file must be rejected cleanly.
		if runtime.GOOS != "windows" {
			target := filepath.Join(t.TempDir(), "escape.lock")
			_ = os.WriteFile(target, []byte("x"), 0o600)
			if err := os.Symlink(target, filepath.Join(locksDir, "sym.lock")); err == nil {
				if _, err := acquireComponentLock(context.Background(), locksRoot, t.TempDir()+"|sym", "sym.lock"); err == nil || !strings.Contains(err.Error(), "symlink") {
					t.Fatalf("expected symlink lock rejection, got: %v", err)
				}
			}
		}
	})
}

func TestHelperProcessLock(t *testing.T) {
	if os.Getenv("AMBI_DEPS_LOCK_HELPER") != "1" {
		return
	}
	locksRoot, err := os.OpenRoot(os.Getenv("AMBI_DEPS_LOCK_DIR"))
	if err != nil {
		t.Fatal(err)
	}
	defer locksRoot.Close()
	unlock, err := acquireComponentLock(context.Background(), locksRoot, "helper-proc", os.Getenv("AMBI_DEPS_LOCK_NAME"))
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if err := os.WriteFile(os.Getenv("AMBI_DEPS_LOCK_READY"), []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(os.Stdin)
}

func TestMirrorCredentialRedactionAndDryRunHygiene(t *testing.T) {
	payload := []byte("mirror-payload")
	tarBytes := buildTestTarGz(t, map[string][]byte{"demo.so": payload})
	pkg := nativedeps.Package{
		Component:     "wgpu",
		Target:        "linux/amd64",
		Version:       "v29.0.1.1",
		InstallSubdir: "wgpu/linux-amd64",
		PrimaryFile:   "demo.so",
		PrimarySHA256: sha256Hex(payload),
		Archive:       nativedeps.Source{URL: "https://upstream.invalid/dl/demo.tar.gz", SHA256: sha256Hex(tarBytes), Size: int64(len(tarBytes)), Format: nativedeps.FormatTarGz},
		Files:         []nativedeps.File{{Path: "demo.so", ArchivePath: "demo.so", SHA256: sha256Hex(payload), Size: int64(len(payload))}},
	}

	secrets := []string{"alice_user", "s3cr3t_pw", "tok_live_999", "key_live_888", "sig_live_777", "auth_live_666", "pw_live_555", "sec_live_444", "hdnts", "hmac_cdn_000"}
	mirror := "https://alice_user:s3cr3t_pw@mirror.corp/deps?token=tok_live_999&api_key=key_live_888&sig=sig_live_777&auth=auth_live_666&password=pw_live_555&secret=sec_live_444&hdnts=exp=99~hmac=hmac_cdn_000"

	assertNoSecrets := func(t *testing.T, label, text string) {
		t.Helper()
		for _, s := range secrets {
			if strings.Contains(text, s) {
				t.Fatalf("%s leaked credential %q in: %s", label, s, text)
			}
		}
	}

	// 1. download -dry-run must NOT create output or snapshot temp directories and must redact mirror URLs.
	origResolver := packageResolver
	packageResolver = func(targetSpec, compSpec string) ([]nativedeps.Package, error) {
		return []nativedeps.Package{pkg}, nil
	}
	t.Cleanup(func() { packageResolver = origResolver })

	var stdout, stderr bytes.Buffer
	t.Run("dry_run_hygiene", func(t *testing.T) {
		tmpScratch := t.TempDir()
		if runtime.GOOS != "windows" && os.Geteuid() != 0 {
			if err := os.Chmod(tmpScratch, 0o555); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(tmpScratch, 0o755) })
		}
		t.Setenv("TMPDIR", tmpScratch)
		t.Setenv("TEMP", tmpScratch)
		t.Setenv("TMP", tmpScratch)
		t.Setenv("AMBI_DEPENDENCIES_CACHE", "")
		t.Setenv("AMBI_DEPENDENCIES_MIRROR", mirror)
		nonExistentOut := filepath.Join(t.TempDir(), "does-not-exist", "nested")
		if err := runCLI(context.Background(), []string{"download", "-dry-run", "-target", "linux-amd64", "-o", nonExistentOut}, &stdout, &stderr); err != nil {
			t.Fatalf("download -dry-run failed: %v (stderr=%s)", err, stderr.String())
		}
		if _, err := os.Stat(filepath.Dir(nonExistentOut)); !os.IsNotExist(err) {
			t.Fatalf("download -dry-run unexpectedly created output directory: %v", err)
		}
		if entries, _ := os.ReadDir(tmpScratch); len(entries) != 0 {
			t.Fatalf("download -dry-run unexpectedly created snapshot temp dirs in TMPDIR: %v", entries)
		}
		assertNoSecrets(t, "dry-run stdout", stdout.String())

		// Also ensure download -dry-run with a local -from archive hits "would copy" without creating snapshot/output dirs.
		dryFromDir := t.TempDir()
		_ = os.WriteFile(filepath.Join(dryFromDir, "demo.tar.gz"), tarBytes, 0o644)
		stdout.Reset()
		if err := runCLI(context.Background(), []string{"download", "-dry-run", "-offline", "-target", "linux-amd64", "-from", dryFromDir, "-o", nonExistentOut}, &stdout, &stderr); err != nil {
			t.Fatalf("offline download -dry-run failed: %v", err)
		}
		if !strings.Contains(stdout.String(), "would copy") {
			t.Fatalf("expected offline download -dry-run output to mention 'would copy', got: %q", stdout.String())
		}
		if _, err := os.Stat(filepath.Dir(nonExistentOut)); !os.IsNotExist(err) {
			t.Fatalf("offline download -dry-run unexpectedly created output directory: %v", err)
		}
		if entries, _ := os.ReadDir(tmpScratch); len(entries) != 0 {
			t.Fatalf("offline download -dry-run unexpectedly created snapshot temp dirs: %v", entries)
		}
	})

	// 2. HTTP failure and *url.Error transport failure must redact URLs in logs and errors.
	clientErr := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			return nil, &url.Error{Op: "Get", URL: req.URL.String(), Err: errors.New("connection refused")}
		}),
	}
	stdout.Reset()
	cfgErr := managerConfig{RootDir: t.TempDir(), MirrorURL: mirror, Stdout: &stdout, Stderr: &stderr, HTTPClient: clientErr}
	err := cfgErr.installPackage(context.Background(), pkg)
	if err == nil {
		t.Fatal("expected transport error")
	}
	assertNoSecrets(t, "install transport stdout", stdout.String())
	assertNoSecrets(t, "install transport error", err.Error())

	client404 := newTestHTTPClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "missing", http.StatusNotFound)
	}))
	stdout.Reset()
	cfg404 := managerConfig{RootDir: t.TempDir(), MirrorURL: mirror, Stdout: &stdout, Stderr: &stderr, HTTPClient: client404}
	err = cfg404.downloadPackage(context.Background(), pkg, t.TempDir())
	if err == nil {
		t.Fatal("expected HTTP 404 error")
	}
	assertNoSecrets(t, "download 404 stdout", stdout.String())
	assertNoSecrets(t, "download 404 error", err.Error())

	// 3. Offline local path must defer mirror resolution (succeed even with invalid non-loopback HTTP mirror).
	fromDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(fromDir, "demo.tar.gz"), tarBytes, 0o644)
	t.Setenv("AMBI_DEPENDENCIES_MIRROR", "http://insecure.invalid/should-not-resolve-offline")
	offlineOut := t.TempDir()
	stdout.Reset()
	if err := runCLI(context.Background(), []string{"download", "-offline", "-target", "linux-amd64", "-from", fromDir, "-o", offlineOut}, &stdout, &stderr); err != nil {
		t.Fatalf("offline download failed despite local source when mirror was invalid: %v", err)
	}
	offlineRoot := t.TempDir()
	if err := runCLI(context.Background(), []string{"install", "-offline", "-target", "linux-amd64", "-from", offlineOut, "-dir", offlineRoot}, &stdout, &stderr); err != nil {
		t.Fatalf("offline install failed despite local source when mirror was invalid: %v", err)
	}
	if err := nativedeps.VerifyInstalled(offlineRoot, pkg); err != nil {
		t.Fatalf("offline installed tree invalid: %v", err)
	}
}

type closingRoundTripper struct {
	fn     func(*http.Request) (*http.Response, error)
	closed int
}

func (c *closingRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	return c.fn(r)
}

func (c *closingRoundTripper) CloseIdleConnections() {
	c.closed++
}

func TestDefaultHTTPClientTransportTimeouts(t *testing.T) {
	checkTransport := func(t *testing.T, tr *http.Transport) {
		t.Helper()
		if tr.Proxy == nil || tr.DialContext == nil || !tr.ForceAttemptHTTP2 {
			t.Fatalf("unexpected transport setup: proxy=%v dial=%v http2=%v", tr.Proxy != nil, tr.DialContext != nil, tr.ForceAttemptHTTP2)
		}
		if tr.TLSHandshakeTimeout != 15*time.Second ||
			tr.ResponseHeaderTimeout != 30*time.Second ||
			tr.IdleConnTimeout != 90*time.Second ||
			tr.ExpectContinueTimeout != time.Second {
			t.Fatalf("unexpected transport timeouts: %+v", tr)
		}
	}

	c := defaultHTTPClient()
	tr, ok := c.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("transport type = %T, want *http.Transport", c.Transport)
	}
	checkTransport(t, tr)

	// Non-*http.Transport DefaultTransport must fall back cleanly to a fresh Transport.
	orig := http.DefaultTransport
	http.DefaultTransport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("unused")
	})
	t.Cleanup(func() { http.DefaultTransport = orig })

	fallbackClient := defaultHTTPClient()
	fallbackTr, ok := fallbackClient.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("fallback transport type = %T, want *http.Transport", fallbackClient.Transport)
	}
	checkTransport(t, fallbackTr)

	// Exceeding 10 redirects must wrap errFetchPolicy.
	via := make([]*http.Request, 10)
	req, _ := http.NewRequest(http.MethodGet, "https://example.com/final", nil)
	if err := c.CheckRedirect(req, via); !errors.Is(err, errFetchPolicy) {
		t.Fatalf("CheckRedirect err = %v, want errFetchPolicy", err)
	}
}

func TestManagerConfigReusesAndClosesClient(t *testing.T) {
	origFactory := newHTTPClient
	t.Cleanup(func() { newHTTPClient = origFactory })

	var created []*closingRoundTripper
	newHTTPClient = func() *http.Client {
		rt := &closingRoundTripper{
			fn: func(req *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("ok")), Request: req}, nil
			},
		}
		created = append(created, rt)
		return &http.Client{Transport: rt}
	}

	var cfg managerConfig
	first := cfg.httpClient()
	second := cfg.httpClient()
	if first != second || len(created) != 1 {
		t.Fatalf("expected reused single client, created=%d same=%v", len(created), first == second)
	}
	cfg.close()
	if created[0].closed != 1 {
		t.Fatalf("CloseIdleConnections count = %d, want 1", created[0].closed)
	}
	// Closing clears resolvedClient so a subsequent call initializes a fresh client safely.
	third := cfg.httpClient()
	if third == first || len(created) != 2 {
		t.Fatalf("expected re-init after close, created=%d same=%v", len(created), third == first)
	}
	cfg.close()
	if created[1].closed != 1 {
		t.Fatalf("second CloseIdleConnections count = %d, want 1", created[1].closed)
	}

	// External HTTPClient must be returned directly and never closed by cfg.close().
	extRT := &closingRoundTripper{}
	extClient := &http.Client{Transport: extRT}
	extCfg := managerConfig{HTTPClient: extClient}
	if extCfg.httpClient() != extClient {
		t.Fatal("expected external HTTPClient to be returned directly")
	}
	extCfg.close()
	if extRT.closed != 0 || len(created) != 2 {
		t.Fatalf("external client closed=%d created=%d, want 0 and 2", extRT.closed, len(created))
	}
}

func TestHTTPDoWithRetry(t *testing.T) {
	origSleep := retrySleep
	t.Cleanup(func() { retrySleep = origSleep })

	var delays []time.Duration
	retrySleep = func(ctx context.Context, d time.Duration) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		delays = append(delays, d)
		return nil
	}

	now := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name   string
		header string
		want   time.Duration
		wantOK bool
	}{
		{"empty", "", 0, false},
		{"seconds", "3", 3 * time.Second, true},
		{"seconds_clamped", "99", maxRetryDelay, true},
		{"seconds_overflow", "999999999999999999999999999", maxRetryDelay, true},
		{"negative", "-5", 0, false},
		{"http_date_future", now.Add(4 * time.Second).Format(http.TimeFormat), 4 * time.Second, true},
		{"http_date_clamped", now.Add(30 * time.Second).Format(http.TimeFormat), maxRetryDelay, true},
		{"http_date_past", now.Add(-5 * time.Second).Format(http.TimeFormat), 0, true},
		{"invalid", "soon", 0, false},
	} {
		got, ok := parseRetryAfter(tc.header, now)
		if ok != tc.wantOK || got != tc.want {
			t.Errorf("parseRetryAfter(%q) = (%v, %v), want (%v, %v)", tc.header, got, ok, tc.want, tc.wantOK)
		}
	}

	t.Run("429_and_503_recover", func(t *testing.T) {
		delays = nil
		attempts := 0
		client := &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				attempts++
				h := make(http.Header)
				switch attempts {
				case 1:
					h.Set("Retry-After", "2")
					return &http.Response{StatusCode: http.StatusTooManyRequests, Header: h, Body: io.NopCloser(strings.NewReader("wait")), Request: req}, nil
				case 2:
					return &http.Response{StatusCode: http.StatusServiceUnavailable, Header: h, Body: io.NopCloser(strings.NewReader("busy")), Request: req}, nil
				default:
					return &http.Response{StatusCode: http.StatusOK, Header: h, Body: io.NopCloser(strings.NewReader("ok")), Request: req}, nil
				}
			}),
		}
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://retry.test/a", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := doHTTPWithRetry(context.Background(), client, req, retryHooks{})
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK || attempts != 3 {
			t.Fatalf("status=%d attempts=%d, want 200 and 3", resp.StatusCode, attempts)
		}
		if len(delays) != 2 || delays[0] != 2*time.Second || delays[1] != 2*baseRetryDelay {
			t.Fatalf("delays = %v, want [2s 400ms]", delays)
		}
	})

	t.Run("404_and_501_do_not_retry", func(t *testing.T) {
		for _, code := range []int{http.StatusNotFound, http.StatusNotImplemented} {
			delays = nil
			attempts := 0
			client := &http.Client{
				Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					attempts++
					return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader("no")), Request: req}, nil
				}),
			}
			req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://retry.test/b", nil)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := doHTTPWithRetry(context.Background(), client, req, retryHooks{})
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if attempts != 1 || len(delays) != 0 || resp.StatusCode != code {
				t.Fatalf("code=%d: attempts=%d delays=%v status=%d", code, attempts, delays, resp.StatusCode)
			}
		}
	})

	t.Run("exhaustion_returns_final_response_body", func(t *testing.T) {
		delays = nil
		attempts := 0
		client := &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				attempts++
				return &http.Response{
					StatusCode: http.StatusServiceUnavailable,
					Body:       io.NopCloser(strings.NewReader(fmt.Sprintf("attempt-%d", attempts))),
					Request:    req,
				}, nil
			}),
		}
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://retry.test/c", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := doHTTPWithRetry(context.Background(), client, req, retryHooks{})
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if attempts != maxHTTPAttempts || resp.StatusCode != http.StatusServiceUnavailable || string(body) != "attempt-3" {
			t.Fatalf("attempts=%d status=%d body=%q", attempts, resp.StatusCode, string(body))
		}
	})

	t.Run("context_cancel_stops_immediately", func(t *testing.T) {
		retrySleep = sleepWithContext
		ctx, cancel := context.WithCancel(context.Background())
		attempts := 0
		client := &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				attempts++
				cancel()
				return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: io.NopCloser(strings.NewReader("busy")), Request: req}, nil
			}),
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://retry.test/d", nil)
		if err != nil {
			t.Fatal(err)
		}
		if resp, err := doHTTPWithRetry(ctx, client, req, retryHooks{}); !errors.Is(err, context.Canceled) {
			if resp != nil {
				resp.Body.Close()
			}
			t.Fatalf("err = %v, want context.Canceled", err)
		} else if resp != nil {
			resp.Body.Close()
		}
		if attempts != 1 {
			t.Fatalf("attempts = %d, want 1", attempts)
		}
		if err := sleepWithContext(context.Background(), 0); err != nil {
			t.Fatalf("sleepWithContext(0) = %v", err)
		}
		if err := sleepWithContext(context.Background(), time.Millisecond); err != nil {
			t.Fatalf("sleepWithContext(1ms) = %v", err)
		}
		if err := sleepWithContext(ctx, time.Second); !errors.Is(err, context.Canceled) {
			t.Fatalf("sleepWithContext(canceled) = %v, want context.Canceled", err)
		}
		waitCtx, cancelWait := context.WithCancel(context.Background())
		go func() {
			time.Sleep(5 * time.Millisecond)
			cancelWait()
		}()
		if err := sleepWithContext(waitCtx, time.Second); !errors.Is(err, context.Canceled) {
			t.Fatalf("sleepWithContext(canceled during wait) = %v, want context.Canceled", err)
		}
	})
}

func TestRangeFetchPolicyErrorDoesNotFallback(t *testing.T) {
	payload := []byte("zip-payload")
	zipBytes := buildTestZip(t, map[string][]byte{"lib/demo.so": payload})
	pkg := nativedeps.Package{
		Component:     "wgpu",
		Target:        "linux/amd64",
		Version:       "v29.0.1.1",
		InstallSubdir: "wgpu/linux-amd64",
		PrimaryFile:   "demo.so",
		PrimarySHA256: sha256Hex(payload),
		Archive: nativedeps.Source{
			URL:    "https://range.test/wgpu.zip",
			SHA256: sha256Hex(zipBytes),
			Size:   int64(len(zipBytes)),
			Format: nativedeps.FormatZip,
		},
		Files: []nativedeps.File{
			{Path: "demo.so", ArchivePath: "lib/demo.so", SHA256: sha256Hex(payload), Size: int64(len(payload))},
		},
	}

	for _, stage := range []string{"head_redirect", "probe_get_redirect", "fetch_range_redirect"} {
		t.Run(stage, func(t *testing.T) {
			fullRequests := 0
			client := newTestHTTPClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet && r.Header.Get("Range") == "" {
					fullRequests++
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write(zipBytes)
					return
				}
				switch stage {
				case "head_redirect":
					http.Redirect(w, r, "http://insecure.example/wgpu.zip", http.StatusFound)
				case "probe_get_redirect":
					if r.Method == http.MethodHead {
						w.WriteHeader(http.StatusMethodNotAllowed)
						return
					}
					http.Redirect(w, r, "http://insecure.example/wgpu.zip", http.StatusFound)
				case "fetch_range_redirect":
					if r.Method == http.MethodHead {
						w.Header().Set("Content-Length", fmt.Sprintf("%d", len(zipBytes)))
						w.WriteHeader(http.StatusOK)
						return
					}
					http.Redirect(w, r, "http://insecure.example/wgpu.zip", http.StatusFound)
				}
			}))
			cfg := managerConfig{RootDir: t.TempDir(), Stdout: io.Discard, Stderr: io.Discard, HTTPClient: client}
			err := cfg.installPackage(context.Background(), pkg)
			if !errors.Is(err, errFetchPolicy) {
				t.Fatalf("%s: err = %v, want errFetchPolicy", stage, err)
			}
			if fullRequests != 0 {
				t.Fatalf("%s: full archive download requests = %d, want 0", stage, fullRequests)
			}
		})
	}
}

func TestHTTPRangeReaderAtConcurrentReadAt(t *testing.T) {
	totalChunks := maxRangeChunks + 4
	payload := makeLargeDummyBytes(totalChunks*rangeChunkSize, 29)
	spy := &rangeServerSpy{data: payload, etag: `"v1"`, rangeMode: "normal"}
	client := newTestHTTPClient(spy)

	ra, err := newHTTPRangeReaderAt(context.Background(), client, "https://range.test/concurrent.bin")
	if err != nil {
		t.Fatal(err)
	}
	// Raise the transfer budget because 8 concurrent workers intentionally churn
	// the FIFO cache beyond the default 2*size single-reader budget.
	ra.setLimits(maxRangeTotalRequests, maxArchiveDownloadBytes)

	const workers = 8
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for w := range workers {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			smallBuf := make([]byte, rangeChunkSize)
			bigBuf := make([]byte, rangeChunkSize+128)
			for iter := range maxRangeChunks + 4 {
				chunkIdx := (iter + id) % totalChunks
				off := int64(chunkIdx) * rangeChunkSize
				n, err := ra.ReadAt(smallBuf, off)
				if err != nil || n != len(smallBuf) {
					errs <- fmt.Errorf("worker %d chunk %d: n=%d err=%w", id, chunkIdx, n, err)
					return
				}
				if !bytes.Equal(smallBuf, payload[off:off+int64(len(smallBuf))]) {
					errs <- fmt.Errorf("worker %d chunk %d content mismatch", id, chunkIdx)
					return
				}
				if iter%5 == 0 {
					bigOff := int64((chunkIdx)%max(totalChunks-2, 1)) * rangeChunkSize
					bn, berr := ra.ReadAt(bigBuf, bigOff)
					if berr != nil || bn != len(bigBuf) {
						errs <- fmt.Errorf("worker %d slow path: n=%d err=%w", id, bn, berr)
						return
					}
					if !bytes.Equal(bigBuf, payload[bigOff:bigOff+int64(len(bigBuf))]) {
						errs <- fmt.Errorf("worker %d slow path content mismatch", id)
						return
					}
				}
				_ = ra.snapshotStats()
				if ferr := ra.fatalError(); ferr != nil {
					errs <- ferr
					return
				}
			}
		}(w)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	stats := ra.snapshotStats()
	if stats.CacheHits == 0 || stats.CacheEvictions == 0 || stats.SlowPathReads == 0 {
		t.Fatalf("expected cache hits, evictions, and slow-path reads, got %+v", stats)
	}
}

func TestHTTPRangeReaderAtRetryCountsAgainstBudget(t *testing.T) {
	if got := drainBounded(strings.NewReader("0123456789"), 4); got != 4 {
		t.Fatalf("drainBounded truncated = %d, want 4", got)
	}
	origSleep := retrySleep
	t.Cleanup(func() { retrySleep = origSleep })

	payload := []byte("0123456789abcdef")
	errBody := "transient-error-body"

	newReader := func(t *testing.T, rt http.RoundTripper) *httpRangeReaderAt {
		t.Helper()
		client := &http.Client{Transport: rt}
		ra, err := newHTTPRangeReaderAt(context.Background(), client, "https://range.test/budget.bin")
		if err != nil {
			t.Fatal(err)
		}
		return ra
	}

	headOK := func(req *http.Request) *http.Response {
		h := make(http.Header)
		h.Set("Content-Length", fmt.Sprintf("%d", len(payload)))
		return &http.Response{
			StatusCode:    http.StatusOK,
			Header:        h,
			ContentLength: int64(len(payload)),
			Body:          io.NopCloser(strings.NewReader("")),
			Request:       req,
		}
	}

	range503 := func(req *http.Request) *http.Response {
		return &http.Response{
			StatusCode: http.StatusServiceUnavailable,
			Body:       io.NopCloser(strings.NewReader(errBody)),
			Request:    req,
		}
	}

	range206 := func(req *http.Request) *http.Response {
		h := make(http.Header)
		h.Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(payload)-1, len(payload)))
		h.Set("Content-Length", fmt.Sprintf("%d", len(payload)))
		return &http.Response{
			StatusCode:    http.StatusPartialContent,
			Header:        h,
			ContentLength: int64(len(payload)),
			Body:          io.NopCloser(bytes.NewReader(payload)),
			Request:       req,
		}
	}

	t.Run("503_503_206_counts_attempts_and_drained_bytes", func(t *testing.T) {
		sleeps := 0
		retrySleep = func(context.Context, time.Duration) error {
			sleeps++
			return nil
		}
		rangeCalls := 0
		ra := newReader(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.Method == http.MethodHead {
				return headOK(req), nil
			}
			rangeCalls++
			if rangeCalls <= 2 {
				return range503(req), nil
			}
			return range206(req), nil
		}))

		buf := make([]byte, len(payload))
		n, err := ra.ReadAt(buf, 0)
		if err != nil || n != len(payload) || !bytes.Equal(buf, payload) {
			t.Fatalf("ReadAt = (%d, %v, %q), want (%d, nil, %q)", n, err, string(buf), len(payload), string(payload))
		}
		stats := ra.snapshotStats()
		wantBytes := int64(2*len(errBody) + len(payload))
		if stats.Requests != 3 || stats.BytesFetched != wantBytes || sleeps != 2 {
			t.Fatalf("stats=%+v sleeps=%d, want Requests=3 BytesFetched=%d sleeps=2", stats, sleeps, wantBytes)
		}
	})

	t.Run("max_requests_2_short_circuits_without_sleep_or_fallback", func(t *testing.T) {
		sleeps := 0
		retrySleep = func(context.Context, time.Duration) error {
			sleeps++
			return nil
		}
		rangeCalls := 0
		fullCalls := 0
		ra := newReader(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.Method == http.MethodHead {
				return headOK(req), nil
			}
			if req.Header.Get("Range") == "" {
				fullCalls++
				return headOK(req), nil
			}
			rangeCalls++
			if rangeCalls <= 2 {
				return range503(req), nil
			}
			return range206(req), nil
		}))
		ra.setLimits(2, 0)

		buf := make([]byte, len(payload))
		_, err := ra.ReadAt(buf, 0)
		if !errors.Is(err, errRangeBudgetExceeded) || ra.fatalError() == nil {
			t.Fatalf("err=%v fatal=%v, want errRangeBudgetExceeded and non-nil fatalError", err, ra.fatalError())
		}
		if rangeCalls != 2 || sleeps != 1 || fullCalls != 0 {
			t.Fatalf("rangeCalls=%d sleeps=%d fullCalls=%d, want 2, 1, 0", rangeCalls, sleeps, fullCalls)
		}
	})

	t.Run("drained_503_bytes_exhaust_max_bytes_before_sleep", func(t *testing.T) {
		sleeps := 0
		retrySleep = func(context.Context, time.Duration) error {
			sleeps++
			return nil
		}
		rangeCalls := 0
		ra := newReader(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.Method == http.MethodHead {
				return headOK(req), nil
			}
			rangeCalls++
			return range503(req), nil
		}))
		// First attempt fits (0 + 16 <= 30), while drained 503 (20 bytes) makes 20 + 16 > 30.
		ra.setLimits(3, int64(len(payload)+len(errBody)-6))

		buf := make([]byte, len(payload))
		_, err := ra.ReadAt(buf, 0)
		if !errors.Is(err, errRangeBudgetExceeded) || ra.fatalError() == nil {
			t.Fatalf("err=%v fatal=%v, want errRangeBudgetExceeded and non-nil fatalError", err, ra.fatalError())
		}
		stats := ra.snapshotStats()
		if rangeCalls != 1 || sleeps != 0 || stats.BytesFetched != int64(len(errBody)) {
			t.Fatalf("rangeCalls=%d sleeps=%d stats=%+v, want 1, 0, BytesFetched=%d", rangeCalls, sleeps, stats, len(errBody))
		}
	})

	t.Run("transport_retry_exhausts_max_requests_1_before_sleep", func(t *testing.T) {
		sleeps := 0
		retrySleep = func(context.Context, time.Duration) error {
			sleeps++
			return nil
		}
		rangeCalls := 0
		ra := newReader(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.Method == http.MethodHead {
				return headOK(req), nil
			}
			rangeCalls++
			return nil, errors.New("temporary reset")
		}))
		ra.setLimits(1, 0)

		buf := make([]byte, len(payload))
		_, err := ra.ReadAt(buf, 0)
		if !errors.Is(err, errRangeBudgetExceeded) || ra.fatalError() == nil {
			t.Fatalf("err=%v fatal=%v, want errRangeBudgetExceeded and non-nil fatalError", err, ra.fatalError())
		}
		if rangeCalls != 1 || sleeps != 0 {
			t.Fatalf("rangeCalls=%d sleeps=%d, want 1 and 0", rangeCalls, sleeps)
		}
	})
}

func TestCorruptCacheAutoHealsWithoutTouchingFromSource(t *testing.T) {
	makeTarGzPkgAndClient := func(t *testing.T, soBytes, noticeBytes []byte) (nativedeps.Package, []byte, *http.Client) {
		t.Helper()
		tarBytes := buildTestTarGz(t, map[string][]byte{"demo.so": soBytes})
		mux := http.NewServeMux()
		mux.HandleFunc("/dl/demo.tar.gz", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(tarBytes)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(tarBytes)
		})
		files := []nativedeps.File{
			{Path: "demo.so", ArchivePath: "demo.so", SHA256: sha256Hex(soBytes), Size: int64(len(soBytes)), Executable: true},
		}
		if len(noticeBytes) > 0 {
			mux.HandleFunc("/dl/NOTICE.txt", func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Length", fmt.Sprintf("%d", len(noticeBytes)))
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(noticeBytes)
			})
			files = append(files, nativedeps.File{
				Path:        "NOTICE.txt",
				DownloadURL: "https://heal.test/dl/NOTICE.txt",
				SHA256:      sha256Hex(noticeBytes),
				Size:        int64(len(noticeBytes)),
			})
		}
		pkg := nativedeps.Package{
			Component:     "wgpu",
			Target:        "linux/amd64",
			Version:       "v29.0.1.1",
			InstallSubdir: "wgpu/linux-amd64",
			PrimaryFile:   "demo.so",
			PrimarySHA256: sha256Hex(soBytes),
			Archive: nativedeps.Source{
				URL:    "https://heal.test/dl/demo.tar.gz",
				SHA256: sha256Hex(tarBytes),
				Size:   int64(len(tarBytes)),
				Format: nativedeps.FormatTarGz,
			},
			Files: files,
		}
		return pkg, tarBytes, newTestHTTPClient(mux)
	}

	t.Run("install_http_range_removes_corrupt_zip_cache", func(t *testing.T) {
		otherPayload := makeLargeDummyBytes(1024*1024, 19)
		libBytes := []byte("range-healed-dylib")
		licBytes := []byte("MIT-range-license")
		zipBytes := buildTestZip(t, map[string][]byte{
			"pkg/other/unused.dll": otherPayload,
			"pkg/lib/demo.dylib":   libBytes,
			"pkg/LICENSE":          licBytes,
		})

		spy := &rangeServerSpy{data: zipBytes, etag: `"v-range"`, rangeMode: "normal"}
		pkg := nativedeps.Package{
			Component:     "accesskit",
			Target:        "darwin/arm64",
			Version:       "0.23.2",
			InstallSubdir: "accesskit/darwin-arm64",
			PrimaryFile:   "demo.dylib",
			PrimarySHA256: sha256Hex(libBytes),
			Archive: nativedeps.Source{
				URL:    "https://range.test/accesskit.zip",
				SHA256: sha256Hex(zipBytes),
				Size:   int64(len(zipBytes)),
				Format: nativedeps.FormatZip,
			},
			Files: []nativedeps.File{
				{Path: "demo.dylib", ArchivePath: "pkg/lib/demo.dylib", SHA256: sha256Hex(libBytes), Size: int64(len(libBytes)), Executable: true},
				{Path: "LICENSE", ArchivePath: "pkg/LICENSE", SHA256: sha256Hex(licBytes), Size: int64(len(licBytes))},
			},
		}

		cacheDir := t.TempDir()
		cacheSubdir := filepath.Join(cacheDir, pkg.Component, pkg.Version)
		if err := os.MkdirAll(cacheSubdir, 0o755); err != nil {
			t.Fatal(err)
		}
		corruptCachePath := filepath.Join(cacheSubdir, "accesskit.zip")
		if err := os.WriteFile(corruptCachePath, []byte("corrupt-cached-zip"), 0o444); err != nil {
			t.Fatal(err)
		}

		fromDir := t.TempDir()
		corruptFromPath := filepath.Join(fromDir, "accesskit.zip")
		corruptFromBytes := []byte("corrupt-from-source-zip")
		if err := os.WriteFile(corruptFromPath, corruptFromBytes, 0o644); err != nil {
			t.Fatal(err)
		}

		rootDir := t.TempDir()
		var stderr bytes.Buffer
		cfg := managerConfig{
			RootDir:    rootDir,
			CacheDir:   cacheDir,
			FromPath:   fromDir,
			Stdout:     io.Discard,
			Stderr:     &stderr,
			HTTPClient: newTestHTTPClient(spy),
		}
		if err := cfg.installPackage(context.Background(), pkg); err != nil {
			t.Fatalf("installPackage via HTTP Range failed after corrupt cache: %v", err)
		}
		if len(spy.rangeHeaders) == 0 {
			t.Fatal("expected HTTP Range requests after removing corrupt cache")
		}
		if !strings.Contains(stderr.String(), "ambi-dependencies: removing corrupt cache") {
			t.Fatalf("expected corrupt cache warning on stderr, got: %q", stderr.String())
		}
		if _, err := os.Stat(corruptCachePath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("corrupt cache file still present after HTTP Range install: err=%v", err)
		}
		gotFrom, err := os.ReadFile(corruptFromPath)
		if err != nil || !bytes.Equal(gotFrom, corruptFromBytes) {
			t.Fatalf("-from file was mutated or deleted: err=%v data=%q", err, gotFrom)
		}
		if err := nativedeps.VerifyInstalled(rootDir, pkg); err != nil {
			t.Fatalf("VerifyInstalled failed: %v", err)
		}
	})

	t.Run("install_full_download_heals_corrupt_archive_and_single_file", func(t *testing.T) {
		soBytes := []byte("elf-healed-payload")
		noticeBytes := []byte("exact-notice-bytes")
		pkg, tarBytes, client := makeTarGzPkgAndClient(t, soBytes, noticeBytes)

		cacheDir := t.TempDir()
		cacheSubdir := filepath.Join(cacheDir, pkg.Component, pkg.Version)
		if err := os.MkdirAll(cacheSubdir, 0o755); err != nil {
			t.Fatal(err)
		}
		corruptArchive := filepath.Join(cacheSubdir, "demo.tar.gz")
		corruptNotice := filepath.Join(cacheSubdir, "NOTICE.txt")
		t.Cleanup(func() {
			_ = os.Chmod(cacheSubdir, 0o755)
			_ = os.Chmod(corruptArchive, 0o644)
			_ = os.Chmod(corruptNotice, 0o644)
		})
		// Truncated archive triggers size mismatch.
		if err := os.WriteFile(corruptArchive, tarBytes[:len(tarBytes)/2], 0o444); err != nil {
			t.Fatal(err)
		}
		// Same-size tampered file triggers SHA-256 mismatch.
		badNotice := bytes.Repeat([]byte("X"), len(noticeBytes))
		if err := os.WriteFile(corruptNotice, badNotice, 0o444); err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS != "windows" && os.Geteuid() != 0 {
			if err := os.Chmod(cacheSubdir, 0o555); err != nil {
				t.Fatal(err)
			}
		}

		// Also pass a corrupt single-file -from source to verify it is never deleted.
		fromFile := filepath.Join(t.TempDir(), "user-corrupt.tar.gz")
		fromFileData := []byte("user-owned-bad-file")
		if err := os.WriteFile(fromFile, fromFileData, 0o644); err != nil {
			t.Fatal(err)
		}

		rootDir := t.TempDir()
		var stderr bytes.Buffer
		cfg := managerConfig{
			RootDir:    rootDir,
			CacheDir:   cacheDir,
			FromPath:   fromFile,
			Stdout:     io.Discard,
			Stderr:     &stderr,
			HTTPClient: client,
		}
		if err := cfg.installPackage(context.Background(), pkg); err != nil {
			t.Fatalf("installPackage full download heal failed: %v", err)
		}
		if err := nativedeps.VerifyInstalled(rootDir, pkg); err != nil {
			t.Fatalf("VerifyInstalled failed: %v", err)
		}
		warnText := stderr.String()
		if !strings.Contains(warnText, "ambi-dependencies: removing corrupt cache") ||
			!strings.Contains(warnText, "demo.tar.gz") ||
			!strings.Contains(warnText, "NOTICE.txt") {
			t.Fatalf("expected warnings for both corrupt archive and single file, got: %q", warnText)
		}

		gotFromFile, err := os.ReadFile(fromFile)
		if err != nil || !bytes.Equal(gotFromFile, fromFileData) {
			t.Fatalf("single-file -from source was altered or deleted: err=%v data=%q", err, gotFromFile)
		}

		// The refreshed cache must now satisfy a strictly offline install cleanly.
		offlineRoot := t.TempDir()
		var offlineStderr bytes.Buffer
		offlineCfg := managerConfig{
			RootDir:    offlineRoot,
			CacheDir:   cacheDir,
			DisableNet: true,
			Stdout:     io.Discard,
			Stderr:     &offlineStderr,
		}
		if err := offlineCfg.installPackage(context.Background(), pkg); err != nil {
			t.Fatalf("offline install from healed cache failed: %v", err)
		}
		if offlineStderr.Len() != 0 {
			t.Fatalf("unexpected warnings on healed cache hit: %q", offlineStderr.String())
		}
		if err := nativedeps.VerifyInstalled(offlineRoot, pkg); err != nil {
			t.Fatalf("VerifyInstalled on offline healed install failed: %v", err)
		}
	})

	t.Run("download_heals_corrupt_cache_and_preserves_from_source", func(t *testing.T) {
		soBytes := []byte("dl-healed-payload")
		noticeBytes := []byte("dl-notice-payload")
		pkg, tarBytes, client := makeTarGzPkgAndClient(t, soBytes, noticeBytes)

		cacheDir := t.TempDir()
		cacheSubdir := filepath.Join(cacheDir, pkg.Component, pkg.Version)
		if err := os.MkdirAll(cacheSubdir, 0o755); err != nil {
			t.Fatal(err)
		}
		cachedArchive := filepath.Join(cacheSubdir, "demo.tar.gz")
		cachedNotice := filepath.Join(cacheSubdir, "NOTICE.txt")
		if err := os.WriteFile(cachedArchive, []byte("bad-archive"), 0o444); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(cachedNotice, []byte("bad-notice"), 0o444); err != nil {
			t.Fatal(err)
		}

		fromDir := t.TempDir()
		fromArchive := filepath.Join(fromDir, "demo.tar.gz")
		fromNotice := filepath.Join(fromDir, "NOTICE.txt")
		if err := os.WriteFile(fromArchive, []byte("readonly-from-archive"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fromNotice, []byte("readonly-from-notice"), 0o644); err != nil {
			t.Fatal(err)
		}

		// Dry-run must not mutate or delete corrupt cache files.
		var dryStderr bytes.Buffer
		dryCfg := managerConfig{
			CacheDir:   cacheDir,
			FromPath:   fromDir,
			DryRun:     true,
			Stdout:     io.Discard,
			Stderr:     &dryStderr,
			HTTPClient: client,
		}
		if err := dryCfg.downloadPackage(context.Background(), pkg, cacheDir); err != nil {
			t.Fatalf("downloadPackage -dry-run failed: %v", err)
		}
		if dryStderr.Len() != 0 {
			t.Fatalf("dry-run unexpectedly emitted warnings: %q", dryStderr.String())
		}
		if _, err := os.Stat(cachedArchive); err != nil {
			t.Fatalf("dry-run deleted corrupt cache file: %v", err)
		}

		var stderr bytes.Buffer
		cfg := managerConfig{
			CacheDir:   cacheDir,
			FromPath:   fromDir,
			Stdout:     io.Discard,
			Stderr:     &stderr,
			HTTPClient: client,
		}
		if err := cfg.downloadPackage(context.Background(), pkg, cacheDir); err != nil {
			t.Fatalf("downloadPackage heal failed: %v", err)
		}
		warnText := stderr.String()
		if !strings.Contains(warnText, "ambi-dependencies: removing corrupt cache") ||
			!strings.Contains(warnText, "demo.tar.gz") ||
			!strings.Contains(warnText, "NOTICE.txt") {
			t.Fatalf("expected corrupt cache warnings for archive and notice, got: %q", warnText)
		}
		if err := nativedeps.VerifyFileExact(cachedArchive, sha256Hex(tarBytes), int64(len(tarBytes))); err != nil {
			t.Fatalf("healed archive failed verification: %v", err)
		}
		if err := nativedeps.VerifyFileExact(cachedNotice, sha256Hex(noticeBytes), int64(len(noticeBytes))); err != nil {
			t.Fatalf("healed notice failed verification: %v", err)
		}
		if got, err := os.ReadFile(fromArchive); err != nil || string(got) != "readonly-from-archive" {
			t.Fatalf("-from archive was mutated or deleted: err=%v data=%q", err, got)
		}
		if got, err := os.ReadFile(fromNotice); err != nil || string(got) != "readonly-from-notice" {
			t.Fatalf("-from notice was mutated or deleted: err=%v data=%q", err, got)
		}
	})

	t.Run("concurrent_cache_replacement_preserves_new_inode", func(t *testing.T) {
		dir := t.TempDir()
		root, err := os.OpenRoot(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()

		// 1. Replacement already landed before removeCorruptCacheFileInRoot runs:
		// must return nil without removing or chmodding the new verified inode.
		// Keep the old file writable (0o644) so Windows os.Rename succeeds while
		// setting up the replacement before exercising production code.
		corruptPath := filepath.Join(dir, "demo.tar.gz")
		if err := os.WriteFile(corruptPath, []byte("corrupt-old"), 0o644); err != nil {
			t.Fatal(err)
		}
		oldFI, err := root.Lstat("demo.tar.gz")
		if err != nil {
			t.Fatal(err)
		}
		replacementPath := filepath.Join(dir, "demo.tar.gz.fresh")
		freshBytes := []byte("fresh-verified-replacement")
		if err := os.WriteFile(replacementPath, freshBytes, 0o444); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(replacementPath, corruptPath); err != nil {
			t.Fatal(err)
		}
		if err := removeCorruptCacheFileInRoot(root, "demo.tar.gz", oldFI); err != nil {
			t.Fatalf("removeCorruptCacheFileInRoot after concurrent replacement = %v, want nil", err)
		}
		if got, rerr := os.ReadFile(corruptPath); rerr != nil || !bytes.Equal(got, freshBytes) {
			t.Fatalf("concurrent replacement inode was lost: err=%v data=%q", rerr, got)
		}

		// 2. Concurrent replacement occurs after first Remove fails with ErrPermission:
		// identity re-check must abort before chmod/retry so new inode stays intact.
		racePath := filepath.Join(dir, "race.tar.gz")
		if err := os.WriteFile(racePath, []byte("corrupt-race"), 0o644); err != nil {
			t.Fatal(err)
		}
		raceOldFI, err := root.Lstat("race.tar.gz")
		if err != nil {
			t.Fatal(err)
		}
		origRemove := removeInRootFn
		t.Cleanup(func() { removeInRootFn = origRemove })
		removeCalls := 0
		removeInRootFn = func(r *os.Root, name string) error {
			removeCalls++
			if removeCalls == 1 {
				tmpFresh := filepath.Join(dir, "race.tar.gz.fresh")
				if werr := os.WriteFile(tmpFresh, freshBytes, 0o444); werr != nil {
					t.Fatal(werr)
				}
				if renErr := os.Rename(tmpFresh, racePath); renErr != nil {
					t.Fatal(renErr)
				}
				return os.ErrPermission
			}
			return r.Remove(name)
		}
		if err := removeCorruptCacheFileInRoot(root, "race.tar.gz", raceOldFI); err != nil {
			t.Fatalf("removeCorruptCacheFileInRoot on concurrent retry race = %v, want nil", err)
		}
		if removeCalls != 1 {
			t.Fatalf("remove calls after concurrent inode swap = %d, want 1", removeCalls)
		}
		if got, rerr := os.ReadFile(racePath); rerr != nil || !bytes.Equal(got, freshBytes) {
			t.Fatalf("concurrently replaced file was deleted or modified: err=%v data=%q", rerr, got)
		}
		if fi, serr := os.Stat(racePath); serr != nil || (runtime.GOOS != "windows" && fi.Mode().Perm() != 0o444) {
			t.Fatalf("concurrently replaced file permissions changed: err=%v perm=%o", serr, fi.Mode().Perm())
		}

		// 3. Single read-only file failing first Remove with ErrPermission (e.g.
		// Windows FILE_ATTRIBUTE_READONLY) unlocks file mode and removes on retry.
		origUnlock := needsReadOnlyFileUnlock
		needsReadOnlyFileUnlock = true
		t.Cleanup(func() { needsReadOnlyFileUnlock = origUnlock })
		unlockPath := filepath.Join(dir, "readonly-corrupt.tar.gz")
		if err := os.WriteFile(unlockPath, []byte("corrupt-ro"), 0o444); err != nil {
			t.Fatal(err)
		}
		unlockFI, err := root.Lstat("readonly-corrupt.tar.gz")
		if err != nil {
			t.Fatal(err)
		}
		unlockCalls := 0
		removeInRootFn = func(r *os.Root, name string) error {
			unlockCalls++
			if unlockCalls == 1 {
				return os.ErrPermission
			}
			return r.Remove(name)
		}
		if err := removeCorruptCacheFileInRoot(root, "readonly-corrupt.tar.gz", unlockFI); err != nil {
			t.Fatalf("removeCorruptCacheFileInRoot readonly file unlock retry failed: %v", err)
		}
		if unlockCalls != 2 {
			t.Fatalf("readonly file remove calls = %d, want 2", unlockCalls)
		}
		if _, serr := os.Lstat(unlockPath); !errors.Is(serr, os.ErrNotExist) {
			t.Fatalf("readonly corrupt cache file still exists after unlock retry: %v", serr)
		}
	})

	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		t.Run("unreadable_zero_mode_cache_file_removed_and_healed", func(t *testing.T) {
			pkg, tarBytes, client := makeTarGzPkgAndClient(t, []byte("unreadable-cache-heal"), nil)
			cacheDir := t.TempDir()
			cacheSubdir := filepath.Join(cacheDir, pkg.Component, pkg.Version)
			if err := os.MkdirAll(cacheSubdir, 0o755); err != nil {
				t.Fatal(err)
			}
			unreadableCache := filepath.Join(cacheSubdir, "demo.tar.gz")
			if err := os.WriteFile(unreadableCache, []byte("locked-corrupt"), 0o644); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(unreadableCache, 0o644) })
			if err := os.Chmod(unreadableCache, 0o000); err != nil {
				t.Fatal(err)
			}

			rootDir := t.TempDir()
			var stderr bytes.Buffer
			cfg := managerConfig{
				RootDir:    rootDir,
				CacheDir:   cacheDir,
				Stdout:     io.Discard,
				Stderr:     &stderr,
				HTTPClient: client,
			}
			if err := cfg.installPackage(context.Background(), pkg); err != nil {
				t.Fatalf("installPackage with unreadable cache file failed: %v", err)
			}
			if !strings.Contains(stderr.String(), "ambi-dependencies: removing corrupt cache") {
				t.Fatalf("expected corrupt cache warning for unreadable file, got: %q", stderr.String())
			}
			if err := nativedeps.VerifyFileExact(unreadableCache, sha256Hex(tarBytes), int64(len(tarBytes))); err != nil {
				t.Fatalf("healed cache file verification failed: %v", err)
			}
			if err := nativedeps.VerifyInstalled(rootDir, pkg); err != nil {
				t.Fatalf("VerifyInstalled failed: %v", err)
			}
		})
	}

	if runtime.GOOS != "windows" {
		t.Run("symlink_in_cache_dir_skipped_and_never_deleted", func(t *testing.T) {
			pkg, _, client := makeTarGzPkgAndClient(t, []byte("symlink-cache-skip-payload"), nil)

			outsideDir := t.TempDir()
			outsideFile := filepath.Join(outsideDir, "outside.tar.gz")
			if err := os.WriteFile(outsideFile, []byte("outside-secret"), 0o444); err != nil {
				t.Fatal(err)
			}

			cacheDir := t.TempDir()
			cacheSubdir := filepath.Join(cacheDir, pkg.Component, pkg.Version)
			if err := os.MkdirAll(cacheSubdir, 0o755); err != nil {
				t.Fatal(err)
			}
			cacheLink := filepath.Join(cacheSubdir, "demo.tar.gz")
			if err := os.Symlink(outsideFile, cacheLink); err != nil {
				t.Fatal(err)
			}

			rootDir := t.TempDir()
			var stderr bytes.Buffer
			cfg := managerConfig{
				RootDir:    rootDir,
				CacheDir:   cacheDir,
				Stdout:     io.Discard,
				Stderr:     &stderr,
				HTTPClient: client,
			}
			if err := cfg.installPackage(context.Background(), pkg); err != nil {
				t.Fatalf("installPackage with symlink in CacheDir failed: %v", err)
			}
			if stderr.Len() != 0 {
				t.Fatalf("unexpected corrupt cache warning for symlink: %q", stderr.String())
			}
			fi, err := os.Lstat(cacheLink)
			if err != nil || fi.Mode()&os.ModeSymlink == 0 {
				t.Fatalf("cache symlink was removed or replaced: err=%v fi=%v", err, fi)
			}
			gotOutside, err := os.ReadFile(outsideFile)
			if err != nil || string(gotOutside) != "outside-secret" {
				t.Fatalf("outside symlink target was modified: err=%v data=%q", err, gotOutside)
			}
			outFI, err := os.Stat(outsideFile)
			if err != nil || outFI.Mode().Perm() != 0o444 {
				t.Fatalf("outside symlink target permissions changed: err=%v perm=%o", err, outFI.Mode().Perm())
			}
		})
	}

	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		t.Run("unix_cache_removal_preserves_external_hardlink_mode", func(t *testing.T) {
			externalDir := t.TempDir()
			externalFile := filepath.Join(externalDir, "external.tar.gz")
			if err := os.WriteFile(externalFile, []byte("shared-readonly-inode"), 0o444); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(externalFile, 0o644) })

			cacheSubdir := t.TempDir()
			linkedCache := filepath.Join(cacheSubdir, "corrupt.tar.gz")
			if err := os.Link(externalFile, linkedCache); err != nil {
				t.Skipf("hard links unsupported on temp filesystem: %v", err)
			}
			t.Cleanup(func() { _ = os.Chmod(cacheSubdir, 0o755) })
			if err := os.Chmod(cacheSubdir, 0o555); err != nil {
				t.Fatal(err)
			}

			root, err := os.OpenRoot(cacheSubdir)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			expectedFI, err := root.Lstat("corrupt.tar.gz")
			if err != nil {
				t.Fatal(err)
			}

			if err := removeCorruptCacheFileInRoot(root, "corrupt.tar.gz", expectedFI); err != nil {
				t.Fatalf("removeCorruptCacheFileInRoot on hardlinked cache failed: %v", err)
			}
			if _, err := os.Lstat(linkedCache); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("hardlinked cache entry still exists: %v", err)
			}
			extFI, err := os.Stat(externalFile)
			if err != nil || extFI.Mode().Perm() != 0o444 {
				t.Fatalf("external hardlink permissions changed on Unix cache removal: err=%v perm=%o", err, extFI.Mode().Perm())
			}
		})
	}
}

func TestFromAliasProtectionPreventsWritesToReadOnlySource(t *testing.T) {
	soBytes := []byte("alias-protected-payload")
	tarBytes := buildTestTarGz(t, map[string][]byte{"demo.so": soBytes})
	pkg := nativedeps.Package{
		Component:     "wgpu",
		Target:        "linux/amd64",
		Version:       "v29.0.1.1",
		InstallSubdir: "wgpu/linux-amd64",
		PrimaryFile:   "demo.so",
		PrimarySHA256: sha256Hex(soBytes),
		Archive: nativedeps.Source{
			URL:    "https://heal.test/dl/demo.tar.gz",
			SHA256: sha256Hex(tarBytes),
			Size:   int64(len(tarBytes)),
			Format: nativedeps.FormatTarGz,
		},
		Files: []nativedeps.File{
			{Path: "demo.so", ArchivePath: "demo.so", SHA256: sha256Hex(soBytes), Size: int64(len(soBytes)), Executable: true},
		},
	}
	client := newTestHTTPClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprintf("%d", len(tarBytes)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(tarBytes)
	}))

	t.Run("install_skips_corrupt_deletion_and_cache_writeback_when_cache_aliases_from", func(t *testing.T) {
		// 1. Existing corrupt file inside shared CacheDir == FromPath: neither
		// deleted during cache lookup nor overwritten by writeVerifiedCache.
		sharedDir := t.TempDir()
		subDir := filepath.Join(sharedDir, pkg.Component, pkg.Version)
		if err := os.MkdirAll(subDir, 0o755); err != nil {
			t.Fatal(err)
		}
		corruptPath := filepath.Join(subDir, "demo.tar.gz")
		corruptData := []byte("readonly-from-corrupt-bytes")
		if err := os.WriteFile(corruptPath, corruptData, 0o644); err != nil {
			t.Fatal(err)
		}

		rootDir := t.TempDir()
		var stderr bytes.Buffer
		cfg := managerConfig{
			RootDir:    rootDir,
			CacheDir:   sharedDir,
			FromPath:   sharedDir,
			Stdout:     io.Discard,
			Stderr:     &stderr,
			HTTPClient: client,
		}
		if err := cfg.installPackage(context.Background(), pkg); err != nil {
			t.Fatalf("installPackage with CacheDir == FromPath failed: %v", err)
		}
		if err := nativedeps.VerifyInstalled(rootDir, pkg); err != nil {
			t.Fatalf("VerifyInstalled failed: %v", err)
		}
		if stderr.Len() != 0 {
			t.Fatalf("unexpected cache removal warning when CacheDir aliases -from: %q", stderr.String())
		}
		if got, err := os.ReadFile(corruptPath); err != nil || !bytes.Equal(got, corruptData) {
			t.Fatalf("-from file was modified or deleted during install: err=%v data=%q", err, got)
		}

		// 2. Empty shared CacheDir == FromPath: writeVerifiedCache must not even
		// create subdirectories inside the user's -from directory.
		emptyShared := t.TempDir()
		rootDir2 := t.TempDir()
		cfgEmpty := managerConfig{
			RootDir:    rootDir2,
			CacheDir:   emptyShared,
			FromPath:   emptyShared,
			Stdout:     io.Discard,
			Stderr:     io.Discard,
			HTTPClient: client,
		}
		if err := cfgEmpty.installPackage(context.Background(), pkg); err != nil {
			t.Fatalf("installPackage with empty CacheDir == FromPath failed: %v", err)
		}
		if entries, err := os.ReadDir(emptyShared); err != nil || len(entries) != 0 {
			t.Fatalf("writeVerifiedCache created entries inside -from directory: %v (err=%v)", entries, err)
		}
	})

	t.Run("download_refuses_output_dir_or_target_file_aliasing_from_source", func(t *testing.T) {
		// 1. Directory alias with corrupt file: refused without modifying -from.
		sharedDir := t.TempDir()
		subDir := filepath.Join(sharedDir, pkg.Component, pkg.Version)
		if err := os.MkdirAll(subDir, 0o755); err != nil {
			t.Fatal(err)
		}
		corruptPath := filepath.Join(subDir, "demo.tar.gz")
		corruptData := []byte("do-not-touch-from")
		if err := os.WriteFile(corruptPath, corruptData, 0o644); err != nil {
			t.Fatal(err)
		}
		cfg := managerConfig{
			CacheDir:   sharedDir,
			FromPath:   sharedDir,
			Stdout:     io.Discard,
			Stderr:     io.Discard,
			HTTPClient: client,
		}
		if err := cfg.downloadPackage(context.Background(), pkg, sharedDir); err == nil || !strings.Contains(err.Error(), "-from") {
			t.Fatalf("downloadPackage(outDir == FromPath) = %v, want -from refusal", err)
		}
		if got, err := os.ReadFile(corruptPath); err != nil || !bytes.Equal(got, corruptData) {
			t.Fatalf("-from corrupt file was modified by refused download: err=%v data=%q", err, got)
		}

		// 2. Empty directory alias: refused before creating any subdirectory.
		emptyShared := t.TempDir()
		cfgEmpty := managerConfig{
			CacheDir:   emptyShared,
			FromPath:   emptyShared,
			Stdout:     io.Discard,
			Stderr:     io.Discard,
			HTTPClient: client,
		}
		if err := cfgEmpty.downloadPackage(context.Background(), pkg, emptyShared); err == nil || !strings.Contains(err.Error(), "-from") {
			t.Fatalf("downloadPackage(empty outDir == FromPath) = %v, want -from refusal", err)
		}
		if entries, err := os.ReadDir(emptyShared); err != nil || len(entries) != 0 {
			t.Fatalf("refused download created entries inside -from directory: %v (err=%v)", entries, err)
		}

		// 3. Single-file -from aliasing target file inside outDir: refused without modifying file.
		outDir := t.TempDir()
		targetSub := filepath.Join(outDir, pkg.Component, pkg.Version)
		if err := os.MkdirAll(targetSub, 0o755); err != nil {
			t.Fatal(err)
		}
		targetFile := filepath.Join(targetSub, "demo.tar.gz")
		if err := os.WriteFile(targetFile, corruptData, 0o644); err != nil {
			t.Fatal(err)
		}
		cfgFileAlias := managerConfig{
			CacheDir:   t.TempDir(),
			FromPath:   targetFile,
			Stdout:     io.Discard,
			Stderr:     io.Discard,
			HTTPClient: client,
		}
		if err := cfgFileAlias.downloadPackage(context.Background(), pkg, outDir); err == nil || !strings.Contains(err.Error(), "-from") {
			t.Fatalf("downloadPackage(single-file -from alias) = %v, want -from refusal", err)
		}
		if got, err := os.ReadFile(targetFile); err != nil || !bytes.Equal(got, corruptData) {
			t.Fatalf("single-file -from target was modified: err=%v data=%q", err, got)
		}
	})

	t.Run("nonexistent_descendant_subtree_of_from_protected_while_sibling_prefix_allowed", func(t *testing.T) {
		parent := t.TempDir()
		fromDir := filepath.Join(parent, "src")
		siblingDir := filepath.Join(parent, "src2")
		if err := os.MkdirAll(fromDir, 0o755); err != nil {
			t.Fatal(err)
		}
		descendantCache := filepath.Join(fromDir, "cache")
		descendantOut := filepath.Join(fromDir, "nested", "out")

		// Install must skip writeback to non-existent descendant CacheDir under -from.
		rootDir := t.TempDir()
		cfgInstall := managerConfig{
			RootDir:    rootDir,
			CacheDir:   descendantCache,
			FromPath:   fromDir,
			Stdout:     io.Discard,
			Stderr:     io.Discard,
			HTTPClient: client,
		}
		if err := cfgInstall.installPackage(context.Background(), pkg); err != nil {
			t.Fatalf("installPackage with descendant CacheDir under -from failed: %v", err)
		}
		if entries, err := os.ReadDir(fromDir); err != nil || len(entries) != 0 {
			t.Fatalf("writeVerifiedCache created entries under -from descendant: %v (err=%v)", entries, err)
		}

		// Download must refuse writing into non-existent descendant outDir under -from.
		cfgDL := managerConfig{
			CacheDir:   t.TempDir(),
			FromPath:   fromDir,
			Stdout:     io.Discard,
			Stderr:     io.Discard,
			HTTPClient: client,
		}
		if err := cfgDL.downloadPackage(context.Background(), pkg, descendantOut); err == nil || !strings.Contains(err.Error(), "-from") {
			t.Fatalf("downloadPackage(descendant outDir under -from) = %v, want -from refusal", err)
		}
		if entries, err := os.ReadDir(fromDir); err != nil || len(entries) != 0 {
			t.Fatalf("refused download created entries under -from: %v (err=%v)", entries, err)
		}

		// Sibling directory sharing a lexical name prefix (src2 vs src) must NOT be falsely blocked.
		if err := cfgDL.downloadPackage(context.Background(), pkg, siblingDir); err != nil {
			t.Fatalf("downloadPackage to sibling prefix dir %q falsely rejected: %v", siblingDir, err)
		}
		siblingFile := filepath.Join(siblingDir, pkg.Component, pkg.Version, "demo.tar.gz")
		if err := nativedeps.VerifyFileExact(siblingFile, sha256Hex(tarBytes), int64(len(tarBytes))); err != nil {
			t.Fatalf("sibling download verification failed: %v", err)
		}
	})

	if runtime.GOOS != "windows" {
		t.Run("symlinked_from_subdirs_block_writes_even_before_target_file_exists", func(t *testing.T) {
			// 1. -from/<comp> is a symlink pointing into externalBase/<comp>, and target file does not exist yet.
			externalBase := t.TempDir()
			externalComp := filepath.Join(externalBase, pkg.Component)
			if err := os.MkdirAll(externalComp, 0o755); err != nil {
				t.Fatal(err)
			}
			fromDir := t.TempDir()
			if err := os.Symlink(externalComp, filepath.Join(fromDir, pkg.Component)); err != nil {
				t.Fatal(err)
			}

			cfgInstall := managerConfig{
				RootDir:    t.TempDir(),
				CacheDir:   externalBase,
				FromPath:   fromDir,
				Stdout:     io.Discard,
				Stderr:     io.Discard,
				HTTPClient: client,
			}
			if err := cfgInstall.installPackage(context.Background(), pkg); err != nil {
				t.Fatalf("installPackage with symlinked -from/<comp> failed: %v", err)
			}
			if entries, err := os.ReadDir(externalComp); err != nil || len(entries) != 0 {
				t.Fatalf("writeVerifiedCache wrote through symlinked -from/<comp>: %v (err=%v)", entries, err)
			}

			cfgDL := managerConfig{
				CacheDir:   t.TempDir(),
				FromPath:   fromDir,
				Stdout:     io.Discard,
				Stderr:     io.Discard,
				HTTPClient: client,
			}
			if err := cfgDL.downloadPackage(context.Background(), pkg, externalBase); err == nil || !strings.Contains(err.Error(), "-from") {
				t.Fatalf("downloadPackage through symlinked -from/<comp> = %v, want -from refusal", err)
			}

			// 2. -from/<comp>/<ver> is a symlink pointing into externalVerBase/<comp>/<ver>.
			externalVerBase := t.TempDir()
			externalVer := filepath.Join(externalVerBase, pkg.Component, pkg.Version)
			if err := os.MkdirAll(externalVer, 0o755); err != nil {
				t.Fatal(err)
			}
			fromDirVer := t.TempDir()
			if err := os.MkdirAll(filepath.Join(fromDirVer, pkg.Component), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(externalVer, filepath.Join(fromDirVer, pkg.Component, pkg.Version)); err != nil {
				t.Fatal(err)
			}
			cfgDLVer := managerConfig{
				CacheDir:   t.TempDir(),
				FromPath:   fromDirVer,
				Stdout:     io.Discard,
				Stderr:     io.Discard,
				HTTPClient: client,
			}
			if err := cfgDLVer.downloadPackage(context.Background(), pkg, externalVerBase); err == nil || !strings.Contains(err.Error(), "-from") {
				t.Fatalf("downloadPackage through symlinked -from/<comp>/<ver> = %v, want -from refusal", err)
			}
			if entries, err := os.ReadDir(externalVer); err != nil || len(entries) != 0 {
				t.Fatalf("refused download wrote through symlinked -from/<comp>/<ver>: %v (err=%v)", entries, err)
			}
		})

		t.Run("raw_symlink_parent_traversal_output_path_refused", func(t *testing.T) {
			// Build /real/from/sub and /other/link -> /real/from/sub, then pass
			// outDir = "/other/link/.." which OS resolves to /real/from whereas
			// lexical Clean would wrongly collapse it to /other.
			realFrom := t.TempDir()
			realSub := filepath.Join(realFrom, "sub")
			if err := os.MkdirAll(realSub, 0o755); err != nil {
				t.Fatal(err)
			}
			otherDir := t.TempDir()
			linkPath := filepath.Join(otherDir, "link")
			if err := os.Symlink(realSub, linkPath); err != nil {
				t.Fatal(err)
			}
			rawTraversalOut := linkPath + string(filepath.Separator) + ".."

			cfg := managerConfig{
				CacheDir:   t.TempDir(),
				FromPath:   realFrom,
				Stdout:     io.Discard,
				Stderr:     io.Discard,
				HTTPClient: client,
			}
			if err := cfg.downloadPackage(context.Background(), pkg, rawTraversalOut); err == nil || !strings.Contains(err.Error(), "-from") {
				t.Fatalf("downloadPackage(%q) = %v, want -from refusal", rawTraversalOut, err)
			}
			if _, err := os.Stat(filepath.Join(realFrom, pkg.Component)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("raw symlink/.. traversal wrote inside -from: err=%v", err)
			}
		})
	}

	t.Run("hardlinked_target_file_aliases_from_source", func(t *testing.T) {
		base := t.TempDir()
		fromDir := filepath.Join(base, "from")
		outDir := filepath.Join(base, "out")
		outSub := filepath.Join(outDir, pkg.Component, pkg.Version)
		if err := os.MkdirAll(fromDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(outSub, 0o755); err != nil {
			t.Fatal(err)
		}
		fromFile := filepath.Join(fromDir, "demo.tar.gz")
		corruptData := []byte("hardlinked-from-bytes")
		if err := os.WriteFile(fromFile, corruptData, 0o644); err != nil {
			t.Fatal(err)
		}
		outFile := filepath.Join(outSub, "demo.tar.gz")
		if err := os.Link(fromFile, outFile); err != nil {
			t.Skipf("hard links unsupported on temp filesystem: %v", err)
		}

		cfg := managerConfig{
			CacheDir:   t.TempDir(),
			FromPath:   fromDir,
			Stdout:     io.Discard,
			Stderr:     io.Discard,
			HTTPClient: client,
		}
		if err := cfg.downloadPackage(context.Background(), pkg, outDir); err == nil || !strings.Contains(err.Error(), "-from") {
			t.Fatalf("downloadPackage over hardlinked -from target = %v, want -from refusal", err)
		}
		if got, err := os.ReadFile(fromFile); err != nil || !bytes.Equal(got, corruptData) {
			t.Fatalf("hardlinked -from file was altered: err=%v data=%q", err, got)
		}
	})

	t.Run("case_insensitive_volume_symlink_ancestors_and_parent_traversal_edges", func(t *testing.T) {
		parent := t.TempDir()
		fromDir := filepath.Join(parent, "FromMixedCase")
		if err := os.MkdirAll(fromDir, 0o755); err != nil {
			t.Fatal(err)
		}

		// 1. On case-insensitive volumes (e.g. macOS APFS), different-case
		// CacheDir and outDir referencing the same -from dir must be blocked.
		lowerFrom := filepath.Join(parent, "frommixedcase")
		if fi1, err1 := os.Stat(fromDir); err1 == nil {
			if fi2, err2 := os.Stat(lowerFrom); err2 == nil && os.SameFile(fi1, fi2) {
				lowerDescendant := filepath.Join(lowerFrom, "nested-cache")
				cfgCaseInstall := managerConfig{
					RootDir:    t.TempDir(),
					CacheDir:   lowerDescendant,
					FromPath:   fromDir,
					Stdout:     io.Discard,
					Stderr:     io.Discard,
					HTTPClient: client,
				}
				if err := cfgCaseInstall.installPackage(context.Background(), pkg); err != nil {
					t.Fatalf("installPackage with case-aliased CacheDir failed: %v", err)
				}
				if entries, err := os.ReadDir(fromDir); err != nil || len(entries) != 0 {
					t.Fatalf("writeVerifiedCache wrote into case-aliased -from dir: %v (err=%v)", entries, err)
				}
				cfgCaseDL := managerConfig{
					CacheDir:   t.TempDir(),
					FromPath:   fromDir,
					Stdout:     io.Discard,
					Stderr:     io.Discard,
					HTTPClient: client,
				}
				if err := cfgCaseDL.downloadPackage(context.Background(), pkg, lowerDescendant); err == nil || !strings.Contains(err.Error(), "-from") {
					t.Fatalf("downloadPackage to case-aliased -from descendant = %v, want -from refusal", err)
				}
			}
		}

		// 2. Non-existent descendant with trailing ".." ("<from>/new/../../out")
		// is blocked because its longest existing prefix is <from>, while
		// "<from>/../out" (where "<from>/.." exists as parent) is NOT falsely blocked.
		cfgDL := managerConfig{
			CacheDir:   t.TempDir(),
			FromPath:   fromDir,
			Stdout:     io.Discard,
			Stderr:     io.Discard,
			HTTPClient: client,
		}
		sep := string(filepath.Separator)
		nonexistentEscape := fromDir + sep + "new" + sep + ".." + sep + ".." + sep + "out"
		if err := cfgDL.downloadPackage(context.Background(), pkg, nonexistentEscape); err == nil || !strings.Contains(err.Error(), "-from") {
			t.Fatalf("downloadPackage(%q) = %v, want -from refusal", nonexistentEscape, err)
		}
		validSiblingOut := fromDir + sep + ".." + sep + "allowed-out"
		if err := cfgDL.downloadPackage(context.Background(), pkg, validSiblingOut); err != nil {
			t.Fatalf("downloadPackage(%q) falsely rejected: %v", validSiblingOut, err)
		}
		allowedFile := filepath.Join(parent, "allowed-out", pkg.Component, pkg.Version, "demo.tar.gz")
		if err := nativedeps.VerifyFileExact(allowedFile, sha256Hex(tarBytes), int64(len(tarBytes))); err != nil {
			t.Fatalf("allowed sibling download verification failed: %v", err)
		}

		if runtime.GOOS != "windows" {
			// 3. Cross-directory symlink into an interior subdir of -from:
			// /dirA/sub/new where sub -> <from>/inside must still walk up to <from>.
			insideDir := filepath.Join(fromDir, "inside")
			if err := os.MkdirAll(insideDir, 0o755); err != nil {
				t.Fatal(err)
			}
			dirA := filepath.Join(parent, "dirA")
			if err := os.MkdirAll(dirA, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(insideDir, filepath.Join(dirA, "sub")); err != nil {
				t.Fatal(err)
			}
			crossLinkOut := filepath.Join(dirA, "sub", "new")
			if err := cfgDL.downloadPackage(context.Background(), pkg, crossLinkOut); err == nil || !strings.Contains(err.Error(), "-from") {
				t.Fatalf("downloadPackage through cross-dir symlink into -from = %v, want -from refusal", err)
			}

			// 4. Intermediate 0o000 directory inside -from must not hide the -from ancestor.
			if os.Geteuid() != 0 {
				lockedDir := filepath.Join(fromDir, "locked")
				if err := os.MkdirAll(lockedDir, 0o755); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(lockedDir, 0o755) })
				if err := os.Chmod(lockedDir, 0o000); err != nil {
					t.Fatal(err)
				}
				belowLocked := filepath.Join(lockedDir, "sub")
				aliased, aliasErr := cfgDL.aliasesFromPath(belowLocked, pkg, "demo.tar.gz")
				if aliasErr != nil || !aliased {
					t.Fatalf("aliasesFromPath(%q) = (%v, %v), want (true, nil) through intermediate 0o000 dir", belowLocked, aliased, aliasErr)
				}
				cfgLockedInstall := managerConfig{
					RootDir:    belowLocked,
					CacheDir:   t.TempDir(),
					FromPath:   fromDir,
					Stdout:     io.Discard,
					Stderr:     io.Discard,
					HTTPClient: client,
				}
				if err := cfgLockedInstall.installPackage(context.Background(), pkg); err == nil || !strings.Contains(err.Error(), "-from") {
					t.Fatalf("installPackage below 0o000 dir inside -from = %v, want -from refusal", err)
				}
			}
		}
	})

	t.Run("install_refuses_bidirectional_overlap_with_from_source", func(t *testing.T) {
		// 1. Install target falls inside read-only -from directory tree.
		fromDir := t.TempDir()
		nestedRoot := filepath.Join(fromDir, "workspace")
		cfgIntoFrom := managerConfig{
			RootDir:    nestedRoot,
			CacheDir:   t.TempDir(),
			FromPath:   fromDir,
			Stdout:     io.Discard,
			Stderr:     io.Discard,
			HTTPClient: client,
		}
		if err := cfgIntoFrom.installPackage(context.Background(), pkg); err == nil || !strings.Contains(err.Error(), "-from") {
			t.Fatalf("installPackage into -from dir = %v, want -from refusal", err)
		}
		if entries, err := os.ReadDir(fromDir); err != nil || len(entries) != 0 {
			t.Fatalf("refused install created entries inside -from dir: %v (err=%v)", entries, err)
		}

		// 2. -from directory or single file lives inside the existing install directory
		// that publishPackageAtomically would replace.
		rootDir := t.TempDir()
		destDir := nativedeps.InstallDir(rootDir, pkg)
		if err := os.MkdirAll(destDir, 0o755); err != nil {
			t.Fatal(err)
		}
		fromFileInsideDest := filepath.Join(destDir, "demo.tar.gz")
		if err := os.WriteFile(fromFileInsideDest, tarBytes, 0o644); err != nil {
			t.Fatal(err)
		}
		cfgFromFileInDest := managerConfig{
			RootDir:    rootDir,
			CacheDir:   t.TempDir(),
			FromPath:   fromFileInsideDest,
			Force:      true,
			DisableNet: true,
			Stdout:     io.Discard,
			Stderr:     io.Discard,
		}
		if err := cfgFromFileInDest.installPackage(context.Background(), pkg); err == nil || !strings.Contains(err.Error(), "-from") {
			t.Fatalf("installPackage with -from file inside destDir = %v, want -from refusal", err)
		}
		if got, err := os.ReadFile(fromFileInsideDest); err != nil || !bytes.Equal(got, tarBytes) {
			t.Fatalf("-from file inside destDir was removed or altered: err=%v len=%d", err, len(got))
		}

		cfgFromDirIsDest := managerConfig{
			RootDir:    rootDir,
			CacheDir:   t.TempDir(),
			FromPath:   destDir,
			Force:      true,
			DisableNet: true,
			Stdout:     io.Discard,
			Stderr:     io.Discard,
		}
		if err := cfgFromDirIsDest.installPackage(context.Background(), pkg); err == nil || !strings.Contains(err.Error(), "-from") {
			t.Fatalf("installPackage with -from dir == destDir = %v, want -from refusal", err)
		}
	})

	t.Run("install_refuses_raw_root_traversal_and_lockfile_overlap", func(t *testing.T) {
		parent := t.TempDir()
		fromDir := filepath.Join(parent, "from-source")
		if err := os.MkdirAll(fromDir, 0o755); err != nil {
			t.Fatal(err)
		}
		sep := string(filepath.Separator)

		// 1. Raw RootDir traversal "<from>/new/../../outside" must be blocked
		// before filepath.Join collapses the leading <from> prefix.
		rawEscapeRoot := fromDir + sep + "new" + sep + ".." + sep + ".." + sep + "outside"
		cfgRawEscape := managerConfig{
			RootDir:    rawEscapeRoot,
			CacheDir:   t.TempDir(),
			FromPath:   fromDir,
			Stdout:     io.Discard,
			Stderr:     io.Discard,
			HTTPClient: client,
		}
		if err := cfgRawEscape.installPackage(context.Background(), pkg); err == nil || !strings.Contains(err.Error(), "-from") {
			t.Fatalf("installPackage(%q) = %v, want -from refusal", rawEscapeRoot, err)
		}
		if entries, err := os.ReadDir(fromDir); err != nil || len(entries) != 0 {
			t.Fatalf("refused raw traversal install created entries in -from: %v (err=%v)", entries, err)
		}

		// 2. Raw symlink/.. RootDir resolving back into -from must be blocked.
		if runtime.GOOS != "windows" {
			inside := filepath.Join(fromDir, "inside")
			if err := os.MkdirAll(inside, 0o755); err != nil {
				t.Fatal(err)
			}
			linkToInside := filepath.Join(parent, "link-inside")
			if err := os.Symlink(inside, linkToInside); err != nil {
				t.Fatal(err)
			}
			symlinkParentRoot := linkToInside + sep + ".."
			cfgSymlinkParent := managerConfig{
				RootDir:    symlinkParentRoot,
				CacheDir:   t.TempDir(),
				FromPath:   fromDir,
				Stdout:     io.Discard,
				Stderr:     io.Discard,
				HTTPClient: client,
			}
			if err := cfgSymlinkParent.installPackage(context.Background(), pkg); err == nil || !strings.Contains(err.Error(), "-from") {
				t.Fatalf("installPackage(%q) = %v, want -from refusal", symlinkParentRoot, err)
			}
			if entries, err := os.ReadDir(fromDir); err != nil || len(entries) != 1 || entries[0].Name() != "inside" {
				t.Fatalf("refused symlink/.. install modified -from: %v (err=%v)", entries, err)
			}
		}

		// 3. Single-file -from pointing directly to the component lock file.
		lockRoot := t.TempDir()
		locksDir := filepath.Join(lockRoot, "third_party", ".locks")
		if err := os.MkdirAll(locksDir, 0o755); err != nil {
			t.Fatal(err)
		}
		lockFile := filepath.Join(locksDir, "wgpu-linux-amd64.lock")
		if err := os.WriteFile(lockFile, tarBytes, 0o644); err != nil {
			t.Fatal(err)
		}
		cfgLockFrom := managerConfig{
			RootDir:    lockRoot,
			CacheDir:   t.TempDir(),
			FromPath:   lockFile,
			DisableNet: true,
			Stdout:     io.Discard,
			Stderr:     io.Discard,
		}
		if err := cfgLockFrom.installPackage(context.Background(), pkg); err == nil || !strings.Contains(err.Error(), "-from") {
			t.Fatalf("installPackage with -from == lock file = %v, want -from refusal", err)
		}
		if got, err := os.ReadFile(lockFile); err != nil || !bytes.Equal(got, tarBytes) {
			t.Fatalf("lock file -from source was altered: err=%v len=%d", err, len(got))
		}

		// 4. Unconditional reverse check catches -from inside a 0o000 destDir.
		if runtime.GOOS != "windows" && os.Geteuid() != 0 {
			lockedRoot := t.TempDir()
			destDir := nativedeps.InstallDir(lockedRoot, pkg)
			if err := os.MkdirAll(destDir, 0o755); err != nil {
				t.Fatal(err)
			}
			fromInsideLocked := filepath.Join(destDir, "demo.tar.gz")
			if err := os.WriteFile(fromInsideLocked, tarBytes, 0o644); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(destDir, 0o755) })
			if err := os.Chmod(destDir, 0o000); err != nil {
				t.Fatal(err)
			}
			cfgLockedReverse := managerConfig{
				RootDir:    lockedRoot,
				CacheDir:   t.TempDir(),
				FromPath:   fromInsideLocked,
				Force:      true,
				DisableNet: true,
				Stdout:     io.Discard,
				Stderr:     io.Discard,
			}
			if err := cfgLockedReverse.installPackage(context.Background(), pkg); err == nil || !strings.Contains(err.Error(), "-from") {
				t.Fatalf("installPackage with -from inside 0o000 destDir = %v, want -from refusal", err)
			}
			if err := os.Chmod(destDir, 0o755); err != nil {
				t.Fatal(err)
			}
			if got, err := os.ReadFile(fromInsideLocked); err != nil || !bytes.Equal(got, tarBytes) {
				t.Fatalf("-from file inside 0o000 destDir was altered: err=%v len=%d", err, len(got))
			}
		}
	})

	if runtime.GOOS != "windows" {
		t.Run("install_refuses_from_subdirs_and_extra_download_symlinks_into_dest", func(t *testing.T) {
			extraBytes := []byte("extra-download-payload")
			pkgWithExtra := pkg
			pkgWithExtra.Files = append(append([]nativedeps.File(nil), pkg.Files...), nativedeps.File{
				Path:        "extra.txt",
				DownloadURL: "https://heal.test/dl/extra.txt",
				SHA256:      sha256Hex(extraBytes),
				Size:        int64(len(extraBytes)),
			})

			newDestRoot := func(t *testing.T) (string, string) {
				t.Helper()
				r := t.TempDir()
				d := nativedeps.InstallDir(r, pkgWithExtra)
				if err := os.MkdirAll(d, 0o755); err != nil {
					t.Fatal(err)
				}
				return r, d
			}

			// 1. -from/<comp> symlink pointing to destDir.
			r1, d1 := newDestRoot(t)
			fromCompLink := t.TempDir()
			if err := os.Symlink(d1, filepath.Join(fromCompLink, pkgWithExtra.Component)); err != nil {
				t.Fatal(err)
			}
			cfg1 := managerConfig{RootDir: r1, CacheDir: t.TempDir(), FromPath: fromCompLink, Force: true, DisableNet: true, Stdout: io.Discard, Stderr: io.Discard}
			if err := cfg1.installPackage(context.Background(), pkgWithExtra); err == nil || !strings.Contains(err.Error(), "-from") {
				t.Fatalf("installPackage with -from/<comp> symlink -> destDir = %v, want -from refusal", err)
			}

			// 2. -from/<comp>/<ver> symlink pointing to destDir.
			r2, d2 := newDestRoot(t)
			fromVerLink := t.TempDir()
			if err := os.MkdirAll(filepath.Join(fromVerLink, pkgWithExtra.Component), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(d2, filepath.Join(fromVerLink, pkgWithExtra.Component, pkgWithExtra.Version)); err != nil {
				t.Fatal(err)
			}
			cfg2 := managerConfig{RootDir: r2, CacheDir: t.TempDir(), FromPath: fromVerLink, Force: true, DisableNet: true, Stdout: io.Discard, Stderr: io.Discard}
			if err := cfg2.installPackage(context.Background(), pkgWithExtra); err == nil || !strings.Contains(err.Error(), "-from") {
				t.Fatalf("installPackage with -from/<comp>/<ver> symlink -> destDir = %v, want -from refusal", err)
			}

			// 3. -from/<extra.txt> dangling symlink pointing inside destDir
			// exercises extra DownloadURL collection and resolveSymlinkStep.
			r3, d3 := newDestRoot(t)
			fromExtraLink := t.TempDir()
			if err := os.Symlink(filepath.Join(d3, "missing", "extra.txt"), filepath.Join(fromExtraLink, "extra.txt")); err != nil {
				t.Fatal(err)
			}
			cfg3 := managerConfig{RootDir: r3, CacheDir: t.TempDir(), FromPath: fromExtraLink, Force: true, DisableNet: true, Stdout: io.Discard, Stderr: io.Discard}
			if err := cfg3.installPackage(context.Background(), pkgWithExtra); err == nil || !strings.Contains(err.Error(), "-from") {
				t.Fatalf("installPackage with -from/extra.txt dangling symlink into destDir = %v, want -from refusal", err)
			}

			// 4. Nested -from/<comp>/<ver>/demo.tar.gz existing file inside destDir.
			r4, d4 := newDestRoot(t)
			fromNestedVer := t.TempDir()
			verDir := filepath.Join(fromNestedVer, pkgWithExtra.Component, pkgWithExtra.Version)
			if err := os.MkdirAll(verDir, 0o755); err != nil {
				t.Fatal(err)
			}
			destArchive := filepath.Join(d4, "demo.tar.gz")
			if err := os.WriteFile(destArchive, tarBytes, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(destArchive, filepath.Join(verDir, "demo.tar.gz")); err != nil {
				t.Fatal(err)
			}
			cfg4 := managerConfig{RootDir: r4, CacheDir: t.TempDir(), FromPath: fromNestedVer, Force: true, DisableNet: true, Stdout: io.Discard, Stderr: io.Discard}
			if err := cfg4.installPackage(context.Background(), pkgWithExtra); err == nil || !strings.Contains(err.Error(), "-from") {
				t.Fatalf("installPackage with -from/<comp>/<ver>/demo.tar.gz symlink -> destDir = %v, want -from refusal", err)
			}

			// 5. Flat -from containing a regular file named after pkg.Component
			// must NOT trigger false ENOTDIR and must install cleanly.
			flatFrom := t.TempDir()
			if err := os.WriteFile(filepath.Join(flatFrom, pkg.Component), []byte("marker"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(flatFrom, "demo.tar.gz"), tarBytes, 0o644); err != nil {
				t.Fatal(err)
			}
			flatRoot := t.TempDir()
			cfgFlat := managerConfig{RootDir: flatRoot, CacheDir: t.TempDir(), FromPath: flatFrom, DisableNet: true, Stdout: io.Discard, Stderr: io.Discard}
			if err := cfgFlat.installPackage(context.Background(), pkg); err != nil {
				t.Fatalf("flat -from with component-named regular file failed: %v", err)
			}
			if err := nativedeps.VerifyInstalled(flatRoot, pkg); err != nil {
				t.Fatalf("VerifyInstalled after flat -from install failed: %v", err)
			}
		})
	}

	t.Run("recover_backup_refuses_from_overlap", func(t *testing.T) {
		// 1. Unique .backup-<target>-* equals -from directory itself.
		root1 := t.TempDir()
		compDir1 := filepath.Join(root1, "third_party", pkg.Component)
		backupDir1 := filepath.Join(compDir1, ".backup-linux-amd64-aaa")
		if err := os.MkdirAll(backupDir1, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(backupDir1, "demo.tar.gz"), tarBytes, 0o644); err != nil {
			t.Fatal(err)
		}
		cfg1 := managerConfig{
			RootDir:    root1,
			CacheDir:   t.TempDir(),
			FromPath:   backupDir1,
			DisableNet: true,
			Stdout:     io.Discard,
			Stderr:     io.Discard,
		}
		err := cfg1.installPackage(context.Background(), pkg)
		if err == nil || !strings.Contains(err.Error(), "recover backup") || !strings.Contains(err.Error(), "-from") {
			t.Fatalf("installPackage with -from == .backup dir = %v, want recover backup -from refusal", err)
		}
		if _, serr := os.Lstat(backupDir1); serr != nil {
			t.Fatalf("backup directory was moved despite -from overlap refusal: %v", serr)
		}
		if _, serr := os.Lstat(nativedeps.InstallDir(root1, pkg)); !errors.Is(serr, os.ErrNotExist) {
			t.Fatalf("target install dir was created despite backup refusal: %v", serr)
		}

		// 2. Unique 0o000 .backup-<target>-* contains -from source file.
		if runtime.GOOS != "windows" && os.Geteuid() != 0 {
			root2 := t.TempDir()
			compDir2 := filepath.Join(root2, "third_party", pkg.Component)
			backupDir2 := filepath.Join(compDir2, ".backup-linux-amd64-bbb")
			if err := os.MkdirAll(backupDir2, 0o755); err != nil {
				t.Fatal(err)
			}
			fromInsideBackup := filepath.Join(backupDir2, "demo.tar.gz")
			if err := os.WriteFile(fromInsideBackup, tarBytes, 0o644); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(backupDir2, 0o755) })
			if err := os.Chmod(backupDir2, 0o000); err != nil {
				t.Fatal(err)
			}
			cfg2 := managerConfig{
				RootDir:    root2,
				CacheDir:   t.TempDir(),
				FromPath:   fromInsideBackup,
				DisableNet: true,
				Stdout:     io.Discard,
				Stderr:     io.Discard,
			}
			err := cfg2.installPackage(context.Background(), pkg)
			if err == nil || !strings.Contains(err.Error(), "recover backup") || !strings.Contains(err.Error(), "-from") {
				t.Fatalf("installPackage with -from inside 0o000 .backup dir = %v, want recover backup -from refusal", err)
			}
			if _, serr := os.Lstat(backupDir2); serr != nil {
				t.Fatalf("0o000 backup directory was moved despite -from overlap refusal: %v", serr)
			}
			if _, serr := os.Lstat(nativedeps.InstallDir(root2, pkg)); !errors.Is(serr, os.ErrNotExist) {
				t.Fatalf("target install dir was created despite 0o000 backup refusal: %v", serr)
			}
		}
	})

	t.Run("path_resolution_errors_fail_closed_without_misreporting_from", func(t *testing.T) {
		fromDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(fromDir, "demo.tar.gz"), tarBytes, 0o644); err != nil {
			t.Fatal(err)
		}

		// 1. ENAMETOOLONG directly under an existing directory fails closed on
		// installPackage and skips writeVerifiedCache without creating entries
		// inside -from or misreporting a -from overlap error.
		tooLongPath := filepath.Join(fromDir, strings.Repeat("a", 300), "sub")
		cfgTooLongInstall := managerConfig{
			RootDir:    tooLongPath,
			CacheDir:   t.TempDir(),
			FromPath:   fromDir,
			DisableNet: true,
			Stdout:     io.Discard,
			Stderr:     io.Discard,
		}
		if err := cfgTooLongInstall.installPackage(context.Background(), pkg); err == nil || strings.Contains(err.Error(), "-from") {
			t.Fatalf("installPackage with overlong path = %v, want non-from resolution error", err)
		}
		snapPath := filepath.Join(t.TempDir(), "snap.tar.gz")
		if err := os.WriteFile(snapPath, tarBytes, 0o644); err != nil {
			t.Fatal(err)
		}
		snapF, err := os.Open(snapPath)
		if err != nil {
			t.Fatal(err)
		}
		defer snapF.Close()
		cfgTooLongCache := managerConfig{
			CacheDir: tooLongPath,
			FromPath: fromDir,
			Stdout:   io.Discard,
			Stderr:   io.Discard,
		}
		cfgTooLongCache.writeVerifiedCache(pkg, pkg.Archive, snapF, int64(len(tarBytes)))
		if entries, rerr := os.ReadDir(fromDir); rerr != nil || len(entries) != 1 || entries[0].Name() != "demo.tar.gz" {
			t.Fatalf("overlong path unexpectedly modified -from dir: %v (err=%v)", entries, rerr)
		}

		// 2. Existing regular file as RootDir / outDir / ENOTDIR preserves
		// underlying non-directory error and never misreports -from.
		regFile := filepath.Join(t.TempDir(), "not-a-dir")
		if err := os.WriteFile(regFile, []byte("file"), 0o644); err != nil {
			t.Fatal(err)
		}
		cfgRegRoot := managerConfig{
			RootDir:    regFile,
			CacheDir:   t.TempDir(),
			FromPath:   fromDir,
			DisableNet: true,
			Stdout:     io.Discard,
			Stderr:     io.Discard,
		}
		if err := cfgRegRoot.installPackage(context.Background(), pkg); err == nil || !strings.Contains(err.Error(), "is not a directory") || strings.Contains(err.Error(), "-from") {
			t.Fatalf("installPackage with regular-file RootDir = %v, want is-not-a-directory error", err)
		}
		cfgRegDL := managerConfig{
			CacheDir:   t.TempDir(),
			FromPath:   fromDir,
			DisableNet: true,
			Stdout:     io.Discard,
			Stderr:     io.Discard,
		}
		if aliased, aerr := cfgRegDL.aliasesFromPath(regFile, pkg, "demo.tar.gz"); aerr != nil || aliased {
			t.Fatalf("aliasesFromPath(regularFile) = (%v, %v), want (false, nil)", aliased, aerr)
		}
		if err := cfgRegDL.downloadPackage(context.Background(), pkg, regFile); err == nil || !strings.Contains(err.Error(), "is not a directory") || strings.Contains(err.Error(), "-from") {
			t.Fatalf("downloadPackage with regular-file outDir = %v, want is-not-a-directory error", err)
		}
		cfgENOTDIR := managerConfig{
			RootDir:    filepath.Join(regFile, "child"),
			CacheDir:   t.TempDir(),
			FromPath:   fromDir,
			DisableNet: true,
			Stdout:     io.Discard,
			Stderr:     io.Discard,
		}
		if err := cfgENOTDIR.installPackage(context.Background(), pkg); err == nil || strings.Contains(err.Error(), "-from") {
			t.Fatalf("installPackage with ENOTDIR RootDir = %v, want underlying ENOTDIR error", err)
		}

		// 3. Injected evalSymlinksFn failures fail closed across downloadPackage,
		// installPackage, removeUnusableCacheEntry, and checkBackupFromOverlap.
		simEvalErr := errors.New("simulated eval failure")
		t.Run("eval_symlinks_failure_fails_closed", func(t *testing.T) {
			origEval := evalSymlinksFn
			t.Cleanup(func() { evalSymlinksFn = origEval })

			evalSymlinksFn = func(string) (string, error) { return "", simEvalErr }
			dlOut := t.TempDir()
			cfgDL := managerConfig{
				CacheDir:   t.TempDir(),
				FromPath:   fromDir,
				Stdout:     io.Discard,
				Stderr:     io.Discard,
				HTTPClient: client,
			}
			if err := cfgDL.downloadPackage(context.Background(), pkg, dlOut); !errors.Is(err, simEvalErr) || !strings.Contains(err.Error(), "resolve output path") || strings.Contains(err.Error(), "-from") {
				t.Fatalf("downloadPackage with evalSymlinks failure = %v, want wrapped resolve output path error", err)
			}

			cfgInst := managerConfig{
				RootDir:    t.TempDir(),
				CacheDir:   t.TempDir(),
				FromPath:   fromDir,
				DisableNet: true,
				Stdout:     io.Discard,
				Stderr:     io.Discard,
			}
			if err := cfgInst.installPackage(context.Background(), pkg); !errors.Is(err, simEvalErr) || strings.Contains(err.Error(), "-from") {
				t.Fatalf("installPackage with evalSymlinks failure = %v, want simulated eval failure without -from", err)
			}

			// Conservative cache removal skips deletion when aliasesFromPath errors.
			cacheSubdir := t.TempDir()
			cacheFile := filepath.Join(cacheSubdir, "demo.tar.gz")
			if err := os.WriteFile(cacheFile, []byte("corrupt"), 0o644); err != nil {
				t.Fatal(err)
			}
			cacheSubRoot, err := os.OpenRoot(cacheSubdir)
			if err != nil {
				t.Fatal(err)
			}
			defer cacheSubRoot.Close()
			cFI, err := cacheSubRoot.Lstat("demo.tar.gz")
			if err != nil {
				t.Fatal(err)
			}
			var warnBuf bytes.Buffer
			cfgCacheErr := managerConfig{CacheDir: cacheSubdir, FromPath: fromDir, Stderr: &warnBuf}
			cfgCacheErr.removeUnusableCacheEntry(cacheSubRoot, pkg, "demo.tar.gz", cacheFile, cFI, nil, errSourceCorrupt)
			if _, serr := os.Lstat(cacheFile); serr != nil {
				t.Fatalf("corrupt cache file was deleted despite aliasesFromPath error: %v", serr)
			}
			if warnBuf.Len() != 0 {
				t.Fatalf("unexpected removal warning when aliasesFromPath erred: %q", warnBuf.String())
			}

			// evalSymlinksFn failing specifically on backup path fails closed in checkBackupFromOverlap.
			backupRoot := t.TempDir()
			backupDir := filepath.Join(backupRoot, "third_party", pkg.Component, ".backup-linux-amd64-eval")
			if err := os.MkdirAll(backupDir, 0o755); err != nil {
				t.Fatal(err)
			}
			evalSymlinksFn = func(p string) (string, error) {
				if strings.Contains(p, ".backup-linux-amd64-eval") {
					return "", simEvalErr
				}
				return origEval(p)
			}
			cfgBackupEval := managerConfig{
				RootDir:    backupRoot,
				CacheDir:   t.TempDir(),
				FromPath:   fromDir,
				DisableNet: true,
				Stdout:     io.Discard,
				Stderr:     io.Discard,
			}
			if err := cfgBackupEval.installPackage(context.Background(), pkg); !errors.Is(err, simEvalErr) || strings.Contains(err.Error(), "-from") {
				t.Fatalf("installPackage with backup evalSymlinks failure = %v, want simulated eval failure", err)
			}
			if _, serr := os.Lstat(backupDir); serr != nil {
				t.Fatalf("backup directory was moved despite evalSymlinks failure: %v", serr)
			}
		})

		// 4. Symlink cycle (ELOOP) and bounded dangling hop limit fail closed.
		if runtime.GOOS != "windows" {
			t.Run("symlink_cycle_and_hop_limit_fail_closed", func(t *testing.T) {
				symDir := t.TempDir()
				loopA := filepath.Join(symDir, "loopA")
				loopB := filepath.Join(symDir, "loopB")
				if err := os.Symlink(loopB, loopA); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(loopA, loopB); err != nil {
					t.Fatal(err)
				}
				cfgLoop := managerConfig{
					RootDir:    loopA,
					CacheDir:   t.TempDir(),
					FromPath:   fromDir,
					DisableNet: true,
					Stdout:     io.Discard,
					Stderr:     io.Discard,
				}
				if err := cfgLoop.installPackage(context.Background(), pkg); err == nil || strings.Contains(err.Error(), "-from") {
					t.Fatalf("installPackage with cyclic symlink RootDir = %v, want ELOOP without -from", err)
				}

				// Dangling 3-hop symlink chain exceeds temporary maxResolveSymlinkHops = 2.
				origHops := maxResolveSymlinkHops
				maxResolveSymlinkHops = 2
				t.Cleanup(func() { maxResolveSymlinkHops = origHops })
				if err := os.Symlink("missing-target", filepath.Join(symDir, "hop3")); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink("hop3", filepath.Join(symDir, "hop2")); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink("hop2", filepath.Join(symDir, "hop1")); err != nil {
					t.Fatal(err)
				}
				cfgHops := managerConfig{
					RootDir:    filepath.Join(symDir, "hop1"),
					CacheDir:   t.TempDir(),
					FromPath:   fromDir,
					DisableNet: true,
					Stdout:     io.Discard,
					Stderr:     io.Discard,
				}
				if err := cfgHops.installPackage(context.Background(), pkg); err == nil || !strings.Contains(err.Error(), "too many symbolic links") || strings.Contains(err.Error(), "-from") {
					t.Fatalf("installPackage exceeding maxResolveSymlinkHops = %v, want hop-limit error", err)
				}
			})
		}
	})
}

func TestSplitLastRawPathSegment(t *testing.T) {
	unixSep := func(c byte) bool { return c == '/' }
	winSep := func(c byte) bool { return c == '\\' || c == '/' }

	for _, tc := range []struct {
		name       string
		path       string
		volLen     int
		isSep      func(byte) bool
		wantParent string
		wantSeg    string
		wantOK     bool
	}{
		{"unix_root", "/", 0, unixSep, "", "", false},
		{"unix_multi_root", "///", 0, unixSep, "", "", false},
		{"dot", ".", 0, unixSep, "", "", false},
		{"dot_trailing_slash_stop", "./", 0, unixSep, "", "", false},
		{"dotdot_relative", "..", 0, unixSep, ".", "..", true},
		{"bare_relative", "foo", 0, unixSep, ".", "foo", true},
		{"unix_root_child", "/foo", 0, unixSep, "/", "foo", true},
		{"unix_preserves_raw_dotdot", "/tmp/link/../a///", 0, unixSep, "/tmp/link/..", "a", true},
		{"win_vol_root_child", `\foo`, 0, winSep, `\`, "foo", true},
		{"win_vol_root_stop", `\`, 0, winSep, "", "", false},
		{"win_drive_only_stop", `C:`, 2, winSep, "", "", false},
		{"win_drive_relative", `C:foo`, 2, winSep, `C:.`, "foo", true},
		{"win_drive_dot_stop", `C:.`, 2, winSep, "", "", false},
		{"win_drive_root_child", `C:\foo`, 2, winSep, `C:\`, "foo", true},
		{"win_drive_root_stop", `C:\`, 2, winSep, "", "", false},
		{"win_mixed_separators", `C:/a\b`, 2, winSep, `C:/a`, "b", true},
		{"win_mixed_root_separators", `C:\/foo`, 2, winSep, `C:\`, "foo", true},
		{"win_unc_bare_stop", `\\srv\share`, 11, winSep, "", "", false},
		{"win_unc_root_child", `\\srv\share\foo`, 11, winSep, `\\srv\share\`, "foo", true},
		{"win_unc_root_stop", `\\srv\share\`, 11, winSep, "", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent, seg, ok := splitLastRawPathSegmentWith(tc.path, tc.volLen, tc.isSep)
			if parent != tc.wantParent || seg != tc.wantSeg || ok != tc.wantOK {
				t.Fatalf("splitLastRawPathSegmentWith(%q) = (%q, %q, %v), want (%q, %q, %v)",
					tc.path, parent, seg, ok, tc.wantParent, tc.wantSeg, tc.wantOK)
			}
			// Verify repeated splitting always terminates strictly monotonically.
			cur := tc.path
			for steps := range 16 {
				next, _, cont := splitLastRawPathSegmentWith(cur, tc.volLen, tc.isSep)
				if !cont {
					return
				}
				if next == cur {
					t.Fatalf("non-terminating split loop at %q after %d steps", cur, steps)
				}
				cur = next
			}
			t.Fatalf("split did not terminate within 16 steps starting from %q (stopped at %q)", tc.path, cur)
		})
	}
}

func TestResolveSymlinkTarget(t *testing.T) {
	unixSep := func(c byte) bool { return c == '/' }
	unixAbs := func(p string) bool { return strings.HasPrefix(p, "/") }
	winSep := func(c byte) bool { return c == '\\' || c == '/' }
	winAbs := func(p string) bool { return len(p) >= 3 && p[1] == ':' && winSep(p[2]) }

	for _, tc := range []struct {
		name      string
		linkPath  string
		target    string
		linkVol   string
		targetVol string
		sep       byte
		isAbs     func(string) bool
		isSep     func(byte) bool
		want      string
	}{
		{"unix_abs_target", "/tmp/a/link", "/var/dest", "", "", '/', unixAbs, unixSep, "/var/dest"},
		{"win_drive_target", `C:\a\link`, `D:\dest`, "C:", "D:", '\\', winAbs, winSep, `D:\dest`},
		{"win_volume_root_relative_target", `C:\a\link`, `\foo\bar`, "C:", "", '\\', winAbs, winSep, `C:\foo\bar`},
		{"unix_relative_target", "/tmp/a/link", "../from/missing", "", "", '/', unixAbs, unixSep, "/tmp/a/../from/missing"},
		{"unix_root_parent_relative_target", "/link", "sub/file", "", "", '/', unixAbs, unixSep, "/sub/file"},
		{"win_drive_root_parent_relative_target", `C:\link`, `sub\file`, "C:", "", '\\', winAbs, winSep, `C:\sub\file`},
		{"bare_dot_link_fallback", ".", "sub", "", "", '/', unixAbs, unixSep, "sub"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := resolveSymlinkTargetWith(tc.linkPath, tc.target, tc.linkVol, tc.targetVol, tc.sep, tc.isAbs, tc.isSep)
			if got != tc.want {
				t.Fatalf("resolveSymlinkTargetWith(%q, %q) = %q, want %q", tc.linkPath, tc.target, got, tc.want)
			}
		})
	}
}

func TestForceReinstallReplacesReadOnlyInstallTree(t *testing.T) {
	oldBin := []byte("readonly-old-lib-v1")
	newBin := []byte("readonly-new-lib-v2")
	lic := []byte("MIT-readonly-license")

	makePkg := func(lib []byte) (nativedeps.Package, []byte) {
		zipBytes := buildTestZip(t, map[string][]byte{
			"lib/demo.so": lib,
			"LICENSE":     lic,
		})
		return nativedeps.Package{
			Component:     "wgpu",
			Target:        "linux/amd64",
			Version:       "v29.0.1.1",
			InstallSubdir: "wgpu/linux-amd64",
			PrimaryFile:   "demo.so",
			PrimarySHA256: sha256Hex(lib),
			Archive: nativedeps.Source{
				URL:    "https://pkg.test/wgpu.zip",
				SHA256: sha256Hex(zipBytes),
				Size:   int64(len(zipBytes)),
				Format: nativedeps.FormatZip,
			},
			Files: []nativedeps.File{
				{Path: "demo.so", ArchivePath: "lib/demo.so", SHA256: sha256Hex(lib), Size: int64(len(lib)), Executable: true},
				{Path: "include/LICENSE", ArchivePath: "LICENSE", SHA256: sha256Hex(lic), Size: int64(len(lic))},
			},
		}, zipBytes
	}

	oldPkg, oldZip := makePkg(oldBin)
	newPkg, newZip := makePkg(newBin)

	fromOld := t.TempDir()
	if err := os.WriteFile(filepath.Join(fromOld, "wgpu.zip"), oldZip, 0o644); err != nil {
		t.Fatal(err)
	}
	fromNew := t.TempDir()
	if err := os.WriteFile(filepath.Join(fromNew, "wgpu.zip"), newZip, 0o644); err != nil {
		t.Fatal(err)
	}

	lockDownInstallTree := func(t *testing.T, root string) {
		t.Helper()
		installDir := nativedeps.InstallDir(root, oldPkg)
		includeDir := filepath.Join(installDir, "include")
		t.Cleanup(func() {
			_ = os.Chmod(installDir, 0o755)
			_ = os.Chmod(includeDir, 0o755)
			_ = os.Chmod(filepath.Join(installDir, "demo.so"), 0o644)
			_ = os.Chmod(filepath.Join(includeDir, "LICENSE"), 0o644)
		})
		if err := os.Chmod(filepath.Join(installDir, "demo.so"), 0o444); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(filepath.Join(includeDir, "LICENSE"), 0o444); err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS != "windows" {
			if err := os.Chmod(includeDir, 0o555); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(installDir, 0o555); err != nil {
				t.Fatal(err)
			}
		}
	}

	assertCleanComponentDir := func(t *testing.T, root string) {
		t.Helper()
		entries, err := os.ReadDir(filepath.Join(root, "third_party", "wgpu"))
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 1 || entries[0].Name() != "linux-amd64" {
			names := make([]string, len(entries))
			for i, e := range entries {
				names[i] = e.Name()
			}
			t.Fatalf("unexpected residue under component dir: %v", names)
		}
	}

	t.Run("two_step_fallback_replaces_readonly_tree_without_residue", func(t *testing.T) {
		origSwap := swapDirsFn
		swapDirsFn = func(_ *os.Root, _, _ string) (bool, error) {
			return false, errAtomicSwapUnsupported
		}
		t.Cleanup(func() { swapDirsFn = origSwap })

		root := t.TempDir()
		seedCfg := managerConfig{RootDir: root, FromPath: fromOld, DisableNet: true, Stdout: io.Discard, Stderr: io.Discard}
		if err := seedCfg.installPackage(context.Background(), oldPkg); err != nil {
			t.Fatalf("seed install failed: %v", err)
		}
		lockDownInstallTree(t, root)

		reinstallCfg := managerConfig{RootDir: root, FromPath: fromNew, DisableNet: true, Force: true, Stdout: io.Discard, Stderr: io.Discard}
		if err := reinstallCfg.installPackage(context.Background(), newPkg); err != nil {
			t.Fatalf("force reinstall over read-only tree (two-step fallback) failed: %v", err)
		}
		if err := nativedeps.VerifyInstalled(root, newPkg); err != nil {
			t.Fatalf("VerifyInstalled after two-step reinstall failed: %v", err)
		}
		assertCleanComponentDir(t, root)
	})

	if runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
		t.Run("atomic_swap_replaces_readonly_tree_without_residue", func(t *testing.T) {
			origSwap := swapDirsFn
			swapCalled := false
			swapSucceeded := false
			swapUnsupported := false
			swapDirsFn = func(compRoot *os.Root, aName, bName string) (bool, error) {
				swapCalled = true
				swapped, err := origSwap(compRoot, aName, bName)
				if errors.Is(err, errAtomicSwapUnsupported) {
					swapUnsupported = true
				}
				if err == nil && swapped {
					swapSucceeded = true
				}
				return swapped, err
			}
			t.Cleanup(func() { swapDirsFn = origSwap })

			root := t.TempDir()
			seedCfg := managerConfig{RootDir: root, FromPath: fromOld, DisableNet: true, Stdout: io.Discard, Stderr: io.Discard}
			if err := seedCfg.installPackage(context.Background(), oldPkg); err != nil {
				t.Fatalf("seed install failed: %v", err)
			}
			lockDownInstallTree(t, root)

			reinstallCfg := managerConfig{RootDir: root, FromPath: fromNew, DisableNet: true, Force: true, Stdout: io.Discard, Stderr: io.Discard}
			if err := reinstallCfg.installPackage(context.Background(), newPkg); err != nil {
				t.Fatalf("force reinstall over read-only tree (atomic swap) failed: %v", err)
			}
			if swapUnsupported {
				t.Skip("underlying filesystem does not support atomic directory exchange")
			}
			if !swapCalled || !swapSucceeded {
				t.Fatalf("expected atomic swap path to run, called=%v succeeded=%v", swapCalled, swapSucceeded)
			}
			if err := nativedeps.VerifyInstalled(root, newPkg); err != nil {
				t.Fatalf("VerifyInstalled after atomic swap reinstall failed: %v", err)
			}
			assertCleanComponentDir(t, root)
		})
	}

	t.Run("remove_all_writable_in_root_skips_symlinks_unlocks_unreadable_entries_and_rejects_invalid_names", func(t *testing.T) {
		parentDir := t.TempDir()
		parentRoot, err := os.OpenRoot(parentDir)
		if err != nil {
			t.Fatal(err)
		}
		defer parentRoot.Close()

		outsideDir := t.TempDir()
		outsideFile := filepath.Join(outsideDir, "protected.dat")
		outsideSubdir := filepath.Join(outsideDir, "protected-dir")
		if err := os.MkdirAll(outsideSubdir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(outsideFile, []byte("outside-intact"), 0o444); err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS != "windows" {
			t.Cleanup(func() {
				_ = os.Chmod(outsideSubdir, 0o755)
				_ = os.Chmod(outsideFile, 0o644)
			})
			if err := os.Chmod(outsideSubdir, 0o555); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outsideSubdir, filepath.Join(parentDir, "link")); err != nil {
				t.Fatal(err)
			}
		}

		for _, bad := range []string{"", "foo/", "link/", "./foo", "a/../victim", "../escape", "nested/path"} {
			if err := removeAllWritableInRoot(parentRoot, bad); err == nil {
				t.Fatalf("removeAllWritableInRoot(%q) = nil, want error", bad)
			}
			if err := makeWritableInRoot(parentRoot, bad); err == nil {
				t.Fatalf("makeWritableInRoot(%q) = nil, want error", bad)
			}
		}
		if err := removeAllWritableInRoot(parentRoot, "nonexistent"); err != nil {
			t.Fatalf("removeAllWritableInRoot(nonexistent) = %v, want nil", err)
		}

		victimDir := filepath.Join(parentDir, "victim")
		nestedDir := filepath.Join(victimDir, "nested")
		unreadableDir := filepath.Join(victimDir, "unreadable-dir")
		if err := os.MkdirAll(nestedDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(unreadableDir, 0o755); err != nil {
			t.Fatal(err)
		}
		nestedFile := filepath.Join(nestedDir, "readonly.dat")
		if err := os.WriteFile(nestedFile, []byte("locked-bytes"), 0o444); err != nil {
			t.Fatal(err)
		}
		unreadableFile := filepath.Join(unreadableDir, "zero-mode.dat")
		if err := os.WriteFile(unreadableFile, []byte("zero-mode-bytes"), 0o644); err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS != "windows" {
			t.Cleanup(func() {
				_ = os.Chmod(victimDir, 0o755)
				_ = os.Chmod(nestedDir, 0o755)
				_ = os.Chmod(unreadableDir, 0o755)
				_ = os.Chmod(unreadableFile, 0o644)
			})
			if err := os.Symlink(outsideFile, filepath.Join(nestedDir, "file-link")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outsideSubdir, filepath.Join(nestedDir, "dir-link")); err != nil {
				t.Fatal(err)
			}
			if os.Geteuid() != 0 {
				if err := os.Chmod(unreadableFile, 0o000); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(unreadableDir, 0o000); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Chmod(nestedDir, 0o555); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(victimDir, 0o555); err != nil {
				t.Fatal(err)
			}
		}

		if err := removeAllWritableInRoot(parentRoot, "victim"); err != nil {
			t.Fatalf("removeAllWritableInRoot(victim) failed: %v", err)
		}
		if _, err := os.Lstat(victimDir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("victim directory still exists: err=%v", err)
		}
		if got, err := os.ReadFile(outsideFile); err != nil || string(got) != "outside-intact" {
			t.Fatalf("outside symlink target altered or deleted: err=%v data=%q", err, got)
		}
		if runtime.GOOS != "windows" {
			if fi, err := os.Stat(outsideFile); err != nil || fi.Mode().Perm() != 0o444 {
				t.Fatalf("outside file permissions altered via symlink: err=%v perm=%o", err, fi.Mode().Perm())
			}
			if fi, err := os.Stat(outsideSubdir); err != nil || fi.Mode().Perm() != 0o555 {
				t.Fatalf("outside directory permissions altered via symlink: err=%v perm=%o", err, fi.Mode().Perm())
			}
		}
	})

	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		t.Run("no_exec_readonly_directories_replaced_without_residue", func(t *testing.T) {
			for _, tc := range []struct {
				name string
				mode os.FileMode
			}{
				{name: "read_only_no_exec_dir", mode: 0o444},
				{name: "read_write_no_exec_dir", mode: 0o600},
			} {
				t.Run(tc.name, func(t *testing.T) {
					// 1. Direct removeAllWritableInRoot over +r/-x nested directory.
					parentDir := t.TempDir()
					victimDir := filepath.Join(parentDir, "victim")
					noExecSub := filepath.Join(victimDir, "noexec")
					if err := os.MkdirAll(noExecSub, 0o755); err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() {
						_ = os.Chmod(victimDir, 0o755)
						_ = os.Chmod(noExecSub, 0o755)
					})
					if err := os.WriteFile(filepath.Join(noExecSub, "locked.dat"), []byte("data"), 0o444); err != nil {
						t.Fatal(err)
					}
					if err := os.Chmod(noExecSub, tc.mode); err != nil {
						t.Fatal(err)
					}
					parentRoot, err := os.OpenRoot(parentDir)
					if err != nil {
						t.Fatal(err)
					}
					defer parentRoot.Close()
					if err := removeAllWritableInRoot(parentRoot, "victim"); err != nil {
						t.Fatalf("removeAllWritableInRoot(%o dir) failed: %v", tc.mode, err)
					}
					if _, err := os.Lstat(victimDir); !errors.Is(err, os.ErrNotExist) {
						t.Fatalf("victim dir with %o subdir still exists: %v", tc.mode, err)
					}

					// 2. publishPackageAtomically replacing installed tree with +r/-x subdir.
					root := t.TempDir()
					seedCfg := managerConfig{RootDir: root, FromPath: fromOld, DisableNet: true, Stdout: io.Discard, Stderr: io.Discard}
					if err := seedCfg.installPackage(context.Background(), oldPkg); err != nil {
						t.Fatalf("seed install failed: %v", err)
					}
					installDir := nativedeps.InstallDir(root, oldPkg)
					includeDir := filepath.Join(installDir, "include")
					t.Cleanup(func() {
						_ = os.Chmod(installDir, 0o755)
						_ = os.Chmod(includeDir, 0o755)
					})
					if err := os.Chmod(includeDir, tc.mode); err != nil {
						t.Fatal(err)
					}
					reinstallCfg := managerConfig{RootDir: root, FromPath: fromNew, DisableNet: true, Force: true, Stdout: io.Discard, Stderr: io.Discard}
					if err := reinstallCfg.installPackage(context.Background(), newPkg); err != nil {
						t.Fatalf("force reinstall over %o subdir failed: %v", tc.mode, err)
					}
					if err := nativedeps.VerifyInstalled(root, newPkg); err != nil {
						t.Fatalf("VerifyInstalled failed: %v", err)
					}
					assertCleanComponentDir(t, root)
				})
			}
		})

		t.Run("force_reinstall_replaces_inaccessible_top_level_install_dir", func(t *testing.T) {
			for _, tc := range []struct {
				name string
				mode os.FileMode
			}{
				{name: "zero_mode_top_level_dir", mode: 0o000},
				{name: "read_only_no_exec_top_level_dir", mode: 0o444},
				{name: "read_write_no_exec_top_level_dir", mode: 0o600},
			} {
				t.Run(tc.name, func(t *testing.T) {
					root := t.TempDir()
					seedCfg := managerConfig{RootDir: root, FromPath: fromOld, DisableNet: true, Stdout: io.Discard, Stderr: io.Discard}
					if err := seedCfg.installPackage(context.Background(), oldPkg); err != nil {
						t.Fatalf("seed install failed: %v", err)
					}
					installDir := nativedeps.InstallDir(root, oldPkg)
					t.Cleanup(func() { _ = os.Chmod(installDir, 0o755) })
					if err := os.Chmod(installDir, tc.mode); err != nil {
						t.Fatal(err)
					}

					// Non-force install must still return os.ErrPermission (never masked as changed unexpectedly).
					noForceCfg := managerConfig{RootDir: root, FromPath: fromNew, DisableNet: true, Force: false, Stdout: io.Discard, Stderr: io.Discard}
					if err := noForceCfg.installPackage(context.Background(), newPkg); !errors.Is(err, os.ErrPermission) {
						t.Fatalf("non-force install over %o dir = %v, want os.ErrPermission", tc.mode, err)
					}

					// Force reinstall must replace the inaccessible top-level install dir cleanly.
					forceCfg := managerConfig{RootDir: root, FromPath: fromNew, DisableNet: true, Force: true, Stdout: io.Discard, Stderr: io.Discard}
					if err := forceCfg.installPackage(context.Background(), newPkg); err != nil {
						t.Fatalf("force reinstall over %o top-level dir failed: %v", tc.mode, err)
					}
					if err := nativedeps.VerifyInstalled(root, newPkg); err != nil {
						t.Fatalf("VerifyInstalled after force reinstall over %o dir failed: %v", tc.mode, err)
					}
					assertCleanComponentDir(t, root)
				})
			}
		})
	}

	t.Run("injected_remove_all_failure_exercises_make_writable_fallback", func(t *testing.T) {
		origUnlock := needsReadOnlyFileUnlock
		needsReadOnlyFileUnlock = true
		t.Cleanup(func() { needsReadOnlyFileUnlock = origUnlock })

		parentDir := t.TempDir()
		victimDir := filepath.Join(parentDir, "victim")
		subDir := filepath.Join(victimDir, "sub")
		if err := os.MkdirAll(subDir, 0o755); err != nil {
			t.Fatal(err)
		}
		roFile := filepath.Join(subDir, "readonly.bin")
		if err := os.WriteFile(roFile, []byte("payload"), 0o444); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_ = os.Chmod(subDir, 0o755)
			_ = os.Chmod(roFile, 0o644)
		})
		if runtime.GOOS != "windows" {
			if err := os.Chmod(subDir, 0o555); err != nil {
				t.Fatal(err)
			}
		}

		parentRoot, err := os.OpenRoot(parentDir)
		if err != nil {
			t.Fatal(err)
		}
		defer parentRoot.Close()

		origRemoveAll := removeAllInRootFn
		t.Cleanup(func() { removeAllInRootFn = origRemoveAll })
		attempts := 0
		removeAllInRootFn = func(r *os.Root, name string) error {
			attempts++
			if attempts == 1 {
				return os.ErrPermission
			}
			// Verify makeWritableInRoot unlocked both subdir and regular file before retry.
			if fi, serr := os.Stat(roFile); serr == nil && fi.Mode().Perm()&0o200 == 0 {
				t.Errorf("readonly file still lacks owner write bit before retry: %o", fi.Mode().Perm())
			}
			if runtime.GOOS != "windows" {
				if fi, serr := os.Stat(subDir); serr == nil && fi.Mode().Perm()&0o700 != 0o700 {
					t.Errorf("subdir still lacks 0o700 before retry: %o", fi.Mode().Perm())
				}
			}
			return r.RemoveAll(name)
		}

		if err := removeAllWritableInRoot(parentRoot, "victim"); err != nil {
			t.Fatalf("removeAllWritableInRoot with injected failure failed: %v", err)
		}
		if attempts != 2 {
			t.Fatalf("removeAll attempts = %d, want 2", attempts)
		}
		if _, err := os.Lstat(victimDir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("victim directory still exists after injected retry: %v", err)
		}
	})

	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		t.Run("unix_hardlink_readonly_mode_preserved_on_removal", func(t *testing.T) {
			externalDir := t.TempDir()
			externalFile := filepath.Join(externalDir, "external.bin")
			if err := os.WriteFile(externalFile, []byte("shared-readonly-payload"), 0o444); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(externalFile, 0o644) })

			parentDir := t.TempDir()
			victimDir := filepath.Join(parentDir, "victim")
			if err := os.MkdirAll(victimDir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Link(externalFile, filepath.Join(victimDir, "linked.bin")); err != nil {
				t.Skipf("hard links unsupported on temp filesystem: %v", err)
			}
			t.Cleanup(func() { _ = os.Chmod(victimDir, 0o755) })
			if err := os.Chmod(victimDir, 0o555); err != nil {
				t.Fatal(err)
			}

			parentRoot, err := os.OpenRoot(parentDir)
			if err != nil {
				t.Fatal(err)
			}
			defer parentRoot.Close()

			if err := removeAllWritableInRoot(parentRoot, "victim"); err != nil {
				t.Fatalf("removeAllWritableInRoot on Unix hardlink dir failed: %v", err)
			}
			if _, err := os.Lstat(victimDir); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("victim directory still exists: %v", err)
			}
			extFI, err := os.Stat(externalFile)
			if err != nil || extFI.Mode().Perm() != 0o444 {
				t.Fatalf("external hardlink permissions mutated on Unix removal: err=%v perm=%o", err, extFI.Mode().Perm())
			}
		})
	}
}

func TestWriteReaderToRootVerifiedReadOnlyOverwriteAndSymlinkGuard(t *testing.T) {
	oldBytes := []byte("old-readonly-content")
	newBytes := []byte("new-verified-content")

	t.Run("overwrites_existing_readonly_regular_file", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "cache.bin")
		if err := os.WriteFile(target, oldBytes, 0o444); err != nil {
			t.Fatal(err)
		}
		root, err := os.OpenRoot(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()

		if err := writeReaderToRootVerified(root, "cache.bin", bytes.NewReader(newBytes), sha256Hex(newBytes), int64(len(newBytes)), 0o644); err != nil {
			t.Fatalf("writeReaderToRootVerified over read-only file failed: %v", err)
		}
		got, err := os.ReadFile(target)
		if err != nil || !bytes.Equal(got, newBytes) {
			t.Fatalf("overwritten content = (%q, %v), want %q", got, err, newBytes)
		}
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != 1 || entries[0].Name() != "cache.bin" {
			t.Fatalf("unexpected residue after overwrite: %v (err=%v)", entries, err)
		}
	})

	t.Run("retries_after_permission_error_unlocks_readonly_file", func(t *testing.T) {
		origUnlock := needsReadOnlyFileUnlock
		needsReadOnlyFileUnlock = true
		t.Cleanup(func() { needsReadOnlyFileUnlock = origUnlock })

		cases := []struct {
			name string
			mode os.FileMode
		}{
			{name: "readable_readonly_file", mode: 0o444},
		}
		if runtime.GOOS != "windows" && os.Geteuid() != 0 {
			cases = append(cases, struct {
				name string
				mode os.FileMode
			}{name: "unreadable_readonly_file", mode: 0o000})
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				dir := t.TempDir()
				target := filepath.Join(dir, "cache.bin")
				if err := os.WriteFile(target, oldBytes, 0o644); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(target, 0o644) })
				if err := os.Chmod(target, tc.mode); err != nil {
					t.Fatal(err)
				}
				root, err := os.OpenRoot(dir)
				if err != nil {
					t.Fatal(err)
				}
				defer root.Close()

				origRename := renameWithinRootFn
				t.Cleanup(func() { renameWithinRootFn = origRename })
				attempts := 0
				renameWithinRootFn = func(r *os.Root, oldname, newname string) error {
					attempts++
					fi, serr := r.Lstat(newname)
					if serr != nil {
						return serr
					}
					if attempts == 1 {
						if fi.Mode().Perm()&0o200 != 0 {
							t.Errorf("first rename saw writable mode %o before fallback chmod", fi.Mode().Perm())
						}
						return &os.LinkError{Op: "rename", Old: oldname, New: newname, Err: os.ErrPermission}
					}
					if fi.Mode().Perm()&0o200 == 0 {
						t.Errorf("retry rename saw non-writable mode %o after fallback chmod", fi.Mode().Perm())
					}
					return r.Rename(oldname, newname)
				}
				if err := writeReaderToRootVerified(root, "cache.bin", bytes.NewReader(newBytes), sha256Hex(newBytes), int64(len(newBytes)), 0o644); err != nil {
					t.Fatalf("writeReaderToRootVerified permission retry failed: %v", err)
				}
				if attempts != 2 {
					t.Fatalf("rename attempts = %d, want 2", attempts)
				}
				got, err := os.ReadFile(target)
				if err != nil || !bytes.Equal(got, newBytes) {
					t.Fatalf("overwritten content after retry = (%q, %v), want %q", got, err, newBytes)
				}
				entries, err := os.ReadDir(dir)
				if err != nil || len(entries) != 1 || entries[0].Name() != "cache.bin" {
					t.Fatalf("unexpected residue after permission retry: %v (err=%v)", entries, err)
				}
			})
		}
	})

	if runtime.GOOS != "windows" {
		t.Run("refuses_existing_symlink_and_symlink_swap_on_retry", func(t *testing.T) {
			outsideDir := t.TempDir()
			outsideFile := filepath.Join(outsideDir, "outside.bin")
			if err := os.WriteFile(outsideFile, oldBytes, 0o444); err != nil {
				t.Fatal(err)
			}

			// 1. Pre-existing symlink target must be rejected immediately without chmod or rename.
			dir := t.TempDir()
			linkPath := filepath.Join(dir, "cache.bin")
			if err := os.Symlink(outsideFile, linkPath); err != nil {
				t.Fatal(err)
			}
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()

			err = writeReaderToRootVerified(root, "cache.bin", bytes.NewReader(newBytes), sha256Hex(newBytes), int64(len(newBytes)), 0o644)
			if err == nil || !strings.Contains(err.Error(), "symlink") {
				t.Fatalf("expected symlink refusal, got %v", err)
			}
			if got, rerr := os.ReadFile(outsideFile); rerr != nil || !bytes.Equal(got, oldBytes) {
				t.Fatalf("outside symlink target was modified: (%q, %v)", got, rerr)
			}
			if fi, serr := os.Stat(outsideFile); serr != nil || fi.Mode().Perm() != 0o444 {
				t.Fatalf("outside symlink target permissions changed: err=%v perm=%o", serr, fi.Mode().Perm())
			}
			if entries, _ := os.ReadDir(dir); len(entries) != 1 || entries[0].Name() != "cache.bin" {
				t.Fatalf("tmp residue left after symlink refusal: %v", entries)
			}

			// 2. Concurrent swap to symlink before retry must also be rejected without chmod or retry rename.
			raceDir := t.TempDir()
			raceTarget := filepath.Join(raceDir, "cache.bin")
			if err := os.WriteFile(raceTarget, oldBytes, 0o444); err != nil {
				t.Fatal(err)
			}
			raceRoot, err := os.OpenRoot(raceDir)
			if err != nil {
				t.Fatal(err)
			}
			defer raceRoot.Close()

			origRename := renameWithinRootFn
			t.Cleanup(func() { renameWithinRootFn = origRename })
			attempts := 0
			renameWithinRootFn = func(r *os.Root, oldname, newname string) error {
				attempts++
				if attempts == 1 {
					if err := os.Remove(raceTarget); err != nil {
						t.Fatal(err)
					}
					if err := os.Symlink(outsideFile, raceTarget); err != nil {
						t.Fatal(err)
					}
					return os.ErrPermission
				}
				return r.Rename(oldname, newname)
			}

			err = writeReaderToRootVerified(raceRoot, "cache.bin", bytes.NewReader(newBytes), sha256Hex(newBytes), int64(len(newBytes)), 0o644)
			if err == nil || !strings.Contains(err.Error(), "symlink") {
				t.Fatalf("expected retry symlink refusal, got %v", err)
			}
			if attempts != 1 {
				t.Fatalf("rename attempts after symlink swap = %d, want 1", attempts)
			}
			if fi, serr := os.Stat(outsideFile); serr != nil || fi.Mode().Perm() != 0o444 {
				t.Fatalf("outside symlink target permissions changed on retry race: err=%v perm=%o", serr, fi.Mode().Perm())
			}
		})
	}

	t.Run("does_not_chmod_or_retry_on_mismatched_error_or_writable_file", func(t *testing.T) {
		origUnlock := needsReadOnlyFileUnlock
		needsReadOnlyFileUnlock = true
		t.Cleanup(func() { needsReadOnlyFileUnlock = origUnlock })

		dir := t.TempDir()
		root, err := os.OpenRoot(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()

		origRename := renameWithinRootFn
		t.Cleanup(func() { renameWithinRootFn = origRename })

		// 1. Read-only (0o444) file with non-permission error (e.g. EIO): must
		// NOT chmod (mode stays 0o444) and must NOT retry rename.
		roTarget := filepath.Join(dir, "readonly-eio.bin")
		if err := os.WriteFile(roTarget, oldBytes, 0o444); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(roTarget, 0o644) })
		roAttempts := 0
		simIOErr := errors.New("simulated EIO failure")
		renameWithinRootFn = func(_ *os.Root, _, _ string) error {
			roAttempts++
			return simIOErr
		}
		if err := writeReaderToRootVerified(root, "readonly-eio.bin", bytes.NewReader(newBytes), sha256Hex(newBytes), int64(len(newBytes)), 0o644); !errors.Is(err, simIOErr) {
			t.Fatalf("readonly non-permission err = %v, want %v", err, simIOErr)
		}
		if roAttempts != 1 {
			t.Fatalf("readonly non-permission rename attempts = %d, want 1", roAttempts)
		}
		if fi, serr := os.Stat(roTarget); serr != nil || (runtime.GOOS != "windows" && fi.Mode().Perm() != 0o444) {
			t.Fatalf("readonly target permissions changed on EIO: err=%v perm=%o", serr, fi.Mode().Perm())
		}

		// 2. Writable (0o644) file with os.ErrPermission: must NOT chmod (mode
		// stays 0o644) and must NOT retry rename.
		rwTarget := filepath.Join(dir, "writable-perm.bin")
		if err := os.WriteFile(rwTarget, oldBytes, 0o644); err != nil {
			t.Fatal(err)
		}
		rwAttempts := 0
		renameWithinRootFn = func(_ *os.Root, _, _ string) error {
			rwAttempts++
			return os.ErrPermission
		}
		if err := writeReaderToRootVerified(root, "writable-perm.bin", bytes.NewReader(newBytes), sha256Hex(newBytes), int64(len(newBytes)), 0o644); !errors.Is(err, os.ErrPermission) {
			t.Fatalf("writable permission err = %v, want os.ErrPermission", err)
		}
		if rwAttempts != 1 {
			t.Fatalf("writable permission rename attempts = %d, want 1", rwAttempts)
		}
		if fi, serr := os.Stat(rwTarget); serr != nil || (runtime.GOOS != "windows" && fi.Mode().Perm() != 0o644) {
			t.Fatalf("writable target permissions changed on ErrPermission: err=%v perm=%o", serr, fi.Mode().Perm())
		}
	})

	t.Run("refuses_non_regular_targets_and_invalid_entry_names", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, "existing-dir"), 0o755); err != nil {
			t.Fatal(err)
		}
		root, err := os.OpenRoot(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()

		if err := writeReaderToRootVerified(root, "existing-dir", bytes.NewReader(newBytes), sha256Hex(newBytes), int64(len(newBytes)), 0o644); err == nil || !strings.Contains(err.Error(), "non-regular") {
			t.Fatalf("expected non-regular refusal for directory, got %v", err)
		}
		for _, bad := range []string{"foo/", "./foo", "a/../victim"} {
			if err := writeReaderToRootVerified(root, bad, bytes.NewReader(newBytes), sha256Hex(newBytes), int64(len(newBytes)), 0o644); err == nil {
				t.Fatalf("writeReaderToRootVerified(%q) = nil, want error", bad)
			}
		}

		// Concurrent swap from regular file to directory before retry must also refuse cleanly.
		raceTarget := filepath.Join(dir, "race-dir.bin")
		if err := os.WriteFile(raceTarget, oldBytes, 0o444); err != nil {
			t.Fatal(err)
		}
		origRename := renameWithinRootFn
		t.Cleanup(func() { renameWithinRootFn = origRename })
		attempts := 0
		renameWithinRootFn = func(r *os.Root, oldname, newname string) error {
			attempts++
			if attempts == 1 {
				if err := os.Remove(raceTarget); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(raceTarget, 0o755); err != nil {
					t.Fatal(err)
				}
				return os.ErrPermission
			}
			return r.Rename(oldname, newname)
		}
		if err := writeReaderToRootVerified(root, "race-dir.bin", bytes.NewReader(newBytes), sha256Hex(newBytes), int64(len(newBytes)), 0o644); err == nil || !strings.Contains(err.Error(), "non-regular") {
			t.Fatalf("expected non-regular refusal after retry swap to dir, got %v", err)
		}
		if attempts != 1 {
			t.Fatalf("rename attempts after swap to dir = %d, want 1", attempts)
		}
	})

	if runtime.GOOS != "windows" {
		t.Run("unix_default_does_not_chmod_readonly_file_on_permission_error", func(t *testing.T) {
			if needsReadOnlyFileUnlock {
				t.Fatalf("needsReadOnlyFileUnlock = true on %s, want false", runtime.GOOS)
			}
			dir := t.TempDir()
			target := filepath.Join(dir, "readonly.bin")
			if err := os.WriteFile(target, oldBytes, 0o444); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(target, 0o644) })
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()

			origRename := renameWithinRootFn
			t.Cleanup(func() { renameWithinRootFn = origRename })
			attempts := 0
			renameWithinRootFn = func(_ *os.Root, _, _ string) error {
				attempts++
				return os.ErrPermission
			}

			if err := writeReaderToRootVerified(root, "readonly.bin", bytes.NewReader(newBytes), sha256Hex(newBytes), int64(len(newBytes)), 0o644); !errors.Is(err, os.ErrPermission) {
				t.Fatalf("writeReaderToRootVerified err = %v, want os.ErrPermission", err)
			}
			if attempts != 1 {
				t.Fatalf("rename attempts on Unix default = %d, want 1", attempts)
			}
			fi, err := os.Stat(target)
			if err != nil || fi.Mode().Perm() != 0o444 {
				t.Fatalf("readonly file permissions mutated on Unix permission error: err=%v perm=%o", err, fi.Mode().Perm())
			}
		})
	}
}
