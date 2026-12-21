package text

import (
	"regexp"
	"testing"
)

// refLocaleTag mirrors the original BCP 47 regexp for differential testing
// without adding regexp to the production package dependencies.
var refLocaleTag = regexp.MustCompile(
	`^([a-z]{2,3}(?:-[a-z]{3}){0,3}|[a-z]{4,8})` +
		`(?:-([a-z]{4}))?(?:-([a-z]{2}|[0-9]{3}))?` +
		`(?:-(?:[a-z0-9]{5,8}|[0-9][a-z0-9]{3}))*` +
		`(?:-[a-wy-z0-9](?:-[a-z0-9]{2,8})+)*` +
		`(?:-x(?:-[a-z0-9]{1,8})+)?$`,
)

func checkLocaleTagDiff(t *testing.T, tag string) {
	t.Helper()
	gotLang, gotScript, gotRegion, gotOK := parseLocaleTag(tag)
	parts := refLocaleTag.FindStringSubmatch(tag)
	wantOK := parts != nil
	var wantLang, wantScript, wantRegion string
	if wantOK {
		wantLang, wantScript, wantRegion = parts[1], parts[2], parts[3]
	}
	if gotOK != wantOK || gotLang != wantLang || gotScript != wantScript || gotRegion != wantRegion {
		t.Errorf("parseLocaleTag(%q) = (%q, %q, %q, %v), want (%q, %q, %q, %v)",
			tag, gotLang, gotScript, gotRegion, gotOK,
			wantLang, wantScript, wantRegion, wantOK)
	}
}

func TestParseLocaleTagDifferential(t *testing.T) {
	cases := []string{
		// Empty and malformed boundaries.
		"", "a", "abcdefghi", "-", "-en", "en-", "--", "en--us", "en-u--ab", "en-x--a",
		// Primary languages and extlangs (including 4-8 letter rule).
		"en", "ar", "zh", "ara", "abcd", "abcdefgh",
		"zh-yue", "aa-bbb", "aa-bbb-ccc", "aa-bbb-ccc-ddd", "aa-bbb-ccc-ddd-eee",
		"en-abc-latn", "en-abc-us", "en-abc-419", "en-abc-def-ghi-jklm-001",
		"abcd-efg", "abcdefgh-ijk", "qaaa-bbb", "abcd-efg-us", "abcd-efg-latn",
		// Scripts and regions.
		"zh-hans", "en-latn", "abcd-efgh", "zh-hant-tw", "en-latn-001",
		"en-us", "es-419", "zh-001", "en-12", "en-1234", "en-ab1", "en-1ab", "en-latn-12",
		"en-latn-us-001", "en-latn-latn",
		// Variants (5-8 alnum or digit + 3 alnum).
		"de-1996", "sl-rozaj", "sl-rozaj-biske-1994", "en-0abc", "en-a123",
		"en-12345", "en-12345678", "en-123456789", "en-abcd1", "en-latn-us-rozaj-1994-12345678",
		"en-0a1b-2c3d4", "en-123", "en-1234-5678",
		// Extensions (singleton [a-wy-z0-9] + one or more [a-z0-9]{2,8}).
		"en-u-ca-hebrew", "en-t-en-h0-hybrid", "en-0-ab", "en-9-12-abcdefgh",
		"en-a-bb-w-cc-y-dd-z-ee", "en-u-ab-a-cd", "en-u-ab-0-cd",
		"en-u", "en-u-", "en-u-a", "en-u-a-bb", "en-u-ab-c", "en-u-abcdefghi", "en-0-a",
		"en-u-ab-", "en-u-ab-c-de",
		// Private use (-x + one or more [a-z0-9]{1,8}).
		"en-x-a", "en-x-a-b", "en-x-1-abcdefgh", "en-u-ab-x-a-1",
		"en-latn-us-rozaj-0-ab-x-1-22-abcdefgh",
		"en-x", "en-x-", "en-x-a-", "en-x-abcdefghi", "en-u-ab-x", "en-x-a-u-bc",
		// Non-lowercase, non-ASCII, and invalid characters.
		"EN", "en-US", "aZ-lAtN", "en-!", "en-é", "ſa", "Ko", "i-lux", "i-klingon",
		"en_us", "en\n", "en ", " en", "en-us\n", "12", "1a", "a1", "en-latn-x-!",
		"aa-bbb-ccc-ddd-latn-419-rozaj-0-ab-9-cd-x-1-z",
		"aa-bbb-ccc-ddd-eee-latn",
		"en-x-1-2-3-4-5-6-7-8",
		"en-0-12-x-9",
	}
	for _, tag := range cases {
		checkLocaleTagDiff(t, tag)
	}

	// Systematic combinations of structural slots.
	langs := []string{"a", "en", "ara", "abcd", "abcdefghi", "aa-bbb", "aa-bbb-ccc-ddd", "aa-bbb-ccc-ddd-eee", "abcd-efg"}
	scripts := []string{"", "-latn", "-latn1", "-1atn"}
	regions := []string{"", "-us", "-419", "-12", "-1234"}
	suffixes := []string{"", "-rozaj", "-0abc", "-a123", "-u-ca", "-u-a", "-0-ab", "-x", "-x-a", "-x-a-b", "-u-ab-x-1", "-"}
	for _, l := range langs {
		for _, sc := range scripts {
			for _, rg := range regions {
				for _, sf := range suffixes {
					checkLocaleTagDiff(t, l+sc+rg+sf)
				}
			}
		}
	}
}

func TestParseLocaleTagAllocs(t *testing.T) {
	const tag = "aa-bbb-ccc-ddd-latn-419-rozaj-1994-u-ca-hebrew-0-ab-x-1-zz"
	lang, script, region, ok := parseLocaleTag(tag)
	if !ok || lang != "aa-bbb-ccc-ddd" || script != "latn" || region != "419" {
		t.Fatalf("unexpected parse: (%q, %q, %q, %v)", lang, script, region, ok)
	}
	if allocs := testing.AllocsPerRun(100, func() {
		_, _, _, _ = parseLocaleTag(tag)
	}); allocs != 0 {
		t.Fatalf("parseLocaleTag allocated %v times, want 0", allocs)
	}
}
