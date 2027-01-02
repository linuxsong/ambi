package win32

import (
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestUIALandmarkLocaleTableAndFallback(t *testing.T) {
	t.Run("all_supported_locales_have_non_empty_custom_landmark_strings", func(t *testing.T) {
		expectedKeys := []string{
			"en", "zh-hans", "zh-hant", "ja", "ko", "de", "fr", "es",
			"pt", "it", "ru", "nl", "pl", "tr", "ar",
		}
		if len(uiaLandmarkTable) != len(expectedKeys) {
			t.Fatalf("uiaLandmarkTable len = %d, want %d", len(uiaLandmarkTable), len(expectedKeys))
		}
		for _, k := range expectedKeys {
			entry, ok := uiaLandmarkTable[k]
			if !ok {
				t.Fatalf("missing locale key %q in uiaLandmarkTable", k)
			}
			if entry.banner == "" || entry.complementary == "" || entry.contentInfo == "" || entry.region == "" {
				t.Errorf("locale %q has empty landmark entry: %+v", k, entry)
			}
		}
		if uiaDefaultLandmarks != uiaLandmarkTable["en"] {
			t.Fatalf("uiaDefaultLandmarks = %+v, want %+v", uiaDefaultLandmarks, uiaLandmarkTable["en"])
		}
		if uiaDefaultLandmarks.contentInfo != "content information" {
			t.Fatalf("english contentinfo = %q, want %q", uiaDefaultLandmarks.contentInfo, "content information")
		}
		if got := uiaLandmarkTable["zh-hans"]; got != (uiaLandmarkStrings{
			banner:        "横幅",
			complementary: "补充内容",
			contentInfo:   "内容信息",
			region:        "区域",
		}) {
			t.Fatalf("zh-hans = %+v", got)
		}
	})

	t.Run("or_default_guards_partial_or_zero_landmark_strings", func(t *testing.T) {
		for _, partial := range []uiaLandmarkStrings{
			{},
			{banner: "b"},
			{banner: "b", complementary: "c", contentInfo: "ci"},
			{banner: "b", complementary: "c", region: "r"},
		} {
			if got := partial.orDefault(); got != uiaDefaultLandmarks {
				t.Errorf("orDefault(%+v) = %+v, want %+v", partial, got, uiaDefaultLandmarks)
			}
		}
		zh := uiaLandmarkTable["zh-hans"]
		if got := zh.orDefault(); got != zh {
			t.Errorf("orDefault(zh-hans) = %+v, want %+v", got, zh)
		}
	})

	t.Run("rfc4647_and_chinese_script_region_resolution", func(t *testing.T) {
		cases := []struct {
			name string
			tags []string
			want string
		}{
			{"exact_en", []string{"en"}, "en"},
			{"en_region_fallback", []string{"en-GB"}, "en"},
			{"zh_hans_exact", []string{"zh-Hans"}, "zh-hans"},
			{"zh_hant_exact", []string{"zh-Hant"}, "zh-hant"},
			{"zh_cn_region", []string{"zh-CN"}, "zh-hans"},
			{"zh_sg_region", []string{"zh-SG"}, "zh-hans"},
			{"zh_bare_defaults_hans", []string{"zh"}, "zh-hans"},
			{"zh_tw_region", []string{"zh-TW"}, "zh-hant"},
			{"zh_hk_region", []string{"zh-HK"}, "zh-hant"},
			{"zh_mo_region", []string{"zh-MO"}, "zh-hant"},
			{"zh_explicit_hans_overrides_hk", []string{"zh-Hans-HK"}, "zh-hans"},
			{"zh_explicit_hant_overrides_cn", []string{"zh-Hant-CN"}, "zh-hant"},
			{"zh_legacy_chs", []string{"zh-CHS"}, "zh-hans"},
			{"zh_legacy_cht", []string{"zh-CHT"}, "zh-hant"},
			{"zh_underscore_charset_normalized", []string{"zh_TW.UTF-8"}, "zh-hant"},
			{"zh_keyword_normalized", []string{"zh_CN@collation=pinyin"}, "zh-hans"},
			{"zh_singleton_extension_stops_scan", []string{"zh-x-tw"}, "zh-hans"},
			{"zh_empty_subtag_skipped", []string{"zh--tw"}, "zh-hant"},
			{"ja_jp", []string{"ja-JP"}, "ja"},
			{"ko_kr", []string{"ko-KR"}, "ko"},
			{"de_at", []string{"de-AT"}, "de"},
			{"fr_ca", []string{"fr-CA"}, "fr"},
			{"es_419", []string{"es-419"}, "es"},
			{"pt_br", []string{"pt-BR"}, "pt"},
			{"pt_pt", []string{"pt-PT"}, "pt"},
			{"it_ch", []string{"it-CH"}, "it"},
			{"ru_ru", []string{"ru-RU"}, "ru"},
			{"nl_be", []string{"nl-BE"}, "nl"},
			{"pl_pl", []string{"pl-PL"}, "pl"},
			{"tr_tr", []string{"tr-TR"}, "tr"},
			{"ar_sa", []string{"ar-SA"}, "ar"},
			{"priority_list_skips_unsupported_to_second_match", []string{"sv-SE", "ja-JP", "en-US"}, "ja"},
			{"priority_list_respects_first_english_match", []string{"en-US", "zh-CN"}, "en"},
			{"priority_list_skips_blank_entries", []string{"", "   ", "de-DE"}, "de"},
			{"unsupported_tag_falls_back_to_english", []string{"sv-SE", "fi-FI"}, "en"},
			{"empty_tags_fall_back_to_english", nil, "en"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got := resolveUIALandmarks(tc.tags...)
				want := uiaLandmarkTable[tc.want]
				if got != want {
					t.Errorf("resolveUIALandmarks(%v) = %+v, want %q (%+v)", tc.tags, got, tc.want, want)
				}
			})
		}
	})

	t.Run("preferred_list_falls_back_to_default_locale_only_when_empty", func(t *testing.T) {
		if got := resolveUIALandmarksWithFallback([]string{"fr-FR"}, "ja-JP"); got != uiaLandmarkTable["fr"] {
			t.Errorf("non-empty preferred = %+v, want fr", got)
		}
		if got := resolveUIALandmarksWithFallback([]string{"sv-SE"}, "ja-JP"); got != uiaDefaultLandmarks {
			t.Errorf("unsupported non-empty preferred = %+v, want en (must not cross into regional locale)", got)
		}
		if got := resolveUIALandmarksWithFallback(nil, "ja-JP"); got != uiaLandmarkTable["ja"] {
			t.Errorf("nil preferred with ja-JP fallback = %+v, want ja", got)
		}
		if got := resolveUIALandmarksWithFallback([]string{"", "  "}, "zh-HK"); got != uiaLandmarkTable["zh-hant"] {
			t.Errorf("blank preferred with zh-HK fallback = %+v, want zh-hant", got)
		}
		if got := resolveUIALandmarksWithFallback(nil, ""); got != uiaDefaultLandmarks {
			t.Errorf("both empty = %+v, want en", got)
		}
	})
}

func TestUIALandmarkTreeRefreshEvents(t *testing.T) {
	pid := int32(4242)
	makeRoot := func(regionLabel string) *platform.AXNode {
		return &platform.AXNode{
			ID: "win", Role: "window", W: 640, H: 480, Checked: -1,
			Children: []*platform.AXNode{
				{ID: "main", Role: "main", W: 100, H: 40, Checked: -1},
				{ID: "nav", Role: "navigation", W: 100, H: 40, Checked: -1},
				{ID: "search", Role: "search", W: 100, H: 40, Checked: -1},
				{ID: "form-named", Role: "form", Label: "Sign in", W: 100, H: 40, Checked: -1},
				{ID: "form-unnamed", Role: "form", W: 100, H: 40, Checked: -1},
				{ID: "banner", Role: "banner", W: 100, H: 40, Checked: -1},
				{ID: "comp", Role: "complementary", W: 100, H: 40, Checked: -1},
				{ID: "cinfo", Role: "contentinfo", W: 100, H: 40, Checked: -1},
				{ID: "reg", Role: "region", Label: regionLabel, W: 100, H: 40, Checked: -1},
				{ID: "btn", Role: "button", Label: "OK", W: 80, H: 30, Checked: -1},
			},
		}
	}

	tree := newUIATree()
	root := makeRoot("Sidebar")
	tree.apply(root, 640, 480, false, true)
	if !tree.hasCustomLandmark() {
		t.Fatal("tree with custom landmarks reported hasCustomLandmark() = false")
	}

	// Standard landmarks must keep LocalizedLandmarkType empty even after locale switches.
	assertStandardEmpty := func(stage string) {
		t.Helper()
		for _, id := range []string{"main", "nav", "search", "form-named", "form-unnamed", "btn"} {
			rec := tree.nodes[uiaNodeKey{id: id}]
			if rec == nil {
				t.Fatalf("%s: missing node %q", stage, id)
			}
			if got := rec.props.lookup(uiaPropLocalizedLandmarkType, pid, false, false, false); got != uiaEmptyProp() {
				t.Errorf("%s: node %q LocalizedLandmarkType = %+v, want VT_EMPTY", stage, id, got)
			}
		}
	}
	assertStandardEmpty("initial_en")

	// Setting identical landmarks is a no-op.
	if tree.setLandmarks(uiaDefaultLandmarks) {
		t.Fatal("setLandmarks with unchanged English table returned true, want false")
	}

	// Switch en -> zh-Hans and re-apply same root: only the 4 custom landmarks emit PropertyChanged.
	zh := resolveUIALandmarks("zh-CN")
	if !tree.setLandmarks(zh) {
		t.Fatal("setLandmarks(zh-CN) returned false, want true")
	}
	_, evs := tree.apply(root, 640, 480, false, false)
	assertStandardEmpty("after_zh_hans")

	wantChanges := map[string][2]string{
		"banner": {"banner", "横幅"},
		"comp":   {"complementary", "补充内容"},
		"cinfo":  {"content information", "内容信息"},
		"reg":    {"region", "区域"},
	}
	seen := make(map[string]bool, len(wantChanges))
	for _, ev := range evs {
		if ev.kind != uiaEventProperty || ev.propID != uiaPropLocalizedLandmarkType {
			t.Fatalf("unexpected non-landmark event on locale refresh: %+v", ev)
		}
		id := ev.sender.key.id
		want, ok := wantChanges[id]
		if !ok {
			t.Fatalf("unexpected LocalizedLandmarkType event on node %q: %+v", id, ev)
		}
		if ev.oldVal != uiaBSTRProp(want[0]) || ev.newVal != uiaBSTRProp(want[1]) {
			t.Errorf("node %q event vals = (%+v -> %+v), want (%q -> %q)", id, ev.oldVal, ev.newVal, want[0], want[1])
		}
		seen[id] = true
	}
	if len(seen) != len(wantChanges) {
		t.Fatalf("emitted LocalizedLandmarkType events for %v, want all 4 custom landmarks", seen)
	}

	// Region label cleared -> LocalizedLandmarkType transitions from BSTR("区域") to VT_EMPTY.
	_, evsClear := tree.apply(makeRoot(""), 640, 480, false, false)
	foundRegionClear := false
	for _, ev := range evsClear {
		if ev.kind == uiaEventProperty && ev.propID == uiaPropLocalizedLandmarkType && ev.sender.key.id == "reg" {
			if ev.oldVal != uiaBSTRProp("区域") || ev.newVal != uiaEmptyProp() {
				t.Fatalf("region clear event = (%+v -> %+v), want (区域 -> VT_EMPTY)", ev.oldVal, ev.newVal)
			}
			foundRegionClear = true
		}
	}
	if !foundRegionClear {
		t.Fatalf("expected LocalizedLandmarkType clear event on unnamed region; got %+v", evsClear)
	}

	// clearSubtree preserves cached locale landmarks for subsequent tree applies.
	tree.apply(nil, 640, 480, false, false)
	if tree.hasCustomLandmark() {
		t.Fatal("empty tree after clearSubtree reported hasCustomLandmark() = true")
	}
	tree.apply(makeRoot("Aside"), 640, 480, false, true)
	if got := tree.nodes[uiaNodeKey{id: "banner"}].props.lookup(uiaPropLocalizedLandmarkType, pid, false, false, false); got != uiaBSTRProp("横幅") {
		t.Fatalf("banner after clearSubtree + reapply = %+v, want 横幅", got)
	}
}
