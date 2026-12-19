package main

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/linuxsong/ambi/ui"
)

var countries = []string{
	"Argentina", "Australia", "Brazil", "Canada", "China", "Denmark", "Egypt", "Finland", "France",
	"Germany", "India", "Italy", "Japan", "Kenya", "Mexico", "Netherlands", "New Zealand", "Norway",
	"Portugal", "South Korea", "Spain", "Sweden", "Switzerland", "United Kingdom", "United States",
}

var languages = []string{"C", "C++", "C#", "Go", "Haskell", "Java", "JavaScript", "Kotlin", "Python", "Ruby", "Rust", "Swift", "TypeScript", "Zig"}

type zoomPercent int

const (
	zoomHalf   zoomPercent = 50
	zoomActual zoomPercent = 100
	zoomDouble zoomPercent = 200
)

// formsPage shows form fields, dialogs and the input controls of D1042–D1044.
type formsPage struct {
	name, email string
	plan        string
	zoom        zoomPercent
	seats       float64
	notify      [3]bool // email, push, SMS
	period      string
	bold        bool
	italic      bool
	underline   bool
	country     int
	accentColor int
	language    string
	price       float64
	date        ui.Date
	clock       ui.TimeOfDay
	editing     bool // the edit dialog is open
	draft       string
	deleting    bool // the delete dialog is open
	unsaved     bool // the three-button unsaved changes dialog is open
	status      string

	languageFilter, countryQuery string
	countrySuggestions           []string
	searchStatus                 string

	themeColor     ui.Color
	highlightColor ui.Color
	highlightUnset bool
	toolbarColor   ui.Color
}

func newFormsPage() *formsPage {
	return &formsPage{plan: "team", zoom: zoomActual, seats: 5, notify: [3]bool{true, false, false}, period: "week",
		country: 9, price: 19.5, status: "No dialog result yet.",
		themeColor: ui.RGBA(0x2563eb, 0.85), highlightUnset: true, toolbarColor: ui.RGB(0x16a34a)}
}

func (p *formsPage) Render(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	card := func(title string, children ...ui.Element) *ui.DivElement {
		return ui.Div().Column().Gap(12).Padding(16).Background(th.Surface).Border(1, th.Border).Radius(10).
			Child(ui.Text(title).TextRole(ui.TextRoleHeadline)).Child(children...)
	}
	hint := func(text string) ui.Element {
		return ui.Text(text).TextRole(ui.TextRoleCaption).TextColor(th.TextMuted)
	}

	emailError := ""
	if p.email != "" && !strings.Contains(p.email, "@") {
		emailError = "Enter an address like name@example.com"
	}
	plan := ui.RadioGroup("plan", p.plan).Row().Gap(16).
		OnSelect(func(cx *ui.Cx, plan string) { p.plan = plan })
	for _, o := range []struct{ key, title string }{{"free", "Free"}, {"team", "Team"}, {"enterprise", "Enterprise"}} {
		plan.Child(ui.Radio(o.key, o.key).Text(o.title).Disabled(o.key == "enterprise"))
	}
	// Named enum values stay separate from the element IDs ("half-size", ...).
	zoom := ui.RadioGroup("zoom", p.zoom).Row().Gap(16).
		OnSelect(func(cx *ui.Cx, zoom zoomPercent) { p.zoom = zoom }).
		Child(
			ui.Radio("half-size", zoomHalf).Text("50%"),
			ui.Radio("actual-size", zoomActual).Text("100%"),
			ui.Radio("double-size", zoomDouble).Text("200%"),
		)
	fields := card("Fields",
		ui.SectionHeader("Profile").ID("sec-profile").MarginTop(0),
		ui.Field("Name", ui.TextField("name", p.name).OnChange(func(_ *ui.Cx, s string) { p.name = s }).Placeholder("Ada Lovelace")).Required().
			Description("Shown on your profile."),
		ui.Field("Email", ui.TextField("email", p.email).OnChange(func(_ *ui.Cx, s string) { p.email = s }).Placeholder("name@example.com")).
			Description("Used for receipts only.").Error(emailError),
		ui.SectionHeader("Subscription").ID("sec-subscription"),
		ui.Div().Row().Gap(32).FlexWrap().
			Child(ui.Field("Plan", plan).Description("Enterprise needs a sales contact.")).
			Child(ui.Field("Preview zoom", zoom).Description(fmt.Sprintf("Value is %d%% (enum distinct from radio IDs).", p.zoom))),
		ui.Field("Seats", ui.NumberField("seats", p.seats).Min(1).Max(50).Width(140).
			OnChange(func(cx *ui.Cx, v float64) { p.seats = v })),
		hint("Click a label to focus its control. Arrow keys move within the radio group; Up/Down, Page Up/Down and Home/End step the number."))

	// A "select all" checkbox over three options shows the mixed state.
	on := 0
	for _, v := range p.notify {
		if v {
			on++
		}
	}
	notify := ui.Div().Column().Gap(8).
		Child(ui.Checkbox("notify-all", on == len(p.notify)).Text("All notifications").Mixed(on > 0 && on < len(p.notify)).
			OnToggle(func(cx *ui.Cx, v bool) { p.notify = [3]bool{v, v, v} }))
	for i, title := range []string{"Email", "Push", "SMS"} {
		i := i
		notify.Child(ui.Checkbox("notify-"+strings.ToLower(title), p.notify[i]).Text(title).MarginLeft(24).
			OnToggle(func(cx *ui.Cx, v bool) { p.notify[i] = v }))
	}
	sample := ui.Span("The quick brown fox")
	if p.bold {
		sample = sample.Bold()
	}
	if p.italic {
		sample = sample.Italic()
	}
	if p.underline {
		sample = sample.Underline()
	}
	var styleKeys []string
	if p.bold {
		styleKeys = append(styleKeys, "bold")
	}
	if p.italic {
		styleKeys = append(styleKeys, "italic")
	}
	if p.underline {
		styleKeys = append(styleKeys, "underline")
	}
	choices := card("Choices",
		notify,
		ui.Div().Row().Gap(12).AlignItems(ui.Center).
			Child(ui.Segmented("period", p.period).Label("Period").
				Option("day", "Day").Option("week", "Week").Option("month", "Month").
				OnSelect(func(cx *ui.Cx, key string) { p.period = key })).
			Child(ui.Text("Showing one "+p.period).ID("period-value").TextColor(th.TextMuted)),
		ui.Div().Row().Gap(12).AlignItems(ui.Center).
			Child(ui.Segmented("style", "").Label("Text style").
				SelectedKeys(styleKeys).
				Add(
					ui.Segment("bold", "").Icon(ui.IconBold).Label("Bold").Tooltip("Bold"),
					ui.Segment("italic", "").Icon(ui.IconItalic).Label("Italic").Tooltip("Italic"),
					ui.Segment("underline", "").Icon(ui.IconUnderline).Label("Underline").Tooltip("Underline"),
				).
				OnToggle(func(cx *ui.Cx, key string, selected bool) {
					switch key {
					case "bold":
						p.bold = selected
					case "italic":
						p.italic = selected
					case "underline":
						p.underline = selected
					}
				})).
			Child(ui.Rich(sample).ID("sample")),
		hint("Arrow keys move within the segmented controls; Space or Enter toggles a multi-select segment."))

	// The app filters the combobox's suggestions.
	var suggestions []string
	for _, l := range languages {
		if q := strings.ToLower(p.language); q != "" && strings.HasPrefix(strings.ToLower(l), q) && !strings.EqualFold(l, p.language) {
			suggestions = append(suggestions, l)
		}
	}
	colors := []string{"Blue", "Blue Gray", "Blue Violet", "Amber", "Moss"}
	swatches := []uint32{0x2563EB, 0x64748B, 0x7C3AED, 0xD97706, 0x3F6212}
	accent := ui.SelectStrings("accent-color", colors).SelectedKey(colors[p.accentColor]).Searchable().Width(220).
		OptionContent(func(cx *ui.Cx, item string, state ui.OptionState) ui.Element {
			index := max(0, slices.Index(colors, item))
			row := ui.Row(
				ui.Div().Size(12).Shrink(0).Radius(3).Background(ui.RGB(swatches[index])),
				ui.Text(item).Truncate(),
			).Gap(8)
			if state.Highlighted {
				row.Child(ui.Text(fmt.Sprintf("#%06X", swatches[index])).TextColor(cx.Theme().TextMuted))
			}
			return row
		}).
		OnSelect(func(_ *ui.Cx, _ string, item string) {
			if i := slices.Index(colors, item); i >= 0 {
				p.accentColor = i
			}
		})
	pickers := card("Pickers",
		ui.Div().Row().Gap(16).FlexWrap().
			Child(ui.Field("Country", ui.SelectStrings("country", countries).SelectedKey(countries[p.country]).Searchable().Width(220).
				OnSelect(func(cx *ui.Cx, _ string, item string) {
					if i := slices.Index(countries, item); i >= 0 {
						p.country = i
					}
				}))).
			Child(ui.Field("Language", ui.Combobox("language", p.language, suggestions).
				OnChange(func(_ *ui.Cx, s string) { p.language = s }).
				Placeholder("Start typing…").Width(220))).
			Child(ui.Field("Price", ui.NumberField("price", p.price).Min(0).Max(1000).Step(0.5).Precision(2).Width(140).
				OnChange(func(cx *ui.Cx, v float64) { p.price = v }))).
			Child(ui.Field("Accent color", accent)),
		ui.Text(fmt.Sprintf("%s · %s · $%.2f", countries[p.country], orNone(p.language), p.price)).ID("pickers-value").
			TextColor(th.TextMuted),
		hint("Type to filter the countries, or press a letter on the closed list. Up/Down and Enter pick a language."))

	calendar := card("Date and time",
		ui.Div().Row().FlexWrap().Gap(32).AlignItems(ui.Start).Child(
			ui.Div().Column().Width(236).Gap(12).Child(
				ui.Field("Booking date", ui.DateField("booking-input", p.date).
					OnChange(func(_ *ui.Cx, date ui.Date) { p.date = date })),
				ui.Field("Booking time", ui.TimeField("booking-time", p.clock).ShowSeconds(true).
					OnChange(func(_ *ui.Cx, clock ui.TimeOfDay) { p.clock = clock }))),
			ui.Div().Column().Gap(8).Child(
				ui.Text("Booking calendar").TextRole(ui.TextRoleBodyStrong),
				ui.Calendar("booking-date", p.date).Label("Booking calendar").
					OnChange(func(_ *ui.Cx, date ui.Date) { p.date = date }))))

	dialogs := card("Dialogs",
		ui.Div().Row().Gap(8).FlexWrap().
			Child(ui.Button("edit", "Edit name…").OnClick(func(cx *ui.Cx) { p.editing, p.draft = true, p.name })).
			Child(ui.Button("delete", "Delete account…").OnClick(func(cx *ui.Cx) { p.deleting = true })).
			Child(ui.Button("unsaved", "Unsaved changes…").OnClick(func(cx *ui.Cx) { p.unsaved = true })),
		ui.Text(p.status).ID("dialog-status").TextColor(th.TextMuted),
		hint("Escape cancels, Enter confirms (not in the destructive dialog); the focus returns to the button."))
	if p.editing {
		dialogs.Child(ui.Dialog("rename").Title("Edit name").Message("Shown to the people you work with.").
			Content(ui.Field("Name", ui.TextField("name", p.draft).OnChange(func(_ *ui.Cx, s string) { p.draft = s })).Required()).
			ConfirmDisabled(strings.TrimSpace(p.draft) == "").
			Confirm("Save", func(cx *ui.Cx) { p.name, p.status = strings.TrimSpace(p.draft), "Saved the name." }).
			Cancel("Cancel", func(cx *ui.Cx) { p.status = "Kept the name." }).
			OnDismiss(func(cx *ui.Cx) { p.editing = false }))
	}
	if p.deleting {
		dialogs.Child(ui.AlertDialog("confirm-delete").Title("Delete account?").
			Message("Your projects and settings are removed. This cannot be undone.").
			Destructive().
			Confirm("Delete", func(cx *ui.Cx) { p.status = "Deleted the account." }).
			Cancel("Cancel", func(cx *ui.Cx) { p.status = "Kept the account." }).
			OnDismiss(func(cx *ui.Cx) { p.deleting = false }))
	}
	if p.unsaved {
		dialogs.Child(ui.Dialog("unsaved-changes").Title("Save changes before closing?").
			Message("Your draft has unsaved changes.").
			Confirm("Save", func(cx *ui.Cx) { p.status = "Saved the draft." }).
			Secondary("Don't Save", func(cx *ui.Cx) { p.status = "Discarded the draft." }).SecondaryDestructive().
			Cancel("Cancel", func(cx *ui.Cx) { p.status = "Kept editing the draft." }).
			DismissOnBackdrop(true).
			OnDismiss(func(cx *ui.Cx) { p.unsaved = false }))
	}

	filtered := strings.Join(searchMatches(languages, p.languageFilter), ", ")
	if filtered == "" {
		filtered = "No matching languages."
	}
	search := card("Search",
		ui.Field("Filter languages", ui.SearchField("filter-languages", p.languageFilter).
			OnChange(func(_ *ui.Cx, s string) { p.languageFilter = s }).
			Placeholder("Language name").OnSubmit(func(cx *ui.Cx) {
			p.searchStatus = fmt.Sprintf("Submitted %q", p.languageFilter)
		})),
		ui.Text(filtered).ID("filtered-languages").TextColor(th.TextMuted),
		ui.Field("Search countries", ui.SearchField("search-countries", p.countryQuery).
			Placeholder("Country name").Suggestions(p.countrySuggestions).
			OnChange(func(cx *ui.Cx, s string) { p.countryQuery = s; p.suggestCountries(cx, s) }).OnSubmit(func(cx *ui.Cx) {
			cx.CancelTask("country-suggestions")
			p.searchStatus = fmt.Sprintf("Submitted %q", p.countryQuery)
		})).Description("Pause to see matches. Use the arrow keys and Enter to choose a country."))
	if p.searchStatus != "" {
		search.Child(ui.Text(p.searchStatus).ID("search-status").TextColor(th.TextMuted))
	}

	colorSwatches := []ui.ColorSwatch{
		{Color: ui.RGB(0x2563eb), Label: "Blue"},
		{Color: ui.RGB(0x16a34a), Label: "Green"},
		{Color: ui.RGB(0xdc2626), Label: "Red"},
		{Color: ui.RGBA(0x9333ea, 0.65), Label: "Translucent purple"},
	}
	colorCard := card("Colors",
		ui.Div().Row().FlexWrap().Gap(24).AlignItems(ui.Start).Child(
			ui.Div().Column().Width(248).Gap(12).Child(
				ui.Field("Theme accent", ui.ColorField("theme-color", p.themeColor).
					Alpha(true).Swatches(colorSwatches...).
					OnChange(func(_ *ui.Cx, c ui.Color) { p.themeColor = c })),
				ui.Field("Text highlight", ui.ColorField("highlight-color", p.highlightColor).
					Unset(p.highlightUnset).Placeholder("Automatic").Alpha(true).
					Swatches(colorSwatches...).
					OnChange(func(_ *ui.Cx, c ui.Color) { p.highlightColor, p.highlightUnset = c, false }).
					OnClear(func(*ui.Cx) { p.highlightUnset, p.highlightColor = true, ui.Transparent })),
				ui.Div().Row().AlignItems(ui.Center).Gap(8).Child(
					ui.Text("Compact swatch").TextColor(th.TextMuted),
					ui.ColorField("toolbar-color", p.toolbarColor).Label("Compact color").
						Compact(true).Swatches(colorSwatches...).
						OnChange(func(_ *ui.Cx, c ui.Color) { p.toolbarColor = c }),
				),
			),
			ui.Div().Column().Gap(8).Child(
				ui.Text("Inline color picker").TextRole(ui.TextRoleBodyStrong),
				ui.ColorPicker("inline-color", p.themeColor).Alpha(true).Swatches(colorSwatches...).
					OnChange(func(_ *ui.Cx, c ui.Color) { p.themeColor = c }),
			),
		),
	)
	return ui.Div().ID("forms").Column().Gap(16).Child(fields, choices, calendar, pickers, dialogs, search, colorCard)
}

func searchMatches(items []string, query string) []string {
	query = strings.ToLower(strings.TrimSpace(query))
	var matches []string
	for _, item := range items {
		if strings.Contains(strings.ToLower(item), query) {
			matches = append(matches, item)
		}
	}
	return matches
}

func (p *formsPage) suggestCountries(cx *ui.Cx, query string) {
	p.countrySuggestions = nil
	if strings.TrimSpace(query) == "" {
		cx.CancelTask("country-suggestions")
		return
	}
	cx.Task("country-suggestions", func(ctx context.Context) func(*ui.Cx) {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(200 * time.Millisecond):
		}
		matches := searchMatches(countries, query)
		return func(*ui.Cx) { p.countrySuggestions = matches }
	})
}

func orNone(s string) string {
	if s == "" {
		return "no language"
	}
	return s
}
