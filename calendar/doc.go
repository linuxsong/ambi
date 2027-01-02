// Package calendar provides Gregorian calendar value types, localized strings,
// midnight clock injection, single-month calendars, and segmented time input controls.
//
// Calendar selection is controlled by the value passed to Calendar. Navigation
// changes its visible month without changing that value; OnChange reports user
// selection so the caller can render the new value. A new Key resets private
// navigation state to the externally supplied value and constraints.
package calendar
