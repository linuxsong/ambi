package main

import (
	"slices"
	"strings"
)

const (
	modPrefix = "github.com/linuxsong/ambi"
	puregoPkg = "github.com/ebitengine/purego"
	gpuPkg    = modPrefix + "/internal/gpu"
)

var (
	allPublicPkgs = []string{
		"core", "theme", "widgets", "desktop", "dev",
		"netimage", "collections", "calendar", "editor",
		"chart", "kit", "agent",
	}
	nonCorePublicPkgs = []string{
		"theme", "widgets", "desktop", "dev",
		"netimage", "collections", "calendar", "editor",
		"chart", "kit", "agent",
	}
	layer234Pkgs = []string{
		"theme", "widgets", "desktop", "dev",
		"netimage", "collections", "calendar", "editor",
		"chart", "kit",
	}
	layer2Pkgs = []string{
		"theme", "widgets", "desktop", "dev",
		"netimage", "collections", "chart",
	}
	layer3Pkgs = []string{"calendar", "editor"}

	// knownGOOS and knownGOARCH avoid invoking `go tool dist list` so rules
	// and unit tests execute cleanly on js/wasm.
	knownGOOS = map[string]bool{
		"aix": true, "android": true, "darwin": true, "dragonfly": true,
		"freebsd": true, "illumos": true, "ios": true, "js": true,
		"linux": true, "netbsd": true, "openbsd": true, "plan9": true,
		"solaris": true, "wasip1": true, "windows": true,
	}
	knownGOARCH = map[string]bool{
		"386": true, "amd64": true, "arm": true, "arm64": true,
		"loong64": true, "mips": true, "mips64": true, "mips64le": true,
		"mipsle": true, "ppc64": true, "ppc64le": true, "riscv64": true,
		"s390x": true, "wasm": true,
	}
)

type violation struct {
	target string
	tags   string
	rule   string
	pkg    string
	detail string
}

type ruleChecker struct {
	spec       loadSpec
	violations []violation
}

func (c *ruleChecker) add(rule, pkg, detail string) {
	c.violations = append(c.violations, violation{
		target: c.spec.target.String(),
		tags:   c.spec.label(),
		rule:   rule,
		pkg:    pkg,
		detail: detail,
	})
}

func checkMatrix(sets []loadedSet) []violation {
	all := make([]violation, 0)
	for i := range sets {
		all = appendLoadedSet(all, &sets[i])
	}
	return all
}

func checkLoadedSet(set loadedSet) []violation {
	return appendLoadedSet(nil, &set)
}

func appendLoadedSet(dst []violation, set *loadedSet) []violation {
	c := &ruleChecker{spec: set.spec, violations: dst}
	for i := range set.pkgs {
		p := &set.pkgs[i]
		if set.spec.cgoEnabled == "1" && len(p.CgoFiles) > 0 {
			c.add("cgo is not allowed (D1200)", p.ImportPath, strings.Join(p.CgoFiles, ","))
		}
		c.checkPackage(p)
	}
	return c.violations
}

func (c *ruleChecker) checkPackage(p *pkgInfo) {
	c.checkGeneralRules(p)
	c.checkLowLevelInternalRules(p)
	c.checkIdleprobeRules(p)
	c.checkCorebridgeAndAgentserver(p)
	c.checkCoreRules(p)
	c.checkPublicLayerRules(p)
	c.checkGPURules(p)
	c.checkBrowserRules(p)
	c.checkMobileAndInputRules(p)
	c.checkChartRules(p)
	c.checkSHA256AndWebCryptoRules(p)
}

func (c *ruleChecker) checkIdleprobeRules(p *pkgInfo) {
	ip := p.ImportPath
	idleprobePkg := modPrefix + "/internal/idleprobe"
	if matchesTree(ip, idleprobePkg) {
		c.onlyAllowedWithXTest(
			p,
			isStdlib,
			func(imp string) bool {
				return isStdlib(imp) || matchesTree(imp, idleprobePkg)
			},
			"internal/idleprobe uses the standard library only",
		)
		return
	}
	if hasBuildTag(c.spec.tags, "ambi_metrics") && isIdleprobeAllowedPkg(ip) {
		return
	}
	rule := "only core, e2e/testdata/idleprobe and internal/cmd/idlecheck under ambi_metrics may import internal/idleprobe"
	c.forbidImports(p, func(imp string) bool {
		return matchesTree(imp, idleprobePkg)
	}, rule)
	c.forbidTestImports(p, func(imp string) bool {
		return matchesTree(imp, idleprobePkg)
	}, rule+" from tests")
}

func (c *ruleChecker) checkGeneralRules(p *pkgInfo) {
	ip := p.ImportPath
	if matchesTree(ip, modPrefix+"/examples") {
		c.forbidImports(p, func(imp string) bool {
			return matchesTree(imp, modPrefix+"/internal")
		}, "examples use public packages only")
		c.forbidTestImports(p, func(imp string) bool {
			return matchesTree(imp, modPrefix+"/internal") && imp != modPrefix+"/internal/testexcl"
		}, "examples tests use public packages and internal/testexcl only (D3410)")
	}
	c.checkExamplesHelloRules(p)
	if ip == modPrefix+"/internal/testexcl" {
		c.onlyAllowed(p, isStdlib, "testexcl uses the standard library only (D3410)")
	} else {
		c.forbidDeps(p, func(dep string) bool {
			return dep == "testing"
		}, "non-test packages must not depend on testing")
	}
	if ip == modPrefix+"/internal/cmd/appkit-wait" {
		c.onlyAllowed(p, func(imp string) bool {
			return isStdlib(imp) || matchesTree(imp, puregoPkg) || imp == modPrefix+"/internal/runlooptrace"
		}, "the AppKit dispatch probe uses no ambi package but the run-loop trace (D3522, D3523)")
	}
	if ip == modPrefix+"/internal/runlooptrace" {
		c.onlyAllowed(p, func(imp string) bool {
			return isStdlib(imp) || matchesTree(imp, puregoPkg)
		}, "the run-loop trace depends on purego only (D3523)")
	}
	if matchesTree(ip, modPrefix+"/cmd/ambi-agent") {
		c.onlyAllowed(p, func(imp string) bool {
			return isStdlib(imp) || matchesTree(imp, modPrefix+"/agent")
		}, "ambi-agent uses the agent protocol only")
	}
	if ip == modPrefix+"/cmd/ambi-bundle" {
		c.onlyAllowed(p, func(imp string) bool {
			return isStdlib(imp) || imp == modPrefix+"/internal/nativedeps" || matchesTree(imp, "golang.org/x/image")
		}, "ambi-bundle uses nativedeps and image helpers only")
	}
	if ip == modPrefix+"/cmd/ambi-dependencies" {
		if c.spec.target.isDesktop() {
			c.onlyAllowed(p, func(imp string) bool {
				return isStdlib(imp) || imp == modPrefix+"/internal/nativedeps" ||
					imp == "golang.org/x/sys/unix" || imp == "golang.org/x/sys/windows"
			}, "ambi-dependencies desktop builds use nativedeps and OS sys primitives only")
		} else {
			c.onlyAllowed(p, func(imp string) bool {
				return isStdlib(imp) || imp == modPrefix+"/internal/nativedeps"
			}, "ambi-dependencies mobile/js builds use nativedeps and stdlib only")
		}
	}
	if ip == modPrefix+"/internal/nativedeps" {
		c.onlyAllowed(p, isStdlib, "nativedeps manifest uses the standard library only")
	}
	if matchesTree(ip, modPrefix+"/agent") {
		c.onlyAllowed(p, isStdlib, "agent protocol uses the standard library only (ADR-128 §3.1)")
	}
}

func (c *ruleChecker) checkExamplesHelloRules(p *pkgInfo) {
	if p.ImportPath != modPrefix+"/examples/hello" {
		return
	}
	c.forbidImports(p, func(imp string) bool {
		return matchesAnyTree(imp, "encoding/json", modPrefix+"/core/webview")
	}, "examples/hello must not directly import encoding/json or core/webview")
	c.onlyAllowed(p, func(imp string) bool {
		return imp == "fmt" || imp == "os" || imp == modPrefix+"/core"
	}, "examples/hello production code may only import fmt, os and core")
	c.forbidTestImports(p, func(imp string) bool {
		return imp != "testing" && imp != modPrefix+"/dev"
	}, "examples/hello tests may only import testing and dev")
}

func (c *ruleChecker) checkLowLevelInternalRules(p *pkgInfo) {
	ip := p.ImportPath
	if isManagedLowLevelInternal(ip) {
		c.forbidImports(p, isAnyPublicOrLegacyUI, "low-level internal packages must not import public packages")
	}
	if matchesTree(ip, modPrefix+"/internal/themecalc") {
		c.onlyAllowedWithXTest(
			p,
			isStdlib,
			func(imp string) bool {
				return isStdlib(imp) || matchesTree(imp, modPrefix+"/internal/themecalc")
			},
			"themecalc uses the standard library only",
		)
	}
	if matchesTree(ip, modPrefix+"/internal/localedata") {
		c.onlyAllowedWithXTest(
			p,
			isStdlib,
			func(imp string) bool {
				return isStdlib(imp) || matchesTree(imp, modPrefix+"/internal/localedata")
			},
			"localedata uses the standard library only",
		)
	}
	if matchesTree(ip, modPrefix+"/internal/imagepolicy") {
		c.onlyAllowedWithXTest(
			p,
			isStdlib,
			func(imp string) bool {
				return isStdlib(imp) || matchesTree(imp, modPrefix+"/internal/imagepolicy")
			},
			"imagepolicy uses the standard library only",
		)
	}
	if matchesTree(ip, modPrefix+"/internal/webglyph") {
		c.onlyAllowedWithXTest(
			p,
			isStdlib,
			func(imp string) bool {
				return isStdlib(imp) || matchesTree(imp, modPrefix+"/internal/webglyph")
			},
			"webglyph uses the standard library only",
		)
	}
	if matchesTree(ip, modPrefix+"/internal/cldr") {
		allowCLDR := func(imp string) bool {
			return isStdlib(imp) || matchesTree(imp, modPrefix+"/internal/localedata")
		}
		c.onlyAllowedWithXTest(
			p,
			allowCLDR,
			func(imp string) bool {
				return allowCLDR(imp) || matchesTree(imp, modPrefix+"/internal/cldr")
			},
			"cldr uses the standard library and internal/localedata only",
		)
	}
	if matchesTree(ip, modPrefix+"/internal/swrender") {
		c.onlyAllowed(p, func(imp string) bool {
			return isStdlib(imp) || imp == modPrefix+"/internal/scene" || matchesTree(imp, modPrefix+"/internal/swrender")
		}, "swrender uses stdlib and internal/scene only")
	}
	if matchesTree(ip, modPrefix+"/internal/swscreenshot") {
		c.onlyAllowedAll(p, func(imp string) bool {
			return isStdlib(imp) ||
				imp == modPrefix+"/internal/scene" ||
				imp == modPrefix+"/internal/swrender" ||
				matchesTree(imp, modPrefix+"/internal/swscreenshot")
		}, "swscreenshot uses stdlib, internal/scene and internal/swrender only")
	}
	if ip != modPrefix+"/dev" && !matchesTree(ip, modPrefix+"/internal/swscreenshot") {
		c.forbidImports(p, func(imp string) bool {
			return matchesTree(imp, modPrefix+"/internal/swscreenshot")
		}, "only dev may import internal/swscreenshot")
		c.forbidTestImports(p, func(imp string) bool {
			return matchesTree(imp, modPrefix+"/internal/swscreenshot")
		}, "only dev tests may import internal/swscreenshot")
	}
	if matchesAnyTree(ip,
		modPrefix+"/internal/layout",
		modPrefix+"/internal/text",
		modPrefix+"/internal/scene",
		modPrefix+"/internal/paint",
	) {
		c.forbidImports(p, func(imp string) bool {
			return matchesAnyTree(imp,
				modPrefix+"/ui",
				modPrefix+"/agent",
				modPrefix+"/internal/gpu",
				modPrefix+"/internal/platform",
			)
		}, "pure packages stay pure")
	}
	if matchesTree(ip, modPrefix+"/internal/platform") {
		c.forbidImports(p, func(imp string) bool {
			return matchesAnyTree(imp,
				modPrefix+"/ui",
				modPrefix+"/internal/gpu",
				modPrefix+"/internal/layout",
				modPrefix+"/internal/text",
			)
		}, "platform depends only on platform types")
	}
	if ip == modPrefix+"/internal/platform/accesskit" {
		c.onlyAllowed(p, func(imp string) bool {
			return isStdlib(imp) || imp == modPrefix+"/internal/platform" || imp == puregoPkg
		}, "AccessKit depends on platform types and purego only")
	}
	if ip == modPrefix+"/internal/platform/axplan" {
		c.onlyAllowedAll(p, func(imp string) bool {
			return isStdlib(imp) ||
				imp == modPrefix+"/internal/platform" ||
				imp == modPrefix+"/internal/platform/axplan"
		}, "axplan depends on stdlib and internal/platform only")
	}
	if ip == modPrefix+"/internal/platform/dbusconn" {
		c.onlyAllowedAll(p, func(imp string) bool {
			return isStdlib(imp) ||
				imp == "github.com/godbus/dbus/v5" ||
				imp == modPrefix+"/internal/platform/dbusconn"
		}, "dbusconn depends on stdlib and godbus only")
	}
	if ip == modPrefix+"/internal/platform/atspi" {
		c.onlyAllowedAll(p, func(imp string) bool {
			return isStdlib(imp) ||
				imp == modPrefix+"/internal/platform" ||
				imp == modPrefix+"/internal/platform/axplan" ||
				imp == modPrefix+"/internal/platform/dbusconn" ||
				imp == modPrefix+"/internal/platform/linuxdesktop" ||
				imp == "github.com/godbus/dbus/v5" ||
				imp == modPrefix+"/internal/platform/atspi"
		}, "atspi depends on stdlib, platform, axplan, dbusconn, linuxdesktop and godbus only")
	}
	if isAnyPublicOrLegacyUI(ip) {
		c.forbidImports(p, func(imp string) bool {
			return matchesTree(imp, modPrefix+"/internal/platform/accesskit")
		}, "only platform backends use AccessKit")
		c.forbidImports(p, func(imp string) bool {
			return matchesTree(imp, modPrefix+"/internal/platform/atspi")
		}, "only platform backends use atspi")
		c.forbidImports(p, func(imp string) bool {
			return matchesTree(imp, modPrefix+"/internal/platform/axplan")
		}, "only platform backends use axplan")
		c.forbidImports(p, func(imp string) bool {
			return matchesTree(imp, modPrefix+"/internal/platform/dbusconn")
		}, "only platform backends use dbusconn")
	}
	if ip == gpuPkg {
		c.forbidImports(p, func(imp string) bool {
			return matchesAnyTree(imp,
				modPrefix+"/ui",
				modPrefix+"/agent",
				modPrefix+"/internal/layout",
			) || strings.HasPrefix(imp, modPrefix+"/internal/platform/")
		}, "gpu renders scenes only")
	}
}

func (c *ruleChecker) checkCorebridgeAndAgentserver(p *pkgInfo) {
	ip := p.ImportPath
	if matchesTree(ip, modPrefix+"/internal/corebridge") {
		c.onlyAllowed(p, isStdlib, "corebridge uses the standard library only")
	}
	if !isCorebridgeAllowedPkg(ip) {
		rule := "only core, dev, desktop and internal/agentserver may import internal/corebridge"
		if c.spec.tags == "ambi_dev" {
			rule += " under ambi_dev"
		}
		c.forbidImports(p, func(imp string) bool {
			return matchesTree(imp, modPrefix+"/internal/corebridge")
		}, rule)
		c.forbidTestImports(p, func(imp string) bool {
			return matchesTree(imp, modPrefix+"/internal/corebridge")
		}, rule+" from tests")
	}

	if matchesTree(ip, modPrefix+"/internal/agentserver") {
		c.onlyAllowed(p, func(imp string) bool {
			return isStdlib(imp) ||
				matchesTree(imp, modPrefix+"/agent") ||
				matchesTree(imp, modPrefix+"/internal/corebridge") ||
				imp == "golang.org/x/sys/unix" ||
				imp == "golang.org/x/sys/windows"
		}, "agentserver uses stdlib, agent, corebridge and golang.org/x/sys/(unix|windows) only")
	}
	if c.spec.tags == "ambi_dev" {
		if !isAgentserverAllowedDevPkg(ip) {
			c.forbidImports(p, func(imp string) bool {
				return matchesTree(imp, modPrefix+"/internal/agentserver")
			}, "only core (-tags ambi_dev) and dev may import internal/agentserver")
			c.forbidTestImports(p, func(imp string) bool {
				return matchesTree(imp, modPrefix+"/internal/agentserver")
			}, "only core (-tags ambi_dev) and dev tests may import internal/agentserver")
		}
		return
	}
	if !isAgentserverAllowedDefaultPkg(ip) {
		c.forbidImports(p, func(imp string) bool {
			return matchesTree(imp, modPrefix+"/internal/agentserver")
		}, "default builds outside dev must not import internal/agentserver")
		c.forbidTestImports(p, func(imp string) bool {
			return matchesTree(imp, modPrefix+"/internal/agentserver")
		}, "default builds outside dev must not import internal/agentserver from tests")
	}
}

func (c *ruleChecker) checkCoreRules(p *pkgInfo) {
	ip := p.ImportPath
	if matchesTree(ip, modPrefix+"/internal/text") {
		c.forbidDeps(p, func(dep string) bool {
			return matchesTree(dep, "regexp")
		}, "internal/text must not depend on regexp on any platform")
	}
	if !matchesTree(ip, modPrefix+"/core") {
		return
	}

	isCoreRoot := ip == modPrefix+"/core"
	isDevBuild := c.spec.tags == "ambi_dev"
	// Note: do not check transitive encoding/json on core because log/slog in
	// internal/gpu pulls its source package; zero linked symbols are enforced
	// via go tool nm in M1.8/M2.7.
	c.forbidImports(p, func(imp string) bool {
		return isCoreForbiddenDirectImport(imp, isCoreRoot, isDevBuild)
	}, coreDirectImportRuleMsg(isDevBuild))
	c.forbidImports(p, func(imp string) bool {
		return matchesTree(imp, puregoPkg)
	}, "core must not directly import purego (platform/gpu internal packages own FFI bindings)")
	c.forbidDeps(p, func(dep string) bool {
		if matchesTree(dep, "net/http") || matchesTree(dep, "crypto/tls") || dep == "flag" ||
			matchesTree(dep, modPrefix+"/internal/cldr") || isUnicodeNormDep(dep) {
			return true
		}
		return !isDevBuild && matchesTree(dep, modPrefix+"/agent")
	}, coreTransitiveDepRuleMsg(isDevBuild))
	c.forbidTestDeps(p, func(dep string) bool {
		return matchesTree(dep, "net/http") || matchesTree(dep, "crypto/tls")
	}, "core tests must not depend on net/http or crypto/tls (ADR-123 §5)")
	isSwrenderOrSwscreenshot := func(path string) bool {
		return matchesAnyTree(path, modPrefix+"/internal/swrender", modPrefix+"/internal/swscreenshot")
	}
	c.forbidDeps(p, isSwrenderOrSwscreenshot,
		"core must not directly or transitively depend on internal/swrender or internal/swscreenshot (ADR-128 Q3)")
	c.forbidTestDeps(p, isSwrenderOrSwscreenshot,
		"core tests must not depend on internal/swrender or internal/swscreenshot (ADR-128 Q3)")

	// On darwin, github.com/ebitengine/purego/objc transitively pulls in regexp,
	// so core enforces transitive zero regexp only off darwin.
	if c.spec.target.goos != "darwin" {
		c.forbidDeps(p, func(dep string) bool {
			return matchesTree(dep, "regexp")
		}, c.spec.target.goos+" core must not transitively depend on regexp")
	}
}

func isUnicodeNormDep(path string) bool {
	return path == "unicode/norm" ||
		strings.HasPrefix(path, "unicode/norm/") ||
		strings.HasSuffix(path, "/unicode/norm") ||
		strings.Contains(path, "/unicode/norm/")
}

func isCoreForbiddenDirectImport(imp string, isCoreRoot, isDevBuild bool) bool {
	if matchesAnyTree(imp,
		"net/http", "crypto/tls", "regexp",
		modPrefix+"/internal/cldr",
		modPrefix+"/agent",
		modPrefix+"/ui",
	) || imp == "flag" || isUnicodeNormDep(imp) {
		return true
	}
	if isCoreRoot && matchesAnyTree(imp, "encoding/json", modPrefix+"/core/webview") {
		return true
	}
	if !isDevBuild && matchesTree(imp, modPrefix+"/internal/agentserver") {
		return true
	}
	for _, pkg := range layer234Pkgs {
		if matchesTree(imp, modPrefix+"/"+pkg) {
			return true
		}
	}
	return false
}

func coreDirectImportRuleMsg(isDevBuild bool) string {
	if isDevBuild {
		return "core (-tags ambi_dev) must not directly import net/http, crypto/tls, unicode/norm, regexp, flag, encoding/json, core/webview, internal/cldr, agent or upper public layers"
	}
	return "core default build must not directly import net/http, crypto/tls, unicode/norm, regexp, flag, encoding/json, core/webview, internal/cldr, internal/agentserver, agent or upper public layers"
}

func coreTransitiveDepRuleMsg(isDevBuild bool) string {
	if isDevBuild {
		return "core (-tags ambi_dev) must not transitively depend on net/http, crypto/tls, unicode/norm, flag or internal/cldr"
	}
	return "core must not transitively depend on net/http, crypto/tls, unicode/norm, flag, internal/cldr or agent"
}

func (c *ruleChecker) checkPublicLayerRules(p *pkgInfo) {
	ip := p.ImportPath
	top, isNonCore := matchPublicPkg(ip, nonCorePublicPkgs)
	if isNonCore {
		c.checkNonCoreLayerRules(p, top)
	}
	if ip == modPrefix+"/core" || strings.HasPrefix(ip, modPrefix+"/core/") || (isNonCore && top != "calendar") {
		c.forbidImports(p, func(imp string) bool {
			return matchesTree(imp, modPrefix+"/internal/cldr")
		}, "only calendar may import internal/cldr among public packages")
	}
}

func (c *ruleChecker) checkNonCoreLayerRules(p *pkgInfo, top string) {
	ip := p.ImportPath
	if slices.Contains(layer2Pkgs, top) {
		c.forbidImports(p, func(imp string) bool {
			return matchesAnyTree(imp, modPrefix+"/calendar", modPrefix+"/editor", modPrefix+"/kit", modPrefix+"/ui")
		}, "layer 2 packages must not import layer 3, layer 4 or legacy ui")
		if top != "dev" {
			c.forbidImports(p, func(imp string) bool {
				return matchesTree(imp, modPrefix+"/dev")
			}, "non-dev layer 2 packages must not import dev")
		}
		if top != "desktop" {
			c.forbidImports(p, func(imp string) bool {
				return matchesTree(imp, modPrefix+"/desktop")
			}, "cross-platform layer 2 packages must not import desktop")
		}
	}
	if top == "dev" {
		c.forbidImports(p, func(imp string) bool {
			return matchesAnyTree(imp,
				modPrefix+"/widgets",
				modPrefix+"/theme",
				modPrefix+"/chart",
				modPrefix+"/netimage",
				modPrefix+"/collections",
			)
		}, "dev must not import widgets, theme, chart, netimage or collections")
	}
	if top == "widgets" {
		c.checkWidgetsRules(p, ip, top)
	}
	if top == "theme" {
		selfBase := modPrefix + "/theme"
		c.onlyAllowed(p, func(imp string) bool {
			return isStdlib(imp) ||
				matchesTree(imp, modPrefix+"/core") ||
				matchesTree(imp, selfBase) ||
				imp == modPrefix+"/internal/themecalc"
		}, "theme may only import stdlib, core, internal/themecalc and theme packages")
	}
	if top == "collections" {
		selfBase := modPrefix + "/collections"
		c.onlyAllowed(p, func(imp string) bool {
			return isStdlib(imp) || matchesTree(imp, modPrefix+"/core") || matchesTree(imp, selfBase)
		}, "collections may only import stdlib, core and collections packages")
	}
	if top == "netimage" {
		c.checkNetimageRules(p)
	}
	if slices.Contains(layer3Pkgs, top) {
		c.forbidImports(p, func(imp string) bool {
			return matchesAnyTree(imp, modPrefix+"/kit", modPrefix+"/dev", modPrefix+"/desktop", modPrefix+"/ui")
		}, "layer 3 packages must not import layer 4 kit, dev, desktop or legacy ui")
	}
	if top == "kit" {
		c.forbidImports(p, func(imp string) bool {
			return matchesAnyTree(imp, modPrefix+"/dev", modPrefix+"/desktop", modPrefix+"/ui", modPrefix+"/internal")
		}, "layer 4 kit packages must not import dev, desktop, legacy ui or internal packages")
	}

	c.checkUpperPublicInternalImports(p, top)
	c.checkNonCoreTestsD2Q5(p, isPrivateSubpackage(ip, top))
}

func (c *ruleChecker) checkWidgetsRules(p *pkgInfo, ip, top string) {
	c.forbidImports(p, func(imp string) bool {
		return matchesTree(imp, modPrefix+"/theme")
	}, "widgets must not import theme (ADR-128 §3.2 rule 1)")
	c.onlyAllowed(p, func(imp string) bool {
		return isStdlib(imp) || matchesTree(imp, modPrefix+"/core") || matchesTree(imp, modPrefix+"/widgets")
	}, "widgets may only import stdlib, core and widgets packages")
	c.forbidImports(p, func(imp string) bool {
		return imp == "reflect"
	}, "widgets production packages must not import reflect (Q9=A)")
	if !isPrivateSubpackage(ip, top) {
		for _, file := range p.TestGoFiles {
			c.add("widgets public packages must use external package widgets_test tests (ADR-128)", p.ImportPath, file)
		}
	}
}

func isNetimageProdAllowed(imp string) bool {
	return isStdlib(imp) ||
		matchesTree(imp, modPrefix+"/core") ||
		matchesTree(imp, modPrefix+"/netimage") ||
		imp == modPrefix+"/internal/imagepolicy" ||
		imp == "golang.org/x/image/webp" ||
		imp == "golang.org/x/image/bmp" ||
		imp == "golang.org/x/image/tiff"
}

func (c *ruleChecker) checkNetimageRules(p *pkgInfo) {
	c.onlyAllowed(p, isNetimageProdAllowed,
		"netimage may only import stdlib, core, internal/imagepolicy, netimage and x/image/(webp|bmp|tiff)")
	for _, imp := range p.TestImports {
		if !isNetimageProdAllowed(imp) && imp != modPrefix+"/internal/testexcl" {
			c.add("netimage internal tests may only import stdlib, core, internal/imagepolicy, netimage, x/image/(webp|bmp|tiff) and internal/testexcl", p.ImportPath, imp)
		}
	}
	for _, imp := range p.XTestImports {
		if !isNetimageProdAllowed(imp) && !matchesTree(imp, modPrefix+"/dev") && imp != modPrefix+"/internal/testexcl" {
			c.add("netimage external tests may only import stdlib, core, internal/imagepolicy, netimage, dev, x/image/(webp|bmp|tiff) and internal/testexcl", p.ImportPath, imp)
		}
	}
}

func (c *ruleChecker) checkUpperPublicInternalImports(p *pkgInfo, top string) {
	allowed := upperInternalAllowlist(top)
	rule := "cross-platform upper public packages must not import ambi internals"
	switch top {
	case "calendar":
		rule = "calendar may only import internal/cldr among ambi internals"
	case "theme":
		rule = "theme may only import internal/themecalc among ambi internals"
	case "netimage":
		rule = "netimage may only import internal/imagepolicy among ambi internals"
	case "dev":
		rule = "dev may only import internal/corebridge, internal/agentserver and internal/swscreenshot among ambi internals"
	case "desktop":
		rule = "desktop may only import internal/corebridge among ambi internals"
	}
	c.forbidImports(p, func(imp string) bool {
		return matchesTree(imp, modPrefix+"/internal") && !matchesAnyTree(imp, allowed...)
	}, rule)
	c.forbidTestImports(p, func(imp string) bool {
		if !matchesTree(imp, modPrefix+"/internal") {
			return false
		}
		if imp == modPrefix+"/internal/testexcl" {
			return false
		}
		return !matchesAnyTree(imp, allowed...)
	}, rule+" from tests (only internal/testexcl is additionally allowed)")
}

func (c *ruleChecker) checkNonCoreTestsD2Q5(p *pkgInfo, isPrivate bool) {
	if !isPrivate {
		for _, file := range p.TestGoFiles {
			if !isAllowedInternalTestFile(file) {
				c.add("non-core public package in-package tests must use *_internal_test.go naming (D2-Q5)", p.ImportPath, file)
			}
		}
	}
	for _, imp := range p.TestImports {
		if matchesTree(imp, modPrefix+"/dev") {
			c.add("non-core public package internal tests must not import ambi/dev (D2-Q5)", p.ImportPath, imp)
		}
	}
}

func (c *ruleChecker) checkGPURules(p *pkgInfo) {
	ip := p.ImportPath
	if ip == gpuPkg || ip == gpuPkg+"/webgpu" {
		c.forbidImports(p, func(imp string) bool {
			return matchesAnyTree(imp,
				puregoPkg,
				"syscall/js",
				gpuPkg+"/wgpunative",
				gpuPkg+"/browser",
				gpuPkg+"/webgputest",
				gpuPkg+"/metalnative",
				gpuPkg+"/vulkannative",
				gpuPkg+"/d3d11native",
			)
		}, "renderer and interface are backend-independent")
	}
	if ip == gpuPkg+"/webgpu" {
		c.onlyAllowed(p, func(imp string) bool {
			return isStdlib(imp) || imp == modPrefix+"/internal/platform"
		}, "webgpu shares only the surface target")
	}
	if ip == gpuPkg+"/webgputest" {
		c.onlyAllowed(p, func(imp string) bool {
			return isStdlib(imp) || imp == gpuPkg+"/webgpu" || imp == modPrefix+"/internal/platform"
		}, "recording device uses only the device contract and surface target")
		c.forbidImports(p, func(imp string) bool {
			return matchesTree(imp, "syscall/js")
		}, "recording device is portable")
	}
	if !c.spec.target.isMobileOrJS() {
		if ip == gpuPkg+"/wgpunative" {
			c.onlyAllowed(p, func(imp string) bool {
				return isStdlib(imp) || imp == gpuPkg+"/webgpu" || imp == modPrefix+"/internal/platform" ||
					imp == puregoPkg || imp == "golang.org/x/sys/windows"
			}, "native binding depends on the device contract")
		}
		if ip == modPrefix+"/internal/cmd/gpu-device-cost" {
			c.onlyAllowed(p, func(imp string) bool {
				return isStdlib(imp) || imp == gpuPkg || imp == gpuPkg+"/wgpunative" ||
					imp == modPrefix+"/internal/scene" || imp == puregoPkg || imp == "golang.org/x/sys/windows"
			}, "device cost tool uses GPU, scene and system memory APIs")
		}
	}

	c.checkMetalAndWgpuUsers(p)
	c.checkVulkanRules(p)
	c.checkD3D11Rules(p)
}

func (c *ruleChecker) checkBrowserRules(p *pkgInfo) {
	ip := p.ImportPath
	inBrowser := matchesTree(ip, gpuPkg+"/browser")
	isLegacySmoke := ip == modPrefix+"/internal/cmd/web-gpu-smoke"
	isImageSmoke := ip == modPrefix+"/internal/cmd/web-image-smoke"
	isSmoke := isLegacySmoke || isImageSmoke
	inWebPlat := matchesTree(ip, modPrefix+"/internal/platform/web")
	isAmbiWeb := ip == modPrefix+"/internal/cmd/ambi-web"
	isWebPlatSmoke := ip == modPrefix+"/internal/cmd/web-platform-smoke"
	isWebGlyphSmoke := ip == modPrefix+"/internal/cmd/web-glyph-smoke"

	if inBrowser {
		c.onlyAllowed(p, func(imp string) bool {
			return isStdlib(imp) ||
				imp == gpuPkg+"/webgpu" ||
				imp == modPrefix+"/internal/platform" ||
				imp == modPrefix+"/internal/imagepolicy" ||
				matchesTree(imp, gpuPkg+"/browser")
		}, "browser backend uses stdlib, webgpu, platform, imagepolicy and browser packages only")
	}
	if isSmoke {
		rule := "web-image-smoke uses stdlib (without syscall/js), gpu, webgpu, gpu/browser, platform, scene, swrender and imagepolicy only"
		if isLegacySmoke {
			rule = "web-gpu-smoke uses stdlib (without syscall/js), internal/sha256, gpu, webgpu, gpu/browser, platform, scene and swrender only"
		}
		c.onlyAllowed(p, func(imp string) bool {
			return (isStdlib(imp) && imp != "syscall/js") ||
				(isLegacySmoke && imp == modPrefix+"/internal/sha256") ||
				imp == gpuPkg ||
				imp == gpuPkg+"/webgpu" ||
				imp == gpuPkg+"/browser" ||
				imp == modPrefix+"/internal/platform" ||
				imp == modPrefix+"/internal/scene" ||
				imp == modPrefix+"/internal/swrender" ||
				(isImageSmoke && imp == modPrefix+"/internal/imagepolicy")
		}, rule)
	}
	if inWebPlat {
		c.onlyAllowedAll(p, func(imp string) bool {
			return (isStdlib(imp) && (c.spec.target.goos == "js" || imp != "syscall/js")) ||
				imp == modPrefix+"/internal/platform" ||
				imp == modPrefix+"/internal/platform/axplan" ||
				imp == modPrefix+"/internal/webglyph" ||
				matchesTree(imp, modPrefix+"/internal/platform/web")
		}, "web platform uses stdlib (syscall/js on js/wasm only), internal/platform, internal/platform/axplan, internal/webglyph and internal/platform/web packages only")
	}
	if isAmbiWeb {
		c.onlyAllowedAll(p, func(imp string) bool {
			return (isStdlib(imp) && imp != "syscall/js") ||
				imp == modPrefix+"/internal/platform/web" ||
				imp == gpuPkg+"/browser"
		}, "ambi-web uses stdlib (without syscall/js), internal/platform/web and gpu/browser only")
	}
	if isWebPlatSmoke {
		c.onlyAllowedAll(p, func(imp string) bool {
			return (isStdlib(imp) && imp != "syscall/js") ||
				imp == modPrefix+"/internal/platform" ||
				imp == modPrefix+"/internal/platform/web" ||
				imp == gpuPkg+"/webgpu" ||
				imp == gpuPkg+"/browser"
		}, "web-platform-smoke uses stdlib (without syscall/js), platform, platform/web, webgpu and gpu/browser only")
	}
	if isWebGlyphSmoke {
		c.onlyAllowedAll(p, func(imp string) bool {
			return (isStdlib(imp) && imp != "syscall/js") ||
				imp == modPrefix+"/internal/platform/web" ||
				imp == modPrefix+"/internal/text" ||
				imp == modPrefix+"/internal/webglyph" ||
				imp == modPrefix+"/internal/scene"
		}, "web-glyph-smoke uses stdlib (without syscall/js), platform/web, text, webglyph and scene only")
	}
	if !inBrowser && !isSmoke && !isAmbiWeb && !isWebPlatSmoke {
		c.forbidImports(p, func(imp string) bool {
			return matchesTree(imp, gpuPkg+"/browser")
		}, "only gpu/browser, web-gpu-smoke, web-image-smoke, ambi-web and web-platform-smoke may import gpu/browser")
		c.forbidTestImports(p, func(imp string) bool {
			return matchesTree(imp, gpuPkg+"/browser")
		}, "only gpu/browser, web-gpu-smoke, web-image-smoke, ambi-web and web-platform-smoke tests may import gpu/browser")
	}
	if !inWebPlat && !isAmbiWeb && !isWebPlatSmoke && !isWebGlyphSmoke {
		c.forbidImports(p, func(imp string) bool {
			return matchesTree(imp, modPrefix+"/internal/platform/web")
		}, "only internal/platform/web, ambi-web, web-platform-smoke and web-glyph-smoke may import internal/platform/web")
		c.forbidTestImports(p, func(imp string) bool {
			return matchesTree(imp, modPrefix+"/internal/platform/web")
		}, "only internal/platform/web, ambi-web, web-platform-smoke and web-glyph-smoke tests may import internal/platform/web")
	}
	if !(c.spec.target.goos == "js" && (inBrowser || inWebPlat)) {
		c.forbidImports(p, func(imp string) bool {
			return matchesTree(imp, "syscall/js")
		}, "only gpu/browser and internal/platform/web on js/wasm may import syscall/js")
		c.forbidTestImports(p, func(imp string) bool {
			return matchesTree(imp, "syscall/js")
		}, "only gpu/browser and internal/platform/web tests on js/wasm may import syscall/js")
	}
}

func (c *ruleChecker) checkMetalAndWgpuUsers(p *pkgInfo) {
	ip := p.ImportPath
	isMetalTag := c.spec.tags == "ambi_metal_native" || c.spec.tags == "ambi_metrics,ambi_metal_native"
	if c.spec.target.isDarwinArm64() {
		if ip == gpuPkg+"/metalnative" {
			c.onlyAllowed(p, func(imp string) bool {
				return isStdlib(imp) || imp == gpuPkg+"/webgpu" ||
					imp == modPrefix+"/internal/platform" || matchesTree(imp, puregoPkg)
			}, "native Metal backend depends on the device contract, surface target and purego only")
		}
		if isMetalTag {
			if ip != gpuPkg+"/wgpunative" && ip != modPrefix+"/internal/cmd/gpu-device-cost" {
				c.forbidDeps(p, func(dep string) bool {
					return matchesTree(dep, gpuPkg+"/wgpunative")
				}, c.spec.tags+" packages outside gpu-device-cost must not depend on wgpunative")
			}
			if matchesTree(ip, modPrefix+"/core") {
				c.forbidTestImports(p, func(imp string) bool {
					return matchesTree(imp, gpuPkg+"/wgpunative")
				}, c.spec.tags+" core tests must not import wgpunative")
			}
			if ip != modPrefix+"/core" {
				c.forbidImports(p, func(imp string) bool {
					return matchesTree(imp, gpuPkg+"/metalnative")
				}, "only core assembles metalnative under "+c.spec.tags)
			}
		}
	} else if ip == gpuPkg+"/metalnative" {
		c.onlyAllowed(p, func(imp string) bool {
			return isStdlib(imp) || imp == gpuPkg+"/webgpu"
		}, "non-darwin/arm64 Metal stub depends on webgpu only")
	}

	if !isMetalTag && ip != gpuPkg+"/metalnative" {
		c.forbidDeps(p, func(dep string) bool {
			return matchesTree(dep, gpuPkg+"/metalnative")
		}, "default build must not depend on metalnative")
	}
	if ip != modPrefix+"/core" && ip != modPrefix+"/internal/cmd/gpu-device-cost" {
		c.forbidImports(p, func(imp string) bool {
			return matchesTree(imp, gpuPkg+"/wgpunative")
		}, "only desktop core, the device cost tool and tests assemble the native backend")
	}
}

func (c *ruleChecker) checkVulkanRules(p *pkgInfo) {
	ip := p.ImportPath
	if ip == gpuPkg+"/vulkannative" {
		if c.spec.target.isLinuxDesktop() {
			c.onlyAllowed(p, func(imp string) bool {
				return isStdlib(imp) || imp == gpuPkg+"/webgpu" ||
					imp == modPrefix+"/internal/platform" || matchesTree(imp, puregoPkg)
			}, "native Vulkan backend depends on the device contract, surface target and purego only")
		} else {
			c.onlyAllowed(p, func(imp string) bool {
				return isStdlib(imp) || imp == gpuPkg+"/webgpu" ||
					imp == modPrefix+"/internal/platform"
			}, "non-linux desktop Vulkan stub depends on webgpu and platform only")
		}
		return
	}
	c.forbidDeps(p, func(dep string) bool {
		return matchesTree(dep, gpuPkg+"/vulkannative")
	}, "default build must not depend on vulkannative")
}

func (c *ruleChecker) checkD3D11Rules(p *pkgInfo) {
	ip := p.ImportPath
	isD3D11Tag := c.spec.tags == "ambi_d3d11_native" || c.spec.tags == "ambi_metrics,ambi_d3d11_native"
	if c.spec.target.isWindowsDesktop() {
		if ip == gpuPkg+"/d3d11native" {
			c.onlyAllowed(p, func(imp string) bool {
				return isStdlib(imp) || imp == gpuPkg+"/webgpu" ||
					imp == modPrefix+"/internal/platform" || imp == "golang.org/x/sys/windows"
			}, "native D3D11 backend depends on stdlib, webgpu, platform and x/sys/windows only")
		}
		if isD3D11Tag {
			if ip != gpuPkg+"/wgpunative" && ip != modPrefix+"/internal/cmd/gpu-device-cost" {
				c.forbidDeps(p, func(dep string) bool {
					return matchesTree(dep, gpuPkg+"/wgpunative")
				}, c.spec.tags+" packages outside gpu-device-cost must not depend on wgpunative")
			}
			if matchesTree(ip, modPrefix+"/core") {
				c.forbidTestImports(p, func(imp string) bool {
					return matchesTree(imp, gpuPkg+"/wgpunative")
				}, c.spec.tags+" core tests must not import wgpunative")
			}
			if ip != modPrefix+"/core" {
				c.forbidImports(p, func(imp string) bool {
					return matchesTree(imp, gpuPkg+"/d3d11native")
				}, "only core assembles d3d11native under "+c.spec.tags)
			}
		}
	} else if ip == gpuPkg+"/d3d11native" {
		c.onlyAllowed(p, func(imp string) bool {
			return isStdlib(imp) || imp == gpuPkg+"/webgpu"
		}, "non-windows D3D11 stub depends on webgpu only")
	}

	if !isD3D11Tag && ip != gpuPkg+"/d3d11native" {
		c.forbidDeps(p, func(dep string) bool {
			return matchesTree(dep, gpuPkg+"/d3d11native")
		}, "default build must not depend on d3d11native")
	}
}

func (c *ruleChecker) checkMobileAndInputRules(p *pkgInfo) {
	ip := p.ImportPath
	if c.spec.target.isMobileOrJS() {
		if matchesTree(ip, modPrefix+"/core") {
			c.forbidDeps(p, isDesktopBackendOrPurego, c.spec.target.goos+" core has no desktop backend or purego binding")
		}
		if matchesTree(ip, modPrefix+"/internal/text") {
			c.forbidDeps(p, func(dep string) bool {
				return matchesTree(dep, puregoPkg)
			}, c.spec.target.goos+" text has no desktop purego binding")
		}
		if matchesTree(ip, modPrefix+"/internal/platform") {
			c.forbidDeps(p, func(dep string) bool {
				return matchesTree(dep, puregoPkg)
			}, c.spec.target.goos+" platform packages have no desktop purego binding")
		}
		if ip == modPrefix+"/internal/inputinject" {
			c.forbidDeps(p, func(dep string) bool {
				return matchesTree(dep, puregoPkg)
			}, c.spec.target.goos+" input injection has no desktop purego binding")
		}
	}
	if ip == modPrefix+"/internal/inputinject" {
		c.onlyAllowed(p, func(imp string) bool {
			return isStdlib(imp) || imp == puregoPkg || imp == "golang.org/x/sys/windows"
		}, "input injection uses only system bindings")
	} else {
		c.forbidImports(p, func(imp string) bool {
			return matchesTree(imp, modPrefix+"/internal/inputinject")
		}, "only tests inject system input (D1170)")
	}
}

func (c *ruleChecker) checkChartRules(p *pkgInfo) {
	ip := p.ImportPath
	if !matchesTree(ip, modPrefix+"/chart") {
		return
	}
	c.forbidImports(p, func(imp string) bool {
		return imp == "reflect"
	}, "chart production code must not import reflect")
	if !isPrivateSubpackage(ip, "chart") {
		c.onlyAllowed(p, func(imp string) bool {
			return isStdlib(imp) || matchesTree(imp, modPrefix+"/core") || matchesTree(imp, modPrefix+"/chart")
		}, "chart uses the standard library, core and chart only")
		return
	}
	c.onlyAllowed(p, func(imp string) bool {
		return isStdlib(imp) || matchesTree(imp, modPrefix+"/chart")
	}, "chart internals use the standard library and chart internals only")
	c.forbidImports(p, func(imp string) bool {
		return matchesTree(imp, modPrefix+"/internal")
	}, "chart internals do not use ambi internals")
	if matchesAnyTree(ip, modPrefix+"/chart/internal/scale", modPrefix+"/chart/internal/shape") {
		c.forbidImports(p, func(imp string) bool {
			return matchesAnyTree(imp, modPrefix+"/ui", modPrefix+"/core", modPrefix+"/agent", modPrefix+"/internal")
		}, "chart scales and shapes are pure")
	}
}

func (c *ruleChecker) onlyAllowed(p *pkgInfo, allow func(string) bool, rule string) {
	for _, imp := range p.Imports {
		if !allow(imp) {
			c.add(rule, p.ImportPath, imp)
		}
	}
}

func (c *ruleChecker) onlyAllowedAll(p *pkgInfo, allow func(string) bool, rule string) {
	c.onlyAllowed(p, allow, rule)
	for _, imp := range p.TestImports {
		if !allow(imp) {
			c.add(rule, p.ImportPath, imp)
		}
	}
	for _, imp := range p.XTestImports {
		if !allow(imp) {
			c.add(rule, p.ImportPath, imp)
		}
	}
}

func (c *ruleChecker) onlyAllowedWithXTest(p *pkgInfo, allow, allowXTest func(string) bool, rule string) {
	c.onlyAllowed(p, allow, rule)
	for _, imp := range p.TestImports {
		if !allow(imp) {
			c.add(rule, p.ImportPath, imp)
		}
	}
	for _, imp := range p.XTestImports {
		if !allowXTest(imp) {
			c.add(rule, p.ImportPath, imp)
		}
	}
}

func (c *ruleChecker) forbidImports(p *pkgInfo, forbid func(string) bool, rule string) {
	for _, imp := range p.Imports {
		if forbid(imp) {
			c.add(rule, p.ImportPath, imp)
		}
	}
}

func (c *ruleChecker) forbidTestImports(p *pkgInfo, forbid func(string) bool, rule string) {
	for _, imp := range p.TestImports {
		if forbid(imp) {
			c.add(rule, p.ImportPath, imp)
		}
	}
	for _, imp := range p.XTestImports {
		if forbid(imp) {
			c.add(rule, p.ImportPath, imp)
		}
	}
}

func (c *ruleChecker) forbidDeps(p *pkgInfo, forbid func(string) bool, rule string) {
	seen := make(map[string]bool)
	for _, imp := range p.Imports {
		if !seen[imp] && forbid(imp) {
			seen[imp] = true
			c.add(rule, p.ImportPath, imp)
		}
	}
	for _, dep := range p.Deps {
		if !seen[dep] && forbid(dep) {
			seen[dep] = true
			c.add(rule, p.ImportPath, dep)
		}
	}
}

func (c *ruleChecker) forbidTestDeps(p *pkgInfo, forbid func(string) bool, rule string) {
	seen := make(map[string]bool)
	for _, list := range [3][]string{p.TestImports, p.XTestImports, p.TestDeps} {
		for _, dep := range list {
			if !seen[dep] && forbid(dep) {
				seen[dep] = true
				c.add(rule, p.ImportPath, dep)
			}
		}
	}
}

func (c *ruleChecker) checkSHA256AndWebCryptoRules(p *pkgInfo) {
	ip := p.ImportPath
	sha256Pkg := modPrefix + "/internal/sha256"
	isTextRoot := ip == modPrefix+"/internal/text"
	inText := matchesTree(ip, modPrefix+"/internal/text")
	isSmoke := ip == modPrefix+"/internal/cmd/web-gpu-smoke"
	isImageSmoke := ip == modPrefix+"/internal/cmd/web-image-smoke"
	isWebGlyphSmoke := ip == modPrefix+"/internal/cmd/web-glyph-smoke"

	if ip == sha256Pkg {
		c.onlyAllowed(p, isStdlibNoCrypto, "internal/sha256 uses non-crypto standard library only")
		c.forbidDeps(p, func(dep string) bool {
			return !isStdlibNoCrypto(dep)
		}, "internal/sha256 must depend on non-crypto standard library only")
	} else if !isTextRoot && !isSmoke {
		c.forbidImports(p, func(imp string) bool {
			return matchesTree(imp, sha256Pkg)
		}, "only internal/text and internal/cmd/web-gpu-smoke may import internal/sha256")
		c.forbidTestImports(p, func(imp string) bool {
			return matchesTree(imp, sha256Pkg)
		}, "only internal/text and internal/cmd/web-gpu-smoke tests may import internal/sha256")
	}

	if inText {
		c.forbidDeps(p, isCryptoSHA256OrFIPS140, "internal/text must not depend on crypto/sha256 or crypto/fips140")
	}
	if matchesTree(ip, modPrefix+"/core") && c.spec.target.goos == "js" && c.spec.tags != "ambi_dev" {
		c.forbidDeps(p, isCryptoSHA256OrFIPS140, "js core default build must not depend on crypto/sha256 or crypto/fips140")
	}
	if c.spec.target.goos == "js" && (matchesTree(ip, gpuPkg+"/browser") ||
		matchesTree(ip, modPrefix+"/internal/platform/web")) {
		c.forbidImports(p, func(imp string) bool {
			return imp == "embed"
		}, "js browser and platform/web production code must not import embed")
	}
	if c.spec.target.goos == "js" && (matchesTree(ip, gpuPkg+"/browser") ||
		matchesTree(ip, modPrefix+"/internal/platform/web") ||
		isSmoke ||
		isImageSmoke ||
		isWebGlyphSmoke ||
		ip == modPrefix+"/internal/cmd/web-platform-smoke") {
		c.forbidDeps(p, isCryptoSHA256OrFIPS140, "js browser/web packages must not depend on crypto/sha256 or crypto/fips140")
	}
}

func isStdlibNoCrypto(imp string) bool {
	return isStdlib(imp) && !matchesTree(imp, "crypto")
}

func isCryptoSHA256OrFIPS140(dep string) bool {
	return strings.HasPrefix(dep, "crypto/internal/fips140") ||
		matchesTree(dep, "crypto/fips140") ||
		dep == "crypto/sha256"
}

func isStdlib(imp string) bool {
	if imp == "C" {
		return false
	}
	first, _, _ := strings.Cut(imp, "/")
	return !strings.Contains(first, ".")
}

func matchesTree(path, base string) bool {
	return path == base || strings.HasPrefix(path, base+"/")
}

func matchesAnyTree(path string, bases ...string) bool {
	for _, base := range bases {
		if matchesTree(path, base) {
			return true
		}
	}
	return false
}

func isManagedLowLevelInternal(ip string) bool {
	if !matchesTree(ip, modPrefix+"/internal") {
		return false
	}
	return !matchesAnyTree(ip,
		modPrefix+"/internal/agentserver",
		modPrefix+"/internal/cmd",
		modPrefix+"/internal/gen",
		modPrefix+"/internal/loads",
	)
}

func isAnyPublicOrLegacyUI(ip string) bool {
	if matchesTree(ip, modPrefix+"/ui") {
		return true
	}
	for _, pkg := range allPublicPkgs {
		if matchesTree(ip, modPrefix+"/"+pkg) {
			return true
		}
	}
	return false
}

func isCorebridgeAllowedPkg(ip string) bool {
	switch ip {
	case modPrefix + "/core",
		modPrefix + "/dev",
		modPrefix + "/desktop",
		modPrefix + "/internal/agentserver",
		modPrefix + "/internal/corebridge":
		return true
	default:
		return false
	}
}

func isAgentserverAllowedDefaultPkg(ip string) bool {
	return ip == modPrefix+"/dev" || ip == modPrefix+"/internal/agentserver"
}

func isAgentserverAllowedDevPkg(ip string) bool {
	return ip == modPrefix+"/core" || ip == modPrefix+"/dev" || ip == modPrefix+"/internal/agentserver"
}

func matchPublicPkg(ip string, list []string) (string, bool) {
	for _, pkg := range list {
		if matchesTree(ip, modPrefix+"/"+pkg) {
			return pkg, true
		}
	}
	return "", false
}

func isPrivateSubpackage(ip, top string) bool {
	rest, ok := strings.CutPrefix(ip, modPrefix+"/"+top+"/")
	if !ok {
		return false
	}
	return slices.Contains(strings.Split(rest, "/"), "internal")
}

func upperInternalAllowlist(top string) []string {
	switch top {
	case "calendar":
		return []string{modPrefix + "/internal/cldr"}
	case "theme":
		return []string{modPrefix + "/internal/themecalc"}
	case "netimage":
		return []string{modPrefix + "/internal/imagepolicy"}
	case "dev":
		return []string{modPrefix + "/internal/corebridge", modPrefix + "/internal/agentserver", modPrefix + "/internal/swscreenshot"}
	case "desktop":
		return []string{modPrefix + "/internal/corebridge"}
	default:
		return nil
	}
}

func isIdleprobeAllowedPkg(ip string) bool {
	switch ip {
	case modPrefix + "/core",
		modPrefix + "/e2e/testdata/idleprobe",
		modPrefix + "/internal/cmd/idlecheck":
		return true
	default:
		return false
	}
}

func hasBuildTag(tags, want string) bool {
	for tok := range strings.FieldsFuncSeq(tags, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t'
	}) {
		if tok == want {
			return true
		}
	}
	return false
}

func isDesktopBackendOrPurego(dep string) bool {
	return matchesAnyTree(dep,
		gpuPkg+"/wgpunative",
		gpuPkg+"/metalnative",
		gpuPkg+"/vulkannative",
		gpuPkg+"/d3d11native",
		modPrefix+"/internal/platform/darwin",
		modPrefix+"/internal/platform/x11",
		modPrefix+"/internal/platform/wayland",
		modPrefix+"/internal/platform/win32",
		modPrefix+"/internal/platform/linuxwpe",
		modPrefix+"/internal/platform/linuxdesktop",
		modPrefix+"/internal/platform/sni",
		modPrefix+"/internal/platform/accesskit",
		modPrefix+"/internal/platform/atspi",
		modPrefix+"/internal/platform/dbusconn",
		puregoPkg,
	)
}

// isAllowedInternalTestFile reports whether a package-internal test filename
// obeys D2-Q5 naming: *_internal_test.go, *_internal_<goos>_test.go,
// *_internal_<goarch>_test.go, or *_internal_<goos>_<goarch>_test.go.
func isAllowedInternalTestFile(name string) bool {
	stem, ok := strings.CutSuffix(name, "_test.go")
	if !ok {
		return false
	}
	if strings.HasSuffix(stem, "_internal") {
		return true
	}
	_, suffix, found := strings.CutLast(stem, "_internal_")
	if !found {
		return false
	}
	if knownGOOS[suffix] || knownGOARCH[suffix] {
		return true
	}
	left, right, hasSep := strings.Cut(suffix, "_")
	return hasSep && knownGOOS[left] && knownGOARCH[right]
}
