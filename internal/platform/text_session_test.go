package platform

import "testing"

type testSessionHandler struct {
	Handler
	activeKey uint64
}

func (h *testSessionHandler) TextInputSessionActive(fieldKey uint64) bool {
	return h.activeKey == fieldKey
}

type testFocusHandler struct {
	Handler
	focusedID string
}

func (h *testFocusHandler) TextInputFocused(id string) bool {
	return h.focusedID == id
}

type testDualHandler struct {
	Handler
	activeKey uint64
	focusedID string
}

func (h *testDualHandler) TextInputSessionActive(fieldKey uint64) bool {
	return h.activeKey == fieldKey
}

func (h *testDualHandler) TextInputFocused(id string) bool {
	return h.focusedID == id
}

type testPlainHandler struct {
	Handler
}

func TestTextInputComparableAndSessionOf(t *testing.T) {
	// TextInput must remain a pure comparable value type (D4672).
	a := TextInput{FieldKey: 1, TextRev: 2, ChangeCause: TextChangeIME, CompositionResetSeq: 3}
	b := TextInput{FieldKey: 1, TextRev: 2, ChangeCause: TextChangeIME, CompositionResetSeq: 3}
	if a != b {
		t.Fatal("identical TextInput values compared unequal")
	}

	if got := TextInputSessionOf(nil); got.Active() || got != (TextInputSession{}) {
		t.Fatalf("nil session = %+v, want inactive zero", got)
	}
	if got := TextInputSessionOf(&TextInput{}); got.Active() {
		t.Fatalf("empty TextInput session = %+v, want inactive", got)
	}

	anonA := TextInputSessionOf(&TextInput{FieldKey: 7, ID: ""})
	anonAWithAX := TextInputSessionOf(&TextInput{FieldKey: 7, ID: "ax-alias"})
	anonB := TextInputSessionOf(&TextInput{FieldKey: 8, ID: ""})
	if !anonA.Active() || anonA != anonAWithAX || anonA == anonB {
		t.Fatalf("FieldKey session identity mismatch: A=%+v A_ax=%+v B=%+v", anonA, anonAWithAX, anonB)
	}

	legacyA := TextInputSessionOf(&TextInput{ID: "a"})
	legacyB := TextInputSessionOf(&TextInput{ID: "b"})
	if !legacyA.Active() || legacyA == legacyB || legacyA == anonA {
		t.Fatalf("legacy ID session identity mismatch: a=%+v b=%+v", legacyA, legacyB)
	}
}

func TestCheckTextInputSession(t *testing.T) {
	cases := []struct {
		name        string
		h           Handler
		session     TextInputSession
		id          string
		wantLive    bool
		wantChecked bool
	}{
		{
			name:        "fieldKey_prefers_session_handler_true",
			h:           &testDualHandler{activeKey: 42, focusedID: "other"},
			session:     TextInputSession{FieldKey: 42},
			id:          "email",
			wantLive:    true,
			wantChecked: true,
		},
		{
			name:        "fieldKey_prefers_session_handler_false",
			h:           &testDualHandler{activeKey: 99, focusedID: "email"},
			session:     TextInputSession{FieldKey: 42},
			id:          "email",
			wantLive:    false,
			wantChecked: true,
		},
		{
			name:        "fieldKey_anonymous_session_handler",
			h:           &testSessionHandler{activeKey: 7},
			session:     TextInputSession{FieldKey: 7},
			id:          "",
			wantLive:    true,
			wantChecked: true,
		},
		{
			name:        "fieldKey_named_fallback_to_focus_handler",
			h:           &testFocusHandler{focusedID: "email"},
			session:     TextInputSession{FieldKey: 7},
			id:          "email",
			wantLive:    true,
			wantChecked: true,
		},
		{
			name:        "fieldKey_named_fallback_rejects_mismatch",
			h:           &testFocusHandler{focusedID: "other"},
			session:     TextInputSession{FieldKey: 7},
			id:          "email",
			wantLive:    false,
			wantChecked: true,
		},
		{
			name:        "fieldKey_anonymous_does_not_query_empty_focus_handler",
			h:           &testFocusHandler{focusedID: "other"},
			session:     TextInputSession{FieldKey: 7},
			id:          "",
			wantLive:    true,
			wantChecked: false,
		},
		{
			name:        "legacy_id_session_focus_handler_true",
			h:           &testFocusHandler{focusedID: "fieldA"},
			session:     TextInputSession{ID: "fieldA"},
			id:          "fieldA",
			wantLive:    true,
			wantChecked: true,
		},
		{
			name:        "legacy_id_fallback_from_arg_when_session_zero",
			h:           &testFocusHandler{focusedID: "tf"},
			session:     TextInputSession{},
			id:          "tf",
			wantLive:    true,
			wantChecked: true,
		},
		{
			name:        "legacy_plain_handler_unchecked",
			h:           &testPlainHandler{},
			session:     TextInputSession{ID: "fieldA"},
			id:          "fieldA",
			wantLive:    true,
			wantChecked: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			live, checked := CheckTextInputSession(tc.h, tc.session, tc.id)
			if live != tc.wantLive || checked != tc.wantChecked {
				t.Fatalf("CheckTextInputSession = (%v, %v), want (%v, %v)", live, checked, tc.wantLive, tc.wantChecked)
			}
		})
	}
}
