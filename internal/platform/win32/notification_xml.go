package win32

import (
	"bytes"
	"container/list"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"net/url"
	"strings"

	"github.com/linuxsong/ambi/internal/platform"
)

const (
	maxWinToastKeyLen  = 64
	maxActiveWinToasts = 256
	defaultToastGroup  = "ambi"
)

func escapeXMLText(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func escapeXMLAttr(s string) string {
	s = escapeXMLText(s)
	s = strings.ReplaceAll(s, `"`, "&quot;")
	s = strings.ReplaceAll(s, `'`, "&apos;")
	return s
}

func encodeToastLaunchArg(id, action string) string {
	v := url.Values{}
	v.Set("id", id)
	if action != "" {
		v.Set("action", action)
	}
	return v.Encode()
}

func parseToastLaunchArg(raw string) (id, action string, ok bool) {
	v, err := url.ParseQuery(raw)
	if err != nil {
		return "", "", false
	}
	id = v.Get("id")
	if id == "" {
		return "", "", false
	}
	return id, v.Get("action"), true
}

func isASCIIPrintableKey(s string) bool {
	if s == "" || len(s) > maxWinToastKeyLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

func boundedToastKey(raw, fallback string) string {
	if raw == "" {
		raw = fallback
	}
	if isASCIIPrintableKey(raw) {
		return raw
	}
	sum := sha256.Sum256([]byte(raw))
	return "h_" + hex.EncodeToString(sum[:16])
}

// toastTagAndGroup maps arbitrary notification ID and Group strings onto
// deterministic Windows Toast Tag/Group identifiers within the 64-char WinRT
// limit so replacement and ToastNotificationHistory dismissal always match.
func toastTagAndGroup(id, group string) (tag, grp string) {
	return boundedToastKey(id, "ambi"), boundedToastKey(group, defaultToastGroup)
}

func mapWindowsNotificationSetting(setting uint32, err error) (platform.PermissionStatus, error) {
	if err != nil {
		return platform.PermissionUnknown, err
	}
	switch setting {
	case 0: // NotificationSetting.Enabled
		return platform.PermissionGranted, nil
	case 1, 2, 3, 4: // DisabledForApplication, DisabledForUser, DisabledByGroupPolicy, DisabledByManifest
		return platform.PermissionDenied, nil
	default:
		return platform.PermissionUnknown, nil
	}
}

func evaluateWindowsCapabilities(packaged, aumidRegistered bool) platform.NotificationCapabilities {
	if !packaged && !aumidRegistered {
		return platform.NotificationCapabilities{
			Supported:       false,
			RequiresPackage: true,
		}
	}
	return platform.NotificationCapabilities{
		Supported:  true,
		Actions:    true,
		TextInput:  true,
		Sound:      true,
		Urgency:    true,
		MaxActions: 5,
	}
}

type toastRecord struct {
	notifID    string
	gen        uint64
	tag        string
	group      string
	toast      uintptr
	actHandler uintptr
	disHandler uintptr
	actToken   int64
	disToken   int64
	elem       *list.Element
}

// toastTracker maintains strong COM references to active ToastNotifications
// with bounded LRU eviction so add_Activated/add_Dismissed callbacks stay alive
// without unbounded handle retention.
type toastTracker struct {
	cap     int
	nextGen uint64
	items   map[string]*toastRecord
	lru     *list.List
}

func newToastTracker(cap int) *toastTracker {
	if cap <= 0 {
		cap = 1
	}
	return &toastTracker{
		cap:   cap,
		items: make(map[string]*toastRecord, cap),
		lru:   list.New(),
	}
}

func (t *toastTracker) allocGen() uint64 {
	t.nextGen++
	return t.nextGen
}

func (t *toastTracker) put(rec toastRecord) (replaced *toastRecord, evicted *toastRecord) {
	if rec.notifID == "" {
		return nil, nil
	}
	if rec.gen == 0 {
		rec.gen = t.allocGen()
	} else if rec.gen > t.nextGen {
		t.nextGen = rec.gen
	}
	if prev, ok := t.items[rec.notifID]; ok {
		t.lru.Remove(prev.elem)
		delete(t.items, rec.notifID)
		copyPrev := *prev
		copyPrev.elem = nil
		replaced = &copyPrev
	} else if t.lru.Len() >= t.cap {
		if tail := t.lru.Back(); tail != nil {
			old := tail.Value.(*toastRecord)
			t.lru.Remove(tail)
			delete(t.items, old.notifID)
			copyOld := *old
			copyOld.elem = nil
			evicted = &copyOld
		}
	}
	entry := rec
	ptr := &entry
	ptr.elem = t.lru.PushFront(ptr)
	t.items[rec.notifID] = ptr
	return replaced, evicted
}

func (t *toastTracker) get(notifID string) (toastRecord, bool) {
	rec, ok := t.items[notifID]
	if !ok {
		return toastRecord{}, false
	}
	t.lru.MoveToFront(rec.elem)
	return *rec, true
}

func (t *toastTracker) remove(notifID string) (toastRecord, bool) {
	rec, ok := t.items[notifID]
	if !ok {
		return toastRecord{}, false
	}
	t.lru.Remove(rec.elem)
	delete(t.items, notifID)
	out := *rec
	out.elem = nil
	return out, true
}

func (t *toastTracker) removeIfMatch(notifID string, gen uint64) (toastRecord, bool) {
	rec, ok := t.items[notifID]
	if !ok || rec.gen != gen {
		return toastRecord{}, false
	}
	t.lru.Remove(rec.elem)
	delete(t.items, notifID)
	out := *rec
	out.elem = nil
	return out, true
}

func (t *toastTracker) drainAll() []toastRecord {
	out := make([]toastRecord, 0, t.lru.Len())
	for e := t.lru.Front(); e != nil; e = e.Next() {
		rec := *e.Value.(*toastRecord)
		rec.elem = nil
		out = append(out, rec)
	}
	t.items = make(map[string]*toastRecord, t.cap)
	t.lru.Init()
	return out
}

// buildToastXML formats a Windows AppNotification / Toast XML payload with strict
// XML character escaping for all user-supplied text and attributes.
func buildToastXML(spec platform.NotificationSpec) (string, error) {
	if strings.TrimSpace(spec.Title) == "" {
		return "", fmt.Errorf("win32: notification title is empty")
	}
	var b strings.Builder
	b.WriteString(`<toast launch="`)
	b.WriteString(escapeXMLAttr(encodeToastLaunchArg(spec.ID, "")))
	b.WriteByte('"')
	if spec.Urgency == platform.NotificationUrgencyCritical {
		b.WriteString(` scenario="urgent"`)
	}
	b.WriteString(`><visual><binding template="ToastGeneric"><text>`)
	b.WriteString(escapeXMLText(spec.Title))
	b.WriteString(`</text>`)
	if spec.Subtitle != "" {
		b.WriteString(`<text>`)
		b.WriteString(escapeXMLText(spec.Subtitle))
		b.WriteString(`</text>`)
	}
	if spec.Body != "" {
		b.WriteString(`<text>`)
		b.WriteString(escapeXMLText(spec.Body))
		b.WriteString(`</text>`)
	}
	b.WriteString(`</binding></visual>`)

	if len(spec.Actions) > 0 {
		var inputs, buttons strings.Builder
		for _, act := range spec.Actions {
			if strings.TrimSpace(act.ID) == "" || strings.TrimSpace(act.Label) == "" {
				continue
			}
			if act.TextInputPlaceholder != "" {
				fmt.Fprintf(&inputs, `<input id="%s" type="text" placeHolderContent="%s"/>`,
					escapeXMLAttr(act.ID), escapeXMLAttr(act.TextInputPlaceholder))
				fmt.Fprintf(&buttons, `<action content="%s" arguments="%s" hint-inputId="%s"/>`,
					escapeXMLAttr(act.Label), escapeXMLAttr(encodeToastLaunchArg(spec.ID, act.ID)), escapeXMLAttr(act.ID))
			} else {
				fmt.Fprintf(&buttons, `<action content="%s" arguments="%s"/>`,
					escapeXMLAttr(act.Label), escapeXMLAttr(encodeToastLaunchArg(spec.ID, act.ID)))
			}
		}
		if inputs.Len() > 0 || buttons.Len() > 0 {
			b.WriteString(`<actions>`)
			b.WriteString(inputs.String())
			b.WriteString(buttons.String())
			b.WriteString(`</actions>`)
		}
	}

	if spec.Silent || spec.Presentation == platform.NotificationPresentationSilent {
		b.WriteString(`<audio silent="true"/>`)
	}
	b.WriteString(`</toast>`)
	return b.String(), nil
}
