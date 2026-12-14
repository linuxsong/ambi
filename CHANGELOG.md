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

<!-- Release date (YYYY-MM-DD) for 0.1.0-alpha.1 will be filled when freezing the release candidate. -->

## [0.1.0-alpha.1] - Unreleased

First public pre-release of `ambi` targeting desktop applications on macOS (`darwin/arm64`), Windows (`windows/amd64`), Linux (`linux/amd64`, X11 and native Wayland), and preview `linux/arm64`.

### Added

- **Release Engineering & Native Dependency Tooling**:
  - `cmd/ambi-dependencies` (`install`, `download`, `verify`, `path`, `list`) backed by `internal/nativedeps` with pinned per-archive and per-file SHA-256 verification, closed-range HTTP `Range` extraction with automatic full-archive fallback, cache (`AMBI_DEPENDENCIES_CACHE`), mirror (`AMBI_DEPENDENCIES_MIRROR`), proxy (`HTTPS_PROXY`/`NO_PROXY`), and offline (`-from` / `-offline`) support.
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
  - Incremental frame pipeline, retained node trees, layout-transparent local theme scopes (`WithTheme`), semantic surface depth (`Elevation`), and reactive state primitives (`Value[T]`, `Derived[T]`, `SelectedKey[K]`, `KeySelector[K]`, `Memo`, `Observed`, paint-time bindings `BackgroundFrom`/`TextColorFrom`/`PaintStyle`, `TextFrom`/`TextFunc`/`Observe`, `Model[T]`, and `ForEach[T]`).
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

### Changed

- Loader and bundler missing-dependency error messages now direct users to `go run github.com/linuxsong/ambi/cmd/ambi-dependencies install` (and `scripts/fetch-*.sh` scripts are retained as thin wrappers over `cmd/ambi-dependencies`).
- Default desktop native dependencies now include AccessKit on `linux/amd64`, `linux/arm64`, and `windows/amd64` in addition to `darwin/arm64`.
- See [Changes since v0.1.0 (660d4c9)](#changes-since-v010-660d4c9) below for all incompatible API and protocol changes made before `v0.1.0-alpha.1`.

### Fixed

- Isolated layout query caching and baseline dependencies across CSS Grid tracks, Flex sizing/wrapping, and `Editor` / `TextElement` measurement signatures for deterministic incremental layout commits.

### Removed

- Legacy `*El` element type aliases (`DivEl`, `ButtonEl`, `TextEl`, etc., 28 types in total) were removed after renaming all element types to `*Element` (`DivElement`, `ButtonElement`, `TextElement`, etc.).
- Legacy macOS native text islands (`AMBI_DARWIN_TEXT_ISLANDS=1`, `AmbiPlatformFieldEditor`) after migrating all text fields and text areas to self-drawn rendering with `NSTextInputClient`.
- Legacy macOS go-text system font loading path (`AMBI_TEXT_ENGINE=gotext`) in favor of CoreText font discovery and rasterization.

### Security

- Enforced `App.SetAgentHiddenWindowCapability` on Agent `invoke` calls targeting hidden windows and collapsed tray panels, and trimmed `hello` action listings to the session's granted capability.
- Enforced per-archive and per-file SHA-256 verification with atomic staging and zero partial installs in `cmd/ambi-dependencies`, plus full `wgpu_native.dll` static dependency and `linuxsong/accesskit-c` Apache-2.0 §4(b) third-party license disclosures.
- Hardened release and supply-chain security in `cmd/ambi-dependencies` and `cmd/ambi-bundle`: pinned archive/member byte sizes, bounded download/ZIP directory/extraction resource limits and operation timeouts, strict HTTP 206 `Content-Range` validation, `os.Root` symlink-escape prevention and private-handle snapshot staging against TOCTOU, locked component-atomic publishing, mirror URL credential/query redaction, path-traversal guards with Freedesktop `Exec` escaping, Base64-encoded Windows AUMID PowerShell arguments with verified uninstall target ownership, full-text license and AccessKit `VERSION` verification inside staged snapshots, and a release gate disabling unpinned experimental `-wpe` bundling for `v0.1.0-alpha.1`.
- Hardened external file drops in `v0.1.0-alpha.1` to copy-only semantics and non-destructive default drop operation priority (`Copy > Link > Move`).

### Changes since v0.1.0 (660d4c9)

The internal `v0.1.0` tag (`660d4c9`, created during private development and never published publicly) is retired when publishing `v0.1.0-alpha.1`. The breaking changes below summarize migration steps for internal applications moving from `660d4c9` to `v0.1.0-alpha.1`:

- **Breaking:** `Style.Bg` and `BgFrom` (along with all generated element background helpers) were renamed to `Background` and `BackgroundFrom`.
  Migration: update all `Bg` and `BgFrom` method calls to `Background` and `BackgroundFrom`, and adjust any `PaintStyle` error assertions that list `Background`.
- **Breaking:** `ui.Run` changed to `ui.Run(opts ui.AppOptions, setup func(app *ui.App)) error`, and `App.OnReopen` was removed in favor of `App.OnActivation`.
  Migration: pass `ui.AppOptions{}` (optionally configuring `Identity` and `SingleInstance`) as the first argument to `ui.Run`, and handle `ui.ActivationReopen` in `app.OnActivation`.
- **Breaking:** Clipboard and file-panel APIs moved to context-aware asynchronous `FileHandle` and `DataPackage` signatures; `ClipboardContent`, `ClipboardFormat`, `WriteClipboardContent`, `ReadClipboardContent`, and synchronous `ReadClipboard() string` were removed.
  Migration: pass `cx.WindowContext()` (or `context.Background()`) as the first argument to `OpenFiles`, `SaveFile`, and `ReadClipboard`; write clipboard payloads with `ui.TextPackage` / `ui.ImagePackage` / `ui.DataPackage`; read or write chosen files through `FileHandle`.
- **Breaking:** `KeyEvent.Key` changed from `string` to `ui.KeyName`; `BindKeys` and `SetMenus` now return `error`; unknown key names return an error instead of being silently ignored.
  Migration: convert `e.Key` with `string(e.Key)` where a raw string is needed, check errors returned by `BindKeys`/`SetMenus`, and replace legacy aliases (`esc` → `escape`, `return` → `enter`, `pgup` → `pageup`).
- **Breaking:** `Keystroke.Label()` was removed in favor of `App.KeystrokeLabel(k ui.Keystroke) string`.
  Migration: call `cx.App().KeystrokeLabel(k)` so formatted key labels follow `App.Strings()`.
- **Breaking:** `Menu.Role` and `MenuItem.Role` were split into strongly typed `ui.MenuRole` and `ui.MenuItemRole` enums.
  Migration: replace legacy role values with `ui.MenuRole*` (`MenuRoleEdit`, `MenuRoleWindow`, `MenuRoleHelp`) and `ui.MenuItemRole*` (`MenuItemRoleAbout`, `MenuItemRoleSettings`, `MenuItemRoleQuit`, etc.).
- **Breaking:** `ui.Split` changed to `ui.Split(id string, panes ...*ui.PaneElement)` and removed `SplitElement.Position`, `MinSizes`, `OnResize`, and `Label`.
  Migration: wrap each child in `ui.Pane(...)` and configure sizing constraints on the `PaneElement`.
- **Breaking:** `Cx` and `Ref` scroll methods (`ScrollTo`, `ScrollIntoView`, `ScrollToIndex`) now require a `ui.ScrollOptions` parameter.
  Migration: pass `ui.ScrollOptions{}` for immediate scrolling or `ui.ScrollOptions{Smooth: true}` for animated scrolling.
- **Breaking:** `RadioGroup` and `Radio` changed to a generic controlled value model (`ui.RadioGroup[T comparable](id, selected)` and `ui.Radio[T comparable](id, value)`); `MenuItem.Checked` was removed in favor of `ui.MenuCheckboxItem` and `ui.MenuRadioGroup`.
  Migration: move `OnSelect`/`Action` onto `RadioGroup[T]`, pass option values to `Radio[T]`, and build checkable/radio menu entries with `MenuCheckboxItem` and `MenuRadioGroup`.
- **Breaking:** Table column types were renamed to `ui.TableColumn[T]`, and single-element content slots (`Tab`, `Radio`, `Dialog`) replace multi-child helpers such as `Dialog.Child`.
  Migration: update column declarations to `ui.TableColumn[T]` and pass a single root element (such as `ui.Row(...)` or `ui.Column(...)`) to content slots.
- **Breaking:** Icon APIs unified on the `ui.IconSource` interface (`ui.Icon(IconSource)`, `ButtonElement.Icon(IconSource)`, `TabElement.Icon(IconSource)`).
  Migration: `ui.IconName` constants implement `IconSource` directly; update helper signatures accepting or storing icon sources from `ui.IconName` to `ui.IconSource`.
- **Breaking:** `TextSpan.Href(url)` now opens external URLs via `cx.App().OpenURL` by default when neither `Link` nor `LinkAction` is set.
  Migration: attach an explicit `Link` or `LinkAction` handler if custom handling is required instead of launching the system browser.
- **Breaking:** `ActionOf[T]` now rejects missing, empty, or non-nullable `null` JSON arguments with `ErrInvalidInput` (`agent.ErrBadRequest`) instead of executing with the zero value of `T`.
  Migration: pass an explicit valid argument when invoking `ActionOf[T]`, or define an argument-free `ui.Action`.
- **Breaking:** Agent protocol v2 wire names were standardized to `snake_case`: `agent.Node.HasPopup` JSON key changed from `hasPopup` to `has_popup`, and `agent.WindowKindTrayPanel` changed from `"trayPanel"` to `"tray_panel"`; hidden-window `invoke` now enforces `App.SetAgentHiddenWindowCapability`.
  Migration: update external JSON consumers to use `has_popup` and `"tray_panel"`, and call `App.SetAgentHiddenWindowCapability` explicitly if hidden windows require `Interact` or `Mutate` actions.
- **Breaking:** 28 element types were renamed from `*El` to `*Element` (e.g., `DivEl` → `DivElement`), and the legacy `*El` type aliases were removed.
  Migration: replace `ui.XxxEl` references with `ui.XxxElement`.
