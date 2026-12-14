package ui

import (
	"testing"

	"github.com/linuxsong/ambi/agent"
)

func TestValueTextPrivacy(t *testing.T) {
	const text = "十一月"
	password := "secret"
	view := newView(func(cx *Cx) Element {
		public := Div().ID("public").Role(RoleSpinButton).Value("11")
		public.attrs().valueText = text
		private := Div().ID("private").Role(RoleSpinButton).Value("11").Private()
		private.attrs().valueText = text
		secure := TextField("password", password).Secure()
		secure.attrs().valueText = password
		return Div().Column().Child(public, private, secure)
	})
	h := headless(t, view)
	h.Run(func(a *App) { a.SetAgentCapability(Sensitive) })
	for _, capability := range []string{agent.CapRead, agent.CapSensitive} {
		c := hello(t, h, capability)
		result, err := c.Observe(agent.ObserveParams{})
		must(t, err)
		if n := result.Tree.Find("public"); n == nil || n.Value != "11" || n.ValueText != text {
			t.Errorf("%s: public value = %+v", capability, n)
		}
		value, valueText := "", ""
		if capability == agent.CapSensitive {
			value, valueText = "11", text
		}
		if n := result.Tree.Find("private"); n == nil || n.Value != value || n.ValueText != valueText {
			t.Errorf("%s: private value = %+v", capability, n)
		}
		if n := result.Tree.Find("password"); n == nil || !n.Secure || n.Value != "" || n.ValueText != "" {
			t.Errorf("%s: password semantics = %+v", capability, n)
		}
	}
	ax := presentAX(t, h)
	if n := findAX(ax, "private"); n == nil || n.Value != "11" || n.ValueText != text {
		t.Errorf("private accessibility value = %+v", n)
	}
	if n := findAX(ax, "password"); n == nil || !n.Secure || n.Value != "" || n.ValueText != "" {
		t.Errorf("password accessibility semantics = %+v", n)
	}
}
