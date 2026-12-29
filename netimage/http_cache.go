package netimage

import (
	"math"
	"net/http"
	"strings"
	"time"
)

const (
	maxCacheTTL     = 365 * 24 * time.Hour
	maxDurationSecs = math.MaxInt64 / int64(time.Second)
)

type cacheAdmission uint8

const (
	cacheAdmitNone             cacheAdmission = iota // 0: no HTTP cache mutation (error/cancel/L1b-only)
	cacheAdmitFresh                                  // 1: fresh non-redirected 200 OK
	cacheAdmitStaleImmediately                       // 2: valid 200 OK requiring eviction of prior L1a/L1b
	cacheAdmitNoStore                                // 3: no-store; never cache and evict prior L1a/L1b
)

type cachePolicy struct {
	admission cacheAdmission
	expiresAt time.Time
}

// parseDeltaSeconds parses an RFC 9111 delta-seconds ASCII integer. Values
// exceeding math.MaxInt64 nanoseconds saturate to time.Duration(math.MaxInt64)
// so freshness comparisons align to the exact nanosecond with time.Time.Sub.
func parseDeltaSeconds(raw string) (time.Duration, bool) {
	if raw == "" {
		return 0, false
	}
	var secs int64
	overflowed := false
	for i := range len(raw) {
		c := raw[i]
		if c < '0' || c > '9' {
			return 0, false
		}
		if overflowed {
			continue
		}
		d := int64(c - '0')
		if secs > (maxDurationSecs-d)/10 {
			overflowed = true
			continue
		}
		secs = secs*10 + d
	}
	if overflowed {
		return time.Duration(math.MaxInt64), true
	}
	return time.Duration(secs) * time.Second, true
}

// parseAgeHeader parses the RFC 9111 Age header using strict RFC 9110 OWS
// trimming (" \t") so Unicode NBSP, empty strings, and multi-value headers are
// rejected.
func parseAgeHeader(vals []string) (time.Duration, bool) {
	if len(vals) == 0 {
		return 0, true
	}
	if len(vals) != 1 {
		return 0, false
	}
	return parseDeltaSeconds(strings.Trim(vals[0], " \t"))
}

func saturatingAddDuration(a, b time.Duration) time.Duration {
	if a <= 0 {
		return max(0, b)
	}
	if b <= 0 {
		return a
	}
	if int64(a) > math.MaxInt64-int64(b) {
		return time.Duration(math.MaxInt64)
	}
	return a + b
}

func settleFreshness(freshnessLifetime, correctedInitialAge time.Duration, responseTime time.Time) cachePolicy {
	if freshnessLifetime <= 0 || correctedInitialAge >= freshnessLifetime {
		return cachePolicy{admission: cacheAdmitStaleImmediately}
	}
	remaining := min(freshnessLifetime-correctedInitialAge, maxCacheTTL)
	return cachePolicy{
		admission: cacheAdmitFresh,
		expiresAt: responseTime.Add(remaining),
	}
}

type parsedCacheControl struct {
	hasNoStore    bool
	hasNoCache    bool
	maxAge        time.Duration
	maxAgeCount   int
	invalidMaxAge bool
}

func parseCacheControlHeaders(vals []string) parsedCacheControl {
	var cc parsedCacheControl
	for _, line := range vals {
		scanCacheControlLine(line, &cc)
	}
	return cc
}

func scanCacheControlLine(line string, cc *parsedCacheControl) {
	i := 0
	for i < len(line) {
		for i < len(line) && (line[i] == ' ' || line[i] == '\t' || line[i] == ',') {
			i++
		}
		if i >= len(line) {
			break
		}
		nameStart := i
		for i < len(line) && line[i] != '=' && line[i] != ',' {
			i++
		}
		name := strings.ToLower(strings.Trim(line[nameStart:i], " \t"))
		hasVal := false
		val := ""
		valOK := true
		if i < len(line) && line[i] == '=' {
			i++
			hasVal = true
			val, i, valOK = readCacheControlValue(line, i)
		}
		applyCacheControlDirective(cc, name, val, hasVal, valOK)
	}
}

func readCacheControlValue(line string, i int) (val string, next int, ok bool) {
	for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
		i++
	}
	if i < len(line) && line[i] == '"' {
		return readQuotedCacheControlValue(line, i+1)
	}
	start := i
	for i < len(line) && line[i] != ',' {
		i++
	}
	return strings.Trim(line[start:i], " \t"), i, true
}

func readQuotedCacheControlValue(line string, i int) (val string, next int, ok bool) {
	var b strings.Builder
	closed := false
	for i < len(line) {
		c := line[i]
		if c == '\\' {
			if i+1 >= len(line) {
				return "", len(line), false
			}
			b.WriteByte(line[i+1])
			i += 2
			continue
		}
		if c == '"' {
			i++
			closed = true
			break
		}
		b.WriteByte(c)
		i++
	}
	if !closed {
		return "", i, false
	}
	validTrailing := true
	for i < len(line) && line[i] != ',' {
		if line[i] != ' ' && line[i] != '\t' {
			validTrailing = false
		}
		i++
	}
	if !validTrailing {
		return "", i, false
	}
	return b.String(), i, true
}

func applyCacheControlDirective(cc *parsedCacheControl, name, val string, hasVal, valOK bool) {
	switch name {
	case "no-store":
		cc.hasNoStore = true
	case "no-cache":
		cc.hasNoCache = true
	case "max-age":
		cc.maxAgeCount++
		if cc.maxAgeCount > 1 || !hasVal || !valOK {
			cc.invalidMaxAge = true
			return
		}
		d, ok := parseDeltaSeconds(val)
		if !ok {
			cc.invalidMaxAge = true
			return
		}
		cc.maxAge = d
	}
}

func hasPragmaNoCache(vals []string) bool {
	for _, line := range vals {
		for tok := range strings.SplitSeq(line, ",") {
			if strings.EqualFold(strings.Trim(tok, " \t"), "no-cache") {
				return true
			}
		}
	}
	return false
}

func hasVaryStar(vals []string) bool {
	for _, line := range vals {
		for tok := range strings.SplitSeq(line, ",") {
			if strings.Trim(tok, " \t") == "*" {
				return true
			}
		}
	}
	return false
}

func parseSingleHTTPTimeHeader(vals []string) (t time.Time, present, valid bool) {
	if len(vals) == 0 {
		return time.Time{}, false, false
	}
	if len(vals) != 1 {
		return time.Time{}, true, false
	}
	parsed, err := http.ParseTime(strings.Trim(vals[0], " \t"))
	if err != nil {
		return time.Time{}, true, false
	}
	return parsed, true, true
}

func parseCachePolicy(h http.Header, requestTime, responseTime time.Time) cachePolicy {
	cc := parseCacheControlHeaders(h.Values("Cache-Control"))
	if cc.hasNoStore {
		return cachePolicy{admission: cacheAdmitNoStore}
	}
	varyStar := hasVaryStar(h.Values("Vary"))
	ageVal, ageOK := parseAgeHeader(h.Values("Age"))
	dateVal, datePresent, dateValid := parseSingleHTTPTimeHeader(h.Values("Date"))

	if cc.hasNoCache || varyStar || cc.invalidMaxAge || !ageOK || (datePresent && !dateValid) {
		return cachePolicy{admission: cacheAdmitStaleImmediately}
	}

	var apparentAge time.Duration
	if dateValid {
		apparentAge = max(0, responseTime.Sub(dateVal))
	}
	responseDelay := max(0, responseTime.Sub(requestTime))
	correctedAgeValue := saturatingAddDuration(ageVal, responseDelay)
	correctedInitialAge := max(apparentAge, correctedAgeValue)

	if cc.maxAgeCount == 1 {
		return settleFreshness(cc.maxAge, correctedInitialAge, responseTime)
	}
	if hasPragmaNoCache(h.Values("Pragma")) {
		return cachePolicy{admission: cacheAdmitStaleImmediately}
	}
	expVal, expPresent, expValid := parseSingleHTTPTimeHeader(h.Values("Expires"))
	if !expPresent || !expValid {
		return cachePolicy{admission: cacheAdmitStaleImmediately}
	}
	refTime := responseTime
	if dateValid {
		refTime = dateVal
	}
	return settleFreshness(expVal.Sub(refTime), correctedInitialAge, responseTime)
}
