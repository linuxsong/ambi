package widgets

import (
	"errors"
	"fmt"

	"github.com/linuxsong/ambi/core"
)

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

	// ErrAccordionInvalidHeadingLevel is reported via core.Fail when Accordion.HeadingLevel
	// is called with a level outside the valid WAI-ARIA heading range 1..6.
	// It wraps core.ErrInvalidInput.
	ErrAccordionInvalidHeadingLevel = fmt.Errorf("widgets: Accordion HeadingLevel must be in 1..6: %w", core.ErrInvalidInput)

	// ErrAccordionDuplicateKey is reported via core.Fail when two or more non-nil
	// AccordionItem entries in the same Accordion share the same logical key.
	// It wraps core.ErrInvalidInput.
	ErrAccordionDuplicateKey = fmt.Errorf("widgets: Accordion item keys must be unique: %w", core.ErrInvalidInput)
)
