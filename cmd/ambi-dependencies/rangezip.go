package main

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/linuxsong/ambi/internal/nativedeps"
)

const (
	// rangeChunkSize balances round-trip count against bytes transferred for
	// ZIP central directory scans and compressed member streaming.
	rangeChunkSize = 64 * 1024
	// maxRangeChunks caps the in-memory chunk cache (~1 MiB) before FIFO eviction.
	maxRangeChunks = 16
	// maxDirectRangeRead bounds single uncached slow-path range reads to 4 MiB.
	maxDirectRangeRead = 4 * 1024 * 1024

	// Resource bounds enforced before full-archive digest verification completes.
	maxArchiveDownloadBytes = 256 * 1024 * 1024
	maxMemberExtractBytes   = 64 * 1024 * 1024
	maxTotalExtractBytes    = 128 * 1024 * 1024
	maxTarGzStreamBytes     = 512 * 1024 * 1024
	maxArchiveEntries       = 10000
	maxZipDirectoryBytes    = 4 * 1024 * 1024
	maxZipDirectoryRequests = 64
	maxRangeTotalRequests   = 1024
	maxErrorBodyDrainBytes  = 64 * 1024
)

var (
	errRangeFallback       = errors.New("http range unsupported or inconsistent")
	errRangeProtocol       = errors.New("invalid HTTP 206 range response")
	errRangeBudgetExceeded = errors.New("HTTP range resource limit exceeded")
)

type rangeStats struct {
	Requests       int
	BytesFetched   int64
	CacheHits      int
	CacheEvictions int
	SlowPathReads  int
}

// httpRangeReaderAt implements io.ReaderAt over HTTPS using closed byte ranges
// ("bytes=start-end"). Suffix ranges ("bytes=-N") are intentionally avoided
// because CDNs such as release-assets.githubusercontent.com reject them with 501.
type httpRangeReaderAt struct {
	ctx         context.Context
	client      *http.Client
	url         string
	redactedURL string
	size        int64
	etag        string
	chunkSize   int64
	maxChunks   int

	mu          sync.Mutex
	maxRequests int
	maxBytes    int64
	chunks      map[int64][]byte
	order       []int64
	stats       rangeStats
	fatalErr    error
}

func newHTTPRangeReaderAt(ctx context.Context, client *http.Client, targetURL string) (*httpRangeReaderAt, error) {
	return newHTTPRangeReaderAtWithExpectedSize(ctx, client, targetURL, 0)
}

func newHTTPRangeReaderAtWithExpectedSize(ctx context.Context, client *http.Client, targetURL string, expectedSize int64) (*httpRangeReaderAt, error) {
	if expectedSize > maxArchiveDownloadBytes {
		return nil, fmt.Errorf("%w: pinned archive size %d exceeds limit %d", errRangeBudgetExceeded, expectedSize, maxArchiveDownloadBytes)
	}
	redacted := nativedeps.RedactURL(targetURL)
	size, etag, err := probeRemoteLength(ctx, client, targetURL, redacted, expectedSize)
	if err != nil {
		return nil, err
	}
	maxBytes := min(max(size*2+rangeChunkSize, 4*rangeChunkSize), int64(maxArchiveDownloadBytes))
	return &httpRangeReaderAt{
		ctx:         ctx,
		client:      client,
		url:         targetURL,
		redactedURL: redacted,
		size:        size,
		etag:        etag,
		chunkSize:   rangeChunkSize,
		maxChunks:   maxRangeChunks,
		maxRequests: maxRangeTotalRequests,
		maxBytes:    maxBytes,
		chunks:      make(map[int64][]byte, maxRangeChunks),
	}, nil
}

func (r *httpRangeReaderAt) setLimits(maxRequests int, maxBytes int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.maxRequests = maxRequests
	r.maxBytes = maxBytes
}

func (r *httpRangeReaderAt) snapshotStats() rangeStats {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stats
}

func (r *httpRangeReaderAt) fatalError() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.fatalErr
}

func drainBounded(body io.Reader, limit int64) int64 {
	n, _ := io.Copy(io.Discard, io.LimitReader(body, limit))
	return n
}

func (r *httpRangeReaderAt) checkNextAttemptBudget(expectedLen int64) error {
	if r.maxRequests > 0 && r.stats.Requests >= r.maxRequests {
		err := fmt.Errorf("%w: exceeded max range requests (%d) for %s", errRangeBudgetExceeded, r.maxRequests, r.redactedURL)
		r.fatalErr = err
		return err
	}
	if r.maxBytes > 0 && r.stats.BytesFetched+expectedLen > r.maxBytes {
		err := fmt.Errorf("%w: range transfer (%d + %d bytes) exceeds budget (%d bytes) for %s",
			errRangeBudgetExceeded, r.stats.BytesFetched, expectedLen, r.maxBytes, r.redactedURL)
		r.fatalErr = err
		return err
	}
	return nil
}

func probeRemoteLength(ctx context.Context, client *http.Client, targetURL, redactedURL string, expectedSize int64) (int64, string, error) {
	if err := ctx.Err(); err != nil {
		return 0, "", err
	}
	headReq, err := http.NewRequestWithContext(ctx, http.MethodHead, targetURL, nil)
	if err != nil {
		return 0, "", nativedeps.SanitizeError(err, targetURL)
	}
	resp, doErr := doHTTPWithRetry(ctx, client, headReq, retryHooks{})
	if doErr == nil {
		drainBounded(resp.Body, maxErrorBodyDrainBytes)
		resp.Body.Close()
		if resp.StatusCode >= 200 && resp.StatusCode < 300 && resp.ContentLength > 0 {
			if resp.ContentLength > maxArchiveDownloadBytes {
				return 0, "", fmt.Errorf("%w: remote content length %d exceeds limit %d for %s",
					errRangeBudgetExceeded, resp.ContentLength, maxArchiveDownloadBytes, redactedURL)
			}
			if expectedSize > 0 && resp.ContentLength != expectedSize {
				return 0, "", fmt.Errorf("%w: HEAD content length %d != pinned size %d for %s",
					errRangeFallback, resp.ContentLength, expectedSize, redactedURL)
			}
			return resp.ContentLength, resp.Header.Get("ETag"), nil
		}
	} else if isFatalFetchError(ctx, doErr) {
		return 0, "", nativedeps.SanitizeError(doErr, targetURL)
	}

	// Fallback to a 1-byte closed range GET for servers/presigned URLs that reject HEAD.
	getReq, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return 0, "", nativedeps.SanitizeError(err, targetURL)
	}
	getReq.Header.Set("Range", "bytes=0-0")
	resp, err = doHTTPWithRetry(ctx, client, getReq, retryHooks{})
	if err != nil {
		sanitized := nativedeps.SanitizeError(err, targetURL)
		if isFatalFetchError(ctx, err) {
			return 0, "", sanitized
		}
		return 0, "", fmt.Errorf("%w: %v", errRangeFallback, sanitized)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusPartialContent {
		drainBounded(resp.Body, maxErrorBodyDrainBytes)
		return 0, "", fmt.Errorf("%w: status %d for %s", errRangeFallback, resp.StatusCode, redactedURL)
	}
	crValues := resp.Header.Values("Content-Range")
	start, end, total, crErr := parseSingleContentRangeHeader(crValues)
	if crErr != nil || start != 0 || end != 0 || total <= 0 {
		drainBounded(resp.Body, maxErrorBodyDrainBytes)
		return 0, "", fmt.Errorf("%w: invalid Content-Range %q for probe bytes=0-0 (%s)", errRangeProtocol, strings.Join(crValues, ", "), redactedURL)
	}
	if total > maxArchiveDownloadBytes {
		drainBounded(resp.Body, maxErrorBodyDrainBytes)
		return 0, "", fmt.Errorf("%w: remote total length %d exceeds limit %d for %s",
			errRangeBudgetExceeded, total, maxArchiveDownloadBytes, redactedURL)
	}
	if expectedSize > 0 && total != expectedSize {
		drainBounded(resp.Body, maxErrorBodyDrainBytes)
		return 0, "", fmt.Errorf("%w: Content-Range total %d != pinned size %d for %s",
			errRangeFallback, total, expectedSize, redactedURL)
	}
	if resp.ContentLength >= 0 && resp.ContentLength != 1 {
		drainBounded(resp.Body, maxErrorBodyDrainBytes)
		return 0, "", fmt.Errorf("%w: probe Content-Length %d != 1 for %s", errRangeProtocol, resp.ContentLength, redactedURL)
	}
	probeBuf, readErr := io.ReadAll(io.LimitReader(resp.Body, 2))
	if readErr != nil {
		return 0, "", nativedeps.SanitizeError(readErr, targetURL)
	}
	if len(probeBuf) != 1 {
		return 0, "", fmt.Errorf("%w: probe body length %d != 1 for %s", errRangeProtocol, len(probeBuf), redactedURL)
	}
	return total, resp.Header.Get("ETag"), nil
}

func parseStrictNonNegInt(s string) (int64, error) {
	if s == "" {
		return 0, errors.New("empty integer")
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, fmt.Errorf("non-digit character in %q", s)
		}
	}
	return strconv.ParseInt(s, 10, 64)
}

func parseSingleContentRangeHeader(values []string) (start, end, total int64, err error) {
	if len(values) != 1 {
		return 0, 0, 0, fmt.Errorf("expected single Content-Range header, got %d", len(values))
	}
	return parseContentRangeStrict(values[0])
}

func parseContentRangeStrict(header string) (start, end, total int64, err error) {
	trimmed := strings.TrimSpace(header)
	if len(trimmed) < 6 || !strings.EqualFold(trimmed[:5], "bytes") || trimmed[5] != ' ' {
		return 0, 0, 0, fmt.Errorf("missing bytes prefix in %q", header)
	}
	spec := trimmed[6:]
	rangePart, totalStr, ok := strings.Cut(spec, "/")
	if !ok || totalStr == "*" {
		return 0, 0, 0, fmt.Errorf("invalid or unknown total in %q", header)
	}
	startStr, endStr, ok := strings.Cut(rangePart, "-")
	if !ok {
		return 0, 0, 0, fmt.Errorf("missing range separator in %q", header)
	}
	start, err = parseStrictNonNegInt(startStr)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("invalid range start in %q: %w", header, err)
	}
	end, err = parseStrictNonNegInt(endStr)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("invalid range end in %q: %w", header, err)
	}
	total, err = parseStrictNonNegInt(totalStr)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("invalid range total in %q: %w", header, err)
	}
	if start < 0 || end < start || total <= end {
		return 0, 0, 0, fmt.Errorf("inconsistent range bounds in %q", header)
	}
	return start, end, total, nil
}

func (r *httpRangeReaderAt) Size() int64 {
	return r.size
}

func (r *httpRangeReaderAt) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("negative offset")
	}
	if len(p) == 0 {
		return 0, nil
	}
	if off >= r.size {
		return 0, io.EOF
	}
	want := len(p)
	var eof bool
	if avail := r.size - off; int64(want) > avail {
		want = int(avail)
		eof = true
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	// Slow path for reads larger than one chunk: issue bounded direct range reads
	// instead of churning the small-read chunk cache.
	if int64(want) > r.chunkSize {
		r.stats.SlowPathReads++
		read := 0
		for read < want {
			step := want - read
			if step > maxDirectRangeRead {
				step = maxDirectRangeRead
			}
			chunk, err := r.fetchRange(off+int64(read), off+int64(read)+int64(step)-1)
			if err != nil {
				return read, err
			}
			if len(chunk) != step {
				err = fmt.Errorf("%w: expected %d bytes, got %d", errRangeProtocol, step, len(chunk))
				r.fatalErr = err
				return read, err
			}
			copy(p[read:read+step], chunk)
			read += step
		}
		if eof {
			return read, io.EOF
		}
		return read, nil
	}

	copied := 0
	for copied < want {
		curOff := off + int64(copied)
		chunkIdx := curOff / r.chunkSize
		data, err := r.getChunk(chunkIdx)
		if err != nil {
			return copied, err
		}
		inChunk := int(curOff % r.chunkSize)
		if inChunk >= len(data) {
			return copied, io.ErrUnexpectedEOF
		}
		n := copy(p[copied:want], data[inChunk:])
		copied += n
	}
	if eof {
		return copied, io.EOF
	}
	return copied, nil
}

func (r *httpRangeReaderAt) getChunk(chunkIdx int64) ([]byte, error) {
	if data, ok := r.chunks[chunkIdx]; ok {
		r.stats.CacheHits++
		return data, nil
	}
	start := chunkIdx * r.chunkSize
	end := min(start+r.chunkSize-1, r.size-1)
	data, err := r.fetchRange(start, end)
	if err != nil {
		return nil, err
	}
	if len(r.order) >= r.maxChunks {
		evict := r.order[0]
		r.order = r.order[1:]
		delete(r.chunks, evict)
		r.stats.CacheEvictions++
	}
	r.chunks[chunkIdx] = data
	r.order = append(r.order, chunkIdx)
	return data, nil
}

func (r *httpRangeReaderAt) fetchRange(start, end int64) ([]byte, error) {
	if r.fatalErr != nil {
		return nil, r.fatalErr
	}
	if err := r.ctx.Err(); err != nil {
		r.fatalErr = err
		return nil, err
	}
	if start < 0 || end < start || end >= r.size {
		return nil, fmt.Errorf("invalid range %d-%d for size %d", start, end, r.size)
	}
	expectedLen := end - start + 1
	req, err := http.NewRequestWithContext(r.ctx, http.MethodGet, r.url, nil)
	if err != nil {
		return nil, nativedeps.SanitizeError(err, r.url)
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
	resp, err := doHTTPWithRetry(r.ctx, r.client, req, retryHooks{
		beforeAttempt: func() error {
			if err := r.checkNextAttemptBudget(expectedLen); err != nil {
				return err
			}
			r.stats.Requests++
			return nil
		},
		onRetry: func(drained int64) error {
			r.stats.BytesFetched += drained
			return r.checkNextAttemptBudget(expectedLen)
		},
	})
	if err != nil {
		if errors.Is(err, errRangeBudgetExceeded) {
			return nil, err
		}
		sanitized := nativedeps.SanitizeError(err, r.url)
		if isFatalFetchError(r.ctx, err) {
			r.fatalErr = sanitized
			return nil, sanitized
		}
		return nil, fmt.Errorf("%w: %v", errRangeFallback, sanitized)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusPartialContent {
		r.stats.BytesFetched += drainBounded(resp.Body, maxErrorBodyDrainBytes)
		return nil, fmt.Errorf("%w: status %d for bytes=%d-%d (%s)", errRangeFallback, resp.StatusCode, start, end, r.redactedURL)
	}
	if r.etag != "" {
		if gotETag := resp.Header.Get("ETag"); gotETag != "" && gotETag != r.etag {
			r.stats.BytesFetched += drainBounded(resp.Body, maxErrorBodyDrainBytes)
			return nil, fmt.Errorf("%w: remote ETag changed (%q -> %q)", errRangeFallback, r.etag, gotETag)
		}
	}

	crValues := resp.Header.Values("Content-Range")
	gotStart, gotEnd, gotTotal, crErr := parseSingleContentRangeHeader(crValues)
	if crErr != nil || gotStart != start || gotEnd != end || gotTotal != r.size {
		r.stats.BytesFetched += drainBounded(resp.Body, maxErrorBodyDrainBytes)
		err := fmt.Errorf("%w: Content-Range %q != expected bytes %d-%d/%d for %s",
			errRangeProtocol, strings.Join(crValues, ", "), start, end, r.size, r.redactedURL)
		r.fatalErr = err
		return nil, err
	}
	if resp.ContentLength >= 0 && resp.ContentLength != expectedLen {
		r.stats.BytesFetched += drainBounded(resp.Body, maxErrorBodyDrainBytes)
		err := fmt.Errorf("%w: Content-Length %d != expected %d for bytes=%d-%d (%s)",
			errRangeProtocol, resp.ContentLength, expectedLen, start, end, r.redactedURL)
		r.fatalErr = err
		return nil, err
	}

	var buf bytes.Buffer
	buf.Grow(int(expectedLen))
	n, err := io.Copy(&buf, io.LimitReader(resp.Body, expectedLen+1))
	r.stats.BytesFetched += n
	if err != nil {
		sanitized := nativedeps.SanitizeError(err, r.url)
		if isFatalFetchError(r.ctx, err) {
			r.fatalErr = sanitized
		}
		return nil, sanitized
	}
	if n != expectedLen {
		err := fmt.Errorf("%w: range body length %d != expected %d for bytes=%d-%d (%s)",
			errRangeProtocol, n, expectedLen, start, end, r.redactedURL)
		r.fatalErr = err
		return nil, err
	}
	return buf.Bytes(), nil
}

func openRemoteZip(ctx context.Context, client *http.Client, targetURL string, expectedSize int64) (*zip.Reader, *httpRangeReaderAt, error) {
	ra, err := newHTTPRangeReaderAtWithExpectedSize(ctx, client, targetURL, expectedSize)
	if err != nil {
		return nil, nil, err
	}
	// Bound central directory scanning strictly before opening members.
	ra.setLimits(maxZipDirectoryRequests, maxZipDirectoryBytes)
	zr, err := zip.NewReader(ra, ra.Size())
	if ferr := ra.fatalError(); ferr != nil {
		return nil, nil, ferr
	}
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %v", errRangeFallback, nativedeps.SanitizeError(err, targetURL))
	}
	if len(zr.File) > maxArchiveEntries {
		return nil, nil, fmt.Errorf("%w: ZIP entry count %d exceeds limit %d", errRangeBudgetExceeded, len(zr.File), maxArchiveEntries)
	}
	extractMaxBytes := min(max(ra.Size()+2*rangeChunkSize, 4*rangeChunkSize), int64(maxArchiveDownloadBytes))
	ra.setLimits(maxRangeTotalRequests, extractMaxBytes)
	return zr, ra, nil
}
