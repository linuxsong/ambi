# Changelog

All notable changes to `ambi` are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html) with the v0 alpha compatibility rules below.

## v0 Alpha Compatibility Policy

- **Breaking changes between alphas**: Incompatible API changes may occur between pre-release versions (`v0.1.0-alpha.N`). Every breaking change is listed under its release with a `**Breaking:**` prefix and a migration note.
- **Experimental `chart` package**: Changes to `github.com/linuxsong/ambi/chart` are recorded here, but no deprecation or migration period is guaranteed during v0 alphas.
- **Toolchain & native library baselines**: The minimum Go version and pinned native dependency versions (`wgpu-native`, `AccessKit`, `WebView2`) may change between alpha releases.
- **Stable `v0.x` patch releases**: Once a stable `v0.x.0` release is published, patch releases (`v0.x.y`) contain bug fixes only.
- **No `v1.0` commitment yet**: There is no `v1.0` stability guarantee during v0 alpha releases.
- **Immutable tags**: Published tags are never moved. Severe issues are addressed by publishing a new release (and adding `retract` directives to `go.mod` if needed).

## [Unreleased]

### Added

- Unified mouse, touch, and stylus pointer contract in `ui` (`PointerEvent`, `PointerPhase` with `PointerEnter` and `PointerCancel`, `PointerType`, `PointerButton` including side `PointerButtonBack`/`PointerButtonForward`, `PointerButtons`, and stylus attributes `Pressure`, `TiltX`, `TiltY`, `Twist`, `ContactWidth`, `ContactHeight`, `Eraser`), plus `DivElement.OnPointerDown`, `OnPointerMove`, `OnPointerUp`, `OnPointerCancel`, `OnPointerEnter`, and `OnPointerLeave`.
- Explicit exclusive pointer capture via `(*Cx).CapturePointer` and `(*Cx).ReleasePointerCapture`, multi-touch primary batch invariance (only the first contact in an active batch is `Primary` until all contacts lift), and isolated touch active press styling (`ActiveStyle` clears cleanly when sliding outside bounds without populating `HoverStyle`, `Hovered`, or tooltips).
- `DragCancel` phase and `DragEvent.Type` on `DivElement.OnDrag`, ensuring 1:1 `DragStart` -> `DragEnd` / `DragCancel` lifecycle symmetry across interruptions, modal blocking, and element unmount/replacement.
- `WheelEvent.Pinch` boolean explicitly distinguishing trackpad pinch gestures from scroll deltas across platform backends.
- Cross-platform unified pointer contract and mouse/side-button normalization across desktop backends (macOS, Windows, X11, Wayland), Wayland touch and stylus event forwarding, and native WebView side-button and cancellation forwarding.
- `Headless` unified input helpers: `TouchDown`, `TouchMove`, `TouchUp`, `TouchCancel`, `PenDown`, `PenMove`, `PenUp`, `PenCancel`, `SendPointer`, and `WheelAt`.

### Changed

- **Breaking:** `DivElement.OnPointerMove` handler signature changed from `func(cx *Cx, e PointerEvent)` to `func(cx *Cx, e PointerEvent) bool`. Return `true` to consume the event, stop propagation to ancestors, and schedule an owning view re-render; return `false` to bubble without scheduling a render. Migration: append `bool` to `OnPointerMove` callbacks and return `true` where handling updates rendered state or `false` to pass through.
- **Breaking:** `DivElement.OnPointerLeave` handler signature changed from `func(cx *Cx)` to `func(cx *Cx, e PointerEvent)`. Migration: accept the `PointerEvent` argument in existing callbacks.
- **Breaking:** Cancelled drags and interrupted pointer sessions now emit `DragCancel` instead of a terminal `DragEnd`, and built-in controls (`Slider`, `RangeSlider`, `Split.Pane`, `ColorPicker`) clear transient drag state on cancellation without invoking `OnChangeEnd` / `OnResizeEnd` while preserving live values already emitted. Migration: handle `e.Phase == ui.DragCancel` in custom `OnDrag` handlers so interrupted gestures roll back or leave state clean without committing finalization logic.

## [0.1.0-alpha.1] - 2026-12-14

First public pre-release of `ambi` targeting desktop applications on macOS (`darwin/arm64`), Windows (`windows/amd64`), Linux (`linux/amd64`, X11 and native Wayland), and preview `linux/arm64`.

### Added

- **Release Engineering & Native Dependency Tooling**:
  - `cmd/ambi-dependencies` (`install`, `download`, `verify`, `path`, `list`) backed by `internal/nativedeps` with pinned per-archive and per-file SHA-256 verification, closed-range HTTP `Range` extraction with automatic full-archive fallback, cache (`AMBI_DEPENDENCIES_CACHE`), mirror (`AMBI_DEPENDENCIES_MIRROR`), proxy (`HTTPS_PROXY`/`NO_PROXY`), and offline (`-from` / `-offline`) support, plus `scripts/fetch-*.sh` thin convenience wrappers.
  - Default desktop native dependency pins covering `wgpu-native` and `AccessKit` across `darwin/arm64`, `linux/amd64`, `linux/arm64`, and `windows/amd64` (plus `WebView2` on `windows/amd64`), with actionable `go run github.com/linuxsong/ambi/cmd/ambi-dependencies install` diagnostics when a native library is absent.
  - `cmd/ambi-bundle` cross-platform packager for macOS `.app`, Linux `.tar.gz` / `.deb`, and Windows `.zip` with `-build-number`, Windows PE `VS_FF_PRERELEASE` flags, `-id` manifest `<assemblyIdentity>` and `install-aumid.ps1`, default AccessKit (`darwin/arm64`, `linux/*`, `windows/amd64`) and `-without-accesskit` / `-without-webview2` flags, and bundled `LICENSE` + `THIRD-PARTY-NOTICES.txt`.
  - Release documentation package: English primary `README.md` and `docs/GUIDE.md` with Simplified Chinese mirrors (`README.zh-CN.md`, `docs/GUIDE.zh-CN.md`), `CHANGELOG.md`, `SECURITY.md`, structured GitHub bug report template, and signing/notarization guidance.
- **Platforms, Windowing & Desktop Integration**:
  - Windows (`windows/amd64`) platform backend: Win32 windowing, Direct3D 12 rendering, IMM32 IME, DirectManipulation touchpad smooth scrolling and pinch zoom, WebView2 host, Windows `AF_UNIX` Agent transport, native menu bars, and tray/tray popup panels.
  - Linux native Wayland backend (`linux/amd64`, preview `linux/arm64`) with fractional scaling, clipboard, `text-input-v3` IME, cursor shapes, XDG Settings portal, and unified `WPEPlatform` 2.54.3+ offscreen WebView on Wayland and X11 using system-installed WPE runtime (`ambi-bundle -wpe` experimental runtime bundling is gated/disabled in `v0.1.0-alpha.1` pending pinned sources, per-file digests, Bubblewrap sandbox, and distro package closure).
  - AccessKit accessibility bridges on macOS (default, on-demand activation) and Linux AT-SPI (X11 and Wayland).
  - Opt-in threaded GPU render executor (`AMBI_RENDER_THREAD=1`).
  - Native window appearance (`App.SetWindowAppearance`), overlay title bars (`TitleBarOverlay`, `PlaceWindowControls`, `MenuBar`), window geometry/state/active APIs (`WindowGeometry`, `WindowState`, `MaxWidth`/`MaxHeight`, `WindowStateSource`, `WindowActiveSource`), and system locale (`App.SystemLocale`, `OnSystemLocaleChange`).
  - System integration foundation: `AppIdentity`, single-instance forwarding and unified `App.OnActivation`, cross-platform system notifications and permissions, Linux XDG Desktop Portal `FileChooser`, `FileHandle`/`DataPackage`, outbound `OpenURL`/`OpenFile`, and external file drop (`OnExternalDrop`).
  - System tray and interactive tray popup panels (`Tray`, `TrayPanelOptions`, `FitContent`).
- **Canvas 2D, Layout, Styling & Reactive Frame Pipeline**:
  - Unified Canvas 2D `Painter` organized into five verb families (`Fill*`, `Stroke*`, `ClipRect`, `DrawText`/`DrawImage`, and `MeasureText`, plus a 2D affine transform stack), `Brush` gradient fill and stroke (`LinearGradient`, `RadialGradient`), `DrawImage` (`DrawImageOptions` with fractional source rects, anti-bleeding texel clamping, `FilterLinear`/`FilterNearest`, affine transforms, and automatic GPU same-texture batching), plus goroutine-safe `ImageData.Update` reactive canvas repaints across windows.
  - Frame-synchronized `(*Handle).OnNextFrame` callbacks running before derived stabilization, build, and paint on the UI thread.
  - Public CSS Grid layout API (`ui.Grid`, `GridColumns`, `GridRows`, `GridAutoFlow`, `TrackFraction`, `TrackMinMax`, `TrackFitContent`, `TrackRepeat*`, spanning, placement, RTL) and first-line text baseline alignment.
  - Incremental frame pipeline with isolated layout query caching and baseline dependencies across CSS Grid tracks, Flex sizing/wrapping, and `Editor`/`TextElement` measurement signatures for deterministic layout commits; retained node trees; layout-transparent local theme scopes (`WithTheme`); semantic surface depth (`Elevation`); and reactive state primitives (`Value[T]`, `Derived[T]`, `SelectedKey[K]`, `KeySelector[K]`, `Memo`, `Observed`, paint-time bindings `BackgroundFrom`/`TextColorFrom`/`PaintStyle`, `TextFrom`/`TextFunc`/`Observe`, `Model[T]`, and `ForEach[T]`).
  - Motion and animation extensions: `Animated[T]`, timing curves, compositing layers and transforms, platform reduced-motion handling, smooth programmatic scrolling, and per-container scrollbar visibility/flash.
  - Unified vector icon system (`IconSource`, 126 built-in icons drawn from Lucide 1.87.0 + 4 directional aliases, `SVGIcon`, `PathIcon` with pure-Go static SVG subset and tiled mask cache) and asynchronous image loading (`ImageFile`, `ImageResource`, `ImageBytes`, `ImageURL`).
  - Document structure roles (`RoleDocument`, `RoleArticle`, `RoleParagraph`, `RoleBlockquote`, `RoleListItem`, `RoleCode`) and accessible live-region announcements (`Live`, `LiveAtomic`, `Announce`).
  - Runtime-overridable built-in UI strings (`ui.Strings`, `DefaultStrings`, `App.SetStrings`, `App.KeystrokeLabel`) and role-based macOS default menu assembly.
- **Controls, Text & Charts**:
  - Controls: `Disclosure`, `InfoBar`, `SectionHeader`, `Popover`, `Sheet`, `Toolbar` (dynamic overflow), `DateField`/`TimeField`/`Calendar`, `ColorPicker`/`ColorField`, `GridView`, `SearchField`, `Combobox`, `NumberField`, `Segmented`, `Tree`, `NavigationHistory[T]`, multi-pane `Split`, customizable `Tabs` (with `TabContextMenu`), three-button `Dialog` with `DismissOnBackdrop`, WAI-ARIA landmark roles, `MenuCheckboxItem`, `MenuRadioGroup`, `Editor`, and `WebView`.
  - Text & rich text: self-drawn `TextField` and `TextArea` on macOS via purego `NSTextInputClient`, bidirectional text and RTL layout, selectable text click/word selection/hover menus, differential undo, semantic typographic roles (`TextRole` / `TextStyle.Role`), and `TextSpan` inline decoration boxes (`Background`, `Border`, `Radius`, `Padding`, `PaddingX`, `PaddingY`) plus inline semantics (`SpanRole`).
  - Experimental `chart` package (`github.com/linuxsong/ambi/chart`).
- **Agent Protocol v2**:
  - Read-only `windows` query method (`Client.Windows` / `ambi-agent windows`), concurrent-safe `Client.Close()` and `*Context` methods, capability-trimmed `hello` action lists, `agent.Node.InlineSemantics`, and `.Private()` / `Secure()` redaction.

### Security

- Agent hidden-window capability enforcement (`App.SetAgentHiddenWindowCapability`) on `invoke` calls targeting hidden windows and collapsed tray panels, with `hello` action listings trimmed to the session's granted capability.
- Per-archive and per-file SHA-256 verification with atomic staging and zero partial installs in `cmd/ambi-dependencies`, plus full `wgpu_native.dll` static dependency and `linuxsong/accesskit-c` Apache-2.0 §4(b) third-party license disclosures.
- Release and supply-chain security controls in `cmd/ambi-dependencies` and `cmd/ambi-bundle`: pinned archive/member byte sizes, bounded download/ZIP directory/extraction resource limits and operation timeouts, strict HTTP 206 `Content-Range` validation, `os.Root` symlink-escape prevention and private-handle snapshot staging against TOCTOU, locked component-atomic publishing, mirror URL credential/query redaction, path-traversal guards with Freedesktop `Exec` escaping, Base64-encoded Windows AUMID PowerShell arguments with verified uninstall target ownership, full-text license and AccessKit `VERSION` verification inside staged snapshots, and a release gate disabling unpinned experimental `-wpe` bundling for `v0.1.0-alpha.1`.
- Copy-only external file drop semantics with non-destructive default drop operation priority (`Copy > Link > Move`).
