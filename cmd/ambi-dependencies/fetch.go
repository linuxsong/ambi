package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/linuxsong/ambi/internal/nativedeps"
)

const (
	defaultOperationTimeout = 10 * time.Minute
	maxHTTPAttempts         = 3
	baseRetryDelay          = 200 * time.Millisecond
	maxRetryDelay           = 10 * time.Second
)

var (
	errArchiveLimit          = errors.New("archive limit or integrity constraint violated")
	errAtomicSwapUnsupported = errors.New("atomic directory exchange unsupported")
	errFetchPolicy           = errors.New("fetch policy violation")
	errSourceCorrupt         = errors.New("local source integrity check failed")
)

type managerConfig struct {
	RootDir    string
	CacheDir   string
	MirrorURL  string
	FromPath   string
	Force      bool
	DryRun     bool
	DisableNet bool
	Stdout     io.Writer
	Stderr     io.Writer
	HTTPClient *http.Client
	Timeout    time.Duration

	clientMu       sync.Mutex
	resolvedClient *http.Client
}

func defaultHTTPClient() *http.Client {
	var transport *http.Transport
	if base, ok := http.DefaultTransport.(*http.Transport); ok && base != nil {
		transport = base.Clone()
	} else {
		transport = &http.Transport{}
	}
	dialer := &net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	transport.Proxy = http.ProxyFromEnvironment
	transport.DialContext = dialer.DialContext
	transport.ForceAttemptHTTP2 = true
	transport.TLSHandshakeTimeout = 15 * time.Second
	transport.ResponseHeaderTimeout = 30 * time.Second
	transport.IdleConnTimeout = 90 * time.Second
	transport.ExpectContinueTimeout = 1 * time.Second
	return &http.Client{
		Timeout:   defaultOperationTimeout,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return fmt.Errorf("%w: stopped after 10 redirects", errFetchPolicy)
			}
			return validateFetchURL(req.URL)
		},
	}
}

func validateFetchURL(u *url.URL) error {
	if u.Scheme == "https" {
		return nil
	}
	if u.Scheme == "http" {
		host := u.Hostname()
		if host == "localhost" {
			return nil
		}
		if addr, err := netip.ParseAddr(host); err == nil && addr.IsLoopback() {
			return nil
		}
	}
	return fmt.Errorf("%w: refusing insecure non-HTTPS URL %q", errFetchPolicy, nativedeps.RedactURL(u.String()))
}

func isFatalFetchError(ctx context.Context, err error) bool {
	return ctx.Err() != nil || errors.Is(err, errFetchPolicy)
}

var (
	newHTTPClient = defaultHTTPClient
	retrySleep    = sleepWithContext
)

func sleepWithContext(ctx context.Context, delay time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if delay <= 0 {
		return nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func isRetryableHTTPStatus(code int) bool {
	switch code {
	case http.StatusRequestTimeout,
		http.StatusTooManyRequests,
		http.StatusInternalServerError,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

func isASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func parseRetryAfter(v string, now time.Time) (time.Duration, bool) {
	s := strings.TrimSpace(v)
	if s == "" {
		return 0, false
	}
	if isASCIIDigits(s) {
		maxSeconds := int64(maxRetryDelay / time.Second)
		secs, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			if errors.Is(err, strconv.ErrRange) {
				return maxRetryDelay, true
			}
			return 0, false
		}
		if secs > maxSeconds {
			return maxRetryDelay, true
		}
		return time.Duration(secs) * time.Second, true
	}
	if s[0] == '-' {
		return 0, false
	}
	t, err := http.ParseTime(s)
	if err != nil {
		return 0, false
	}
	d := t.Sub(now)
	if d < 0 {
		return 0, true
	}
	if d > maxRetryDelay {
		return maxRetryDelay, true
	}
	return d, true
}

func retryDelay(resp *http.Response, attempt int, now time.Time) time.Duration {
	if resp != nil {
		if d, ok := parseRetryAfter(resp.Header.Get("Retry-After"), now); ok {
			return d
		}
	}
	d := baseRetryDelay << attempt
	if d > maxRetryDelay {
		return maxRetryDelay
	}
	return d
}

type retryHooks struct {
	beforeAttempt func() error
	onRetry       func(drained int64) error
}

// doHTTPWithRetry executes a bodyless idempotent HTTP request (req.Body must
// be nil because each attempt clones req with ctx) with bounded retries on
// transient status codes and non-fatal transport errors. On the final attempt,
// it returns the response directly without closing its body so callers keep
// their existing error and fallback handling.
func doHTTPWithRetry(ctx context.Context, client *http.Client, req *http.Request, hooks retryHooks) (*http.Response, error) {
	var lastErr error
	for attempt := range maxHTTPAttempts {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if hooks.beforeAttempt != nil {
			if err := hooks.beforeAttempt(); err != nil {
				return nil, err
			}
		}
		resp, err := client.Do(req.Clone(ctx))
		if err == nil {
			if !isRetryableHTTPStatus(resp.StatusCode) || attempt == maxHTTPAttempts-1 {
				return resp, nil
			}
			delay := retryDelay(resp, attempt, time.Now())
			drained := drainBounded(resp.Body, maxErrorBodyDrainBytes)
			resp.Body.Close()
			if hooks.onRetry != nil {
				if hookErr := hooks.onRetry(drained); hookErr != nil {
					return nil, hookErr
				}
			}
			if sleepErr := retrySleep(ctx, delay); sleepErr != nil {
				return nil, sleepErr
			}
			continue
		}
		lastErr = err
		if isFatalFetchError(ctx, err) || attempt == maxHTTPAttempts-1 {
			return nil, err
		}
		if hooks.onRetry != nil {
			if hookErr := hooks.onRetry(0); hookErr != nil {
				return nil, hookErr
			}
		}
		if sleepErr := retrySleep(ctx, retryDelay(nil, attempt, time.Now())); sleepErr != nil {
			return nil, sleepErr
		}
	}
	return nil, lastErr
}

func defaultCacheDir() string {
	if val, set := os.LookupEnv("AMBI_DEPENDENCIES_CACHE"); set {
		return strings.TrimSpace(val)
	}
	base, err := os.UserCacheDir()
	if err != nil || base == "" {
		return ""
	}
	return filepath.Join(base, "ambi", "dependencies")
}

func (c *managerConfig) httpClient() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	c.clientMu.Lock()
	defer c.clientMu.Unlock()
	if c.resolvedClient == nil {
		c.resolvedClient = newHTTPClient()
	}
	return c.resolvedClient
}

func (c *managerConfig) close() {
	c.clientMu.Lock()
	client := c.resolvedClient
	c.resolvedClient = nil
	c.clientMu.Unlock()
	if client != nil {
		client.CloseIdleConnections()
	}
}

func (c *managerConfig) operationTimeout() time.Duration {
	if c.Timeout > 0 {
		return c.Timeout
	}
	return defaultOperationTimeout
}

func (c *managerConfig) withOperationTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	timeout := c.operationTimeout()
	if deadline, ok := ctx.Deadline(); ok {
		if time.Until(deadline) <= timeout {
			return ctx, func() {}
		}
	}
	return context.WithTimeout(ctx, timeout)
}

func (c *managerConfig) logf(format string, args ...any) {
	if c.Stdout != nil {
		fmt.Fprintf(c.Stdout, format+"\n", args...)
	}
}

func (c *managerConfig) warnf(format string, args ...any) {
	if c.Stderr != nil {
		fmt.Fprintf(c.Stderr, format+"\n", args...)
	}
}

func (c *managerConfig) resolvedURL(pkg nativedeps.Package, rawURL string) (string, error) {
	targetURL, err := nativedeps.MirrorURL(rawURL, c.MirrorURL, pkg.Component, pkg.Version)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(targetURL)
	if err != nil {
		return "", nativedeps.SanitizeError(err, targetURL)
	}
	if err := validateFetchURL(u); err != nil {
		return "", err
	}
	return targetURL, nil
}

func randomHexSuffix() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

func validateRelativeSubpath(rel string) (string, []string, error) {
	if rel == "" || strings.Contains(rel, "\\") || strings.HasPrefix(rel, "/") {
		return "", nil, fmt.Errorf("invalid relative path %q", rel)
	}
	clean := path.Clean(rel)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.HasPrefix(clean, "/") {
		return "", nil, fmt.Errorf("invalid relative path %q", rel)
	}
	parts := strings.Split(clean, "/")
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return "", nil, fmt.Errorf("invalid path segment %q in %q", part, rel)
		}
	}
	return clean, parts, nil
}

// openExistingNoSymlinkSubdir walks relSlash below base without creating directories
// or traversing symbolic links. Any symlink along the path returns a hard error.
func openExistingNoSymlinkSubdir(base *os.Root, relSlash string) (*os.Root, bool, error) {
	_, parts, err := validateRelativeSubpath(relSlash)
	if err != nil {
		return nil, false, err
	}
	cur := base
	closeCur := func() {
		if cur != nil && cur != base {
			_ = cur.Close()
		}
	}
	for _, seg := range parts {
		fi, lerr := cur.Lstat(seg)
		if errors.Is(lerr, os.ErrNotExist) {
			closeCur()
			return nil, false, nil
		}
		if lerr != nil {
			closeCur()
			return nil, false, lerr
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			closeCur()
			return nil, false, fmt.Errorf("refusing symlink directory %q under %q", seg, relSlash)
		}
		if !fi.IsDir() {
			closeCur()
			return nil, false, fmt.Errorf("expected directory %q under %q", seg, relSlash)
		}
		next, oerr := cur.OpenRoot(seg)
		if oerr != nil {
			closeCur()
			return nil, false, oerr
		}
		if runtime.GOOS != "js" {
			dotFI, serr := next.Stat(".")
			if serr != nil {
				_ = next.Close()
				closeCur()
				return nil, false, serr
			}
			if !os.SameFile(fi, dotFI) {
				_ = next.Close()
				closeCur()
				return nil, false, fmt.Errorf("directory %q changed unexpectedly during open", seg)
			}
		}
		closeCur()
		cur = next
	}
	return cur, true, nil
}

// ensureNoSymlinkRoot ensures relSlash exists beneath base and opens a handle
// pinned to the final directory, rejecting any pre-existing or concurrently
// injected symbolic links along the path.
func ensureNoSymlinkRoot(base *os.Root, relSlash string) (*os.Root, error) {
	if relSlash == "" || relSlash == "." {
		return base.OpenRoot(".")
	}
	_, parts, err := validateRelativeSubpath(relSlash)
	if err != nil {
		return nil, err
	}
	cur := base
	closeCur := func() {
		if cur != nil && cur != base {
			_ = cur.Close()
		}
	}
	for _, seg := range parts {
		fi, lerr := cur.Lstat(seg)
		if errors.Is(lerr, os.ErrNotExist) {
			if mkErr := cur.Mkdir(seg, 0o755); mkErr != nil && !errors.Is(mkErr, os.ErrExist) {
				closeCur()
				return nil, mkErr
			}
			fi, lerr = cur.Lstat(seg)
		}
		if lerr != nil {
			closeCur()
			return nil, lerr
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			closeCur()
			return nil, fmt.Errorf("refusing symlink directory %q under %q", seg, relSlash)
		}
		if !fi.IsDir() {
			closeCur()
			return nil, fmt.Errorf("expected directory %q under %q", seg, relSlash)
		}
		next, oerr := cur.OpenRoot(seg)
		if oerr != nil {
			closeCur()
			return nil, oerr
		}
		if runtime.GOOS != "js" {
			dotFI, serr := next.Stat(".")
			if serr != nil {
				_ = next.Close()
				closeCur()
				return nil, serr
			}
			if !os.SameFile(fi, dotFI) {
				_ = next.Close()
				closeCur()
				return nil, fmt.Errorf("directory %q changed unexpectedly during open", seg)
			}
		}
		closeCur()
		cur = next
	}
	return cur, nil
}

func (c *managerConfig) installPackage(ctx context.Context, pkg nativedeps.Package) error {
	ctx, cancel := c.withOperationTimeout(ctx)
	defer cancel()

	destDir := nativedeps.InstallDir(c.RootDir, pkg)
	installSubdir := path.Join("third_party", path.Clean(filepath.ToSlash(pkg.InstallSubdir)))
	if !c.DryRun {
		if err := c.checkInstallFromOverlap(pkg); err != nil {
			return err
		}
	}

	// If RootDir already exists, pre-check for symlink tampering along third_party/<component>/<target>
	// before honoring !Force fast path.
	var wsRoot *os.Root
	if info, err := os.Stat(c.RootDir); err == nil {
		if !info.IsDir() {
			return fmt.Errorf("root directory %q is not a directory", c.RootDir)
		}
		wsRoot, err = os.OpenRoot(c.RootDir)
		if err != nil {
			return err
		}
		defer wsRoot.Close()

		if existingRoot, found, checkErr := openExistingNoSymlinkSubdir(wsRoot, installSubdir); checkErr != nil {
			if !c.Force || !errors.Is(checkErr, os.ErrPermission) {
				return checkErr
			}
		} else if found {
			verifyErr := nativedeps.VerifyRootDirectory(pkg, existingRoot)
			_ = existingRoot.Close()
			if !c.Force && verifyErr == nil {
				c.logf("ambi-dependencies: %s (%s) %s verified at %s", pkg.Component, pkg.Target, pkg.Version, destDir)
				return nil
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	if c.DryRun {
		c.logf("ambi-dependencies: [dry-run] would install %s (%s) %s to %s", pkg.Component, pkg.Target, pkg.Version, destDir)
		return nil
	}

	// Reject writes before creating even the lock directory on lock_other hosts.
	switch runtime.GOOS {
	case "darwin", "linux", "windows":
	default:
		return fmt.Errorf("install requires a kernel file lock on %s: %w", runtime.GOOS, errors.ErrUnsupported)
	}

	if wsRoot == nil {
		if err := os.MkdirAll(c.RootDir, 0o755); err != nil {
			return err
		}
		var err error
		wsRoot, err = os.OpenRoot(c.RootDir)
		if err != nil {
			return err
		}
		defer wsRoot.Close()
	}

	locksRoot, err := ensureNoSymlinkRoot(wsRoot, "third_party/.locks")
	if err != nil {
		return err
	}
	defer locksRoot.Close()

	targetSeg := strings.ReplaceAll(pkg.Target, "/", "-")
	lockKey := filepath.Clean(c.RootDir) + "|" + pkg.Component + "|" + targetSeg
	lockFileName := pkg.Component + "-" + targetSeg + ".lock"
	unlock, err := acquireComponentLock(ctx, locksRoot, lockKey, lockFileName)
	if err != nil {
		return err
	}
	defer unlock()

	if err := c.recoverInterruptedPackageBackup(wsRoot, installSubdir, pkg); err != nil {
		return err
	}

	// Double-check after acquiring the component lock so concurrent installs
	// do not duplicate work once the winner has published atomically.
	if existingRoot, found, checkErr := openExistingNoSymlinkSubdir(wsRoot, installSubdir); checkErr != nil {
		if !c.Force || !errors.Is(checkErr, os.ErrPermission) {
			return checkErr
		}
	} else if found {
		verifyErr := nativedeps.VerifyRootDirectory(pkg, existingRoot)
		_ = existingRoot.Close()
		if !c.Force && verifyErr == nil {
			c.logf("ambi-dependencies: %s (%s) %s verified at %s", pkg.Component, pkg.Target, pkg.Version, destDir)
			return nil
		}
	}

	stageDir, err := os.MkdirTemp("", "ambi-deps-stage-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stageDir)
	stageRoot, err := os.OpenRoot(stageDir)
	if err != nil {
		return err
	}
	defer stageRoot.Close()

	snapDir, err := os.MkdirTemp("", "ambi-deps-snap-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(snapDir)
	snapRoot, err := os.OpenRoot(snapDir)
	if err != nil {
		return err
	}
	defer snapRoot.Close()

	archiveFiles, downloadFiles, contentFiles := splitFilesBySource(pkg.Files)

	if len(archiveFiles) > 0 {
		if err := c.stageArchiveFiles(ctx, pkg, archiveFiles, stageRoot, snapRoot); err != nil {
			return err
		}
	}
	for _, f := range downloadFiles {
		if err := c.stageDownloadedFile(ctx, pkg, f, stageRoot, snapRoot); err != nil {
			return err
		}
	}
	for _, f := range contentFiles {
		if _, err := writeStagedFileInRoot(stageRoot, f, strings.NewReader(f.Content)); err != nil {
			return err
		}
	}

	// Verify all staged files exist and match their pinned SHA-256 digests and sizes before publishing.
	if err := nativedeps.VerifyRootDirectory(pkg, stageRoot); err != nil {
		return fmt.Errorf("staged verification failed: %w", err)
	}

	compParentRel := path.Dir(installSubdir)
	compTargetSeg := path.Base(installSubdir)
	compRoot, err := ensureNoSymlinkRoot(wsRoot, compParentRel)
	if err != nil {
		return err
	}
	defer compRoot.Close()

	return publishPackageAtomically(compRoot, compTargetSeg, stageRoot, pkg)
}

func splitFilesBySource(files []nativedeps.File) (archiveFiles, downloadFiles, contentFiles []nativedeps.File) {
	for _, f := range files {
		switch {
		case f.ArchivePath != "":
			archiveFiles = append(archiveFiles, f)
		case f.DownloadURL != "":
			downloadFiles = append(downloadFiles, f)
		case f.Content != "":
			contentFiles = append(contentFiles, f)
		}
	}
	return archiveFiles, downloadFiles, contentFiles
}

func (c *managerConfig) stageArchiveFiles(ctx context.Context, pkg nativedeps.Package, files []nativedeps.File, stageRoot, snapRoot *os.Root) error {
	// 1. Offline local source or verified cache hit, snapshotted once into snapRoot.
	snapFile, snapSize, localLabel, found, err := c.resolveLocalOrCachedSnapshot(pkg, pkg.Archive, snapRoot, "archive-"+randomHexSuffix())
	if err != nil {
		return err
	}
	if found {
		defer snapFile.Close()
		c.logf("ambi-dependencies: %s (%s) using local archive %s", pkg.Component, pkg.Target, localLabel)
		return extractArchiveFromHandle(snapFile, snapSize, pkg.Archive.Format, files, stageRoot)
	}
	if c.DisableNet {
		return fmt.Errorf("offline mode: archive for %s (%s) not found in local sources or cache", pkg.Component, pkg.Target)
	}

	targetURL, err := c.resolvedURL(pkg, pkg.Archive.URL)
	if err != nil {
		return err
	}
	redactedURL := nativedeps.RedactURL(targetURL)

	// 2. For ZIP archives, try HTTP Range selective member fetch before full download.
	if pkg.Archive.Format == nativedeps.FormatZip {
		zr, ra, rangeErr := openRemoteZip(ctx, c.httpClient(), targetURL, pkg.Archive.Size)
		if rangeErr == nil {
			extractErr := extractZipMembers(zr, files, stageRoot)
			if extractErr == nil {
				if verifyErr := verifyFileListInRoot(stageRoot, files); verifyErr == nil {
					stats := ra.snapshotStats()
					c.logf("ambi-dependencies: %s (%s) fetched %d bytes via HTTP Range (archive total %d bytes, %d requests, %d cache evictions, %d slow-path reads)",
						pkg.Component, pkg.Target, stats.BytesFetched, ra.Size(), stats.Requests, stats.CacheEvictions, stats.SlowPathReads)
					return nil
				}
			} else if !isRecoverableRangeExtractionError(extractErr, ra) {
				return nativedeps.SanitizeError(extractErr, targetURL)
			}
			// Clear partial staged files before falling back to full download + archive digest verification.
			removeStagedFilesInRoot(stageRoot, files)
		} else if !errors.Is(rangeErr, errRangeFallback) {
			return nativedeps.SanitizeError(rangeErr, targetURL)
		}
	}

	// 3. Full archive fallback (mandatory for tar.gz and fallback for non-range ZIP servers).
	c.logf("ambi-dependencies: %s (%s) downloading %s", pkg.Component, pkg.Target, redactedURL)
	snapFile, snapSize, err = c.downloadAndVerifySnapshot(ctx, pkg, pkg.Archive, targetURL, snapRoot, "archive-dl-"+randomHexSuffix())
	if err != nil {
		return err
	}
	defer snapFile.Close()
	return extractArchiveFromHandle(snapFile, snapSize, pkg.Archive.Format, files, stageRoot)
}

func isRecoverableRangeExtractionError(err error, ra *httpRangeReaderAt) bool {
	if ra != nil && ra.fatalError() != nil {
		return false
	}
	if errors.Is(err, errFetchPolicy) ||
		errors.Is(err, errArchiveLimit) ||
		errors.Is(err, errRangeProtocol) ||
		errors.Is(err, errRangeBudgetExceeded) ||
		errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, context.Canceled) {
		return false
	}
	return true
}

func (c *managerConfig) stageDownloadedFile(ctx context.Context, pkg nativedeps.Package, f nativedeps.File, stageRoot, snapRoot *os.Root) error {
	src := nativedeps.Source{URL: f.DownloadURL, SHA256: f.SHA256, Size: f.Size}
	snapFile, _, _, found, err := c.resolveLocalOrCachedSnapshot(pkg, src, snapRoot, "file-"+randomHexSuffix())
	if err != nil {
		return err
	}
	if found {
		defer snapFile.Close()
		_, err = writeStagedFileInRoot(stageRoot, f, snapFile)
		return err
	}
	if c.DisableNet {
		return fmt.Errorf("offline mode: file %s for %s (%s) not found in local sources or cache", f.Path, pkg.Component, pkg.Target)
	}
	targetURL, err := c.resolvedURL(pkg, f.DownloadURL)
	if err != nil {
		return err
	}
	snapFile, _, err = c.downloadAndVerifySnapshot(ctx, pkg, src, targetURL, snapRoot, "file-dl-"+randomHexSuffix())
	if err != nil {
		return err
	}
	defer snapFile.Close()
	_, err = writeStagedFileInRoot(stageRoot, f, snapFile)
	return err
}

func (c *managerConfig) downloadPackage(ctx context.Context, pkg nativedeps.Package, outDir string) error {
	ctx, cancel := c.withOperationTimeout(ctx)
	defer cancel()

	sources := []nativedeps.Source{pkg.Archive}
	for _, f := range pkg.Files {
		if f.DownloadURL != "" {
			sources = append(sources, nativedeps.Source{URL: f.DownloadURL, SHA256: f.SHA256, Size: f.Size})
		}
	}

	var (
		snapDir     string
		snapRoot    *os.Root
		outBaseRoot *os.Root
	)
	defer func() {
		if snapRoot != nil {
			_ = snapRoot.Close()
		}
		if snapDir != "" {
			_ = os.RemoveAll(snapDir)
		}
		if outBaseRoot != nil {
			_ = outBaseRoot.Close()
		}
	}()

	ensureSnapRoot := func() (*os.Root, error) {
		if snapRoot != nil {
			return snapRoot, nil
		}
		var err error
		snapDir, err = os.MkdirTemp("", "ambi-deps-dlsnap-*")
		if err != nil {
			return nil, err
		}
		snapRoot, err = os.OpenRoot(snapDir)
		if err != nil {
			return nil, err
		}
		return snapRoot, nil
	}

	ensureOutDirRoot := func() (*os.Root, error) {
		if outBaseRoot == nil {
			if err := os.MkdirAll(outDir, 0o755); err != nil {
				return nil, err
			}
			var openErr error
			outBaseRoot, openErr = os.OpenRoot(outDir)
			if openErr != nil {
				return nil, openErr
			}
		}
		return ensureNoSymlinkRoot(outBaseRoot, pkg.Component+"/"+pkg.Version)
	}

	for _, src := range sources {
		name, err := sourceFileName(src.URL)
		if err != nil {
			return err
		}
		destPath := filepath.Join(outDir, pkg.Component, pkg.Version, name)

		// Read-only check against existing outDir without creating it prematurely.
		if verified, checkErr := checkExistingOutputFile(outDir, pkg.Component+"/"+pkg.Version, name, src); checkErr != nil {
			return checkErr
		} else if verified {
			c.logf("ambi-dependencies: cached %s", destPath)
			continue
		}

		if c.DryRun {
			if _, found, err := c.findVerifiedLocalOrCachedPath(pkg, src); err != nil {
				return err
			} else if found {
				c.logf("ambi-dependencies: [dry-run] would copy %s", destPath)
				continue
			}
			if c.DisableNet {
				c.logf("ambi-dependencies: [dry-run] offline mode: missing local source for %s (%s)", pkg.Component, nativedeps.RedactURL(src.URL))
				continue
			}
			targetURL, err := c.resolvedURL(pkg, src.URL)
			if err != nil {
				return err
			}
			c.logf("ambi-dependencies: [dry-run] would download %s to %s", nativedeps.RedactURL(targetURL), destPath)
			continue
		}

		aliased, aliasErr := c.aliasesFromPath(outDir, pkg, name)
		if aliasErr != nil {
			return fmt.Errorf("resolve output path %q: %w", destPath, aliasErr)
		}
		if aliased {
			return fmt.Errorf("refusing to modify read-only -from source %q via output %q", c.FromPath, destPath)
		}

		sr, err := ensureSnapRoot()
		if err != nil {
			return err
		}
		// Try local -from or cache before resolving mirror URLs so offline paths
		// never depend on mirror resolution.
		snapFile, snapSize, _, found, err := c.resolveLocalOrCachedSnapshot(pkg, src, sr, "dl-"+randomHexSuffix())
		if err != nil {
			return err
		}
		if found {
			destSubRoot, err := ensureOutDirRoot()
			if err != nil {
				_ = snapFile.Close()
				return err
			}
			err = writeReaderToRootVerified(destSubRoot, name, snapFile, src.SHA256, snapSize, 0o644)
			_ = destSubRoot.Close()
			_ = snapFile.Close()
			if err != nil {
				return err
			}
			c.logf("ambi-dependencies: copied %s", destPath)
			continue
		}

		if c.DisableNet {
			return fmt.Errorf("offline mode: cannot download %s", nativedeps.RedactURL(src.URL))
		}

		targetURL, err := c.resolvedURL(pkg, src.URL)
		if err != nil {
			return err
		}
		redactedURL := nativedeps.RedactURL(targetURL)
		c.logf("ambi-dependencies: downloading %s -> %s", redactedURL, destPath)

		dlFile, dlSize, err := c.downloadToSnapshot(ctx, targetURL, src, sr, "net-"+randomHexSuffix())
		if err != nil {
			return err
		}
		destSubRoot, err := ensureOutDirRoot()
		if err != nil {
			_ = dlFile.Close()
			return err
		}
		err = writeReaderToRootVerified(destSubRoot, name, dlFile, src.SHA256, dlSize, 0o644)
		_ = destSubRoot.Close()
		_ = dlFile.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func checkExistingOutputFile(outDir, relSubdir, fileName string, src nativedeps.Source) (bool, error) {
	cleanName, err := validateSingleEntryName(fileName)
	if err != nil {
		return false, err
	}
	info, err := os.Stat(outDir)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.IsDir() {
		return false, fmt.Errorf("output directory %q is not a directory", outDir)
	}
	baseRoot, err := os.OpenRoot(outDir)
	if err != nil {
		return false, err
	}
	defer baseRoot.Close()
	subRoot, found, err := openExistingNoSymlinkSubdir(baseRoot, relSubdir)
	if err != nil || !found {
		return false, err
	}
	defer subRoot.Close()

	fi, err := subRoot.Lstat(cleanName)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return false, fmt.Errorf("refusing symlink output file %q", path.Join(relSubdir, cleanName))
	}
	if !fi.Mode().IsRegular() {
		return false, nil
	}
	if src.Size > 0 && fi.Size() != src.Size {
		return false, nil
	}
	f, err := subRoot.Open(cleanName)
	if err != nil {
		return false, nil
	}
	defer f.Close()
	if _, err := nativedeps.VerifyReader(f, src.SHA256, src.Size); err != nil {
		return false, nil
	}
	return true, nil
}

func (c *managerConfig) fromCandidates(pkg nativedeps.Package, fileName string) ([]string, error) {
	if c.FromPath == "" {
		return nil, nil
	}
	info, err := os.Stat(c.FromPath)
	if err != nil {
		return nil, fmt.Errorf("-from %q: %w", c.FromPath, err)
	}
	base := c.FromPath
	if resolved, rerr := filepath.EvalSymlinks(c.FromPath); rerr == nil {
		base = resolved
	}
	if !info.IsDir() {
		return []string{base}, nil
	}
	return []string{
		filepath.Join(base, pkg.Component, pkg.Version, fileName),
		filepath.Join(base, fileName),
	}, nil
}

func (c *managerConfig) findVerifiedLocalOrCachedPath(pkg nativedeps.Package, src nativedeps.Source) (string, bool, error) {
	fileName, err := sourceFileName(src.URL)
	if err != nil {
		return "", false, err
	}
	fromPaths, err := c.fromCandidates(pkg, fileName)
	if err != nil {
		return "", false, err
	}
	for _, candidate := range fromPaths {
		if err := nativedeps.VerifyFileExact(candidate, src.SHA256, src.Size); err == nil {
			return candidate, true, nil
		}
	}
	if c.CacheDir != "" {
		if verified, checkErr := checkExistingOutputFile(c.CacheDir, pkg.Component+"/"+pkg.Version, fileName, src); checkErr == nil && verified {
			return filepath.Join(c.CacheDir, pkg.Component, pkg.Version, fileName), true, nil
		}
	}
	return "", false, nil
}

func (c *managerConfig) resolveLocalOrCachedSnapshot(pkg nativedeps.Package, src nativedeps.Source, snapRoot *os.Root, snapBase string) (*os.File, int64, string, bool, error) {
	fileName, err := sourceFileName(src.URL)
	if err != nil {
		return nil, 0, "", false, err
	}
	fromPaths, err := c.fromCandidates(pkg, fileName)
	if err != nil {
		return nil, 0, "", false, err
	}
	// User-supplied -from paths are strictly read-only: skip on mismatch and never delete.
	for i, candidate := range fromPaths {
		if f, n, snapErr := copyPathToVerifiedSnapshot(candidate, src, snapRoot, fmt.Sprintf("%s-from-%d", snapBase, i)); snapErr == nil {
			return f, n, candidate, true, nil
		}
	}
	if c.CacheDir == "" {
		return nil, 0, "", false, nil
	}
	return c.resolveCachedSnapshot(pkg, src, fileName, fromPaths, snapRoot, snapBase+"-cache")
}

func (c *managerConfig) resolveCachedSnapshot(pkg nativedeps.Package, src nativedeps.Source, fileName string, fromPaths []string, snapRoot *os.Root, snapName string) (*os.File, int64, string, bool, error) {
	cleanName, err := validateSingleEntryName(fileName)
	if err != nil {
		return nil, 0, "", false, nil
	}
	info, err := os.Stat(c.CacheDir)
	if err != nil || !info.IsDir() {
		return nil, 0, "", false, nil
	}
	cacheBase, err := os.OpenRoot(c.CacheDir)
	if err != nil {
		return nil, 0, "", false, nil
	}
	defer cacheBase.Close()

	cacheSubRoot, found, err := openExistingNoSymlinkSubdir(cacheBase, pkg.Component+"/"+pkg.Version)
	if err != nil || !found {
		return nil, 0, "", false, nil
	}
	defer cacheSubRoot.Close()

	fi, err := cacheSubRoot.Lstat(cleanName)
	if err != nil {
		return nil, 0, "", false, nil
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return nil, 0, "", false, nil
	}

	cachePath := filepath.Join(c.CacheDir, pkg.Component, pkg.Version, cleanName)
	in, err := cacheSubRoot.Open(cleanName)
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			c.removeUnusableCacheEntry(cacheSubRoot, pkg, cleanName, cachePath, fi, fromPaths, err)
		}
		return nil, 0, "", false, nil
	}
	f, n, snapErr := copyOpenFileToVerifiedSnapshot(in, fi, cachePath, src, snapRoot, snapName)
	_ = in.Close()
	if snapErr == nil {
		return f, n, cachePath, true, nil
	}
	if !errors.Is(snapErr, errSourceCorrupt) {
		return nil, 0, "", false, nil
	}
	c.removeUnusableCacheEntry(cacheSubRoot, pkg, cleanName, cachePath, fi, fromPaths, snapErr)
	return nil, 0, "", false, nil
}

func (c *managerConfig) removeUnusableCacheEntry(cacheSubRoot *os.Root, pkg nativedeps.Package, cleanName, cachePath string, expectedFI os.FileInfo, fromPaths []string, reason error) {
	if aliased, err := c.aliasesFromPath(c.CacheDir, pkg, cleanName); err != nil || aliased || matchesAnyPathFileInfo(expectedFI, fromPaths...) {
		return
	}
	// Re-check identity before warning so a concurrently installed replacement
	// inode is neither logged as corrupt nor deleted.
	if _, same, checkErr := verifySameRegularFileInRoot(cacheSubRoot, cleanName, expectedFI); checkErr != nil || !same {
		return
	}
	c.warnf("ambi-dependencies: removing corrupt cache %s: %v", cachePath, reason)
	if rmErr := removeCorruptCacheFileInRoot(cacheSubRoot, cleanName, expectedFI); rmErr != nil {
		c.warnf("ambi-dependencies: failed to remove corrupt cache %s: %v", cachePath, rmErr)
	}
}

type protectedEntry struct {
	fi   os.FileInfo
	path string
}

// fromProtection captures the Scheme A read-only -from protection contract:
//   - protected holds existing entries (-from root, -from/<comp>, -from/<comp>/<ver>,
//     and all package source candidate files including extra DownloadURL files) that
//     no write target may match or descend into.
//   - reverseCandidates holds raw paths rooted at -from (including symlinks to
//     dangling or permission-gated targets) that no replaced install or recovered
//     .backup-<target>-* directory may contain.
//
// Explicitly out of scope under Scheme A: root-created bind mounts on unrelated
// interior subdirectories, nested mounts inside install target trees, and
// clearing FILE_ATTRIBUTE_READONLY on user-created hardlinks on legacy Windows
// volumes lacking FILE_DISPOSITION_IGNORE_READONLY_ATTRIBUTE.
type fromProtection struct {
	protected         []protectedEntry
	reverseCandidates []string
}

func statProtectedEntry(p string) (protectedEntry, bool, error) {
	fi, err := os.Stat(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) {
			return protectedEntry{}, false, nil
		}
		return protectedEntry{}, false, err
	}
	resolved, err := evalSymlinksFn(p)
	if err != nil {
		return protectedEntry{}, false, err
	}
	abs, err := filepath.Abs(resolved)
	if err != nil {
		return protectedEntry{}, false, err
	}
	return protectedEntry{fi: fi, path: abs}, true, nil
}

func packageSourceFileNames(pkg nativedeps.Package, extra ...string) []string {
	var names []string
	add := func(name string) {
		if name != "" && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	if pkg.Archive.URL != "" {
		if name, err := sourceFileName(pkg.Archive.URL); err == nil {
			add(name)
		}
	}
	for _, f := range pkg.Files {
		if f.DownloadURL != "" {
			if name, err := sourceFileName(f.DownloadURL); err == nil {
				add(name)
			}
		}
	}
	for _, name := range extra {
		add(name)
	}
	return names
}

func (c *managerConfig) collectFromProtection(pkg nativedeps.Package, extraFiles ...string) (fromProtection, error) {
	var spec fromProtection
	if c.FromPath == "" {
		return spec, nil
	}
	spec.reverseCandidates = append(spec.reverseCandidates, c.FromPath)

	fromEntry, exists, err := statProtectedEntry(c.FromPath)
	if err != nil {
		return spec, err
	}
	if !exists {
		return spec, nil
	}
	spec.protected = append(spec.protected, fromEntry)
	if !fromEntry.fi.IsDir() {
		return spec, nil
	}

	fileNames := packageSourceFileNames(pkg, extraFiles...)
	base := fromEntry.path
	for _, name := range fileNames {
		topFile := filepath.Join(base, name)
		spec.reverseCandidates = append(spec.reverseCandidates, topFile)
		fEntry, fExists, ferr := statProtectedEntry(topFile)
		if ferr != nil {
			return spec, ferr
		}
		if fExists {
			spec.protected = append(spec.protected, fEntry)
		}
	}

	compPath := filepath.Join(base, pkg.Component)
	spec.reverseCandidates = append(spec.reverseCandidates, compPath)
	compEntry, compExists, err := statProtectedEntry(compPath)
	if err != nil {
		return spec, err
	}
	if !compExists || !compEntry.fi.IsDir() {
		if compExists {
			spec.protected = append(spec.protected, compEntry)
		}
		return spec, nil
	}
	spec.protected = append(spec.protected, compEntry)

	verPath := filepath.Join(compPath, pkg.Version)
	spec.reverseCandidates = append(spec.reverseCandidates, verPath)
	verEntry, verExists, err := statProtectedEntry(verPath)
	if err != nil {
		return spec, err
	}
	if !verExists || !verEntry.fi.IsDir() {
		if verExists {
			spec.protected = append(spec.protected, verEntry)
		}
		return spec, nil
	}
	spec.protected = append(spec.protected, verEntry)

	for _, name := range fileNames {
		nestedFile := filepath.Join(verPath, name)
		spec.reverseCandidates = append(spec.reverseCandidates, nestedFile)
		fEntry, fExists, ferr := statProtectedEntry(nestedFile)
		if ferr != nil {
			return spec, ferr
		}
		if fExists {
			spec.protected = append(spec.protected, fEntry)
		}
	}
	return spec, nil
}

func trimTrailingPathSeparatorsWith(p string, volLen int, isSep func(byte) bool) string {
	for len(p) > volLen+1 && isSep(p[len(p)-1]) {
		p = p[:len(p)-1]
	}
	return p
}

// splitLastRawPathSegment strips one raw trailing segment from p without
// calling filepath.Clean (so "symlink/.." is never lexically collapsed) and
// without manually prepending getwd (preserving Windows drive-relative "C:foo"
// and volume-root "\foo" semantics).
func splitLastRawPathSegment(p string) (parent, seg string, ok bool) {
	return splitLastRawPathSegmentWith(p, len(filepath.VolumeName(p)), os.IsPathSeparator)
}

func splitLastRawPathSegmentWith(p string, volLen int, isSep func(byte) bool) (parent, seg string, ok bool) {
	p = trimTrailingPathSeparatorsWith(p, volLen, isSep)
	if len(p) <= volLen {
		return "", "", false
	}
	if len(p) == volLen+1 && isSep(p[volLen]) {
		return "", "", false
	}
	for i := len(p) - 1; i >= volLen; i-- {
		if isSep(p[i]) {
			if i == volLen {
				return p[:i+1], p[i+1:], true
			}
			return trimTrailingPathSeparatorsWith(p[:i], volLen, isSep), p[i+1:], true
		}
	}
	rest := p[volLen:]
	if rest == "." {
		return "", "", false
	}
	if volLen > 0 {
		return p[:volLen] + ".", rest, true
	}
	return ".", rest, true
}

func resolveSymlinkTargetWith(linkPath, target, linkVol, targetVol string, sep byte, isAbs func(string) bool, isSep func(byte) bool) string {
	if isAbs(target) || targetVol != "" {
		return target
	}
	if isSep(target[0]) {
		return linkVol + target
	}
	parent, _, ok := splitLastRawPathSegmentWith(linkPath, len(linkVol), isSep)
	if !ok {
		return target
	}
	if len(parent) > 0 && isSep(parent[len(parent)-1]) {
		return parent + target
	}
	return parent + string(sep) + target
}

// resolveSymlinkStep checks whether cur (after trimming trailing separators) is
// a symbolic link via os.Lstat. When it is, Readlink is resolved relative to
// cur's raw parent without calling filepath.Join (preventing premature lexical
// collapse of embedded "symlink/.." segments).
func resolveSymlinkStep(cur string) (string, bool, error) {
	linkVol := filepath.VolumeName(cur)
	trimmed := trimTrailingPathSeparatorsWith(cur, len(linkVol), os.IsPathSeparator)
	lfi, err := os.Lstat(trimmed)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) {
			return "", false, nil
		}
		return "", false, err
	}
	if lfi.Mode()&os.ModeSymlink == 0 {
		return "", false, nil
	}
	target, err := os.Readlink(trimmed)
	if err != nil {
		return "", false, err
	}
	if target == "" {
		return "", false, fmt.Errorf("empty symlink target for %q", trimmed)
	}
	next := resolveSymlinkTargetWith(
		trimmed, target, linkVol, filepath.VolumeName(target),
		filepath.Separator, filepath.IsAbs, os.IsPathSeparator,
	)
	return next, true, nil
}

// resolveExistingPrefix walks rawPath upward until it reaches the longest
// existing filesystem prefix without first cleaning or prepending getwd.
// On ENOENT/EACCES it expands dangling or permission-gated symlinks (bounded by
// maxResolveSymlinkHops) before stripping one raw segment. Any other stat error
// (such as ENOTDIR, ENAMETOOLONG, ELOOP, ERROR_INVALID_NAME) or EvalSymlinks/Abs
// failure fails closed by returning an error.
func resolveExistingPrefix(rawPath string) (realPrefix string, existingFI os.FileInfo, tail []string, err error) {
	if rawPath == "" {
		return "", nil, nil, errors.New("empty path")
	}
	cur := rawPath
	hops := 0
	for {
		fi, serr := os.Stat(cur)
		if serr == nil {
			resolved, eerr := evalSymlinksFn(cur)
			if eerr != nil {
				return "", nil, nil, eerr
			}
			absPrefix, aerr := filepath.Abs(resolved)
			if aerr != nil {
				return "", nil, nil, aerr
			}
			return absPrefix, fi, tail, nil
		}
		if !errors.Is(serr, os.ErrNotExist) && !errors.Is(serr, os.ErrPermission) {
			return "", nil, nil, serr
		}
		nextLink, isLink, lerr := resolveSymlinkStep(cur)
		if lerr != nil {
			return "", nil, nil, lerr
		}
		if isLink {
			hops++
			if hops > maxResolveSymlinkHops {
				return "", nil, nil, fmt.Errorf("too many symbolic links while resolving %q", rawPath)
			}
			cur = nextLink
			continue
		}
		parent, seg, splitOK := splitLastRawPathSegment(cur)
		if !splitOK {
			return "", nil, nil, serr
		}
		tail = append(tail, seg)
		cur = parent
	}
}

func joinExistingPrefixAndTail(realPrefix string, tail []string) string {
	if len(tail) == 0 {
		return realPrefix
	}
	parts := make([]string, 0, 1+len(tail))
	parts = append(parts, realPrefix)
	for _, seg := range slices.Backward(tail) {
		parts = append(parts, seg)
	}
	return filepath.Join(parts...)
}

func matchesProtectedEntry(candidateFI os.FileInfo, candidatePath string, protected []protectedEntry) bool {
	for _, p := range protected {
		if runtime.GOOS == "js" {
			if candidatePath != "" && p.path != "" && candidatePath == p.path {
				return true
			}
			continue
		}
		if os.SameFile(candidateFI, p.fi) {
			return true
		}
	}
	return false
}

// pathMatchesOrDescendsFromResolved checks whether (realPrefix, fi) or any of
// its OS-resolved ancestor directories matches an entry in protected via kernel
// os.SameFile identity (falling back to canonical path equality on GOOS=js).
func pathMatchesOrDescendsFromResolved(realPrefix string, fi os.FileInfo, protected []protectedEntry) (bool, error) {
	if len(protected) == 0 {
		return false, nil
	}
	if matchesProtectedEntry(fi, realPrefix, protected) {
		return true, nil
	}
	cur := realPrefix
	for {
		next := filepath.Dir(cur)
		if next == cur {
			return false, nil
		}
		cur = next
		ancFI, err := os.Stat(cur)
		if err != nil {
			if errors.Is(err, os.ErrPermission) {
				continue
			}
			return false, err
		}
		if matchesProtectedEntry(ancFI, cur, protected) {
			return true, nil
		}
	}
}

func pathMatchesOrDescendsFrom(rawPath string, protected []protectedEntry) (bool, error) {
	if len(protected) == 0 {
		return false, nil
	}
	realPrefix, fi, _, err := resolveExistingPrefix(rawPath)
	if err != nil {
		return false, err
	}
	return pathMatchesOrDescendsFromResolved(realPrefix, fi, protected)
}

func checkDirContainsFrom(dirEntry protectedEntry, reverseCandidates []string, refuseMsg string) error {
	target := []protectedEntry{dirEntry}
	for _, cand := range reverseCandidates {
		hit, err := pathMatchesOrDescendsFrom(cand, target)
		if err != nil {
			return err
		}
		if hit {
			return errors.New(refuseMsg)
		}
	}
	return nil
}

func (c *managerConfig) checkInstallFromOverlap(pkg nativedeps.Package) error {
	if c.FromPath == "" {
		return nil
	}
	spec, err := c.collectFromProtection(pkg)
	if err != nil {
		return err
	}
	rootReal, rootFI, rootTail, err := resolveExistingPrefix(c.RootDir)
	if err != nil {
		return err
	}
	// Check raw c.RootDir prefix first so "<from>/new/../../outside" cannot be
	// collapsed by filepath.Join before its existing <from> prefix is caught.
	rootHit, err := pathMatchesOrDescendsFromResolved(rootReal, rootFI, spec.protected)
	if err != nil {
		return err
	}
	if rootHit {
		return fmt.Errorf("refusing to install into read-only -from source %q", c.FromPath)
	}
	if len(rootTail) == 0 && !rootFI.IsDir() {
		return nil
	}
	resolvedRoot := joinExistingPrefixAndTail(rootReal, rootTail)
	realDestDir := nativedeps.InstallDir(resolvedRoot, pkg)
	realLocksDir := filepath.Join(resolvedRoot, "third_party", ".locks")
	targetSeg := strings.ReplaceAll(pkg.Target, "/", "-")
	realLockFile := filepath.Join(realLocksDir, pkg.Component+"-"+targetSeg+".lock")

	for _, candidate := range []string{realDestDir, realLocksDir, realLockFile} {
		hit, perr := pathMatchesOrDescendsFrom(candidate, spec.protected)
		if perr != nil {
			return perr
		}
		if hit {
			return fmt.Errorf("refusing to install into read-only -from source %q", c.FromPath)
		}
	}

	// Reverse check runs unconditionally (even when FromPath could not be Stat'd
	// because realDestDir is 0o000): refuse if realDestDir contains any -from entry.
	destEntry, exists, err := statProtectedEntry(realDestDir)
	if err != nil {
		return err
	}
	if exists && destEntry.fi.IsDir() {
		return checkDirContainsFrom(
			destEntry,
			spec.reverseCandidates,
			fmt.Sprintf("refusing to replace install directory %q containing read-only -from source %q", realDestDir, c.FromPath),
		)
	}
	return nil
}

func (c *managerConfig) checkBackupFromOverlap(compRoot *os.Root, installSubdir, backup string, pkg nativedeps.Package) error {
	if c.FromPath == "" {
		return nil
	}
	spec, err := c.collectFromProtection(pkg)
	if err != nil {
		return err
	}
	backupFI, err := compRoot.Lstat(backup)
	if err != nil {
		return err
	}
	rootReal, _, rootTail, err := resolveExistingPrefix(c.RootDir)
	if err != nil {
		return err
	}
	resolvedRoot := joinExistingPrefixAndTail(rootReal, rootTail)
	backupPath := filepath.Join(resolvedRoot, filepath.FromSlash(path.Dir(installSubdir)), backup)
	evalBackup, err := evalSymlinksFn(backupPath)
	if err != nil {
		return err
	}
	backupReal, err := filepath.Abs(evalBackup)
	if err != nil {
		return err
	}
	backupEntry := protectedEntry{fi: backupFI, path: backupReal}
	refuseMsg := fmt.Sprintf("refusing to recover backup %q overlapping read-only -from source %q", backup, c.FromPath)

	hit, err := pathMatchesOrDescendsFromResolved(backupReal, backupFI, spec.protected)
	if err != nil {
		return err
	}
	if hit {
		return errors.New(refuseMsg)
	}
	return checkDirContainsFrom(backupEntry, spec.reverseCandidates, refuseMsg)
}

// aliasesFromPath reports whether writing under baseDir for (pkg, fileName)
// would create or modify anything protected by c.FromPath under Scheme A.
func (c *managerConfig) aliasesFromPath(baseDir string, pkg nativedeps.Package, fileName string) (bool, error) {
	if c.FromPath == "" || baseDir == "" {
		return false, nil
	}
	spec, err := c.collectFromProtection(pkg, fileName)
	if err != nil {
		return false, err
	}
	if len(spec.protected) == 0 {
		return false, nil
	}
	baseReal, baseFI, baseTail, err := resolveExistingPrefix(baseDir)
	if err != nil {
		return false, err
	}
	// Check raw baseDir prefix first so "<from>/new/../../outside" cannot be
	// collapsed by filepath.Join before its existing <from> prefix is caught.
	if hit, err := pathMatchesOrDescendsFromResolved(baseReal, baseFI, spec.protected); err != nil || hit {
		return hit, err
	}
	if len(baseTail) == 0 && !baseFI.IsDir() {
		return false, nil
	}
	resolvedBase := joinExistingPrefixAndTail(baseReal, baseTail)
	compPath := filepath.Join(resolvedBase, pkg.Component)
	verPath := filepath.Join(compPath, pkg.Version)
	targetPath := filepath.Join(verPath, fileName)

	for _, candidate := range []string{compPath, verPath, targetPath} {
		if hit, err := pathMatchesOrDescendsFrom(candidate, spec.protected); err != nil || hit {
			return hit, err
		}
	}
	return false, nil
}

func matchesAnyPathFileInfo(target os.FileInfo, paths ...string) bool {
	if runtime.GOOS == "js" {
		return false
	}
	for _, p := range paths {
		if other, err := os.Stat(p); err == nil && os.SameFile(target, other) {
			return true
		}
	}
	return false
}

func isSameRegularFile(expected, actual os.FileInfo) bool {
	if actual.Mode()&os.ModeSymlink != 0 || !actual.Mode().IsRegular() {
		return false
	}
	return runtime.GOOS == "js" || os.SameFile(expected, actual)
}

func isSameDirectory(expected, actual os.FileInfo) bool {
	if actual.Mode()&os.ModeSymlink != 0 || !actual.IsDir() {
		return false
	}
	return runtime.GOOS == "js" || os.SameFile(expected, actual)
}

func verifySameRegularFileInRoot(root *os.Root, cleanName string, expectedFI os.FileInfo) (os.FileInfo, bool, error) {
	curFI, err := root.Lstat(cleanName)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if !isSameRegularFile(expectedFI, curFI) {
		return nil, false, nil
	}
	return curFI, true, nil
}

func ensureCacheDirWritableInRoot(cacheSubRoot *os.Root) (bool, error) {
	dotFI, err := cacheSubRoot.Stat(".")
	if err != nil {
		return false, err
	}
	if dotFI.Mode().Perm()&0o200 != 0 {
		return false, nil
	}
	if err := cacheSubRoot.Chmod(".", dotFI.Mode().Perm()|0o700); err != nil {
		return false, err
	}
	return true, nil
}

func unlockAndRetryRemoveCacheFile(cacheSubRoot *os.Root, cleanName string, expectedFI os.FileInfo) (done bool, chmodErr, finalErr error) {
	if err := chmodReadOnlyRegularFileInRoot(cacheSubRoot, cleanName, expectedFI); err != nil {
		_, same, verr := verifySameRegularFileInRoot(cacheSubRoot, cleanName, expectedFI)
		if verr != nil {
			return true, nil, verr
		}
		if !same {
			return true, nil, nil
		}
		if !errors.Is(err, os.ErrPermission) {
			return true, nil, err
		}
		return false, err, nil
	}
	if _, same, err := verifySameRegularFileInRoot(cacheSubRoot, cleanName, expectedFI); err != nil || !same {
		return true, nil, err
	}
	retryErr := removeInRootFn(cacheSubRoot, cleanName)
	if retryErr == nil || errors.Is(retryErr, os.ErrNotExist) {
		return true, nil, nil
	}
	if !errors.Is(retryErr, os.ErrPermission) {
		return true, nil, retryErr
	}
	return false, nil, nil
}

// removeCorruptCacheFileInRoot removes a single corrupt regular cache file
// inside cacheSubRoot only while it still matches expectedFI (same inode,
// non-symlink regular file). CacheDir is a best-effort volatile cache without
// a cross-process lock: concurrent writers publish via atomic rename, and this
// helper never calls RemoveAll and re-verifies Lstat + os.SameFile before
// every unlock or Remove retry so a concurrently installed replacement inode
// is never deleted.
func removeCorruptCacheFileInRoot(cacheSubRoot *os.Root, fileName string, expectedFI os.FileInfo) error {
	cleanName, err := validateSingleEntryName(fileName)
	if err != nil {
		return err
	}
	_, same, err := verifySameRegularFileInRoot(cacheSubRoot, cleanName, expectedFI)
	if err != nil || !same {
		return err
	}
	rmErr := removeInRootFn(cacheSubRoot, cleanName)
	if rmErr == nil || errors.Is(rmErr, os.ErrNotExist) {
		return nil
	}
	if !errors.Is(rmErr, os.ErrPermission) {
		return rmErr
	}

	curFI, same, err := verifySameRegularFileInRoot(cacheSubRoot, cleanName, expectedFI)
	if err != nil || !same {
		return err
	}
	var fileChmodErr error
	if needsReadOnlyFileUnlock && curFI.Mode().Perm()&0o200 == 0 {
		retryDone, chmodErr, retryErr := unlockAndRetryRemoveCacheFile(cacheSubRoot, cleanName, expectedFI)
		if retryDone {
			return retryErr
		}
		fileChmodErr = chmodErr
	}

	if _, same, err = verifySameRegularFileInRoot(cacheSubRoot, cleanName, expectedFI); err != nil || !same {
		return err
	}
	unlocked, dirChmodErr := ensureCacheDirWritableInRoot(cacheSubRoot)
	if dirChmodErr != nil {
		return errors.Join(rmErr, fileChmodErr, dirChmodErr)
	}
	if !unlocked {
		return errors.Join(rmErr, fileChmodErr)
	}
	if _, same, err = verifySameRegularFileInRoot(cacheSubRoot, cleanName, expectedFI); err != nil || !same {
		return err
	}
	if retryErr := removeInRootFn(cacheSubRoot, cleanName); retryErr != nil && !errors.Is(retryErr, os.ErrNotExist) {
		return retryErr
	}
	return nil
}

func copyPathToVerifiedSnapshot(srcPath string, src nativedeps.Source, snapRoot *os.Root, snapName string) (*os.File, int64, error) {
	in, err := os.Open(srcPath)
	if err != nil {
		return nil, 0, err
	}
	defer in.Close()
	return copyOpenFileToVerifiedSnapshot(in, nil, srcPath, src, snapRoot, snapName)
}

func copyOpenFileToVerifiedSnapshot(in *os.File, expectedFI os.FileInfo, srcPath string, src nativedeps.Source, snapRoot *os.Root, snapName string) (*os.File, int64, error) {
	fi, err := in.Stat()
	if err != nil {
		return nil, 0, err
	}
	if expectedFI != nil && runtime.GOOS != "js" && !os.SameFile(expectedFI, fi) {
		return nil, 0, fmt.Errorf("%q changed unexpectedly during open", srcPath)
	}
	if !fi.Mode().IsRegular() {
		return nil, 0, fmt.Errorf("%q is not a regular file", srcPath)
	}
	if src.Size > 0 && fi.Size() != src.Size {
		return nil, 0, fmt.Errorf("%w: %q size mismatch: expected %d, got %d", errSourceCorrupt, srcPath, src.Size, fi.Size())
	}
	if fi.Size() > maxArchiveDownloadBytes {
		return nil, 0, fmt.Errorf("%w: %w: %q size %d exceeds max %d", errSourceCorrupt, errArchiveLimit, srcPath, fi.Size(), maxArchiveDownloadBytes)
	}

	out, err := snapRoot.OpenFile(snapName, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return nil, 0, err
	}
	cleanup := func() {
		_ = out.Close()
		_ = snapRoot.Remove(snapName)
	}

	limit := int64(maxArchiveDownloadBytes)
	if src.Size > 0 {
		limit = min(src.Size, int64(maxArchiveDownloadBytes))
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, h), io.LimitReader(in, limit+1))
	if err != nil {
		cleanup()
		return nil, 0, err
	}
	if n > limit {
		cleanup()
		return nil, 0, fmt.Errorf("%w: %w: %q exceeded size limit %d", errSourceCorrupt, errArchiveLimit, srcPath, limit)
	}
	if src.Size > 0 && n != src.Size {
		cleanup()
		return nil, 0, fmt.Errorf("%w: %q size mismatch: expected %d, got %d", errSourceCorrupt, srcPath, src.Size, n)
	}
	got := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(got, src.SHA256) {
		cleanup()
		return nil, 0, fmt.Errorf("%w: SHA-256 mismatch at %q: expected %s, got %s", errSourceCorrupt, srcPath, src.SHA256, got)
	}
	if _, err := out.Seek(0, io.SeekStart); err != nil {
		cleanup()
		return nil, 0, err
	}
	return out, n, nil
}

func (c *managerConfig) writeVerifiedCache(pkg nativedeps.Package, src nativedeps.Source, snapFile *os.File, size int64) {
	if c.CacheDir == "" {
		return
	}
	name, err := sourceFileName(src.URL)
	if err != nil {
		return
	}
	if aliased, err := c.aliasesFromPath(c.CacheDir, pkg, name); err != nil || aliased {
		return
	}
	if err := os.MkdirAll(c.CacheDir, 0o755); err != nil {
		return
	}
	cacheBase, err := os.OpenRoot(c.CacheDir)
	if err != nil {
		return
	}
	defer cacheBase.Close()
	cacheDirRoot, err := ensureNoSymlinkRoot(cacheBase, pkg.Component+"/"+pkg.Version)
	if err != nil {
		return
	}
	defer cacheDirRoot.Close()
	_ = writeReaderToRootVerified(cacheDirRoot, name, snapFile, src.SHA256, size, 0o644)
}

func (c *managerConfig) downloadAndVerifySnapshot(ctx context.Context, pkg nativedeps.Package, src nativedeps.Source, targetURL string, snapRoot *os.Root, snapName string) (*os.File, int64, error) {
	snapFile, size, err := c.downloadToSnapshot(ctx, targetURL, src, snapRoot, snapName)
	if err != nil {
		return nil, 0, err
	}
	if c.CacheDir != "" {
		c.writeVerifiedCache(pkg, src, snapFile, size)
		// Always rewind snapFile and keep reading from the private verified handle;
		// never reopen from the shared cache directory.
		if _, seekErr := snapFile.Seek(0, io.SeekStart); seekErr != nil {
			_ = snapFile.Close()
			return nil, 0, seekErr
		}
	}
	return snapFile, size, nil
}

func (c *managerConfig) downloadToTempAndVerify(ctx context.Context, targetURL, wantSHA256 string) (string, func(), error) {
	ctx, cancel := c.withOperationTimeout(ctx)
	defer cancel()

	dir, err := os.MkdirTemp("", "ambi-deps-dl-*")
	if err != nil {
		return "", func() {}, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		_ = os.RemoveAll(dir)
		return "", func() {}, err
	}
	f, _, err := c.downloadToSnapshot(ctx, targetURL, nativedeps.Source{URL: targetURL, SHA256: wantSHA256}, root, "payload")
	_ = root.Close()
	if err != nil {
		_ = os.RemoveAll(dir)
		return "", func() {}, err
	}
	name := f.Name()
	_ = f.Close()
	return name, func() { _ = os.RemoveAll(dir) }, nil
}

func (c *managerConfig) downloadToSnapshot(ctx context.Context, targetURL string, src nativedeps.Source, snapRoot *os.Root, snapName string) (*os.File, int64, error) {
	redactedURL := nativedeps.RedactURL(targetURL)
	if src.Size > maxArchiveDownloadBytes {
		return nil, 0, fmt.Errorf("%w: pinned size %d exceeds limit %d for %s",
			errArchiveLimit, src.Size, maxArchiveDownloadBytes, redactedURL)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, 0, nativedeps.SanitizeError(err, targetURL)
	}
	resp, err := doHTTPWithRetry(ctx, c.httpClient(), req, retryHooks{})
	if err != nil {
		return nil, 0, fmt.Errorf("download %s: %w", redactedURL, nativedeps.SanitizeError(err, targetURL))
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		drainBounded(resp.Body, maxErrorBodyDrainBytes)
		return nil, 0, fmt.Errorf("download %s: HTTP %d", redactedURL, resp.StatusCode)
	}
	if resp.ContentLength > maxArchiveDownloadBytes {
		return nil, 0, fmt.Errorf("%w: download %s Content-Length %d exceeds limit %d",
			errArchiveLimit, redactedURL, resp.ContentLength, maxArchiveDownloadBytes)
	}
	if src.Size > 0 && resp.ContentLength >= 0 && resp.ContentLength != src.Size {
		return nil, 0, fmt.Errorf("%w: download %s Content-Length %d != expected %d",
			errArchiveLimit, redactedURL, resp.ContentLength, src.Size)
	}

	out, err := snapRoot.OpenFile(snapName, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return nil, 0, err
	}
	cleanup := func() {
		_ = out.Close()
		_ = snapRoot.Remove(snapName)
	}

	limit := int64(maxArchiveDownloadBytes)
	if src.Size > 0 {
		limit = min(src.Size, int64(maxArchiveDownloadBytes))
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, h), io.LimitReader(resp.Body, limit+1))
	if err != nil {
		cleanup()
		return nil, 0, fmt.Errorf("read %s: %w", redactedURL, nativedeps.SanitizeError(err, targetURL))
	}
	if n > limit {
		cleanup()
		return nil, 0, fmt.Errorf("%w: download %s exceeded byte limit %d", errArchiveLimit, redactedURL, limit)
	}
	if src.Size > 0 && n != src.Size {
		cleanup()
		return nil, 0, fmt.Errorf("%w: download %s size mismatch: expected %d, got %d", errArchiveLimit, redactedURL, src.Size, n)
	}
	gotSHA256 := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(gotSHA256, src.SHA256) {
		cleanup()
		return nil, 0, fmt.Errorf("SHA-256 mismatch for %s: expected %s, got %s", redactedURL, src.SHA256, gotSHA256)
	}
	if _, err := out.Seek(0, io.SeekStart); err != nil {
		cleanup()
		return nil, 0, err
	}
	return out, n, nil
}

func sourceFileName(rawURL string) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", nativedeps.SanitizeError(err, rawURL)
	}
	name := path.Base(u.Path)
	if name == "" || name == "." || name == ".." || name == "/" || strings.Contains(name, "\\") {
		return "", fmt.Errorf("cannot determine safe file name from %q", nativedeps.RedactURL(rawURL))
	}
	return name, nil
}

func extractArchiveFromHandle(f *os.File, size int64, format nativedeps.ArchiveFormat, files []nativedeps.File, stageRoot *os.Root) error {
	switch format {
	case nativedeps.FormatZip:
		zr, err := zip.NewReader(f, size)
		if err != nil {
			return err
		}
		return extractZipMembers(zr, files, stageRoot)
	case nativedeps.FormatTarGz:
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return err
		}
		return extractTarGzMembers(f, files, stageRoot)
	default:
		return fmt.Errorf("unsupported archive format %q", format)
	}
}

func extractZipMembers(zr *zip.Reader, files []nativedeps.File, stageRoot *os.Root) error {
	if len(zr.File) > maxArchiveEntries {
		return fmt.Errorf("%w: ZIP entry count %d exceeds limit %d", errArchiveLimit, len(zr.File), maxArchiveEntries)
	}
	want := make(map[string]nativedeps.File, len(files))
	for _, f := range files {
		want[f.ArchivePath] = f
	}
	found := make(map[string]bool, len(files))
	var totalExtracted int64
	for _, zf := range zr.File {
		f, ok := want[zf.Name]
		if !ok {
			continue
		}
		if found[zf.Name] {
			return fmt.Errorf("%w: duplicate archive member %q", errArchiveLimit, zf.Name)
		}
		if zf.Mode().IsDir() || zf.Mode()&os.ModeType != 0 {
			return fmt.Errorf("%w: archive member %q is not a regular file", errArchiveLimit, zf.Name)
		}
		if f.Size > maxMemberExtractBytes {
			return fmt.Errorf("%w: pinned member %q size %d exceeds limit %d", errArchiveLimit, f.Path, f.Size, maxMemberExtractBytes)
		}
		if f.Size > 0 && zf.UncompressedSize64 != uint64(f.Size) {
			return fmt.Errorf("%w: archive member %q uncompressed size %d != expected %d",
				errArchiveLimit, zf.Name, zf.UncompressedSize64, f.Size)
		}
		if zf.UncompressedSize64 > maxMemberExtractBytes {
			return fmt.Errorf("%w: archive member %q uncompressed size %d exceeds limit %d",
				errArchiveLimit, zf.Name, zf.UncompressedSize64, maxMemberExtractBytes)
		}
		rc, err := zf.Open()
		if err != nil {
			return err
		}
		written, err := writeStagedFileInRoot(stageRoot, f, rc)
		closeErr := rc.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
		totalExtracted += written
		if totalExtracted > maxTotalExtractBytes {
			return fmt.Errorf("%w: cumulative extracted size %d exceeds limit %d", errArchiveLimit, totalExtracted, maxTotalExtractBytes)
		}
		found[zf.Name] = true
	}
	for _, f := range files {
		if !found[f.ArchivePath] {
			return fmt.Errorf("archive missing expected member %q", f.ArchivePath)
		}
	}
	return nil
}

func extractTarGzMembers(r io.Reader, files []nativedeps.File, stageRoot *os.Root) error {
	want := make(map[string]nativedeps.File, len(files))
	for _, f := range files {
		want[f.ArchivePath] = f
	}
	gz, err := gzip.NewReader(io.LimitReader(r, maxArchiveDownloadBytes+1))
	if err != nil {
		return err
	}
	defer gz.Close()

	tr := tar.NewReader(io.LimitReader(gz, maxTarGzStreamBytes+1))
	found := make(map[string]bool, len(files))
	var entryCount int
	var totalExtracted int64
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		entryCount++
		if entryCount > maxArchiveEntries {
			return fmt.Errorf("%w: tar.gz entry count exceeds limit %d", errArchiveLimit, maxArchiveEntries)
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
			continue
		}
		clean := strings.TrimPrefix(path.Clean(hdr.Name), "./")
		f, ok := want[clean]
		if !ok {
			continue
		}
		if found[clean] {
			return fmt.Errorf("%w: duplicate tar.gz member %q", errArchiveLimit, clean)
		}
		if hdr.Size < 0 || hdr.Size > maxMemberExtractBytes {
			return fmt.Errorf("%w: tar.gz member %q size %d out of bounds [0, %d]", errArchiveLimit, clean, hdr.Size, maxMemberExtractBytes)
		}
		if f.Size > 0 && hdr.Size != f.Size {
			return fmt.Errorf("%w: tar.gz member %q size %d != expected %d", errArchiveLimit, clean, hdr.Size, f.Size)
		}
		written, err := writeStagedFileInRoot(stageRoot, f, tr)
		if err != nil {
			return err
		}
		totalExtracted += written
		if totalExtracted > maxTotalExtractBytes {
			return fmt.Errorf("%w: cumulative extracted size %d exceeds limit %d", errArchiveLimit, totalExtracted, maxTotalExtractBytes)
		}
		found[clean] = true
		if len(found) == len(want) {
			break
		}
	}
	for _, f := range files {
		if !found[f.ArchivePath] {
			return fmt.Errorf("archive missing expected member %q", f.ArchivePath)
		}
	}
	return nil
}

func writeStagedFileInRoot(stageRoot *os.Root, f nativedeps.File, src io.Reader) (int64, error) {
	rel, _, err := validateRelativeSubpath(filepath.ToSlash(f.Path))
	if err != nil {
		return 0, err
	}
	if f.Size > maxMemberExtractBytes {
		return 0, fmt.Errorf("%w: pinned member %q size %d exceeds limit %d", errArchiveLimit, f.Path, f.Size, maxMemberExtractBytes)
	}
	parentRel := path.Dir(rel)
	baseName := path.Base(rel)

	dirRoot, err := ensureNoSymlinkRoot(stageRoot, parentRel)
	if err != nil {
		return 0, err
	}
	defer dirRoot.Close()

	mode := os.FileMode(0o644)
	if f.Executable {
		mode = 0o755
	}
	limit := int64(maxMemberExtractBytes)
	if f.Size > 0 {
		limit = f.Size
	}

	tmpName := ".tmp-" + randomHexSuffix()
	tmp, err := dirRoot.OpenFile(tmpName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, err
	}
	cleanup := func() {
		_ = tmp.Close()
		_ = dirRoot.Remove(tmpName)
	}

	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(src, limit+1))
	if err != nil {
		cleanup()
		return 0, err
	}
	if n > limit {
		cleanup()
		return 0, fmt.Errorf("%w: %q exceeded size limit %d bytes", errArchiveLimit, f.Path, limit)
	}
	if f.Size > 0 && n != f.Size {
		cleanup()
		return 0, fmt.Errorf("%w: %q size mismatch: expected %d, got %d", errArchiveLimit, f.Path, f.Size, n)
	}
	if err := tmp.Chmod(mode); err != nil {
		cleanup()
		return 0, err
	}
	if err := tmp.Close(); err != nil {
		_ = dirRoot.Remove(tmpName)
		return 0, err
	}
	got := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(got, f.SHA256) {
		_ = dirRoot.Remove(tmpName)
		return 0, fmt.Errorf("%q SHA-256 mismatch: expected %s, got %s", f.Path, f.SHA256, got)
	}
	if err := dirRoot.Rename(tmpName, baseName); err != nil {
		_ = dirRoot.Remove(tmpName)
		return 0, err
	}
	return n, nil
}

func verifyFileListInRoot(root *os.Root, files []nativedeps.File) error {
	pkg := nativedeps.Package{Component: "staged", Target: "extract", Files: files}
	return nativedeps.VerifyRootDirectory(pkg, root)
}

func removeStagedFilesInRoot(root *os.Root, files []nativedeps.File) {
	for _, f := range files {
		if rel, _, err := validateRelativeSubpath(filepath.ToSlash(f.Path)); err == nil {
			_ = root.Remove(rel)
		}
	}
}

var (
	swapDirsFn              = swapDirsAtomic
	renameWithinRootFn      = func(r *os.Root, oldname, newname string) error { return r.Rename(oldname, newname) }
	removeInRootFn          = func(r *os.Root, name string) error { return r.Remove(name) }
	removeAllInRootFn       = func(r *os.Root, name string) error { return r.RemoveAll(name) }
	evalSymlinksFn          = filepath.EvalSymlinks
	needsReadOnlyFileUnlock = runtime.GOOS == "windows"
	maxResolveSymlinkHops   = 40
)

// validateSingleEntryName ensures name is a literal single directory entry with
// no path separators or lexical shortcuts (rejecting "link/", "./foo", and
// "a/../victim" so *os.Root operations never resolve terminal slashes).
func validateSingleEntryName(name string) (string, error) {
	if strings.ContainsAny(name, "/\\") {
		return "", fmt.Errorf("invalid entry name %q", name)
	}
	clean, parts, err := validateRelativeSubpath(name)
	if err != nil || len(parts) != 1 || clean != name {
		return "", fmt.Errorf("invalid entry name %q", name)
	}
	return clean, nil
}

// chmodReadOnlyRegularFileInRoot restores 0o600 owner write permission on a
// read-only regular file inside root (invoked only when needsReadOnlyFileUnlock
// is true, i.e. Windows FILE_ATTRIBUTE_READONLY). On Windows, os.Root.Chmod
// opens the entry with O_FILE_FLAG_OPEN_REPARSE_POINT and never follows
// symlinks; paired with the preceding Lstat + isSameRegularFile verification,
// all mutations remain confined inside *os.Root under the single-writer
// component lock trust model. Clearing FILE_ATTRIBUTE_READONLY on user-created
// hardlinks inside a replaced install tree on legacy Windows volumes lacking
// FILE_DISPOSITION_IGNORE_READONLY_ATTRIBUTE is an explicitly excluded boundary
// (Scheme A).
func chmodReadOnlyRegularFileInRoot(root *os.Root, cleanName string, expectedFI os.FileInfo) error {
	if expectedFI.Mode().Perm()&0o200 != 0 {
		return nil
	}
	curFI, lerr := root.Lstat(cleanName)
	if errors.Is(lerr, os.ErrNotExist) {
		return nil
	}
	if lerr != nil {
		return lerr
	}
	if !isSameRegularFile(expectedFI, curFI) {
		return fmt.Errorf("file %q changed unexpectedly during chmod", cleanName)
	}
	if chmodErr := root.Chmod(cleanName, 0o600); chmodErr != nil && !errors.Is(chmodErr, os.ErrNotExist) {
		return chmodErr
	}
	return nil
}

// chmodOpenDirectory opens cleanName via parent.Open, confirms via f.Stat
// (fstat(fd), which does not require +x) and isSameDirectory that the fd still
// refers to expectedFI, and applies f.Chmod(0o700) (fchmod(fd), zero symlink
// traversal). Returns done=false when Open fails with os.ErrPermission (e.g. a
// 0o000 or 0o111 directory) so the caller can fall back to Lstat+Chmod.
func chmodOpenDirectory(parent *os.Root, cleanName string, expectedFI os.FileInfo) (bool, error) {
	f, err := parent.Open(cleanName)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return true, nil
		}
		if errors.Is(err, os.ErrPermission) {
			return false, nil
		}
		return true, err
	}
	defer f.Close()
	fstat, serr := f.Stat()
	if serr != nil {
		return true, serr
	}
	if !isSameDirectory(expectedFI, fstat) {
		return true, fmt.Errorf("directory %q changed unexpectedly during removal", cleanName)
	}
	return true, f.Chmod(0o700)
}

func chmodDirectoryForOpenInRoot(parent *os.Root, cleanName string, expectedFI os.FileInfo) error {
	if runtime.GOOS != "windows" {
		if done, err := chmodOpenDirectory(parent, cleanName, expectedFI); done {
			return err
		}
	}
	curFI, lerr := parent.Lstat(cleanName)
	if errors.Is(lerr, os.ErrNotExist) {
		return nil
	}
	if lerr != nil {
		return lerr
	}
	if !isSameDirectory(expectedFI, curFI) {
		return fmt.Errorf("directory %q changed unexpectedly during removal", cleanName)
	}
	if chmodErr := parent.Chmod(cleanName, 0o700); chmodErr != nil && !errors.Is(chmodErr, os.ErrNotExist) {
		return chmodErr
	}
	return nil
}

func reopenUnlockedSubdirInRoot(parent *os.Root, cleanName string, expectedFI os.FileInfo) (*os.Root, error) {
	if err := chmodDirectoryForOpenInRoot(parent, cleanName, expectedFI); err != nil {
		return nil, err
	}
	childRoot, err := parent.OpenRoot(cleanName)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	dotFI, serr := childRoot.Stat(".")
	if serr != nil {
		_ = childRoot.Close()
		return nil, serr
	}
	if !isSameDirectory(expectedFI, dotFI) {
		_ = childRoot.Close()
		return nil, fmt.Errorf("directory %q changed unexpectedly during removal", cleanName)
	}
	return childRoot, nil
}

// openWritableSubdirInRoot opens cleanName inside parent pinned to expectedFI
// and restores 0o700 owner permissions on the opened directory handle when
// needed. On Unix, directories lacking +x (such as 0o444 or 0o600) can be
// opened by OpenRoot (+r only) but fail Stat(".") with EACCES; they are
// unlocked via fd-pinned parent.Open + f.Stat + f.Chmod(0o700) first. Only
// when Open also fails with os.ErrPermission (e.g. 0o000/0o111) or on Windows
// does it fall back to Lstat + parent.Chmod inside *os.Root. All operations
// remain confined to *os.Root under the single-writer component lock model.
func openWritableSubdirInRoot(parent *os.Root, cleanName string, expectedFI os.FileInfo) (*os.Root, error) {
	if runtime.GOOS != "windows" && expectedFI.Mode().Perm()&0o100 == 0 {
		return reopenUnlockedSubdirInRoot(parent, cleanName, expectedFI)
	}
	childRoot, err := parent.OpenRoot(cleanName)
	if errors.Is(err, os.ErrPermission) {
		return reopenUnlockedSubdirInRoot(parent, cleanName, expectedFI)
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	dotFI, serr := childRoot.Stat(".")
	if errors.Is(serr, os.ErrPermission) {
		_ = childRoot.Close()
		return reopenUnlockedSubdirInRoot(parent, cleanName, expectedFI)
	}
	if serr != nil {
		_ = childRoot.Close()
		return nil, serr
	}
	if !isSameDirectory(expectedFI, dotFI) {
		_ = childRoot.Close()
		return nil, fmt.Errorf("directory %q changed unexpectedly during removal", cleanName)
	}
	if dotFI.Mode().Perm()&0o700 != 0o700 {
		chmodErr := childRoot.Chmod(".", 0o700)
		if errors.Is(chmodErr, os.ErrPermission) {
			_ = childRoot.Close()
			return reopenUnlockedSubdirInRoot(parent, cleanName, expectedFI)
		}
		if chmodErr != nil && !errors.Is(chmodErr, os.ErrNotExist) {
			_ = childRoot.Close()
			return nil, chmodErr
		}
	}
	return childRoot, nil
}

// removeAllWritableInRoot removes name inside parent without leaving the
// *os.Root sandbox. If the initial RemoveAll fails (e.g. read-only files on
// Windows or read-only directories on Unix), it recursively restores owner
// write permissions on non-symlink directories (0o700) and regular files
// (0o600) before retrying RemoveAll. Symbolic links are never followed or
// chmodded.
func removeAllWritableInRoot(parent *os.Root, name string) error {
	cleanName, err := validateSingleEntryName(name)
	if err != nil {
		return fmt.Errorf("invalid removal target %q", name)
	}
	err = removeAllInRootFn(parent, cleanName)
	if err == nil || errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if unlockErr := makeWritableInRoot(parent, cleanName); unlockErr != nil {
		return unlockErr
	}
	if retryErr := removeAllInRootFn(parent, cleanName); retryErr != nil && !errors.Is(retryErr, os.ErrNotExist) {
		return retryErr
	}
	return nil
}

func makeWritableInRoot(parent *os.Root, name string) error {
	cleanName, err := validateSingleEntryName(name)
	if err != nil {
		return err
	}
	fi, err := parent.Lstat(cleanName)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		// Never follow or chmod symlinks; leave symlink removal to parent.RemoveAll.
		return nil
	}
	if !fi.IsDir() {
		// POSIX unlinkat checks only parent directory +wx, never regular file mode
		// bits; skip file chmod on Unix so external hardlinks keep their mode. On
		// Windows (needsReadOnlyFileUnlock), clearing FILE_ATTRIBUTE_READONLY is
		// required on legacy volumes (hardlink read-only bit is excluded by Scheme A).
		if needsReadOnlyFileUnlock && fi.Mode().IsRegular() {
			return chmodReadOnlyRegularFileInRoot(parent, cleanName, fi)
		}
		return nil
	}
	childRoot, err := openWritableSubdirInRoot(parent, cleanName, fi)
	if err != nil || childRoot == nil {
		return err
	}
	defer childRoot.Close()
	dirF, err := childRoot.Open(".")
	if err != nil {
		return err
	}
	entries, readErr := dirF.ReadDir(-1)
	_ = dirF.Close()
	if readErr != nil {
		return readErr
	}
	for _, entry := range entries {
		if err := makeWritableInRoot(childRoot, entry.Name()); err != nil {
			return err
		}
	}
	return nil
}

func publishPackageAtomically(compRoot *os.Root, targetDirName string, stageRoot *os.Root, pkg nativedeps.Package) error {
	cleanTarget, err := validateSingleEntryName(targetDirName)
	if err != nil {
		return fmt.Errorf("invalid target component directory %q", targetDirName)
	}
	if existingFI, lerr := compRoot.Lstat(cleanTarget); lerr == nil {
		if existingFI.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing symlink target directory %q", cleanTarget)
		}
		if !existingFI.IsDir() {
			return fmt.Errorf("target path %q exists and is not a directory", cleanTarget)
		}
	} else if !errors.Is(lerr, os.ErrNotExist) {
		return lerr
	}

	// Stage the complete new package on the destination filesystem before swapping.
	stagingName := ".staging-" + cleanTarget + "-" + randomHexSuffix()
	if err := compRoot.Mkdir(stagingName, 0o755); err != nil {
		return err
	}
	keepStaging := false
	defer func() {
		if !keepStaging {
			_ = removeAllWritableInRoot(compRoot, stagingName)
		}
	}()

	targetStageRoot, err := compRoot.OpenRoot(stagingName)
	if err != nil {
		return err
	}
	for _, f := range pkg.Files {
		mode := os.FileMode(0o644)
		if f.Executable {
			mode = 0o755
		}
		if err := copyFileBetweenRoots(stageRoot, targetStageRoot, f, mode); err != nil {
			_ = targetStageRoot.Close()
			return err
		}
	}
	if err := nativedeps.VerifyRootDirectory(pkg, targetStageRoot); err != nil {
		_ = targetStageRoot.Close()
		return fmt.Errorf("destination staging verification failed: %w", err)
	}
	if err := targetStageRoot.Close(); err != nil {
		return err
	}

	// Atomically promote stagingName into cleanTarget with zero empty-window
	// downtime via RENAME_SWAP / RENAME_EXCHANGE where supported, falling back
	// to verified backup-and-rollback promotion on platforms/FS without exchange.
	_, lerr := compRoot.Lstat(cleanTarget)
	if errors.Is(lerr, os.ErrNotExist) {
		if err := renameWithinRootFn(compRoot, stagingName, cleanTarget); err != nil {
			return err
		}
		keepStaging = true
		return nil
	}
	if lerr != nil {
		return lerr
	}

	swapped, swapErr := swapDirsFn(compRoot, stagingName, cleanTarget)
	if swapErr == nil && swapped {
		// stagingName now holds the replaced directory; remove it explicitly.
		keepStaging = true
		return removeAllWritableInRoot(compRoot, stagingName)
	}
	if !errors.Is(swapErr, errAtomicSwapUnsupported) {
		return fmt.Errorf("atomic directory exchange %q: %w", cleanTarget, swapErr)
	}

	// Two-step fallback under the component lock for Windows / non-exchange FS:
	// if aborted between rename steps, recoverInterruptedPackageBackup restores the unique backup.
	backupName := ".backup-" + cleanTarget + "-" + randomHexSuffix()
	if err := renameWithinRootFn(compRoot, cleanTarget, backupName); err != nil {
		return fmt.Errorf("cannot safely replace %q (existing directory preserved): %w", cleanTarget, err)
	}
	if err := renameWithinRootFn(compRoot, stagingName, cleanTarget); err != nil {
		if rbErr := renameWithinRootFn(compRoot, backupName, cleanTarget); rbErr != nil {
			return fmt.Errorf("promote %q failed (%w); rollback of %q also failed (%w)", cleanTarget, err, backupName, rbErr)
		}
		return fmt.Errorf("promote %q failed (existing directory restored): %w", cleanTarget, err)
	}
	keepStaging = true
	if rmErr := removeAllWritableInRoot(compRoot, backupName); rmErr != nil {
		return fmt.Errorf("cleanup backup %q after publish: %w", backupName, rmErr)
	}
	return nil
}

func (c *managerConfig) recoverInterruptedPackageBackup(wsRoot *os.Root, installSubdir string, pkg nativedeps.Package) error {
	compRoot, found, err := openExistingNoSymlinkSubdir(wsRoot, path.Dir(installSubdir))
	if err != nil || !found {
		return err
	}
	defer compRoot.Close()
	targetSeg := path.Base(installSubdir)
	if _, lerr := compRoot.Lstat(targetSeg); !errors.Is(lerr, os.ErrNotExist) {
		return lerr
	}
	dirF, err := compRoot.Open(".")
	if err != nil {
		return err
	}
	entries, err := dirF.ReadDir(-1)
	_ = dirF.Close()
	if err != nil {
		return err
	}
	var backup string
	prefix := ".backup-" + targetSeg + "-"
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), prefix) && e.Type()&os.ModeSymlink == 0 && e.IsDir() {
			if backup != "" {
				return nil // multiple backups: leave ambiguous state untouched
			}
			backup = e.Name()
		}
	}
	if backup == "" {
		return nil
	}
	if err := c.checkBackupFromOverlap(compRoot, installSubdir, backup, pkg); err != nil {
		return err
	}
	if err := renameWithinRootFn(compRoot, backup, targetSeg); err != nil {
		return err
	}
	c.logf("ambi-dependencies: recovered interrupted %s (%s) from %s", pkg.Component, pkg.Target, backup)
	return nil
}

func copyFileBetweenRoots(srcRoot, dstRoot *os.Root, f nativedeps.File, mode os.FileMode) error {
	rel, _, err := validateRelativeSubpath(filepath.ToSlash(f.Path))
	if err != nil {
		return err
	}
	in, err := srcRoot.Open(rel)
	if err != nil {
		return err
	}
	defer in.Close()

	dstParentRel := path.Dir(rel)
	dstBaseName := path.Base(rel)
	dstDirRoot, err := ensureNoSymlinkRoot(dstRoot, dstParentRel)
	if err != nil {
		return err
	}
	defer dstDirRoot.Close()

	return writeReaderToRootVerified(dstDirRoot, dstBaseName, in, f.SHA256, f.Size, mode)
}

func writeReaderToRootVerified(dirRoot *os.Root, fileName string, src io.Reader, wantSHA256 string, wantSize int64, mode os.FileMode) error {
	cleanName, err := validateSingleEntryName(fileName)
	if err != nil {
		return err
	}
	if wantSize > maxArchiveDownloadBytes {
		return fmt.Errorf("%w: file %q size %d exceeds limit %d", errArchiveLimit, cleanName, wantSize, maxArchiveDownloadBytes)
	}
	tmpName := ".tmp-install-" + randomHexSuffix()
	tmp, err := dirRoot.OpenFile(tmpName, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	cleanup := func() {
		_ = tmp.Close()
		_ = dirRoot.Remove(tmpName)
	}

	limit := int64(maxArchiveDownloadBytes)
	if wantSize > 0 {
		limit = wantSize
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(src, limit+1))
	if err != nil {
		cleanup()
		return err
	}
	if n > limit {
		cleanup()
		return fmt.Errorf("%w: %q exceeded size limit %d", errArchiveLimit, cleanName, limit)
	}
	if wantSize > 0 && n != wantSize {
		cleanup()
		return fmt.Errorf("%q size mismatch: expected %d, got %d", cleanName, wantSize, n)
	}
	if wantSHA256 != "" {
		got := hex.EncodeToString(h.Sum(nil))
		if !strings.EqualFold(got, wantSHA256) {
			cleanup()
			return fmt.Errorf("%q SHA-256 mismatch: expected %s, got %s", cleanName, wantSHA256, got)
		}
	}
	if err := tmp.Chmod(mode); err != nil {
		cleanup()
		return err
	}
	// Re-verify the written bytes in the destination file before atomic rename.
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		cleanup()
		return err
	}
	if wantSHA256 != "" {
		if _, err := nativedeps.VerifyReader(tmp, wantSHA256, wantSize); err != nil {
			cleanup()
			return fmt.Errorf("destination verify %q: %w", cleanName, err)
		}
	}
	if err := tmp.Close(); err != nil {
		_ = dirRoot.Remove(tmpName)
		return err
	}
	if err := replaceRegularFileInRoot(dirRoot, tmpName, cleanName); err != nil {
		_ = dirRoot.Remove(tmpName)
		return err
	}
	return nil
}

// replaceRegularFileInRoot atomically renames tmpName onto fileName inside
// dirRoot while refusing to overwrite symbolic links or non-regular files (such
// as directories or FIFOs). On platforms where read-only regular files block
// atomic replacement (needsReadOnlyFileUnlock, i.e. Windows
// FILE_ATTRIBUTE_READONLY), if Rename fails with os.ErrPermission it
// re-verifies that fileName is still a read-only non-symlink regular file,
// clears the read-only attribute inside *os.Root (without following symlinks),
// and retries the rename once. On Unix POSIX renameat checks only directory
// permissions, so existing regular file mode bits are never mutated.
func replaceRegularFileInRoot(dirRoot *os.Root, tmpName, fileName string) error {
	cleanName, err := validateSingleEntryName(fileName)
	if err != nil {
		return err
	}
	existingFI, lerr := dirRoot.Lstat(cleanName)
	if lerr != nil && !errors.Is(lerr, os.ErrNotExist) {
		return lerr
	}
	if lerr == nil {
		if existingFI.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing to overwrite symlink %q", cleanName)
		}
		if !existingFI.Mode().IsRegular() {
			return fmt.Errorf("refusing to overwrite non-regular file %q", cleanName)
		}
	}
	renameErr := renameWithinRootFn(dirRoot, tmpName, cleanName)
	if renameErr == nil {
		return nil
	}
	fi, lerr := dirRoot.Lstat(cleanName)
	if lerr != nil {
		return renameErr
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing to overwrite symlink %q", cleanName)
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("refusing to overwrite non-regular file %q", cleanName)
	}
	if !needsReadOnlyFileUnlock || !errors.Is(renameErr, os.ErrPermission) || fi.Mode().Perm()&0o200 != 0 {
		return renameErr
	}
	if chmodErr := chmodReadOnlyRegularFileInRoot(dirRoot, cleanName, fi); chmodErr != nil {
		return errors.Join(renameErr, chmodErr)
	}
	return renameWithinRootFn(dirRoot, tmpName, cleanName)
}

const componentLockPollInterval = 15 * time.Millisecond

var (
	componentLockMapMu sync.Mutex
	componentLockChans = make(map[string]chan struct{})
)

func acquireInProcessLock(ctx context.Context, key string) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	componentLockMapMu.Lock()
	ch, ok := componentLockChans[key]
	if !ok {
		ch = make(chan struct{}, 1)
		componentLockChans[key] = ch
	}
	componentLockMapMu.Unlock()

	select {
	case ch <- struct{}{}:
		return func() { <-ch }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// acquireComponentLock serializes component installations both in-process and
// across concurrent processes using a kernel file lock (Unix flock / Windows
// LockFileEx) on a stable, non-unlinked lock file inside locksRoot.
func acquireComponentLock(ctx context.Context, locksRoot *os.Root, key, lockFileName string) (func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}
	releaseInProc, err := acquireInProcessLock(ctx, key)
	if err != nil {
		return nil, fmt.Errorf("wait component lock %q: %w", lockFileName, err)
	}

	if fi, lerr := locksRoot.Lstat(lockFileName); lerr == nil && fi.Mode()&os.ModeSymlink != 0 {
		releaseInProc()
		return nil, fmt.Errorf("refusing symlink lock file %q", lockFileName)
	}
	f, err := locksRoot.OpenFile(lockFileName, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		releaseInProc()
		return nil, fmt.Errorf("acquire component lock %q: %w", lockFileName, err)
	}
	lfi, lerr := locksRoot.Lstat(lockFileName)
	sfi, serr := f.Stat()
	if lerr != nil || serr != nil || lfi.Mode()&os.ModeSymlink != 0 || !lfi.Mode().IsRegular() || !os.SameFile(lfi, sfi) {
		_ = f.Close()
		releaseInProc()
		return nil, fmt.Errorf("refusing unsafe lock file %q", lockFileName)
	}

	for {
		locked, lockErr := tryLockFileOS(f)
		if lockErr != nil {
			_ = f.Close()
			releaseInProc()
			return nil, fmt.Errorf("lock component %q: %w", lockFileName, lockErr)
		}
		if locked {
			if err := ctx.Err(); err != nil {
				_ = unlockFileOS(f)
				_ = f.Close()
				releaseInProc()
				return nil, fmt.Errorf("wait component lock %q: %w", lockFileName, err)
			}
			var once sync.Once
			return func() {
				once.Do(func() {
					// Keep the stable lock file in place so waiting processes never
					// suffer flock/LockFileEx inode-unlink races; closing releases cleanly.
					_ = unlockFileOS(f)
					_ = f.Close()
					releaseInProc()
				})
			}, nil
		}
		if err := ctx.Err(); err != nil {
			_ = f.Close()
			releaseInProc()
			return nil, fmt.Errorf("wait component lock %q: %w", lockFileName, err)
		}

		timer := time.NewTimer(componentLockPollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			_ = f.Close()
			releaseInProc()
			return nil, fmt.Errorf("wait component lock %q: %w", lockFileName, ctx.Err())
		case <-timer.C:
		}
	}
}
