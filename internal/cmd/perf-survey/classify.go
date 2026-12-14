package main

import (
	"path"
	"slices"
	"strings"
)

// Modules, in report order.
const (
	moduleBuild     = "build"
	moduleLayout    = "layout"
	moduleText      = "text"
	modulePaint     = "paint"
	moduleSemantics = "semantics"
	modulePlatform  = "platform"
	moduleChart     = "chart"
	moduleApp       = "app"
	moduleOther     = "other"
)

var modules = []string{moduleBuild, moduleLayout, moduleText, modulePaint, moduleSemantics, modulePlatform, moduleChart, moduleApp, moduleOther}

// moduleRules map a file, relative to the module root, to its module; the
// first matching rule wins. A pattern ending in "/**" matches everything
// under a directory, a pattern without a slash matches the base name, and
// any other pattern is a path.Match pattern. The app module is the code
// that uses the framework (tests and benchmarks, loads, examples): what
// it allocates, an application would.
var moduleRules = []struct{ pattern, module string }{
	{"*_test.go", moduleApp},
	{"internal/loads/**", moduleApp},
	{"examples/**", moduleApp},

	{"internal/text/**", moduleText},
	{"ui/textword.go", moduleText},
	{"ui/rich.go", moduleText},
	{"ui/font_family.go", moduleText},
	{"ui/text_underline.go", moduleText},

	{"internal/layout/**", moduleLayout},
	{"ui/incremental_layout.go", moduleLayout},
	{"ui/layoutmap.go", moduleLayout},
	{"ui/layout_direction.go", moduleLayout},
	{"ui/grid.go", moduleLayout},
	{"ui/sizechange.go", moduleLayout},

	{"internal/paint/**", modulePaint},
	{"internal/scene/**", modulePaint},
	{"internal/gpu/**", modulePaint},
	{"internal/svg/**", modulePaint},
	{"ui/paint*.go", modulePaint},
	{"ui/repaint*.go", modulePaint},
	{"ui/layer.go", modulePaint},
	{"ui/canvas.go", modulePaint},
	{"ui/incremental_canvas.go", modulePaint},
	{"ui/image*.go", modulePaint},
	{"ui/vector_icon_*.go", modulePaint},
	{"ui/icon*.go", modulePaint},
	{"ui/screenshot*.go", modulePaint},

	{"ui/semantics*.go", moduleSemantics},
	{"ui/accessibility*.go", moduleSemantics},
	{"internal/platform/accesskit/**", moduleSemantics},

	{"internal/platform/**", modulePlatform},
	{"ui/platform_*.go", modulePlatform},
	{"ui/gpu_*.go", modulePlatform},
	{"ui/render_*.go", modulePlatform},
	{"ui/window_*.go", modulePlatform},
	{"ui/headless*.go", modulePlatform},
	{"ui/occlusion.go", modulePlatform},
	{"ui/clipboard.go", modulePlatform},
	{"ui/data_package.go", modulePlatform},
	{"ui/external_dnd.go", modulePlatform},
	{"ui/file_handle.go", modulePlatform},
	{"ui/notification.go", modulePlatform},
	{"ui/permission.go", modulePlatform},
	{"ui/system_integration.go", modulePlatform},
	{"ui/webview*.go", modulePlatform},
	{"ui/tray*.go", modulePlatform},
	{"ui/mac_menus.go", modulePlatform},
	{"ui/agent*.go", modulePlatform},

	{"chart/**", moduleChart},
	{"ui/**", moduleBuild},
}

func moduleOf(file string) string {
	for _, r := range moduleRules {
		if matchRule(r.pattern, file) {
			return r.module
		}
	}
	return moduleOther
}

func matchRule(pattern, file string) bool {
	if dir, ok := strings.CutSuffix(pattern, "/**"); ok {
		return strings.HasPrefix(file, dir+"/")
	}
	if !strings.Contains(pattern, "/") {
		ok, _ := path.Match(pattern, path.Base(file))
		return ok
	}
	ok, _ := path.Match(pattern, file)
	return ok
}

// Benchmark groups.
const (
	groupFrame    = "frame"
	groupNonFrame = "non-frame"
)

var groups = []string{groupFrame, groupNonFrame}

// nonFrameBenchmarks time work done once rather than every frame, besides
// those named for it (Parse, Decode, Cold): registering and indexing
// fonts, rebuilding a fallback chain whose cache entry is gone,
// rasterizing an icon before it is cached, and clipboard conversion.
var nonFrameBenchmarks = []string{"RegisterFont", "SystemFamilyIndex", "FamilyChain", "IconBuiltInRasterize", "RichClipboardRoundTrip"}

// groupOf returns the group of a benchmark from its top-level name. New
// benchmarks count as frame work unless their name says otherwise.
func groupOf(name string) string {
	top, _, _ := strings.Cut(strings.TrimPrefix(name, "Benchmark"), "/")
	for _, word := range []string{"Parse", "Decode", "Cold"} {
		if strings.Contains(top, word) {
			return groupNonFrame
		}
	}
	if slices.Contains(nonFrameBenchmarks, top) || strings.HasPrefix(top, "CFHTML") {
		return groupNonFrame
	}
	return groupFrame
}
