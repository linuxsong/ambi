// Package uiafixture defines the shared ambi view used by the e2e Windows UIA3
// fixture binary (e2e/testdata/uia) and cross-platform headless unit tests so
// semantic IDs, labels, and state transitions stay locked to a single source.
package uiafixture

import (
	"fmt"

	"github.com/linuxsong/ambi/ui"
)

const (
	Width  = 420
	Height = 380

	SecretPlaintext = "top-secret-value"
)

// ActivateAction asks the fixture process to activate its own top-level window
// from inside the target process rather than relying on cross-process
// SetForegroundWindow.
var ActivateAction = ui.NewAction("uia.activate", ui.Interact)

// View is the deterministic widget set exercised by UIA3 acceptance tests.
type View struct {
	clicks  int
	checked bool
	notes   string
	secret  string
	volume  float32
}

// NewView returns a UIA fixture view initialized with known deterministic state.
func NewView() *View {
	return &View{
		notes:  "initial",
		secret: SecretPlaintext,
		volume: 35,
	}
}

// Render implements ui.View. The root container intentionally omits an explicit
// ID so child widgets keep stable unscoped semantic IDs ("status", "apply",
// "blocked", "sync", "notes", "secret", "volume").
func (v *View) Render(*ui.Cx) ui.Element {
	return ui.Div().Column().Padding(16).Gap(10).
		Child(ui.Text(fmt.Sprintf("Clicks: %d", v.clicks)).ID("status")).
		Child(ui.Button("apply", "Apply").OnClick(func(*ui.Cx) {
			v.clicks++
		})).
		Child(ui.Button("blocked", "Blocked").Disabled(true)).
		Child(ui.Checkbox("sync", v.checked).Text("Enable sync").OnToggle(func(_ *ui.Cx, on bool) {
			v.checked = on
		})).
		Child(ui.TextField("notes", v.notes).OnChange(func(_ *ui.Cx, s string) {
			v.notes = s
		}).Label("Notes").Width(260)).
		Child(ui.TextField("secret", v.secret).OnChange(func(_ *ui.Cx, s string) {
			v.secret = s
		}).Label("Secret").Secure().Width(260)).
		Child(ui.Slider("volume", v.volume, 0, 100).Step(1).Width(260).Label("Volume").OnChange(func(_ *ui.Cx, value float32) {
			v.volume = value
		}))
}
