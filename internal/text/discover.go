package text

import (
	iofs "io/fs"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/go-text/typesetting/font"
	ot "github.com/go-text/typesetting/font/opentype"
	"github.com/go-text/typesetting/font/opentype/tables"
)

// fontFile names a candidate font file. When family is set only faces whose
// family name starts with it are used (collections such as Noto Sans CJK
// hold several languages); index is the face to use when no family name
// matches (-1: none).
type fontFile struct {
	name   string
	family string
	index  int
}

// candidate is a group of files that together form one family (for example
// regular + bold). The first candidate with any usable face wins.
type candidate []fontFile

type platformFonts struct {
	sans, serif, mono, korean, emoji, symbols []candidate
	// Each available script family gets its own slot in the fallback chain.
	scripts   []candidate
	colrEmoji bool
	// cjk lists the CJK candidates of each Han convention (ADR-010).
	cjk [numCJK][]candidate
}

func file(name string) fontFile { return fontFile{name: name, index: -1} }

func fileFamily(name, family string, index int) fontFile {
	return fontFile{name: name, family: family, index: index}
}

func darwinDirs() []string {
	return []string{"/System/Library/Fonts", "/System/Library/Fonts/Supplemental", "/Library/Fonts"}
}

// darwinSans, darwinMono, and darwinSerif are the macOS UI, monospace, and
// serif fonts; CoreText chooses the fonts of other scripts and emoji
// (discoverCoreText). Functions keep static font tables out of js/wasm builds.
// SFNS.ttf is the variable system UI font; Helvetica/Arial are static
// fallbacks for systems where it is missing or fails to load.
func darwinSans() []candidate {
	return []candidate{
		{file("SFNS.ttf"), file("SFNSItalic.ttf")},
		{file("Helvetica.ttc")},
		{file("Arial.ttf"), file("Arial Bold.ttf"), file("Arial Italic.ttf"), file("Arial Bold Italic.ttf")},
	}
}

func darwinMono() []candidate {
	return []candidate{{file("SFNSMono.ttf"), file("SFNSMonoItalic.ttf")}, {file("Menlo.ttc")}}
}

func darwinSerif() []candidate {
	return []candidate{
		{file("Times.ttc")},
		{file("Times New Roman.ttf"), file("Times New Roman Bold.ttf"), file("Times New Roman Italic.ttf"), file("Times New Roman Bold Italic.ttf")},
		{file("Georgia.ttf"), file("Georgia Bold.ttf"), file("Georgia Italic.ttf"), file("Georgia Bold Italic.ttf")},
	}
}

func linuxDirs() []string {
	return []string{"/usr/share/fonts"}
}

func linuxFallbackDirs() []string {
	dirs := []string{"/usr/share/fonts", "/usr/local/share/fonts"}
	if dataHome := os.Getenv("XDG_DATA_HOME"); dataHome != "" {
		dirs = append(dirs, filepath.Join(dataHome, "fonts"))
	} else if home, err := os.UserHomeDir(); err == nil && home != "" {
		dirs = append(dirs, filepath.Join(home, ".local", "share", "fonts"))
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		dirs = append(dirs, filepath.Join(home, ".fonts"))
	}
	return dirs
}

func linuxFonts() platformFonts {
	return platformFonts{
		sans: []candidate{
			{file("DejaVuSans.ttf"), file("DejaVuSans-Bold.ttf"), file("DejaVuSans-Oblique.ttf"), file("DejaVuSans-BoldOblique.ttf")},
			{file("NotoSans-Regular.ttf"), file("NotoSans-Bold.ttf"), file("NotoSans-Italic.ttf"), file("NotoSans-BoldItalic.ttf")},
			{file("LiberationSans-Regular.ttf"), file("LiberationSans-Bold.ttf"),
				file("LiberationSans-Italic.ttf"), file("LiberationSans-BoldItalic.ttf")},
		},
		serif: []candidate{
			{file("DejaVuSerif.ttf"), file("DejaVuSerif-Bold.ttf"), file("DejaVuSerif-Italic.ttf"), file("DejaVuSerif-BoldItalic.ttf")},
			{file("NotoSerif-Regular.ttf"), file("NotoSerif-Bold.ttf"), file("NotoSerif-Italic.ttf"), file("NotoSerif-BoldItalic.ttf")},
			{file("LiberationSerif-Regular.ttf"), file("LiberationSerif-Bold.ttf"),
				file("LiberationSerif-Italic.ttf"), file("LiberationSerif-BoldItalic.ttf")},
		},
		mono: []candidate{
			{file("DejaVuSansMono.ttf"), file("DejaVuSansMono-Bold.ttf"),
				file("DejaVuSansMono-Oblique.ttf"), file("DejaVuSansMono-BoldOblique.ttf")},
			{file("NotoSansMono-Regular.ttf"), file("NotoSansMono-Bold.ttf")},
			{file("LiberationMono-Regular.ttf"), file("LiberationMono-Bold.ttf"),
				file("LiberationMono-Italic.ttf"), file("LiberationMono-BoldItalic.ttf")},
		},
		// Subset collections may omit or reorder regions.
		cjk: [numCJK][]candidate{
			cjkSC: notoCJK("SC"),
			cjkTC: notoCJK("TC"),
			cjkHK: notoCJK("HK"),
			cjkJP: notoCJK("JP"),
			cjkKR: notoCJK("KR"),
		},
		// The SC face of Noto Sans CJK covers Hangul; these cover systems
		// that only ship Korean-specific fonts.
		korean: []candidate{
			{file("NotoSansKR-Regular.otf"), file("NotoSansKR-Bold.otf")},
			{file("NanumGothic.ttf"), file("NanumGothicBold.ttf")},
		},
		emoji:   []candidate{{file("NotoColorEmoji.ttf")}},
		symbols: []candidate{{file("DejaVuSans.ttf")}},
	}
}

// notoCJK returns the candidates of a Han convention: the Noto Sans CJK
// face of its region (by family name only), then single-region Noto
// files, then fonts with one design for every convention.
func notoCJK(region string) []candidate {
	lower := strings.ToLower(region)
	return []candidate{
		{fileFamily("NotoSansCJK-Regular.ttc", "Noto Sans CJK "+region, -1),
			fileFamily("NotoSansCJK-Bold.ttc", "Noto Sans CJK "+region, -1)},
		{file("NotoSansCJK" + lower + "-Regular.otf"), file("NotoSansCJK" + lower + "-Bold.otf")},
		{file("NotoSans" + region + "-Regular.otf"), file("NotoSans" + region + "-Bold.otf")},
		{fileFamily("wqy-microhei.ttc", "WenQuanYi Micro Hei", 0)},
		{fileFamily("wqy-zenhei.ttc", "WenQuanYi Zen Hei", 0)},
		{file("DroidSansFallbackFull.ttf")},
	}
}

// windowsFontDirs are the system font folder and the per-user one (fonts
// installed without administrator rights).
func windowsFontDirs() []string {
	root := os.Getenv("WINDIR")
	if root == "" {
		root = `C:\Windows`
	}
	dirs := []string{filepath.Join(root, "Fonts")}
	if local := os.Getenv("LOCALAPPDATA"); local != "" {
		dirs = append(dirs, filepath.Join(local, "Microsoft", "Windows", "Fonts"))
	}
	return dirs
}

// windowsFonts are the fonts of a Windows 10/11 installation (D924). The CJK
// collections hold a document and a UI family; the UI one has the tighter
// line metrics that Windows uses for controls. Windows has no Hong Kong
// sans-serif font: HK borrows TC (cjkSubstitutes).
func windowsFonts() platformFonts {
	return platformFonts{
		sans: []candidate{
			// Segoe UI Variable has upright instances. Keep the real Segoe UI italics.
			{file("SegUIVar.ttf"), file("segoeuii.ttf"), file("segoeuiz.ttf"), file("seguili.ttf"), file("seguisbi.ttf")},
			{file("segoeui.ttf"), file("segoeuib.ttf"), file("segoeuii.ttf"), file("segoeuiz.ttf"),
				file("segoeuil.ttf"), file("seguili.ttf"), file("seguisb.ttf"), file("seguisbi.ttf")},
			{file("tahoma.ttf"), file("tahomabd.ttf")},
			{file("arial.ttf"), file("arialbd.ttf"), file("ariali.ttf"), file("arialbi.ttf")},
		},
		mono: []candidate{
			{file("CascadiaMono.ttf"), file("CascadiaMono Italic.ttf")},
			{file("consola.ttf"), file("consolab.ttf"), file("consolai.ttf"), file("consolaz.ttf")},
			{file("cour.ttf"), file("courbd.ttf"), file("couri.ttf"), file("courbi.ttf")},
		},
		serif: []candidate{
			{file("times.ttf"), file("timesbd.ttf"), file("timesi.ttf"), file("timesbi.ttf")},
			{file("georgia.ttf"), file("georgiab.ttf"), file("georgiai.ttf"), file("georgiaz.ttf")},
		},
		cjk: [numCJK][]candidate{
			cjkSC: {
				{fileFamily("msyh.ttc", "Microsoft YaHei UI", 0), fileFamily("msyhbd.ttc", "Microsoft YaHei UI", 0)},
				{file("Deng.ttf"), file("Dengb.ttf")},
				{fileFamily("simsun.ttc", "SimSun", 0)},
			},
			cjkTC: {
				{fileFamily("msjh.ttc", "Microsoft JhengHei UI", 0), fileFamily("msjhbd.ttc", "Microsoft JhengHei UI", 0)},
				{fileFamily("mingliu.ttc", "PMingLiU", 0)},
			},
			cjkJP: {
				{fileFamily("YuGothR.ttc", "Yu Gothic UI", 0), fileFamily("YuGothB.ttc", "Yu Gothic UI", 0)},
				{fileFamily("meiryo.ttc", "Meiryo UI", 0), fileFamily("meiryob.ttc", "Meiryo UI", 0)},
				{fileFamily("msgothic.ttc", "MS UI Gothic", 0)},
			},
			cjkKR: {{file("malgun.ttf"), file("malgunbd.ttf")}},
		},
		// Microsoft YaHei and JhengHei have no Hangul.
		korean: []candidate{{file("malgun.ttf"), file("malgunbd.ttf")}},
		// Use the inbox faces. Khmer UI and Lao UI are Supplemental Fonts on
		// Windows 10/11; Leelawadee UI covers Khmer and Lao by default.
		scripts: []candidate{
			{fileFamily("Nirmala.ttc", "Nirmala UI", -1), file("Nirmala.ttf"), file("Nirmalab.ttf"), file("Nirmalas.ttf")},
			{file("Leelawui.ttf"), file("Leelauib.ttf"), file("Leeluisl.ttf")},
			{file("Ebrima.ttf"), file("Ebrimabd.ttf")},
			{file("Gadugi.ttf"), file("Gadugib.ttf")},
			{file("Mmrtext.ttf"), file("Mmrtextb.ttf")},
			{file("Monbaiti.ttf")},
			{file("Himalaya.ttf")},
			{file("Javatext.ttf")},
			{file("Ntailu.ttf"), file("Ntailub.ttf")},
			{file("Taile.ttf"), file("TaiLeb.ttf")},
			{file("Phagspa.ttf")},
			{file("Msyi.ttf")},
			{file("Mvboli.ttf")},
		},
		emoji:     []candidate{{file("seguiemj.ttf")}},
		colrEmoji: true,
		symbols:   []candidate{{file("seguisym.ttf")}},
	}
}

// cjkSubstitutes is the order in which a Han convention without a font of
// its own borrows another's: the other Traditional variant first.
var cjkSubstitutes = [numCJK][]cjkLocale{
	cjkSC: {cjkTC, cjkHK, cjkJP, cjkKR},
	cjkTC: {cjkHK, cjkSC, cjkJP, cjkKR},
	cjkHK: {cjkTC, cjkSC, cjkJP, cjkKR},
	cjkJP: {cjkSC, cjkTC, cjkHK, cjkKR},
	cjkKR: {cjkSC, cjkTC, cjkHK, cjkJP},
}

// finder resolves a font file base name to a path.
type finder func(name string) (string, bool)

func (fs *FontSystem) discoverSystem() {
	switch runtime.GOOS {
	case "darwin":
		if fs.coreText {
			fs.discoverCoreText()
		}
	case "linux":
		fs.discoverWith(linuxFonts(), walkFinder(linuxDirs()))
	case "windows":
		pf := windowsFonts()
		pf.serif = nil // resolved lazily on first generic serif request
		fs.discoverWith(pf, dirFinder(windowsFontDirs()))
	}
}

func (fs *FontSystem) ensureSerif() {
	if fs.closed || fs.serifDiscovered || !fs.system {
		return
	}
	fs.serifDiscovered = true
	switch runtime.GOOS {
	case "darwin":
		if fs.coreText {
			fs.serif, fs.serifI = fs.discoverFamily(darwinSerif(), dirFinder(darwinDirs()))
		}
	case "linux":
		if len(fs.serif) == 0 {
			fs.serif, fs.serifI = fs.discoverFamily(linuxFonts().serif, walkFinder(linuxDirs()))
		}
	case "windows":
		if len(fs.serif) == 0 {
			fs.serif, fs.serifI = fs.discoverFamily(windowsFonts().serif, dirFinder(windowsFontDirs()))
		}
	}
	if len(fs.serif) > 0 || len(fs.serifI) > 0 {
		fs.serifI = fs.italicOr(fs.serifI, fs.serif)
	}
}

// discoverCoreText fills the macOS families that CoreText does not choose
// per character (ADR-005): the UI and monospace fonts by file name, and the
// color emoji font, which emoji presentation needs before any fallback.
// Other scripts fall back through CoreText as text needs them
// (fallbackFace). Without CoreText only the Go fonts are used.
func (fs *FontSystem) discoverCoreText() {
	find := dirFinder(darwinDirs())
	fs.sans, fs.sansI = fs.discoverFamily(darwinSans(), find)
	fs.mono, fs.monoI = fs.discoverFamily(darwinMono(), find)
	if ref, ok := ctEmojiFont(); ok && ref.color {
		if reg := fs.register(&faceRec{family: ref.family, psName: ref.ps, weight: WeightRegular, path: ref.path, index: ref.index, color: ColorBitmap}); reg != nil && reg.id != 0 {
			fs.emoji = family{reg}
		}
	}
}

// discoverWith fills the system families. Script families use real italic
// faces when available, or synthetic obliques like the CJK fallbacks.
func (fs *FontSystem) discoverWith(pf platformFonts, find finder) {
	fs.sans, fs.sansI = fs.discoverFamily(pf.sans, find)
	if len(pf.serif) > 0 {
		fs.serif, fs.serifI = fs.discoverFamily(pf.serif, find)
		fs.serifDiscovered = true
	}
	fs.mono, fs.monoI = fs.discoverFamily(pf.mono, find)
	var found [numCJK]family
	for loc := cjkSC; loc < numCJK; loc++ {
		found[loc], _ = fs.discoverFamily(pf.cjk[loc], find)
	}
	for loc := cjkSC; loc < numCJK; loc++ {
		fs.cjk[loc] = found[loc]
		for _, sub := range cjkSubstitutes[loc] {
			if len(fs.cjk[loc]) > 0 {
				break
			}
			fs.cjk[loc] = found[sub]
		}
	}
	fs.korean, _ = fs.discoverFamily(pf.korean, find)
	emoji, _ := fs.discoverFamily(pf.emoji, find)
	fs.emoji = prepareEmoji(emoji, pf.colrEmoji)
	for _, r := range fs.emoji {
		fs.colorTable.publish(r.id, r.color)
	}
	for _, c := range pf.scripts {
		up, italic := fs.discoverFamily([]candidate{c}, find)
		if len(up) != 0 {
			fs.scripts = append(fs.scripts, up)
			fs.scriptsI = append(fs.scriptsI, fs.italicOr(italic, up))
		}
	}
	fs.symbols, _ = fs.discoverFamily(pf.symbols, find)
}

// dirFinder looks for files directly inside dirs.
func dirFinder(dirs []string) finder {
	return func(name string) (string, bool) {
		for _, d := range dirs {
			p := filepath.Join(d, name)
			if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
				return p, true
			}
		}
		return "", false
	}
}

// walkFinder indexes font files below roots once (first path wins, in
// lexical walk order).
func walkFinder(roots []string) finder {
	index := map[string]string{}
	for _, root := range roots {
		filepath.WalkDir(root, func(p string, d iofs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil //nolint:nilerr // skip unreadable directory entries while indexing fonts
			}
			switch strings.ToLower(filepath.Ext(p)) {
			case ".ttf", ".ttc", ".otf", ".otc":
				if _, dup := index[d.Name()]; !dup {
					index[d.Name()] = p
				}
			}
			return nil
		})
	}
	return func(name string) (string, bool) {
		p, ok := index[name]
		return p, ok
	}
}

// discoverFamily returns the upright and italic faces of the first
// candidate with an upright face.
func (fs *FontSystem) discoverFamily(cands []candidate, find finder) (upright, italic family) {
	for _, c := range cands {
		var up, it family
		for _, ff := range c {
			if p, ok := find(ff.name); ok {
				for _, r := range describeFile(p, ff) {
					reg := fs.register(r)
					if reg == nil || reg.id == 0 {
						continue
					}
					if r.italic {
						it = it.add(reg)
					} else {
						up = up.add(reg)
					}
				}
			}
		}
		if len(up) > 0 {
			return up, it
		}
	}
	return nil, nil
}

type faceSlant uint8

const (
	slantNormal faceSlant = iota
	slantOblique
	slantItalic
)

// faceDesc is the metadata of one face read without parsing outlines or gvar.
type faceDesc struct {
	family     string // name ID 16 if present, else ID 1 (else ID 21)
	legacyFam  string // name ID 1
	psName     string // name ID 6 (PostScript name)
	subFamily  string
	weight     Weight
	width      uint8 // OS/2.usWidthClass (1..9, default 5)
	slant      faceSlant
	wmin, wmax float32 // wght axis range; zero when not variable
	omin, omax float32 // opsz axis range; zero when none
}

// describeLoader extracts face metadata (name ID 16 -> ID 1, OS/2 weight/width,
// slant, fvar axes) from ld without reading outlines or 'gvar'.
func describeLoader(ld *ot.Loader, buf []byte) (faceDesc, []byte) {
	var d faceDesc
	d.width = 5

	var hasOS2 bool
	var os2 tables.Os2
	if raw, err := ld.RawTableTo(tagOS2, buf); err == nil {
		buf = raw
		if parsed, _, err := tables.ParseOs2(raw); err == nil {
			os2 = parsed
			hasOS2 = true
		}
	}

	hd, buf, _ := font.LoadHeadTable(ld, buf)

	var names tables.Name
	if raw, err := ld.RawTableTo(tagName, buf); err == nil {
		buf = raw
		names, _, _ = tables.ParseName(raw)
	}

	prefFam := familyName(names.Name(16))
	legFam := familyName(names.Name(1))
	d.legacyFam = legFam
	// The PostScript name stays as CoreText reports it for descriptor
	// matching; name comparisons normalize it with familyKey.
	d.psName = strings.TrimSpace(names.Name(6))
	d.family = prefFam
	if d.family == "" {
		d.family = legFam
	}
	if d.family == "" {
		d.family = familyName(names.Name(21))
	}
	d.subFamily = strings.TrimSpace(names.Name(17))
	if d.subFamily == "" {
		d.subFamily = strings.TrimSpace(names.Name(2))
	}

	if hasOS2 {
		if os2.USWidthClass >= 1 && os2.USWidthClass <= 9 {
			d.width = uint8(os2.USWidthClass)
		}
		if os2.USWeightClass > 0 {
			d.weight = Weight(os2.USWeightClass)
		}
		if os2.FsSelection&1 != 0 {
			d.slant = slantItalic
		} else if os2.FsSelection&(1<<9) != 0 {
			d.slant = slantOblique
		}
	}

	lowSub := strings.ToLower(d.subFamily)
	if d.slant == slantNormal {
		if strings.Contains(lowSub, "oblique") || strings.Contains(lowSub, "slanted") {
			d.slant = slantOblique
		} else if hd.MacStyle&2 != 0 || strings.Contains(lowSub, "italic") || strings.Contains(lowSub, "kursiv") {
			d.slant = slantItalic
		}
	} else if d.slant == slantItalic && strings.Contains(lowSub, "oblique") && !strings.Contains(lowSub, "italic") {
		d.slant = slantOblique
	}

	if d.weight == 0 {
		var desc font.Description
		desc, buf = font.Describe(ld, buf)
		if desc.Aspect.Weight > 0 {
			d.weight = Weight(desc.Aspect.Weight + 0.5)
		} else if hd.MacStyle&1 != 0 {
			d.weight = WeightBold
		} else {
			d.weight = WeightRegular
		}
	}

	if ld.HasTable(tagFvar) {
		if raw, err := ld.RawTableTo(tagFvar, buf); err == nil {
			buf = raw
			if fv, _, err := tables.ParseFvar(raw); err == nil {
				for _, a := range fv.FvarRecords.Axis {
					switch a.Tag {
					case tagWght:
						d.wmin, d.wmax = a.Minimum, a.Maximum
					case tagOpsz:
						d.omin, d.omax = a.Minimum, a.Maximum
					}
				}
			}
		}
	}
	return d, buf
}

// expandFaceRecs converts a described font face into unregistered faceRecs:
// 100-step weight records when a variable wght axis is present, else one static record.
func expandFaceRecs(d faceDesc, path string, index int) []*faceRec {
	isItalic := d.slant != slantNormal
	// Expand variable weights only when 'wght' uses the OpenType CSS [100..1000] scale;
	// legacy GX weight axes (such as Skia's [0.48..3.2]) keep OS/2 weight and default axis.
	if d.wmax > d.wmin && d.wmax >= 100 {
		var out []*faceRec
		for w := float32(100); w <= 900; w += 100 {
			if w >= d.wmin && w <= d.wmax {
				out = append(out, &faceRec{
					family: d.family, psName: d.psName, weight: Weight(w), width: d.width, slant: d.slant,
					path: path, index: index, wght: w, variable: true,
					omin: d.omin, omax: d.omax, italic: isItalic,
				})
			}
		}
		if len(out) == 0 {
			w := min(max(float32(d.weight), d.wmin), d.wmax)
			wt := Weight(min(max(int(math.Round(float64(w))), 1), 1000))
			out = append(out, &faceRec{
				family: d.family, psName: d.psName, weight: wt, width: d.width, slant: d.slant,
				path: path, index: index, wght: w, variable: true,
				omin: d.omin, omax: d.omax, italic: isItalic,
			})
		}
		return out
	}
	return []*faceRec{{
		family: d.family, psName: d.psName, weight: d.weight, width: d.width, slant: d.slant,
		path: path, index: index, variable: d.omax > d.omin,
		omin: d.omin, omax: d.omax, italic: isItalic,
	}}
}

// describeFile reads the faces of a font file that match ff and returns
// unregistered records: one per static face (upright or italic), or one per
// 100-step weight instance of a variable font.
func describeFile(path string, ff fontFile) []*faceRec {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	lds, err := ot.NewLoaders(f)
	if err != nil {
		return nil
	}
	descs := make([]faceDesc, len(lds))
	cols := make([]ColorFormat, len(lds))
	var buf []byte
	for i, ld := range lds {
		descs[i], buf = describeLoader(ld, buf)
		cols[i] = detectColorFormat(ld)
	}
	var picked []int
	for i, d := range descs {
		if ff.family == "" || strings.HasPrefix(strings.ToLower(d.family), strings.ToLower(ff.family)) {
			picked = append(picked, i)
		}
	}
	if len(picked) == 0 && ff.index >= 0 && ff.index < len(descs) {
		picked = []int{ff.index}
	}
	var out []*faceRec
	for _, i := range picked {
		for _, rec := range expandFaceRecs(descs[i], path, i) {
			rec.color = cols[i]
			out = append(out, rec)
		}
	}
	return out
}

type sysFontCandidate struct {
	path   string
	index  int
	family string
	psName string
}

type sysFamilyEntry struct {
	faces []*faceRec
}

const (
	defaultFallbackMaxFiles = 4096
	defaultFallbackMaxDepth = 8
)

func platformFallbackDirs() []string {
	switch runtime.GOOS {
	case "darwin":
		return darwinDirs()
	case "linux":
		return linuxFallbackDirs()
	case "windows":
		return windowsFontDirs()
	default:
		return nil
	}
}

func (fs *FontSystem) resolveSystemFamily(canonName string) []*faceRec {
	if fs.closed || !fs.system || canonName == "" {
		return nil
	}
	if ent, ok := fs.sysFamilies[canonName]; ok {
		return ent.faces
	}
	lookup := fs.lookupSysFamily
	if lookup == nil {
		lookup = lookupSystemFamily
	}
	cands, available := lookup(canonName)
	var out []*faceRec
	if available {
		if len(cands) > 0 {
			out = fs.registerSystemCandidates(cands, canonName)
		}
	} else {
		fs.ensureFallbackIndex()
		for _, r := range fs.sysFallback[canonName] {
			if reg := fs.register(r); reg != nil && reg.id != 0 {
				out = append(out, reg)
			}
		}
	}
	if fs.sysFamilies == nil {
		fs.sysFamilies = map[string]sysFamilyEntry{}
	}
	fs.sysFamilies[canonName] = sysFamilyEntry{faces: out}
	return out
}

func (fs *FontSystem) registerSystemCandidates(cands []sysFontCandidate, canonName string) []*faceRec {
	// Group indices by path so multi-face collections open once.
	type fileGroup struct {
		path    string
		indices []int
		seenIdx map[int]bool
	}
	var order []string
	byPath := map[string]*fileGroup{}
	for _, c := range cands {
		if c.path == "" || c.index < 0 {
			continue
		}
		g := byPath[c.path]
		if g == nil {
			g = &fileGroup{path: c.path, seenIdx: map[int]bool{}}
			byPath[c.path] = g
			order = append(order, c.path)
		}
		if !g.seenIdx[c.index] {
			g.seenIdx[c.index] = true
			g.indices = append(g.indices, c.index)
		}
	}
	var out []*faceRec
	var buf []byte
	for _, path := range order {
		g := byPath[path]
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		lds, err := ot.NewLoaders(f)
		if err != nil {
			f.Close()
			continue
		}
		for _, idx := range g.indices {
			if idx >= len(lds) {
				continue
			}
			var d faceDesc
			d, buf = describeLoader(lds[idx], buf)
			// Verify the discovered face matches the requested family name.
			if familyKey(d.family) != canonName && familyKey(d.legacyFam) != canonName {
				// Platform index may match localized or WWS family names; allow when index candidate matches.
				matchedCand := false
				for _, c := range cands {
					if c.path == path && c.index == idx &&
						(familyKey(c.family) == canonName || (c.psName != "" && familyKey(d.psName) == familyKey(c.psName))) {
						matchedCand = true
						break
					}
				}
				if !matchedCand {
					continue
				}
			}
			col := detectColorFormat(lds[idx])
			for _, rec := range expandFaceRecs(d, path, idx) {
				rec.color = col
				if reg := fs.register(rec); reg != nil && reg.id != 0 {
					out = append(out, reg)
				}
			}
		}
		f.Close()
	}
	return out
}

func (fs *FontSystem) ensureFallbackIndex() {
	if fs.sysFallbackDone {
		return
	}
	fs.sysFallbackDone = true
	fs.sysFallback = map[string][]*faceRec{}
	dirs := fs.fallbackDirs
	if dirs == nil {
		dirs = platformFallbackDirs()
	}
	limit := fs.fallbackMaxFiles
	if limit <= 0 {
		limit = defaultFallbackMaxFiles
	}
	scanned := 0
	var buf []byte
	for _, root := range dirs {
		if scanned >= limit {
			break
		}
		root = filepath.Clean(root)
		baseDepth := strings.Count(root, string(filepath.Separator))
		_ = filepath.WalkDir(root, func(p string, d iofs.DirEntry, err error) error {
			if err != nil {
				return nil //nolint:nilerr // skip unreadable directories during fallback font scan
			}
			if d.IsDir() {
				if strings.Count(p, string(filepath.Separator))-baseDepth >= defaultFallbackMaxDepth {
					return filepath.SkipDir
				}
				return nil
			}
			if scanned >= limit {
				return filepath.SkipAll
			}
			switch strings.ToLower(filepath.Ext(p)) {
			case ".ttf", ".ttc", ".otf", ".otc", ".woff":
			default:
				return nil
			}
			scanned++
			buf = fs.indexFallbackFile(p, buf)
			return nil
		})
	}
}

func (fs *FontSystem) indexFallbackFile(p string, buf []byte) []byte {
	f, err := os.Open(p)
	if err != nil {
		return buf
	}
	defer f.Close()
	lds, err := ot.NewLoaders(f)
	if err != nil {
		return buf
	}
	for i, ld := range lds {
		var desc faceDesc
		desc, buf = describeLoader(ld, buf)
		if desc.family == "" {
			continue
		}
		col := detectColorFormat(ld)
		key := familyKey(desc.family)
		recs := expandFaceRecs(desc, p, i)
		for _, rec := range recs {
			rec.color = col
		}
		fs.sysFallback[key] = append(fs.sysFallback[key], recs...)
		if desc.legacyFam != "" {
			if legKey := familyKey(desc.legacyFam); legKey != key {
				fs.sysFallback[legKey] = append(fs.sysFallback[legKey], recs...)
			}
		}
	}
	return buf
}
