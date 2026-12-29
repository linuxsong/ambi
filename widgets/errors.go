package widgets

import "errors"

// Sentinel errors surfaced via core.Fail / core.ErrorBoundary when widget
// runtime invariants are violated.
var (
	// ErrRadioOutsideGroup is reported when a Radio is rendered without an
	// enclosing RadioGroup in its ancestor chain.
	ErrRadioOutsideGroup = errors.New("widgets: Radio must be placed inside a RadioGroup")
	// ErrRadioTypeMismatch is reported when a Radio's value type T does not
	// match the enclosing RadioGroup's value type.
	ErrRadioTypeMismatch = errors.New("widgets: Radio value type does not match enclosing RadioGroup")
	// ErrRadioUncomparableValue is reported when a RadioGroup selected value or
	// Radio option value holds a dynamically uncomparable value at runtime.
	ErrRadioUncomparableValue = errors.New("widgets: Radio value is not comparable at runtime")
)
