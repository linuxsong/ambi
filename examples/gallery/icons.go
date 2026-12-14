package main

import (
	"fmt"

	"github.com/linuxsong/ambi/ui"
)

type iconEntry struct {
	id, name string
	icon     ui.IconName
}

type iconGroup struct {
	id, title string
	items     []iconEntry
}

var builtInIconGroups = []iconGroup{
	{
		id:    "navigation",
		title: "Navigation & direction",
		items: []iconEntry{
			{"chevron-down", "ChevronDown", ui.IconChevronDown},
			{"chevron-up", "ChevronUp", ui.IconChevronUp},
			{"chevron-left", "ChevronLeft", ui.IconChevronLeft},
			{"chevron-right", "ChevronRight", ui.IconChevronRight},
			{"chevrons-left", "ChevronsLeft", ui.IconChevronsLeft},
			{"chevrons-right", "ChevronsRight", ui.IconChevronsRight},
			{"arrow-left", "ArrowLeft", ui.IconArrowLeft},
			{"arrow-right", "ArrowRight", ui.IconArrowRight},
			{"arrow-up", "ArrowUp", ui.IconArrowUp},
			{"arrow-down", "ArrowDown", ui.IconArrowDown},
			{"home", "Home", ui.IconHome},
			{"external-link", "ExternalLink", ui.IconExternalLink},
			{"menu", "Menu", ui.IconMenu},
			{"more", "More", ui.IconMore},
			{"more-vertical", "MoreVertical", ui.IconMoreVertical},
			{"grip", "Grip", ui.IconGrip},
			{"sidebar", "Sidebar", ui.IconSidebar},
		},
	},
	{
		id:    "files",
		title: "Files & editing",
		items: []iconEntry{
			{"plus", "Plus", ui.IconPlus},
			{"minus", "Minus", ui.IconMinus},
			{"close", "Close", ui.IconClose},
			{"check", "Check", ui.IconCheck},
			{"search", "Search", ui.IconSearch},
			{"trash", "Trash", ui.IconTrash},
			{"edit", "Edit", ui.IconEdit},
			{"folder", "Folder", ui.IconFolder},
			{"folder-open", "FolderOpen", ui.IconFolderOpen},
			{"file", "File", ui.IconFile},
			{"calendar", "Calendar", ui.IconCalendar},
			{"save", "Save", ui.IconSave},
			{"copy", "Copy", ui.IconCopy},
			{"cut", "Cut", ui.IconCut},
			{"paste", "Paste", ui.IconPaste},
			{"undo", "Undo", ui.IconUndo},
			{"redo", "Redo", ui.IconRedo},
			{"download", "Download", ui.IconDownload},
			{"upload", "Upload", ui.IconUpload},
			{"refresh", "Refresh", ui.IconRefresh},
			{"filter", "Filter", ui.IconFilter},
			{"sort", "Sort", ui.IconSort},
			{"share", "Share", ui.IconShare},
			{"link", "Link", ui.IconLink},
			{"paperclip", "Paperclip", ui.IconPaperclip},
			{"rotate-clockwise", "RotateClockwise", ui.IconRotateClockwise},
			{"document", "Document", ui.IconDocument},
			{"close-circle", "CloseCircle", ui.IconCloseCircle},
			{"image", "Image", ui.IconImage},
			{"print", "Print", ui.IconPrint},
			{"folder-add", "FolderAdd", ui.IconFolderAdd},
			{"text", "Text", ui.IconText},
			{"plus-circle", "PlusCircle", ui.IconPlusCircle},
			{"history", "History", ui.IconHistory},
		},
	},
	{
		id:    "status",
		title: "Interface & status",
		items: []iconEntry{
			{"info", "Info", ui.IconInfo},
			{"warning", "Warning", ui.IconWarning},
			{"error", "Error", ui.IconError},
			{"check-circle", "CheckCircle", ui.IconCheckCircle},
			{"help", "Help", ui.IconHelp},
			{"settings", "Settings", ui.IconSettings},
			{"user", "User", ui.IconUser},
			{"bell", "Bell", ui.IconBell},
			{"lock", "Lock", ui.IconLock},
			{"unlock", "Unlock", ui.IconUnlock},
			{"eye", "Eye", ui.IconEye},
			{"eye-off", "EyeOff", ui.IconEyeOff},
			{"star", "Star", ui.IconStar},
			{"pin", "Pin", ui.IconPin},
			{"bookmark", "Bookmark", ui.IconBookmark},
			{"clock", "Clock", ui.IconClock},
			{"zoom-in", "ZoomIn", ui.IconZoomIn},
			{"zoom-out", "ZoomOut", ui.IconZoomOut},
			{"maximize", "Maximize", ui.IconMaximize},
			{"minimize", "Minimize", ui.IconMinimize},
			{"shopping-cart", "ShoppingCart", ui.IconShoppingCart},
			{"location", "Location", ui.IconLocation},
			{"globe", "Globe", ui.IconGlobe},
			{"book", "Book", ui.IconBook},
			{"wrench", "Wrench", ui.IconWrench},
			{"map", "Map", ui.IconMap},
			{"sun", "Sun", ui.IconSun},
			{"moon", "Moon", ui.IconMoon},
			{"ban", "Ban", ui.IconBan},
			{"palette", "Palette", ui.IconPalette},
			{"keyboard", "Keyboard", ui.IconKeyboard},
			{"shield", "Shield", ui.IconShield},
			{"sliders", "Sliders", ui.IconSliders},
		},
	},
	{
		id:    "media",
		title: "Media & text",
		items: []iconEntry{
			{"play", "Play", ui.IconPlay},
			{"pause", "Pause", ui.IconPause},
			{"volume", "Volume", ui.IconVolume},
			{"volume-mute", "VolumeMute", ui.IconVolumeMute},
			{"bold", "Bold", ui.IconBold},
			{"italic", "Italic", ui.IconItalic},
			{"underline", "Underline", ui.IconUnderline},
			{"code", "Code", ui.IconCode},
			{"camera", "Camera", ui.IconCamera},
			{"microphone", "Microphone", ui.IconMicrophone},
			{"stop", "Stop", ui.IconStop},
			{"video", "Video", ui.IconVideo},
			{"skip-next", "SkipNext", ui.IconSkipNext},
			{"skip-previous", "SkipPrevious", ui.IconSkipPrevious},
			{"fast-forward", "FastForward", ui.IconFastForward},
			{"repeat", "Repeat", ui.IconRepeat},
			{"shuffle", "Shuffle", ui.IconShuffle},
			{"rewind", "Rewind", ui.IconRewind},
			{"text-align-start", "TextAlignStart", ui.IconTextAlignStart},
			{"text-align-center", "TextAlignCenter", ui.IconTextAlignCenter},
			{"text-align-end", "TextAlignEnd", ui.IconTextAlignEnd},
		},
	},
	{
		id:    "communication",
		title: "Communication & people",
		items: []iconEntry{
			{"heart", "Heart", ui.IconHeart},
			{"mail", "Mail", ui.IconMail},
			{"phone", "Phone", ui.IconPhone},
			{"thumbs-up", "ThumbsUp", ui.IconThumbsUp},
			{"send", "Send", ui.IconSend},
			{"reply", "Reply", ui.IconReply},
			{"log-out", "LogOut", ui.IconLogOut},
			{"emoji", "Emoji", ui.IconEmoji},
			{"user-add", "UserAdd", ui.IconUserAdd},
			{"flag", "Flag", ui.IconFlag},
			{"thumbs-down", "ThumbsDown", ui.IconThumbsDown},
			{"forward-message", "ForwardMessage", ui.IconForwardMessage},
			{"phone-off", "PhoneOff", ui.IconPhoneOff},
			{"reply-all", "ReplyAll", ui.IconReplyAll},
			{"users", "Users", ui.IconUsers},
			{"message", "Message", ui.IconMessage},
		},
	},
	{
		id:    "layout",
		title: "Layout & view",
		items: []iconEntry{
			{"list", "List", ui.IconList},
			{"grid-view", "GridView", ui.IconGridView},
			{"sidebar-end", "SidebarEnd", ui.IconSidebarEnd},
			{"panel-bottom", "PanelBottom", ui.IconPanelBottom},
			{"dashboard", "Dashboard", ui.IconDashboard},
		},
	},
}

var directionalIconAliases = []iconEntry{
	{"chevron-backward", "ChevronBackward", ui.IconChevronBackward},
	{"chevron-forward", "ChevronForward", ui.IconChevronForward},
	{"arrow-backward", "ArrowBackward", ui.IconArrowBackward},
	{"arrow-forward", "ArrowForward", ui.IconArrowForward},
}

// iconsPage showcases all 126 built-in vector icons and 4 RTL directional aliases.
type iconsPage struct{}

func newIconsPage() *iconsPage { return &iconsPage{} }

func (p *iconsPage) Render(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	cell := func(entry iconEntry) *ui.DivElement {
		return ui.Div().ID(entry.id).Column().AlignItems(ui.Center).JustifyContent(ui.Center).
			Width(104).PaddingY(8).PaddingX(6).Gap(6).
			Background(th.Surface).Border(1, th.Border).Radius(8).
			Child(ui.Icon(entry.icon).FontSize(20).Label(entry.name)).
			Child(ui.Text(entry.name).FontSize(11).TextColor(th.TextMuted))
	}

	total := 0
	for _, g := range builtInIconGroups {
		total += len(g.items)
	}
	root := ui.Div().ID("icons").Column().Gap(16).
		Child(ui.Text(fmt.Sprintf("%d built-in vector icons + %d RTL directional aliases (24×24 grid).",
			total, len(directionalIconAliases))).ID("summary").TextColor(th.TextMuted))

	aliases := ui.Div().ID("directional").Row().FlexWrap().Gap(8)
	for _, entry := range directionalIconAliases {
		aliases.Child(cell(entry))
	}
	root.Child(ui.Div().Column().Gap(8).
		Child(ui.Text("Directional aliases (mirror automatically in RTL)").TextRole(ui.TextRoleHeadline)).
		Child(aliases))

	for _, g := range builtInIconGroups {
		grid := ui.Div().ID(g.id).Row().FlexWrap().Gap(8)
		for _, entry := range g.items {
			grid.Child(cell(entry))
		}
		root.Child(ui.Div().Column().Gap(8).
			Child(ui.Text(fmt.Sprintf("%s (%d)", g.title, len(g.items))).TextRole(ui.TextRoleHeadline)).
			Child(grid))
	}
	return root
}
