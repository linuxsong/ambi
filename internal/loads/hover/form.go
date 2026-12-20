package hover

import (
	"fmt"
	"slices"
	"strconv"

	"github.com/linuxsong/ambi/ui"
)

// The form's logical window size. Its content is taller than the window.
const (
	FormWidth  = 720
	FormHeight = 800
	// FormStops is the number of Tab stops in the form.
	FormStops = 40
)

// formFields are the form's text fields, in Tab order, by section.
var formFields = [...]struct{ section, id, label, value string }{
	{"Account", "name", "Full name", "Ada Lovelace"},
	{"Account", "email", "Email", "ada@example.com"},
	{"Account", "phone", "Phone", "+44 20 7946 0018"},
	{"Account", "company", "Company", "Analytical Engines Ltd"},
	{"Account", "title", "Job title", "Programmer"},
	{"Address", "street", "Street", "12 St James's Square"},
	{"Address", "city", "City", "London"},
	{"Address", "region", "Region", "Greater London"},
	{"Address", "postcode", "Postcode", "SW1Y 4JH"},
	{"Integrations", "api-key", "API key", "sk_live_51H8xY2cQ9"},
	{"Integrations", "webhook", "Webhook URL", "https://example.com/hooks/ambi"},
	{"Integrations", "slack", "Slack channel", "#releases"},
	{"Integrations", "repo", "Repository", "linuxsong/ambi"},
	{"Integrations", "branch", "Default branch", "main"},
	{"Integrations", "token-scope", "Token scope", "read:org, repo"},
}

var (
	countries  = []string{"United Kingdom", "France", "Germany", "Japan", "United States"}
	languages  = []string{"English", "Français", "Deutsch", "日本語"}
	checkboxes = [...]string{"Product updates", "Security alerts", "Weekly digest", "Mentions",
		"Comments", "Releases", "Billing", "Tips and tutorials"}
	switches = [...]string{"Two-factor authentication", "Compact layout", "Reduce motion", "Beta features"}
	sliders  = [...]struct {
		id, label     string
		value, lo, hi float32
	}{{"volume", "Notification volume", 60, 0, 100}, {"font-size", "Font size", 14, 10, 24},
		{"session", "Session timeout (min)", 30, 5, 120}, {"retention", "Log retention (days)", 14, 1, 90}}
	buttons = [...]string{"Save", "Reset", "Export", "Delete account"}
)

// Form is the window content of focus-form.
type Form struct {
	text      [len(formFields)]string
	country   int
	language  int
	checks    [len(checkboxes)]bool
	switches  [len(switches)]bool
	theme     string
	sliders   [len(sliders)]float32
	bio       string
	signature string
	clicks    int
}

// NewForm returns focus-form with its initial values.
func NewForm() *Form {
	f := &Form{theme: "system", bio: "Wrote the first published algorithm for a machine.",
		signature: "-- \nAda"}
	for i := range formFields {
		f.text[i] = formFields[i].value
	}
	f.checks = [len(checkboxes)]bool{true, true, false, true, true, false, true, false}
	f.switches = [len(switches)]bool{true, false, false, true}
	for i := range sliders {
		f.sliders[i] = sliders[i].value
	}
	return f
}

// Name returns the load's name, as internal/cmd/load knows it.
func (*Form) Name() string { return "focus-form" }

// Summary describes what the load showed.
func (f *Form) Summary() string {
	return fmt.Sprintf("focus-form: %d tab stops, %d clicks", FormStops, f.clicks)
}

// Render describes the window: the form, whose full ID is "form", in a
// scroll container.
func (f *Form) Render(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	form := ui.Div().ID("form").Column().Gap(12).OverflowYScroll().Grow(1).PaddingX(24).PaddingY(16)
	section := ""
	for i := range formFields {
		fd := &formFields[i]
		if fd.section != section {
			section = fd.section
			form.Child(ui.SectionHeader(section))
		}
		form.Child(ui.Field(fd.label, ui.TextField(fd.id, f.text[i]).
			OnChange(func(_ *ui.Cx, s string) { f.text[i] = s })))
		if fd.id == "postcode" {
			form.Child(ui.Field("Country", ui.SelectStrings("country", countries).SelectedKey(countries[f.country]).
				OnSelect(func(_ *ui.Cx, _ string, item string) {
					if i := slices.Index(countries, item); i >= 0 {
						f.country = i
					}
				})))
			form.Child(ui.Field("Language", ui.SelectStrings("language", languages).SelectedKey(languages[f.language]).
				OnSelect(func(_ *ui.Cx, _ string, item string) {
					if i := slices.Index(languages, item); i >= 0 {
						f.language = i
					}
				})))
		}
	}

	form.Child(ui.SectionHeader("Notifications"))
	checks := ui.Div().Row().FlexWrap().Gap(12)
	for i, label := range checkboxes {
		checks.Child(ui.Div().Width(300).Child(ui.Checkbox("check-"+strconv.Itoa(i), f.checks[i]).Text(label).
			OnToggle(func(_ *ui.Cx, v bool) { f.checks[i] = v })))
	}
	form.Child(checks)

	form.Child(ui.SectionHeader("Appearance"))
	for i, label := range switches {
		form.Child(ui.Checkbox("switch-"+strconv.Itoa(i), f.switches[i]).Switch().Text(label).
			OnToggle(func(_ *ui.Cx, v bool) { f.switches[i] = v }))
	}
	form.Child(ui.Field("Theme", ui.RadioGroup("theme", f.theme).Row().Gap(16).
		OnSelect(func(_ *ui.Cx, v string) { f.theme = v }).
		Child(ui.Radio("light", "light").Text("Light"), ui.Radio("dark", "dark").Text("Dark"),
			ui.Radio("system", "system").Text("System"))))
	for i := range sliders {
		s := &sliders[i]
		form.Child(ui.Field(s.label, ui.Slider(s.id, f.sliders[i], s.lo, s.hi).Step(1).Label(s.label).
			OnChange(func(_ *ui.Cx, v float32) { f.sliders[i] = v })))
	}

	form.Child(ui.SectionHeader("Profile"))
	form.Child(ui.Field("Bio", ui.TextArea("bio", f.bio).Rows(4).
		OnChange(func(_ *ui.Cx, s string) { f.bio = s })))
	form.Child(ui.Field("Signature", ui.TextArea("signature", f.signature).Rows(3).
		OnChange(func(_ *ui.Cx, s string) { f.signature = s })))

	actions := ui.Div().Row().Gap(8).PaddingY(8)
	for i, label := range buttons {
		b := ui.Button("button-"+strconv.Itoa(i), label).OnClick(func(*ui.Cx) { f.clicks++ })
		if i == 0 {
			b.Primary()
		}
		actions.Child(b)
	}
	form.Child(actions)
	return ui.Div().Column().Background(th.Background).Child(form)
}
