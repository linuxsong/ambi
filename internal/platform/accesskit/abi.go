package accesskit

// Values from accesskit-c 0.23.2, include/accesskit.h (99023c87).

type role uint8

const (
	roleTextRun            role = 1
	roleCell               role = 2
	roleLabel              role = 3
	roleImage              role = 4
	roleLink               role = 5
	roleRow                role = 6
	roleListItem           role = 7
	roleTreeItem           role = 9
	roleListBoxOption      role = 10
	roleMenuItem           role = 11
	roleParagraph          role = 13
	roleGenericContainer   role = 14
	roleCheckBox           role = 15
	roleRadioButton        role = 16
	roleTextInput          role = 17
	roleButton             role = 18
	roleColumnHeader       role = 22
	roleList               role = 24
	roleTable              role = 25
	roleSwitch             role = 29
	roleMenu               role = 30
	roleMultilineTextInput role = 31
	roleSearchInput        role = 32
	roleDateInput          role = 33
	roleTimeInput          role = 37
	rolePasswordInput      role = 40
	roleAlert              role = 44
	roleAlertDialog        role = 45
	roleArticle            role = 47
	roleBanner             role = 49
	roleBlockquote         role = 50
	roleCode               role = 54
	roleColorWell          role = 55
	roleComboBox           role = 56
	roleEditableComboBox   role = 57
	roleComplementary      role = 58
	roleContentInfo        role = 62
	roleDialog             role = 66
	roleDocument           role = 68
	roleForm               role = 75
	roleGrid               role = 76
	roleGridCell           role = 77
	roleGroup              role = 78
	roleHeading            role = 80
	roleListBox            role = 87
	roleMain               role = 89
	roleMenuBar            role = 93
	roleMenuItemCheckBox   role = 94
	roleMenuItemRadio      role = 95
	roleNavigation         role = 98
	roleProgressIndicator  role = 101
	roleRadioGroup         role = 102
	roleRegion             role = 103
	roleScrollView         role = 108
	roleSearch             role = 109
	roleSlider             role = 113
	roleSpinButton         role = 114
	roleSplitter           role = 115
	roleStatus             role = 116
	roleTab                role = 120
	roleTabList            role = 121
	roleTabPanel           role = 122
	roleToolbar            role = 127
	roleTree               role = 129
	roleTreeGrid           role = 130
	roleWindow             role = 133
)

type invalidKind uint8

const (
	invalidTrue invalidKind = 0
)

type live uint8

const (
	liveOff       live = 0
	livePolite    live = 1
	liveAssertive live = 2
)

type orientation uint8

const (
	orientationHorizontal orientation = 0
	orientationVertical   orientation = 1
)

type sortDirection uint8

const (
	sortDirectionAscending  sortDirection = 0
	sortDirectionDescending sortDirection = 1
	sortDirectionOther      sortDirection = 2
)

type popupKind uint8

const (
	popupMenu    popupKind = 0
	popupListbox popupKind = 1
	popupDialog  popupKind = 4
)

type action uint8

const (
	actionClick               action = 0
	actionFocus               action = 1
	actionCollapse            action = 3
	actionExpand              action = 4
	actionDecrement           action = 6
	actionIncrement           action = 7
	actionReplaceSelectedText action = 10
	actionSetTextSelection    action = 18
	actionSetValue            action = 20
)

// actionRequest owns the data copied from a native action request.
type actionRequest struct {
	snapshot  *actionSnapshot // bound at callback entry on worker threads
	target    uint64
	action    action
	value     string
	numeric   *float64
	selection *textSelection
}
