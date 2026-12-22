# ambi

[简体中文](README.zh-CN.md)

[![Go Reference](https://pkg.go.dev/badge/github.com/linuxsong/ambi.svg)](https://pkg.go.dev/github.com/linuxsong/ambi)
[![CI](https://github.com/linuxsong/ambi/actions/workflows/ci.yml/badge.svg)](https://github.com/linuxsong/ambi/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

**A GPU-accelerated UI framework for Go.**

Cross-platform apps with native accessibility and a built-in agent protocol: GPUI-style retained views and fluent styling API, pure-Go Taffy flexbox and CSS Grid layout, `wgpu-native` rendering via `purego` (no cgo on desktop), and native windows, IME, and accessibility. Humans, AI agents, and headless tests share the same semantic tree and action model.

> **Status:** v0 alpha (`v0.1.0-alpha.1`). APIs, minimum Go version, and pinned native library baselines may change between alpha releases; there is no `v1.0` stability commitment yet, and published tags are never moved. To track ongoing development on `main`, use `go get github.com/linuxsong/ambi@main`. See [CHANGELOG.md](CHANGELOG.md) for the full compatibility policy and migration notes.

## Quick Start

Create a new module, pin `v0.1.0-alpha.1` (or use `@main` to follow trunk), and install the verified native runtime libraries for your host platform:

```sh
mkdir hello && cd hello
go mod init example.com/hello
go get github.com/linuxsong/ambi@v0.1.0-alpha.1   # or @main to track main
go run github.com/linuxsong/ambi/cmd/ambi-dependencies install
```

Save the following minimal application as `main.go`:

```go
package main

import (
	"fmt"
	"os"

	"github.com/linuxsong/ambi/ui"
)

type Counter struct{ count int }

func (c *Counter) Render(cx *ui.Cx) ui.Element {
	return ui.Div().Column().Gap(12).Padding(24).AlignItems(ui.Center).JustifyContent(ui.Center).
		Child(ui.Text(fmt.Sprintf("Count: %d", c.count)).TextRole(ui.TextRoleDisplay)).
		Child(ui.Div().Row().Gap(8).
			Child(ui.Button("dec", "−").OnClick(func(cx *ui.Cx) { c.count-- })).
			Child(ui.Button("inc", "Increment").Primary().OnClick(func(cx *ui.Cx) { c.count++ })))
}

func main() {
	if err := ui.Run(ui.AppOptions{}, func(app *ui.App) {
		app.OpenWindow(ui.WindowOptions{Title: "Counter", Width: 360, Height: 240}, &Counter{})
	}); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
```

Then tidy and run:

```sh
go mod tidy && go run .
```

Outside an existing Go module, specify the version explicitly when running the dependency tool:

```sh
go run github.com/linuxsong/ambi/cmd/ambi-dependencies@v0.1.0-alpha.1 install
```

From a local checkout of this repository, you can run the built-in examples and the Agent CLI directly:

```sh
go run ./cmd/ambi-dependencies install
go run ./examples/todo                        # hello / counter / todo / notes / budget / kanban / files / chat / gallery / logviewer / markdown / dashboard / query / webview
go run ./examples/logviewer -generate 1000000
AMBI_AGENT=unix:/tmp/todo.sock go run ./examples/todo &
go run ./cmd/ambi-agent -socket /tmp/todo.sock tree
```

Windows also supports `AMBI_AGENT=unix:` (`AF_UNIX`), e.g. `set "AMBI_AGENT=unix:%LOCALAPPDATA%\ambi-todo.sock"` in `cmd.exe`, then `go run ./cmd/ambi-agent -socket "%LOCALAPPDATA%\ambi-todo.sock" tree`. The socket's parent directory must be owned by the current user, with a DACL granting access only to the current user, `SYSTEM`, and `Administrators` (inheritable to the socket) and a full UTF-8 path length of at most 107 bytes.

## Headless Testing

`ui.NewHeadless` runs the real layout, hit testing, keyboard/focus routing, semantic tree, and action pipeline without opening a native window or requiring a GPU. Save as `main_test.go` alongside the `Counter` example above and run `go test ./...`:

```go
package main

import (
	"testing"

	"github.com/linuxsong/ambi/ui"
)

func TestCounter(t *testing.T) {
	w := ui.NewHeadless(&Counter{}, ui.HeadlessOptions{Width: 360, Height: 240})
	defer w.Close()

	for range 3 {
		if err := w.Click("inc"); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Click("dec"); err != nil {
		t.Fatal(err)
	}

	var label string
	w.Tree().Walk(func(n *ui.SemNode) {
		if n.Role == "statictext" {
			label = n.Label
		}
	})
	if label != "Count: 2" {
		t.Fatalf("label = %q, want %q", label, "Count: 2")
	}
	if errs := w.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
}
```

## Packaging & Distribution

Go code builds with `CGO_ENABLED=0` and supports cross-compilation; native runtime libraries (`libwgpu_native.dylib`, `libwgpu_native.so`, `wgpu_native.dll`, AccessKit on Linux/Windows by default and optional on macOS, and optional `WebView2Loader.dll` on Windows) are loaded via `purego` at startup. Runtime search order for `wgpu-native`: `AMBI_WGPU_LIB` → next to the executable → `../Frameworks` (macOS) / `../lib` (Linux) → `third_party/wgpu/<os>-<arch>/` upward from the working directory.

Install the pinned native dependencies for the target platform(s) first, then package with `cmd/ambi-bundle`:

```sh
# Install native dependencies for all desktop targets before cross-packaging
go run github.com/linuxsong/ambi/cmd/ambi-dependencies install -target all

# macOS arm64 (.app bundle, ad-hoc signed by default)
go run github.com/linuxsong/ambi/cmd/ambi-bundle \
  -target darwin/arm64 -exe hello -name Hello -id com.example.hello \
  -version 0.1.0-alpha.1 -build-number 1 .

# Linux amd64 (.tar.gz and .deb; use -target linux/arm64 for preview arm64 packages)
go run github.com/linuxsong/ambi/cmd/ambi-bundle \
  -target linux/amd64 -exe hello -name Hello -id com.example.hello \
  -version 0.1.0-alpha.1 -build-number 1 -deb .

# Windows amd64 (.zip with exe, wgpu_native.dll, accesskit.dll, WebView2Loader.dll, notices, and install-aumid.ps1 when -id is set)
go run github.com/linuxsong/ambi/cmd/ambi-bundle \
  -target windows/amd64 -exe hello -name Hello -id com.example.hello \
  -version 0.1.0-alpha.1 -build-number 1 .
```

Ensure your application sets `AppOptions.Identity.ID` at runtime to the **exact same value** passed to `ambi-bundle -id` (e.g. `"com.example.hello"`) so Windows AUMID notifications (`install-aumid.ps1`), single-instance locking, and native platform integration align:

```go
type Hello struct{}

func (Hello) Render(cx *ui.Cx) ui.Element { return ui.Text("Hello") }

func main() {
	if err := ui.Run(ui.AppOptions{
		Identity: ui.AppIdentity{
			ID:      "com.example.hello", // Must match ambi-bundle -id
			Name:    "Hello",
			Version: "0.1.0-alpha.1",
		},
	}, func(app *ui.App) {
		app.OpenWindow(ui.WindowOptions{Title: "Hello", Width: 360, Height: 240}, &Hello{})
	}); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
```

Notes:
- When the package path is `.`, pass `-exe` to name the output executable (subdirectory paths such as `./examples/todo` default to the final path segment).
- Pre-release versions (such as `0.1.0-alpha.1`) require `-build-number N` (`1..65535`). Once you start using `-build-number`, keep passing a strictly increasing build number on every subsequent release (including stable versions) so macOS `CFBundleVersion` and Windows `FILEVERSION` sort monotonically.
- macOS uses the built-in pure-Go `NSAccessibility` backend by default and omits `libaccesskit.dylib` unless you explicitly pass `-accesskit <path>`. On Linux and Windows, pass `-without-accesskit` to omit AccessKit (`accesskit.dll` on Windows), or `-without-webview2` on Windows when your application does not use `ui.WebView`.
- Each packaged artifact bundles `LICENSE` and `THIRD-PARTY-NOTICES.txt` (or `/usr/share/doc/<pkg>/copyright` in `.deb`).
- When packaging for Windows, `ambi-bundle` temporarily writes `ambi_bundle_windows_amd64.syso` in the main package directory; build from a writable directory and remove any stale `.syso` only after confirming no other packaging process is running.
- ambi does not sign applications or distribute pre-signed binaries. For macOS Developer ID signing, notarization/stapling, and Windows Authenticode signing + repackaging manifests (covering `<exe>.exe`, `wgpu_native.dll`, and default `accesskit.dll`), see [Packaging & Signing in docs/GUIDE.md](docs/GUIDE.md#packaging-and-distribution).

## System Requirements

- **Go**: **1.27** (`go 1.27.0`)
- **macOS (`darwin/arm64`)**: macOS 11+ (Apple Silicon), Metal — **officially supported**
- **Windows (`windows/amd64`)**: Windows 10 22H2 or Windows 11, Direct3D 12 — **officially supported**
- **Linux (`linux/amd64`)**: glibc ≥ 2.28, Vulkan loader (`libvulkan1`) and a Vulkan driver, X11 (`libx11-6`) or native Wayland (`libwayland-client0`, `libxkbcommon0`; `AMBI_WINDOW_BACKEND=auto` currently prefers X11 when `DISPLAY` is set) — **officially supported**
- **Linux (`linux/arm64`)**: **preview** (verified in virtual machines; bare-metal hardware not yet verified)
- **Software GPU adapters**: Mesa `lavapipe` (Linux) and Microsoft `WARP` (Windows)

Pinned native libraries verified by `cmd/ambi-dependencies` (SHA-256 per archive and installed file):
- `wgpu-native` `v29.0.1.1` (all desktop targets)
- `AccessKit` `0.23.2` (`windows/amd64` default; `darwin/arm64` optional) and `0.23.2+ambi.1` (`linux/amd64`, `linux/arm64` default)
- `WebView2` loader `1.0.4314.35` (`windows/amd64`, optional with `-without-webview2`)

## Features

- **Layout**: Pure-Go Taffy CSS Flexbox and CSS Grid (`ui.Grid`, explicit/implicit tracks, `fr`/`minmax`/`fit-content`/`repeat(n/auto-fill/auto-fit)`, spans, auto-placement, first-line text baseline, and RTL), absolute positioning, percentages, scroll containers, virtualized lists, and responsive layouts.
- **Controls**: `Button`, `Checkbox`, `Switch`, `RadioGroup`/`Radio`, `Slider`, `RangeSlider`, `TextField`, `TextArea`, `NumberField`, `SearchField`, `Combobox`, `Select`, `DateField`/`TimeField`/`Calendar`, `ColorPicker`/`ColorField`, `Disclosure`, `InfoBar`, `SectionHeader`, `Popover`, `Sheet`, `Toolbar` (dynamic overflow), `List` (variable row heights), `Table` (sticky header, sorting, resizable columns), `Tree`, `GridView`, `Tabs`, `Split`, `Dialog`, `ProgressBar`/`Spinner`, `Toast`, `Image` (local/embedded/remote URL), `Icon` (126 built-in vector icons from Lucide + static SVG subset), `Editor`, `WebView`, `Overlay`, `Anchored`, `Tooltip`, context menus, drag-and-drop, scrollbars, and selectable text.
- **Canvas 2D & Images**: Unified `Painter` across five verb families (`Fill*`, `Stroke*`, `ClipRect`, `DrawText`/`DrawImage`, and `MeasureText`, plus a 2D affine transform stack), `Brush` gradient fill and stroke (`LinearGradient`/`RadialGradient`), `DrawImage` (`DrawImageOptions` with float source regions, anti-bleeding clamping, `FilterNearest`/`FilterLinear` sampling, affine transforms, and automatic GPU same-texture batching), plus `ImageData.Update` reactive canvas repaints across windows.
- **Text & Localization**: HarfBuzz shaping, CJK fallback, color emoji, `TextRole` semantic typographic roles, `TextSpan` inline decoration boxes (`Background`, `Border`, `Radius`, `Padding`, `PaddingX`, `PaddingY`) and inline semantics (`SpanRole`), wrapping/ellipsis/max lines, 1/4-px subpixel positioning, undo/redo, RTL layout, and runtime-overridable built-in strings (`ui.Strings`).
- **Rendering & State**: Rounded corners and borders, `Elevation` semantic depth and shadows, rounded clipping, `WithTheme` local theme scopes, `Handle.OnNextFrame` display-frame callbacks, image cache, LRU glyph atlas, transitions and motion animations, system light/dark themes, reactive state (`Value[T]`, `Derived[T]`, `Memo`, `Observed`, `Model[T]`, `ForEach[T]`), and opt-in threaded rendering (`AMBI_RENDER_THREAD=1`).
- **Desktop Integration**: System tray and tray popup panels, native menus and menu roles, native open/save file panels (including Linux XDG Desktop Portal), single-instance and unified activation, system notifications, and outbound URL/file open plus external file drop.
- **Agent Protocol v2 & Testing**: stdio and Unix socket (`AF_UNIX` on macOS, Linux, and Windows) JSON Lines protocol (`hello`, `windows`, `observe`, `act`, `invoke`, `wait`, `screenshot`) with capability tiers, `.Private()`/`Secure()` redaction, bounded idempotency replay, and headless testing.

## Known Limitations (`v0.1.0-alpha.1`)

- Screen reader support on Windows and Linux is still being finalized; official screen-reader support in `v0.1.0-alpha.1` is **macOS** (VoiceOver).
- Linux `ui.WebView` relies on system-installed `WPEPlatform` 2.54.3+ at runtime (degrading gracefully to an unavailable placeholder if absent); experimental `ambi-bundle -wpe` runtime bundling is gated off in `v0.1.0-alpha.1` and not committed for distribution.
- Touch input is currently treated as mouse input only (unified touch gestures and multi-touch are planned for a future release).
- Touchpad scrolling on Linux X11 and Wayland does not yet include post-release momentum/inertia (planned for a future release).
- The `chart` package (`github.com/linuxsong/ambi/chart`) is **experimental** and may change without a deprecation window.
- Printing is not supported.
- `linux/arm64` is a preview target.
- Virtual machines and remote desktop sessions are recorded on a best-effort basis and are not guaranteed targets.

## Troubleshooting

- **Missing or mismatched native library**:
  Run `go run github.com/linuxsong/ambi/cmd/ambi-dependencies install` inside your module (or append `@v0.1.0-alpha.1` outside a module). Run `go run github.com/linuxsong/ambi/cmd/ambi-dependencies verify` to check installed SHA-256 digests.
- **Using a custom-built library**:
  Set `AMBI_WGPU_LIB=/path/to/libwgpu_native.{dylib,so,dll}` to override `wgpu-native` discovery (or `AMBI_ACCESSKIT_LIB` when AccessKit is active—by default on Linux/Windows, or with `AMBI_ACCESSKIT=1` on macOS).
- **Linux Vulkan / software rendering**:
  Ensure `libvulkan1` and a Vulkan ICD are installed. On Debian/Ubuntu, install `mesa-vulkan-drivers` (which also includes the `lavapipe` software adapter).
- **Proxies, mirrors, and offline installation**:
  - Standard environment variables `HTTPS_PROXY` and `NO_PROXY` are honored (Linux custom root CAs respect `SSL_CERT_FILE`).
  - Override the download cache location with `AMBI_DEPENDENCIES_CACHE` (set to `""` to disable caching).
  - Serve a mirror by exporting files with `ambi-dependencies download -o DIR`, hosting `DIR` over HTTPS (or `http://` on localhost), and setting `AMBI_DEPENDENCIES_MIRROR=<base-url>`.
  - Install offline from a pre-downloaded directory with `ambi-dependencies install -from DIR` (add `-offline` to forbid any network fallback; SHA-256 verification is always enforced).

## Documentation

- [CHANGELOG.md](CHANGELOG.md) — compatibility rules, release changes, and migration notes
- [docs/GUIDE.md](docs/GUIDE.md) — comprehensive user guide ([简体中文](docs/GUIDE.zh-CN.md))
- [SECURITY.md](SECURITY.md) — supported versions and private vulnerability reporting
- [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md) — third-party attributions and bundled native library licenses

## Feedback, Security & License

- **Bug reports & feedback**: Reproducible bug reports and usage feedback are welcome—please open a GitHub issue using the bug report template (Discussions are disabled during alpha). Because `ambi` is evolving rapidly during `v0 alpha`, large feature pull requests are not accepted yet; please open an issue to discuss before submitting code changes.
- **Security vulnerabilities**: Do **not** report security issues in public issues. See [SECURITY.md](SECURITY.md) for private reporting via GitHub Private Vulnerability Reporting.
- **License**: MIT — see [LICENSE](LICENSE). Third-party attributions and runtime library licenses are documented in [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).
