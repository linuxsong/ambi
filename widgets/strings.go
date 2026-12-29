package widgets

import (
	"fmt"

	"github.com/linuxsong/ambi/core"
)

// Strings configures localized fallback labels and formatters for widgets.
type Strings struct {
	// Loading is the fallback accessible label used by Button.Loading(true) when
	// Content is present without an explicit Label or text; defaults to "Loading".
	Loading string
	// CountOverflow formats overflow badge counts above Max. A nil formatter uses
	// "%d+" (value-equal across frames); a non-nil formatter should be constructed
	// once and reused via NewStrings to preserve environment stability.
	CountOverflow func(limit int) string
}

const customFuncCountOverflow uint8 = 1 << 0

type stringSetData struct {
	loading       string
	countOverflow func(limit int) string
	customFuncs   uint8
}

// StringSet is an immutable handle carrying localized widget strings across
// environment scopes. Its zero value behaves identically to NewStrings(DefaultStrings()).
type StringSet struct {
	data *stringSetData
}

var defaultStringSet = &stringSetData{
	loading: "Loading",
}

var stringsEnvKey = core.NewCustomEnvironmentKey(
	StringSet{data: defaultStringSet},
	stringSetEqual,
)

// DefaultStrings returns a copy of the default English widget Strings configuration.
func DefaultStrings() Strings {
	return Strings{
		Loading: defaultStringSet.loading,
	}
}

// NewStrings freezes cfg into an immutable StringSet handle. Empty Loading falls
// back to "Loading".
func NewStrings(cfg Strings) StringSet {
	loading := cfg.Loading
	if loading == "" {
		loading = defaultStringSet.loading
	}
	var custom uint8
	if cfg.CountOverflow != nil {
		custom |= customFuncCountOverflow
	}
	if custom == 0 && loading == defaultStringSet.loading {
		return StringSet{data: defaultStringSet}
	}
	return StringSet{
		data: &stringSetData{
			loading:       loading,
			countOverflow: cfg.CountOverflow,
			customFuncs:   custom,
		},
	}
}

func stringSetEqual(a, b StringSet) bool {
	ad, bd := a.data, b.data
	if ad == nil {
		ad = defaultStringSet
	}
	if bd == nil {
		bd = defaultStringSet
	}
	if ad == bd {
		return true
	}
	if ad.customFuncs == 0 && bd.customFuncs == 0 {
		return ad.loading == bd.loading
	}
	return false
}

// WithStrings overrides the active widget StringSet for descendants of child
// without creating a RenderNode.
func WithStrings(s StringSet, child core.Element) core.Element {
	resolved, ok := core.SingleSlot(child)
	if !ok {
		return resolved
	}
	return core.WithEnvironment(stringsEnvKey, s, resolved)
}

func readStrings(cx *core.Cx) *stringSetData {
	s := core.ReadEnvironment(cx, stringsEnvKey)
	if s.data == nil {
		return defaultStringSet
	}
	return s.data
}

func formatBadgeOverflow(s *stringSetData, limit int) string {
	if s != nil && s.countOverflow != nil {
		if out := s.countOverflow(limit); out != "" {
			return out
		}
	}
	return fmt.Sprintf("%d+", limit)
}
