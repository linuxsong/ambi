package main

// Lucide release the SVGs in lucide/ were copied from.
const (
	lucideVersion = "1.87.0"
	lucideCommit  = "63ca41480af7e4a76d8d3484b9f61fcf96d90f9a"
)

// category groups built-in icons for documentation (ADR-068 §15.5.4.2).
type category uint8

const (
	categoryNavigation    category = iota + 1 // navigation and direction
	categoryEditing                           // files and editing
	categoryStatus                            // interface and status
	categoryMedia                             // media and text
	categoryCommunication                     // communication and people
	categoryLayout                            // layout and view
)

// entry is one built-in icon shape. Its value, both as text.Icon and as
// ui.IconName, is its 1-based position in manifest, so entries are only ever
// appended.
type entry struct {
	Name       string   // semantic name: ui.Icon<Name>
	Lucide     string   // Lucide icon name (or a Lucide alias of it)
	Category   category // documentation group
	AutoMirror bool     // mirrors in right-to-left layouts
	Doc        string   // English noun phrase for the godoc
	SHA256     string   // hex SHA-256 of lucide/<canonical name>.svg
}

// alias is an extra ui.IconName for an existing shape. Aliases take values
// downward from 255 in list order.
type alias struct {
	Name       string // semantic name: ui.Icon<Name>
	Target     string // Name of the manifest entry whose shape it draws
	AutoMirror bool   // mirrors in right-to-left layouts
	Doc        string // English predicate for the godoc
}

var manifest = []entry{
	{Name: "Check", Lucide: "check", Category: categoryEditing, Doc: "a check mark", SHA256: "7f33acc9a77a61659531044525fc008edebe215bf4dcf1c789c8674ad3277db0"},
	{Name: "ChevronDown", Lucide: "chevron-down", Category: categoryNavigation, Doc: "a chevron pointing down", SHA256: "66ea878e72ed3488bb3b464c39dfdccee8d1f78e560dccea40e5e12da0e87e87"},
	{Name: "ChevronUp", Lucide: "chevron-up", Category: categoryNavigation, Doc: "a chevron pointing up", SHA256: "d09f13fcbef3c493ead7e4663b5ee91804fec38d5edb5e7cc3acfbd547641cf4"},
	{Name: "ChevronLeft", Lucide: "chevron-left", Category: categoryNavigation, Doc: "a chevron pointing left", SHA256: "83b0681aa38bf55e9d52a1e4b4cced624abe1fe7678ecafda133a574f1161d93"},
	{Name: "ChevronRight", Lucide: "chevron-right", Category: categoryNavigation, Doc: "a chevron pointing right", SHA256: "2758143d7b2434e4aa7307dfd34405c87909ff4052f21b5f3f40d45224b4f19b"},
	{Name: "Close", Lucide: "x", Category: categoryEditing, Doc: "a cross for closing or dismissing", SHA256: "4a9cdab38fbb96162e7dace28e33f4ca0e49d8963a6162abc3d4691b7d675117"},
	{Name: "Plus", Lucide: "plus", Category: categoryEditing, Doc: "a plus sign", SHA256: "7f6af73bf1ff6c4bca3f18351c8d1bdec6749c0c2530c4de5da85d520c21df17"},
	{Name: "Minus", Lucide: "minus", Category: categoryEditing, Doc: "a minus sign", SHA256: "a0c743ab6dbf545d8a6e19ef3874f48ede686ce68d25e231bd81f540d97b1f19"},
	{Name: "Search", Lucide: "search", Category: categoryEditing, Doc: "a magnifying glass", SHA256: "283d371c2e433817bb9c0c8310caa6c77fa4177c0f4f1168d9c83b97af7389dc"},
	{Name: "Trash", Lucide: "trash", Category: categoryEditing, Doc: "a trash can", SHA256: "27299f69ad7c6272be64b1b8e2d48cbd6dcf0ef0d4f92827a1affa945c91700e"},
	{Name: "Edit", Lucide: "pencil", Category: categoryEditing, Doc: "a pencil", SHA256: "7e1ca7a6f5c1eb949671df762f2baadd32f5bd841d43153c3a15279af7d78d0c"},
	{Name: "Grip", Lucide: "grip-vertical", Category: categoryNavigation, Doc: "a drag handle (two columns of dots)", SHA256: "ddf3a20c45869614f7b49dd14c5cbaba026d4155382e30b0ae8418f31c1ce2c5"},
	{Name: "More", Lucide: "ellipsis", Category: categoryNavigation, Doc: "three horizontal dots", SHA256: "4f495cc72013ffdfec677f03b33a150f7b4dd741979283fd6853a09024bca112"},
	{Name: "Menu", Lucide: "menu", Category: categoryNavigation, Doc: "three horizontal lines", SHA256: "af6491988ac1ba30dc5414f485bc48713e957e1edb0fbef4a0dd8691c3c21598"},
	{Name: "Folder", Lucide: "folder", Category: categoryEditing, Doc: "a closed folder", SHA256: "f0d92b94b797a8ab7d4c4ae33c3236c47f64068351b4e14bdb5014ee42898a39"},
	{Name: "File", Lucide: "file", Category: categoryEditing, Doc: "a page with a folded corner", SHA256: "499039795d7412d67664ff79d2eb6b7412e746b24c18c8fd8aba383c24ddada0"},
	{Name: "Calendar", Lucide: "calendar", Category: categoryEditing, Doc: "a calendar page", SHA256: "312ac8e715ac2b71bcc942dec2e8de9c1929085474f08885af35b563f6aa7a0b"},
	{Name: "Info", Lucide: "info", Category: categoryStatus, Doc: "a circle with the letter i", SHA256: "bc977a64eb96f3e9c1041ffd09a3fceb70e3e65c02b571f76064062ed31f3cb9"},
	{Name: "Warning", Lucide: "triangle-exclamation-point", Category: categoryStatus, Doc: "a triangle with an exclamation mark", SHA256: "4866f38b8560d410f21e3226413e0b77997b6dfbb6931fadfe0a0d5aef9ffeb4"},
	{Name: "Error", Lucide: "octagon-x", Category: categoryStatus, Doc: "an octagon with a cross", SHA256: "6ca17c136a1a8ae4c62449cfaf36b432f49f43c57d3f25b8ac61cfc60673c116"},
	{Name: "ArrowLeft", Lucide: "arrow-left", Category: categoryNavigation, Doc: "an arrow pointing left", SHA256: "c5f4b88076108eb1a0d95336e1aa7e7bb1419a3a92af96f6247d88cd3456f933"},
	{Name: "ArrowRight", Lucide: "arrow-right", Category: categoryNavigation, Doc: "an arrow pointing right", SHA256: "288397fdb73bb4f783cf9eabb726ff47357df1d4e3f1201dd748090579f108b9"},
	{Name: "ArrowUp", Lucide: "arrow-up", Category: categoryNavigation, Doc: "an arrow pointing up", SHA256: "8c22c25874c80bb062bef985d207d8f1d4a4d7847237d0a8cf720a3235968518"},
	{Name: "ArrowDown", Lucide: "arrow-down", Category: categoryNavigation, Doc: "an arrow pointing down", SHA256: "2b641c7a59d39450edfed72067fcc9940a1a316a737346af23b4b9103c0689f2"},
	{Name: "ChevronsLeft", Lucide: "chevrons-left", Category: categoryNavigation, Doc: "a double chevron pointing left", SHA256: "ec966bce841337a305fc7fbc0dab04c650dc9fb7f313d78645ea33378bef06e7"},
	{Name: "ChevronsRight", Lucide: "chevrons-right", Category: categoryNavigation, Doc: "a double chevron pointing right", SHA256: "3491f9fe180bf75a058d480f32a0d26ff6a97c6c9a70315c77df7c6b75329d91"},
	{Name: "Home", Lucide: "house", Category: categoryNavigation, Doc: "a house", SHA256: "28216c479005731ef5e382e7d8627eda2b129b019eb1f3d9de9f5915576d448e"},
	{Name: "ExternalLink", Lucide: "external-link", Category: categoryNavigation, AutoMirror: true, Doc: "a box with an arrow leaving it", SHA256: "3891241b8c3bfc3a8a930078f26ffc5a7e9763da6d0162ace2050b28d4c1d1fe"},
	{Name: "MoreVertical", Lucide: "ellipsis-vertical", Category: categoryNavigation, Doc: "three vertical dots", SHA256: "655ee2104d9540cc9377c83f3b9fea628d78d9f4e1cdca7c1b36e952599944d7"},
	{Name: "Sidebar", Lucide: "panel-left", Category: categoryNavigation, AutoMirror: true, Doc: "a panel with a sidebar on the left", SHA256: "029f67b9e3eeb7ddf7c7c499b174c50388725e8ea50d4ea59ed7dbaf8d61cb82"},
	{Name: "FolderOpen", Lucide: "folder-open", Category: categoryEditing, Doc: "an open folder", SHA256: "ee57452b40e71df310214091dd9da1941a397c83197b8ff8d7ae66dd4242578b"},
	{Name: "Save", Lucide: "save", Category: categoryEditing, Doc: "a floppy disk", SHA256: "ee9d56a7fec4b20dd6689546d41f68219ea8cbd67f99bd17a1bdaff5be6edb53"},
	{Name: "Copy", Lucide: "copy", Category: categoryEditing, Doc: "two overlapping pages", SHA256: "ea80e566c7a12628a447cb53179b19aea4f60b9143e2becd0d0f20bf260e5718"},
	{Name: "Cut", Lucide: "scissors", Category: categoryEditing, Doc: "a pair of scissors", SHA256: "4c831fc2c903825f68565c28ffab945c34b2c60b6c564e2ae54250e1099fa550"},
	{Name: "Paste", Lucide: "clipboard-paste", Category: categoryEditing, Doc: "a clipboard with an arrow", SHA256: "fbfdae8928ff79d885b40cca1d11867d390adac5fda92c144946cd6aad1c4250"},
	{Name: "Undo", Lucide: "undo-2", Category: categoryEditing, AutoMirror: true, Doc: "an arrow turning back to the left", SHA256: "a6619b53dbee1091d81dd2fea1ae5e4b76c5345e2984ef9e76f8299da4506b76"},
	{Name: "Redo", Lucide: "redo-2", Category: categoryEditing, AutoMirror: true, Doc: "an arrow turning back to the right", SHA256: "557c4ad5ae8c824b87927fa7660cb0fdb3df8edaf930ca7e6b697279ee0e11ca"},
	{Name: "Download", Lucide: "download", Category: categoryEditing, Doc: "an arrow pointing down into a tray", SHA256: "3daeee13ded5a3afa2198b1bb4e2262d163922f97d96ac6ff9953e8ed4fe039d"},
	{Name: "Upload", Lucide: "upload", Category: categoryEditing, Doc: "an arrow pointing up out of a tray", SHA256: "42816ee1fa0e9d3b82272a97615c1e562b0e9de64780ebf21963bc1db0ceffd1"},
	{Name: "Refresh", Lucide: "refresh-cw", Category: categoryEditing, Doc: "two arrows chasing each other around a circle", SHA256: "2e10dd403c85a24f163d59fc6151aa21147fe9402e1305dfc8979208caee8944"},
	{Name: "Filter", Lucide: "funnel", Category: categoryEditing, Doc: "a funnel", SHA256: "288f869330602e29a640099ffc5d6ac01caadad2ef6f8aac1138b8bf91ccd752"},
	{Name: "Sort", Lucide: "arrow-up-down", Category: categoryEditing, Doc: "arrows pointing up and down", SHA256: "d15411438095bac7cab0cf91f18cadfbde2ca752284c06b4b3642c4695b1774e"},
	{Name: "Share", Lucide: "share-2", Category: categoryEditing, Doc: "three connected nodes", SHA256: "de283acf45610a564ade56bc55bb94e7cf4040bc942efe9163fd98cdfe07672c"},
	{Name: "Link", Lucide: "link", Category: categoryEditing, Doc: "two chain links", SHA256: "604dce535fd3ee991fbb0444c22f9c0ae7f41b8b035c83cc34455fd3894f7198"},
	{Name: "Paperclip", Lucide: "paperclip", Category: categoryEditing, Doc: "a paper clip", SHA256: "28308381efeab2e711feffe560a8eea33b092d440711aec108058041e5879f9f"},
	{Name: "Settings", Lucide: "settings", Category: categoryStatus, Doc: "a gear", SHA256: "0ae27fd0f81999229e3127ac96c5b32edfea448e291d509e76212b917551d66b"},
	{Name: "User", Lucide: "user", Category: categoryStatus, Doc: "a person's head and shoulders", SHA256: "eae3b3b2400031ddd5ec869327d127a96014e5f63aa6e06658dd5d4e90661aa8"},
	{Name: "Bell", Lucide: "bell", Category: categoryStatus, Doc: "a bell", SHA256: "394889e9631fe3a9a63be9a479a95b451b708e432d895978d21d9130b5ee5dbe"},
	{Name: "Lock", Lucide: "lock", Category: categoryStatus, Doc: "a closed padlock", SHA256: "d2cfe60cac8deaef36442b5c8218c1e61abe18222784b2a370ea090d13fca840"},
	{Name: "Unlock", Lucide: "lock-open", Category: categoryStatus, Doc: "an open padlock", SHA256: "f167153e8fec4008d6946f28035607636ed0b04dcfecdf58d7204db0b3d030f2"},
	{Name: "Eye", Lucide: "eye", Category: categoryStatus, Doc: "an eye", SHA256: "5bf90197dd7629cad64a2e48d1186a71559deb6121207d10e3dc5b19ebaffdcf"},
	{Name: "EyeOff", Lucide: "eye-off", Category: categoryStatus, Doc: "an eye struck through", SHA256: "93c18877be6efe819cb942a2345717b5dcd279e55878ed12cbad15181bfac557"},
	{Name: "Star", Lucide: "star", Category: categoryStatus, Doc: "a five-pointed star", SHA256: "73c8521c50398ce241799f246689dc65909cb57c884788289278385f7cbd1532"},
	{Name: "Pin", Lucide: "pin", Category: categoryStatus, Doc: "a push pin", SHA256: "55e8e5e04bcb671179fc1dd589abf09cf6a1e71301ff14eb739419cfab6011e7"},
	{Name: "Bookmark", Lucide: "bookmark", Category: categoryStatus, Doc: "a bookmark ribbon", SHA256: "1d5023760db81f21c3b5a63f012ef540acc01932731c733e4645012a876d39f4"},
	{Name: "Clock", Lucide: "clock", Category: categoryStatus, Doc: "a clock face", SHA256: "e9d3e3acf4d1c280fcf8092293439dc0a4756a908ceb859de144b12451cd1cb9"},
	{Name: "Help", Lucide: "circle-question-mark", Category: categoryStatus, Doc: "a circle with a question mark", SHA256: "f7a980368d74bc78cbdae2a53819df8dcc05bfbbd6a7f015765855bcb132fffc"},
	{Name: "CheckCircle", Lucide: "circle-check", Category: categoryStatus, Doc: "a circle with a check mark", SHA256: "9711e045a5999f8a3b0782eb88e09b04e0559bc7b379dcc0a4ae645223e10345"},
	{Name: "ZoomIn", Lucide: "zoom-in", Category: categoryStatus, Doc: "a magnifying glass with a plus sign", SHA256: "91206ae20013e2c84f2f5d09db5a7200f11698a84fc4e857b06fab2ce7c933f1"},
	{Name: "ZoomOut", Lucide: "zoom-out", Category: categoryStatus, Doc: "a magnifying glass with a minus sign", SHA256: "28e7849b55bb9b34cb24be83b4e8ef58f2ae164fc451fbd60e026bfb507d2921"},
	{Name: "Maximize", Lucide: "maximize-2", Category: categoryStatus, Doc: "two diagonal arrows pointing outward", SHA256: "9b8413ad44a3d4f5a80049713743daddcdc3c5465a71c218cac156a99f582b5b"},
	{Name: "Minimize", Lucide: "minimize-2", Category: categoryStatus, Doc: "two diagonal arrows pointing inward", SHA256: "1150437d5a870321c59b7ebca2e1bc3f6227f0fa03dd10484ab384dfe5110739"},
	{Name: "Play", Lucide: "play", Category: categoryMedia, Doc: "a triangle pointing right", SHA256: "d7c34786135922a92b6896f6c2384ceeb0346afbf6041dc79982011411409833"},
	{Name: "Pause", Lucide: "pause", Category: categoryMedia, Doc: "two vertical bars", SHA256: "f122ec4ea7f5693a0b1baafa9c708b53980dc87b4aacb297c6e6f71c1a4c115c"},
	{Name: "Volume", Lucide: "volume-2", Category: categoryMedia, Doc: "a speaker with sound waves", SHA256: "fb404f9c128a0579de67b399177631e5edb3502fdc247ceb30e8b15754b46071"},
	{Name: "VolumeMute", Lucide: "volume-x", Category: categoryMedia, Doc: "a speaker with a cross", SHA256: "f382e421b7aae01172989f2b749ee87e44c0c82c16970b13a9ad5a323b613be0"},
	{Name: "Bold", Lucide: "letter-b", Category: categoryMedia, Doc: "a bold letter B", SHA256: "79217276da6c19176d70060a93c792b2b30aae18a95fb0690c263a71851aed96"},
	{Name: "Italic", Lucide: "italic", Category: categoryMedia, Doc: "a slanted letter I", SHA256: "dcce4f9719febb8b04b030133c1d4ad82f68d13932ac806fbee620422000ac83"},
	{Name: "Underline", Lucide: "underline", Category: categoryMedia, Doc: "an underlined letter U", SHA256: "f83a0a4cc2f4e3a8616dd27b8a4c5a9e60e577a9791c08353eaa2fdc8370f6cb"},
	{Name: "Code", Lucide: "code-xml", Category: categoryMedia, Doc: "angle brackets with a slash (</>)", SHA256: "a6d2110227be375be21da7324d3c09262c1bf019d06bdeab356d515342ab7cce"},
	{Name: "Heart", Lucide: "heart", Category: categoryCommunication, Doc: "a heart", SHA256: "70af5f30be9fcb500b852556b38dcdf8c04a4ba81fd262534fb0336bd39b3b52"},
	{Name: "Mail", Lucide: "mail", Category: categoryCommunication, Doc: "an envelope", SHA256: "3236a51d5b8ce9b0528cf2e6ad07e527bd636dded6f5a9d656072052b99caea8"},
	{Name: "Phone", Lucide: "phone", Category: categoryCommunication, Doc: "a telephone handset", SHA256: "bd59dd10667cbe410a69e2fbbf4d9645d08abe862c8d89082bd4f533957859a8"},
	{Name: "ThumbsUp", Lucide: "thumbs-up", Category: categoryCommunication, Doc: "a hand giving a thumbs-up", SHA256: "c899d92e7f53d6cf077d89ca16d20e58efa712aa8cb3bd07b303f09d5ad4b947"},
	{Name: "Send", Lucide: "send", Category: categoryCommunication, AutoMirror: true, Doc: "a paper plane for sending a message", SHA256: "ee7063754750e20729a6a5e483f23b745ddc44e360ae0898d9d22b083eff6947"},
	{Name: "Camera", Lucide: "camera", Category: categoryMedia, Doc: "a camera", SHA256: "ebbb3178dd80dfd942770a2237fe7bfc3515c55c7daa9d3666933a656d2790e3"},
	{Name: "Microphone", Lucide: "mic", Category: categoryMedia, Doc: "a microphone", SHA256: "9b940cd735d1ffa270ba670c4e677d9a09400f3fa81d6b3f405b12a3b67a59a8"},
	{Name: "Reply", Lucide: "reply", Category: categoryCommunication, AutoMirror: true, Doc: "an arrow curving back to the left for replying", SHA256: "f429acd0f5c77cdd3e5660f3dda62d28a14b6a95680255e8aa315fc65f7c045b"},
	{Name: "Stop", Lucide: "square", Category: categoryMedia, Doc: "a square for stopping playback", SHA256: "bd979354f0ab184b95cecf03eedefe40c2dc65830ac6d7e60017b2b25a354acb"},
	{Name: "RotateClockwise", Lucide: "rotate-cw", Category: categoryEditing, Doc: "an arrow turning clockwise", SHA256: "ddcfe6d87240475946935e77411cd4d15a06f3d28a9b921bafed224ebe953668"},
	{Name: "ShoppingCart", Lucide: "shopping-cart", Category: categoryStatus, Doc: "a shopping cart", SHA256: "7cdc07053044af9e5fd24fff5e089ce97b2a39ea978933a160c4bbfebf8a167c"},
	{Name: "LogOut", Lucide: "log-out", Category: categoryCommunication, AutoMirror: true, Doc: "an arrow leaving a door frame", SHA256: "f24b5b45c05a3acc346af8095408f6ba197ff58ea1641a4f2cb25a9702d2c0ac"},
	{Name: "Document", Lucide: "file-text", Category: categoryEditing, Doc: "a page with lines of text", SHA256: "52ca55846c202335fb870c8aa23e9345630ec10489303756d62e750f7109605c"},
	{Name: "Location", Lucide: "map-pin", Category: categoryStatus, Doc: "a map pin", SHA256: "16f1042a62f1bda20ebab8bfc1cb79c0be285c980dea6c2c733a17902631405b"},
	{Name: "Globe", Lucide: "globe", Category: categoryStatus, Doc: "a globe", SHA256: "82c6b8fa0b8e8d775ec9becd86f74a4e50bff7bee4c81f7362de45348504f14d"},
	{Name: "CloseCircle", Lucide: "circle-x", Category: categoryEditing, Doc: "a circle with a cross", SHA256: "bcd8788901e6f29e1b231a81ba5e707d083d06cb4848a28f29407fab4f8e0b64"},
	{Name: "Emoji", Lucide: "face-slightly-smiling", Category: categoryCommunication, Doc: "a smiling face", SHA256: "a892f3074529f3874233085e5219b7cb2614c4b75844c4fdf0b0dface18851ab"},
	{Name: "List", Lucide: "list", Category: categoryLayout, AutoMirror: true, Doc: "a bulleted list", SHA256: "ff97a7379eb962ddc3863bb59f0f45875ac8da91aac8a38a67361e7118d2d627"},
	{Name: "Image", Lucide: "image", Category: categoryEditing, Doc: "a framed picture", SHA256: "619c9db58c879dce6250376ba67d9c9102ca6dbb3b1efb9294c9f180e22273a5"},
	{Name: "UserAdd", Lucide: "user-plus", Category: categoryCommunication, Doc: "a person with a plus sign", SHA256: "4838b7bc545a9fd67e7c587803b09186aa44fc4c76c444fd4a44008ff926291f"},
	{Name: "GridView", Lucide: "layout-grid", Category: categoryLayout, Doc: "a grid of four squares", SHA256: "b8903f61d09b1d75e55c71158277d26570962f69c2099446a251871e0a2d6678"},
	{Name: "Book", Lucide: "book-open", Category: categoryStatus, Doc: "an open book", SHA256: "b9098657785d03b85d2b51edbd373ba63c8326551fc9677014562ec5bb1de2ae"},
	{Name: "Wrench", Lucide: "wrench", Category: categoryStatus, Doc: "a wrench", SHA256: "b5f3bf792743edb9e81b543dd1b13ccc26d3afe1d33500a1cd8dee2e052d6197"},
	{Name: "Video", Lucide: "video", Category: categoryMedia, Doc: "a video camera", SHA256: "d4fb6587f282c1152b953fe9494cd8ccafdf1e9f44957fbb7fe8dc7af0457597"},
	{Name: "Print", Lucide: "printer", Category: categoryEditing, Doc: "a printer", SHA256: "fa9a6381687bc519a62eb9eac2492d5d51e8e659182822296b6e14bf2f00ecfb"},
	{Name: "Map", Lucide: "map", Category: categoryStatus, Doc: "a folded map", SHA256: "41300a8ef2c2a4cf36ec3f8a730bcb4754543889eb23b98e7435de7a0757752d"},
	{Name: "Sun", Lucide: "sun", Category: categoryStatus, Doc: "a sun", SHA256: "a3955c8b0425fcc5c9ba12d2bdd77fe53b2cd5dd05e7742a56f342e996fb2ef8"},
	{Name: "Moon", Lucide: "moon", Category: categoryStatus, Doc: "a crescent moon", SHA256: "205b959e940d5841f0ce1d09c933153da9d9c94130a54d5cc0c68c2af1d403da"},
	{Name: "Flag", Lucide: "flag", Category: categoryCommunication, Doc: "a flag", SHA256: "e99f1de2fea87cd2e3decc28a1f021a2a8182f907b3b350f604909de2030d8b9"},
	{Name: "Ban", Lucide: "ban", Category: categoryStatus, Doc: "a circle with a diagonal bar", SHA256: "2eba67f86d70bbd5d22e4211d44d7dda86c3397410f714765a12c3cd3ca0ebe3"},
	{Name: "Palette", Lucide: "palette", Category: categoryStatus, Doc: "a painter's palette", SHA256: "8e7d3fde990cffd10469ba351f27c50202b057a9bb9af5626322e53fd3abc78c"},
	{Name: "SkipNext", Lucide: "skip-forward", Category: categoryMedia, Doc: "a triangle and a bar for skipping to the next track", SHA256: "f6bdc4b8d453332bafcf1366a48d5ece4bd4f15eced97c85c3676bd22c5cadf9"},
	{Name: "ThumbsDown", Lucide: "thumbs-down", Category: categoryCommunication, Doc: "a hand giving a thumbs-down", SHA256: "7d8c14c040b4afd7ba56225ad59b865e2b7c477efd3c891ecd98fb68e1a06a59"},
	{Name: "SkipPrevious", Lucide: "skip-back", Category: categoryMedia, Doc: "a bar and a triangle for skipping to the previous track", SHA256: "901579624a7d28036a39b3b8bd9e6da0e8cf771a79c67836d8a52b3e2287c031"},
	{Name: "FastForward", Lucide: "fast-forward", Category: categoryMedia, Doc: "two triangles pointing right", SHA256: "c98610ef43162ca32661429bbee8c263049a8277cefbceed932be46e986f682c"},
	{Name: "ForwardMessage", Lucide: "forward", Category: categoryCommunication, AutoMirror: true, Doc: "an arrow curving to the right for forwarding a message", SHA256: "6c85a58cfe9acb95ee706bd34b4f74ddff2141d0acc6b2c0ded28b62c6ef5e5a"},
	{Name: "FolderAdd", Lucide: "folder-plus", Category: categoryEditing, Doc: "a folder with a plus sign", SHA256: "76d62eb7796ce6c7e303c437464923de2d1ae19a5c8d010f8b36dfc1d6180890"},
	{Name: "Keyboard", Lucide: "keyboard", Category: categoryStatus, Doc: "a keyboard", SHA256: "f509925ca81964ed06251ad4702e989bb81a566ffc74d15c2226b4f07ded67be"},
	{Name: "Text", Lucide: "type", Category: categoryEditing, Doc: "a capital letter T", SHA256: "82c514732330f9c36c0f1f7fd1034634fa6ad21ba2016ffa76cf5d9608c3d6b1"},
	{Name: "Repeat", Lucide: "repeat", Category: categoryMedia, Doc: "two arrows forming a loop", SHA256: "6b67b8707e6a3107a1ccad48716bd93fc5e95e8d91f2bff5eec64f62cc7dfc4b"},
	{Name: "Shuffle", Lucide: "shuffle", Category: categoryMedia, Doc: "two crossing arrows", SHA256: "7051f9ba993df6e7fefd9e3ffccb5d812e0f83c89e1287a850111295202edee0"},
	{Name: "PhoneOff", Lucide: "phone-off", Category: categoryCommunication, Doc: "a telephone handset struck through", SHA256: "d0f41abb10dc5e45d3b2d484ab7462b1e4f41b282b1d69f332425707c29cec15"},
	{Name: "Rewind", Lucide: "rewind", Category: categoryMedia, Doc: "two triangles pointing left", SHA256: "ef1ccc6c71ffb5d32db1ec49f04e0aa332770212a6b4d05638ef319b7eaa22d8"},
	{Name: "TextAlignStart", Lucide: "text-align-start", Category: categoryMedia, AutoMirror: true, Doc: "lines of text aligned to the left", SHA256: "db38ff88c40d3dfeb36c3112e24e1fab830f8c6cec47775ae928ca683897f0ff"},
	{Name: "ReplyAll", Lucide: "reply-all", Category: categoryCommunication, AutoMirror: true, Doc: "two arrows curving back to the left for replying to all", SHA256: "ab29296c2d700563c8fe51f25865dfda4bcfb3e99fbd995851c2ba43f1d11a34"},
	{Name: "SidebarEnd", Lucide: "panel-right", Category: categoryLayout, AutoMirror: true, Doc: "a panel with a sidebar on the right", SHA256: "327d197328f9feb1f88c36c9db04e9b00fe717d877459f92fcd892f5e4c349fa"},
	{Name: "TextAlignCenter", Lucide: "text-align-center", Category: categoryMedia, Doc: "lines of centered text", SHA256: "1f8cda59c9d0ffd1cbb2053ee87a4c8705254c035183b06e0adf10e98f1a8577"},
	{Name: "TextAlignEnd", Lucide: "text-align-end", Category: categoryMedia, AutoMirror: true, Doc: "lines of text aligned to the right", SHA256: "75e6322b0f1bace2ead324566d612e2e1afbe5d84c567561202b57f536c56310"},
	{Name: "PanelBottom", Lucide: "panel-bottom", Category: categoryLayout, Doc: "a panel with a strip along the bottom", SHA256: "7792f8b39919a347ba7be86fda059c41a46e38dbe23758f7be6aa4514579703e"},
	{Name: "Users", Lucide: "users", Category: categoryCommunication, Doc: "two people", SHA256: "eeed488a1ec95ba730dd69996536fb65061d6ea273afb2429ae47e65eebf401c"},
	{Name: "PlusCircle", Lucide: "circle-plus", Category: categoryEditing, Doc: "a circle with a plus sign", SHA256: "6fa978530075df975ad05e2742896a1950b74c2b133a0d208891b038a4a41c17"},
	{Name: "Dashboard", Lucide: "layout-dashboard", Category: categoryLayout, Doc: "four panels of different heights", SHA256: "281ab865b4c04dab32a04023473e448f58be6a7ad90769450ac3349d79dc4aed"},
	{Name: "Message", Lucide: "message-square", Category: categoryCommunication, Doc: "a square speech bubble", SHA256: "5812a3be783fdcd73efd2b6026e03131e4b8c6649e7d52aa2dc7bf2e2023a59d"},
	{Name: "History", Lucide: "rotate-ccw-clock", Category: categoryEditing, Doc: "a clock with an arrow turning counterclockwise", SHA256: "a98ff758157910b9fc9d42d5d5dc80c2f4e037afa5f8ea4dee5f5649f03d438d"},
	{Name: "Shield", Lucide: "shield", Category: categoryStatus, Doc: "a shield", SHA256: "be32f6a86df7cbe43a83c439dd8849e5bcf5145e484d23420c20d8b98a78e82b"},
	{Name: "Sliders", Lucide: "sliders-horizontal", Category: categoryStatus, Doc: "horizontal sliders", SHA256: "e43a00e5eb684e6cbb61083bed2528d7a3fa5f265693eb2b5f314cd432aa65f4"},
}

var aliases = []alias{
	{Name: "ChevronForward", Target: "ChevronRight", AutoMirror: true, Doc: "points right in LTR and mirrors in RTL"},
	{Name: "ChevronBackward", Target: "ChevronLeft", AutoMirror: true, Doc: "points left in LTR and mirrors in RTL"},
	{Name: "ArrowForward", Target: "ArrowRight", AutoMirror: true, Doc: "points right in LTR and mirrors in RTL"},
	{Name: "ArrowBackward", Target: "ArrowLeft", AutoMirror: true, Doc: "points left in LTR and mirrors in RTL"},
}
