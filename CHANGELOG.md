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

- **Wavy Text Underline (`UnderlineWavy`)**:
  - Added `UnderlineWavy` to `UnderlineStyle`, supported by `Text`, `Rich`, `TextSpan`, state styles, and `PaintBindings` via a shared strip-tiled coverage mask pipeline with zero hot-frame allocations and zero hot-struct growth.

### Breaking Changes

- **Breaking:** Removed `(*StyleBuilder).ControlSize` in favor of tree-scoped environment propagation via `(*App).SetControlSize`, `WithControlSize`, and `(*Cx).ControlSize`. Migrate callers setting density on styles to wrap subtrees with `WithControlSize` or configure the application default via `(*App).SetControlSize`.

## [0.1.0-alpha.9] - 2026-12-21

Navigation stack & history, local control density with semantic form/group/card containers, Windows native font fallback, zero-hash candidate-frame truth isolation, smoother high-density chart scrolling, and cross-platform/Metal reliability hardening — zero breaking API changes relative to `v0.1.0-alpha.8`.

### Added

- **Navigation History & Drill-Down Stack**:
  - Added `NavigationHistory[T]` (supporting non-comparable route types, zero-value readiness, `Push`/`Pop`/`PopTo`/`PopToRoot`/`Back`/`Forward`/`Go`/`GoTo`/`Replace`/`Reset`/`RemoveAt`/`RemoveFunc`, bounded capacity via `SetMaxEntries`, and reactive `CurrentSource() ReadSource[T]`).
  - Added `NavigationStack[T]` with `HeaderMode(NavigationHeaderMode)`, `NavigationPage{CanPop, KeepAlive}`, `OnSystemBack`, `PopOnEscape` / `Alt+Left` / `Cmd+[` drill-down pop, RTL-mirrored transitions, and per-page focus and scroll state save/restore.
- **Local Control Density & Form Containers**:
  - Added `ControlSize` (`ControlSizeInherit`, `ControlSizeCompact`, `ControlSizeRegular`, `ControlSizeLarge`) propagating across controls, subtrees, and overlay popups with zero hot-struct bloat.
  - Added `Form(id)` (`FormLayoutVertical` / `FormLayoutHorizontal`, `LabelWidth`, `ReadOnly` and `Disabled` propagation, implicit Enter submission, and `(*Cx).FocusFirstInvalid`), `GroupBox(title)` (`GroupBoxOutline` / `GroupBoxFilled`, description, trailing slot, footer), and `Card()` (`Elevated`, `Interactive`, `OnClick`).
- **Windows Native Font Fallback**:
  - Added DirectWrite `IDWriteFontFallback` character-level fallback on Windows so CJK, emoji, symbols, and mixed-script text resolve via native OS font fallback chains without hardcoded font lists.
- **Cross-Backend GPU Readback & OS Idle Sampling**:
  - Added bounded `ReadbackQueue` with async polling and buffer pool reuse across GPU backends.
  - Added out-of-window OS wakeup/CPU sampling for idle-window verification across desktop backends and Wayland idle coverage.

### Performance

- **Smoother High-Density Chart & Area Scrolling**:
  - Routed X-monotone simple fills in tiled path rendering directly through the single-pass `O(E)` monotone fast path, bypassing full union-grid construction.
  - Stabilized the 32 MiB path-cache grid budget during active scrolling to eliminate cache-thrashing eviction spikes.
- **Candidate-Frame Truth Isolation (Zero-Hash Single-Pass Commits)**:
  - Isolated candidate-frame style watches and build-time focus/dismiss mutations inside `frameTx` using intrusive active watch lists and append-only style ops, eliminating per-frame hash map churn with zero allocation regression and measurable speedups on large-tree hover transitions (`-4.3%`) and trading grid updates (`-6.5%`).

### Fixed & Hardened

- **Cross-Platform Runtime & Windowing Stability**:
  - Hardened macOS, Win32, X11, and Wayland platform layers (including COM callback lifecycle hardening on Windows, non-blocking shutdown pipe coordination on X11, and Darwin host/lifecycle safety).
  - Hardened the native macOS Metal offscreen/surface backend with expanded GPU contract tests and fallback validation.

## [0.1.0-alpha.8] - 2026-12-20

Generic virtualized `Select[T]`, `TreeTable` widget, multi-level submenus, vertical/overflow/reorderable `Tabs`, multi-display topology queries, Windows native DirectWrite glyph rasterization, multiline editor ergonomics, and presentation-feedback frame pacing alpha pre-release.

### Breaking Changes

- **Breaking:** Upgraded `Select` to generic virtualized `Select[T](id, model, label)` with key-based `SelectedKey(string)` and `OnSelect(func(*Cx, string, T))`, plus `SelectStrings(id, options)` for string lists. Migrate simple string dropdown callers to `SelectStrings` or pass a `ListModel[T]` and label callback.

### Added

- **Widgets & Menus**:
  - Added virtualized generic `Select[T]` with `Sections`, `OptionDisabled`, `OptionContent`, `ValueContent`, `Searchable`, `Match`, `OnSearchChange`, `Clearable`, `Loading`, and `EmptyContent`.
  - Added `TreeTable` widget with `RoleTreeGrid` accessibility semantics and AccessKit `treegrid` mapping.
  - Added multi-level submenus with safe-triangle hover tracking and rich menu items.
  - Added 2D drag autoscroll, `DragIgnore`, and vertical, overflow-aware, and reorderable `Tabs`.
  - Added multiline `AcceptsTab`, Emacs editing commands, `Editor.ReadOnly`, and `TextArea.MaxRows`.
- **Display Topology & Platform Foundations**:
  - Added multi-display topology projection, canonical display IDs, and reactive display queries across desktop backends.
  - Added native Windows DirectWrite grayscale glyph rasterization with 2-bit glyph tone buckets and explicit rasterizer cleanup.

### Performance & Reliability

- Enabled always-on presentation feedback, backlog pacing, and dual clock domains for smoother frame timing.
- Added unified frame-exit interruption handling across modal/overlay transitions and gradient-mask area rendering optimizations.

## [0.1.0-alpha.7] - 2026-12-19

Advanced table column management and pinning, unified component part styling, and higher-throughput native macOS Metal rendering alpha pre-release.

### Breaking Changes

- **Breaking:** `Table` column callbacks and sorting now identify columns by string column ID (`TableColumn.ID`, `Table.Sort`, `OnSort`, `OnColumnResize`, `OnCellClick`) instead of positional integer indices so column reordering and visibility changes remain stable. Migrate callers to pass string column IDs (or rely on explicit `.ID(...)` / title defaults).
- **Breaking:** Consolidated `Tabs`' four flat style methods (`TabStyle`, `TabSelectedStyle`, `TabHoverStyle`, `TabDisabledStyle`) into `TabStyle(PartStyle)` and added `TabCloseStyle(PartStyle)`. Migrate callers to pass a `PartStyle{Base, Hover, Active, Selected, Focus, Disabled}` value.

### Added

- **Advanced Table Column Management & Pinning**:
  - Added multi-column sorting (`Shift` click or keyboard), drag-and-drop and keyboard (`Alt+Left`/`Alt+Right`) column reordering, column visibility toggles, and built-in column menus.
  - Added start/end column pinning (`ColumnPinStart`, `ColumnPinEnd`, `TableColumn.Pin`, `Table.ColumnPins`, `OnColumnPinChange`) with RTL support, horizontal scroll clipping, scroll-into-view reveal compensation, and automatic suspension in narrow viewports.
- **Component Customization Foundations**:
  - Added `PartStyle` for consistent multi-state component part styling.
  - Added `Button.Content(Element)` for custom button body layouts while keeping standard button behavior and accessibility semantics.
  - Added `Tabs.MiddleClickClose(bool)` to independently configure middle-click tab closing.

### Performance

- **Higher-Throughput Native macOS Metal Rendering**:
  - Added multi-slot per-frame upload rotation for the native macOS Metal offscreen backend, improving continuous multi-frame rendering throughput by roughly 46%–68% with zero extra steady-state allocations (default runtime backend behavior remains unchanged).

## [0.1.0-alpha.6] - 2026-12-19

Windows native windowing & modality, dense chart & path rendering optimizations, virtualized overlay lists, and cross-platform reliability alpha pre-release with zero breaking API changes relative to `v0.1.0-alpha.5`.

### Added

- **Windows Parent-Child Windows, Window Modality & Native File Dialog Ownership**:
  - Full Windows support for parent-child window hierarchies, dialog and utility window roles, window-level and application-level modal blocking with click bounce and focus handoff, cross-DPI parent-centered placement, and attaching native file dialogs to their owning window (completing desktop parity with macOS and Linux).
- **Virtualized Lists in Overlays & Listbox Accessibility Roles**:
  - Added support for embedding virtualized `List` views inside popovers and dropdown overlays, along with `RoleListBox` and `RoleOption` accessibility roles across desktop platforms.

### Performance

- **Dense Chart & Vector Path Rendering**:
  - Reduced geometry overhead and retained memory for large area charts via shared curves, flat baselines, and lossless collinear simplification with zero visual difference.
  - Added bounded tile-index memory eviction with lazy rebuild, decoupled path cache lookup from partial viewport clipping for zero command rescans while scrolling, and introduced a fast single-pass rasterization path for monotone area fills.
- **macOS Native Metal Multi-Slot Foundations**:
  - Extended the native macOS Metal offscreen backend with multi-slot in-flight command completion tracking toward higher GPU throughput (default runtime backend behavior remains unchanged).

### Fixed & Improved

- **Modal Window Hide Ordering**:
  - Fixed modal unblocking and owner focus restoration order when hiding active modal windows.
- **Repository-Wide Code Quality & Stability**:
  - Cleaned up static-analysis defects, wasted allocations, and unreachable code across packages.

## [0.1.0-alpha.5] - 2026-12-18

Linux windowing & modality, visual layout debugging, macOS native Metal backend foundations, and interaction reliability alpha pre-release with zero breaking API changes relative to `v0.1.0-alpha.4`.

### Added

- **Linux Parent-Child Windows, Window Modality & Native File Dialog Ownership**:
  - Full X11 and Wayland support for parent-child window hierarchies, dialog and utility window roles, window-level modality blocking, and attaching native file chooser dialogs to their owning window.
- **Visual Layout Debugging Overlay (`AMBI_DEBUG_LAYOUT`)**:
  - Added an opt-in environment variable (`AMBI_DEBUG_LAYOUT=1`, `padding`, `all`) to render live layout bounds, clip regions, padding, and zero-size overlays on top of running apps, along with updated English and Chinese developer guides.
- **macOS Native Metal Backend Foundations**:
  - Landed the initial native macOS Metal offscreen GPU backend as a foundation toward a zero-external-library macOS graphics stack (default runtime backend behavior remains unchanged).

### Improved

- **Pointer, Overlay & Slider Interaction Reliability**:
  - Improved pointer-down handling, nested overlay dismissal ordering, and `Slider` / `RangeSlider` drag-completion behavior across live frame updates.
- **Automated Code Quality Tooling**:
  - Added incremental static analysis and structural hygiene checks to the repository's local verification and CI workflow.

## [0.1.0-alpha.4] - 2026-12-18

Rendering performance, candidate-frame isolation, and input/interaction reliability alpha pre-release with zero breaking API changes relative to `v0.1.0-alpha.3`.

### Performance

- **Parallel Cold-Tile CPU Path Rasterization & Windowed Winding Pre-Filter**:
  - Parallelized cold visible tile rasterization in `internal/paint` (`Tiles.Draw`) with bounded 32 MiB concurrent workspace isolation and exact byte-for-byte mask equivalence.
  - Added a windowed winding-segment pre-filter for dense non-zero vector paths with lossless fallback, accelerating dense charts and cold vector draws (`DenseTileRowPolyline -42.7%`, `DenseTileRowCubic -37.3%`, `Tiles1000 -33.7%`, `FirstDrawLine -36.7%`, and 9-chart `Scroll32 -35.6%`).
- **Rounded-Clip Painter Path Derived Cache**:
  - Kept the window-scoped Painter path derived cache active inside rounded scene clips (preserving `100.0%` command-scan reduction during rounded-container scrolling while retaining exact fallback for polygon clips).
- **Lower Hover & Click Allocations**:
  - Reduced steady-state hover and click allocations across large retained trees and lists (`LargeTreeHover -10.0%`, `ListHover -8.2%`, `LargeTreeHoverTransition -7.5%`, `LargeTreeClick* -3.8%` to `-6.1%`) with zero timing regression.

### Reliability & Architecture

- **Candidate-Frame Truth Isolation & Regenerable Cache Invalidation**:
  - Isolated candidate frame builds and paint-only passes from committed window state so multi-pass relayouts, build/paint errors, panics, or incremental verification failures never pollute live window truth and cleanly discard regenerable build, layout, and scroll caches.
  - Removed per-frame motion and build scratch allocations while keeping core hot structs (`node`, `elemState`, `nodeBuild`, `DivElement`, `Style`) at zero byte growth.
- **Input Ownership, Frame Stability & Interaction Lifecycle**:
  - Introduced single-owner outer input dispatch with post-hit frame stability, a bounded deferred raw-input FIFO, and a layered interaction ledger with side-effect-free retirement and gesture-token terminal settlement across built-in controls, drag-and-drop, modals, tray popup panels, and embedded `WebView` hosts.
- **GPU Device Interface Split**:
  - Separated internal GPU draw capabilities (`RenderDevice`) from surface presentation (`SurfaceDevice`), replaced implicit atlas-copy layouts with explicit bind-group layouts, and prepared read-only storage-buffer bindings with zero behavior change on the default `wgpu` backend.

### Fixed

- Made dense path baseline verification hashes portable across CPU architectures (`arm64`, `amd64`, `js/wasm`) and GPU backends (Metal, D3D12 WARP, Vulkan lavapipe).

## [0.1.0-alpha.3] - 2026-12-15

macOS native windowing and modality alpha pre-release with zero breaking API changes relative to `v0.1.0-alpha.2`.

### Added

- **macOS (`darwin/arm64`) Native Parent-Child Windows, Sheets, Utility Panels & Scoped File Panels**:
  - Added native macOS parent-child window stacking, floating utility panels, and window-modal native sheets with deterministic per-parent sheet queueing, focus handoff, and fullscreen/minimized host restoration.
  - Scoped macOS native open/save file panels to their parent windows as native sheets with deterministic cancellation ordering.
  - Aligned hidden modal ancestor blocking across nested windows (deferring modal blocking while hidden by a parent ancestor and preserving pending reveals across `SetTitle`, `Activate`, and ticks), backed by macOS real-window tests and an end-to-end modal test suite.

### Fixed

- Fixed a Linux Wayland `xdg-open` test log race and resolved `mv` before restricting `PATH` in the test helper.
- Fixed macOS real-window GUI window-switch and titlebar timing flakiness.

## [0.1.0-alpha.2] - 2026-12-15

Performance-focused alpha pre-release with zero breaking API changes relative to `v0.1.0-alpha.1`.

### Performance

- **Window-Scoped Painter Path Derived Cache & `chart` Integration**:
  - Added a bounded, window-scoped derived metadata cache (unexpanded path bounds and command hashes) for immutable long vector paths under uniform integer/dyadic physical-pixel translation, with automatic exact-equivalence fallback for fractional scales, subpixel phases, non-uniform transforms, dashes, and complex/rounded clips.
  - Integrated `github.com/linuxsong/ambi/chart` line and area series geometry with sealed immutable paths, eliminating redundant O(N) command rescans when scrolling cached chart dashboards (`0` command rescans in steady-state 9-chart Retina scrolling, ~8.5× faster on 9-chart 1,000-point dashboards at 2× scale, `-41.5%` on `HoverArea`, `-18.0%` on `HoverLine`, and `-5.5%` / `-2.9%` initial-draw allocations with zero steady-state allocation regression).

### Fixed & Tooling

- Improved Linux Wayland headless test stability on virtualized runners with adaptive compositor clock-drift detection while preserving strict `wp_fifo_v1` backpressure validation.
- Added deterministic LPT-balanced Go test sharding for Linux amd64/arm64 CI workflows, cutting full CI runtimes by over 50%, and made the macOS real-window chart scroll test adapt cleanly to 1× virtualized CI displays as well as 2× Retina hardware.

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
