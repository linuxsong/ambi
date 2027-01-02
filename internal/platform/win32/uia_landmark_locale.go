package win32

import (
	"strings"

	"github.com/linuxsong/ambi/internal/localedata"
)

// uiaLandmarkStrings holds the four localized strings used for UIA
// CustomLandmarkType (80000) roles: banner, complementary, contentinfo, and
// named region. Standard UIA landmark types (main, navigation, search, named
// form) deliberately leave LocalizedLandmarkType empty so Windows UIA provides
// its own built-in localization.
type uiaLandmarkStrings struct {
	banner        string
	complementary string
	contentInfo   string
	region        string
}

// uiaDefaultLandmarks provides the English fallback aligned with W3C Core-AAM
// UIA custom landmark role descriptions.
var uiaDefaultLandmarks = uiaLandmarkStrings{
	banner:        "banner",
	complementary: "complementary",
	contentInfo:   "content information",
	region:        "region",
}

// uiaLandmarkTable maps canonicalized lowercase BCP-47 tags to localized UIA
// custom landmark labels aligned with W3C Core-AAM, Chromium ax_strings, and
// Windows screen reader (NVDA/Narrator) conventions.
var uiaLandmarkTable = map[string]uiaLandmarkStrings{
	"en": uiaDefaultLandmarks,
	"zh-hans": {
		banner:        "横幅",
		complementary: "补充内容",
		contentInfo:   "内容信息",
		region:        "区域",
	},
	"zh-hant": {
		banner:        "橫幅",
		complementary: "補充內容",
		contentInfo:   "內容資訊",
		region:        "區域",
	},
	"ja": {
		banner:        "バナー",
		complementary: "補足",
		contentInfo:   "コンテンツ情報",
		region:        "領域",
	},
	"ko": {
		banner:        "배너",
		complementary: "보충",
		contentInfo:   "콘텐츠 정보",
		region:        "영역",
	},
	"de": {
		banner:        "Banner",
		complementary: "Ergänzung",
		contentInfo:   "Inhaltsinformationen",
		region:        "Bereich",
	},
	"fr": {
		banner:        "bannière",
		complementary: "complémentaire",
		contentInfo:   "informations sur le contenu",
		region:        "région",
	},
	"es": {
		banner:        "banner",
		complementary: "complementario",
		contentInfo:   "información del contenido",
		region:        "región",
	},
	"pt": {
		banner:        "banner",
		complementary: "complementar",
		contentInfo:   "informações do conteúdo",
		region:        "região",
	},
	"it": {
		banner:        "banner",
		complementary: "complementare",
		contentInfo:   "informazioni sul contenuto",
		region:        "regione",
	},
	"ru": {
		banner:        "баннер",
		complementary: "дополнительный",
		contentInfo:   "информация о содержимом",
		region:        "область",
	},
	"nl": {
		banner:        "banner",
		complementary: "complementair",
		contentInfo:   "inhoudsinformatie",
		region:        "regio",
	},
	"pl": {
		banner:        "baner",
		complementary: "uzupełniający",
		contentInfo:   "informacje o treści",
		region:        "region",
	},
	"tr": {
		banner:        "banner",
		complementary: "tamamlayıcı",
		contentInfo:   "içerik bilgisi",
		region:        "bölge",
	},
	"ar": {
		banner:        "لافتة",
		complementary: "تكميلي",
		contentInfo:   "معلومات المحتوى",
		region:        "منطقة",
	},
}

func (l uiaLandmarkStrings) orDefault() uiaLandmarkStrings {
	if l.banner == "" || l.complementary == "" || l.contentInfo == "" || l.region == "" {
		return uiaDefaultLandmarks
	}
	return l
}

func hasNonEmptyLocaleTag(tags []string) bool {
	for _, raw := range tags {
		if localedata.NormalizeTag(raw) != "" {
			return true
		}
	}
	return false
}

// resolveUIALandmarksWithFallback resolves localized custom landmark strings
// from the user's preferred UI language list, falling back to fallbackLocale
// only when preferred contains no non-empty language tag.
func resolveUIALandmarksWithFallback(preferred []string, fallbackLocale string) uiaLandmarkStrings {
	if hasNonEmptyLocaleTag(preferred) {
		return resolveUIALandmarks(preferred...)
	}
	if fallbackLocale != "" {
		return resolveUIALandmarks(fallbackLocale)
	}
	return uiaDefaultLandmarks
}

// resolveUIALandmarks performs RFC 4647 lookup over tags in priority order,
// returning the first matched entry or the English default.
func resolveUIALandmarks(tags ...string) uiaLandmarkStrings {
	for _, raw := range tags {
		if lm, ok := resolveUIALandmarksForTag(raw); ok {
			return lm
		}
	}
	return uiaDefaultLandmarks
}

func resolveUIALandmarksForTag(rawTag string) (uiaLandmarkStrings, bool) {
	tag := localedata.NormalizeTag(rawTag)
	if tag == "" {
		return uiaLandmarkStrings{}, false
	}
	if lm, ok := uiaLandmarkTable[tag]; ok {
		return lm, true
	}
	primary, rest, _ := strings.Cut(tag, "-")
	if primary == "zh" {
		return uiaLandmarkTable[resolveChineseLandmarkKey(rest)], true
	}
	for cur := tag; ; {
		idx := strings.LastIndexByte(cur, '-')
		if idx < 0 {
			return uiaLandmarkStrings{}, false
		}
		cur = cur[:idx]
		if lm, ok := uiaLandmarkTable[cur]; ok {
			return lm, true
		}
	}
}

// resolveChineseLandmarkKey selects zh-hans or zh-hant from the subtags
// following "zh", giving explicit script subtags precedence over regions.
func resolveChineseLandmarkKey(rest string) string {
	regionHant := false
	for rest != "" {
		var sub string
		sub, rest, _ = strings.Cut(rest, "-")
		if sub == "" {
			continue
		}
		if len(sub) == 1 {
			break
		}
		switch sub {
		case "hant", "cht":
			return "zh-hant"
		case "hans", "chs":
			return "zh-hans"
		case "tw", "hk", "mo":
			regionHant = true
		}
	}
	if regionHant {
		return "zh-hant"
	}
	return "zh-hans"
}
