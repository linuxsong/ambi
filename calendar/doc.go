// Package calendar provides Gregorian calendar value types, localized strings,
// midnight clock injection, single-month calendars, segmented date input with a
// non-modal calendar popover, and segmented time input controls.
//
// Calendar selection is controlled by the value passed to Calendar. Navigation
// changes its visible month without changing that value; OnChange reports user
// selection so the caller can render the new value.
//
// DateField and TimeField keep unparsed or invalid drafts in place without
// clamping or mutating the committed external value; OnChange reports only
// complete valid values or full clears, while OnDraftChange reports pending
// draft transitions. Dynamic constraint, locale, or mode changes revalidate and
// reconcile draft state without auto-committing. DateField opens its non-modal
// calendar popover from the trigger button or Alt+Down, settles any pending
// draft before opening, isolates enclosing FieldContext inside the popup, and
// dismisses cleanly on selection, Escape, outside clicks, hiding, or disabling.
// A new Key resets private navigation, draft, and popup state to the externally
// supplied value and constraints.
package calendar
