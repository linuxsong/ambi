package core

// SemanticRole identifies the accessibility and inspection role of a node.
type SemanticRole string

const (
	// RoleNone indicates no explicit semantic role.
	RoleNone SemanticRole = ""
	// RoleGroup identifies a generic container group.
	RoleGroup SemanticRole = "group"
	// RoleText identifies static text content.
	RoleText SemanticRole = "statictext"
	// RoleTextField identifies an editable text input field.
	RoleTextField SemanticRole = "textfield"
	// RoleWindow identifies a top-level window.
	RoleWindow SemanticRole = "window"
)

func defaultSemanticRole(kind nodeKind) SemanticRole {
	switch kind {
	case kindText:
		return RoleText
	case kindEditableText:
		return RoleTextField
	case kindDiv, kindComponent, kindFunc:
		return RoleGroup
	case kindErrorBoundary, kindOverlay:
		return RoleNone
	default:
		return RoleNone
	}
}
