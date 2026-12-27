//go:build linux && !android && (amd64 || arm64)

package atspi

// Role is an AT-SPI2 AtspiRole wire value locked to the at-spi2-core 2.52
// baseline (ubuntu:24.04) and verified identical on 2.62+.
// Since-2.56 roles such as ATSPI_ROLE_SWITCH are intentionally excluded.
type Role uint32

const (
	RoleInvalid       Role = 0
	RoleCheckBox      Role = 7
	RoleCheckMenuItem Role = 8
	RoleColumnHeader  Role = 10
	RoleComboBox      Role = 11
	RoleDialog        Role = 16
	RoleFrame         Role = 23
	RoleImage         Role = 27
	RoleLabel         Role = 29
	RoleList          Role = 31
	RoleListItem      Role = 32
	RoleMenu          Role = 33
	RoleMenuBar       Role = 34
	RoleMenuItem      Role = 35
	RolePageTab       Role = 37
	RolePageTabList   Role = 38
	RolePanel         Role = 39
	RolePasswordText  Role = 40
	RoleProgressBar   Role = 42
	// RoleButton corresponds to ATSPI_ROLE_BUTTON (2.62+) / ATSPI_ROLE_PUSH_BUTTON (2.52).
	RoleButton        Role = 43
	RoleRadioButton   Role = 44
	RoleRadioMenuItem Role = 45
	RoleScrollPane    Role = 49
	RoleSeparator     Role = 50
	RoleSlider        Role = 51
	RoleSpinButton    Role = 52
	RoleStatusBar     Role = 54
	RoleTable         Role = 55
	RoleTableCell     Role = 56
	RoleToggleButton  Role = 62
	RoleToolBar       Role = 63
	RoleTree          Role = 65
	RoleTreeTable     Role = 66
	RoleParagraph     Role = 73
	RoleApplication   Role = 75
	RoleEntry         Role = 79
	RoleDocumentFrame Role = 82
	RoleHeading       Role = 83
	RoleLink          Role = 88
	RoleTableRow      Role = 90
	RoleTreeItem      Role = 91
	RoleListBox       Role = 98
	RoleNotification  Role = 101
	RoleBlockQuote    Role = 105
	RoleArticle       Role = 109
	RoleLandmark      Role = 110
	RoleStatic        Role = 116
)

// State is an AT-SPI2 AtspiStateType bit index (0..44).
type State uint32

const (
	StateInvalid                State = 0
	StateActive                 State = 1
	StateArmed                  State = 2
	StateBusy                   State = 3
	StateChecked                State = 4
	StateCollapsed              State = 5
	StateDefunct                State = 6
	StateEditable               State = 7
	StateEnabled                State = 8
	StateExpandable             State = 9
	StateExpanded               State = 10
	StateFocusable              State = 11
	StateFocused                State = 12
	StateHasTooltip             State = 13
	StateHorizontal             State = 14
	StateIconified              State = 15
	StateModal                  State = 16
	StateMultiLine              State = 17
	StateMultiselectable        State = 18
	StateOpaque                 State = 19
	StatePressed                State = 20
	StateResizable              State = 21
	StateSelectable             State = 22
	StateSelected               State = 23
	StateSensitive              State = 24
	StateShowing                State = 25
	StateSingleLine             State = 26
	StateStale                  State = 27
	StateTransient              State = 28
	StateVertical               State = 29
	StateVisible                State = 30
	StateManagesDescendants     State = 31
	StateIndeterminate          State = 32
	StateRequired               State = 33
	StateTruncated              State = 34
	StateAnimated               State = 35
	StateInvalidEntry           State = 36
	StateSupportsAutocompletion State = 37
	StateSelectableText         State = 38
	StateIsDefault              State = 39
	StateVisited                State = 40
	StateCheckable              State = 41
	StateHasPopup               State = 42
	StateReadOnly               State = 43
	StateLastDefined            State = 44
)

// StateBitmask encodes AT-SPI2 state indices into the wire au[2] bitset.
// StateInvalid (0) and indices >= 64 are ignored.
func StateBitmask(states ...State) [2]uint32 {
	var mask [2]uint32
	for _, s := range states {
		if s == 0 || s >= 64 {
			continue
		}
		mask[s/32] |= 1 << (s % 32)
	}
	return mask
}

// Relation is an AT-SPI2 AtspiRelationType value (0..23).
type Relation uint32

const (
	RelationNull           Relation = 0
	RelationLabelFor       Relation = 1
	RelationLabelledBy     Relation = 2
	RelationControllerFor  Relation = 3
	RelationControlledBy   Relation = 4
	RelationMemberOf       Relation = 5
	RelationTooltipFor     Relation = 6
	RelationNodeChildOf    Relation = 7
	RelationNodeParentOf   Relation = 8
	RelationExtended       Relation = 9
	RelationFlowsTo        Relation = 10
	RelationFlowsFrom      Relation = 11
	RelationSubwindowOf    Relation = 12
	RelationEmbeds         Relation = 13
	RelationEmbeddedBy     Relation = 14
	RelationPopupFor       Relation = 15
	RelationParentWindowOf Relation = 16
	RelationDescriptionFor Relation = 17
	RelationDescribedBy    Relation = 18
	RelationDetails        Relation = 19
	RelationDetailsFor     Relation = 20
	RelationErrorMessage   Relation = 21
	RelationErrorFor       Relation = 22
	RelationLastDefined    Relation = 23
)

// TextBoundary is an AT-SPI2 AtspiTextBoundaryType value (0..6).
type TextBoundary uint32

const (
	TextBoundaryChar          TextBoundary = 0
	TextBoundaryWordStart     TextBoundary = 1
	TextBoundaryWordEnd       TextBoundary = 2
	TextBoundarySentenceStart TextBoundary = 3
	TextBoundarySentenceEnd   TextBoundary = 4
	TextBoundaryLineStart     TextBoundary = 5
	TextBoundaryLineEnd       TextBoundary = 6
)

// TextGranularity is an AT-SPI2 AtspiTextGranularity value (0..4).
type TextGranularity uint32

const (
	TextGranularityChar      TextGranularity = 0
	TextGranularityWord      TextGranularity = 1
	TextGranularitySentence  TextGranularity = 2
	TextGranularityLine      TextGranularity = 3
	TextGranularityParagraph TextGranularity = 4
)

// ComponentLayer is an AT-SPI2 AtspiComponentLayer wire value (0..8).
type ComponentLayer uint32

const (
	LayerInvalid     ComponentLayer = 0
	LayerBackground  ComponentLayer = 1
	LayerCanvas      ComponentLayer = 2
	LayerWidget      ComponentLayer = 3
	LayerMDI         ComponentLayer = 4
	LayerPopup       ComponentLayer = 5
	LayerOverlay     ComponentLayer = 6
	LayerWindow      ComponentLayer = 7
	LayerLastDefined ComponentLayer = 8
)

// CoordType is an AT-SPI2 AtspiCoordType value (0..2).
type CoordType uint32

const (
	CoordScreen CoordType = 0
	CoordWindow CoordType = 1
	CoordParent CoordType = 2
)

// Live is an AT-SPI2 AtspiLive value (0..2).
type Live uint32

const (
	LiveNone      Live = 0
	LivePolite    Live = 1
	LiveAssertive Live = 2
)
