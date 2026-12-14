package ui

import (
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestTitleBarAnonymousDisabledControls(t *testing.T) {
	h := NewHeadless(newView(func(*Cx) Element {
		return Div().Row().MovesWindow().Height(44).AlignItems(Center).Gap(12).Child(
			Button("", "Save").Disabled(true),
			Checkbox("", false).Disabled(true),
			Div().Role(RoleGroup).Size(20).Disabled(true),
		)
	}), HeadlessOptions{Width: 360, Height: 160, TitleBar: TitleBarOverlay, TitleBarArea: TitleBarArea{Height: 44}})
	defer h.Close()
	noErrors(t, h)
	for _, tc := range []struct {
		role Role
		want platform.WindowRegion
	}{
		{RoleButton, platform.WindowRegionClient},
		{RoleCheckbox, platform.WindowRegionClient},
		{RoleGroup, platform.WindowRegionMove},
	} {
		r, ok := findNodeRect(h, func(n *node) bool { return n.id == "" && n.disabled && n.role == tc.role })
		if !ok {
			t.Fatalf("missing disabled anonymous %s", tc.role)
		}
		checkWindowRegionAndPress(t, h, string(tc.role), r.Center(), tc.want, "")
	}
}
