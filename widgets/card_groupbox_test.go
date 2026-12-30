package widgets_test

import (
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
	"github.com/linuxsong/ambi/widgets"
)

func TestCardFocusRoleButtonElevationAndGroupBox(t *testing.T) {
	t.Parallel()

	actCard := core.NewAction("card.open", core.Interact)
	clickHits := 0
	actionHits := 0
	cardRef := core.NewRef()
	gbRef := core.NewRef()
	cardGK := core.NewGlobalKey()
	gbGK := core.NewGlobalKey()

	app := core.NewApp()
	app.On(actCard.Handle(func(*core.Cx) error {
		actionHits++
		return nil
	}))

	h := dev.NewHeadlessApp(
		app,
		dev.WithSize(360, 480),
		dev.WithVerifyIncremental(true),
		dev.WithRoot(core.Column(
			// 1. Plain display Card with empty Label("") -> must NOT emit empty RoleGroup.
			widgets.Card(core.Text("DisplayBody")).ID("card-plain").Label("").Element(),
			// 2. Plain display Card with non-empty Label -> emits RoleGroup.
			widgets.Card(core.Text("NamedBody")).ID("card-named").Label("Summary").Elevated(true).Element(),
			// 3. Interactive-only Card (focusable, no RoleButton).
			widgets.Card(core.Text("FocusOnly")).ID("card-inter").Interactive(true).Element(),
			// 4. Clickable Card with explicit Label("") blocking collectText.
			widgets.Card().Child(core.Text("HiddenFromLabel")).ID("card-click-empty").
				OnClick(func(*core.Cx) { clickHits++ }).Label("").
				Ref(cardRef).Private().ScopeID("cs").Key("ck").GlobalKey(cardGK).
				Paint(core.PaintBindings{}).Style(core.NewStyle().MinHeight(24).Build()).Element(),
			// 5. Action Card + Disabled Card.
			widgets.Card(core.Text("Open Card")).ID("card-act").Action(actCard).Element(),
			widgets.Card(core.Text("Disabled Card")).ID("card-dis").OnClick(func(*core.Cx) { clickHits++ }).Disabled(true).Element(),
			// 6. GroupBox (Outline + Title + Description + HeaderTrailing + Footer).
			widgets.GroupBox("Account", core.Text("Body Item")).
				ID("gb-main").
				Variant(widgets.GroupBoxOutline).
				Description("Manage credentials").
				HeaderTrailing(core.Div().ID("gb-trail").Child(core.Text("Edit"))).
				Footer("Changes apply immediately").
				Child(core.Text("Second Item")).
				Ref(gbRef).Private().ScopeID("gs").Key("gk").GlobalKey(gbGK).
				Paint(core.PaintBindings{}).Style(core.NewStyle().Margin(2).Build()).Element(),
			// 7. GroupBox (Filled + Label("") must NOT fall back to title; out-of-range variant normalizes).
			widgets.GroupBox("SuppressedTitle", core.Text("FilledBody")).
				ID("gb-filled").
				ScopeID("gbf").
				Variant(widgets.GroupBoxFilled).
				Label("").Element(),
			widgets.GroupBox("FallbackVariant", core.Text("FB")).
				ID("gb-fb").
				Variant(widgets.GroupBoxVariant(99)).Element(),
		)),
	)
	defer h.Close()

	st := h.SemanticTree()

	// 1. Plain Card with Label("") does NOT get an explicit RoleGroup from Card.
	// Note: because it has an explicit ID("card-plain"), core exports the node with default RoleGroup;
	// verify its Label is empty and no RoleButton is assigned.
	plainNode, ok := st.Find("card-plain")
	if !ok || plainNode.Role() != core.RoleGroup || plainNode.Label() != "" {
		t.Fatalf("card-plain mismatch: ok=%v role=%q label=%q", ok, plainNode.Role(), plainNode.Label())
	}
	// Verify anonymous Card with Label("") emits zero RoleGroup wrapper (transparent splice).
	hAnon := dev.NewHeadless(
		widgets.Card(core.Text("OnlyText")).Label("").Element(),
		dev.WithSize(200, 100),
		dev.WithVerifyIncremental(true),
	)
	defer hAnon.Close()
	for node := range hAnon.SemanticTree().Root().Descendants() {
		if node.Role() == core.RoleGroup {
			t.Fatalf("anonymous display Card with Label(\"\") must not emit empty RoleGroup, got %+v", node)
		}
	}

	// 2. Elevated named Card.
	namedNode, ok := st.Find("card-named")
	if !ok || namedNode.Role() != core.RoleGroup || namedNode.Label() != "Summary" {
		t.Fatalf("card-named mismatch: ok=%v role=%q label=%q", ok, namedNode.Role(), namedNode.Label())
	}
	elevInfo, err := dev.Inspect(h, "card-named")
	if err != nil {
		t.Fatalf("Inspect(card-named): %v", err)
	}
	if elevInfo.Style.Elevation != core.ElevationRaised {
		t.Fatalf("card-named elevation = %v, want ElevationRaised", elevInfo.Style.Elevation)
	}

	// 3. Interactive-only Card is focusable without RoleButton.
	interInfo, err := dev.Inspect(h, "card-inter")
	if err != nil {
		t.Fatalf("Inspect(card-inter): %v", err)
	}
	if !interInfo.Focusable {
		t.Fatal("Interactive(true) Card must be focusable")
	}
	interSem, ok := st.Find("card-inter")
	if !ok || interSem.Role() == core.RoleButton {
		t.Fatalf("Interactive-only Card must not become RoleButton: role=%q", interSem.Role())
	}

	// 4. Clickable Card with explicit Label("") blocks collectText and triggers OnClick.
	clickSem, ok := st.Find("cs/card-click-empty")
	if !ok || clickSem.Role() != core.RoleButton || clickSem.Label() != "" || !clickSem.Private() {
		t.Fatalf("card-click-empty mismatch: ok=%v role=%q label=%q priv=%v", ok, clickSem.Role(), clickSem.Label(), clickSem.Private())
	}
	if !cardRef.NodeID().Valid() {
		t.Fatal("cardRef must bind to Card root")
	}
	if err := h.ClickPath("cs/card-click-empty"); err != nil {
		t.Fatalf("ClickPath(cs/card-click-empty): %v", err)
	}
	if clickHits != 1 {
		t.Fatalf("clickHits = %d, want 1", clickHits)
	}

	// 5. Action Card activates via click; Disabled Card is unfocusable and ignores click.
	actSem, ok := st.Find("card-act")
	if !ok || actSem.Role() != core.RoleButton || actSem.Label() != "Open Card" {
		t.Fatalf("card-act mismatch: ok=%v role=%q label=%q", ok, actSem.Role(), actSem.Label())
	}
	if err := h.Click("card-act"); err != nil {
		t.Fatalf("Click(card-act): %v", err)
	}
	if actionHits != 1 {
		t.Fatalf("actionHits = %d, want 1", actionHits)
	}
	disSem, ok := st.Find("card-dis")
	if !ok || !disSem.Disabled() || disSem.Role() != core.RoleButton {
		t.Fatalf("card-dis mismatch: ok=%v disabled=%v role=%q", ok, disSem.Disabled(), disSem.Role())
	}
	if err := h.Click("card-dis"); err != nil {
		t.Fatalf("Click(card-dis): %v", err)
	}
	if clickHits != 1 {
		t.Fatalf("disabled Card fired click: clickHits=%d, want 1", clickHits)
	}

	// 6. GroupBox exports RoleGroup with title & description ONCE across the entire semantic subtree,
	// while preserving HeaderTrailing and Footer semantics.
	gbSem, ok := st.Find("gs/gb-main")
	if !ok || gbSem.Role() != core.RoleGroup || gbSem.Label() != "Account" || gbSem.Description() != "Manage credentials" || !gbSem.Private() {
		t.Fatalf("gb-main mismatch: ok=%v role=%q label=%q desc=%q priv=%v",
			ok, gbSem.Role(), gbSem.Label(), gbSem.Description(), gbSem.Private())
	}
	if !gbRef.NodeID().Valid() {
		t.Fatal("gbRef must bind to GroupBox root")
	}
	titleCount, descCount, trailFound, footerFound := 0, 0, false, false
	if gbSem.Label() == "Account" {
		titleCount++
	}
	if gbSem.Description() == "Manage credentials" {
		descCount++
	}
	for node := range gbSem.Descendants() {
		if node.Label() == "Account" {
			titleCount++
		}
		if node.Label() == "Manage credentials" || node.Description() == "Manage credentials" {
			descCount++
		}
		if node.ID() == "gs/gb-trail" {
			trailFound = true
		}
		if node.Role() == core.RoleText && node.Label() == "Changes apply immediately" {
			footerFound = true
		}
	}
	if titleCount != 1 || descCount != 1 || !trailFound || !footerFound {
		t.Fatalf("GroupBox semantic deduplication mismatch: titleCount=%d descCount=%d trail=%v footer=%v",
			titleCount, descCount, trailFound, footerFound)
	}

	// 7. GroupBox with explicit Label("") does NOT fall back to title;
	// verify GroupBoxFilled body gets ColorSurface background while GroupBoxOutline body stays transparent.
	gbFilled, ok := st.Find("gbf/gb-filled")
	if !ok || gbFilled.Role() != core.RoleGroup || gbFilled.Label() != "" {
		t.Fatalf("gb-filled with Label(\"\") fell back to title: ok=%v role=%q label=%q", ok, gbFilled.Role(), gbFilled.Label())
	}
	outlineBody, err := dev.InspectPath(h, "gs/~div[2]")
	if err != nil {
		t.Fatalf("InspectPath(gs/~div[2] outline body): %v", err)
	}
	if outlineBody.Style.BorderWidths[0] != 1 || outlineBody.Style.Background.A != 0 {
		t.Fatalf("GroupBoxOutline body mismatch: border=%v bg=%+v, want border=1 transparent bg",
			outlineBody.Style.BorderWidths, outlineBody.Style.Background)
	}
	filledBody, err := dev.InspectPath(h, "gbf/~div[2]")
	if err != nil {
		t.Fatalf("InspectPath(gbf/~div[2] filled body): %v", err)
	}
	wantSurface := core.ColorSurface.Resolve(core.LightTheme())
	if filledBody.Style.BorderWidths[0] != 1 || filledBody.Style.Background != wantSurface {
		t.Fatalf("GroupBoxFilled body mismatch: border=%v bg=%+v, want border=1 bg=%+v",
			filledBody.Style.BorderWidths, filledBody.Style.Background, wantSurface)
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental: %v", err)
	}
}
