package ui

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/agent"
)

type selectTestItem struct {
	key      string
	label    string
	section  bool
	disabled bool
	tags     []string // uncomparable field to verify no value equality is used
}

func makeSelectTestItems(n int) []selectTestItem {
	items := make([]selectTestItem, n)
	for i := range n {
		items[i] = selectTestItem{
			key:   fmt.Sprintf("k%d", i),
			label: fmt.Sprintf("Item %04d", i),
		}
	}
	return items
}

func countRoleOptions(n *node) int {
	if n == nil || n.isHidden() {
		return 0
	}
	count := 0
	if n.role == RoleOption {
		count++
	}
	for _, c := range n.children {
		count += countRoleOptions(c)
	}
	return count
}

func TestSelect10kVirtualization(t *testing.T) {
	items := makeSelectTestItems(10000)
	model := NewModel(func(it selectTestItem) string { return it.key }, items...)
	selectedKey := "k0"
	v := newView(func(*Cx) Element {
		return Div().ID("root").Width(640).Height(640).Padding(12).Child(
			Select("big", model, func(it selectTestItem) string { return it.label }).
				SelectedKey(selectedKey).
				Width(240).
				Label("Big").
				OnSelect(func(_ *Cx, key string, _ selectTestItem) { selectedKey = key }),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 640, Height: 640, ManualClock: true, verifyIncremental: true})
	defer h.Close()

	// Closed state omits Options when count > 200.
	if trig := h.Find("root/big"); trig == nil || trig.Options != nil || trig.HasPopup != "listbox" || trig.Expanded == nil || *trig.Expanded {
		t.Fatalf("closed 10k select = %+v, want nil Options and collapsed listbox", trig)
	}

	// Opening builds strictly < 30 RoleOption nodes.
	must(t, h.Click("root/big"))
	h.Advance(time.Second)
	var built int
	h.do(func() {
		built = countRoleOptions(h.w.presented.byID.get("root/big/options"))
	})
	if built == 0 || built >= 30 {
		t.Fatalf("10k open RoleOption count = %d, want 1..29", built)
	}
	if trig := findAX(presentAX(t, h), "root/big"); trig == nil || trig.ActiveDescendantID == "" {
		t.Fatalf("10k open trigger AX missing ActiveDescendantID: %+v", trig)
	}

	// Scrolling to the bottom builds only the trailing window (< 30 RoleOption nodes).
	must(t, h.Scroll("root/big/options", 1_000_000))
	var bottomBuilt int
	hasLast, hasMid := false, false
	h.do(func() {
		opts := h.w.presented.byID.get("root/big/options")
		bottomBuilt = countRoleOptions(opts)
	})
	if opts := h.Find("root/big/options"); opts != nil {
		for _, c := range opts.Children {
			switch c.Label {
			case "Item 9999":
				hasLast = true
			case "Item 5000":
				hasMid = true
			}
		}
	}
	if bottomBuilt == 0 || bottomBuilt >= 30 || !hasLast || hasMid {
		t.Fatalf("10k bottom window: built=%d hasLast=%v hasMid=%v", bottomBuilt, hasLast, hasMid)
	}

	// Reopening with a deep selected key scrolls it into view immediately.
	must(t, h.Press("escape"))
	update(h, v, func() { selectedKey = "k9000" })
	must(t, h.Click("root/big"))
	h.Advance(time.Second)
	ax := findAX(presentAX(t, h), "root/big")
	if ax == nil || ax.ActiveDescendantID == "" {
		t.Fatalf("reopen deep selection missing ActiveDescendantID: %+v", ax)
	}
	if active := h.Find(ax.ActiveDescendantID); active == nil || active.Label != "Item 9000" {
		t.Fatalf("reopen deep active option = %+v, want Item 9000", active)
	}
	noErrors(t, h)
}

func TestSelectSlashDuplicateEmptyAndPrivateOpaqueIDs(t *testing.T) {
	t.Run("slash-duplicate-empty-strings", func(t *testing.T) {
		options := []string{"America/New_York", "UTF-8 / BOM", "Dup", "", "Dup"}
		selKey := "America/New_York"
		var pickedKeys, pickedItems []string
		v := newView(func(*Cx) Element {
			return Div().ID("root").Padding(8).Child(
				SelectStrings("tz", options).SelectedKey(selKey).Width(220).
					Placeholder("None").
					OnSelect(func(_ *Cx, key, item string) {
						selKey = key
						pickedKeys = append(pickedKeys, key)
						pickedItems = append(pickedItems, item)
					}),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 400, verifyIncremental: true})
		defer h.Close()

		if got := h.Find("root/tz").Value; got != "America/New_York" {
			t.Fatalf("initial value = %q, want America/New_York", got)
		}
		must(t, h.Click("root/tz"))
		opts := h.Find("root/tz/options")
		if opts == nil || len(opts.Children) != len(options) {
			t.Fatalf("options = %+v, want %d items", opts, len(options))
		}
		seenIDs := make(map[string]bool)
		for i, c := range opts.Children {
			seg := c.ID[strings.LastIndexByte(c.ID, '/')+1:]
			if seg == "" || strings.Contains(seg, "/") || seenIDs[c.ID] {
				t.Fatalf("invalid/colliding row ID at %d: %q", i, c.ID)
			}
			if strings.Contains(seg, "America") || strings.Contains(seg, "BOM") || strings.Contains(seg, "Dup") {
				t.Fatalf("row ID %q leaked option plaintext", c.ID)
			}
			seenIDs[c.ID] = true
		}
		// Selecting empty-string entry gives a non-empty key distinct from unselected "".
		must(t, h.Click(opts.Children[3].ID))
		if selKey == "" || pickedItems[len(pickedItems)-1] != "" {
			t.Fatalf("empty option key=%q item=%q, want non-empty key and empty item", selKey, pickedItems[len(pickedItems)-1])
		}
		// Selecting second "Dup" gives a distinct occurrence key from first "Dup".
		must(t, h.Click("root/tz"))
		opts = h.Find("root/tz/options")
		must(t, h.Click(opts.Children[2].ID))
		firstDupKey := selKey
		must(t, h.Click("root/tz"))
		opts = h.Find("root/tz/options")
		must(t, h.Click(opts.Children[4].ID))
		secondDupKey := selKey
		if firstDupKey != "Dup" || secondDupKey == firstDupKey || secondDupKey == "" {
			t.Fatalf("duplicate occurrence keys: first=%q second=%q", firstDupKey, secondDupKey)
		}
		if got := pickedKeys[len(pickedKeys)-1]; got != secondDupKey {
			t.Fatalf("picked key mismatch: %q vs %q", got, secondDupKey)
		}
		noErrors(t, h)
	})

	t.Run("private-opaque-ids-zero-leak", func(t *testing.T) {
		secret := "eu-SECRET-west"
		model := NewModel(func(s string) string { return s }, secret, "us-SECRET-east")
		v := newView(func(*Cx) Element {
			return Div().ID("root").Padding(8).Child(
				Select("region", model, func(s string) string { return s }).
					SelectedKey(secret).Private().Width(220),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 400, verifyIncremental: true})
		defer h.Close()
		must(t, h.Click("root/region"))
		c, rev := agentHello(t, h, agent.CapMutate)
		obs, err := c.Observe(agent.ObserveParams{})
		must(t, err)
		raw, _ := json.Marshal(obs)
		body := string(raw)
		for _, needle := range []string{
			"SECRET",
			hex.EncodeToString([]byte(secret)),
			base64.StdEncoding.EncodeToString([]byte(secret)),
		} {
			if strings.Contains(body, needle) {
				t.Fatalf("low-capability observe leaked %q: %s", needle, body)
			}
		}
		opts := obs.Tree.Find("root/region/options")
		if opts == nil || len(opts.Children) != 2 {
			t.Fatalf("private options = %+v", opts)
		}
		for _, child := range opts.Children {
			if child.Role != string(RoleOption) || !child.Private {
				t.Fatalf("private option node = %+v", child)
			}
		}
		_, err = c.Act(agent.ActParams{
			Rev:    rev,
			Target: "root/region",
			Op:     agent.OpSetValue,
			Value:  json.RawMessage(`"wrong-SECRET-token"`),
		})
		if agent.ErrorCode(err) != agent.ErrBadRequest || strings.Contains(err.Error(), "wrong-SECRET-token") {
			t.Fatalf("private invalid set_value err = %v", err)
		}
		noErrors(t, h)
	})
}

func TestSelectSectionsAndDisabled(t *testing.T) {
	items := []selectTestItem{
		{key: "h1", label: "Fruits", section: true},
		{key: "a", label: "Apple"},
		{key: "b", label: "Banana", disabled: true},
		{key: "h2", label: "EmptyGroup", section: true},
		{key: "h3", label: "Citrus", section: true},
		{key: "c", label: "Orange"},
		{key: "d", label: "Lemon"},
		{key: "h4", label: "TailEmpty", section: true},
	}
	model := NewModel(func(it selectTestItem) string { return it.key }, items...)
	selectedKey := "a"
	var picked []string
	var customEmpty bool
	v := newView(func(*Cx) Element {
		s := Select("food", model, func(it selectTestItem) string { return it.label }).
			SelectedKey(selectedKey).Searchable().Width(220).
			Sections(func(it selectTestItem, _ int) bool { return it.section }).
			OptionDisabled(func(it selectTestItem, _ int) bool { return it.disabled }).
			OnSelect(func(_ *Cx, key string, _ selectTestItem) {
				selectedKey = key
				picked = append(picked, key)
			})
		if customEmpty {
			s.EmptyContent(Text("Nothing here").ID("custom-empty"))
		}
		return Div().ID("root").Padding(8).Child(s)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 480, ManualClock: true, verifyIncremental: true})
	defer h.Close()

	// Closed typeahead skips headers and disabled items.
	h.Focus("root/food")
	must(t, h.Press("b"))
	if selectedKey != "a" {
		t.Fatalf("typeahead selected disabled Banana: %q", selectedKey)
	}
	h.Advance(2 * time.Second)
	must(t, h.Press("l"))
	if selectedKey != "d" {
		t.Fatalf("typeahead failed to jump to Lemon: %q", selectedKey)
	}

	// Open and verify RoleHeading, RoleOption Count/Index (4 normal items), and disabled Banana.
	must(t, h.Press("enter"))
	h.Advance(time.Second)
	opts := h.Find("root/food/options")
	if opts == nil || len(opts.Children) != len(items) {
		t.Fatalf("options = %+v", opts)
	}
	if h0 := opts.Children[0]; h0.Role != string(RoleHeading) || h0.Count != nil || h0.Index != nil || slices.Contains(h0.Actions, agent.OpSelect) {
		t.Fatalf("section header semantics = %+v", h0)
	}
	if opt1 := opts.Children[1]; opt1.Role != string(RoleOption) || opt1.Count == nil || *opt1.Count != 4 || opt1.Index == nil || *opt1.Index != 0 {
		t.Fatalf("Apple option semantics = %+v", opt1)
	}
	if dis := opts.Children[2]; dis.Role != string(RoleOption) || !dis.Disabled || slices.Contains(dis.Actions, agent.OpSelect) {
		t.Fatalf("disabled Banana semantics = %+v", dis)
	}
	// Clicking disabled option does not select or close popup.
	must(t, h.Click(opts.Children[2].ID))
	if selectedKey != "d" || h.Find("root/food/options") == nil {
		t.Fatalf("clicking disabled option mutated state: key=%q", selectedKey)
	}

	// Keyboard Home/Down skips headers and disabled Banana (Apple -> Orange).
	must(t, h.Press("home"))
	if active := h.Find(findAX(presentAX(t, h), "root/food/search").ActiveDescendantID); active == nil || active.Label != "Apple" {
		t.Fatalf("Home active = %+v, want Apple", active)
	}
	must(t, h.Press("down"))
	if active := h.Find(findAX(presentAX(t, h), "root/food/search").ActiveDescendantID); active == nil || active.Label != "Orange" {
		t.Fatalf("Down skipped header+disabled failed: active = %+v, want Orange", active)
	}

	// Filtering hides empty section headers ("Fruits" and "EmptyGroup" and "TailEmpty" disappear).
	h.Type("lem")
	opts = h.Find("root/food/options")
	if opts == nil || len(opts.Children) != 2 || opts.Children[0].Label != "Citrus" || opts.Children[1].Label != "Lemon" {
		t.Fatalf("filtered sectioned options = %+v, want [Citrus, Lemon]", opts)
	}
	// Unmatched search shows default Strings.NoMatches, then custom EmptyContent override.
	h.Type("zzz")
	if !slices.Contains(texts(h.Tree()), "No matches") {
		t.Fatalf("missing default NoMatches: %v", texts(h.Tree()))
	}
	update(h, v, func() { customEmpty = true })
	if !slices.Contains(texts(h.Tree()), "Nothing here") {
		t.Fatalf("missing custom EmptyContent: %v", texts(h.Tree()))
	}
	// Reopen without query and select option via Agent OpSelect to verify opaque row ID resolution.
	must(t, h.Press("escape"))
	must(t, h.Press("enter"))
	h.Advance(time.Second)
	c, rev := agentHello(t, h, agent.CapInteract)
	opts = h.Find("root/food/options")
	if opts == nil || len(opts.Children) < 2 {
		t.Fatalf("reopened options missing: %+v", opts)
	}
	if _, err := c.Act(agent.ActParams{Rev: rev, Target: opts.Children[1].ID, Op: agent.OpSelect}); err != nil {
		t.Fatalf("Agent OpSelect on opaque option failed: %v", err)
	}
	if selectedKey != "a" || h.Find("root/food/options") != nil {
		t.Fatalf("Agent OpSelect state: key=%q options=%v", selectedKey, h.Find("root/food/options"))
	}
	noErrors(t, h)
}

func TestSelectAPGKeyboardAndSearchFilter(t *testing.T) {
	t.Run("non-searchable-apg-keys", func(t *testing.T) {
		options := make([]string, 30)
		for i := range options {
			options[i] = fmt.Sprintf("Opt %02d", i)
		}
		selKey := "Opt 02"
		changes := 0
		v := newView(func(*Cx) Element {
			return Div().ID("root").Column().Padding(8).Child(
				Button("before", "Before"),
				SelectStrings("pick", options).SelectedKey(selKey).Width(200).PopupMaxHeight(140).
					OnSelect(func(_ *Cx, key, _ string) {
						selKey = key
						changes++
					}),
				Button("after", "After"),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 480, ManualClock: true, verifyIncremental: true})
		defer h.Close()

		activeLabel := func() string {
			t.Helper()
			ax := findAX(presentAX(t, h), "root/pick")
			if ax == nil || ax.ActiveDescendantID == "" {
				return ""
			}
			n := h.Find(ax.ActiveDescendantID)
			if n == nil {
				return ""
			}
			return n.Label
		}

		// Alt+Down opens without committing.
		h.Focus("root/pick")
		must(t, h.Press("alt-down"))
		if h.Find("root/pick/options") == nil || changes != 0 || activeLabel() != "Opt 02" {
			t.Fatalf("Alt+Down: changes=%d active=%q", changes, activeLabel())
		}
		// PageDown, End, Home, PageUp move highlight without committing.
		must(t, h.Press("pagedown"))
		if activeLabel() != "Opt 06" || changes != 0 {
			t.Fatalf("PageDown: active=%q changes=%d", activeLabel(), changes)
		}
		must(t, h.Press("end"))
		if activeLabel() != "Opt 29" || changes != 0 {
			t.Fatalf("End: active=%q changes=%d", activeLabel(), changes)
		}
		must(t, h.Press("home"))
		if activeLabel() != "Opt 00" || changes != 0 {
			t.Fatalf("Home: active=%q changes=%d", activeLabel(), changes)
		}
		// Space confirms in non-searchable mode and restores trigger focus.
		must(t, h.Press("down"))
		must(t, h.Press("space"))
		if selKey != "Opt 01" || changes != 1 || h.Find("root/pick/options") != nil || h.Focused() != "root/pick" {
			t.Fatalf("Space confirm: key=%q changes=%d focus=%q", selKey, changes, h.Focused())
		}
		// Closed Up opens on previous option without committing; Escape cancels.
		must(t, h.Press("up"))
		if activeLabel() != "Opt 00" || changes != 1 {
			t.Fatalf("closed Up: active=%q changes=%d", activeLabel(), changes)
		}
		must(t, h.Press("escape"))
		if selKey != "Opt 01" || changes != 1 || h.Find("root/pick/options") != nil || h.Focused() != "root/pick" {
			t.Fatalf("Escape cancel: key=%q changes=%d focus=%q", selKey, changes, h.Focused())
		}
		// Tab and Shift+Tab close and advance focus.
		must(t, h.Press("enter"))
		must(t, h.Press("tab"))
		if h.Focused() != "root/after" || h.Find("root/pick/options") != nil {
			t.Fatalf("Tab: focused=%q", h.Focused())
		}
		h.Focus("root/pick")
		must(t, h.Press("enter"))
		must(t, h.Press("shift-tab"))
		if h.Focused() != "root/before" || h.Find("root/pick/options") != nil {
			t.Fatalf("Shift+Tab: focused=%q", h.Focused())
		}
		noErrors(t, h)
	})

	t.Run("custom-match-external-search-and-filter-model", func(t *testing.T) {
		source := NewModel(func(it selectTestItem) string { return it.key },
			selectTestItem{key: "go", label: "Go Lang"},
			selectTestItem{key: "rs", label: "Rust Lang"},
			selectTestItem{key: "py", label: "Python"},
		)
		var qVal Value[string]
		filtered := FilterModel(source, func(at ReadContext, it selectTestItem) bool {
			q := strings.ToLower(qVal.Get(at))
			return q == "" || strings.Contains(strings.ToLower(it.label), q)
		})
		var seenQueries []string
		var externalCalls []string
		useExternal := false
		matchCalls := 0
		v := newView(func(*Cx) Element {
			s := Select("lang", filtered, func(it selectTestItem) string { return it.label }).
				Searchable().Width(200).
				Match(func(it selectTestItem, q string) bool {
					matchCalls++
					return strings.HasPrefix(strings.ToLower(it.label), strings.ToLower(q))
				}).
				OptionContent(func(_ *Cx, it selectTestItem, st OptionState) Element {
					seenQueries = append(seenQueries, st.Query)
					return Text(it.label)
				})
			if useExternal {
				s.OnSearchChange(func(_ *Cx, q string) {
					externalCalls = append(externalCalls, q)
					qVal.Set(q)
				})
			}
			return Div().ID("root").Padding(8).Child(s)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 400, verifyIncremental: true})
		defer h.Close()

		// Built-in custom Match (prefix only: "lang" matches none) + OptionState.Query.
		must(t, h.Click("root/lang"))
		h.Type("ru")
		if opts := h.Find("root/lang/options"); opts == nil || len(opts.Children) != 1 || opts.Children[0].Label != "Rust Lang" {
			t.Fatalf("custom prefix match = %+v", opts)
		}
		if !slices.Contains(seenQueries, "ru") {
			t.Fatalf("OptionState.Query missing 'ru': %v", seenQueries)
		}
		must(t, h.Press("escape"))

		// External OnSearchChange mode disables built-in Match and drives FilterModel.
		update(h, v, func() { useExternal = true })
		must(t, h.Click("root/lang"))
		matchBefore := matchCalls
		h.Type("lang")
		if matchCalls != matchBefore {
			t.Fatalf("external OnSearchChange still invoked built-in Match (%d -> %d)", matchBefore, matchCalls)
		}
		if opts := h.Find("root/lang/options"); opts == nil || len(opts.Children) != 2 {
			t.Fatalf("FilterModel external search options = %+v, want 2 ('Go Lang', 'Rust Lang')", opts)
		}
		if len(externalCalls) == 0 || externalCalls[len(externalCalls)-1] != "lang" {
			t.Fatalf("externalCalls = %v", externalCalls)
		}
		noErrors(t, h)
	})
}

func TestSelectExtrasClearableAndAgent(t *testing.T) {
	t.Run("clearable-open-exempt-from-suppress-and-extras", func(t *testing.T) {
		items := []selectTestItem{
			{key: "a", label: "Alpha", tags: []string{"t1"}},
			{key: "b", label: "Beta", tags: []string{"t2"}},
		}
		selKey := "a"
		clears := 0
		v := newView(func(*Cx) Element {
			return Div().ID("root").Padding(8).Child(
				Select("pick", Slice(items, func(it selectTestItem) string { return it.key }), func(it selectTestItem) string { return it.label }).
					SelectedKey(selKey).
					Placeholder("Choose one").
					Clearable(true).
					PopupMinWidth(320).
					EstimatedRowHeight(36).
					Loading(true).
					Width(160).
					OnSelect(func(_ *Cx, key string, _ selectTestItem) {
						selKey = key
						if key == "" {
							clears++
						}
					}),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 480, Height: 400, verifyIncremental: true})
		defer h.Close()

		// Open popup, verify PopupMinWidth and click Clear button without suppressPress swallowing it.
		must(t, h.Click("root/pick"))
		if opts := h.Find("root/pick/options"); opts == nil || opts.Bounds[2] < 318 {
			t.Fatalf("PopupMinWidth not applied: %+v", opts)
		}
		must(t, h.Click("root/pick/clear"))
		if selKey != "" || clears != 1 || h.Find("root/pick/options") != nil {
			t.Fatalf("open clear button failed: key=%q clears=%d options=%v", selKey, clears, h.Find("root/pick/options"))
		}
		if h.Find("root/pick").Placeholder != "Choose one" || h.Find("root/pick").Value != "" {
			t.Fatalf("placeholder missing after clear: value=%q placeholder=%q", h.Find("root/pick").Value, h.Find("root/pick").Placeholder)
		}
		noErrors(t, h)
	})

	t.Run("agent-set-value-and-options-cap", func(t *testing.T) {
		items200 := makeSelectTestItems(200)
		items201 := makeSelectTestItems(201)
		selKey := "k0"
		clears := 0
		clearable := false
		use201 := false
		withHeader := false
		v := newView(func(*Cx) Element {
			list := items200
			if use201 {
				list = items201
			}
			el := Select("pick", Slice(list, func(it selectTestItem) string { return it.key }), func(it selectTestItem) string { return it.label }).
				SelectedKey(selKey).
				Clearable(clearable).
				OptionDisabled(func(it selectTestItem, _ int) bool { return it.key == "k1" }).
				OnSelect(func(_ *Cx, key string, _ selectTestItem) {
					selKey = key
					if key == "" {
						clears++
					}
				})
			if withHeader {
				el.Sections(func(_ selectTestItem, i int) bool { return i == 0 })
			}
			return Div().ID("root").Padding(8).Child(el)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 400, verifyIncremental: true})
		defer h.Close()
		if got := len(h.Find("root/pick").Options); got != 200 {
			t.Fatalf("200 items Options len = %d, want 200", got)
		}
		// Sectioned: 199 normal items + 1 header fits within cap.
		update(h, v, func() { withHeader = true })
		if got := len(h.Find("root/pick").Options); got != 199 {
			t.Fatalf("sectioned 199 options len = %d, want 199", got)
		}
		update(h, v, func() { withHeader = false; use201 = true })
		if got := h.Find("root/pick").Options; got != nil {
			t.Fatalf("201 items Options len = %d, want nil", len(got))
		}
		c, rev := agentHello(t, h, agent.CapMutate)
		// Exact key works even when Options is truncated (> 200).
		_, err := c.Act(agent.ActParams{Rev: rev, Target: "root/pick", Op: agent.OpSetValue, Value: json.RawMessage(`"k199"`)})
		must(t, err)
		if selKey != "k199" {
			t.Fatalf("set_value by key failed: %q", selKey)
		}
		rev = h.Rev()
		// Exact label works beyond 200.
		_, err = c.Act(agent.ActParams{Rev: rev, Target: "root/pick", Op: agent.OpSetValue, Value: json.RawMessage(`"Item 0200"`)})
		must(t, err)
		if selKey != "k200" {
			t.Fatalf("set_value by label failed: %q", selKey)
		}
		rev = h.Rev()
		// Disabled option returns ErrDisabled.
		if _, err := c.Act(agent.ActParams{Rev: rev, Target: "root/pick", Op: agent.OpSetValue, Value: json.RawMessage(`"k1"`)}); agent.ErrorCode(err) != agent.ErrDisabled {
			t.Fatalf("disabled set_value err = %v, want ErrDisabled", err)
		}
		// Empty string rejects when Clearable(false), clears when Clearable(true).
		if _, err := c.Act(agent.ActParams{Rev: rev, Target: "root/pick", Op: agent.OpSetValue, Value: json.RawMessage(`""`)}); agent.ErrorCode(err) != agent.ErrBadRequest {
			t.Fatalf("non-clearable empty set_value err = %v, want ErrBadRequest", err)
		}
		update(h, v, func() { clearable = true })
		rev = h.Rev()
		_, err = c.Act(agent.ActParams{Rev: rev, Target: "root/pick", Op: agent.OpSetValue, Value: json.RawMessage(`""`)})
		must(t, err)
		if selKey != "" || clears != 1 {
			t.Fatalf("clearable empty set_value: key=%q clears=%d", selKey, clears)
		}
		// Idempotent second clear does not invoke OnSelect again.
		rev = h.Rev()
		_, err = c.Act(agent.ActParams{Rev: rev, Target: "root/pick", Op: agent.OpSetValue, Value: json.RawMessage(`""`)})
		must(t, err)
		if clears != 1 {
			t.Fatalf("idempotent clear fired OnSelect twice: %d", clears)
		}
		noErrors(t, h)
	})

	t.Run("zero-extra-alloc-and-struct-sizes", func(t *testing.T) {
		el := SelectStrings("s", []string{"A"})
		if el.extra != nil {
			t.Fatal("default SelectStrings allocated selectExtra")
		}
		if unsafe.Sizeof(uintptr(0)) == 8 && !frameMetricsEnabled {
			if got := unsafe.Sizeof(SelectElement[string]{}); got > 600 {
				t.Fatalf("SelectElement[string] size = %d, want <= 600", got)
			}
			if got := unsafe.Sizeof(listSpec{}); got != 240 {
				t.Fatalf("listSpec size = %d, want 240", got)
			}
		}
	})

	t.Run("observable-model-reactivity-and-on-dismiss-recheck", func(t *testing.T) {
		items := makeSelectTestItems(250) // > 200 so closed state only tracks len + selectedKey
		model := NewModel(func(it selectTestItem) string { return it.key }, items...)
		selKey := "k5"
		renders := 0
		var trigRef Ref
		showPop := false
		v := newView(func(cx *Cx) Element {
			if !cx.w.verifying() && !cx.w.rechecking {
				renders++
			}
			root := Div().ID("root").Padding(8).Child(
				Button("pop-trig", "Pop").Ref(&trigRef),
				Select("big", model, func(it selectTestItem) string { return it.label }).
					SelectedKey(selKey).Width(200).
					OnSelect(func(_ *Cx, key string, _ selectTestItem) { selKey = key }),
			)
			if showPop {
				root.Child(Popover("pop").Label("Info").Trigger(&trigRef).
					OnDismiss(func(*Cx) {
						showPop = false
						// Mutate model during OnDismiss to verify live re-check cancels OpSetValue.
						if idx := model.IndexOf("k10"); idx >= 0 {
							model.Remove(idx, 1)
						}
					}).Content(Text("hi")))
			}
			return root
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 400})
		defer h.Close()

		// Updating an unrelated row while closed (> 200 items) does not rerender the view.
		before := renders
		h.do(func() { model.Set(20, selectTestItem{key: "k20", label: "Changed 20"}) })
		h.Settle()
		if renders != before {
			t.Fatalf("closed 250-item Select rerendered on unrelated row update: %d -> %d", before, renders)
		}
		// Updating the selected row rerenders and refreshes semantic Value.
		h.do(func() { model.Set(5, selectTestItem{key: "k5", label: "Renamed 5"}) })
		h.Settle()
		if got := h.Find("root/big").Value; got != "Renamed 5" {
			t.Fatalf("selected row update not reflected: value=%q", got)
		}
		// Removing the target row inside OnDismiss cancels Agent OpSetValue with ErrNotFound.
		update(h, v, func() { showPop = true })
		c, rev := agentHello(t, h, agent.CapMutate)
		if _, err := c.Act(agent.ActParams{Rev: rev, Target: "root/big", Op: agent.OpSetValue, Value: json.RawMessage(`"k10"`)}); agent.ErrorCode(err) != agent.ErrNotFound {
			t.Fatalf("OnDismiss removed target OpSetValue err = %v, want ErrNotFound", err)
		}
		if selKey != "k5" {
			t.Fatalf("canceled OpSetValue mutated selKey to %q", selKey)
		}
		noErrors(t, h)
	})
}

type uncomparableObservableModel struct {
	notifier *ModelNotifier
	items    []selectTestItem // slice field makes the struct uncomparable at runtime
}

func (m uncomparableObservableModel) Len() int                      { return len(m.items) }
func (m uncomparableObservableModel) Key(i int) string              { return m.items[i].key }
func (m uncomparableObservableModel) Item(i int) selectTestItem     { return m.items[i] }
func (m uncomparableObservableModel) modelNotifier() *ModelNotifier { return m.notifier }

type selectReversedModel struct {
	*Model[selectTestItem]
}

func (m selectReversedModel) Key(i int) string {
	return m.Model.Key(m.Model.Len() - 1 - i)
}

func (m selectReversedModel) Item(i int) selectTestItem {
	return m.Model.Item(m.Model.Len() - 1 - i)
}

type selectPrefixedModel struct {
	*Model[selectTestItem]
	prefix selectTestItem
}

func (m selectPrefixedModel) Len() int { return m.Model.Len() + 1 }

func (m selectPrefixedModel) Key(i int) string {
	if i == 0 {
		return m.prefix.key
	}
	return m.Model.Key(i - 1)
}

func (m selectPrefixedModel) Item(i int) selectTestItem {
	if i == 0 {
		return m.prefix
	}
	return m.Model.Item(i - 1)
}

func TestSelectArchitectureRegressions(t *testing.T) {
	t.Run("dynamic-disabled-returns-err-disabled", func(t *testing.T) {
		items := []selectTestItem{
			{key: "a", label: "Alpha"},
			{key: "b", label: "Beta"},
		}
		model := NewModel(func(it selectTestItem) string { return it.key }, items...)
		dynDisabled := false
		selKey := "a"
		v := newView(func(*Cx) Element {
			return Div().ID("root").Padding(8).Child(
				Select("pick", model, func(it selectTestItem) string { return it.label }).
					SelectedKey(selKey).
					Width(200).
					OptionDisabled(func(it selectTestItem, _ int) bool { return dynDisabled && it.key == "b" }).
					OnSelect(func(_ *Cx, key string, _ selectTestItem) { selKey = key }),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 400, verifyIncremental: true})
		defer h.Close()
		must(t, h.Click("root/pick"))
		opts := h.Find("root/pick/options")
		if opts == nil || len(opts.Children) != 2 {
			t.Fatalf("options = %+v", opts)
		}
		betaID := opts.Children[1].ID
		// Flip disabled dynamically without rebuilding the presented frame.
		dynDisabled = true
		c, rev := agentHello(t, h, agent.CapInteract)
		if _, err := c.Act(agent.ActParams{Rev: rev, Target: betaID, Op: agent.OpSelect}); agent.ErrorCode(err) != agent.ErrDisabled {
			t.Fatalf("OpSelect dynamic disabled err = %v, want ErrDisabled", err)
		}
		if _, err := c.Act(agent.ActParams{Rev: rev, Target: betaID, Op: agent.OpActivate}); agent.ErrorCode(err) != agent.ErrDisabled {
			t.Fatalf("OpActivate dynamic disabled err = %v, want ErrDisabled", err)
		}
		if selKey != "a" || h.Find("root/pick/options") == nil {
			t.Fatalf("disabled action mutated state: selKey=%q", selKey)
		}
		noErrors(t, h)
	})

	t.Run("filtered-backing-removal-returns-not-found", func(t *testing.T) {
		model := NewModel(func(it selectTestItem) string { return it.key },
			selectTestItem{key: "a", label: "Alpha"},
			selectTestItem{key: "b", label: "Beta"},
			selectTestItem{key: "c", label: "Gamma"},
		)
		selKey := "a"
		v := newView(func(*Cx) Element {
			return Div().ID("root").Padding(8).Child(
				Select("pick", model, func(it selectTestItem) string { return it.label }).
					SelectedKey(selKey).
					Searchable().
					Width(200).
					OnSelect(func(_ *Cx, key string, _ selectTestItem) { selKey = key }),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 400, verifyIncremental: true})
		defer h.Close()
		must(t, h.Click("root/pick"))
		h.Type("be")
		opts := h.Find("root/pick/options")
		if opts == nil || len(opts.Children) != 1 {
			t.Fatalf("filtered options = %+v", opts)
		}
		betaID := opts.Children[0].ID
		// Remove backing item directly before the frame rebuilds.
		h.do(func() { model.Remove(1, 1) })
		c, rev := agentHello(t, h, agent.CapInteract)
		if _, err := c.Act(agent.ActParams{Rev: rev, Target: betaID, Op: agent.OpSelect}); agent.ErrorCode(err) != agent.ErrNotFound {
			t.Fatalf("OpSelect removed filtered row err = %v, want ErrNotFound", err)
		}
		if _, err := c.Act(agent.ActParams{Rev: rev, Target: betaID, Op: agent.OpActivate}); agent.ErrorCode(err) != agent.ErrNotFound {
			t.Fatalf("OpActivate removed filtered row err = %v, want ErrNotFound", err)
		}
		if selKey != "a" {
			t.Fatalf("removed filtered row mutated selKey=%q", selKey)
		}
		noErrors(t, h)
	})

	t.Run("reselect-active-option-closes-without-onselect", func(t *testing.T) {
		selKey := "Alpha"
		calls := 0
		v := newView(func(*Cx) Element {
			return Div().ID("root").Padding(8).Child(
				SelectStrings("pick", []string{"Alpha", "Beta"}).
					SelectedKey(selKey).
					Width(200).
					OnSelect(func(_ *Cx, key, _ string) {
						selKey = key
						calls++
					}),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 400, verifyIncremental: true})
		defer h.Close()

		// Pointer click on already-selected option closes without firing OnSelect.
		must(t, h.Click("root/pick"))
		alphaID := h.Find("root/pick/options").Children[0].ID
		must(t, h.Click(alphaID))
		if h.Find("root/pick/options") != nil || calls != 0 {
			t.Fatalf("click reselect: open=%v calls=%d", h.Find("root/pick/options") != nil, calls)
		}

		// Agent OpSelect on already-selected option closes without firing OnSelect.
		must(t, h.Click("root/pick"))
		alphaID = h.Find("root/pick/options").Children[0].ID
		c, rev := agentHello(t, h, agent.CapInteract)
		if _, err := c.Act(agent.ActParams{Rev: rev, Target: alphaID, Op: agent.OpSelect}); err != nil {
			t.Fatalf("Agent reselect err = %v", err)
		}
		if h.Find("root/pick/options") != nil || calls != 0 {
			t.Fatalf("agent reselect: open=%v calls=%d", h.Find("root/pick/options") != nil, calls)
		}

		// Accessibility select action closes without firing OnSelect.
		must(t, h.Click("root/pick"))
		alphaID = h.Find("root/pick/options").Children[0].ID
		h.do(func() {
			if n := h.w.presented.byID.get(alphaID); n != nil {
				h.w.selectFromAX(n, true)
			}
		})
		h.Settle()
		if h.Find("root/pick/options") != nil || calls != 0 {
			t.Fatalf("AX reselect: open=%v calls=%d", h.Find("root/pick/options") != nil, calls)
		}
		noErrors(t, h)
	})

	t.Run("onsearchchange-clear-still-fires-onselect-with-captured-item", func(t *testing.T) {
		model := NewModel(func(it selectTestItem) string { return it.key },
			selectTestItem{key: "go", label: "Go Lang"},
			selectTestItem{key: "rs", label: "Rust Lang"},
		)
		var pickedKey, pickedLabel string
		v := newView(func(*Cx) Element {
			return Div().ID("root").Padding(8).Child(
				Select("lang", model, func(it selectTestItem) string { return it.label }).
					Searchable().Width(200).
					OnSearchChange(func(_ *Cx, q string) {
						if q == "" {
							// Synchronously clear the external model when search resets on close.
							model.Clear()
						}
					}).
					OnSelect(func(_ *Cx, key string, it selectTestItem) {
						pickedKey = key
						pickedLabel = it.label
					}),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 400})
		defer h.Close()
		must(t, h.Click("root/lang"))
		h.Type("rs")
		opts := h.Find("root/lang/options")
		if opts == nil || len(opts.Children) < 2 {
			t.Fatalf("options = %+v", opts)
		}
		must(t, h.Click(opts.Children[1].ID))
		if pickedKey != "rs" || pickedLabel != "Rust Lang" {
			t.Fatalf("captured item lost after OnSearchChange reset: key=%q label=%q", pickedKey, pickedLabel)
		}
		noErrors(t, h)
	})

	t.Run("searchable-escape-vs-outside-click-focus-visible", func(t *testing.T) {
		v := newView(func(*Cx) Element {
			return Div().ID("root").Row().Gap(24).Padding(8).Child(
				SelectStrings("lang", []string{"Go", "Rust"}).Searchable().Width(180),
				Div().ID("outside").Width(120).Height(40),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 400, verifyIncremental: true})
		defer h.Close()

		// Escape preserves focusVisible == true on the trigger.
		must(t, h.Click("root/lang"))
		must(t, h.Press("escape"))
		if h.Focused() != "root/lang" || !h.w.focusVisible {
			t.Fatalf("Escape close: focus=%q focusVisible=%v", h.Focused(), h.w.focusVisible)
		}

		// Outside pointer dismiss does not fabricate focusVisible.
		must(t, h.Click("root/lang"))
		must(t, h.Click("root/outside"))
		if h.w.focusVisible {
			t.Fatalf("outside click fabricated focusVisible=true on focus=%q", h.Focused())
		}
		noErrors(t, h)
	})

	t.Run("parent-disabled-collapses-and-resets-search-post-commit", func(t *testing.T) {
		source := NewModel(func(it selectTestItem) string { return it.key },
			selectTestItem{key: "go", label: "Go"},
			selectTestItem{key: "rs", label: "Rust"},
		)
		var qVal Value[string]
		filtered := FilterModel(source, func(at ReadContext, it selectTestItem) bool {
			q := strings.ToLower(qVal.Get(at))
			return q == "" || strings.Contains(strings.ToLower(it.label), q)
		})
		parentDisabled := false
		inRender := false
		syncCallDuringBuild := false
		var resetCalls []string
		v := newView(func(*Cx) Element {
			inRender = true
			defer func() { inRender = false }()
			return Div().ID("root").Padding(8).Disabled(parentDisabled).Child(
				Select("lang", filtered, func(it selectTestItem) string { return it.label }).
					Searchable().Width(200).
					OnSearchChange(func(_ *Cx, q string) {
						if inRender {
							syncCallDuringBuild = true
						}
						resetCalls = append(resetCalls, q)
						qVal.Set(q)
					}),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 400, verifyIncremental: true})
		defer h.Close()
		must(t, h.Click("root/lang"))
		h.Type("g")
		resetCalls = nil
		update(h, v, func() { parentDisabled = true })
		if h.Find("root/lang/options") != nil {
			t.Fatal("parent disable did not close popup")
		}
		if syncCallDuringBuild {
			t.Fatal("OnSearchChange ran synchronously during build")
		}
		if !slices.Equal(resetCalls, []string{""}) {
			t.Fatalf("post-commit OnSearchChange calls = %v, want [\"\"]", resetCalls)
		}
		// Re-enabling must see the full model and an empty search box in sync.
		update(h, v, func() { parentDisabled = false })
		must(t, h.Click("root/lang"))
		if search := h.Find("root/lang/search"); search == nil || search.Value != "" {
			t.Fatalf("search box after re-enable = %+v, want empty value", search)
		}
		if opts := h.Find("root/lang/options"); opts == nil || len(opts.Children) != 2 {
			t.Fatalf("options after re-enable = %+v, want 2 unfiltered items", opts)
		}
		noErrors(t, h)
	})

	t.Run("parent-disabled-plain-field-rebuilds-after-post-commit-reset", func(t *testing.T) {
		type plainState struct {
			query    string
			disabled bool
		}
		state := &plainState{}
		v := newView(func(*Cx) Element {
			return Div().ID("root").Column().Padding(8).Child(
				Text("q="+state.query).ID("status"),
				Div().Disabled(state.disabled).Child(
					SelectStrings("lang", []string{"Go", "Rust"}).
						Searchable().Width(200).
						OnSearchChange(func(_ *Cx, q string) {
							// Plain struct field mutation with no manual Notify/MarkDirty.
							state.query = q
						}),
				),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 400, verifyIncremental: true})
		defer h.Close()
		must(t, h.Click("root/lang"))
		h.Type("g")
		if state.query != "g" || !slices.Contains(texts(h.Tree()), "q=g") {
			t.Fatalf("before disable: query=%q texts=%v", state.query, texts(h.Tree()))
		}
		update(h, v, func() { state.disabled = true })
		if state.query != "" || !slices.Contains(texts(h.Tree()), "q=") || slices.Contains(texts(h.Tree()), "q=g") {
			t.Fatalf("after disable without manual Notify: query=%q texts=%v", state.query, texts(h.Tree()))
		}
		noErrors(t, h)
	})

	t.Run("set-value-selects-filtered-out-item-and-closes", func(t *testing.T) {
		selKey := "go"
		v := newView(func(*Cx) Element {
			return Div().ID("root").Padding(8).Child(
				SelectStrings("lang", []string{"go", "rust", "python"}).
					SelectedKey(selKey).Searchable().Width(200).
					OnSelect(func(cx *Cx, key, _ string) {
						selKey = key
						cx.Notify()
					}),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 400, verifyIncremental: true})
		defer h.Close()
		must(t, h.Click("root/lang"))
		h.Type("go")
		if opts := h.Find("root/lang/options"); opts == nil || len(opts.Children) != 1 || opts.Children[0].Label != "go" {
			t.Fatalf("filtered options = %+v, want [go]", opts)
		}
		c, rev := agentHello(t, h, agent.CapMutate)
		if _, err := c.Act(agent.ActParams{Rev: rev, Target: "root/lang", Op: agent.OpSetValue, Value: json.RawMessage(`"python"`)}); err != nil {
			t.Fatalf("trigger OpSetValue for filtered-out valid item failed: %v", err)
		}
		if selKey != "python" || h.Find("root/lang/options") != nil {
			t.Fatalf("trigger OpSetValue state: key=%q open=%v", selKey, h.Find("root/lang/options") != nil)
		}
		noErrors(t, h)
	})

	t.Run("same-frame-down-down-and-down-enter", func(t *testing.T) {
		selKey := "Opt 0"
		v := newView(func(*Cx) Element {
			return Div().ID("root").Padding(8).Child(
				SelectStrings("pick", []string{"Opt 0", "Opt 1", "Opt 2", "Opt 3"}).
					SelectedKey(selKey).Width(200).
					OnSelect(func(cx *Cx, key, _ string) {
						selKey = key
						cx.Notify()
					}),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 400})
		defer h.Close()
		must(t, h.Click("root/pick"))
		h.do(func() {
			n := h.w.presented.byID.get("root/pick")
			cx := h.w.nodeContext(n)
			n.onKeyDown(cx, KeyEvent{Key: KeyDown})
			n.onKeyDown(cx, KeyEvent{Key: KeyDown})
			n.onKeyDown(cx, KeyEvent{Key: KeyEnter})
		})
		h.Settle()
		if selKey != "Opt 2" {
			t.Fatalf("same-frame Down+Down+Enter selected %q, want Opt 2", selKey)
		}
		noErrors(t, h)
	})

	t.Run("open-shift-letter-typeahead-and-shift-down-ignored", func(t *testing.T) {
		selKey := "alpha"
		v := newView(func(*Cx) Element {
			return Div().ID("root").Padding(8).Child(
				SelectStrings("pick", []string{"alpha", "beta", "gamma"}).
					SelectedKey(selKey).Width(200).
					OnSelect(func(cx *Cx, key, _ string) {
						selKey = key
						cx.Notify()
					}),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 400, verifyIncremental: true})
		defer h.Close()
		h.Focus("root/pick")
		must(t, h.Press("enter"))
		// Shift+Down must not move active highlight.
		must(t, h.Press("shift-down"))
		if active := h.Find(findAX(presentAX(t, h), "root/pick").ActiveDescendantID); active == nil || active.Label != "alpha" {
			t.Fatalf("Shift+Down moved active highlight: %+v", active)
		}
		// Shift+G typeahead jumps highlight to "gamma".
		must(t, h.Press("shift-g"))
		if active := h.Find(findAX(presentAX(t, h), "root/pick").ActiveDescendantID); active == nil || active.Label != "gamma" {
			t.Fatalf("Shift+G typeahead active = %+v, want gamma", active)
		}
		noErrors(t, h)
	})

	t.Run("filtered-sectioned-variable-height-cache-isolation", func(t *testing.T) {
		var items []selectTestItem
		for g := range 4 {
			items = append(items, selectTestItem{key: fmt.Sprintf("h%d", g), label: fmt.Sprintf("Group %d", g), section: true})
			for i := range 20 {
				items = append(items, selectTestItem{key: fmt.Sprintf("k%d_%d", g, i), label: fmt.Sprintf("Item g%d-%02d", g, i)})
			}
		}
		model := NewModel(func(it selectTestItem) string { return it.key }, items...)
		v := newView(func(*Cx) Element {
			return Div().ID("root").Padding(8).Child(
				Select("pick", model, func(it selectTestItem) string { return it.label }).
					Searchable().Width(240).PopupMaxHeight(140).EstimatedRowHeight(28).
					Sections(func(it selectTestItem, _ int) bool { return it.section }),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 400, verifyIncremental: true})
		defer h.Close()

		// Unfiltered open populates popupSectionCache.
		must(t, h.Click("root/pick"))
		h.do(func() {
			n := h.w.presented.byID.get("root/pick/options")
			if n == nil || n.list == nil || n.list.popup == nil || n.list.popup.sectionCache == nil || !n.list.popup.sectionCache.valid {
				t.Fatalf("unfiltered sectioned popup missing valid sectionCache")
			}
		})

		// Filtered open isolates sectionCache (nil) and keeps stable snapshot identity across scroll.
		h.Type("g1")
		var src1 any
		var scan1 uint32
		h.do(func() {
			n := h.w.presented.byID.get("root/pick/options")
			if n == nil || n.list == nil || n.list.popup == nil || n.list.popup.sectionCache != nil {
				t.Fatalf("filtered popup should not attach unfiltered sectionCache")
			}
			st := h.w.states["root/pick/options"]
			src1, scan1 = st.rows.src, st.rows.scan
		})
		must(t, h.Scroll("root/pick/options", 120))
		h.do(func() {
			st := h.w.states["root/pick/options"]
			if st.rows.src != src1 || st.rows.scan != scan1 {
				t.Fatalf("same-query scroll triggered remap: scan %d -> %d", scan1, st.rows.scan)
			}
		})

		// Switching query replaces snapshot pointer so rowHeights remaps cleanly without stale cache.
		must(t, h.Press("backspace"))
		h.Type("2")
		h.do(func() {
			st := h.w.states["root/pick/options"]
			if st.rows.src == src1 {
				t.Fatalf("query change reused previous snapshot pointer")
			}
		})
		must(t, h.Scroll("root/pick/options", -1000))
		opts := h.Find("root/pick/options")
		if opts == nil || len(opts.Children) == 0 || opts.Children[0].Label != "Group 2" {
			var labels []string
			if opts != nil {
				for _, c := range opts.Children {
					labels = append(labels, c.Label)
				}
			}
			t.Fatalf("query g2 options labels = %v, want Group 2 header first", labels)
		}
		for _, c := range opts.Children {
			if strings.Contains(c.Label, "g1-") {
				t.Fatalf("query g2 leaked stale Group 1 row: %q", c.Label)
			}
		}
		noErrors(t, h)
	})

	t.Run("custom-row-outer-hover-and-highlight-no-double-bg", func(t *testing.T) {
		v := newView(func(*Cx) Element {
			return Div().ID("root").Padding(8).Child(
				SelectStrings("pick", []string{"Alpha", "Beta", "Gamma"}).
					SelectedKey("Beta").Width(200).
					OptionContent(func(_ *Cx, s string, _ OptionState) Element {
						return Text(s)
					}),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 400, verifyIncremental: true})
		defer h.Close()
		must(t, h.Click("root/pick"))
		h.do(func() {
			opts := h.w.presented.byID.get("root/pick/options")
			content := opts.children[0]
			if len(content.children) != 3 {
				t.Fatalf("want 3 option rows, got %d", len(content.children))
			}
			// Alpha (unselected, unhighlighted) and Gamma (unselected, unhighlighted) have outer nodeHoverStyle.
			// Beta (selected and initial active highlight) has outer SurfaceHover background and inner has no background.
			alpha, beta, gamma := content.children[0], content.children[1], content.children[2]
			if !alpha.hoverStyle() || !gamma.hoverStyle() {
				t.Fatalf("unhighlighted rows missing nodeHoverStyle: alpha=%v gamma=%v", alpha.hoverStyle(), gamma.hoverStyle())
			}
			if beta.style.bg != h.w.app.theme.SurfaceHover {
				t.Fatalf("highlighted row bg=%v, want SurfaceHover=%v", beta.style.bg, h.w.app.theme.SurfaceHover)
			}
			if len(beta.children) > 0 && beta.children[0].style.bg.A != 0 {
				t.Fatalf("inner option content duplicated background: %v", beta.children[0].style.bg)
			}
		})
		// Move active highlight to Alpha so selected Beta becomes unhighlighted; Beta must gain nodeHoverStyle.
		must(t, h.Press("up"))
		h.do(func() {
			opts := h.w.presented.byID.get("root/pick/options")
			beta := opts.children[0].children[1]
			if !beta.hoverStyle() {
				t.Fatalf("selected unhighlighted row missing nodeHoverStyle")
			}
		})
		noErrors(t, h)
	})

	t.Run("nil-and-empty-models-safe", func(t *testing.T) {
		v := newView(func(*Cx) Element {
			return Div().ID("root").Column().Gap(8).Padding(8).Child(
				SelectStrings("empty-str", nil).Searchable().Clearable(true).Width(180),
				Select[string]("nil-model", nil, nil).Searchable().Clearable(true).Width(180),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 400, verifyIncremental: true})
		defer h.Close()
		for _, id := range []string{"root/empty-str", "root/nil-model"} {
			must(t, h.Click(id))
			opts := h.Find(id + "/options")
			if opts == nil || opts.Role != string(RoleListBox) {
				t.Fatalf("%s empty options node = %+v, want RoleListBox", id, opts)
			}
			must(t, h.Press("down"))
			must(t, h.Press("enter"))
			must(t, h.Press("escape"))
			c, rev := agentHello(t, h, agent.CapMutate)
			if _, err := c.Act(agent.ActParams{Rev: rev, Target: id, Op: agent.OpSetValue, Value: json.RawMessage(`""`)}); err != nil {
				t.Fatalf("%s clearable empty set_value failed: %v", id, err)
			}
		}
		noErrors(t, h)
	})

	t.Run("uncomparable-value-observable-model-filter", func(t *testing.T) {
		var notifier ModelNotifier
		model := uncomparableObservableModel{
			notifier: &notifier,
			items: []selectTestItem{
				{key: "go", label: "Go Lang"},
				{key: "rs", label: "Rust Lang"},
				{key: "py", label: "Python"},
			},
		}
		v := newView(func(*Cx) Element {
			return Div().ID("root").Padding(8).Child(
				Select("lang", model, func(it selectTestItem) string { return it.label }).
					Searchable().Width(200),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 400})
		defer h.Close()
		must(t, h.Click("root/lang"))
		h.Type("la")
		must(t, h.Press("down"))
		if opts := h.Find("root/lang/options"); opts == nil || len(opts.Children) != 2 {
			t.Fatalf("filtered uncomparable model options = %+v, want 2", opts)
		}
		// Re-render with the same notifier version hits snapshotOwner cache without comparing model values.
		update(h, v, func() {})
		if opts := h.Find("root/lang/options"); opts == nil || len(opts.Children) != 2 {
			t.Fatalf("re-rendered uncomparable model options = %+v, want 2", opts)
		}
		noErrors(t, h)
	})

	t.Run("wrapped-models-reversed-and-prefixed", func(t *testing.T) {
		base := NewModel(func(it selectTestItem) string { return it.key },
			selectTestItem{key: "a", label: "Alpha"},
			selectTestItem{key: "b", label: "Beta"},
			selectTestItem{key: "c", label: "Gamma"},
		)
		revModel := selectReversedModel{Model: base}
		prefModel := selectPrefixedModel{Model: base, prefix: selectTestItem{key: "all", label: "All Items"}}
		revKey, prefKey := "c", "all"
		v := newView(func(*Cx) Element {
			return Div().ID("root").Column().Gap(8).Padding(8).Child(
				Select("rev", revModel, func(it selectTestItem) string { return it.label }).
					SelectedKey(revKey).Width(200).
					OnSelect(func(cx *Cx, key string, _ selectTestItem) { revKey = key; cx.Notify() }),
				Select("pref", prefModel, func(it selectTestItem) string { return it.label }).
					SelectedKey(prefKey).Width(200).
					OnSelect(func(cx *Cx, key string, _ selectTestItem) { prefKey = key; cx.Notify() }),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 400, verifyIncremental: true})
		defer h.Close()
		if got := h.Find("root/rev").Value; got != "Gamma" {
			t.Fatalf("reversed initial value = %q, want Gamma", got)
		}
		if got := h.Find("root/pref").Value; got != "All Items" {
			t.Fatalf("prefixed initial value = %q, want All Items", got)
		}
		must(t, h.Click("root/rev"))
		revOpts := h.Find("root/rev/options")
		if revOpts == nil || len(revOpts.Children) != 3 || revOpts.Children[0].Label != "Gamma" || revOpts.Children[2].Label != "Alpha" {
			t.Fatalf("reversed options = %+v", revOpts)
		}
		must(t, h.Click(revOpts.Children[2].ID))
		if revKey != "a" || h.Find("root/rev").Value != "Alpha" {
			t.Fatalf("reversed click selected key=%q value=%q", revKey, h.Find("root/rev").Value)
		}
		c, rev := agentHello(t, h, agent.CapMutate)
		if _, err := c.Act(agent.ActParams{Rev: rev, Target: "root/pref", Op: agent.OpSetValue, Value: json.RawMessage(`"b"`)}); err != nil {
			t.Fatalf("prefixed set_value failed: %v", err)
		}
		if prefKey != "b" || h.Find("root/pref").Value != "Beta" {
			t.Fatalf("prefixed set_value key=%q value=%q", prefKey, h.Find("root/pref").Value)
		}
		noErrors(t, h)
	})

	t.Run("dynamic-closure-switch-invalidates-caches", func(t *testing.T) {
		model := NewModel(func(it selectTestItem) string { return it.key },
			selectTestItem{key: "h0", label: "Group A"},
			selectTestItem{key: "a1", label: "Apple"},
			selectTestItem{key: "h1", label: "Group B"},
			selectTestItem{key: "b1", label: "Apricot"},
		)
		mode := 0
		prefixMatch := false
		upperLabel := false
		v := newView(func(*Cx) Element {
			sel := Select("dyn", model, func(it selectTestItem) string {
				if upperLabel {
					return strings.ToUpper(it.label)
				}
				return it.label
			}).Searchable().Width(220)
			if mode == 0 {
				sel.Sections(func(_ selectTestItem, i int) bool { return i == 0 })
			} else {
				sel.Sections(func(_ selectTestItem, i int) bool { return i == 0 || i == 2 })
			}
			if prefixMatch {
				sel.Match(func(it selectTestItem, q string) bool {
					return strings.HasPrefix(strings.ToLower(it.label), "ap") && strings.Contains(strings.ToLower(it.label), strings.ToLower(q))
				})
			}
			return Div().ID("root").Padding(8).Child(sel)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 400, verifyIncremental: true})
		defer h.Close()
		must(t, h.Click("root/dyn"))
		// Switch Sections closure without changing model version; every RoleOption must satisfy Index < Count.
		update(h, v, func() { mode = 1 })
		opts := h.Find("root/dyn/options")
		if opts == nil || len(opts.Children) != 4 {
			t.Fatalf("sectioned options = %+v", opts)
		}
		for _, ch := range opts.Children {
			if ch.Role == string(RoleOption) {
				if ch.Index == nil || ch.Count == nil || *ch.Index >= *ch.Count || *ch.Count != 2 {
					t.Fatalf("bad ARIA Index/Count after Sections closure switch: %+v", ch)
				}
				if len(ch.Children) != 0 {
					t.Fatalf("default RoleOption emitted redundant child nodes: %+v", ch.Children)
				}
			} else if ch.Role == string(RoleHeading) && len(ch.Children) != 0 {
				t.Fatalf("section RoleHeading emitted redundant child nodes: %+v", ch.Children)
			}
		}
		// Switch Match and labelFn closures while filtered; snapshotOwner invalidates immediately.
		h.Type("p")
		update(h, v, func() { prefixMatch = true; upperLabel = true })
		opts = h.Find("root/dyn/options")
		foundUpper := false
		for _, ch := range opts.Children {
			if ch.Label == "APPLE" {
				foundUpper = true
			}
			if strings.EqualFold(ch.Label, "Group A") && ch.Label != "GROUP A" {
				t.Fatalf("labelFn switch kept stale label %q", ch.Label)
			}
		}
		if !foundUpper {
			t.Fatalf("Match/labelFn closure switch did not refresh filtered options: %+v", opts)
		}
		noErrors(t, h)
	})

	t.Run("filtered-dynamic-header-or-unmatched-returns-not-found", func(t *testing.T) {
		model := NewModel(func(it selectTestItem) string { return it.key },
			selectTestItem{key: "a", label: "Alpha"},
			selectTestItem{key: "b", label: "Beta"},
		)
		turnBetaHeader := false
		selKey := "a"
		v := newView(func(*Cx) Element {
			return Div().ID("root").Padding(8).Child(
				Select("pick", model, func(it selectTestItem) string { return it.label }).
					SelectedKey(selKey).Searchable().Width(200).
					Sections(func(it selectTestItem, _ int) bool { return turnBetaHeader && it.key == "b" }).
					OnSelect(func(cx *Cx, key string, _ selectTestItem) { selKey = key; cx.Notify() }),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 400, verifyIncremental: true})
		defer h.Close()
		must(t, h.Click("root/pick"))
		h.Type("be")
		betaID := h.Find("root/pick/options").Children[0].ID
		// Dynamic filter mismatch without rebuilding the presented frame.
		h.do(func() { model.Set(1, selectTestItem{key: "b", label: "Zeta"}) })
		c, rev := agentHello(t, h, agent.CapInteract)
		if _, err := c.Act(agent.ActParams{Rev: rev, Target: betaID, Op: agent.OpSelect}); agent.ErrorCode(err) != agent.ErrNotFound {
			t.Fatalf("unmatched filtered row OpSelect err = %v, want ErrNotFound", err)
		}
		if _, err := c.Act(agent.ActParams{Rev: rev, Target: betaID, Op: agent.OpActivate}); agent.ErrorCode(err) != agent.ErrNotFound {
			t.Fatalf("unmatched filtered row OpActivate err = %v, want ErrNotFound", err)
		}
		// Restore matching label and turn the row into a section header dynamically.
		h.do(func() { model.Set(1, selectTestItem{key: "b", label: "Beta"}) })
		h.Settle()
		betaID = h.Find("root/pick/options").Children[0].ID
		turnBetaHeader = true
		rev = h.Rev()
		if _, err := c.Act(agent.ActParams{Rev: rev, Target: betaID, Op: agent.OpSelect}); agent.ErrorCode(err) != agent.ErrNotFound {
			t.Fatalf("dynamically headerized filtered row OpSelect err = %v, want ErrNotFound", err)
		}
		if selKey != "a" || h.Find("root/pick/options") == nil {
			t.Fatalf("ineligible filtered row mutated state: selKey=%q", selKey)
		}
		noErrors(t, h)
	})

	t.Run("searchable-same-value-set-value-keeps-highlight-and-no-search-change", func(t *testing.T) {
		searchCalls := 0
		v := newView(func(*Cx) Element {
			return Div().ID("root").Padding(8).Child(
				SelectStrings("pick", []string{"alpha-1", "alpha-2", "beta"}).
					Searchable().Width(200).
					OnSearchChange(func(*Cx, string) { searchCalls++ }),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 400, verifyIncremental: true})
		defer h.Close()
		must(t, h.Click("root/pick"))
		h.Type("alpha")
		must(t, h.Press("down"))
		activeBefore := findAX(presentAX(t, h), "root/pick/search").ActiveDescendantID
		callsBefore := searchCalls
		c, rev := agentHello(t, h, agent.CapMutate)
		if _, err := c.Act(agent.ActParams{Rev: rev, Target: "root/pick/search", Op: agent.OpSetValue, Value: json.RawMessage(`"alpha"`)}); err != nil {
			t.Fatalf("same-value OpSetValue on search failed: %v", err)
		}
		if searchCalls != callsBefore {
			t.Fatalf("same-value OpSetValue fired OnSearchChange: %d -> %d", callsBefore, searchCalls)
		}
		if activeAfter := findAX(presentAX(t, h), "root/pick/search").ActiveDescendantID; activeAfter != activeBefore {
			t.Fatalf("same-value OpSetValue reset highlight: %q -> %q", activeBefore, activeAfter)
		}
		noErrors(t, h)
	})

	t.Run("composition-blur-closes-and-restores-focus-cleanly", func(t *testing.T) {
		searchQueries := []string{}
		selKey := "alpha"
		v := newView(func(*Cx) Element {
			return Div().ID("root").Row().Gap(24).Padding(8).Child(
				SelectStrings("pick", []string{"alpha", "beta"}).
					SelectedKey(selKey).Searchable().Width(180).
					Placeholder("Pick").Label("Pick").
					OnSearchChange(func(_ *Cx, q string) { searchQueries = append(searchQueries, q) }).
					OnSelect(func(cx *Cx, key, _ string) { selKey = key; cx.Notify() }),
				Div().ID("outside").Width(120).Height(40),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 400})
		defer h.Close()
		h.w.plat = &fakeWindow{}

		// Placeholder equal to Label must be deduplicated on semantics.
		if trig := h.Find("root/pick"); trig == nil || trig.Placeholder != "" {
			t.Fatalf("placeholder duplicating label was not deduplicated: %+v", trig)
		}

		// Outside click while composing closes popup without writing preedit into query.
		must(t, h.Click("root/pick"))
		h.do(func() { h.w.preeditInput("ni", 2) })
		must(t, h.Click("root/outside"))
		if h.w.composing || h.Find("root/pick/options") != nil || len(searchQueries) != 0 {
			t.Fatalf("outside click during IME: composing=%v open=%v queries=%v", h.w.composing, h.Find("root/pick/options") != nil, searchQueries)
		}

		// Option click while composing selects, closes, clears composition, and restores focus to trigger.
		must(t, h.Click("root/pick"))
		betaID := h.Find("root/pick/options").Children[1].ID
		h.do(func() { h.w.preeditInput("ni", 2) })
		must(t, h.Click(betaID))
		if h.w.composing || h.Find("root/pick/options") != nil || selKey != "beta" || h.Focused() != "root/pick" || len(searchQueries) != 0 {
			t.Fatalf("option click during IME: composing=%v open=%v key=%q focus=%q queries=%v",
				h.w.composing, h.Find("root/pick/options") != nil, selKey, h.Focused(), searchQueries)
		}
		noErrors(t, h)
	})

	t.Run("dirty-derived-model-agent-set-value-first-try", func(t *testing.T) {
		source := NewModel(func(it selectTestItem) string { return it.key },
			selectTestItem{key: "a", label: "Alpha"},
			selectTestItem{key: "b", label: "Beta"},
		)
		var allowB Value[bool]
		derived := FilterModel(source, func(at ReadContext, it selectTestItem) bool {
			return it.key != "b" || allowB.Get(at)
		})
		selKey := "a"
		v := newView(func(*Cx) Element {
			return Div().ID("root").Padding(8).Child(
				Select("pick", derived, func(it selectTestItem) string { return it.label }).
					SelectedKey(selKey).Width(200).
					OnSelect(func(cx *Cx, key string, _ selectTestItem) { selKey = key; cx.Notify() }),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 400})
		defer h.Close()
		// Flip allowB directly without calling Settle so derived model is dirty when Agent resolves OpSetValue.
		h.do(func() { allowB.Set(true) })
		c, rev := agentHello(t, h, agent.CapMutate)
		if _, err := c.Act(agent.ActParams{Rev: rev, Target: "root/pick", Op: agent.OpSetValue, Value: json.RawMessage(`"b"`)}); err != nil {
			t.Fatalf("dirty derived model OpSetValue failed on first try: %v", err)
		}
		if selKey != "b" {
			t.Fatalf("dirty derived model OpSetValue selKey = %q, want b", selKey)
		}
		noErrors(t, h)
	})
}

func BenchmarkSelect10kOpen(b *testing.B) {
	items := makeSelectTestItems(10000)
	model := NewModel(func(it selectTestItem) string { return it.key }, items...)
	v := newView(func(*Cx) Element {
		return Div().ID("root").Width(640).Height(640).Padding(12).Child(
			Select("big", model, func(it selectTestItem) string { return it.label }).
				SelectedKey("k0").Width(240),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 640, Height: 640, ManualClock: true})
	defer h.Close()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if err := h.Click("root/big"); err != nil {
			b.Fatal(err)
		}
		h.Press("escape")
	}
}

func BenchmarkSelect10kScroll(b *testing.B) {
	items := makeSelectTestItems(10000)
	model := NewModel(func(it selectTestItem) string { return it.key }, items...)
	v := newView(func(*Cx) Element {
		return Div().ID("root").Width(640).Height(640).Padding(12).Child(
			Select("big", model, func(it selectTestItem) string { return it.label }).
				SelectedKey("k0").Width(240),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 640, Height: 640, ManualClock: true})
	defer h.Close()
	if err := h.Click("root/big"); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	step := float32(280)
	for b.Loop() {
		if err := h.Scroll("root/big/options", step); err != nil {
			b.Fatal(err)
		}
		step = -step
	}
}

func BenchmarkSelect10kFilter(b *testing.B) {
	items := makeSelectTestItems(10000)
	model := NewModel(func(it selectTestItem) string { return it.key }, items...)
	v := newView(func(*Cx) Element {
		return Div().ID("root").Width(640).Height(640).Padding(12).Child(
			Select("big", model, func(it selectTestItem) string { return it.label }).
				SelectedKey("k0").Searchable().Width(240),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 640, Height: 640, ManualClock: true})
	defer h.Close()
	if err := h.Click("root/big"); err != nil {
		b.Fatal(err)
	}
	queries := []string{"99", "123", "50", "Item", "9999"}
	b.ReportAllocs()
	b.ResetTimer()
	i := 0
	for b.Loop() {
		q := queries[i%len(queries)]
		i++
		h.do(func() {
			if st := h.w.states["root/big"]; st != nil {
				if ss, ok := st.comp.(*selectState); ok {
					ss.query = q
					ss.activeKey = ""
				}
			}
			h.w.invalidate(v)
		})
		h.Settle()
	}
}
