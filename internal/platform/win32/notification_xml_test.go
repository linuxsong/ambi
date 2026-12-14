package win32

import (
	"encoding/xml"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestBuildToastXMLAndEscaping(t *testing.T) {
	spec := platform.NotificationSpec{
		ID:           `id&"1"`,
		Title:        `Hello <World> & "You"`,
		Subtitle:     `Sub 'line'`,
		Body:         `Body <xml> & friends`,
		Urgency:      platform.NotificationUrgencyCritical,
		Presentation: platform.NotificationPresentationSilent,
		Actions: []platform.NotificationAction{
			{ID: "reply", Label: "回复", TextInputPlaceholder: `Say "hi" <fast>`},
			{ID: "dismiss", Label: "Skip & Close"},
		},
	}
	raw, err := buildToastXML(spec)
	if err != nil {
		t.Fatalf("buildToastXML: %v", err)
	}
	if err := xml.Unmarshal([]byte(raw), new(any)); err != nil {
		t.Fatalf("generated XML is invalid (%v):\n%s", err, raw)
	}
	for _, want := range []string{
		`scenario="urgent"`,
		`Hello &lt;World&gt; &amp; &#34;You&#34;`,
		`<audio silent="true"/>`,
		`<input id="reply" type="text"`,
		`<action content="回复" arguments="action=reply&amp;id=id%26%221%22" hint-inputId="reply"/>`,
		`<action content="Skip &amp; Close"`,
	} {
		if !strings.Contains(raw, want) {
			t.Errorf("toast XML missing %q:\n%s", want, raw)
		}
	}

	id, action, ok := parseToastLaunchArg(encodeToastLaunchArg(`id&"1"`, "reply"))
	if !ok || id != `id&"1"` || action != "reply" {
		t.Fatalf("parseToastLaunchArg = (%q, %q, %v)", id, action, ok)
	}
	if _, _, ok := parseToastLaunchArg("action=reply"); ok {
		t.Fatal("expected parseToastLaunchArg without id to fail")
	}
}

func TestBuildToastXMLRejectsEmptyTitle(t *testing.T) {
	if _, err := buildToastXML(platform.NotificationSpec{ID: "n1"}); err == nil {
		t.Fatal("expected error for empty title")
	}
}

func TestToastTagAndGroupBoundedAndDeterministic(t *testing.T) {
	tag, grp := toastTagAndGroup("short-id", "")
	if tag != "short-id" || grp != defaultToastGroup {
		t.Fatalf("short tag/group = (%q, %q)", tag, grp)
	}
	longID := strings.Repeat("x", 80)
	longGroup := "中文分组" + strings.Repeat("g", 70)
	tag1, grp1 := toastTagAndGroup(longID, longGroup)
	tag2, grp2 := toastTagAndGroup(longID, longGroup)
	if tag1 != tag2 || grp1 != grp2 {
		t.Fatal("tag/group hash must be deterministic")
	}
	if len(tag1) > maxWinToastKeyLen || len(grp1) > maxWinToastKeyLen {
		t.Fatalf("exceeded 64-char limit: len(tag)=%d len(grp)=%d", len(tag1), len(grp1))
	}
	if !strings.HasPrefix(tag1, "h_") || !strings.HasPrefix(grp1, "h_") {
		t.Fatalf("expected hashed tag/grp, got (%q, %q)", tag1, grp1)
	}
}

func TestEvaluateWindowsCapabilitiesAndSettingMapping(t *testing.T) {
	if c := evaluateWindowsCapabilities(false, false); c.Supported || !c.RequiresPackage {
		t.Fatalf("unpackaged unregistered caps = %+v, want RequiresPackage=true", c)
	}
	if c := evaluateWindowsCapabilities(false, true); !c.Supported || c.RequiresPackage || !c.TextInput || c.MaxActions != 5 {
		t.Fatalf("unpackaged registered caps = %+v", c)
	}
	if c := evaluateWindowsCapabilities(true, false); !c.Supported || c.RequiresPackage {
		t.Fatalf("MSIX packaged caps = %+v", c)
	}

	if st, err := mapWindowsNotificationSetting(0, nil); err != nil || st != platform.PermissionGranted {
		t.Fatalf("setting 0 -> (%v, %v)", st, err)
	}
	for _, s := range []uint32{1, 2, 3, 4} {
		if st, err := mapWindowsNotificationSetting(s, nil); err != nil || st != platform.PermissionDenied {
			t.Fatalf("setting %d -> (%v, %v)", s, st, err)
		}
	}
	if st, err := mapWindowsNotificationSetting(99, nil); err != nil || st != platform.PermissionUnknown {
		t.Fatalf("setting 99 -> (%v, %v)", st, err)
	}
	boom := errors.New("winrt failed")
	if st, err := mapWindowsNotificationSetting(0, boom); !errors.Is(err, boom) || st != platform.PermissionUnknown {
		t.Fatalf("err mapping -> (%v, %v)", st, err)
	}
}

func TestToastTrackerCapEvictionAndReplacement(t *testing.T) {
	tr := newToastTracker(maxActiveWinToasts)

	// Fill up to exact cap = 256.
	for i := 1; i <= maxActiveWinToasts; i++ {
		rep, ev := tr.put(toastRecord{notifID: fmt.Sprintf("id-%d", i), toast: uintptr(i)})
		if rep != nil || ev != nil {
			t.Fatalf("unexpected replace/evict at i=%d: rep=%+v ev=%+v", i, rep, ev)
		}
	}

	// Touch id-1 via get so id-2 becomes LRU victim.
	if rec, ok := tr.get("id-1"); !ok || rec.toast != 1 {
		t.Fatalf("get(id-1) = (%+v, %v)", rec, ok)
	}

	// Replace id-10 returns replaced record cleanly without evicting.
	rep, ev := tr.put(toastRecord{notifID: "id-10", toast: 1010})
	if rep == nil || rep.notifID != "id-10" || rep.toast != 10 || ev != nil {
		t.Fatalf("replace id-10 -> rep=%+v ev=%+v", rep, ev)
	}

	// Insert cap+1 (id-257) evicts id-2 (oldest untouched).
	rep, ev = tr.put(toastRecord{notifID: "id-257", toast: 257})
	if rep != nil || ev == nil || ev.notifID != "id-2" || ev.toast != 2 {
		t.Fatalf("cap+1 put -> rep=%+v ev=%+v, want ev=id-2", rep, ev)
	}
	if _, ok := tr.get("id-2"); ok {
		t.Fatal("evicted id-2 still present")
	}

	if rec, ok := tr.remove("id-1"); !ok || rec.toast != 1 {
		t.Fatalf("remove(id-1) = (%+v, %v)", rec, ok)
	}
	drained := tr.drainAll()
	if len(drained) != maxActiveWinToasts-1 {
		t.Fatalf("len(drained) = %d, want %d", len(drained), maxActiveWinToasts-1)
	}
	if len(tr.drainAll()) != 0 {
		t.Fatal("tracker should be empty after drainAll")
	}
}

func TestToastTrackerGenerationMatchPreventsStaleCallbackRemoval(t *testing.T) {
	tr := newToastTracker(8)

	gen1 := tr.allocGen()
	gen2 := tr.allocGen()
	if gen1 == 0 || gen2 <= gen1 {
		t.Fatalf("allocGen not monotonically increasing: gen1=%d gen2=%d", gen1, gen2)
	}

	// Simulate first notification "same-id" tracked under gen1.
	rep, ev := tr.put(toastRecord{notifID: "same-id", gen: gen1, toast: 0x101})
	if rep != nil || ev != nil {
		t.Fatalf("initial put returned rep=%+v ev=%+v", rep, ev)
	}

	// Resend with the same ID under gen2: replaces gen1 cleanly.
	rep, ev = tr.put(toastRecord{notifID: "same-id", gen: gen2, toast: 0x202})
	if rep == nil || rep.gen != gen1 || rep.toast != 0x101 || ev != nil {
		t.Fatalf("resend put = (rep=%+v, ev=%+v), want replaced gen1", rep, ev)
	}

	// Late Activated/Dismissed callback from gen1 must NOT remove gen2's record.
	if stale, ok := tr.removeIfMatch("same-id", gen1); ok {
		t.Fatalf("stale callback removed active record: %+v", stale)
	}
	if cur, ok := tr.get("same-id"); !ok || cur.gen != gen2 || cur.toast != 0x202 {
		t.Fatalf("active gen2 record corrupted after stale removeIfMatch: (%+v, %v)", cur, ok)
	}

	// Missing ID must not match.
	if _, ok := tr.removeIfMatch("missing-id", gen2); ok {
		t.Fatal("removeIfMatch matched nonexistent ID")
	}

	// Current generation callback removes gen2 cleanly.
	if cur, ok := tr.removeIfMatch("same-id", gen2); !ok || cur.gen != gen2 || cur.toast != 0x202 {
		t.Fatalf("removeIfMatch(same-id, gen2) = (%+v, %v)", cur, ok)
	}
	if _, ok := tr.get("same-id"); ok {
		t.Fatal("record still present after matching removeIfMatch")
	}

	// put with gen == 0 assigns a fresh monotonic generation automatically.
	tr.put(toastRecord{notifID: "auto", toast: 0x303})
	autoRec, ok := tr.get("auto")
	if !ok || autoRec.gen <= gen2 {
		t.Fatalf("auto-assigned gen = %d, want > %d", autoRec.gen, gen2)
	}
}
