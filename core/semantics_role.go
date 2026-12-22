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
	// RoleWindow identifies a top-level window.
	RoleWindow SemanticRole = "window"
)

type nodeKind uint8

const (
	kindDiv nodeKind = iota
	kindText
	kindComponent
	kindFunc
	kindErrorBoundary
)

func defaultSemanticRole(kind nodeKind) SemanticRole {
	switch kind {
	case kindText:
		return RoleText
	case kindDiv, kindComponent, kindFunc, kindErrorBoundary:
		return RoleGroup
	default:
		return RoleNone
	}
}

func kindTagName(kind nodeKind) string {
	switch kind {
	case kindDiv:
		return "div"
	case kindText:
		return "text"
	case kindComponent:
		return "component"
	case kindFunc:
		return "func"
	case kindErrorBoundary:
		return "errorboundary"
	default:
		return "node"
	}
}
