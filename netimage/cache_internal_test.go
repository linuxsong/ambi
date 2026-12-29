package netimage

import (
	"image"
	"math"
	"net/http"
	"testing"
	"time"

	"github.com/linuxsong/ambi/core"
)

func TestParseCachePolicyRFC9111(t *testing.T) {
	reqTime := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	respTime := reqTime.Add(2 * time.Second)

	// 1. parseDeltaSeconds exact boundary and nanosecond saturation alignment.
	if d, ok := parseDeltaSeconds("0"); !ok || d != 0 {
		t.Fatalf("parseDeltaSeconds(0) = (%v, %v)", d, ok)
	}
	if d, ok := parseDeltaSeconds("9223372036"); !ok || d != 9223372036*time.Second {
		t.Fatalf("parseDeltaSeconds(maxDurationSecs) = (%v, %v)", d, ok)
	}
	if d, ok := parseDeltaSeconds("9223372037"); !ok || d != time.Duration(math.MaxInt64) {
		t.Fatalf("parseDeltaSeconds(maxDurationSecs+1) = (%v, %v), want MaxInt64", d, ok)
	}
	if _, ok := parseDeltaSeconds("99999999999999999999x"); ok {
		t.Fatal("overflowed delta-seconds with trailing non-digit must fail")
	}
	if _, ok := parseDeltaSeconds(""); ok {
		t.Fatal("empty delta-seconds must fail")
	}

	// 2. Nanosecond alignment: Date=2026-12-28, Expires=2319-04-08 (>292.47y -> Sub saturates MaxInt64),
	// Age=9223372037 (saturates MaxInt64) => correctedInitialAge >= freshnessLifetime => stale immediately.
	hAlign := http.Header{}
	hAlign.Set("Date", "Mon, 28 Dec 2026 00:00:00 GMT")
	hAlign.Set("Expires", "Wed, 08 Apr 2319 00:00:00 GMT")
	hAlign.Set("Age", "9223372037")
	if p := parseCachePolicy(hAlign, reqTime, respTime); p.admission != cacheAdmitStaleImmediately {
		t.Fatalf("2026-12-28/2319-04-08/Age=9223372037 admission = %v, want cacheAdmitStaleImmediately", p.admission)
	}

	// 3. Age header strict RFC 9110 OWS trimming: reject Unicode NBSP, empty, multi-value, mixed.
	badAges := [][]string{
		{"\xc2\xa010"},
		{"10\xc2\xa0"},
		{""},
		{"   "},
		{"10", "20"},
		{"10, 20"},
		{"-5"},
	}
	for _, vals := range badAges {
		if _, ok := parseAgeHeader(vals); ok {
			t.Errorf("parseAgeHeader(%q) unexpectedly succeeded", vals)
		}
		h := http.Header{}
		h.Set("Cache-Control", "max-age=600")
		for _, v := range vals {
			h.Add("Age", v)
		}
		if p := parseCachePolicy(h, reqTime, respTime); p.admission != cacheAdmitStaleImmediately {
			t.Errorf("bad Age %q admission = %v, want cacheAdmitStaleImmediately", vals, p.admission)
		}
	}
	if d, ok := parseAgeHeader([]string{" \t 42 \t "}); !ok || d != 42*time.Second {
		t.Fatalf("valid OWS Age = (%v, %v), want (42s, true)", d, ok)
	}

	// 4. Priority rules: no-store > no-cache/Vary:*/duplicate max-age/invalid Date > max-age > Pragma > Expires > none.
	hNoStore := http.Header{}
	hNoStore.Add("Cache-Control", "max-age=3600")
	hNoStore.Add("Cache-Control", "no-store")
	if p := parseCachePolicy(hNoStore, reqTime, respTime); p.admission != cacheAdmitNoStore {
		t.Fatalf("no-store admission = %v, want cacheAdmitNoStore", p.admission)
	}

	// Quoted extension containing ", no-store" must NOT trigger no-store, and
	// valid quoted max-age with leading/trailing OWS + escaped quotes succeeds.
	hQuoted := http.Header{}
	hQuoted.Set("Cache-Control", `ext="a, \"no-store\"", max-age= "120" 	 , public`)
	if p := parseCachePolicy(hQuoted, reqTime, respTime); p.admission != cacheAdmitFresh {
		t.Fatalf("quoted ext + quoted max-age admission = %v, want cacheAdmitFresh", p.admission)
	}

	// Malformed quoted max-age values must reject caching; subsequent directives like no-store still parse.
	hJunkNoStore := http.Header{"Cache-Control": {`max-age="60"junk, no-store`}}
	if p := parseCachePolicy(hJunkNoStore, reqTime, respTime); p.admission != cacheAdmitNoStore {
		t.Fatalf("malformed quoted max-age + no-store admission = %v, want cacheAdmitNoStore", p.admission)
	}

	staleHeaders := []struct {
		name string
		h    http.Header
	}{
		{"no_cache", http.Header{"Cache-Control": {"max-age=3600, no-cache"}}},
		{"max_age_zero", http.Header{"Cache-Control": {"max-age=0"}}},
		{"duplicate_max_age", http.Header{"Cache-Control": {"max-age=60", "max-age=120"}}},
		{"bad_max_age", http.Header{"Cache-Control": {"max-age=abc"}}},
		{"unclosed_quoted_max_age", http.Header{"Cache-Control": {`max-age="60`}}},
		{"dangling_escape_quoted_max_age", http.Header{"Cache-Control": {`max-age="60\`}}},
		{"trailing_junk_quoted_max_age", http.Header{"Cache-Control": {`max-age="60"junk`}}},
		{"vary_star", http.Header{"Cache-Control": {"max-age=3600"}, "Vary": {"Accept-Encoding, *"}}},
		{"invalid_date", http.Header{"Cache-Control": {"max-age=3600"}, "Date": {"not-a-date"}}},
		{"duplicate_date", http.Header{"Cache-Control": {"max-age=3600"}, "Date": {reqTime.Format(http.TimeFormat), respTime.Format(http.TimeFormat)}}},
		{"pragma_no_cache", http.Header{"Pragma": {"no-cache"}, "Expires": {respTime.Add(time.Hour).Format(http.TimeFormat)}}},
		{"invalid_expires", http.Header{"Expires": {"0"}}},
		{"expired_expires", http.Header{"Date": {reqTime.Format(http.TimeFormat)}, "Expires": {reqTime.Add(-time.Second).Format(http.TimeFormat)}}},
		{"no_freshness_headers", http.Header{}},
	}
	for _, tc := range staleHeaders {
		if p := parseCachePolicy(tc.h, reqTime, respTime); p.admission != cacheAdmitStaleImmediately {
			t.Errorf("%s admission = %v, want cacheAdmitStaleImmediately", tc.name, p.admission)
		}
	}

	// 5. Valid max-age caps at maxCacheTTL (365 days), and valid Expires without max-age works.
	hCap := http.Header{"Cache-Control": {"max-age=999999999"}}
	pCap := parseCachePolicy(hCap, reqTime, respTime)
	if pCap.admission != cacheAdmitFresh || !pCap.expiresAt.Equal(respTime.Add(maxCacheTTL)) {
		t.Fatalf("maxCacheTTL cap policy = %+v, want expiresAt=%v", pCap, respTime.Add(maxCacheTTL))
	}

	hExp := http.Header{
		"Date":    {reqTime.Format(http.TimeFormat)},
		"Expires": {reqTime.Add(10 * time.Minute).Format(http.TimeFormat)},
	}
	pExp := parseCachePolicy(hExp, reqTime, respTime)
	if pExp.admission != cacheAdmitFresh {
		t.Fatalf("valid Expires admission = %v, want cacheAdmitFresh", pExp.admission)
	}
	// apparentAge = 2s, responseDelay = 2s => remaining = 10m - 2s.
	if want := respTime.Add(10*time.Minute - 2*time.Second); !pExp.expiresAt.Equal(want) {
		t.Fatalf("Expires expiresAt = %v, want %v", pExp.expiresAt, want)
	}
}

func TestCompactBytesAndCacheBudgetExpiry(t *testing.T) {
	// 1. compactBytes exact-capacity compaction.
	if got := compactBytes(nil); got != nil {
		t.Fatalf("compactBytes(nil) = %v, want nil", got)
	}
	raw := make([]byte, 33, 128)
	for i := range raw {
		raw[i] = byte(i + 1)
	}
	comp := compactBytes(raw)
	if len(comp) != 33 || cap(comp) != 33 {
		t.Fatalf("compactBytes len=%d cap=%d, want 33/33", len(comp), cap(comp))
	}
	raw[0] = 0xff
	if comp[0] != 1 {
		t.Fatal("compactBytes aliased source slice")
	}

	// 2. Decoded cache (L1a) dual-key isolation, budget/budget+1 non-eviction, LRU eviction, and expiry.
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	img16B := core.NewImageFromRGBA(image.NewRGBA(image.Rect(0, 0, 2, 2))) // 16 B
	img32B := core.NewImageFromRGBA(image.NewRGBA(image.Rect(0, 0, 4, 2))) // 32 B
	img48B := core.NewImageFromRGBA(image.NewRGBA(image.Rect(0, 0, 4, 3))) // 48 B

	dc := newDecodedCache(32)
	k1 := decodedCacheKey{encoded: encodedCacheKey{canonicalURL: "https://a/1.png"}, ignoreOrientation: false}
	k1Ign := decodedCacheKey{encoded: encodedCacheKey{canonicalURL: "https://a/1.png"}, ignoreOrientation: true}
	k2 := decodedCacheKey{encoded: encodedCacheKey{canonicalURL: "https://a/2.png"}, ignoreOrientation: false}

	var evicted []encodedCacheKey
	onEvict := func(k encodedCacheKey) { evicted = append(evicted, k) }

	dc.put(k1, img16B, now.Add(time.Minute), now, onEvict)
	dc.put(k1Ign, img16B, now.Add(time.Minute), now, onEvict)
	if dc.totalBytes != 32 {
		t.Fatalf("L1a totalBytes = %d, want 32", dc.totalBytes)
	}

	// Single entry > budget (48 B > 32 B) must be skipped WITHOUT evicting existing entries.
	dc.put(k2, img48B, now.Add(time.Minute), now, onEvict)
	if dc.totalBytes != 32 || len(evicted) != 0 {
		t.Fatalf("oversized entry evicted existing cache: total=%d evicted=%v", dc.totalBytes, evicted)
	}

	// Touch k1 so k1Ign becomes LRU, then insert 32 B k2 -> evicts both k1Ign and k1.
	if got, hit, exp := dc.get(k1, now); !hit || exp || got != img16B {
		t.Fatalf("L1a get(k1) = (%v, %v, %v)", got, hit, exp)
	}
	dc.put(k2, img32B, now.Add(time.Minute), now, onEvict)
	if dc.totalBytes != 32 || len(evicted) != 2 {
		t.Fatalf("L1a eviction total=%d evicted=%v", dc.totalBytes, evicted)
	}

	// Expiry removes lazily and reports expired=true.
	if got, hit, exp := dc.get(k2, now.Add(time.Minute)); got != nil || hit || !exp || dc.totalBytes != 0 {
		t.Fatalf("L1a expired get = (%v, %v, %v) total=%d", got, hit, exp, dc.totalBytes)
	}

	// deleteByEncodedKey removes both orientations.
	dc.put(k1, img16B, now.Add(time.Minute), now, nil)
	dc.put(k1Ign, img16B, now.Add(time.Minute), now, nil)
	if !dc.hasEncodedKey(k1.encoded) {
		t.Fatal("hasEncodedKey = false, want true")
	}
	dc.deleteByEncodedKey(k1.encoded)
	if dc.hasEncodedKey(k1.encoded) || dc.totalBytes != 0 {
		t.Fatalf("deleteByEncodedKey failed: has=%v total=%d", dc.hasEncodedKey(k1.encoded), dc.totalBytes)
	}

	// 3. Encoded cache (L1b) len==cap panic guard, budget/budget+1, repEpoch mismatch removal, and expiry.
	ec := newEncodedCache(32)
	ek1 := encodedCacheKey{canonicalURL: "https://a/1.png"}
	ek2 := encodedCacheKey{canonicalURL: "https://a/2.png"}

	var panicked bool
	func() {
		defer func() { panicked = recover() != nil }()
		ec.put(ek1, make([]byte, 8, 16), now.Add(time.Minute), now, 1, nil)
	}()
	if !panicked {
		t.Fatal("encodedCache.put did not panic on len != cap slice")
	}

	ec.put(ek1, compactBytes(make([]byte, 20)), now.Add(time.Minute), now, 1, nil)
	// Oversized 33 B (> 32 B) skipped without evicting ek1.
	ec.put(ek2, compactBytes(make([]byte, 33)), now.Add(time.Minute), now, 1, nil)
	if !ec.hasKey(ek1) || ec.totalBytes != 20 {
		t.Fatalf("L1b oversized insert evicted ek1: has=%v total=%d", ec.hasKey(ek1), ec.totalBytes)
	}
	// Exact budget 32 B evicts ek1.
	evicted = nil
	ec.put(ek2, compactBytes(make([]byte, 32)), now.Add(time.Minute), now, 2, onEvict)
	if ec.hasKey(ek1) || !ec.hasKey(ek2) || len(evicted) != 1 || evicted[0] != ek1 {
		t.Fatalf("L1b exact budget eviction failed: ek1=%v ek2=%v evicted=%v", ec.hasKey(ek1), ec.hasKey(ek2), evicted)
	}
	// Mismatched repEpoch removes lazily.
	if _, _, hit, removed := ec.get(ek2, 3, now); hit || !removed || ec.totalBytes != 0 {
		t.Fatalf("L1b epoch mismatch get: hit=%v removed=%v total=%d", hit, removed, ec.totalBytes)
	}
}
