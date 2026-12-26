//go:build linux && !android && (amd64 || arm64)

package atspi

import (
	"encoding/json"
	"os"
	"os/exec"
	"testing"
)

func TestStateBitmask(t *testing.T) {
	got := StateBitmask(StateInvalid, StateActive, StateFocused, StateManagesDescendants, StateIndeterminate, StateReadOnly, State(64), State(99))
	want := [2]uint32{
		(1 << uint32(StateActive)) | (1 << uint32(StateFocused)) | (1 << uint32(StateManagesDescendants)),
		(1 << uint32(StateIndeterminate-32)) | (1 << uint32(StateReadOnly-32)),
	}
	if got != want {
		t.Fatalf("StateBitmask = %#v, want %#v", got, want)
	}
	if empty := StateBitmask(); empty != ([2]uint32{}) {
		t.Fatalf("empty StateBitmask = %#v, want zero", empty)
	}
	if ignored := StateBitmask(StateInvalid, State(64), State(127)); ignored != ([2]uint32{}) {
		t.Fatalf("ignored-only StateBitmask = %#v, want zero", ignored)
	}
}

type systemAtspiDump struct {
	Role            map[string]uint32 `json:"Role"`
	StateType       map[string]uint32 `json:"StateType"`
	RelationType    map[string]uint32 `json:"RelationType"`
	TextBoundary    map[string]uint32 `json:"TextBoundaryType"`
	TextGranularity map[string]uint32 `json:"TextGranularity"`
	CoordType       map[string]uint32 `json:"CoordType"`
	ComponentLayer  map[string]uint32 `json:"ComponentLayer"`
	Live            map[string]uint32 `json:"Live"`
}

func TestConstantsMatchSystemAtspi(t *testing.T) {
	require := os.Getenv("AMBI_REQUIRE_ATSPI_CONSTANTS") == "1"
	py, err := exec.LookPath("python3")
	if err != nil {
		if require {
			t.Fatalf("python3 required when AMBI_REQUIRE_ATSPI_CONSTANTS=1: %v", err)
		}
		t.Skip("python3 unavailable")
	}
	const script = `
import gi, json
gi.require_version("Atspi", "2.0")
from gi.repository import Atspi
def dump(cls):
    return {k: int(getattr(cls, k)) for k in dir(cls) if k.isupper() and isinstance(getattr(cls, k), int)}
print(json.dumps({
    "Role": dump(Atspi.Role),
    "StateType": dump(Atspi.StateType),
    "RelationType": dump(Atspi.RelationType),
    "TextBoundaryType": dump(Atspi.TextBoundaryType),
    "TextGranularity": dump(Atspi.TextGranularity),
    "CoordType": dump(Atspi.CoordType),
    "ComponentLayer": dump(Atspi.ComponentLayer),
    "Live": dump(Atspi.Live),
}))
`
	out, err := exec.Command(py, "-c", script).CombinedOutput()
	if err != nil {
		if require {
			t.Fatalf("gi.repository.Atspi unavailable when AMBI_REQUIRE_ATSPI_CONSTANTS=1: %v\n%s", err, out)
		}
		t.Skipf("gi.repository.Atspi unavailable: %v", err)
	}
	var sys systemAtspiDump
	if err := json.Unmarshal(out, &sys); err != nil {
		t.Fatalf("decode Atspi dump: %v\n%s", err, out)
	}

	assertRole := func(name string, got Role) {
		t.Helper()
		want, ok := sys.Role[name]
		if !ok && name == "BUTTON" {
			want, ok = sys.Role["PUSH_BUTTON"]
		}
		if !ok || uint32(got) != want {
			t.Errorf("Role %s: got %d, system %v (present=%v)", name, got, want, ok)
		}
	}
	roles := []struct {
		name string
		val  Role
	}{
		{"INVALID", RoleInvalid},
		{"CHECK_BOX", RoleCheckBox},
		{"CHECK_MENU_ITEM", RoleCheckMenuItem},
		{"COLUMN_HEADER", RoleColumnHeader},
		{"COMBO_BOX", RoleComboBox},
		{"DIALOG", RoleDialog},
		{"FRAME", RoleFrame},
		{"IMAGE", RoleImage},
		{"LABEL", RoleLabel},
		{"LIST", RoleList},
		{"LIST_ITEM", RoleListItem},
		{"MENU", RoleMenu},
		{"MENU_BAR", RoleMenuBar},
		{"MENU_ITEM", RoleMenuItem},
		{"PAGE_TAB", RolePageTab},
		{"PAGE_TAB_LIST", RolePageTabList},
		{"PANEL", RolePanel},
		{"PASSWORD_TEXT", RolePasswordText},
		{"PROGRESS_BAR", RoleProgressBar},
		{"BUTTON", RoleButton},
		{"RADIO_BUTTON", RoleRadioButton},
		{"RADIO_MENU_ITEM", RoleRadioMenuItem},
		{"SCROLL_PANE", RoleScrollPane},
		{"SEPARATOR", RoleSeparator},
		{"SLIDER", RoleSlider},
		{"SPIN_BUTTON", RoleSpinButton},
		{"STATUS_BAR", RoleStatusBar},
		{"TABLE", RoleTable},
		{"TABLE_CELL", RoleTableCell},
		{"TOGGLE_BUTTON", RoleToggleButton},
		{"TOOL_BAR", RoleToolBar},
		{"TREE", RoleTree},
		{"TREE_TABLE", RoleTreeTable},
		{"PARAGRAPH", RoleParagraph},
		{"APPLICATION", RoleApplication},
		{"ENTRY", RoleEntry},
		{"DOCUMENT_FRAME", RoleDocumentFrame},
		{"HEADING", RoleHeading},
		{"LINK", RoleLink},
		{"TABLE_ROW", RoleTableRow},
		{"TREE_ITEM", RoleTreeItem},
		{"LIST_BOX", RoleListBox},
		{"NOTIFICATION", RoleNotification},
		{"BLOCK_QUOTE", RoleBlockQuote},
		{"ARTICLE", RoleArticle},
		{"LANDMARK", RoleLandmark},
		{"STATIC", RoleStatic},
	}
	if len(roles) != 47 {
		t.Fatalf("expected 47 baseline roles, got %d", len(roles))
	}
	for _, tc := range roles {
		assertRole(tc.name, tc.val)
	}

	assertEnum := func(label string, sysMap map[string]uint32, entries []struct {
		name string
		val  uint32
	}) {
		t.Helper()
		for _, tc := range entries {
			want, ok := sysMap[tc.name]
			if !ok || tc.val != want {
				t.Errorf("%s %s: got %d, system %v (present=%v)", label, tc.name, tc.val, want, ok)
			}
		}
	}

	assertEnum("State", sys.StateType, []struct {
		name string
		val  uint32
	}{
		{"INVALID", uint32(StateInvalid)},
		{"ACTIVE", uint32(StateActive)},
		{"ARMED", uint32(StateArmed)},
		{"BUSY", uint32(StateBusy)},
		{"CHECKED", uint32(StateChecked)},
		{"COLLAPSED", uint32(StateCollapsed)},
		{"DEFUNCT", uint32(StateDefunct)},
		{"EDITABLE", uint32(StateEditable)},
		{"ENABLED", uint32(StateEnabled)},
		{"EXPANDABLE", uint32(StateExpandable)},
		{"EXPANDED", uint32(StateExpanded)},
		{"FOCUSABLE", uint32(StateFocusable)},
		{"FOCUSED", uint32(StateFocused)},
		{"HAS_TOOLTIP", uint32(StateHasTooltip)},
		{"HORIZONTAL", uint32(StateHorizontal)},
		{"ICONIFIED", uint32(StateIconified)},
		{"MODAL", uint32(StateModal)},
		{"MULTI_LINE", uint32(StateMultiLine)},
		{"MULTISELECTABLE", uint32(StateMultiselectable)},
		{"OPAQUE", uint32(StateOpaque)},
		{"PRESSED", uint32(StatePressed)},
		{"RESIZABLE", uint32(StateResizable)},
		{"SELECTABLE", uint32(StateSelectable)},
		{"SELECTED", uint32(StateSelected)},
		{"SENSITIVE", uint32(StateSensitive)},
		{"SHOWING", uint32(StateShowing)},
		{"SINGLE_LINE", uint32(StateSingleLine)},
		{"STALE", uint32(StateStale)},
		{"TRANSIENT", uint32(StateTransient)},
		{"VERTICAL", uint32(StateVertical)},
		{"VISIBLE", uint32(StateVisible)},
		{"MANAGES_DESCENDANTS", uint32(StateManagesDescendants)},
		{"INDETERMINATE", uint32(StateIndeterminate)},
		{"REQUIRED", uint32(StateRequired)},
		{"TRUNCATED", uint32(StateTruncated)},
		{"ANIMATED", uint32(StateAnimated)},
		{"INVALID_ENTRY", uint32(StateInvalidEntry)},
		{"SUPPORTS_AUTOCOMPLETION", uint32(StateSupportsAutocompletion)},
		{"SELECTABLE_TEXT", uint32(StateSelectableText)},
		{"IS_DEFAULT", uint32(StateIsDefault)},
		{"VISITED", uint32(StateVisited)},
		{"CHECKABLE", uint32(StateCheckable)},
		{"HAS_POPUP", uint32(StateHasPopup)},
		{"READ_ONLY", uint32(StateReadOnly)},
		{"LAST_DEFINED", uint32(StateLastDefined)},
	})

	assertEnum("Relation", sys.RelationType, []struct {
		name string
		val  uint32
	}{
		{"NULL", uint32(RelationNull)},
		{"LABEL_FOR", uint32(RelationLabelFor)},
		{"LABELLED_BY", uint32(RelationLabelledBy)},
		{"CONTROLLER_FOR", uint32(RelationControllerFor)},
		{"CONTROLLED_BY", uint32(RelationControlledBy)},
		{"MEMBER_OF", uint32(RelationMemberOf)},
		{"TOOLTIP_FOR", uint32(RelationTooltipFor)},
		{"NODE_CHILD_OF", uint32(RelationNodeChildOf)},
		{"NODE_PARENT_OF", uint32(RelationNodeParentOf)},
		{"EXTENDED", uint32(RelationExtended)},
		{"FLOWS_TO", uint32(RelationFlowsTo)},
		{"FLOWS_FROM", uint32(RelationFlowsFrom)},
		{"SUBWINDOW_OF", uint32(RelationSubwindowOf)},
		{"EMBEDS", uint32(RelationEmbeds)},
		{"EMBEDDED_BY", uint32(RelationEmbeddedBy)},
		{"POPUP_FOR", uint32(RelationPopupFor)},
		{"PARENT_WINDOW_OF", uint32(RelationParentWindowOf)},
		{"DESCRIPTION_FOR", uint32(RelationDescriptionFor)},
		{"DESCRIBED_BY", uint32(RelationDescribedBy)},
		{"DETAILS", uint32(RelationDetails)},
		{"DETAILS_FOR", uint32(RelationDetailsFor)},
		{"ERROR_MESSAGE", uint32(RelationErrorMessage)},
		{"ERROR_FOR", uint32(RelationErrorFor)},
		{"LAST_DEFINED", uint32(RelationLastDefined)},
	})

	assertEnum("TextBoundary", sys.TextBoundary, []struct {
		name string
		val  uint32
	}{
		{"CHAR", uint32(TextBoundaryChar)},
		{"WORD_START", uint32(TextBoundaryWordStart)},
		{"WORD_END", uint32(TextBoundaryWordEnd)},
		{"SENTENCE_START", uint32(TextBoundarySentenceStart)},
		{"SENTENCE_END", uint32(TextBoundarySentenceEnd)},
		{"LINE_START", uint32(TextBoundaryLineStart)},
		{"LINE_END", uint32(TextBoundaryLineEnd)},
	})

	assertEnum("TextGranularity", sys.TextGranularity, []struct {
		name string
		val  uint32
	}{
		{"CHAR", uint32(TextGranularityChar)},
		{"WORD", uint32(TextGranularityWord)},
		{"SENTENCE", uint32(TextGranularitySentence)},
		{"LINE", uint32(TextGranularityLine)},
		{"PARAGRAPH", uint32(TextGranularityParagraph)},
	})

	assertEnum("CoordType", sys.CoordType, []struct {
		name string
		val  uint32
	}{
		{"SCREEN", uint32(CoordScreen)},
		{"WINDOW", uint32(CoordWindow)},
		{"PARENT", uint32(CoordParent)},
	})

	assertEnum("ComponentLayer", sys.ComponentLayer, []struct {
		name string
		val  uint32
	}{
		{"INVALID", uint32(LayerInvalid)},
		{"BACKGROUND", uint32(LayerBackground)},
		{"CANVAS", uint32(LayerCanvas)},
		{"WIDGET", uint32(LayerWidget)},
		{"MDI", uint32(LayerMDI)},
		{"POPUP", uint32(LayerPopup)},
		{"OVERLAY", uint32(LayerOverlay)},
		{"WINDOW", uint32(LayerWindow)},
		{"LAST_DEFINED", uint32(LayerLastDefined)},
	})

	assertEnum("Live", sys.Live, []struct {
		name string
		val  uint32
	}{
		{"NONE", uint32(LiveNone)},
		{"POLITE", uint32(LivePolite)},
		{"ASSERTIVE", uint32(LiveAssertive)},
	})
}
