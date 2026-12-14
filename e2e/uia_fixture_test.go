package e2e

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/e2e/uiafixture"
	"github.com/linuxsong/ambi/ui"
)

// TestUIAFixtureSemanticIDsAndActions runs headlessly on all platforms so any
// semantic ID scoping mismatch between e2e/testdata/uia and
// e2e/uia_windows_test.go is caught locally before running the Windows VM.
func TestUIAFixtureSemanticIDsAndActions(t *testing.T) {
	h := ui.NewHeadless(uiafixture.NewView(), ui.HeadlessOptions{
		Width:  uiafixture.Width,
		Height: uiafixture.Height,
	})
	defer h.Close()

	c := h.Agent()
	if _, err := c.Hello(agent.HelloParams{Client: "uia-fixture-test", Capabilities: []string{agent.CapMutate}}); err != nil {
		t.Fatal(err)
	}
	obs, err := c.Observe(agent.ObserveParams{})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"status", "apply", "blocked", "sync", "notes", "secret", "volume"} {
		if obs.Tree.Find(id) == nil {
			t.Fatalf("missing unscoped semantic ID %q in uiafixture tree", id)
		}
		if obs.Tree.Find("root/"+id) != nil {
			t.Fatalf("unexpected scoped ID %q in uiafixture tree", "root/"+id)
		}
	}

	if st := obs.Tree.Find("status"); st.Label != "Clicks: 0" {
		t.Fatalf("initial status = %q, want Clicks: 0", st.Label)
	}
	if blocked := obs.Tree.Find("blocked"); !blocked.Disabled {
		t.Fatal("blocked button expected disabled=true")
	}
	if sync := obs.Tree.Find("sync"); sync.Checked == nil || *sync.Checked {
		t.Fatalf("initial sync checked = %v, want false", sync.Checked)
	}
	if notes := obs.Tree.Find("notes"); notes.Value != "initial" {
		t.Fatalf("initial notes = %q, want initial", notes.Value)
	}
	if secret := obs.Tree.Find("secret"); strings.Contains(secret.Value, uiafixture.SecretPlaintext) {
		t.Fatalf("secret leaked plaintext in Agent value: %q", secret.Value)
	}

	// Verify the same mutations exercised by TestWindowsUIA3OutOfProcessAcceptance.
	if _, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: "apply", Op: agent.OpActivate}); err != nil {
		t.Fatal(err)
	}
	obs, err = c.Observe(agent.ObserveParams{})
	if err != nil {
		t.Fatal(err)
	}
	if st := obs.Tree.Find("status"); st == nil || st.Label != "Clicks: 1" {
		t.Fatalf("status after apply = %+v, want Clicks: 1", st)
	}

	if _, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: "sync", Op: agent.OpActivate}); err != nil {
		t.Fatal(err)
	}
	obs, err = c.Observe(agent.ObserveParams{})
	if err != nil {
		t.Fatal(err)
	}
	if sync := obs.Tree.Find("sync"); sync == nil || sync.Checked == nil || !*sync.Checked {
		t.Fatalf("sync after toggle = %+v, want checked=true", sync)
	}

	if _, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: "notes", Op: agent.OpSetValue, Value: json.RawMessage(`"Hello UIA3"`)}); err != nil {
		t.Fatal(err)
	}
	obs, err = c.Observe(agent.ObserveParams{})
	if err != nil {
		t.Fatal(err)
	}
	if notes := obs.Tree.Find("notes"); notes == nil || notes.Value != "Hello UIA3" {
		t.Fatalf("notes after set_value = %+v, want Hello UIA3", notes)
	}

	if _, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: "volume", Op: agent.OpSetValue, Value: json.RawMessage(`"80"`)}); err != nil {
		t.Fatal(err)
	}
	obs, err = c.Observe(agent.ObserveParams{})
	if err != nil {
		t.Fatal(err)
	}
	if vol := obs.Tree.Find("volume"); vol == nil || vol.Value != "80" {
		t.Fatalf("volume after set_value = %+v, want 80", vol)
	}

	if errs := h.Errors(); len(errs) > 0 {
		t.Fatalf("headless errors: %v", errs)
	}
}
