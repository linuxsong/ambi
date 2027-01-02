# ambi User Guide

[简体中文](GUIDE.zh-CN.md)

Written for humans and AI writing applications with ambi. All core APIs live in `github.com/linuxsong/ambi/ui`;
the Agent client lives in `github.com/linuxsong/ambi/agent`; charts live in `github.com/linuxsong/ambi/chart` (Section 6, "Charts").

## 1. Running

Quick start from an external module (pinning `v0.1.0-alpha.1` explicitly):

```sh
go mod init example.com/hello
go get github.com/linuxsong/ambi@v0.1.0-alpha.1
go run github.com/linuxsong/ambi/cmd/ambi-dependencies install
```

Running examples from a local checkout of the ambi repository:

```sh
go run ./cmd/ambi-dependencies install   # Download and verify native libraries for the host (wgpu-native v29.0.1.1, etc.) into third_party/
go run ./examples/counter                # Or todo / gallery / logviewer
```

Pass `-target` to fetch for another target, e.g. `go run ./cmd/ambi-dependencies install -target linux/amd64` or `-target all` (the legacy `scripts/fetch-*.sh` scripts remain thin wrappers around it).

`wgpu-native` discovery order: `AMBI_WGPU_LIB` environment variable (used exclusively when set) → executable directory (resolving symlinks) →
bundle locations (`../Frameworks` on macOS, `../lib` on Linux) → walking upward from the working directory for `third_party/wgpu/<os>-<arch>/`.
For GPU startup failures, adapter selection, and diagnostic troubleshooting, see [Section 11, "GPU Troubleshooting"](#gpu-troubleshooting); for packaging and distribution, see Section 12.

### Render Thread Switch

macOS, Windows, Linux X11, and Linux Wayland currently use the inline render executor by default. Setting `AMBI_RENDER_THREAD=1` enables one OS-pinned render thread per process (moving `wgpu-native`, glyph rasterization, and swapchain presentation off the UI thread); startup logs record the `ambi render executor` mode and reason. Set `AMBI_RENDER_THREAD=0` or leave it unset to fall back to inline execution. Execution automatically falls back to inline when macOS host transaction sync (`hostTransactions`) is active or when running Web / normal headless paths. `AMBI_PROFILE` diagnostic builds preserve `frame_scope=handoff` and emit `frames.csv` strictly ordered by generation; a single shared watchdog logs diagnostics if the GPU stalls for more than 1 s.

<a id="wayland-check"></a>

### Linux Window Backend

Linux `amd64` and `arm64` binaries include both Wayland and X11. `AMBI_WINDOW_BACKEND=auto` is the default. Wayland clipboard, IME, and cursor shapes are ready; until hardware verification on GNOME and KDE is completed, `auto` still prefers X11 whenever `DISPLAY` is non-empty, logging the selection reason at startup.
When `DISPLAY` is empty and `WAYLAND_DISPLAY` or `WAYLAND_SOCKET` is non-empty, `auto` checks Wayland windowing protocols, `fifo-v1`, drivers, and Vulkan surfaces, reporting the failure reason if checks fail or no display is available.
`AMBI_WINDOW_BACKEND=wayland` and `AMBI_WINDOW_BACKEND=x11` select a backend explicitly, and startup failures include the backend and cause.

Both native Wayland and X11 on Linux support offscreen-composited `ui.WebView` via system-installed `WPEPlatform` 2.54.3+ (`libWPEWebKit-2.0.so.1`),
loaded on demand via `dlopen` only when `ui.WebView` is mounted. If WPE 2.54.3+ is absent, it falls back gracefully to an unavailable placeholder and invokes `OnLoad{Err}` (`v0.1.0-alpha.1` does not bundle or promise WPE runtime redistribution). Each backend loads only the dynamic libraries required when selected.

Strict mode checks the compositor's `fifo-v1`, actual Vulkan surface FIFO capabilities, and driver overrides. The startup log
`Wayland Vulkan adapter` reports device, driver ID, version, and present mode. When connection or capability checks fail, compare against
`wayland-info`, `vulkaninfo --summary`, and the application error details.

#### Wayland Desktop Services and Input Checks

Run the following checks in Gallery's **Display & input** page with `AMBI_WINDOW_BACKEND=wayland`.

1. Use **Copy text and image**, **Read clipboard**, and **Clear** to verify text and image formats and contents. Copy text and transparent PNGs
   bidirectionally with GTK, Qt, and XWayland apps on the same desktop. Use **Copy marked text** to inspect `x-kde-passwordManagerHint` (`secret`), whose observance depends on the clipboard manager.
   Also trigger copy via Agent before focus enters and after focus leaves the window, record the error, and confirm prior contents remain unchanged. External selections can only be read while focused, and require a fresh input event if the most recent valid input serial was already consumed for selection.
2. Hover all seven cursor shapes and all four edges and corners of the custom-drawn title bar. Inspect `set_shape` or `wl_pointer.set_cursor` with `WAYLAND_DEBUG=client`.
   Without cursor-shape protocol support, themes are resolved in order from `XCURSOR_THEME`, `XCURSOR_SIZE`, the GNOME Settings portal, and defaults. Check startup diagnostics if cursor libraries are missing.
3. Select IBus Pinyin on GNOME 50, or Fcitx 5 virtual keyboard + Pinyin on Plasma 6.6. At both 125% and 150% scaling, test Chinese preedit composition, candidate window placement,
   space/digit selection, rapid typing, Escape, consecutive commits, and clicking another text field mid-composition. Check Enter during `TextArea` composition and direct ASCII entry in password fields.
   Set `AMBI_WAYLAND_IME_TRACE=1` to log commit counts and types without printing input text. For protocol inspection, run with test text and `WAYLAND_DEBUG=client` to compare
   `set_surrounding_text`, `set_cursor_rectangle`, and `done`. The headless re-test entry point for real Fcitx5 is `scripts/linux/wayland-ime-test.sh`.
4. Click **Activate test window** to open and activate the hidden window, then use its **Hide test window** button to test remapping.
   Test after typing in an active window, when no window is active or no serial is available, and from tray click / menu items.
   Compare traces with and without `set_serial`, `ProvideXdgActivationToken`, and `activate`, recording whether the window raises, only hints, or shows no visible effect.
   Verify startup tokens by launching Gallery from a focused desktop launcher; the token is consumed on first show.
5. Verify **Pinch scale**, clicks, drags, and custom-drawn title bar resizing on real trackpad, touchscreen, and tablet hardware. Move across two screens with different scale factors
   and check cursor size, sharpness, and candidate window position. Primary touch contact and pen tip map to the main pointer; extra contacts, pen pressure, and hold/swipe gestures are deferred.

#### GNOME and KDE Hardware Acceptance

Build the following binaries from a single commit on Linux `amd64` and reuse them across both GNOME and KDE Wayland sessions.
Copy the entire `bin` directory when moving across machines and verify with SHA-256 that both runs use the same Gallery binary.

```sh
bin="$HOME/.cache/ambi-wayland-check/bin"
mkdir -p "$bin"
scripts/fetch-wgpu.sh linux-amd64
go build -o "$bin/gallery" ./examples/gallery
go build -o "$bin/two-windows" ./e2e/testdata/wayland
go build -o "$bin/ambi-agent" ./cmd/ambi-agent
cp third_party/wgpu/linux-amd64/libwgpu_native.so "$bin/"
(cd "$bin" && sha256sum gallery two-windows ambi-agent libwgpu_native.so > SHA256SUMS)
```

Run in each desktop's own terminal using Bash along with `wayland-info`, `vulkaninfo`, and `gdbus`.
Disable Vulkan present-mode or driver debug overrides and sample under normal desktop settings.

```sh
bin="$HOME/.cache/ambi-wayland-check/bin"
log=$(mktemp -d "$HOME/.cache/ambi-wayland-check/session.XXXXXX")
sockdir=$(mktemp -d "${XDG_RUNTIME_DIR:?}/ambi-test.XXXXXX")
(cd "$bin" && sha256sum -c SHA256SUMS)
printf '%s / %s\n' "$XDG_CURRENT_DESKTOP" "$XDG_SESSION_TYPE" | tee "$log/session"
case "$XDG_CURRENT_DESKTOP" in
  *GNOME*) gnome-shell --version ;; *KDE*) kwin_wayland --version ;;
esac | tee -a "$log/session"
wayland-info >"$log/globals"
vulkaninfo --summary >"$log/vulkan"
grep -E 'wp_fifo_manager_v1|wp_fractional_scale_manager_v1|wp_viewporter|zxdg_decoration_manager_v1|wp_presentation|xdg_wm_base|wl_compositor|wl_output' "$log/globals"
AMBI_WINDOW_BACKEND=wayland WAYLAND_DEBUG=client "$bin/gallery" 2>"$log/gallery.trace" &
```

1. Confirm the active backend in startup logs (for example `Wayland Vulkan adapter`). In **Display & input**, set display scaling to 125% and 150% and wait for reported scales of `1.25×` and `1.5×`.
   Drag the window across two monitors with different scales and refresh rates, pause on each side, resize, and inspect text clarity and click hit-testing.
   Mouse and trackpad inside scroll regions should report `Precise = false` and `true` respectively. In **Forms & inputs**, test Tab,
   plain text, composed dead keys, and held-key repeat. Compare `preferred_scale` (in units of 1/120),
   viewport destination (logical size), and created physical buffer size in the traces below. A 60 Hz refresh interval is ~16.67 ms; 120 Hz is ~8.33 ms.
   The fourth parameter of `presented` is the compositor-reported refresh interval in ns (0 if unknown).
2. On KDE verify `zxdg_toplevel_decoration_v1.configure(2)` and server-side title bars. On GNOME verify custom-drawn titles,
   minimize/maximize/close buttons, dragging, double-click, edge/corner resizing, and context menus. On **Title bar**, open the Overlay example
   and confirm it falls back to Standard. Monitor the settings portal with the commands below, then toggle Light/Dark and Reduced Motion in system settings,
   verifying open window appearance and **Motion** page durations update on notification.
3. On GNOME, open Gallery's long scrollable list and record the initial `gsettings get org.gnome.desktop.interface overlay-scrolling` value.
   Run `gsettings set org.gnome.desktop.interface overlay-scrolling false` and confirm scrollbars stay visible at rest.
   Run `gsettings set org.gnome.desktop.interface overlay-scrolling true`, scroll the same window, and confirm scrollbars appear and fade out after stopping.
   Verify both `SettingChanged` booleans in the portal log, then restore the original setting.

```sh
grep -F 'Wayland Vulkan adapter' "$log/gallery.trace"
grep -E 'preferred_scale|set_destination|create_(immed|buffer)|wl_surface.*(enter|leave)|wl_output.*mode|sync_output|presented\(|zxdg_toplevel_decoration_v1.*configure' "$log/gallery.trace" | tail -100
gdbus monitor --session --dest org.freedesktop.portal.Desktop --object-path /org/freedesktop/portal/desktop >"$log/settings" &
monitor_pid=$!
```

To verify integer fallback separately, close the first Gallery and restart with
`AMBI_WINDOW_BACKEND=wayland AMBI_WAYLAND_DISABLE_FRACTIONAL_SCALE=1 WAYLAND_DEBUG=client "$bin/gallery" 2>"$log/integer.trace"`,
then toggle scaling from 100% to 200% and back to 100%. Check `wl_surface.preferred_buffer_scale` when `wl_compositor` v6+ is advertised,
or `wl_output.scale`, surface enter/leave, and `set_buffer_scale` on older compositors. This switch is for this integer-path check only.

**Minimization, occlusion, workspaces, and restoration.** Start the two-window fixture in the same terminal. It creates `WSI target` (`w1`) and
`WSI peer` (`w2`) in sequence, both animating continuously. The `probe` helper below commits one real mutation in the target window and samples semantics from both windows twice.

```sh
AMBI_WINDOW_BACKEND=wayland AMBI_AGENT="unix:$sockdir/app.sock" WAYLAND_DEBUG=client \
  "$bin/two-windows" 2>"$log/two-windows.trace" &
two_pid=$!
for _ in {1..100}; do [[ -S "$sockdir/app.sock" ]] && break; sleep 0.1; done
agent() { timeout 3 "$bin/ambi-agent" -socket "$sockdir/app.sock" -window "$1" "${@:2}"; }
probe() {
  date -Ins
  time agent w1 invoke fixture.control '"increment"' || return
  for pass in 1 2; do
    agent w1 tree | grep -E '#fixture/(value|size)'
    agent w2 tree | grep '#fixture/tick'
    sleep 0.3
  done
}
probe 2>&1 | tee -a "$log/probes"
agent w1 invoke fixture.control '"cover"'
```

Confirm the maximized peer completely covers the target, then run `probe`. Run `agent w1 invoke fixture.control '"uncover"'`
to restore the peer. Run `agent w1 invoke fixture.control '"minimize"'` to minimize the target, run `probe`, and restore it from the desktop task switcher.
Move the target to another workspace while keeping the peer and terminal on the current workspace, run `probe` again, and switch back.
In every state verify `w1`'s value increments, `w2`'s tick advances, new values draw after restoration, and record command latency.
Invoke `agent w1 invoke fixture.control '"choose"'` to open the file chooser and pick or cancel. On desktops with a tray host, run
`go run ./e2e/testdata/lifecycle "$log/quit-marker"` (also with `AMBI_WINDOW_BACKEND=wayland`) to check window tray status and tray menus
(GNOME requires a StatusNotifier/AppIndicator host).

Correlate `xdg_toplevel.set_title` via `get_toplevel` and `get_xdg_surface` to each `wl_surface`, then match barriers and callbacks by the object IDs
assigned by `get_fifo` and `frame`. Record operation timestamps alongside callbacks, buffer commits, and peer presentation progress for occlusion,
minimization, and restoration. On `xdg-shell` v6+, `suspended` is enum `9` in `xdg_toplevel.configure` state arrays; mark it unconfirmed if tracing tools print only array length. Keep the captured protocol and driver logs.

```sh
grep -E 'get_xdg_surface|get_toplevel|set_title|get_fifo|set_barrier|wait_barrier|wl_surface.*(frame|attach|commit)|wl_callback.*done|xdg_toplevel.*configure|presentation_feedback.*presented' "$log/two-windows.trace" | tail -160
kill "$two_pid" "$monitor_pid"
```

To inspect internal `FrameInfo.Interval` directly, start a separate debug session from the repository root on a machine with a compatible Delve build.
Drag Gallery across displays, pause at `Frame` entry to inspect values after output or refresh-rate changes, continue before moving again.
Zero is permitted when a surface spans multiple outputs with no single preferred output yet. Debugger pauses alter callback timing;
use the standalone protocol timestamps above for actual animation cadence.

```sh
AMBI_WINDOW_BACKEND=wayland dlv debug ./examples/gallery
```

```text
(dlv) break cadence github.com/linuxsong/ambi/ui.(*platformHandler).Frame
(dlv) condition cadence info.ResetPrediction
(dlv) continue
(dlv) print int64(info.Interval)
(dlv) continue
```

### Linux Accessibility (X11 and Native Wayland)

Both X11 (including XWayland) and native Wayland windows on Linux `amd64` and `arm64` publish their accessibility trees to AT-SPI via AccessKit.
Select the backend with `AMBI_WINDOW_BACKEND=x11` or `AMBI_WINDOW_BACKEND=wayland`; native Wayland publishes logical coordinates relative to window and parent nodes, falling back to window-local coordinates for global screen queries because Wayland exposes no top-level window origin.

```bash
scripts/fetch-wgpu.sh "linux-$(go env GOARCH)"
scripts/fetch-accesskit.sh "linux-$(go env GOARCH)"
AMBI_WINDOW_BACKEND=x11 go run ./examples/gallery       # X11 / XWayland
AMBI_WINDOW_BACKEND=wayland go run ./examples/gallery   # Native Wayland
```

With Orca running, open Gallery's **Accessibility** page for fixed samples of buttons, checked/disabled states, lists, trees, sliders,
and single-line, multi-line, read-only, password, and RTL text. Continue through **Forms & inputs**, **Collections**, and **Virtual list**
for complex forms, virtualized rows, and scrolling. Trees expand and collapse with arrow keys (the pinned AccessKit library lacks AT-SPI tree-item expansion state and dedicated actions).
When running hardware checks, record system architecture, window backend and desktop session, Orca startup order, and observed announcements/events.

Applications publish window trees only when the desktop assistive bus is enabled, the AccessKit library is available, and AT-SPI registry listeners are active; missing libraries or disabled buses do not prevent launching.
Check the active window backend (`Wayland Vulkan adapter` indicates native Wayland), Orca status, and `AccessKit unavailable` startup output when troubleshooting.
`AMBI_ACCESSKIT_LIB` specifies an exact library path (checked exclusively when set), and `AMBI_ACCESSKIT=0` disables publishing for comparison.

Headless external-tree tests have two entry points:

- **X11:** `scripts/linux/atspi-test.sh`. On Linux, install `Xvfb`, `xauth`, `x11-utils`, `libxtst6`, D-Bus, `at-spi2-core`, `python3-gi`, `gir1.2-atspi-2.0`, and Mesa `lavapipe`, and fetch the pinned libraries above. The script builds Gallery without cgo and compares an independent AT-SPI client against the Agent tree in an isolated session, including listener attach/detach, missing library, and disabled bus cases.
- **Native Wayland:** `scripts/linux/wayland-atspi-test.sh`. Requires `weston` (16.0.0+ with `--fake-seat` and `fifo-v1`), D-Bus, `at-spi2-core`, `python3-gi`, `gir1.2-atspi-2.0`, and Mesa `lavapipe`. Runs 1× four scenarios (`external-tree`, `missing-library`, `disabled-bus`, `disabled-env`) and 2× scaled logical-coordinate checks under headless Weston, compatible with both `at-spi2-core 2.52` and `2.61+` (`IsEnabled` toggles automatically with listeners).

For performance re-testing on native Linux `amd64` or `arm64`, run `scripts/linux/atspi-bench.sh <baseline-commit>`
with Git and `benchstat` on `PATH`. It alternates ten rounds across four states (missing library, accessibility disabled, no listeners, and active)
and reports frame times, allocations, startup-to-first-frame, idle wakeups, and binary size. Use
`AMBI_ATSPI_BENCH_CASES`, `AMBI_ATSPI_BENCH_PATTERN`, and `AMBI_ATSPI_BENCH_ITERATIONS=5000` for targeted subset runs,
and pass `GOFLAGS=-buildvcs=false` when comparing binary sizes to exclude VCS metadata.

## 2. Minimal Application

```go
type Counter struct{ count int }

func (c *Counter) Render(cx *ui.Cx) ui.Element {
	return ui.Div().Column().Gap(12).Padding(24).AlignItems(ui.Center).
		Child(ui.Text(fmt.Sprintf("Count: %d", c.count)).TextRole(ui.TextRoleDisplay)).
		Child(ui.Button("inc", "Increment").Primary().OnClick(func(cx *ui.Cx) { c.count++ }))
}

func main() {
	ui.Run(ui.AppOptions{}, func(app *ui.App) {
		app.OpenWindow(ui.WindowOptions{Title: "Counter", Width: 360, Height: 240}, &Counter{})
	})
}
```

Rules:

- A `View` is a pointer to your struct holding its state in struct fields. `Render` returns a fresh element tree every time; do not mutate it after returning,
  as the framework reuses that output while the view remains valid.
- `Render` and component `Build` must be idempotent: calling them twice without state changes must return equivalent trees, and the second call must mutate no state.
  Assigning child-view fields from your own fields followed by `cx.NotifyView` satisfies this; incrementing counters, appending slices, or draining queues does not.
  The framework may invoke them multiple times, such as under `AMBI_VERIFY_NOTIFY`.
- After an event handler runs, its owning view re-renders automatically; there is no `setState`.
- State mutated outside handlers: call `cx.Notify()`. From background goroutines: grab `h := cx.Handle()` during `Render` or a handler,
  then call `h.Update(func(cx *ui.Cx){ ... })` (safe from any goroutine).
- Reading `cx.WindowSize()` in `Render` or component `Build` re-renders that view when window width or height changes (scale-factor-only changes do not). Reading `cx.WindowState()` / `cx.WindowActive()` or subscribing to `w.WindowStateSource()` / `w.WindowActiveSource()` refreshes only the subscribing views, components, or paint-phase bindings when window presentation state or active focus changes.
  Calling `cx.WindowScale()` or `cx.MeasureText` re-renders on scale-factor changes (`w.Scale()` reads the current scale without subscribing).
- Child views: `ui.Embed(child)`; child views re-render only when invalidated themselves.

`AMBI_VERIFY_NOTIFY=1` catches missing `Notify` calls in any build: it immediately re-invokes `Render` and `Build` after each call and reports non-idempotence if outputs differ;
after every full frame build, it also re-invokes non-invalidated views and components and reports the first mismatch if state changed without `Notify`.
Errors go to `app.OnError` (printing to `stderr` by default, or `w.Errors()` in headless tests), once per location. During verification, `Notify`, `NotifyView`, and creating new `Handle`s are no-ops,
though writes through your own pointers cannot be blocked—hence the idempotence rule. Verification covers only reached state and cannot detect reads made solely inside closures (list rows, `Canvas` paint callbacks);
when enabled, `Render` runs two or three times per output, so tests counting exact render calls will fail.

### Isolating Frequently Changing Parts into Views

Counters, status badges, list rows, and other frequently updating sections can implement `View` and be mounted via `Embed`.
Notifying only the changed view lets the framework reuse unaffected views' build results, reducing node reconstruction.
Typically only invalidated views and ancestors leading to them rebuild while other views are skipped, though ancestors still copy their child slices (scaling with sibling count).
Element state changes such as hover, press, and focus do not re-invoke `Render`; ordinary event handlers or `Notify` invalidations still do.
Hover/press changes that affect only background, border, text color, or cursor can take a paint-only fast path that reuses geometry and semantics.
Other state changes still rebuild affected views, and frames involving `WebView` or layout/enter/exit animations run full handling as needed.
Subsequent pipeline stages also scale with the delta: layout recalculates along changed paths, `place` retains unchanged subtrees verbatim, semantics and accessibility recompute only changed nodes and their ancestor paths,
and painting visits only visible nodes (offscreen subtrees are skipped and spinners inside them stop requesting frames). Thus, with one view per row, updating a single row costs ancestor child-slice copying proportional to siblings and painting proportional to visible content, independent of total rows. For large datasets with thousands of siblings, use a virtualized `List`.

<a id="dynamic-child-ids"></a>

### Stable Data IDs for Dynamic Children

Children that are inserted, removed, or reordered must use data-derived IDs such as `.ID(item.ID)` or `Slice(items, func(item Item) string { return item.ID })`.
Do not use loop indices: after mid-list insertion or sorting, an index points to a different datum, causing hover, focus, or editing state to follow the wrong row.
Stable IDs also help layout and view caches match existing nodes. Static decorative elements without IDs match by parent, child index, and kind.

`AMBI_VERIFY_INCREMENTAL=1` compares incremental frames against full rebuilds and warns once if an all-anonymous child list under the same parent changes length, suggesting stable IDs.
Normal runs do not collect this diagnostic.

### Reusable Components (`ComponentBase`, `KeyedState`)

`ui.Element` cannot be implemented outside package `ui`. To build reusable components that fit into `.Child(...)`, embed `ui.ComponentBase`
and define `Build` on a pointer receiver:

```go
type Section struct {
	ui.ComponentBase
	ID, Title string
	Body      ui.Element
}

type sectionState struct{ open bool } // Unexported type, isolated from other components

func (s *Section) Build(cx *ui.Cx) ui.Element {
	st := ui.KeyedState[sectionState](cx, s.ID) // Preserved across frames; zero value initially
	d := ui.Div().ID(s.ID).Column().Gap(4).
		Child(ui.Button("toggle", s.Title).OnClick(func(cx *ui.Cx) { st.open = !st.open }))
	if st.open {
		d.Child(s.Body)
	}
	return d
}

// Inside any view's Render:
ui.Div().Child(&Section{ID: "net", Title: "Network", Body: ui.Text("Proxy: off")})
// Tests and Agents locate the button via "net/toggle"
```

Rules:

- A component does not create a node or an ID segment itself: elements returned by `Build` take full IDs scoped from the component's call site, and `cx.ID(...)` resolves from that same scope. `cx` belongs to the enclosing view, so handlers inside the component invalidate that view.
- `Build` is part of the enclosing view's output: it runs only when that view re-renders, and cached results are reused otherwise
  (components inside `List` rows build each frame). Like `Render`, `Build` must never block or call `cx.Notify()`.
- Embedding `ComponentBase` without a `Build` method, or nesting components deeper than 64 levels (recursion), produces a frame build error and keeps the previous frame.
- `ui.KeyedState[T](cx, id)` stores state keyed by `(enclosing view, full ID from cx.ID(id), type T)`. When the view re-renders,
  entries not requested again are discarded; when the view is reused, all entries remain; when the view leaves the window or the window closes, state is freed.
- When a component needs frequent redraws on its own events (hover, drag) without re-rendering its enclosing view, hold an inner view via `KeyedState`:
  update its fields in `Build`, call `cx.NotifyView(inner)`, and return `ui.Embed(inner)`. When the enclosing view re-renders, the inner view updates in the same frame;
  the inner view's own handlers invalidate only itself.

```go
func (c *Chart) Build(cx *ui.Cx) ui.Element {
	inner := ui.KeyedState[chartView](cx, c.ID) // chartView implements ui.View
	inner.data = c.Data
	cx.NotifyView(inner)
	return ui.Embed(inner)
}
```

For a complete example, see `Rating` in `examples/gallery/components.go`: custom `Canvas` painting, hover repainting only the inner view, keyboard support, accessibility, and Agent actions.

### Keyed Selection State (`SelectedKey`, `KeySelector`)

When many custom row components share a single selection, reading a shared `ui.Value` directly in every row wakes all rows on change. Instead, store a
`ui.Value[ui.SelectedKey[K]]` as the source of truth and create a `ui.NewKeySelector` so each row checks only its own key:

```go
type fileRow struct {
	ui.ComponentBase
	id       string
	name     string
	selector *ui.KeySelector[string]
	onPick   func(string)
}

func (r *fileRow) Build(cx *ui.Cx) ui.Element {
	selected := r.selector.IsSelected(cx, r.id) // Tracks only r.id; selection change rebuilds only old and new rows
	row := ui.Div().ID(r.id).PaddingX(8).PaddingY(4).
		OnClick(func(*ui.Cx) { r.onPick(r.id) }).
		Child(ui.Text(r.name))
	if selected {
		row.Background(cx.Theme().Selection)
	}
	return row
}

type fileList struct {
	ui.Observed
	items    []string
	selected ui.Value[ui.SelectedKey[string]] // Zero value means unselected; do not store by value in resizing slices
	selector *ui.KeySelector[string]
}

func newFileList(items []string) *fileList {
	v := &fileList{items: items}
	v.selector = ui.NewKeySelector(&v.selected)
	return v
}

func (v *fileList) pick(id string) {
	next, err := ui.NewSelectedKey(id)
	if err != nil {
		return // Invalid keys (non-comparable dynamic values or NaN) are rejected before write, keeping prior selection
	}
	v.selected.Set(next)
}

func (v *fileList) clearSelection() {
	v.selected.Set(ui.SelectedKey[string]{}) // Writing the zero value clears selection
}

func (v *fileList) Render(cx *ui.Cx) ui.Element {
	col := ui.Div().Column().Gap(2).
		Child(ui.Button("clear", "Clear").OnClick(func(*ui.Cx) { v.clearSelection() }))
	for _, id := range v.items {
		col.Child(&fileRow{id: id, name: id, selector: v.selector, onPick: v.pick})
	}
	return col
}
```

Rules:

- The zero value of `SelectedKey[K]` represents no selection; `""` and `0` wrapped via `ui.NewSelectedKey` are valid selected keys. `Key()` returns `(key, ok)`.
- Key types must be dynamically comparable, reflexive, and identity-stable: `NewSelectedKey` returns an error on invalid keys, and `IsSelected` panics before subscribing if given an invalid key.
- Even when the source starts empty, `IsSelected` subscribes to the queried valid key so selecting it later wakes that row.
- Built-in collection controls (`List`, `Table`, `Tree`, `RadioGroup`) continue using their own selection contracts.

### Explicit Keyed Memoization (`ui.Memo`)

When a parent view re-renders due to outer state, unchanged rows or subtrees can skip rebuilding and relayout using `ui.Memo(key, build)`. Subtrees inside `Memo` may still read `ui.Value`, `ui.Derived`, `ui.KeySelector`, and store `ui.KeyedState`, independently rebuilding on internal source updates:

```go
type rowKey struct {
	id   string
	tick int
}

func (v *listView) Render(cx *ui.Cx) ui.Element {
	col := ui.Div().ID("list").Column().Gap(4)
	for _, r := range v.rows {
		row := r
		col.Child(ui.Memo(rowKey{id: row.ID, tick: row.Tick}, func(cx *ui.Cx) ui.Element {
			selected := v.selector.IsSelected(cx, row.ID)
			return ui.Div().ID(row.ID).Row().
				Child(ui.Text(fmt.Sprintf("%s #%d (sel=%v)", row.Name, row.Tick, selected)))
		}))
	}
	return col
}
```

Rules:

- `key` must include all mutable inputs captured by `build` other than observable sources and reactive environment queries (`WindowSize`, `WindowScale`, `MeasureText`, `TitleBarArea`, `LayoutDirection`, `Theme`, `WindowState`, `WindowActive`); equal keys at the same slot must return equivalent subtrees with the same idempotence guarantee as `Render`/`Build`.
- Keys must be dynamically comparable and reflexive; passing a `nil` callback, non-comparable dynamic values (such as slices inside interfaces), or `NaN` (including inside composite structs) panics immediately before registration, rolling back the frame safely.
- Slots are keyed positionally by parent node and declaration child index; inserting or removing siblings triggers safe keyed rebuilds for shifted indices and cleans up old slots and subscriptions on commit without leaks.

### Property-Based Component Skipping (`ui.Observed`)

Embedding `ui.Observed` in a pointer component lets the frame builder automatically skip `Build` and subtree relayout across parent re-renders when all component fields are skippable values and environment snapshots match, while preserving independent incremental subscriptions to `ui.Value`, `ui.Derived`, and `ui.KeySelector`:

```go
type orderRow struct {
	ui.ComponentBase
	ui.Observed
	id       string
	tick     int
	selector *ui.KeySelector[string]
	onTap    func(*ui.Cx) // Skippable while nil at runtime; non-nil callbacks conservatively force rebuild
}

func (r *orderRow) Build(cx *ui.Cx) ui.Element {
	sel := r.selector.IsSelected(cx, r.id)
	return ui.Div().ID(r.id).Row().
		Child(ui.Text(fmt.Sprintf("%s #%d (sel=%v)", r.id, r.tick, sel)))
}
```

Rules:

- Unlike `Memo`, `Observed` does not require static `comparable` constraints; the framework compares component fields semantically. At the same slot and pointer type, matching pure value fields (including nested structs, fixed arrays, and floats where `NaN` always counts as changed), identical `*ui.Value[T]` / `*ui.Derived[T]` / `*ui.KeySelector[K]` pointers, and identical environment reads (`WindowSize`, `WindowScale`, `MeasureText`, `TitleBarArea`, `LayoutDirection`, `Theme`, `MenuBar`, `WindowState`, `WindowActive`) skip `Build`.
- To avoid skipping mutable state or captured closures, components containing plain pointers, slices, maps, interfaces (including `ui.Element`, `ui.Source[T]`, `any`), channels, `unsafe.Pointer`, or an initially non-`nil` `func` field do not create skip slots and use normal incremental builds; passing a non-`nil` `func` into an existing slot forces a rebuild for that frame. To skip components carrying callbacks or slices, use `ui.Memo(key, build)` with an explicit comparable key.
- If a component or non-boundary child component reads or stores non-observable `ui.KeyedState[T]` (such as a plain mutable struct), it conservatively falls back to rebuilding each frame until plain `KeyedState` is no longer used; `ui.KeyedState[*ui.Value[T]]`, `ui.KeyedState[*ui.Derived[T]]`, `ui.KeyedState[*ui.KeySelector[K]]`, `ui.Animated`, and fixed arrays/structs composed solely of them remain skippable. Embedded child views (`ui.Embed`) and nested `ui.Memo` boundaries remain isolated and do not block outer skipping.

### Paint-Phase Reactive Bindings (`XxxFrom` / `PaintStyle` / `Animated.Value`)

When only color, border color, text color, underline, opacity, or pure paint transforms (`ScaleEffect`/`RotationEffect`) change without affecting layout, you can bind any `ui.Source[T]` (`Value`, `Derived`, framework `ReadSource[T]`, or `Animated`) directly onto paint-phase slots available on all 40 public element types. Bindings evaluate at paint time and update via repaint-only frames—skipping `Render`, `Build`, and layout—and maintain subscriptions only for nodes visibly painted inside the viewport, automatically unsubscribing when scrolled offscreen or when the window closes (`ReadSource[T]` embeds `Source[T]`, so it works both inside `Derive(func(at ui.ReadContext) ...)` and in paint/text bindings; `Animated[T]` exposes only `Value(ui.FrameClock)` and implements `Source[T]` alone, preventing accidental use inside `Derive` at compile time):

```go
// Single-property zero-closure bindings; Animated[T] also plugs in directly and advances at 120 Hz via repaint-only frames while visible
card := ui.Div().ID(row.ID).Row().Padding(12).
	BackgroundFrom(&row.bgColor).
	OpacityFrom(&row.fadeAnim).
	ScaleEffectFrom(&row.scaleAnim).
	Child(ui.Text(row.Title).TextColorFrom(&row.fgColor))

// Combine multiple sources or switch styles by selection/state using PaintStyle (paint-only properties; Underline is also supported)
card.PaintStyle(func(at ui.FrameClock, s *ui.Style) {
	if sel.IsSelected(at, row.ID) {
		s.BorderColor(th.Accent).Background(th.Selection)
	}
})
```

Rules:

- All 40 public element types provide `.BackgroundFrom(Source[Color])`, `.BorderColorFrom(Source[Color])`, `.TextColorFrom(Source[Color])`, `.OpacityFrom(Source[float32])`, `.ScaleEffectFrom(Source[float32])`, `.RotationEffectFrom(Source[float32])`, and `.PaintStyle(func(at ui.FrameClock, s *ui.Style))`. Passing `nil` clears that individual binding.
- `PaintStyle` permits modifying only `Background`, `BorderColor`, `TextColor`, `Underline`, `Opacity`, `ScaleEffect`, and `RotationEffect`; setting layout-affecting properties or structural/border widths raises a clear frame error and rolls back to the previous frame.
- Precedence order (lowest to highest): `control defaults` < `static style` < `dynamic paint bindings` < `state styles (Hover/Focus/Active/Disabled/Dragging)` < `Transition interpolation`.
- `Opacity` changes staying within `(0, 1]` stay repaint-only; crossing the `<= 0 ↔ > 0` boundary when it affects semantic visibility or native hosts (such as `WebView`) automatically falls back to a full frame build to synchronize semantics/hosts, keeping all other cases repaint-only.

### Local Content & Inline Observation Boundaries (`TextFrom` / `TextFunc` / `Observe`)

When only a single text string or small local subtree updates with state, you do not need a separate `ComponentBase` struct; use `ui.TextFrom`, `ui.TextFunc`, or `ui.Observe`:

```go
// 1. Display a Source[string] (Value[string], Derived[string]) directly, chaining static or paint styles
ui.TextFrom(&quote.priceText).FontSize(18).Mono().TextColorFrom(&quote.color)

// 2. Format multiple sources without a component struct; rebuilds only this text node and ancestor path
ui.TextFunc(func(at ui.FrameClock) string {
	return fmt.Sprintf("%d/%d (sel=%v)", done.Get(at), total.Get(at), sel.IsSelected(at, id))
}).Bold()

// 3. Wrap a small conditional/dynamic subtree in ui.Observe without re-rendering an outer Observed view
ui.Observe(func(cx *ui.Cx) ui.Element {
	if !expanded.Get(cx) {
		return nil
	}
	return ui.Div().ID("detail").Column().Child(ui.Text(detail.Get(cx)))
})
```

Choosing the right primitive:

| Need | Recommended Primitive | Pipeline Stage & Scope |
| --- | --- | --- |
| Color, border, opacity, scale/rotation | `BackgroundFrom` / `TextColorFrom` / `OpacityFrom` / `PaintStyle` | Paint-only repaint (0 node builds, 0 layout, 0 offscreen subscriptions) |
| Updating a single text string | `TextFrom(Source[string])` / `TextFunc(func(FrameClock) string)` | Local text component path rebuild & single-node relayout |
| Two-way binding for text inputs | `TextField`/`TextArea`/`Editor`/`SearchField`/`Combobox` `.Bind(*Value[string])` | Inline input subscription & local rebuild without re-rendering outer `Observed` view |
| Toggling/rebuilding local elements or reading `Cx` | `Observe(func(*Cx) Element)` | Recomputes only the inline boundary subtree, keeping ancestor caches |
| Skipping unchanged data rows in lists | `Memo(key, build)` or components embedding `Observed` | Skips row `Build` and layout on parent re-render while allowing inner local updates |

Rules:

- `TextFrom(nil)` degrades to an empty static text element; `TextFunc(nil)` and `Observe(nil)` immediately trigger a safe frame rollback error keeping the previous frame.
- `Observe` acts as a stable incremental boundary keyed by path when the enclosing `Observed` view (or outer `Memo`/`Observed`) skips; when the outer view re-executes `Render`, `Observe` re-evaluates with its fresh closure so captured Go locals never go stale.
- When virtualized container rows (such as `List`) scroll out of the viewport, `TextFrom`, `TextFunc`, `Observe`, and paint bindings inside them unsubscribe automatically on commit; the `Render`/`Build` idempotence rules and prohibition against mutating `Value` during build/paint still apply.

## 3. Layout (CSS Flexbox & Grid)

When merely arranging elements, use `ui.Row(a, b)`, `ui.Column(a, b)`, or `ui.Grid(a, b, ...)`. `Row` centers the cross axis by default, `Column` stretches the cross axis by default, and `Grid` stretches both axes by default, all with zero default spacing;
adjust via `.Gap(8)`, `.GapX(12)`, `.GapY(8)`, or `.AlignItems(...)` / `.JustifyItems(...)`. For boxes with their own background, border, or padding, use `ui.Div()`.

| Goal | API |
| --- | --- |
| Horizontal / vertical stack | `.Row()` (default) / `.Column()` |
| Spacing | `.Gap(8)`, `.GapX()`, `.GapY()` |
| Padding / margin | `.Padding(16)`, `.PaddingX()`, `.PaddingTop()`, ...; `.Margin...` follows the same pattern |
| Fixed size | `.Width(200)`, `.Height(40)`, `.Size(16)` |
| Auto size / clear max limit | `.WidthAuto()`, `.HeightAuto()` (reset fixed width/height back to auto); `.MaxWidthNone()`, `.MaxHeightNone()` (clear default max limits on `Dialog`/`Tabs`, etc.; `MaxWidth(+Inf)` errors and hints to use `MaxWidthNone()`) |
| Fill parent | `.WidthFull()`, `.HeightFull()`, `.SizeFull()`; percentage `.WidthPercent(50)` |
| Remaining space | `.Grow(1)`; equal share `.Flex1()`; prevent shrinking `.Shrink(0)` |
| Main-axis alignment | `.JustifyContent(ui.Center / ui.SpaceBetween / ui.End ...)` |
| Cross-axis alignment | `.AlignItems(ui.Center / ui.Stretch / ui.Baseline ...)`, single child `.AlignSelf(...)` |
| Wrapping | `.FlexWrap()` |
| Absolute positioning | `.Absolute().Top(8).Right(8)` (relative to parent padding box); fill parent `.Absolute().Inset(0)` |
| Percentage offsets | `.LeftPercent(25)` / `.RightPercent(25)` relative to parent padding-box width; `.TopPercent(25)` / `.BottomPercent(25)` relative to height |
| Push trailing items aside | Place `ui.Spacer()` between items |
| Divider | `ui.Divider()` |
| Clipping / scrolling | `.OverflowHidden()`, `.OverflowYScroll()` (scroll containers require an ID) |

- Scrolling: `.OverflowYScroll()` (requires an ID). `.OnScroll(func(cx *ui.Cx, s ui.ScrollInfo) {...})` fires after offset, range, or viewport
  changes (`s.AtBottom()` reports whether the view is at the bottom, e.g., to show a "New messages" button); `.StickToBottom()` starts at the bottom and stays
  pinned as content grows (detaching on scroll up and re-attaching when scrolled back down). `v.log.ScrollTo(cx, y, ui.ScrollOptions{})` scrolls to a logical offset,
  and `float32(math.Inf(1))` scrolls to the bottom. A focused scroll container (`.Focusable()`) responds to arrow keys, PageUp/PageDown, and Home/End.
  Rapid key presses accumulate steps onto the current target; when Reduced Motion is active, scrolling snaps immediately. `.ColumnReverse()` scroll
  containers start at the end and scroll content upward (matching CSS). For long lists use `ui.List` (virtualized); for variable row heights use `.EstimatedRowHeight(h)` (Section 6).
- The root view's root element fills the window automatically, so `.Width/.Height` on the root element have no effect; wrap it in an inner element when fixed size is needed.
- As in CSS, elements with fixed `.Width()` can still shrink when an enclosing row overflows; add `.Shrink(0)` to prevent shrinking
  (buttons do not shrink by default).
- Scroll containers and `List`s with `Grow` automatically use `flex-basis: 0` so they fill remaining space and scroll.
- Baseline alignment (`ui.Baseline`): when a container sets `.AlignItems(ui.Baseline)` or a child sets `.AlignSelf(ui.Baseline)`, items on the same flex or grid line align by first-line text baseline:
  - Plain `Text` and `Rich` use the first line (taking the baseline of the largest font size on that line when mixed); `Text("")` keeps a supporting line baseline so toggling empty/non-empty text does not jump vertically;
  - Single-line `TextField` uses its vertically centered line baseline inside the field box;
  - Multi-line `TextArea` and `Editor` use line 0's first-line baseline at the unscrolled content-box top, without jumping as inner content scrolls or grows;
  - Icons, images, canvases, and text-free boxes have no text baseline and synthesize a baseline from their border-box bottom edge per CSS rules.

### Grid Layout (CSS Grid)

Use `ui.Grid(children...)` or `.Grid()` on a `Div` to enable 2D grid layout. `Row()`, `Column()`, `RowReverse()`, `ColumnReverse()`, and `Grid()` are mutually exclusive (last call wins). Container methods (`Grid`, `GridColumns`, `GridRows`, `GridColumnCount`, `GridAutoRows`, `GridAutoColumns`, `GridAutoFlow`, `JustifyItems`) are exposed only on `*DivElement` and `*Style`; item placement methods (`GridColumn`, `GridRow`, `GridColumnAuto`, `GridRowAuto`, `GridColumnSpan`, `GridRowSpan`, `JustifySelf`) work on all elements (ignored outside grid containers).

```go
// Two-column form: label column shares max-content width, input column fills remaining space, same row aligns on first-line baseline
form := ui.Grid(
	ui.Text("Name"), nameField,
	ui.Text("Notes").AlignSelf(ui.Start), notesArea,
	ui.Row(cancel, save).Gap(8).GridColumn(1).JustifySelf(ui.End),
).GridColumns(ui.TrackMaxContent, ui.TrackFraction(1)).
	GapX(12).GapY(8).
	AlignItems(ui.Baseline)

// 3 equal-width columns (each minmax(0, 1fr), preventing overflow from widening columns)
equalCards := ui.Grid(items...).GridColumnCount(3).Gap(16)

// Responsive column count (auto-fill columns at least 160px wide based on container width)
responsiveCards := ui.Grid(items...).
	GridColumns(ui.TrackRepeatAutoFill(ui.TrackMinMax(ui.TrackFixed(160), ui.TrackFraction(1)))).
	GridAutoRows(ui.TrackFixed(96)).
	Gap(12)
```

| Capability | Usage & Notes |
| --- | --- |
| Explicit tracks | `.GridColumns(tracks...)`, `.GridRows(tracks...)`; calling with no args clears prior tracks |
| Equal columns | `.GridColumnCount(n)` equals `n × minmax(0, 1fr)`; note a standalone `ui.TrackFraction(1)` has `auto` min size and will not shrink narrower than content |
| Track types | `ui.TrackFixed(px)`, `ui.TrackPercent(0..100)`, `ui.TrackFraction(fr)`, `ui.TrackMinMax(min, max)`, `ui.TrackFitContent(px)`, `ui.TrackAuto`, `ui.TrackMinContent`, `ui.TrackMaxContent` |
| Repeated tracks | `ui.TrackRepeat(n, tracks...)`, `ui.TrackRepeatAutoFill(tracks...)`, `ui.TrackRepeatAutoFit(tracks...)` (auto-repeat tracks must contain a fixed or percent component, at most one per axis, and cannot mix with non-fixed tracks) |
| Implicit tracks | `.GridAutoRows(track)`, `.GridAutoColumns(track)` (defaults to `ui.TrackAuto`, rejects `TrackRepeat*`) |
| Auto-placement | `.GridAutoFlow(ui.GridAutoFlowRow / Column / RowDense / ColumnDense)`, defaults to sparse row-major placement |
| Item placement & spans | `.GridColumn(index)`, `.GridRow(index)` (0-based; `< 0` reports a frame build error; restore auto placement with `.GridColumnAuto()` / `.GridRowAuto()`); `.GridColumnSpan(n)`, `.GridRowSpan(n)` (`n >= 1`) |
| Alignment & gaps | `.JustifyItems(a)` / `.JustifySelf(a)` control inline axis (`Baseline` resolves as `Start`); `.AlignItems(a)` / `.AlignSelf(a)` control block axis; `.GapX()` / `.GapY()` set column and row gaps |

- **When to use what:** `ui.Grid` fits forms, dashboards, and small-to-medium card grids; for large homogeneous collections use virtualized `ui.GridView` (Section 6), and for tabular data with sortable headers use `ui.Table`.
- **Focus, screen readers, and RTL:** Tab order and screen-reader order always follow source declaration order. `GridAutoFlowRowDense` / `GridAutoFlowColumnDense` backfill earlier holes and alter visual order; keep sparse flow or declare items in reading order when visual and keyboard order must match. Under RTL, column `0` is on the right, spans extend leftward, and `Start`/`End` mirror automatically. When multiple items share a cell, later items paint on top and hit-test first.
- **Build-time validation:** Invalid tracks (negative values, `NaN`/infinity, invalid `TrackMinMax` kinds or matching units with `min > max`, `TrackRepeat*` on implicit tracks, empty or non-definite `auto-fill`/`auto-fit`, multiple auto-repeats or mixing with indefinite tracks on one axis, > `10000` explicit tracks) and invalid indices (`< 0` or `>= 10000`) / spans (`<= 0` or `> 10000`) produce explicit frame build errors.

### Layout Direction & Logical Edges

Prefer start/end edges in new code. System preferred languages determine the application's initial direction. Applications can update direction with their UI language, and individual windows can override it.
Setting `LayoutDirectionAutomatic` at any level restores inheritance. Headless windows can fix direction for testing via `HeadlessOptions.LayoutDirection`.

```go
app.SetLayoutDirection(ui.LayoutDirectionRightToLeft)
w := app.OpenWindow(ui.WindowOptions{LayoutDirection: ui.LayoutDirectionLeftToRight}, preview)
w.SetLayoutDirection(ui.LayoutDirectionAutomatic)
```

`Row` lays out from the start edge, so under RTL the first child sits on the right while declaration order and Tab order remain stable. `cx.LayoutDirection()` returns the inherited direction inside views and components, and the presented target's direction inside event handlers.
Subtrees can override direction, e.g. keeping left-to-right code inside an RTL panel. Padding, margin, borders, and logical corner radii (`RadiusTopStart`, `RadiusTopEnd`, `RadiusBottomStart`, `RadiusBottomEnd`) resolve against the element's own direction, while `InsetStart`/`InsetEnd` resolve against the containing block's direction.

```go
ui.Div().Row().PaddingStart(16).PaddingEnd(8).Child(
    ui.Text("الحالة").MarginEnd(6),
    ui.Text("id = 12").LayoutDirection(ui.LayoutDirectionLeftToRight),
)
ui.Div().Absolute().InsetStartPercent(10).InsetEnd(8).BorderStartWidth(2).BorderColor(ui.Black)
```

When both physical and logical properties are declared on the same side, the logical declaration wins, including explicit zero. State styles should override base values using the matching logical property, e.g.
`ui.Div().PaddingStart(12).HoverStyle(func(s *ui.Style) { s.PaddingStart(0) })`.
Use `PaddingLeft`/`PaddingRight` when integrating physical platform insets.

Ordinary horizontal scroll containers start at the logical start edge. Under RTL the origin is `X == 0`, and scrolling left produces negative offsets. Switching direction resets horizontal scroll to the origin while preserving vertical scroll; explicit reveal requests in the same frame follow the new layout direction.

```go
ui.Div().ID("items").Row().OverflowXScroll().
    Child(ui.Button("first", "الأول").Shrink(0), ui.Button("last", "الأخير").Shrink(0)).
    OnScroll(func(cx *ui.Cx, s ui.ScrollInfo) {
        // In RTL, MinX is the leftmost position and MaxX is zero.
        log.Print(s.MinX, s.X, s.MaxX)
    })
```

#### Control Key Bindings

| Control | LTR Left / Right | RTL Left / Right | Other Keys |
| --- | --- | --- | --- |
| Horizontal `Slider`, `RangeSlider` | Decrement / Increment | Increment / Decrement | Up increments, Down decrements; Home / End jump to slider min / max |
| Horizontal `Split` | Divider moves left / right | Divider moves left / right | First pane sits on the start side; vertical `Split` uses Up / Down |
| `Tabs`, single-select `Segmented`, `RadioGroup` | Previous / Next item | Next / Previous item | Follows wrap-around rules; `Tabs` Home/End select first/last, `RadioGroup` and single-select `Segmented` Up/Down select previous/next |
| Multi-select `Segmented` | Previous / Next segment (focus only) | Next / Previous segment (focus only) | Single Tab stop; Home/End jump to first/last enabled segment; Space/Enter toggle focused segment; integrates into co-axial `Toolbar` or roving group sequence, staying standalone when orthogonal |
| `MenuBar` titles | Move left / right | Move left / right | Moves across visually adjacent titles on screen |
| `Menu` submenus | Parent menu / Open submenu | Open submenu / Parent menu | Preserves key mapping when submenu flips sides; Up/Down move in item order |
| `Tree` | Collapse or parent / Expand or first child | Expand or first child / Collapse or parent | Up/Down move across visible rows |
| `Table` | Scroll −40 / +40 px horizontally | Scroll −40 / +40 px horizontally | RTL Left scrolls toward `MinX`; column resize handles sit on the end edge |
| `GridView` | Move to left / right cell | Move to left / right cell | Data column numbers and selection indices keep model order |
| Text inputs and `Editor` | Move caret visually left / right | Move caret visually left / right | Selection, deletion, and indexing follow logical text order. `Select` and `Combobox` Up/Down follow data order |
| `Switch` | — | — | Space / Enter toggle; thumb slides from off start side to on end side |

Numeric increment/decrement, expand, selection, and value updates follow each control's model semantics. Data indices and Tab focus order preserve declaration order.

#### Icons and Overlays

- Use `ui.IconChevronForward`, `ui.IconChevronBackward`, `ui.IconArrowForward`, and `ui.IconArrowBackward` for navigation and hierarchy cues. They point right/left in LTR and mirror automatically in RTL.
- Use `ui.IconChevronLeft`, `ui.IconChevronRight`, `ui.IconArrowLeft`, and `ui.IconArrowRight` for physical directions; they keep their literal orientation in both directions.
- These ordinary icons also mirror automatically in RTL: `ui.IconUndo`, `ui.IconRedo`, `ui.IconExternalLink`, `ui.IconSidebar`, `ui.IconSidebarEnd`, `ui.IconSend`, `ui.IconReply`, `ui.IconReplyAll`, `ui.IconForwardMessage`, `ui.IconList`, `ui.IconLogOut`, `ui.IconTextAlignStart`, and `ui.IconTextAlignEnd`. Other built-in icons (including `ui.IconHelp`, `ui.IconFile`, `ui.IconMessage`, `ui.IconBook`, `ui.IconRotateClockwise`, `ui.IconHistory`, volume, and media controls) do not auto-mirror.
- To opt a specific auto-mirrored icon out of RTL flipping, set `.LayoutDirection(ui.LayoutDirectionLeftToRight)` on the icon or an ancestor, e.g. `ui.Icon(ui.IconUndo).LayoutDirection(ui.LayoutDirectionLeftToRight)`; mirroring checks only the icon node's own resolved direction.
- To opt an individual icon into RTL mirroring, call `ui.Icon(name).MirrorInRightToLeft()`. Combining automatic and explicit mirroring flips only once. Mirroring occurs inside the icon box before explicit transforms.
- `ui.Anchored(child)` defaults to below the anchor aligned to its start edge. `Beside()` prefers the end side (right in LTR, left in RTL), trying the start side if space is insufficient.
- `Position(x, y)` specifies the top-left corner in window coordinates, flipping left of the point and clamping inside the window if needed.
  `AnchorRect(r)` uses a window-coordinate rectangle instead of the parent element's bounds, preferring below aligned to the start edge and flipping/clamping as needed. Built-in `ContextMenu` and `Table.RowContextMenu` align to the trigger point's start side, expanding leftward from the pointer in RTL.
- Declare an application overlay's opener with `Trigger(&ref)` and bind `Ref(&ref)` on the trigger element. Combined with `OnDismiss`, pressing the trigger again closes the overlay and consumes that activation, while clicking other elements responds normally. Overlays using `AnchorRect` or `Position` without `Trigger` will re-open after the double-click interval if their opening text is clicked again.
- For non-menu popups containing checkboxes, inputs, or form controls, use `ui.Popover(id)` (non-modal `RoleDialog`); set `Label` for screen readers (missing `OnDismiss` when triggered or empty ID reports via `OnError` while staying open). Anchors resolve in priority `AnchorRect` → bound visible `Trigger(&ref)` → declaring parent, defaulting below aligned to start edge; `Above()` places above, `Beside()` places on end side (auto-flipping when tight), `Gap(px)` sets spacing, and `FocusOnOpen(true)` focuses the first focusable descendant (or the container itself if none):

  ```go
  ui.Button("filter", "Filter").Ref(&p.filterRef).
      OnClick(func(cx *ui.Cx) { p.filterOpen = !p.filterOpen })
  if p.filterOpen {
      ui.Popover("filter-pop").Label("Filter options").
          Trigger(&p.filterRef).FocusOnOpen(true).Gap(6).
          OnDismiss(func(cx *ui.Cx) { p.filterOpen = false }).
          Content(ui.Column(
              ui.Checkbox("only-active", p.onlyActive).Text("Only active").
                  OnToggle(func(cx *ui.Cx, v bool) { p.onlyActive = v }),
          ).Gap(8))
  }
  ```
- Built-in `Tooltip` aligns to the anchor's start edge and keeps existing focus. Open layers re-layout on direction switches while preserving focus.
- `cx.Toast` stacks notifications in the window's bottom-end corner (bottom-right in LTR, bottom-left in RTL) matching the window's direction.

### Switching Layouts by Window Size

`cx.WindowSize()` returns the logical pixel size of the window content area. For `TitleBarOverlay` windows, this includes the title bar strip.
On X11 client-side decorations, border strokes lie inside the content edge, whereas system window frames lie outside.
Calling `cx.WindowSize()` in `Render` or component `Build` re-renders that view when width or height changes:

```go
func (v *Shell) Render(cx *ui.Cx) ui.Element {
	if cx.WindowSize().Width < 768 {
		return v.compactLayout(cx)
	}
	return v.wideLayout(cx)
}
```

- Breakpoints are defined by your application; the framework provides no media queries or preset breakpoint names.
- Reading `WindowSize` inside event handlers, `Handle.Update`, or `List` row callbacks returns the current size without registering a dependency.
- Read it in an outer layout view and wrap inner sections in `ui.Embed` so dragging the window re-renders only the outer layout and keeps un-invalidated child views cached.
- `WindowSize` tracks the whole window; to react to a pane or panel's own size, use `OnSizeChange` (next section).
- To query the current physical-to-logical scale factor (for example, for high-DPI asset selection or diagnostics), call `cx.WindowScale()` in `Render` or component `Build` (re-renders only readers when window scale changes), or `w.Scale()` outside reactive rendering without subscribing. Both return `1` when unavailable, detached, or closed (`cx.WindowScale()` also returns `1` on an application-level context without a window).

### Reacting to Element Size

`.OnSizeChange(func(cx *ui.Cx, s ui.Size) {...})` runs after layout and before painting: once when the element first appears, and again whenever its size changes.
`s` is the border-box size in logical pixels, rounded to physical pixels. Pure position changes do not trigger it; hiding passes zero. The element requires an ID.

```go
ui.Div().ID("graph").Grow(1).OnSizeChange(func(cx *ui.Cx, s ui.Size) {
	if !v.fitted && s.Width > 0 {
		v.zoom = min(s.Width/v.content.Width, s.Height/v.content.Height) // Fit content on first show
		v.fitted = true
	}
})
```

- If the callback mutates state, the current frame rebuilds before presentation so the first visible frame is already fitted without flicker; the owning view re-renders automatically without `cx.Notify()`.
- Rebuilds within a single frame are bounded; if size keeps changing (e.g. a callback alters the element's own size), the current frame presents and the callback runs after presentation so updates appear next frame.
- When multiple elements resize in one frame, callbacks run in document order.

### Observing Viewport Visibility

`.OnVisibilityChange(opts ui.VisibilityOptions, fn func(cx *ui.Cx, info ui.VisibilityInfo))` invokes `fn` asynchronously after frame commit when the element is first observed, when its `Visible` state flips, or when a previously visible element unmounts or removes its observer (closing the window stays silent). The element requires an explicit ID.

```go
ui.Div().ID("chart").Height(240).OnVisibilityChange(
	ui.VisibilityOptions{
		Threshold: 0.25,
		Margin:    ui.EdgeMargins{Bottom: 400}, // preload below the viewport
	},
	func(cx *ui.Cx, info ui.VisibilityInfo) {
		v.active = info.Visible
	},
)
```

- `EdgeMargins` uses signed logical pixels per edge and applies only to viewport clips (the window and scroll containers): positive values expand outward (matching Web `IntersectionObserver` `rootMargin`), and negative values shrink inward (shrinking to an empty rectangle reports not visible). Non-scrolling `OverflowHidden` clips are never expanded or shrunk by `Margin`, so content permanently clipped by a non-scrolling container stays hidden. Use `ui.UniformMargins(v)` to set all four edges to `v`.
- `VisibilityOptions.Threshold` must be in `[0, 1]`; zero triggers on any positive intersection (and on zero-area sentinels such as `Height(0)` touching the expanded viewport, edges inclusive, reporting `Visible: true, Ratio: 1`). All four `Margin` edges must be finite.
- `VisibilityInfo.Ratio` (in `[0, 1]`) is a snapshot at the moment of the notification, not a continuous stream per scroll frame. Steady-state scrolling without flipping `Visible` fires zero callbacks and allocates nothing (for up to 8 nested scroll containers).
- Multiple observers notified or unmounted in the same frame fire in document order. If an element keeps the same ID but replaces its owning view or slot, the previous observer receives a `Visible: false, Ratio: 0` cleanup before the new observer receives its initial report.
- Visibility is derived from layout bounds, scroll offsets, ancestor and window clips (with pinned table column clips applied), `ContentTransform`, and `Hidden`/collapsed state. `Opacity(0)` and pure repaint frames do not mark an element invisible.
- Passing `nil` clears only the visibility observer without affecting `OnSizeChange` on the same element. Both observers can coexist on one `Div`.

### Measuring Text Before Build

`cx.MeasureText(s, ui.TextStyle{Size, Bold, Mono})` returns the logical-pixel size required to render `s` with an equivalent `Text` element without wrapping (`"\n"` starts a new line; `Size` 0 uses the theme font size). Its width matches `Text` measurement identically so setting an element to that width prevents wrapping.
Useful when layout algorithms need label sizes upfront, such as graph edge labels:

```go
label := cx.MeasureText("12.5 ms", ui.TextStyle{Size: 11})
edges = append(edges, Edge{From: a, To: b, LabelWidth: label.Width + 4, LabelHeight: label.Height})
```

- Results depend on the window's scale factor (snapped to physical pixels). Reading it in `Render` or component `Build` re-renders that view when the scale factor changes.
- Glyph selection follows the app language (`App.SetLang`) and ignores per-element `.Lang`.
- An application-level context with no window measures at scale factor 1.
- Inside `Canvas` paint callbacks, use `Painter.MeasureText`, which returns the exact painted width without `Text` rounding margin.

### Placing a 24-Column Grid with Absolute Positioning

Percentage parameters range from `0` to `100` (`25` means one quarter). With fixed row heights, columns scale proportionally and rows use pixels.
Absolutely positioned children do not expand their parent, so determine container height from the bottommost panel and add padding inside each panel's outer box for gutters.

```go
const cols, rowH = 24, 30
bottom := 0
for _, p := range panels { // p has X, Y, W, H, and Content (ui.Element)
	bottom = max(bottom, p.Y+p.H)
}
grid := ui.Div().WidthFull().Height(float32(bottom * rowH)).Shrink(0)
for _, p := range panels {
	grid.Child(ui.Div().Absolute().
		LeftPercent(100 * float32(p.X) / cols).WidthPercent(100 * float32(p.W) / cols).
		Top(float32(p.Y * rowH)).Height(float32(p.H * rowH)).
		Column().Padding(4).Child(p.Content))
}
```

## 4. Styling

`.Background(c)`, `.Border(1, c)`, `.Radius(8)` (or per-corner `.RadiusTopLeft()` / `.RadiusTopRight()` / `.RadiusBottomRight()` / `.RadiusBottomLeft()` and RTL-mirroring logical corners `.RadiusTopStart()` / `.RadiusTopEnd()` / `.RadiusBottomStart()` / `.RadiusBottomEnd()`; oversized radii scale proportionally per CSS rules, `+Inf` produces a circle or pill, logical overrides physical per corner, and background, border, shadow, image, focus ring, and pointer hit-testing all follow the rounded contour), `.Opacity(0.5)`, `.TextColor(c)`, `.FontSize(14)`,
`.Bold()` / `.FontWeight(ui.Semibold)`, `.Mono()`, `.TextAlign(ui.Center)`, `.LineHeight(1.4)`,
`.Cursor(ui.CursorPointer)`, `.Transition(150 * time.Millisecond)` (interpolates background/border/text colors and opacity; see "Animations" below for more).
Other cursors include `CursorText`, `CursorResizeEW`/`CursorResizeNS` (splitters), and `CursorGrab`/`CursorGrabbing` (panning).
Cursors also work inside state styles and take effect immediately on press: e.g. `.Cursor(ui.CursorGrab).ActiveStyle(func(s *ui.Style) { s.Cursor(ui.CursorGrabbing) })`.
X11's cursor font lacks grab hands and displays a pointing hand and four-way arrows instead.

Colors: `ui.RGB(0x2f6fde)`, `ui.RGBA(0x000000, 0.4)`, `ui.Hex("#2f6fde")`. Theme tokens include foreground/surface tokens `cx.Theme().Accent / Surface / Border / Text / TextMuted / Danger / Success / Warning / Scrim / Knob`, solid fill roles `AccentFill / DangerFill / DangerHover / DangerActive / DangerText / SuccessFill / WarningFill`, and corner radius steps `RadiusSmall / Radius / RadiusLarge / RadiusExtraLarge` (all foreground/fill pairings in `LightTheme()` and `DarkTheme()` meet WCAG 2.2 ≥ 4.5:1 contrast). Switching themes:
globally via `cx.App().SetTheme(ui.DarkTheme())`, or locally on a subtree via `ui.WithTheme(theme, func(cx *ui.Cx) ui.Element { ... })` (`theme == nil` inherits the outer theme; supports nested zero- or single-root containers with innermost winning, and cannot return `ForEach` directly; crossing the boundary resets the five inherited text baselines—color, size, family, weight, and line height—and switches built-in controls, scrollbars, focus rings, and popups inside or anchored to the scope; copy `ui.LightTheme()` or `ui.DarkTheme()` for custom themes, and if legacy struct literals omit new fill or `Danger*` tokens, both `SetTheme` and `WithTheme` automatically fall back via `AccentFill→Accent`, `DangerFill→Danger`, `DangerHover/Active→DangerFill`, `DangerText→AccentText` or white, `SuccessFill→Success`, and `WarningFill→Warning`).

State styles (using the same setter methods on `*ui.Style`):

```go
ui.Div().ID("card").Background(th.Surface).
	HoverStyle(func(s *ui.Style) { s.Background(th.SurfaceHover) }).
	ActiveStyle(func(s *ui.Style) { s.Background(th.SurfaceActive) }).
	FocusStyle(func(s *ui.Style) { s.BorderColor(th.Accent) })
```

State style closures may read only the `*ui.Style` parameter and immutable values captured at creation (such as theme colors above)—never view fields, `Value`, or mutable data, and with no side effects.
The framework may invoke them at any frame and arbitrary frequency: when hover or press changes, views do not re-`Render`, and the framework re-evaluates styles for the active state.
Put data-driven styles in `Render` or use bindings (such as `BackgroundFrom`). State styles changing only colors, cursor, or underline neither rebuild views nor trigger layout; changes to sizes, margins, or other layout properties rebuild the owning view.

Text styles inherit down the tree (color, font size, weight, monospace, alignment, line height).

State styles on `ui.Text` require an ID and are ignored without one. Changes on `Text` take effect immediately without `Transition`.
Text underlines use `.Underline(ui.UnderlineSolid)` (plus `UnderlineDotted`, `UnderlineDashed`, and `UnderlineWavy`), drawn beneath actual glyphs per line excluding ellipsis, and do not inherit.
Inside `HoverStyle` they repaint without relayout, e.g. for clickable values:
`ui.Text(v).ID("value").Selectable().HoverStyle(func(s *ui.Style) { s.Underline(ui.UnderlineDashed) })`.
Per-span underlines and link underlines in `Rich` take precedence.

### Reusing Styles

ambi provides no catch-all `.Apply(func(*ui.Style))` escape hatch, Tailwind numeric scales, or abbreviated `ShadowSm/Md/Lg` presets: layout and visual properties use explicit typed setters, while palettes, radii, and timing tokens live on `*ui.Theme` and value types (such as `ui.BoxShadow`). Three idiomatic Go patterns cover shared styling across views and controls:

1. **Plain Go constructor functions (preferred):** Encapsulate recurring container chrome and child slots in a regular function for static type checking and incremental reuse:

```go
func inboxCard(th *ui.Theme, children ...ui.Element) *ui.DivElement {
	return ui.Div().Column().Gap(8).Padding(16).
		Background(th.Surface).Border(1, th.Border).Radius(th.Radius).
		Shadow(ui.BoxShadow{Offset: ui.Point{Y: 4}, Blur: 12, Color: ui.RGBA(0x000000, 0.16)}).
		Child(children...)
}
```

2. **Generic Go style helpers constrained by minimal method interfaces:** When sharing fluent setters across multiple element types (such as `*ui.DivElement` and `*ui.TextElement`), constrain the type parameter with a focused interface:

```go
type surfaceTarget[T any] interface {
	Background(ui.Color) T
	Border(float32, ui.Color) T
	Radius(float32) T
}

func cardSurface[T surfaceTarget[T]](el T, th *ui.Theme) T {
	return el.Background(th.Surface).Border(1, th.Border).Radius(th.Radius)
}
```

3. **Named state-style constructors:** Extract named helpers returning `func(*ui.Style)` for repeated hover, active, or focus overlays, capturing only immutable inputs (like `th *ui.Theme`) in accordance with the pure state-style rules above:

```go
func cardHoverStyle(th *ui.Theme) func(*ui.Style) {
	return func(s *ui.Style) {
		s.Background(th.SurfaceHover).BorderColor(th.Accent)
	}
}
```

### Animations

Animations are declarative: specify the target state and the framework handles interpolation without per-frame code.

```go
ui.Div().ID(card.ID).                    // Requires ID: animation state is keyed by element ID
	AnimateLayout().                     // Slide smoothly to new bounds on reorder/insert/delete/resize (FLIP)
	Enter(ui.Motion{Y: -8}).             // Fade and slide in from 8px above on appearance
	Exit(ui.Fade).                       // Fade out on removal or Hidden(true)
	Transition(250 * time.Millisecond).Ease(ui.Spring) // Explicit duration and curve
ui.Overlay("confirm").Enter(ui.Fade).Exit(ui.Fade) // Fade dialog in and out
```

- Curves: `ui.EaseOut` (default), `ui.EaseIn` (accelerating exit), `ui.EaseInOut` (across-screen movement), `ui.Linear`,
  `ui.Spring` (lightly underdamped spring whose response period is `Transition`'s duration; preserves velocity on mid-flight target changes, ideal for drags and frequent reorders).
  Custom curves: `ui.CubicBezier(x1, y1, x2, y2)` matches CSS `cubic-bezier()` (`x` clamped to `[0, 1]`, `y` may exceed `[0, 1]` for overshoot);
  `ui.SpringBounce(b)` creates a spring with bounce `b` (`0` = no overshoot, max `0.9`; `ui.Spring` is `SpringBounce(0.25)`).
  Curves are comparable values and can be stored in package variables.
- `Transition(d)` (taking a `time.Duration`, e.g. `200 * time.Millisecond`) sets the duration for color, opacity, scale, and rotation transitions as well as `AnimateLayout`, `Enter`, and `Exit`.
  The latter three default to `Theme.DurationMedium` (200 ms), and layout animations default to `EasingStandard` when `Ease` is omitted.
  Color, opacity, scale, and rotation transitions require a positive `Transition` to be set.
  Note the three-state orthogonal semantics versus `Timing{}` (see `ui.Style.Transition` and `ui.Timing` godoc): omitting `Transition` disables property transitions while keeping the 200 ms default for layout/enter/exit; passing `Transition(0)` (or negative, normalized to `0`) explicitly disables property transitions as well as layout/enter/exit animations that lack separate timing (zero timer, snap immediately); meanwhile a zero-valued `ui.Timing{}` in `EnterTiming`/`ExitTiming` falls back to default `DurationMedium` (200 ms) + `EaseOut` + zero delay, whereas `ui.Timing{}.Duration(0)` explicitly requests an instant 0 ms duration.
- Delay: `.Delay(d)` (`time.Duration`, negative normalized to `0`) delays the start of all animations on the element (colors, opacity, scale, rotation, `AnimateLayout`, `Enter`, `Exit`).
  Values hold at their current value during delay and re-delay from the current value if the target changes mid-wait. For staggered entrances, use `.Delay(time.Duration(i) * 20 * time.Millisecond)`.
  Un-transitioned style changes and changes suppressed by Reduced Motion apply immediately. Releasing a drag starts returning immediately. When placed inside state styles like `HoverStyle`,
  delay affects only transitions entering that state. Windows keep presenting at refresh rate during delays.
- Separate enter/exit timing: `.EnterTiming(ui.Timing{}.Duration(300 * time.Millisecond).Ease(ui.SpringBounce(0.3)))`,
  `.ExitTiming(ui.Timing{}.Duration(120 * time.Millisecond).Ease(ui.EaseIn))`. When set, they replace `Transition`, `Delay`, and `Ease` for that direction;
  omitted options default to `DurationMedium`, `EaseOut`, and zero delay respectively (call `.Duration(0)` for an explicit 0 ms snap).
- `Motion{Opacity, X, Y, Scale}` defines the starting point of an entrance or ending point of an exit: zero-value `ui.Fade` is fully transparent in place; `Motion{Y: 8}` fades and slides in from 8px below;
  `Motion{Opacity: 1, X: -24}` slides without fading; `Motion{Scale: 0.96}` fades and scales from 96% (both `0` and `1` mean no scaling).
- Scale and rotation: `.ScaleEffect(0.97)`, `.RotationEffect(math.Pi / 4)` (radians, clockwise), with origin `.EffectOrigin(x, y)`
  (fraction of border box, default `(0.5, 0.5)`, also applies to `Motion.Scale`). With `Transition`, they animate like colors, e.g. subtle press shrink:
  `.Transition(120 * time.Millisecond).ActiveStyle(func(s *ui.Style) { s.ScaleEffect(0.97) })`. They affect painting only; layout and hit-testing keep the original box;
  to transform hit-testing as well, use `ContentTransform` on an outer `Div`. `WebView` and platform text boxes cannot scale or rotate (build error).
- Opacity: `.Opacity(0.5)` composites the element and its entire subtree as a group by default so overlapping children do not bleed through each other; when a subtree contains only a single primitive or a few non-overlapping unrotated/unscaled primitives, the renderer multiplies primitive alpha directly without allocating an offscreen texture.
  Enter and exit fades likewise apply per group.
- Paint-only animation: layout, hit-testing, focus, the semantic tree, and Agents immediately see the final state. Sliding elements respond to clicks at their final bounds;
  `w.Click` and `w.Find` never wait for animations.
- Enter animations play only when appearing inside an already-visible container (nearest ID-bearing ancestor existed last frame): the first window frame, newly mounted panels,
  and rows scrolling into a `List` viewport do not play enter animations. On exit, elements immediately leave the semantic tree, hit-testing, and Tab order while the framework paints their final
  frame as a "ghost" finishing the exit animation (non-interactive, non-focusable, hidden from Agents); removing the container itself skips ghost painting.
- Re-appearing mid-exit with the same ID or `List` row key resumes seamlessly from the ghost's current opacity, offset, and scale, painting only the live element and restoring
  hit-testing, focus eligibility, and semantics in that frame.
- `List` rows: put `Enter`/`Exit`/`AnimateLayout` on the `Div` returned by the row builder (no ID required) to animate by row key:
  deleting a row fades it out while lower rows slide up (`examples/todo`). Toasts slide in and fade out by default, and slide when newer toasts push them upward.
- Reparenting: since IDs are paths, moving an element to another container changes its ID and makes `AnimateLayout` treat it as an exit plus a new enter.
  Use `.AnimateLayoutAs(key)` (window-unique key, e.g. `"card-42"`) to track across parents by key instead of ID: moving a Kanban card to another column slides it smoothly
  from its previous position on top of everything (unclipped by either column) with no exit/enter fade (`examples/kanban`).
- Drag-and-drop: draggable elements with `AnimateLayout` slide from their drag-preview position to their new slot on drop, or slide back on cancel.
- Size animations animate only the box itself (background, border, rounded clip); children render directly at final positions, and text does not reflow mid-animation.
- Invisible elements (scrolled offscreen, clipped, or `Hidden`) stop requesting frames; settled animations stop requesting frames; pure animation frames do not bump `semRev`,
  and Agent `wait {idle: true}` does not wait on animations.
- Cost: stationary animated elements do not defeat view reuse; layout-slide, enter, and exit frames repaint without re-running `Render`, `List` row builders,
  or layout. Frames with active color/opacity/scale/rotation transitions, `WebView`, active drags, or other UI mutations perform full builds.
  Static scaling draws scaled directly; animated scale/rotation and group opacity requiring offscreen compositing (overlapping sub-primitives, scale/rotation, non-uniform borders, or exceeding primitive limits) composite via an offscreen layer (one extra draw and composite per layer,
  so fading a complex full-window subtree allocates a window-sized layer, whereas leaf or non-overlapping `.Opacity` takes zero offscreen passes).
- Under Reduced Motion, macOS and iOS retain color and opacity transitions and fade enter/exit while snapping scale, rotation, layout slides, and drag returns immediately.
  Other platforms complete everything immediately. Spinners and indeterminate progress indicators keep animating. Applications can override the system setting with `cx.App().SetReducedMotionOverride(true)`
  (using platform behavior when enabled) and restore system tracking with `ClearReducedMotionOverride()`.
- Testing: use `HeadlessOptions{ManualClock: true}` + `w.Advance(d)` to step animations and `w.Animating()` to check frame requests;
  without manual clock, animations finish immediately so existing tests remain deterministic.

#### Built-in Control Motion

`LightTheme()` and `DarkTheme()` define `DurationFast`, `DurationMedium`, and `DurationSlow` as 120, 200, and 300 ms,
and `EasingStandard`, `EasingEnter`, and `EasingExit` as `EaseOut`, `EaseOut`, and `EaseIn`.
Copy a built-in theme, override desired fields, and apply with `App.SetTheme`. Zero or negative durations resolve to `0` (instant motion, disabling built-in animations at the theme level); only a `nil` theme falls back to `LightTheme()` defaults.
The zero value of a curve is `EaseOut`, so omitting `EasingExit` in a theme literal uses `EaseOut`.
Application elements can still snap immediately with `Transition(0)`.

`Switch` thumbs and `Tabs` indicators slide across state changes. Exiting ghosts of `Tooltip`, `Menu`, and `Select` never intercept clicks or focus,
and `Menu` / `Select` only fade on close. `Dialog` establishes its modal scope on its opening frame, sampling scrim fade-in and card entrance independently.
When keyboard focus moves, the new focus ring immediately renders at `Theme.Focus` strength while the old ring fades out. Layout, hit-testing, focus, and semantics use final boxes.
Reduced Motion on macOS and iOS keeps fades, track colors, and focus-ring transitions; Windows and X11 Reduced Motion completes these immediately.
Explore these interactions on Gallery's **Motion** page.

#### Animated Values

For values beyond style setters (progress, charts, custom painting, shake offsets), use `ui.Animated[T]`, where `T` is `float32`, `Point`, `Size`, `Color`, or `Rect`:

```go
type upload struct {
	progress ui.Animated[float32] // Zero value rests at 0
	shake    ui.Animated[float32]
	done     bool
}

func (u *upload) Render(cx *ui.Cx) ui.Element {
	bar := ui.Canvas(func(p *ui.Painter) {
		w, _ := p.Size()
		p.FillRect(0, 0, w*u.progress.Value(p), 8, ui.RGB(0x3b82f6)) // Read in Canvas: repaint-only
	}).Width(200).Height(8)
	return ui.Div().Column().Gap(8).Child(bar,
		ui.Button("start", "Upload").OnClick(func(cx *ui.Cx) {
			u.progress.AnimateTo(cx, 1, ui.Timing{}.Duration(time.Second).Ease(ui.EaseInOut)).
				OnSettled(func(cx *ui.Cx) { u.done = true })
		}),
		ui.Text("Wrong code").MarginLeft(u.shake.Value(cx))) // Read in Render: re-renders each frame while moving
}

// Shake: u.shake.Keyframes(cx, ui.Timing{}.Duration(450 * time.Millisecond), 0, -8, 8, -6, 6, 0)
```

- Animated values belong to the application (fields on a view struct or in `KeyedState`) and must be used on the UI thread only.
- `AnimateTo(cx, target, timing)` starts from the current value and preserves spring velocity; calling it with the same target is a no-op, making declarative calls in `Render` safe.
  `Keyframes(cx, timing, values...)` steps through each value evenly over `Duration`; `Loop` repeats from the start indefinitely.
  An omitted duration (`ui.Timing{}`) uses the current theme's `DurationMedium`, whereas `Timing{}.Duration(0)` (or negative) requests an explicit 0 ms (instant) duration; running animations keep the timing resolved when started.
  Under Reduced Motion, `AnimateTo` jumps to target, `Keyframes` jumps to the final value (`Animated[Color]` on macOS/iOS still transitions), and `Loop` holds at its first value.
  `Set(v)` jumps immediately to `v` and stops any animation (including `Loop`); `Target()` returns the latest target. `.Delay(d)` delays start (`Loop` delays only the first cycle).
- Read location determines cost: `Value(cx)` in `Render` re-renders the owning view every frame while moving (like `RequestAnimationFrame`);
  `Value(p)` inside `Canvas` repaints without `Render` or layout (like `Spinner`); reading in an event handler returns the value without requesting frames.
  Unrendered views or un-painted `Canvas` elements (hidden or scrolled offscreen) request no frames. Keep paint-only animations in `Canvas`,
  especially `Loop`, which otherwise drives continuous refresh-rate frames on visible views.
- `OnSettled(fn)` runs once on the UI thread after the most recent `AnimateTo` or `Keyframes` completes, treated as a mutation that re-renders the initiating view; it is timer-driven
  and runs even if the view became invisible. Calling it when already settled (e.g. completed immediately under Reduced Motion) schedules `fn` asynchronously rather than inline.
  If superseded by a new `AnimateTo`, `Keyframes`, `Loop`, or `Set`, `fn` does not run; calling `OnSettled` again before execution replaces the callback, and calling it after execution does nothing,
  so chaining `AnimateTo(...).OnSettled(...)` in `Render` never duplicates callbacks. Callbacks do not run after window close. Use `Loop` for repeating animations rather than re-triggering `AnimateTo` in `OnSettled`.

### Custom Per-Display-Beat Updates (`OnNextFrame`)

When advancing custom simulations aligned to display refresh (physics integration, inertial decay, video frame sampling) and presenting frames only when data actually changes, use `cx.Handle().OnNextFrame` (a one-shot cancelable callback that can also be scheduled or canceled from background goroutines holding `*ui.Handle`):

```go
h := cx.Handle()
var cancel func()
cancel = h.OnNextFrame(func(frameTime time.Time) {
	if !stepPhysics(frameTime) {
		return // If no Value or view state changes, that beat skips build, paint, and GPU submission
	}
	offset.Set(curOffset) // Updating a Value read exclusively by Canvas repaints with 0 Render / 0 layout
	if moving {
		cancel = h.OnNextFrame(...) // Re-arm one beat at a time; stopping returns directly to zero-wakeup idle
	}
})
```

- The callback receives the beat's monotonic visual sample timestamp `frameTime` (sharing the same frame clock as `Painter` and `Animated`) and runs before derived stabilization and paint decisions.
- Executes at most once, never running re-armed callbacks in the same beat; calling `cancel()` idempotently cancels a pending callback (if already executing, `cancel()` is non-blocking and lets that invocation finish).
- Automatically pauses or releases closures when the window is hidden, fully occluded, unmounted, or closed, without replaying missed beats upon becoming visible again.
- Prefer `ui.Animated[T]` for declarative endpoint interpolation, and `cx.RequestAnimationFrame()` only when forcing a full view re-render every frame.

## 5. Text

- `ui.Text(s)` wraps within the container's width by default.
- `.Truncate()`: single line with trailing `"…"`; `.MaxLines(2)`: at most two lines.
- Font families: `ui.FontFamilies("Inter", ui.FontSansSerif)` builds an ordered, comparable family list for reuse.
  `.FontFamily(f)` applies to the element and its subtree (inherited), `ui.Span(...).FontFamily(f)` applies to a single span, and `Theme.FontFamily` sets the default for windows and overlays.
  Each argument is a complete family name (case-insensitive; commas and quotes are literal parts of the name). Generic families are `ui.FontSansSerif`, `ui.FontSerif`,
  `ui.FontMonospace`, and `ui.FontSystemUI`; `.Mono()` is equivalent to `.FontFamily(ui.FontFamilies(ui.FontMonospace))` (last call wins).
  Missing family names are skipped; if no generic family is listed, missing characters fall back to `sans-serif`.
- Application fonts: `app.RegisterFont(data)` and `app.RegisterFontFS(fsys, "fonts/*.ttf")` return the registered family names to pass verbatim to `ui.FontFamilies`
  (e.g. `Acme, Inc.`). All windows relayout after registration; app fonts are used only when named explicitly.
- Long-word wrapping `.OverflowWrap(...)` (inherited). Default `ui.OverflowWrapNormal` wraps only at break opportunities such as spaces and overflows unbreakable long words.
  Use `ui.OverflowWrapBreakWord` for URLs or file paths in narrow containers so long words break inside lines:

  ```go
  ui.Text("/Users/me/Library/Application Support/ambi/settings.json").OverflowWrap(ui.OverflowWrapBreakWord)
  ```

  `ui.OverflowWrapAnywhere` also breaks long words, differing in min-content width: `Anywhere` uses the widest single grapheme after breaking, whereas `BreakWord` keeps the widest whole word.
  Thus inside a `TrackMinContent` grid column, `Anywhere` narrows to a single grapheme while `BreakWord` preserves whole-word width (`MaxLines` does not affect min-content width):

  ```go
  ui.Grid(ui.Text(url).OverflowWrap(ui.OverflowWrapBreakWord)).GridColumns(ui.TrackMinContent) // Column width = longest word
  ui.Grid(ui.Text(url).OverflowWrap(ui.OverflowWrapAnywhere)).GridColumns(ui.TrackMinContent)  // Column width = widest grapheme
  ```

  Wrapping columns in `TextArea`, `Editor`, and `Table` default to `Anywhere`; setting `TextArea` or `Editor` to `Normal` scrolls long lines horizontally.
- Semantic labels (for Agents, accessibility, and tests) always contain the full untruncated text.
- Chinese, Japanese, and Korean automatically fall back to system fonts.
- Language: shared Han characters have distinct glyph forms in Simplified Chinese, Traditional Chinese, Hong Kong Chinese, Japanese, and Korean; fonts and glyph variants follow the language tag. Defaults to the system's preferred languages;
  `app.SetLang("ja")` sets the app default, `.Lang("ko")` sets the element and its subtree (inherited, valid on any element), and
  `ui.Span("直角").Lang("ja")` sets a single span. Values are BCP 47 tags: `"zh-Hans"`, `"zh-Hant"`, `"zh-HK"`, `"ja"`, `"ko"`, `"en-US"`, etc.
  Set `Lang` only where content differs from the UI language.
- Rich text: `ui.Rich(ui.Span("Run "), ui.Span("go test").Mono(), ui.Span(" passed").Bold().TextColor(th.Accent))`.
  Spans support bold, italic (`.Italic()`, synthesizing oblique if the font lacks an italic face), monospace, color, underline, strikethrough, independent font size
  (`.FontSize(20)`: line height grows to the largest span while sharing a baseline), and inline decoration boxes
  (`.Background(c)`, `.Border(w, c)`, `.Radius(r)`, `.Padding(v)` / `.PaddingX(v)` / `.PaddingY(v)`,
  following CSS `slice` mode on line wraps or Bidi splits so `PaddingX` applies only at logical start/end and cut edges remain open, while `PaddingY` expands purely visually without altering default line height).
  Rich text wraps like regular text, is a `TextElement` (`Truncate`, `MaxLines`, `Selectable`, `ID` all work), and exposes plain text as its semantic label.
- Links: `ui.Span("Docs").Href("https://...")` opens external URLs via `cx.OpenURL` on activation by default (`file:` URLs are rejected; requires `ui.Mutate` when no custom action is set). For in-app navigation, attach `.Link(func(cx *ui.Cx) {...})` or `.LinkAction(OpenDoc.With(id))` (which take precedence over `.Href`; Agent capability follows the action, and `Link` requires `ui.Mutate` like `OnClick`). Links render in the accent color, underline on hover or keyboard focus, and use a pointer cursor; Tab focuses each link and Enter activates it. `Rich` containing links must have an ID: each link becomes a semantic child
  (role `link`, label set to link text) with full ID `<text ID>/link0`, `link1`, ... in appearance order, e.g.
  `w.Click("doc/p3/link0")` in tests. On selectable text, dragging from non-link text selects normally. Example: `examples/markdown`.
- `.Selectable()` (requires ID): supports pointer selection, `mod-c` copy, and `mod-a` select all; without an active selection, `mod-c` passes through to key bindings.
  Double-click selects a word, triple-click selects a paragraph (hard line including its newline), and dragging after double/triple-click extends by word or paragraph.
  `OnClick` can activate selectable text and receives the clicked line's window rectangle. Pointer clicks confirm after the double-click interval, whereas Enter, Space, and Agents fire immediately.
  Each window keeps at most one read-only text selection; unfocused selections paint with `Theme.SelectionInactive`, and starting selection elsewhere or pressing an input clears it.
  `cx.SelectedText(id)` reads the selected text for a full ID (e.g. for custom context menus), returning `""` if no visible read-only selection belongs to that ID.

## 6. Controls

```go
ui.Button("save", "Save").Primary().Action(Save)           // Or .OnClick(func(cx *ui.Cx){...})
ui.Button("del", "Delete").Destructive().OnClick(...)       // Solid danger fill (stays solid inside Toolbar too); combine .Subtle().Destructive() for lightweight red text
ui.Button("submit", "Submit").Loading(v.submitting)         // Loading state: 0-px jitter-free centered Spinner for text-only, replaces icon in place, preserves focus and semantic Busy, blocks clicks/shortcuts/Menu/hover flicker
ui.Button("add", "Add").Icon(ui.IconPlus)                   // Icon + text; icon-only: Button("del", "").Icon(ui.IconTrash).Label("Delete")
ui.Button("deploy", "Deploy").Content(ui.Row(ui.Icon(ui.IconFile), ui.Text("Deploy")).Gap(6))
// ↑ Display-only custom content (nil restores default icon/text; grows with MinHeight; interactive descendants fail the build and keep the old frame). Supply Label if content has no text; Menu chevron still depends on non-empty constructor text, and overflow Toolbar menus use constructor text or Label.
ui.Button("bold", "B").Label("Bold").Checked(v.bold).OnToggle(func(cx *ui.Cx, on bool) { v.bold = on })
// ↑ Toggle button: semantic button with checked (macOS AXCheckBox/AXToggle); Agents use toggle. Group independent toggles in
//   ui.Div().Role(ui.RoleGroup).Label("Format")
ui.Segmented("view", v.view).Label("View").
	Add(
		ui.Segment("edit", "Edit").Icon(ui.IconEdit).Tooltip("Edit mode"),
		ui.Segment("preview", "Preview").Icon(ui.IconEye).Tooltip("Preview mode"),
	).
	OnSelect(func(cx *ui.Cx, key string) { v.view = key })
// ↑ Single-select segmented control: semantics match RadioGroup (segments view/edit, view/preview are radios); Tab stops on selected item, arrow keys move and select; .Option(key, title) shorthand is also available

ui.Segmented("style", "").Label("Text style").
	SelectedKeys(v.styles).
	Add(
		ui.Segment("bold", "").Icon(ui.IconBold).Tooltip("Bold"),
		ui.Segment("italic", "").Icon(ui.IconItalic).Tooltip("Italic"),
		ui.Segment("underline", "").Icon(ui.IconUnderline).Tooltip("Underline").Disabled(true),
	).
	AllowEmpty(true).
	OnToggle(func(cx *ui.Cx, key string, selected bool) { v.toggleStyle(key, selected) })
// ↑ Multi-select segmented control: icon-only segments omit Text nodes and fall back to Tooltip for accessible name; group is RoleGroup + independent toggle RoleButton items; within one Tab stop, arrows/Home/End move focus only and Space/Enter toggle selection
ui.Checkbox("done", item.Done).Text("Done").OnToggle(func(cx *ui.Cx, v bool) { item.Done = v })
ui.Checkbox("wifi", v.wifi).Text("Wi-Fi").Switch().OnToggle(...)  // Switch appearance (role "switch")
ui.Checkbox("all", allDone).Mixed(someDone && !allDone).Text("All").OnToggle(...) // Indeterminate: draws dash, semantic mixed; clicking checks
ui.Checkbox("sync", v.sync).Text(longLabel).Wrap().OnToggle(...) // Label truncates to single line by default; Wrap() wraps to width, Wrap(2) caps at 2 lines + ellipsis
// ↑ When wrapped, indicator (checkbox, Switch track, radio circle) aligns to first-line vertical center; screen-reader label stays full text. Radio also has Wrap (ignored if Content is set)
ui.RadioGroup("size", v.size).Label("Size").
	OnSelect(func(cx *ui.Cx, size int) { v.size = size }). // Or .Action(SetSize) (*ui.ActionOf[T])
	Child(
		ui.Radio("small", 0).Text("Small"),
		ui.Radio("medium", 1).Text("Medium"),
		ui.Radio("large", 2).Text("Large"),
	) // Radio group (role radiogroup, vertical, Gap 8); group holds selected value, options declare their values; none checked if no value matches
// ↑ One Tab stop for the group: the selected item, or first enabled item if none selected. Arrow keys move and request selection (↑← previous, ↓→ next,
//   wrapping around and skipping disabled items); re-selecting the checked item does not dispatch. Radio outside a group, mismatched value types, duplicate values, or interface-typed T are build errors
//   (reported via OnError; frame builds normally with stray/mismatched radios unchecked and inactive, and duplicate values only allow the first item to check and receive focus)
ui.RadioGroup("theme", v.theme).Label("Theme").Row().Gap(12).
	OnSelect(func(cx *ui.Cx, theme ThemeMode) { v.theme = theme }).
	Child(ui.Radio("light", Light).Label("Light").Padding(12).Radius(10).Border(1, border).
		Content(ui.Column(preview, ui.Text("Light")).Gap(6)))
// ↑ Card-style radio: Content takes one element replacing circle and text; nil restores default. Screen readers see one radio; content must not contain input-accepting elements like buttons or fields,
//   nor attach OnWheel, OnPointerMove, OnPointerLeave, OnDragOver, or OnKeyDown
ui.Disclosure("details", "More details", v.open).
	OnToggle(func(cx *ui.Cx, open bool) { v.open = open }).
	Content(ui.Text("Hidden until expanded").ID("note"))
// ↑ Disclosure: header row (<id>/title, role button with expanded) responds to click, Enter/Space, and Agent expand / collapse.
//   Content is wrapped under <id>/content (child IDs <id>/content/<child ID>) and built only when expanded; pass nil to clear; Disabled(true) disables the whole subtree
ui.Toolbar("format").Label("Formatting").
	OverflowItems(ui.MenuItem{Title: "Customize…", Action: OpenCustomize}).
	Child(
		ui.ToolbarItem(ui.Button("new", "New").Icon(ui.IconPlus).OnClick(...)).Pin(),
		ui.Button("bold", "Bold").Checked(v.bold).OnToggle(...),
		ui.Divider(),
		ui.Spacer(),
		ui.ToolbarItem(
			ui.RadioGroup("mode", v.mode).Row().Label("View mode").OnSelect(...).
				Child(ui.Radio("list", 0).Text("List"), ui.Radio("grid", 1).Text("Grid")),
		).Priority(ui.ToolbarPriorityLow).Overflow(
			ui.MenuRadioGroup("mode", v.mode).
				Item(0, ui.MenuItem{ID: "list", Title: "List"}).
				Item(1, ui.MenuItem{ID: "grid", Title: "Grid"}).
				OnSelect(...),
		),
	)
// ↑ Toolbar (role toolbar, non-empty ID required): horizontal by default (.Vertical() switches to vertical); inner Buttons default to subtle borderless chrome (.Primary()
//   or explicit Background/Border overrides; Button.Subtle() is also available outside toolbars). Tab stops once at the current active item, arrows / Home / End
//   rove within the bar (auto-mirrored in RTL). When tight on space, lower-priority or trailing Buttons/Dividers automatically spill into a trailing overflow menu ("<id>/overflow"),
//   migrating focus to a surviving item or the overflow button; pin or prioritize items via ToolbarItem.Pin()/.Priority(), and supply equivalent menu items for composite controls via .Overflow(...).
//   Set .OverflowMode(ui.ToolbarOverflowNone) to scroll or wrap manually
ui.Slider("vol", v.volume, 0, 100).Step(1).OnChange(func(cx *ui.Cx, x float32) { v.volume = x })
ui.Slider("zoom", v.zoom, 1, 8).Vertical().Height(160).
	OnChange(func(cx *ui.Cx, x float32) { v.zoom = x }).OnChangeEnd(func(cx *ui.Cx, x float32) { v.save() })
// ↑ Vertical: minimum is at the bottom. OnChangeEnd fires on pointer release, every key step, Agent set_value, and screen-reader increment/decrement (even if value didn't change),
//   ideal for saves or queries you shouldn't run on every OnChange. Semantic node exposes min/max; VoiceOver can increment/decrement (matching arrow keys)
ui.RangeSlider("price", v.low, v.high, 0, 1000).Step(10).Label("Price").
	OnChange(func(cx *ui.Cx, start, end float32) { v.low, v.high = start, end })
// ↑ Range slider: two thumbs (price/start, price/end), each an independent slider; thumbs may coincide without crossing, each handles keys and Agent set_value;
//   pressing the track drags the nearest thumb. Default labels "Price start"/"Price end" can be replaced via .ThumbLabels. Also supports Vertical and OnChangeEnd
ui.TextField("name", v.name).Placeholder("Name").
	OnChange(func(cx *ui.Cx, s string) { v.name = s }).OnSubmit(func(cx *ui.Cx) {...})
ui.TextField("secret", "").Bind(&v.secret).Secure().Label("Secret key") // Password field (or use Bind for two-way *ui.Value[string] binding)
ui.TextField("path", v.path).ReadOnly(true)                             // Read-only: focusable, selectable, copyable, non-editable, no IME, keeps normal appearance
ui.NumberField("port", v.port).Min(1).Max(65535).Label("Port").OnChange(func(cx *ui.Cx, x float64) { v.port = x })
ui.NumberField("ratio", v.ratio).Step(0.1).Precision(1).Max(1).OnChange(...)
// ↑ Number field (role spinbutton, min/max exposed): free-form text editing parsed on Enter, blur, or step ('.' decimal separator;
//   reverts if non-numeric; clamps to bounds; rounds only if Precision is set). ↑/↓ steps by 1, PageUp/PageDown by 10, Home/End to min/max
//   (or move caret if unset). Stepper buttons on the right are excluded from Tab order and semantic tree (matching browsers) and hidden when ReadOnly. Self-drawn on all platforms.
//   Agent set_value takes numeric text (clamped to range; non-numeric returns bad_request); screen-reader increment/decrement steps the value
ui.Calendar("booking", v.date).Label("Booking date").
	Min(v.firstBookingDate).Max(v.lastBookingDate).
	OnChange(func(cx *ui.Cx, date ui.Date) { v.date = date })
// ↑ Gregorian calendar. After Tab enters the date grid, arrows move focus and Enter, Space, or click commits a date.
//   PageUp/PageDown change months, Shift+PageUp/PageDown change years, Home/End move to start/end of the week.
//   When neither Min nor Max is set, the year picker defaults to 1900–2100. When only one bound is set, the open side
//   defaults to 1900 or 2100 (or extends 100 years past the given bound to prevent inverted ranges) and includes the active
//   value, anchor, focused date, and displayed year without crossing the explicit bound. Setting both Min and Max uses them verbatim.
ui.Field("Booking date", ui.DateField("booking-date", v.date).
	Min(v.firstBookingDate).Max(v.lastBookingDate).
	OnChange(func(cx *ui.Cx, date ui.Date) { v.date = date }))
ui.Field("Booking time", ui.TimeField("booking-time", v.clock).ShowSeconds(true).
	OnChange(func(cx *ui.Cx, clock ui.TimeOfDay) { v.clock = clock }))
// ↑ Segmented date/time inputs. Tab or Left/Right switches segments; Up/Down cycles within a segment. Calendar button or Alt+↓ opens the popup calendar; Esc closes keeping draft.
//   Supports pasting ISO dates/times or localized numeric formats. Partial input keeps the draft and marks invalid on blur.
//   Clearing all segments or completing a valid value fires OnChange. Times default to minutes (editing clears seconds to 0 unless ShowSeconds).
//   Agent set_value accepts YYYY-MM-DD, HH:MM (HH:MM:SS when ShowSeconds), or "".
ui.RangeCalendar("trip", v.dates).Months(2).MinSpan(2).MaxSpan(14).
	Unavailable(func(d ui.Date) bool { return d.Weekday() == time.Sunday }).
	OnChange(func(cx *ui.Cx, r ui.DateRange) { v.dates = r })
ui.Field("Travel dates", ui.DateRangeField("trip-range", v.dates).Clearable(true).
	Presets(ui.DateRangePreset{Label: "Next 3 days", Range: v.nextThreeDays()}).
	OnChange(func(cx *ui.Cx, r ui.DateRange) { v.dates = r }))
// ↑ Date range calendar & field: DateRangeOf(start, end) normalizes reversed endpoints automatically (with Contains/Days/ParseDateRange).
//   RangeCalendar shows two months by default and adapts down to one month in narrow containers/popups via layout callback; supports two-step click selection, hover preview,
//   contiguous ranges or AllowNonContiguous, MinSpan/MaxSpan, cross-month arrow navigation, two-stage Escape (cancels half-selected anchor first, then closes popup), and RTL mirroring.
//   Optional UnavailableRange(func(ui.DateRange) bool) validates whole ranges in O(1) (1 call for clear spans; binary search locates the nearest blocking date on hover in at most 22 bisection probes across 0001–9999).
//   When only per-day Unavailable is set with AllowNonContiguous false and no MaxSpan, contiguous scanning is capped at 400 years (146,097 days); wider spans are rejected as invalid—use MaxSpan, UnavailableRange, or AllowNonContiguous(true) instead.
//   DateRangeField reuses segmented editing (supports pasting YYYY-MM-DD/YYYY-MM-DD), Clearable button, Presets, and Popover;
//   semantic role is RoleDateRangeField, and Agent set_value accepts "YYYY-MM-DD/YYYY-MM-DD" or "".
ui.ColorPicker("accent-picker", v.accent).Alpha(true).
	Swatches(ui.ColorSwatch{Color: ui.RGB(0x2563eb), Label: "Blue"}).
	OnChange(func(cx *ui.Cx, c ui.Color) { v.accent = c }).
	OnChangeEnd(func(cx *ui.Cx, c ui.Color) { v.saveAccent(c) })
ui.Field("Accent", ui.ColorField("accent", v.accent).Alpha(true).
	Unset(v.accentUnset).Placeholder("Automatic").
	OnChange(func(cx *ui.Cx, c ui.Color) { v.accent, v.accentUnset = c, false }).
	OnClear(func(cx *ui.Cx) { v.accentUnset = true }))
// ↑ Color picker & field: ColorPicker provides a 2D SV plane (2D arrows with Shift large steps; S stays left-to-right under RTL;
//   preserves Hue when dragging into or clicking pure black/white), Hue bar, optional checkerboard Alpha bar (Alpha(false) default), old/new preview,
//   Hex/RGB/HSL/HSV input modes, and preset swatches; helpers include Color.HSV/HSL/HexString/HexAlphaString and ui.HSV/HSVA/HSL/HSLA.
//   ColorField reuses Popover (Alt+↓ or click toggle, Esc closes restoring focus), supports Compact(true) swatch mode and Unset/Placeholder/OnClear
//   to distinguish unset from transparent black; semantic role is RoleColorWell (AccessKit ColorWell), Agent set_value accepts #RGB/#RRGGBB/#RRGGBBAA or "".
ui.Combobox("city", v.city, v.matches()).Placeholder("City").
	OnChange(func(cx *ui.Cx, s string) { v.city = s; v.search(s) }).OnSelect(func(cx *ui.Cx, i int) { ... })
// ↑ Autocomplete combobox: suggestions are computed by the app for current text (filtered in Render or fetched via Task). Focusing does not pop up; typing or ↓ shows non-empty suggestions
//   (city/suggestions, role list; items city/suggestions/0..., role row) with matched ranges bolded. ↑/↓/PageUp/PageDown highlight,
//   Enter or click fills the text (OnChange then OnSelect, keeping focus); with no highlight, Enter submits (OnSubmit). Esc closes only the list,
//   or blurs when already closed without clearing text. Arbitrary text not in suggestions is valid. Semantics: editable combobox (macOS AXComboBox),
//   value is text, options are suggestions; Agent set_value accepts any text and also calls OnSelect if matching an option
ui.Field("Email", ui.TextField("email", v.email).Placeholder("name@example.com").
	OnChange(func(cx *ui.Cx, s string) { v.email = s })).
	Required().Description("Used for sign-in").Error(v.emailError)
// ↑ Form field wrapper: label above, description or error (error replaces description in red when non-empty) below, red * after label when Required. Works around any single control
//   (TextField, TextArea, Select, Slider, Checkbox, RadioGroup...). Does not add its own semantic node; merges into the control node (label becomes name if control has none,
//   Checkbox/Radio/Button text still takes priority; description carries active description/error, plus required and invalid).
//   Clicking label focuses the control (selected item for RadioGroup). No built-in validation: app checks and sets Error. Field has no ID and takes no Ref
ui.SectionHeader("Profile")                                  // Section header for forms/content: TextMuted, bold, default font size, top spacing matching Field groups (.MarginTop(0) on first group), role heading
ui.Div().ID("cloud").Private().Child(...)                    // Text in subtree hidden from non-Sensitive Agents
ui.List("rows", ui.Slice(items, keyOf), func(cx *ui.Cx, it Item, i int) ui.Element {...}).RowHeight(28).Grow(1)
ui.List(...).Selected(v.sel).OnSelect(func(cx *ui.Cx, i int) { v.sel = i }).OnActivate(func(cx *ui.Cx, i int) { v.open(i) }).
	Typeahead(func(it Item) string { return it.Name })    // Typing letters jumps to next matching row (Section 8, "Typeahead")
// ↑ Selectable list: click/arrows/PageUp/PageDown/Home/End select and scroll into view; Enter/double-click activate; built-in hover and selection highlight
//   (do not add hover backgrounds on row content); Shift-F10 opens context menu on selected row; Agent activate (interact capability) selects the row.
//   List also accepts .Role(ui.RoleTree), .Label, .OnKeyDown (runs before built-in keys), .OnContextMenu.
//   With OnActivate alone (no OnSelect), Tab enters the list, arrows or click move current row (focus ring only), and Enter or double-click opens it.
//   When focus is on an inner button or clickable selectable text, Enter triggers that control instead of activating the row.
ui.List("messages", ui.Slice(msgs, keyOf), func(cx *ui.Cx, m Msg, i int) ui.Element {...}).
	EstimatedRowHeight(72).StickToBottom().OnScroll(fn).Focusable().Grow(1)
// ↑ Variable row heights (chat messages, feeds, wrapped logs): each row takes its content height, measured at build time and cached by row key (surviving inserts/reorders),
//   remeasured when list width changes; unmeasured rows use the estimate. When rows above are measured or grow, the first visible row stays anchored; at the bottom it stays pinned.
//   Still builds only rows near the viewport. Use RowHeight for uniform rows (no measurement, faster). Focusable allows scrolling non-selectable lists with keys.
//   List Padding is included in scroll range (first/last rows scroll to reveal padding); .ColumnReverse() anchors row 0 at the bottom and grows upward
//   (matching ColumnReverse Div, scrolling negative from 0), and arrow keys move selection visually.
ui.List("files", model, row).Selection(&v.sel).OnSelectionChange(func(cx *ui.Cx) { v.sync() })  // v.sel is ui.Selection
// ↑ Multi-selection: tracked by row key (surviving inserts/removals/reorders); control updates v.sel directly while app reads Has/Keys and mutates via
//   Set/Add/Remove/Clear. Click selects single row, Cmd/Ctrl-click toggles one row, Shift-click selects range from anchor; arrows select destination row,
//   Shift extends range, Space toggles keyboard row (Cmd/Ctrl+A selects all); on Windows and Linux, Ctrl+arrows move without changing selection (unsupported on macOS,
//   matching AppKit). Focus ring draws on keyboard row; Enter activates it; Shift-F10 opens its menu. Semantics: list multiselectable + count,
//   row index; Agent uses interact capability to select / deselect rows (idempotent). Table and Tree also support Selection.
ui.List("logs", ui.Slice(rows, keyOf), func(cx *ui.Cx, r Row, i int) ui.Element {
	if r.Header {
		return ui.SectionHeader(r.Title).PaddingX(12).HeightFull().Row().AlignItems(ui.Center)
	}
	return rowContent(cx, r)
}).SectionHeaders(func(i int) bool { return rows[i].Header }).RowHeight(28)
// ↑ Section header rows: arrows, Home, End, page keys, and Typeahead skip header rows (page keys landing on a header continue in the same direction, reversing if none);
//   single selection, multi-selection, Shift ranges, and Select All exclude headers; clicking a header neither changes selection nor moves keyboard focus, and double-click skips OnActivate;
//   header rows have role heading (no index or selectable state), ordinary row index and list count count only ordinary rows, and Agent select / deselect on headers errors;
//   section header rows omit extra top margin so height matches RowHeight / EstimatedRowHeight; returning ui.SectionHeader strips redundant inner heading role and top margin automatically
ui.Tree("files", ui.TreeOf(roots, func(e *Entry) string { return e.ID }, func(e *Entry) []*Entry { return e.Children }),
	func(cx *ui.Cx, e *Entry) ui.Element { return ui.Text(e.Name) }).
	Expanded(func(key string) bool { return v.open[key] }).
	OnExpand(func(cx *ui.Cx, key string, open bool) { v.open[key] = open }).
	Selected(v.sel).OnSelect(func(cx *ui.Cx, key string) { v.sel = key }).Grow(1)
// ↑ Tree: expanded items reveal indented child rows below. Still virtualized: builds only rows near the viewport,
//   with row IDs <tree>/<key> (keys unique across tree). App holds expansion state (Expanded reads, OnExpand mutates); Children is called only for expanded items;
//   for lazy loading implement ui.TreeModel with HasChildren to draw disclosure arrows. Keys (WAI-ARIA tree): → expands or moves to first child,
//   ← collapses or moves to parent, * expands all siblings (or top-level items if no keyboard row yet); ↑/↓, Home/End, Page, Typeahead, and Enter match List.
//   Tree keys and Space / Cmd/Ctrl+A apply only when the tree itself holds focus, so inputs and buttons inside rows still receive them. Clicking the arrow toggles expansion.
//   Selection uses keys: Selected/OnSelect for single selection, Selection for multi-selection. Semantics: tree → treeitem (1-based level, expanded, index);
//   Agent uses interact capability for expand / collapse (idempotent) and select.
ui.AlertDialog("delete").Title("Delete 3 files?").Message("This action cannot be undone.").
	ConfirmAction("Delete", DeleteFiles).Destructive().Cancel("Cancel", nil).
	OnDismiss(func(cx *ui.Cx) { v.deleting = false })
ui.Dialog("unsaved").Title("Save changes before closing?").Message("Your draft has unsaved edits.").
	Confirm("Save", func(cx *ui.Cx) { v.save() }).
	Secondary("Don't Save", func(cx *ui.Cx) { v.discard() }).SecondaryDestructive().
	Cancel("Cancel", nil).DismissOnBackdrop(true).
	OnDismiss(func(cx *ui.Cx) { v.confirmClose = false })
// ↑ Dialogs: render anywhere while open (painted on top covering the entire window). Button IDs are <id>/confirm, <id>/secondary, <id>/cancel,
//   ordered per platform and mirrored in RTL: macOS/Linux place Secondary, Cancel, Confirm toward the logical end (Destructive uses solid danger fill on confirm; SecondaryDestructive with another button keeps subtle
//   danger foreground pushed to logical start); Windows places Confirm, Secondary, Cancel toward the logical end. Esc cancels (or calls OnDismiss if no cancel button),
//   Enter confirms (except when focus is on a button, clickable selectable text, TextArea, or confirm is disabled or Destructive); neither triggers Secondary.
//   Initial focus: first focusable content element, else confirm button, or cancel button when Destructive (Secondary never steals initial focus); closing restores prior focus.
//   OnDismiss fires on any button, Esc, or primary click on backdrop when DismissOnBackdrop(true) (kept open if ConfirmAction/SecondaryAction/CancelAction returns an error);
//   clicking backdrop does not close by default, and if Select/Menu/Popover is open inside the dialog, the first backdrop click closes only the inner popup.
//   SecondaryDisabled(bool) works regardless of chaining order with Secondary/SecondaryAction.
//   .Content(element) adds content below the message (combine multiple fields with ui.Column; pass nil to clear); IDs sit under <id>/body/ and scroll if tall.
//   Style setters apply to the dialog card (default width 400).
//   ui.Dialog matches AlertDialog except its role is dialog instead of alertdialog. Semantics: label is title, description is message, modal.
ui.Overlay("confirm").Child(card)                          // Custom modal layer: place last in root element; handle keys and buttons yourself
ui.Sheet("inspector").Edge(ui.SheetEdgeEnd).Modal(false). // Edge sheet on any side: Start/End/Bottom/Top, modal or non-modal
	Title("Inspector").Trigger(&v.trigRef).
	OnDismiss(func(cx *ui.Cx) { v.open = false }).
	Child(ui.Text("Details")).
	Footer(ui.Button("done", "Done").OnClick(func(cx *ui.Cx) { v.open = false }))
// ↑ Sheet: show via conditional rendering or .Open(open) / .Hidden(hidden). Defaults to Modal(true) (with scrim, focus trap, DismissOnBackdrop(true))
//   and SheetEdgeStart (left in LTR, right in RTL; End mirrors). .Size(px) / .MinSize(px) / .MaxSize(px) control slide-axis size (default 320 for Start/End,
//   360 for Bottom/Top), clamped to work area; close button ID is <id>/close (shown by default when Title is set, overridden by ShowCloseButton(bool)), and scrollable body appends via .Child(...) (skipping nils) under <id>/body/.
//   Non-modal Modal(false) defaults DismissOnBackdrop(false), joins non-modal Tab order right after Trigger (Esc returns focus to Trigger if still inside), and leaves main content interactive.
```

- **Interactive elements must have an ID** (first argument of controls; `.ID()` on `Div`). IDs are unique within the nearest ID-bearing ancestor,
  forming slash paths like `todo/items/42/done`. `List` scopes rows automatically by row key. Neither IDs nor List keys may contain `/`
  (for file paths, use numeric IDs or replace slashes in the key and pass real paths as action arguments).
- Double-click: `.OnDoubleClick(fn)` (called after the second click's `OnClick`); context menus: `.ContextMenu(items)` (see "Menus" below; returning an empty slice opens nothing);
  low-level `.OnContextMenu(fn)` gives raw position and is also invoked by Shift-F10 / Menu key and Agent `context_menu`. Trees: `.Role(ui.RoleTree)` and `.Role(ui.RoleTreeItem).Expanded(open)`.
- `TextField`, `TextArea`, `Editor`, `SearchField`, and `Combobox` use either a controlled string (`value string` + `OnChange`) or
  `.Bind(*ui.Value[string])` two-way binding (mutually exclusive: passing both a non-empty initial value and `Bind` is an error), writing back only committed text (not during IME composition);
  rejected updates automatically revert to pre-edit text while preserving caret, selection, and undo history. `Placeholder` acts as accessible name when `Label` is absent,
  otherwise as semantic `placeholder` (withheld from low-capability Agents when `Private`).
- `ReadOnly(true)` `TextField`/`TextArea` are self-drawn across all platforms; editing keys (delete, cut, paste, undo) do not modify text and pass through to
  `OnKeyDown` and shortcuts; semantic node exposes `read_only` without `set_value` (Agent `set_value` returns `bad_request`).
- Text fields are self-drawn across all platforms, integrating IME, screen readers, and password security through system protocols. Every field provides a built-in context menu
  (Cut, Copy, Paste, Select All, IDs `<field>/menu/cut`, `copy`, `paste`, `selectAll`) accessible via right-click, Shift-F10 / Menu key, and Agent `context_menu`;
  right-clicking an unfocused field focuses it first and positions the caret at the press point.
- `TextArea` and `Editor` scroll via mouse wheel, trackpad, and vertical scrollbar even when unfocused, chaining to outer scroll containers at bounds.
  `ReadOnly(true)` `TextArea` stays scrollable and selectable; `Disabled(true)` blocks user wheel/scrollbar input while programmatic `ScrollTo` still works.
  Scroll position is preserved and clamped when blurred or when bound text changes; editing, caret movement, and IME composition scroll the caret into view. PageUp/PageDown scroll by 90% of the viewport,
  scrolling only the viewport like Home/End on macOS (`Option-PageUp/PageDown` moves the caret) and moving the caret on other platforms; dragging selection past top/bottom edges auto-scrolls even when the pointer is stationary.
  To jump back to the top on document switches, call `cx.ScrollTo(id, 0, ui.ScrollOptions{})` (with full ID) or the field's `Ref`.
- For syntax highlighting or autocomplete (query bars, code snippets), use `ui.Editor`, which wraps multi-line text like `TextArea` and adds decorations and completion:

  ```go
  ui.Editor("query", v.query).Placeholder("level:error | SELECT …").MaxRows(6).SubmitOnEnter().
  	OnChange(func(cx *ui.Cx, s string) { v.query = s }).Action(RunQuery).
  	Decorations(colors).               // func(text string) []ui.Decoration, e.g. ui.Decorate(start, end).TextColor(c).Bold()
  	Complete(func(cx *ui.Cx, r *ui.CompletionRequest) {
  		from := wordStart(r.Text, r.Caret)
  		r.Show(matches(r.Text[from:r.Caret], from, r.Caret)) // []ui.Completion{Label, Detail, From, To, Insert, Retrigger, Info}
  		// Async candidates: r.Go(func(ctx context.Context) []ui.Completion {...}); new edits cancel ctx
  	})
  ```

  - Decorations affect display only (color, weight, italic, underline, strikethrough) without changing value, undo, or Agent output. Byte offsets must fall on UTF-8 character boundaries;
    ranges may overlap in any order, with later decorations winning per property. Tokenize and pick theme colors in your app (see `examples/query/cls.go`); the framework defines no built-in token classes or palettes.
  - Completions are requested on typing, deletion, focus, and Ctrl-Space (plus Option-Esc / F5 on macOS), not on paste, undo, or programmatic/Agent `set_value`.
    The popup opens without pre-selection: ↓/↑ highlight items, Enter accepts the highlighted item (or inserts newline/submits when none is highlighted), click accepts, and Esc closes the popup;
    moving the caret, blurring, or submitting also closes it. The framework neither filters nor sorts candidates; for fuzzy matching use `ui.FilterCompletions(query, items)`,
    which ranks prefix, word-initial (`gb` → `GROUP BY`), substring, and subsequence matches, preserves input order within tiers, and populates `Completion.Matched`.
  - `Completion.Matched` (`[]ui.TextRange` byte offsets in `Label`) highlights matched characters in accent color + Semibold by default (bold only on the selected row).
    To customize row layout (icons, two lines, custom match styling), provide `.CompletionRow` while keeping built-in selection, hover, click-to-accept, scrolling, and semantics:

    ```go
    ui.Editor("q", q).OnChange(func(cx *ui.Cx, s string) { q = s }).Complete(src).
    	CompletionRow(func(cx *ui.Cx, it ui.Completion, selected bool) ui.Element {
    		spans := ui.MatchedSpans(it.Label, it.Matched, func(s ui.TextSpan) ui.TextSpan { return s.Underline() })
    		return ui.Div().Row().Gap(8).
    			Child(ui.Rich(spans...).Mono().Truncate().Grow(1)).
    			Child(ui.Text(it.Detail).TextColor(cx.Theme().TextMuted))
    	})
    ```

  - `.OnKeyDown` runs after completion popup keys and before editor keys (e.g. pressing ↑ on the first line to browse query history using `cx.EditorSelection(id)`).
  - Semantics: completion list is `<editor ID>/completions` (role `list`), candidates are `.../completions/0`, `1`, ... (role `row`, highlighted item `selected`),
    activating via Agent accepts it; details pane is `<editor ID>/completion-info`. Full example: `examples/query`.
- Passwords and secrets use `.Secure()`: renders dots for every character (including IME composition), blocks copy/cut (allows paste), and enables
  Secure Keyboard Entry on macOS while focused (blocking other apps' key monitors and restricting input sources to Roman/Latin with dead keys), matching native password fields.
  Semantic node sets `Secure` to true and omits `Value` (for all Agents and accessibility); in tests, read the bound state (`Value[string]` / `OnChange` field) or `w.FieldText`. `TextArea` does not have `Secure`.
- `.Private()` (available on all elements): hides sensitive values (secret IDs, accounts) from non-Sensitive Agents (Section 10) while rendering normally in windows, accessibility, and headless tests.
- Checkboxes do not mutate state themselves; update your data in `OnToggle` or an action handler.
- Custom clickable element: `ui.Div().ID("x").OnClick(...)`; focusable: `.Focusable()`; semantic role/label: `.Role(ui.RoleButton).Label("...")`.
- Page landmarks (WAI-ARIA 1.2): attach `ui.RoleBanner`, `ui.RoleNavigation`, `ui.RoleMain`, `ui.RoleComplementary`,
  `ui.RoleContentInfo`, `ui.RoleRegion`, `ui.RoleForm`, or `ui.RoleSearch` to layout containers; they enter the semantic tree without needing an `ID` and do not concatenate descendant text
  (`RoleRegion` and `RoleForm` must also have a non-empty `.Label(...)` to expose as landmarks to screen readers, while Agent trees always keep the declared role):

  ```go
  ui.Div().Row().SizeFull().Child(
      ui.Div().Role(ui.RoleNavigation).Label("Sidebar").Width(220).Child(nav),
      ui.Div().Role(ui.RoleMain).Grow(1).Child(
          ui.Div().Role(ui.RoleSearch).Label("Filter").Child(searchField),
          ui.Div().Role(ui.RoleRegion).Label("Results").Child(results),
      ),
  )
  ```
- Document structure and heading levels:
  - **Document structure roles:** `ui.RoleDocument` (independent reading content boundary), `ui.RoleArticle` (self-contained composition), `ui.RoleParagraph` (paragraph boundary), `ui.RoleBlockquote` (quoted block), and `ui.RoleListItem` (paired with `ui.RoleList` for static document lists). All five remain in the semantic tree whenever visible and unhidden without needing `.ID(...)`, and never flatten descendant text into a parent `Label`. Static `Div().Role(RoleList)` with `Div().Role(RoleListItem)` always retains ordinary list semantics even when list items contain buttons, links, or checkboxes (use `ui.List` with `RoleRow` for virtualized selectable lists rather than `RoleRow` on static lists).
  - **Thematic break:** `ui.Divider()` is purely visual by default (omitted from the semantic tree); use `ui.Divider().Role(ui.RoleSeparator)` to expose a semantic separator (non-focusable, no range value, no adjustment actions).
  - **Heading levels:** `ui.Div().HeadingLevel(1..6)` (also works with `SectionHeader("...").HeadingLevel(2)`) implies `RoleHeading` when `Role == RoleNone`; combining with an explicit non-heading role or passing `> 6` reports a build error (regardless of chaining order with `.Role(...)`), while `<= 0` clears the level and retracts the implied `RoleHeading` (keeping an explicit `.Role(ui.RoleHeading)`).

  ```go
  ui.Div().Role(ui.RoleArticle).Column().Gap(8).Child(
      ui.Div().HeadingLevel(1).Child(ui.Text("Release Notes")),
      ui.Div().Role(ui.RoleParagraph).Child(ui.Text("Summary paragraph.")),
      ui.Div().Role(ui.RoleBlockquote).Child(ui.Div().Role(ui.RoleParagraph).Child(ui.Text("Quoted block."))),
      ui.Divider().Role(ui.RoleSeparator),
      ui.Div().Role(ui.RoleList).Column().Gap(4).Child(
          ui.Div().Role(ui.RoleListItem).Child(ui.Text("First item")),
          ui.Div().Role(ui.RoleListItem).Child(ui.Text("Second item")),
      ),
  )
  ```
- Live regions and announcements:
  - **Declarative live regions:** On elements projected into the semantic tree (non-empty `Role` or explicit `ID`), `Live(ui.LiveOff / ui.LivePolite / ui.LiveAssertive)` controls politeness and `LiveAtomic(true)` controls atomic region announcements; explicit `.Live(ui.LiveOff)` overrides `RoleStatus`/`RoleAlert` defaults and blocks ancestor `live` inheritance. Passing `0` or `LiveAtomic(false)` clears the declaration.
  - **Imperative announcements:** Call `cx.Announce(message, politeness)` or `win.Announce(message, politeness)` (`LivePolite` / `LiveAssertive`) on the UI thread inside event/action handlers or `App.Post` callbacks; does not bump `semRev` or trigger rebuilds. Calling inside `Render` or component `Build` reports a build error; headless tests assert queued announcements via `Headless.Announcements()` and `Headless.ClearAnnouncements()`.

### Virtualized GridView

`GridView` displays uniformly sized collection items. The model provides stable keys, the grid packs columns to available inner width, and only visible rows plus adjacent pre-built rows are constructed. Resizing the window updates column count while cell IDs stay `<grid ID>/<key>`. The example below displays 1,000 color swatches with typeahead navigation and Shift+arrow cross-row range selection:

```go
package main

import (
	"fmt"
	"log"

	"github.com/linuxsong/ambi/ui"
)

type palette struct {
	names    []string
	selected ui.Selection
	grid     ui.Ref
}

func (p *palette) Render(cx *ui.Cx) ui.Element {
	name := func(s string) string { return s }
	grid := ui.GridView("colors", ui.Slice(p.names, name), func(cx *ui.Cx, s string, i int) ui.Element {
		return ui.Div().Column().Padding(4).Child(
			ui.Div().Height(32).Background(ui.RGB(uint32(i*7919)&0xffffff)), ui.Text(s))
	}).CellSize(110, 64).GapX(6).GapY(8).Grow(1).MinHeight(0).
		Label("Color samples").CellLabel(name).Typeahead(name).Selection(&p.selected).Ref(&p.grid)
	return ui.Div().ID("palette").Column().SizeFull().Padding(12).Gap(8).Child(grid,
		ui.Text(fmt.Sprintf("%d selected", p.selected.Len())),
		ui.Button("last", "Show last").OnClick(func(cx *ui.Cx) { p.grid.ScrollToIndex(cx, len(p.names)-1, ui.ScrollOptions{Smooth: true}) }),
		ui.Button("first", "Show first").OnClick(func(cx *ui.Cx) { cx.ScrollToIndex("palette/colors", 0, ui.ScrollOptions{}) }))
}

func main() {
	p := &palette{}
	for i := range 1000 {
		p.names = append(p.names, fmt.Sprintf("Sample %03d", i))
	}
	if err := ui.Run(ui.AppOptions{}, func(app *ui.App) {
		app.OpenWindow(ui.WindowOptions{Title: "Palette", Width: 600, Height: 420}, p)
	}); err != nil {
		log.Fatal(err)
	}
}
```

Use `Selected(i).OnSelect(...)` for single selection and `Selection` with `OnSelectionChange` for multi-selection. Arrow keys and typeahead single-select the target while Shift extends selection. F2 moves focus into a cell's inner controls, Tab cycles inside the cell, and Esc returns to the grid after inner controls handle it. With `OnActivate`, Enter opens the active item. Pass `ui.ScrollOptions{Smooth: true}` for animated scrolling (tracking the target cell's stable key across column reflows; snaps when Reduced Motion is on, and `OnSettled` fires upon arrival). Agent tree structure is `grid → row → gridcell`. The grid exposes total cell, row, and column counts, while constructed cells report zero-based model index and row/column coordinates.

### SearchField

`ui.SearchField("query", v.query)` takes a controlled string and calls `OnChange` on every edit (or bind two-way via `ui.SearchField("query", "").Bind(&v.query)`), letting the next `Render` filter local lists immediately. Enter triggers `OnSubmit`, reading the current query (submits even when empty).
Use `Field` for a visible label and `Placeholder` for query hints.

Applications provide completion items via `Suggestions`. Up/Down move highlight, and Enter, click, or touch writes the suggestion, triggers `OnChange`, and fires `OnSubmit`. Esc is handled by IME while composing, then sequentially closes suggestions, clears the query, and yields to outer handlers.
Both the clear button and Esc clearing are undoable and keep focus inside the field. When read-only, copying and submitting still work and Esc passes outward immediately.

The runnable example below filters tools asynchronously: type `go`, pause briefly, then press ↓ and Enter to accept and submit a match.

```go
package main

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/linuxsong/ambi/ui"
)

type searchPage struct {
	query, status string
	matches       []string
}

func (p *searchPage) Render(cx *ui.Cx) ui.Element {
	field := ui.SearchField("query", p.query).Placeholder("Tool name").
		Suggestions(p.matches).OnChange(p.changed).OnSubmit(func(cx *ui.Cx) {
		cx.CancelTask("lookup")
		p.status = fmt.Sprintf("Submitted %q", p.query)
	})
	return ui.Div().Column().Padding(16).Gap(8).
		Child(ui.Field("Find a tool", field), ui.Text(p.status))
}

func (p *searchPage) changed(cx *ui.Cx, query string) {
	p.query = query
	p.matches = nil
	if query == "" {
		cx.CancelTask("lookup")
		return
	}
	cx.Task("lookup", func(ctx context.Context) func(*ui.Cx) {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(200 * time.Millisecond):
		}
		prefix := strings.ToLower(query)
		var matches []string
		for _, name := range []string{"go", "gofmt", "gopls"} {
			if strings.HasPrefix(name, prefix) {
				matches = append(matches, name)
			}
		}
		return func(*ui.Cx) { p.matches = matches }
	})
}

func main() {
	if err := ui.Run(ui.AppOptions{}, func(app *ui.App) {
		app.OpenWindow(ui.WindowOptions{Title: "Tool search", Width: 360, Height: 240}, &searchPage{})
	}); err != nil {
		log.Fatal(err)
	}
}
```

Remote queries should keep both the debounce delay and network call inside the same `Cx.Task`. Replace the local loop with `client.Search(ctx, query)` and apply results or errors in the returned UI callback. New input cancels and replaces any task with the same key, and clearing or submitting cancels pending work so stale results never overwrite newer state. Because `OnChange` registers the task before returning, both debounce waiting and request execution count toward window busyness so Agent `wait {idle: true}` waits for completion (starting a plain timer outside `Cx.Task` can allow the window to report idle during the delay). Gallery's **Forms & inputs** page demonstrates both immediate filtering and debounced suggestion fields.

### Images, Shadows, Overlays

```go
avatar := ui.NewImage(img)                                   // Load once and retain
ui.Image(avatar).Size(48).Radius(24).Fit(ui.FitCover).Label("Ada") // Circular avatar; crops non-square photos cleanly
ui.Icon(ui.IconSearch).FontSize(16).TextColor(th.TextMuted)  // Built-in vector icon: sized by FontSize, tinted by TextColor; status icons include IconInfo / IconWarning / IconError / IconCheck
ui.Div().Background(th.Surface).Radius(10).Shadow(ui.BoxShadow{Offset: ui.Point{Y: 4}, Blur: 12, Color: ui.RGBA(0x000000, 0.16)}) // Card shadow (Shadow(ui.BoxShadow{}) clears explicitly)
ui.Div().Radius(12).OverflowHidden().Child(...)              // Rounded clip for children
ui.SelectStrings("size", []string{"S", "M", "L"}).SelectedKey(v.size).OnSelect(func(cx *ui.Cx, key, item string) { v.size = key }) // Semantic combobox with RoleListBox/RoleOption popup, expanded indicates open state
ui.Select("country", countryModel, func(c Country) string { return c.Name }).SelectedKey(v.country).Searchable().OnSelect(...) // Generic virtualized list: opens with a focused search box at top (country/search),
// filters options case-insensitively by substring (bolding matches, showing "No matches" if empty, hiding empty section headers); ↑/↓/Home/End/PageUp/PageDown highlight, Enter/Space/click select, Esc closes,
// Tab closes and advances focus; focus returns to the select afterward. Typing letters while closed still jumps directly without opening search.
// Popup option node IDs are opaque (never leaking logical keys or private values); Agent Node.Options lists at most 200 normal items (omitted beyond that, while set_value still matches exact key or label).
// OptionContent and ValueContent are display-only; accessible names and values continue to come from the label function.
ui.Button("help", "?").Tooltip("Shows help")                // Tooltip acts as semantic description when labeled, or name for icon-only controls
ui.Div().ID("swatch").Child(ui.Anchored(card).OnDismiss(func(cx *ui.Cx) { v.open = false })) // Custom overlay (use Menu components below for menus)
ui.Div().ID("split").Width(6).Cursor(ui.CursorResizeEW).OnDrag(func(cx *ui.Cx, e ui.DragEvent) { ... })
```

#### Built-in Vector Icons (126 Glyphs + 4 Directional Aliases)

Built-in icons derive from [Lucide](https://lucide.dev) 1.87.0 (ISC license, see `THIRD_PARTY_NOTICES.md`), generated into pixel-aligned pure-Go 24×24 vector geometry by `internal/gen/icongen` (zero font dependency). Size inherits `FontSize` and color inherits `TextColor`; `ui.Icon(source)`, `Button.Icon(source)`, and `Tab.Icon(source)` accept `IconSource`, unifying built-in `IconName` constants and custom vector icons. Icons without `Label` or `ID` are purely decorative and omitted from the semantic tree; add `.Label(...)` to icon-only buttons.

| Category | Icon Constants (`ui.Icon*`) |
| --- | --- |
| Navigation & Direction (17 + 4 aliases) | `IconChevronDown`, `IconChevronUp`, `IconChevronLeft`, `IconChevronRight`, `IconChevronForward`\*, `IconChevronBackward`\*, `IconChevronsLeft`, `IconChevronsRight`, `IconArrowLeft`, `IconArrowRight`, `IconArrowUp`, `IconArrowDown`, `IconArrowForward`\*, `IconArrowBackward`\*, `IconHome`, `IconExternalLink`\*, `IconMenu`, `IconMore`, `IconMoreVertical`, `IconGrip`, `IconSidebar`\* |
| Files & Editing (34) | `IconPlus`, `IconMinus`, `IconClose`, `IconCheck`, `IconSearch`, `IconTrash`, `IconEdit`, `IconFolder`, `IconFolderOpen`, `IconFile`, `IconCalendar`, `IconSave`, `IconCopy`, `IconCut`, `IconPaste`, `IconUndo`\*, `IconRedo`\*, `IconDownload`, `IconUpload`, `IconRefresh`, `IconFilter`, `IconSort`, `IconShare`, `IconLink`, `IconPaperclip`, `IconDocument`, `IconFolderAdd`, `IconPlusCircle`, `IconCloseCircle`, `IconPrint`, `IconImage`, `IconText`, `IconRotateClockwise`, `IconHistory` |
| UI & Status (33) | `IconInfo`, `IconWarning`, `IconError`, `IconCheckCircle`, `IconHelp`, `IconSettings`, `IconUser`, `IconBell`, `IconLock`, `IconUnlock`, `IconEye`, `IconEyeOff`, `IconStar`, `IconPin`, `IconBookmark`, `IconClock`, `IconZoomIn`, `IconZoomOut`, `IconMaximize`, `IconMinimize`, `IconBan`, `IconShield`, `IconSun`, `IconMoon`, `IconPalette`, `IconSliders`, `IconWrench`, `IconKeyboard`, `IconGlobe`, `IconLocation`, `IconMap`, `IconBook`, `IconShoppingCart` |
| Media & Text (21) | `IconPlay`, `IconPause`, `IconVolume`, `IconVolumeMute`, `IconBold`, `IconItalic`, `IconUnderline`, `IconCode`, `IconStop`, `IconSkipNext`, `IconSkipPrevious`, `IconFastForward`, `IconRewind`, `IconRepeat`, `IconShuffle`, `IconCamera`, `IconMicrophone`, `IconVideo`, `IconTextAlignStart`\*, `IconTextAlignCenter`, `IconTextAlignEnd`\* |
| Communication & People (16) | `IconMail`, `IconPhone`, `IconPhoneOff`, `IconSend`\*, `IconReply`\*, `IconReplyAll`\*, `IconForwardMessage`\*, `IconMessage`, `IconUsers`, `IconUserAdd`, `IconLogOut`\*, `IconEmoji`, `IconHeart`, `IconThumbsUp`, `IconThumbsDown`, `IconFlag` |
| Layout & Views (5) | `IconList`\*, `IconGridView`, `IconDashboard`, `IconSidebarEnd`\*, `IconPanelBottom` |

The 4 directional aliases `IconChevronForward`, `IconChevronBackward`, `IconArrowForward`, and `IconArrowBackward` draw `IconChevronRight`, `IconChevronLeft`, `IconArrowRight`, and `IconArrowLeft` respectively. The 17 starred constants (4 aliases plus 13 standard constants) auto-mirror under `LayoutDirectionRightToLeft`, while the rest do not; see [Icons and Overlays](#icons-and-overlays) for opt-out and per-instance mirroring. Full icon grid preview is in Gallery's **Icons** page.

#### Custom Vector Icons & Static SVG (`IconSource`)

Beyond built-in `IconName`, `ui.Icon(...)`, `Button.Icon(...)`, and `Tab.Icon(...)` also accept `SVGIcon` and `PathIcon` implementations of the sealed comparable interface `IconSource`, which compare cleanly inside `ui.Memo`. Passing `nil`, `IconName(0)`, `SVGIcon{}`, or `PathIcon{}` clears the icon:

```go
//go:embed assets/icons
var iconAssets embed.FS

var (
	resIcon  = ui.IconFromSVGResource(iconAssets, "assets/icons/brand.svg") // Reads and parses in background from embed.FS
	fileIcon = ui.IconFromSVGFile("local.svg").WithVersion("2")            // Local file (returns ui.ErrUnsupported on Web)
	rawIcon  = ui.IconFromSVGBytes(svgBytes)                               // Precompiled outside Render, synchronous first frame
	pathIcon = ui.IconFromPath(myPath, 24, 24).WithStroke(ui.Stroke{Width: 2, Cap: ui.CapRound})
)

ui.Button("brand", "Brand").Icon(resIcon)
ui.Icon(fileIcon).FontSize(20).TextColor(th.Accent).OnError(func(cx *ui.Cx, err error) { ... })
```

- **Supported static SVG subset:** Pure-Go `internal/svg` parser supports `<svg>` (`viewBox`/`width`/`height`/`preserveAspectRatio` and nested `<svg>`), `<g>` style/transform inheritance and group `opacity`, `<defs>`/`#id` lookups/`<use>`/`<symbol>`, `<clipPath>` (`userSpaceOnUse`/`objectBoundingBox` and nested intersections), static `<style>` CSS subset (tag/class/ID/compound selectors, comma lists, `!important`), `<path>` (full `M/L/H/V/C/S/Q/T/A/Z` with compact numbers), `<circle>`, `<ellipse>`, `<rect rx/ry>`, `<line>`, `<polyline>`, `<polygon>`, `fill`/`stroke` (including `evenodd`, `stroke-dasharray`/`dashoffset`, `stroke-miterlimit`), 2D `transform`, `display="none"`, `visibility`, inline `style`, and 148 W3C named CSS colors/`#RGB`/`#RRGGBB`/`rgb()`/`rgba()`/`currentColor`.
- **Rendering modes & cache bounds:** Each SVG icon is capped at 512 KiB, 4096 elements, 32 nesting levels, and 8192 path commands, rejecting `<!DOCTYPE`/`<!ENTITY` and external URIs. Default `IconRenderingTemplate` rasterizes monochrome masks to R8 (icons ≤ 512 px tile into `64×64` blocks in a 16 MiB app-wide LRU cache with zero CPU re-rasterization or GPU uploads on hover or dark-mode switches, and overlapping strokes do not darken under translucent `TextColor`; > 512 px streams tiles per clip rect). Calling `.WithRenderingMode(ui.IconRenderingOriginal)` or `Icon(...).RenderingMode(ui.IconRenderingOriginal)` enables full-color original rendering preserving SVG colors/alpha while resolving `currentColor` to `TextColor` (≤ 512 px uses an independent 16 MiB premultiplied RGBA LRU cache, skipping re-rasterization on `TextColor` changes when `currentColor` is unused; > 512 px rasterizes live to visible clip). Flatten incompatible SVG exports with SVGO first; load/parse errors invoke `IconElement.OnError` (falling back to `App.OnError`, deduplicated until `WithVersion` changes or remount).
- **Construction guidelines:** Construct and reuse `IconFromSVGBytes`, `IconFromPath`, and non-comparable custom `fs.FS` sources outside `Render`; `IconFromSVGFile` and `embed.FS`/`os.DirFS`-backed `IconFromSVGResource` also match incremental equality when built in `Render`. On Web (`js/wasm`), `IconFromSVGFile` returns an error wrapping `ui.ErrUnsupported`; bundle SVGs with `embed.FS` + `IconFromSVGResource`.

#### Option Content

`Select.OptionContent` renders option rows and defaults for the button's current value display; `ValueContent` overrides the button display separately.
`Combobox.SuggestionContent` and `SearchField.SuggestionContent` apply to suggestion rows only. Callbacks receive the index into the raw string slice and `ui.OptionState`,
returning a display-only element (compose multiple elements with `ui.Row` or `ui.Column`; placing buttons, fields, or other input-accepting elements causes a build error).
Plain option text remains required for Agent and accessibility labels, typeahead, and search filtering, and is written back into the field when accepting a suggestion.

- `Selected` marks the currently selected `Select` item (and is true on the `Select` button display). `Combobox` and `SearchField` hold text directly, so suggestion `Selected` is false.
- `Highlighted` marks the keyboard-highlighted row selected on Enter. Arrow keys move highlight in searchable `Select` and both suggestion controls;
  in regular `Select` popups, highlight tracks the selected item. It is false on the button display.

Gallery's **Forms & inputs** page renders color swatches in the Accent color picker under **Pickers**, showing hex values on highlighted rows.

<a id="image-sources"></a>

### Image Sources

Use `ImageFromSource` to display local files, embedded resources, encoded bytes, HTTP(S) URLs, or a custom `ImageFetcher`. Loading runs in the background, and views and windows in the same app share in-flight fetches and decoded results for identical sources.

| Source | Constructor & Identity |
| --- | --- |
| Desktop file | `ui.ImageFile(path)`. Relative paths resolve against working directory at startup; safe to construct in `Render`. Returns an error wrapping `ui.ErrUnsupported` on Web (`js/wasm`). |
| Embedded resource | `ui.ImageResource(assets, "images/logo@2x.png")`. Name must satisfy `fs.ValidPath`. Safe to construct in `Render` with comparable filesystems like `embed.FS` or `os.DirFS`, which must support concurrent background reads. |
| Encoded bytes | `ui.ImageBytes(encoded)`. Copies bytes on construction; store the source in view or app state and reuse across `Render` calls. Non-comparable filesystems (like `fstest.MapFS`) should also save the constructed source. |
| Remote URL | `ui.ImageURL(rawURL)`. Allows credential-free `http`/`https` only; safe in `Render`. Strips `#fragment`, preserves query string in identity, and forbids `https → http` downgrade redirects and cross-hop `Referer` leaks. |
| Custom async source | `ui.ImageFetch(fetcher, key)`. Implement `ui.ImageFetcher` (`FetchImage(ctx, key) (io.ReadCloser, error)`) with cancellation support. Put credentials, decryption streams, or private transports inside a comparable `fetcher` (e.g. carrying `accountID`) so caches partition automatically by `(fetcher, key)`. |

Remote requests use safe defaults out of the box (isolated `http.Client`, env proxies, 30s total timeout, 6 global / 4 per-host concurrency, `16 MiB` encoded-byte LRU cache honoring `Cache-Control: no-store`). To tune connection pooling (`MaxIdleConnsPerHost`), custom proxies/CAs, concurrency, or HTTP disk cache middleware, call `app.SetImageHTTPOptions(ui.ImageHTTPOptions{...})` at startup.

Supports PNG, JPEG, GIF first frame, static WebP, BMP, classic TIFF first page, and the static SVG subset (reusing `internal/svg`, capped at `4 MiB` per encoded input, 4096 elements / 32 nesting depth / 8192 path commands, rejecting `<!DOCTYPE`/`<!ENTITY`), sniffing format from content. JPEGs apply EXIF orientation automatically unless disabled via `WithEmbeddedOrientation(false)`.
`WithScale(2)` treats a 192×192 pixel bitmap as 96×96 logical pixels (sharing decoded pixels across densities of the same source); for static SVGs, `WithScale(scale)` rasterizes at `viewBox * scale` vector density and converts back to logical size for layout so HiDPI stays crisp.

```go
// Requires imports "embed" and "strconv" alongside ui.

//go:embed images/logo@2x.png
var assets embed.FS

type logoView struct {
    version uint64
}

func (v *logoView) Render(cx *ui.Cx) ui.Element {
    source := ui.ImageResource(assets, "images/logo@2x.png").
        WithScale(2).WithVersion(strconv.FormatUint(v.version, 10))
    return ui.ImageFromSource(source).ID("logo").Label("Logo").
        Width(96).Height(96).Fit(ui.FitContain).Radius(8).OverflowHidden().
        Column().AlignItems(ui.Center).JustifyContent(ui.Center).
        Placeholder(ui.Spinner().Label("Loading logo")).
        Fallback(ui.Div().Column().AlignItems(ui.Center).Child(
            ui.Text("Unavailable"),
            ui.Button("retry", "Retry").OnClick(func(*ui.Cx) { v.version++ }),
        ))
}
```

`Placeholder` and `Fallback` accept any element while loading or on failure. Fixing width and height keeps loading, success, and fallback occupying the same box;
omitting size lets the active branch determine intrinsic size. Buttons inside `Fallback` can be focused with Tab and activated with Enter.
Supplying a new `WithVersion` triggers a fresh load for refreshing or retrying while existing views using older versions keep their displayed image.

`OnLoad(func(cx *ui.Cx, load ui.ImageLoad))` fires after commit with orientation-corrected pixel dimensions (compute logical size using `WithScale`).
`OnError(func(cx *ui.Cx, err error))` lets you inspect errors via `errors.Is` for missing files (`fs.ErrNotExist`), unsupported formats (`image.ErrFormat`),
oversized inputs (`ui.ErrImageTooLarge`), timeouts (`context.DeadlineExceeded`), and invalid sources/redirects (`fs.ErrInvalid`),
and via `errors.As` for non-200 HTTP responses (`*ui.ImageHTTPError`) or decode errors.

Gallery's **Visuals & popups → Image sources** section switches between embedded resources, encoded bytes, local files, remote URLs, and custom `ImageFetcher`s,
and lets you simulate failures with keyboard retry. The 2× grid verifies natural size vs. display density, and **Open switch test** opens a sub-window with slow fetches to test rapid switching between Tiles and Stripes and window closing.

### WebView

```go
ui.WebView("docs").URL(v.url).Grow(1).                        // Native WebView host (control via cx.WebView("docs"))
	OnLoad(func(cx *ui.Context, e ui.WebLoad) { ... }).
	OnMessage(func(cx *ui.Context, m ui.WebMessage) { /* m.Origin, m.Data */ })
```

Windows requires the WebView2 Runtime on the target machine. `ambi-bundle` bundles `WebView2Loader.dll` by default (omit with `-without-webview2`).
When `AppIdentity.ID` is configured, the default website data directory is `%LOCALAPPDATA%\<AppIdentity.ID>\WebView2`; otherwise it falls back to
`%LOCALAPPDATA%\<exe name>\WebView2` (without `.exe`), where similarly named binaries may share data.

WebView2's native child window sits above the swapchain,
so custom overlays cover it only after the host snapshot becomes ready and presents; host and GPU contents may lag slightly apart during scroll or resize. Keep hosts outside the title-bar
region to preserve dragging and top-edge resizing. File selection on Windows opens WebView2's native system dialog, while platforms that intercept it emit `FileChooser` events.
Ephemeral instances on Windows use isolated InPrivate storage (leaving transient profile metadata at runtime). Apps may permit `file:` URLs via navigation policy;
Windows resolves local subresources under Chromium rules, allowing broader local access than macOS's single entry-file grant.

On macOS, default WebViews persist cookies, `localStorage`, IndexedDB, and caches via WebKit on disk, shared across default WebViews in the same app.
Bundled apps isolate by bundle ID; unbundled runs (including `go run`) isolate by process name so identically named executables may share data.
Unsandboxed directories live under `~/Library/WebKit/<id>/` and `~/Library/Caches/<id>/WebKit/`; sandboxed apps use their container.
Running multiple processes concurrently against the same default storage can lose writes (without corrupting files). Bundled apps launched from Finder, Dock, or `open` keep a single instance on macOS;
multiple instances happen only when invoking the raw binary, `open -n`, or multiple `go run` processes.

Linux (native Wayland and X11) uses zero-cgo on-demand `WPEPlatform` 2.54.3+ (`libWPEWebKit-2.0.so.1`) offscreen texture compositing: web textures composite seamlessly alongside ambi's rounded clips, menus, popups, modals, and drag previews without GTK. Supports Wayland `text-input-v3` and X11 XIM IMEs, bidirectional clipboard, `<select>` and context menus rendered via ambi overlays, and AccessKit coexisting with WPE AT-SPI in one process. Override library path via `AMBI_WPE_LIB`; if WPE 2.54.3+ is missing, it falls back gracefully to an unavailable placeholder and fires `OnLoad{Err}`. `v0.1.0-alpha.1` supports only system-installed WPE 2.54.3+ and does not distribute or commit `ambi-bundle -wpe` bundling or experimental Flatpak manifests (`-wpe` is gated off by default in `v0.1.0-alpha.1`; see Section 12).

For pure in-memory isolation (OAuth logins, sensitive content), call `ui.WebView("login").Ephemeral()`. Each instance gets an isolated in-memory store discarded on destruction; toggling this on the same ID recreates the WebView. To clear default storage on sign-out or reset, call
`app.ClearWebsiteData(done)` on the UI thread (`done` receives an error or `nil`, and may be `nil`); `Ephemeral` instances are unaffected.

WebKit's Intelligent Tracking Prevention (ITP) may purge script-written storage on un-interacted origins, and session cookies without expiry do not persist across restarts.

When a web process crashes or is reclaimed, WebView automatically reloads once by default (waiting until remounted if a `KeepAlive` instance is unmounted). If it terminates again within 30 seconds,
it stops reloading and renders a `WebView stopped` placeholder until the app calls `Reload()`, `Navigate()`, or changes `URL`.
To handle crashes yourself (e.g. show a prompt or switch pages), set `OnProcessGone`, which disables auto-reload:

```go
ui.WebView("docs").URL(v.url).
	OnProcessGone(func(cx *ui.Context) { cx.WebView("docs").Reload() })
```

When a page invokes `alert`, `confirm`, or `prompt`, WebView shows a centered dialog over its visible area while the rest of the window stays responsive. The title identifies the origin,
e.g. `example.com says` (`An embedded page at ... says` for iframes, `This page says` for local pages). Focus enters the dialog if the WebView (or nothing) was focused;
`Enter` confirms and `Escape` cancels. When the WebView is hidden (unmounted `KeepAlive`, scrolled offscreen, hidden window), alerts dismiss immediately and re-show when visible, while confirms and prompts cancel. Set `OnDialog` to render custom UI and reply asynchronously while page scripts pause:

```go
ui.WebView("docs").URL(v.url).
	OnDialog(func(cx *ui.Context, d *ui.WebDialog) {
		// d.Kind, d.Message, d.Default (prompt default), d.Origin, d.MainFrame
		v.pending = d // Call d.Accept(text) or d.Cancel() later; only the first call takes effect
	})
```

Unanswered dialogs cancel automatically on navigation (`Navigate`, `Back`, `Reload`, changing `URL`, or in-page redirects), close, or web process exit.

`<input type="file">` opens the system file panel (canceled panels return no files); macOS does not filter by `accept` types.

`target="_blank"` links and user-initiated `window.open` never spawn new windows: by default they navigate inside the current WebView (subject to `AllowNavigation`), while un-triggered `window.open` calls are blocked. Set `OnNewWindow` to open a new tab or system browser instead.
Opened pages receive no `window.opener`, so OAuth flows relying on `window.opener` callbacks are unsupported.

```go
ui.WebView("docs").URL(v.url).
	OnNewWindow(func(cx *ui.Context, url string) { v.openTab(url) })
```

### Canvas

For custom graphics (charts, sparklines, gauges, diagrams), use `ui.Canvas`: it is a `Div` that paints background and border first, runs your paint callback, and then paints its children.
Coordinates are in logical pixels with the origin at the element's top-left corner; drawing is visible only within the element's bounds.

```go
ui.Canvas(func(p *ui.Painter) {
    w, h := p.Size()
    line := ui.NewPath().MoveTo(0, h).LineTo(w/2, 10).LineTo(w, h)
    area := ui.NewPath().MoveTo(0, h).LineTo(w/2, 10).LineTo(w, h).Close()
    p.FillPath(area, ui.LinearGradient(0, 0, 0, h, ui.Stop(0, th.Accent.WithAlpha(0.4)), ui.Stop(1, th.Accent.WithAlpha(0))))
    p.StrokePath(line, ui.Stroke{Width: 2, Join: ui.JoinRound}, th.Accent)
    p.StrokeLine(0, h/2, w, h/2, ui.Stroke{Dash: []float32{4, 4}}, th.Border) // Axis-aligned solid lines take GPU Quad; dashed takes path
    p.FillRect(10, 20, 30, 40, th.Accent)                                     // Shape fills and strokes share the unified Fill*/Stroke* verb families
    p.StrokeRoundedRect(48, 20, 36, 24, 6, ui.Stroke{Width: 2}, th.Accent)
    p.FillCircle(w/2, 10, 3, th.Accent)
    p.StrokeEllipse(w/2, 24, 18, 8, ui.Stroke{Width: 1.5}, th.Border)
    p.FillPath(ui.NewPath().MoveTo(50, 50).Arc(50, 50, 20, 0, math.Pi/2).Close(), th.Danger) // Sector
    p.DrawText(w/2, h-4, "15:00", ui.TextStyle{Size: 11, Color: th.TextMuted, Align: ui.Center, Baseline: ui.BaselineBottom})
    p.ClipRect(0, 0, w/2, h, func() { /* Visible only in the left half */ })
}).ID("spark").Height(80).WidthFull().
    OnPointerMove(func(cx *ui.Cx, e ui.PointerEvent) { v.hoverX = e.LocalX }). // Hover: LocalX/LocalY are element coordinates
    OnPointerLeave(func(cx *ui.Cx) { v.hoverX = -1 })
```

- Verb families: `Painter` organizes drawing around five verb families—fill (`FillRect`, `FillRoundedRect`, `FillCircle`, `FillEllipse`, `FillPath`, `FillPathEvenOdd`), stroke (`StrokeRect`, `StrokeRoundedRect`, `StrokeCircle`, `StrokeEllipse`, `StrokeLine`, `StrokePath`), clip (`ClipRect`), draw (`DrawText`, `DrawImage`), and measure (`MeasureText`).
- Image drawing & live updates (`DrawImage` and `ImageData.Update`): `p.DrawImage(img, dst, opts...)` draws an `*ImageData` into target rectangle `dst`; optional `ui.DrawImageOptions{Source, Filter}` picks a pixel-space source sub-rectangle (zero samples the entire image; partial out-of-bounds outside `[0, w]×[0, h]` scales down `dst` proportionally along X/Y without stretching) and sampler (`ui.FilterLinear` default clamps strictly within half a texel of the source rect to prevent atlas bleeding; `ui.FilterNearest` keeps crisp pixel edges). Consecutive `DrawImage` calls sharing texture and filter batch automatically into a single GPU draw call, supporting rotation/mirroring and rotated `ClipRect`. When `img.Update(...)` updates pixels or dimensions, every visible `Canvas` that painted and subscribed to that `ImageData` (even when currently empty or with a fully out-of-bounds source rect) safely triggers repaint-only updates (0 `Render` / 0 layout): updates on the same `App` UI thread or `OnNextFrame` **take effect in the same frame**, while cross-`App` calls post to each UI thread's next available frame, automatically unsubscribing when hidden, scrolled out of view, no longer painted, or closed.
- Paths: `MoveTo`, `LineTo`, `QuadTo`, `CubicTo`, `Arc(cx, cy, r, startAngle, endAngle)` (radians; 0 points right, positive angles sweep clockwise;
  if `endAngle < startAngle` it sweeps counter-clockwise), `Close`; `FillPath` uses the non-zero rule and `FillPathEvenOdd` uses even-odd. Paths with `NaN`/`Inf` coordinates are skipped entirely (break missing-value gaps yourself).
- Strokes `ui.Stroke{Width, Cap, Join, Dash}`: width 0 means 1; caps `CapButt` (default) / `CapRound` / `CapSquare`; joins
  `JoinMiter` (default, falls back to bevel past 4× stroke width) / `JoinRound` / `JoinBevel`; `Dash` alternates dash and gap lengths.
- Brush (`ui.Brush`): the final parameter of all `Fill*` and `Stroke*` methods takes a `Brush`, accepting `ui.Color`, `ui.LinearGradient`, or `ui.RadialGradient` (arbitrary stops, supported for both fills and strokes).
- Text: `DrawText` does not wrap (`\n` breaks lines), `Align` takes `ui.Start`/`ui.Center`/`ui.End`, and `Baseline` defaults to alphabetic;
  omitted `Size` or `Color` in `TextStyle` falls back to the element's font size and text color. `MeasureText` returns width and height.
- Performance: solid un-dashed shape fills (`FillRect`, `FillRoundedRect`, `FillCircle`, equal-radius `FillEllipse`), centered strokes
  (`StrokeCircle`, `StrokeRoundedRect`, `JoinMiter`/`JoinRound` `StrokeRect`), and axis-aligned solid `StrokeLine`
  emit GPU `Quad`s directly under positive uniform scaling with no rotation or rotated clip (falling back to `StrokePath` for extreme sub-pixel gaps) without CPU rasterization; frames whose geometry stays constant (like moving a crosshair on hover) reuse cached path rasters.
  Paths, gradients, dashes, `JoinBevel` rect strokes, and anisotropic ellipses rasterize on CPU and cache by content; a 1,000-point polyline at 1200×400 takes ~3 ms.
- Hover: `OnPointerMove` fires when the pointer enters or moves over the element (or descendants) and while dragging with a button held on it,
  but not while another element holds drag capture (sliders, dividers). `OnPointerLeave` fires when leaving the element, leaving the window, or occluded by another element/modal.
  Both require an element ID. In tests, use `w.HoverAt(x, y)` and `w.LeaveWindow()`.
- Wheel, trackpad scroll, and pinch: `OnWheel(func(cx, e ui.WheelEvent) bool)` pans or zooms canvases. Events bubble outward from the element under the pointer:
  intermediate scroll containers consume what they can first, passing remaining `DeltaX`, `DeltaY` (logical pixels; positive `DeltaY` is downward; one mouse notch is 40 on Windows/Linux and system-accelerated on macOS, ~4 slow and larger fast); if fully consumed, the handler is not called.
  Pinch `Zoom` is this step's multiplier (`> 1` zooms in) and bypasses scroll containers (`Zoom` is `1` otherwise). Returning `true` consumes the event and re-renders the owning view;
  returning `false` lets it bubble (call `cx.Notify()` if state changed).
  - Trackpad gestures have phases: `WheelStart`, one or more `WheelMove`s, `WheelEnd`, followed by inertia as `WheelMove` with `Momentum: true`
    and a final `WheelEnd` with `Momentum: true`. Start and end carry zero deltas and always reach handlers (bypassing scroll containers) for post-gesture snap or redraw.
    Mouse wheels deliver standalone `WheelMove` events.
  - Once a handler consumes any event in a gesture, the rest of that gesture (including inertia) routes exclusively to that handler regardless of pointer position or return value,
    locked separately for scroll vs. pinch, unlocking on the next gesture, mouse wheel, or when the element disappears, disables, or is occluded by a modal.
  - Once a trackpad scroll scrolls any scroll container, remaining `WheelMove` events in that gesture (including inertia) skip all handlers and pass remaining deltas
    only to outer scroll containers: diagonal swipes over a vertical list will not hijack the canvas laterally, and hitting a list's end mid-gesture will not pan the canvas.
    `WheelEnd` is still delivered, and consuming it does not lock the gesture. Gestures starting in a direction where a list is already at its bound pass through to handlers normally.
  - Because `WheelStart` bypasses scroll containers, consuming it claims the entire gesture before inner scroll containers run. For pannable canvases containing scrollable
    widgets (lists, code panes), return `false` for `WheelStart` and `WheelEnd` (`e.Phase != ui.WheelMove`) and handle only `WheelMove`
    so scrolling over lists scrolls the list while gestures starting on blank canvas pan the canvas.
  - Ctrl+wheel is not rewritten (`Mods` is reported verbatim); to match browser zoom conventions use e.g. `k *= exp(-e.DeltaY/200)` alongside
    pinch `k *= e.Zoom`. macOS, Windows Precision Touchpads (DirectManipulation delivers pinch via `Zoom` rather than Ctrl+wheel),
    and native Wayland emit gesture phases and pinch; Windows without Precision Touchpads or with `AMBI_WIN32_DIRECT_MANIPULATION=0` falls back to `WM_MOUSEWHEEL` (`Precise: false`, driver emits Ctrl+wheel);
    X11 uses XI 2.1 for smooth scroll, synthesizes gesture phases on recognized touchpads with a 150 ms idle timeout, and supports XI 2.4 pinch (Ctrl+wheel still works).
    Requires an ID; disabled elements receive no wheel events.
  - `Precise: true` identifies trackpad-class devices (trackpads, Magic Mouse, pinches), not just fractional steps—high-resolution mice still report `Precise: false`.
    Use it to distinguish devices, e.g. mouse wheel zoom vs. trackpad two-finger pan (typical in node-graph or diagram editors). X11 detects trackpads via slave device properties,
    while XWayland and unknown sources keep `Precise: false`. Without `libXi.so.6` or XI 2.1, core protocol wheel buttons are used.
- Pointer-following tooltips: `ui.Anchored(tip).Position(e.X+12, e.Y+12).PassThrough()`—`PassThrough` overlays render without capturing pointers so they do not steal hover from the canvas below.

### Charts (`chart` package)

`github.com/linuxsong/ambi/chart` (experimental: breaking changes may occur prior to the v1.0 API commitment; notable changes are recorded in [CHANGELOG.md](../CHANGELOG.md)) draws line, area, bar
(categorical and time-bucket), pie/donut, and sparkline charts. Charts are components—drop them straight into `.Child(...)`; hovering rebuilds only the chart while series
paths stay cached without re-rasterization. Start with ready-made charts, add layers on `XY` when needed, or paint custom geometry with `Draw`.

**Ready-made charts** (`Line`, `Area`, `Bar`, `Sparkline` return `*chart.XYChart`; `Pie` returns `*chart.PieChart`):

```go
package main

import (
	"time"

	"github.com/linuxsong/ambi/chart"
	"github.com/linuxsong/ambi/ui"
)

type Dash struct {
	ts       []time.Time
	p50, p99 []float64
	picked   string
}

func (d *Dash) Render(cx *ui.Cx) ui.Element {
	return ui.Div().ID("dash").Column().Gap(16).Padding(16).
		Child(chart.Line("latency", chart.S("p50", d.p50), chart.S("p99", d.p99).Color(cx.Theme().Danger)).
			Title("Latency (ms)").XTime(d.ts).Curve(chart.Monotone).YFromZero().Legend(chart.Bottom).
			OnClick(func(cx *ui.Cx, h chart.Hover) { d.picked = h.Label })). // Dash re-renders after callback
		Child(chart.Bar("codes", chart.S("requests", []float64{930, 120, 12})).XCategories([]string{"200", "404", "500"})).
		Child(chart.Pie("share", chart.Slice("200", 930), chart.Slice("500", 12)).Donut(0.6)).
		Child(ui.Div().Width(160).Child(chart.Sparkline("cpu", d.p50).Area())).
		Child(ui.Text(d.picked))
}

func main() {
	d := &Dash{}
	t0 := time.Now().Truncate(time.Hour)
	for i := range 60 {
		d.ts = append(d.ts, t0.Add(time.Duration(i)*time.Minute))
		d.p50 = append(d.p50, float64(40+i%7))
		d.p99 = append(d.p99, float64(90+i%13))
	}
	ui.Run(ui.AppOptions{}, func(app *ui.App) { app.OpenWindow(ui.WindowOptions{Title: "Charts", Width: 800, Height: 900}, d) })
}
```

- Pick one X axis data source: `XTime([]time.Time)`, `XValues([]float64)`, or `XCategories([]string)`; if omitted, X defaults to 0-based indices.
  Each `chart.S(name, values)` matches X length, with `math.NaN()` marking missing values (breaking lines and areas). Times format in `time.Local`.
- Container options: `XTimeDomain`/`XDomain`/`YDomain`, `YFromZero` (includes zero while still accommodating negatives), `YMin(v)` (fixes lower bound with rounded upper bound; `YDomain` takes precedence), `YInclude(v...)` (ensures default Y domain covers threshold values), `Height` (default 200 including title and legend), `FillHeight` (fills remaining height in a Column parent), `Padding` (measured from axis labels by default), `Legend(chart.Top/Bottom/Right)`, `Colors` (10-color light/dark defaults via `chart.Palette(th)`), `XFormat`/`XTimeFormat`/`YFormat` (`YFormat` formats axis ticks, tooltips, Agent summary, and highlighted point `Value`), `Title` (visible title and accessible label), `Label` (accessible label without visible title), and `Private`.
- **Zoom via domains:** keep all data intact and set `XTimeDomain(from, to)` (or `XDomain` for numeric axes). Series clip strictly to plot left/right edges (with padding top/bottom for strokes and dots), while default Y bounds, hover, keyboard navigation, and Agent summary consider only in-domain points (summary reports `12 of 60 points; x 11-10 09:38 to 11-10 09:49`). Slice data yourself only when re-bucketing histograms.
- Style options act as defaults overridden by per-layer options: `Curve(chart.Linear/Monotone/Step)`, `LineWidth` (2), `Points`, `PointSize` (3), `FillOpacity` (0.25), `Gradient`, `BarRadius` (2), `Until`. **Setting an option used by no layer** (such as `Curve` on a bar chart) produces a frame error (`chart "codes": Curve has no effect: no Lines or Areas layer`) and preserves the previous frame so mistakes surface on first run.
- Tooltips: default card displays formatted X title and one row per visible series (swatch, name, value), omitting `NaN` series (which stay in `Hover.Values`). `Tooltip().Content(fn)` replaces card contents while keeping card chrome (background, border, radius, padding, shadow); `chart.DefaultTooltip(cx, h)` renders default rows (without card chrome) so you can append extra rows in a `Column`:

  ```go
  chart.Tooltip().TimeFormat(func(t time.Time) string { return t.Format("15:04") }).Content(func(cx *ui.Cx, h chart.Hover) ui.Element {
      return ui.Div().Column().Gap(6).Child(chart.DefaultTooltip(cx, h)).
          Child(ui.Text("above threshold").TextColor(cx.Theme().Danger))
  })
  ```

  `Tooltip().TimeFormat(fn)` overrides time formatting for tooltip title and `Hover.Label` without changing axis ticks or summary. Pie charts similarly support `Tooltip(fn)` with `DefaultTooltip` showing slice name, value, and percentage.
- Interactive legend (`*XYChart`): clicking an item isolates that series and clicking again restores all; Cmd/Shift-clicking toggles individual series (keeping at least one visible).
  Hidden series are omitted from drawing, Y bounds, tooltips, `Hover`, and summary (which notes `1 series (p99; hidden: p50, p95)`), and show hollow swatches.
  Legend items are checked buttons (ID `<chart>/legend/<idx>`, `Checked=true` when visible and `false` when hidden, no longer writing `"visible"`/`"hidden"` to `Value`; Tab-focusable and toggled with Enter); Agents use `activate`/`toggle` or `invoke chart.legend` with index (both need `interact`). Changing the series name set resets all series to visible. Read modifier keys in custom handlers via `cx.Modifiers()`.
- Interaction: hovering highlights and shows tooltips; `OnClick(func(cx, chart.Hover))` (< 4 px drag threshold); `OnBrush(func(cx, chart.Range))` enables drag selection (Esc cancels; use `r.FromTime()`/`r.ToTime()` on time axes).
  Callbacks run with the chart's enclosing view `cx` and re-render that view. `Hover` includes `Index`, `X`, `Time`, `Label`, per-series `Values`, and bucket `End` for time-bucket bars (original `Until` entry at `Index`, zero if out of range or non-bucket).
- Keyboard & Agents: charts expose role `chart` with summary `Value` (series, point count, X span, min/max/latest per series); focusable, with ←/→/Home/End moving highlight (`Value` updates to that point alongside tooltip), Esc clearing it, and Enter triggering `OnClick` if set.
  Localize default summaries, point descriptions, and missing labels via `chart.SetStrings(app, chart.Strings{...})` (`XYSummary`, `XYPoint`, `PieSummary`, `PieSlice`, `Missing`; unset fields fall back to `chart.DefaultStrings()`, updating live across windows).
  Agents read points with `invoke chart.point` (index arg) and brush with `invoke chart.brush` (`{"from": ..., "to": ...}` as numbers, RFC 3339 timestamps, or category names) on the chart ID. To trigger `OnClick`, highlight with `invoke chart.point` and `act activate` (`mutate` required since `OnClick` has no bound Action). Only keyboard and `chart.point` modify `Value`; pointer hover updates only visual highlight and tooltip.
- `Sparkline` omits axes and tooltips, defaults to height 24, names its series from `Label` (or `value`), and summarizes `60 points`; `Bar` renders a single series (grouped/stacked bars unsupported). Category labels truncate with ellipsis per slot and thin out when slots are narrower than ~3 characters.
- Line charts draw background-outlined dots (radius `max(PointSize+1, 4)`) on isolated points surrounded by `NaN` gaps so single points stay visible; `Points()` marks every point, and `NoPoints()` suppresses all dots including isolated ones.
- Default tooltips hide at positions where all visible series are `NaN` (preventing empty title-only cards); custom `Content` still renders.
- Pie options: `Donut(ratio)`, `PadAngle(radians)`, `Legend` (default right; `chart.NoLegend` hides), `Colors`, `Tooltip(content)`, `OnClick`, `Title`, `Label`, `Height`, `Private`. Geometry centers inside `<id>/plot` with outer radius = half short side − 2 and inner radius = outer × `Donut`; slices run clockwise from 12 o'clock for deterministic test clicks. Keyboard and `chart.point` highlight slices (`Value` becomes `500: 12 (1.3%)` with tooltip), while hover displays tooltips without recoloring slices.

**Layered container:** layers paint in declaration order; ready-made charts are pre-layered containers you can extend via `Add(...)` or replace via `Layers(...)`. Example brushable log histogram (time buckets):

```go
chart.XY("hist").
    XTime(starts).XTimeDomain(from, to).YFromZero().Height(140).
    Layers(
        chart.Grid().Y(),
        chart.AxisLeft().Ticks(3),
        chart.AxisBottom().TickTimes(from, mid, to).Rule(),
        chart.Bars(chart.S("logs", counts)).Until(ends), // Bar i spans from starts[i] to ends[i]
        chart.Highlight(),
        chart.Tooltip().Sort(chart.Desc), // .Content(fn) overrides card content, .TimeFormat(fn) formats title
        chart.Brush(),
    ).
    OnBrush(func(cx *ui.Cx, r chart.Range) { v.zoom(r.FromTime(), r.ToTime()) })
```

| Layer | Options |
| --- | --- |
| `Grid()` | `.X()`, `.Y()` (draws both when neither is set) |
| `AxisLeft()`, `AxisBottom()` | `.Ticks(n)`, `.TickValues(...)`/`.Format(fn)` (numeric), `.TickTimes(...)`/`.TimeFormat(fn)` (time), `.Rule()`; automatically thins overlapping labels |
| `Lines(series...)` | `.Curve`, `.LineWidth`, `.Points()`, `.PointSize`; uses container series if omitted |
| `Areas(series...)` | `.Curve`, `.FillOpacity`, `.Gradient()` (full plot) / `.GradientInArea()` (per-series area); fills from clamped zero line by default, or `.BaselineBottom()` from bottom edge |
| `Bars(series)` | `.Until(ends)` (time buckets), `.Radius`; requires `XCategories` or `XTime` with `Until` |
| `Points(series...)` | `.Size` |
| `Highlight()`, `Tooltip()`, `Brush()` | Hover highlight (`.PointSize(r)` sets colored dot radius, default 3.5 with +1.5 ring; keeps band unaffected), tooltip (last `Tooltip` wins), drag brush (requires `OnBrush`) |
| `Draw(fn)` | `.Hit(fn)` custom hover hit-testing |

Use `YMin(0)` for "start at zero, auto upper bound". When all values are `<= v` or empty, the upper bound defaults to `v + max(1, abs(v)*0.1)`; geometry below `v` is clipped while tooltips, keyboard, and Agents still read raw values. `YMin` requires a finite bound and stays fixed under rounding, zoom, or series hiding.

This area configuration recreates smooth SVG-style fades where each series fades from its own peak to the baseline at its configured opacity while still breaking on `NaN` and preserving full un-zoomed gradient spans (last call wins between `Gradient()` and `GradientInArea()`, and regular vs. hover dot sizes configure separately):

```go
chart.XY("requests").XTime(ts).YMin(0).Layers(
    chart.AxisLeft(), chart.AxisBottom(),
    chart.Areas(series...).Curve(chart.Monotone).BaselineBottom().GradientInArea().FillOpacity(0.25),
    chart.Lines(series...).Curve(chart.Monotone).Points().PointSize(3),
    chart.Highlight().PointSize(6), chart.Tooltip(),
)
```

Include custom reference lines (like thresholds) in the auto Y range with `YInclude(threshold)` instead of computing `YDomain` manually.

**Custom drawing:** `Draw` layers receive `chart.Scales` (`X`, `XTime`, `Y`, `InvertX`, `InvertY`, `Band`, `Left/Right/Top/Bottom` in canvas coordinates):

```go
chart.Line("latency", chart.S("p99", p99)).XTime(ts).
    Add(chart.Draw(func(p *ui.Painter, s chart.Scales) {
        y := s.Y(slo)
        p.StrokeLine(s.Left(), y, s.Right(), y, ui.Stroke{Dash: []float32{4, 4}}, th.Danger)
    }))
```

`Draw` runs every frame and must have no side effects; invariant paths keep their cached rasters across hover updates.

### Menus

```go
// Context menu: any element with an ID. Callback runs while menu is visible; open state is managed by the framework.
ui.Div().ID("row").ContextMenu(func(cx *ui.Cx) []ui.MenuItem {
	return []ui.MenuItem{
		{Title: "Open", Action: OpenNote.With(id)},                 // Action dispatches up ancestor chain from row
		{Title: "Rename", Keys: "f2", OnSelect: func(cx *ui.Cx) { v.renaming = id }}, // Or closure
		ui.MenuSeparator,
		ui.MenuCheckboxItem(note.Pinned, ui.MenuItem{ID: "pinned", Title: "Pinned", OnSelect: func(cx *ui.Cx) { note.Pinned = !note.Pinned }}),
		ui.MenuRadioGroup("sort", v.sort).
			Item("date", ui.MenuItem{ID: "date", Title: "By Date"}).
			Item("name", ui.MenuItem{ID: "name", Title: "By Name"}).
			OnSelect(func(cx *ui.Cx, by string) { v.sort = by }),
		{Title: "Move to", Items: []ui.MenuItem{{Title: "Inbox", ...}, {Title: "Archive", ...}}}, // One-level submenu
		{Title: "Delete…", Disabled: !canDelete, Action: AskDelete.With(id)},
	}
})
// Menu button: opens below button on click, Enter, Space, or ↓ (replaces OnClick/Action); appends ▾ when labeled.
// Pressing the button again while open closes it immediately.
ui.Button("more", "").Icon(ui.IconMore).Label("More").Menu(items...)
ui.Button("history", "History").Menu(historyItems...)
// Selectable text menu: opens after click confirmation or on Enter/Space.
ui.Text(value).ID("value").Selectable().Menu(valueItems)
// Table per-row menu (right-clicking any cell works; OnRowContextMenu still runs first to e.g. select the row)
ui.Table(...).RowContextMenu(func(cx *ui.Cx, e Entry, i int) []ui.MenuItem { ... })
```

- `Text.Menu(items)` requires `Selectable()` and an ID. Pointer clicks open below the clicked line after the double-click interval; Enter, Space, or Agent activate opens below the first visible line immediately. When `Menu` is configured, opening the menu takes priority. Pressing the text again closes it and restores focus to the text.
- Popup menus and menu bars (`SetMenus`) share `MenuItem`, supporting one-level `Items` submenus, `Disabled`, custom IDs on drawn menus, and two checkable item types:
  - Checkbox item: `ui.MenuCheckboxItem(checked, item)` (actions and callbacks remain on `item`; role `menuitemcheckbox`, always carries `checked` state).
  - Radio group: `ui.MenuRadioGroup(id, selected).Item(value, item)...Action(action)` or `.OnSelect(fn)`. The group holds `selected`, derives checked state with mutual exclusion (none checked if no match), and flattens items into the menu level (`menu > group > menuitemradio`, group carries `count` and items carry group `index`). Disable the whole group via `.Disabled(true)` on the builder or returned item.
  - Whenever any item on a menu level is checkable or radio, the entire level reserves a check column (checkmarks for checkboxes, dots for radios; on the right in RTL).
  - Re-selecting an already-checked item still dispatches its action or callback; handlers should be idempotent.
  - Context menus, menu buttons, and text menus also accept `OnSelect` closures (requiring Agent `mutate` like `OnClick`). `Keys` in these three menus is **display-only** (shown on the right, e.g. `⇧⌘N` on macOS and `Ctrl+Shift+N` on Linux); actual shortcuts bind via `SetMenus` / `BindKeys`.
- On item selection: the menu closes first and focus returns to the prior element (the opener or its nearest focusable ancestor such as the enclosing list), then `OnSelect` or `Action` runs so `cx.Focus` inside the handler takes effect properly. Each selection runs at most once.
- Keyboard: opening gives the menu focus (right-click opens unselected; keyboard/Agent pre-selects the first enabled item). ↑/↓ (wrapping, skipping disabled items and separators), Home/End, first-letter jump, Enter/Space select, →/← open/close submenus, Esc closes submenu then menu restoring focus, and Tab closes the menu and advances from the opener. While open, other keys (including app shortcuts) do not reach underlying content. Mouse hover shares the active highlight and opens submenus on hover.
- IDs: menu is `<elem>/menu` (role `menu`); regular/checkbox items are `<elem>/menu/<ID>` (defaulting to `item<N>` by slice index where separators and radio groups each count as one index); radio groups are `<elem>/menu/<group ID>` (role `group`) with items `<elem>/menu/<group ID>/<item ID>` (defaulting to `item<group index>`); submenus nest under `<item>/menu/...`. Avoid naming child elements `menu` inside menu-bearing elements. Menu buttons and menu text carry `expanded` and highlighted items carry `selected`. Agent `has_popup` (`HasPopup` in Go) is `"menu"` on menu buttons/text and `"listbox"` on `Select`. Tests: `w.RightClick("row")`, `w.Click("row/menu/item0")`, `w.Press("shift-f10")`.
- Agent: `context_menu` opens context menus, `activate` opens menu buttons or text menus (both need `interact`); `activate` on items requires the `Action`'s capability or `mutate` for closures; checkable/radio items support `toggle` regardless of current checked state. Menus work inside modals and inherit `.Private()` from their opener.
- One open at a time: opening a new menu closes other menus and overlays (Section 8, "When Overlays Close").
- When `ContextMenu`, `RowContextMenu`, `TabContextMenu`, or `Text.Menu` returns an empty slice, nothing opens while the element still consumes the request (context menus restore prior focus/ring, text menus restore text focus, closed outer layers stay closed). If an open menu becomes empty, it closes and restores focus normally.

**Application Menu Bar**

Place `ui.MenuBar()` in your window layout, e.g. `ui.Div().Column().Child(ui.MenuBar(), v.content(cx))`, and configure menus and shortcuts with `app.SetMenus`. It renders a title strip on X11 and Windows `Overlay`/`NoMenuBar` windows, and takes zero width on macOS, Windows native-menu windows, or when empty. On narrow windows titles stay single-line and clip overflow.

- Click a title to open its menu and click again to close; moving across titles while open switches menus.
- F10 opens the first menu (app F10 bindings take priority). On Windows, tapping and releasing Alt focuses the first title, then Down/Enter/Space opens it. Pressing F10 or Alt again closes the active menu chain, exits menu mode, and restores focus.
- Right opens a highlighted item's submenu; Enter, Space, hover, and click also open it. Inside submenus, Left returns up one level and Right advances to the next menu bar title; otherwise Left/Right switch titles. Esc unwinds submenus, dropdowns, and restores prior focus. Tab skips menu bar titles.
- Both native and drawn menu bars support one-level `Items`, `Disabled`, `MenuCheckboxItem`, and `MenuRadioGroup` with `Action` (`OnSelect` on a menu bar radio group reports an error and drops the callback; re-selecting checked items dispatches idempotently). Submenu parents ignore `Action`/`Keys` and empty submenus render disabled. Disabled items and descendants of disabled parents do not dispatch app shortcuts; macOS native menus still show grayed shortcuts and reserve their Command/Control key equivalents. Second-level `Items` are ignored and `SetMenus` returns an error naming the full item path. Call `SetMenus` again after state changes. Selecting a drawn item closes all menus, restores focus, and dispatches the action from the window's focused element.
- Drawn menus use custom `ID`s or `item<N>` (counting separators and radio groups); radio items add the group segment, e.g. `menubar/menu0/menu/show/menu/filter/all`. Agents `activate` (`interact`) `menubar/menu0` and submenu parents, then invoke items at `menubar/menu<N>/menu/<item ID>/menu/<subitem ID>` (or `.../<group ID>/<item ID>`) with the action's capability; checkable/radio items support `toggle`. See Tasks ▸ Show in `examples/todo`.
- On macOS, the app menu automatically includes standard About, Services, Hide, and Quit items, and macOS attaches a search box to the top-level menu with `Role: ui.MenuRoleHelp`. Mark your Edit menu with `Role: ui.MenuRoleEdit` (suppressing the default Edit menu) and your Window menu with `Role: ui.MenuRoleWindow` (registering the OS window list and suppressing the default Window menu); English titles are no longer sniffed automatically. Default Edit and Window precede `MenuRoleHelp`, while app menus keep their given order (place Help last).
- Mark standard items via `MenuItem.Role` (`ui.MenuItemRole`): `MenuItemRoleAbout`, `MenuItemRoleSettings`, `MenuItemRoleQuit` (moved into the macOS app menu), standard edit commands (`MenuItemRoleUndo`..`MenuItemRoleSelectAll`), and window commands (`MenuItemRoleMinimize`..`MenuItemRoleFullScreen`). E.g. place Settings under File with `Role: ui.MenuItemRoleSettings, Keys: "mod-,"`. Leaving `Title` empty on standard-role items fills from `App.Strings`; specify shortcuts explicitly. App/window roles stay in place on other platforms and `MenuBar`; edit-role items without an `Action` automatically operate on the focused text field on Windows and `MenuBar`. Popup and tray menus ignore `MenuItemRole`.

### Drag and Drop (Reordering & Moving Across Lists)

```go
ui.Div().ID("card").Draggable(card.ID).                       // Drag source carrying arbitrary payload
	DraggingStyle(func(s *ui.Style) { s.Opacity(0.4) }).       // Appearance of original slot while dragged
	DragOverStyle(func(s *ui.Style) { s.BorderColor(th.Accent) }). // Appearance when hovered by drag
	OnDrop(func(cx *ui.Cx, e ui.DropEvent) {                    // Drop: e.Data holds source payload
		before := e.Y < e.Height/2                              // e.X/e.Y relative to target top-left
		v.move(e.Data.(int), card.ID, before)
	})
ui.Div().ID("column").OnDrop(...)                               // Outer container can also be a drop target (blank space = append)
```

- Dragging begins after moving 4 px past press, suppressing clicks; drags can start even over buttons inside a card.
- The innermost `OnDrop` element under the pointer receives the drop; releasing over the dragged element itself returns in place without dropping; Escape cancels.
- Use `OnDragOver(func(cx, e))` for positional drop indicators (above/below insertion lines): called repeatedly while moving over a target and once more with `e.Leave == true` on leave, drop, or cancel. Position insertion lines with `.Absolute().Top(-6)` rather than inserting placeholder elements (which cause jitter). See `examples/kanban`.
- A translucent drag preview follows the pointer, and scroll containers auto-scroll near top/bottom edges.
- `OnDrag` is a low-level pointer gesture (dividers, sliders, canvases) starting immediately with zero threshold, unrelated to drag-and-drop.
- Agents cannot drag: expose equivalent mutations as Actions (e.g. `MoveCard`).
- Testing: `w.DragTo("board/todo/cards/3", "board/done")`, or step-by-step `w.StartDrag(...)`, `w.DragOver(...)` / `w.DragOverAt(id, x, y)` (inspecting styles mid-drag), and `w.Drop()`.
- External file drops: register `.OnExternalDrop(ui.DataFormatFiles, func(cx *ui.Cx, e ui.ExternalDropEvent) bool { ... })` on a target `DivElement` (return `true` if accepted, `false` to reject/fail; file drops permit `ui.DropCopy` only and reject Move-only sources during drag-over). Pair with `.OnExternalDragOver(...)` and `DragOverStyle` for region-dependent feedback, and read dropped files via `ui.FileHandle` in `e.Data.Files` (supporting both streaming handles and local paths). Headless tests use `w.DropFiles(id, ui.LocalFile(path))` or `w.DropExternalAt(x, y, ui.FilesPackage(...))` (with `w.DragExternalAt` / `w.LeaveExternalDrag`).

### Table

```go
ui.Table("files", ui.Slice(v.rows, func(e Entry) string { return e.ID }),
	ui.Col("name", "Name", func(cx *ui.Cx, e Entry, i int) ui.Element {   // Custom cell
		return ui.Div().Row().Gap(6).Child(ui.Icon(ui.IconFile)).Child(ui.Text(e.Name).Truncate())
	}).MinWidth(120).Sortable(),                                         // Default flexible width Flex(1)
	ui.TextCol("size", "Size", func(e Entry) string { return e.Size }).Width(80).Align(ui.End).Sortable(),
	ui.TextCol("note", "Note", func(e Entry) string { return e.Note }).Flex(2).Wrap(3), // Plain text cell, wrapped, max 3 lines
).RowHeight(26).Grow(1).
	Sort(v.sorts...).                                                  // Current sorts by stable column ID (ui.TableSort)
	OnSort(func(cx *ui.Cx, sorts []ui.TableSort) { v.sorts = sorts; v.sort() }).
	Selected(v.sel).OnSelect(func(cx *ui.Cx, i int) { v.sel = i }).OnActivate(...).
	OnCellClick(func(cx *ui.Cx, row int, colID string) { ... }).       // Optional cell drill-down
	OnRowContextMenu(func(cx *ui.Cx, e Entry, i int, x, y float32) { ... })
```

- Fixed header with virtualized rows (builds only visible rows; uniform height defaults to `Theme.ControlHeight`). When total column width exceeds table width, header and rows scroll horizontally together (trackpad/horizontal wheel, or Left/Right while rows have focus). Tables need an explicit or flexed height: `.Grow(1)` or `.Height()`.
- Column widths: `.Width(px)` fixes width; otherwise `.Flex(n)` shares remaining space with a `.MinWidth(px)` floor (default 40). Dragging a header's right-edge divider resizes the column (converting it to fixed width `>= MinWidth`) and persists by table ID, or handle `.OnColumnResize(func(cx, colID, w))` to store and pass back `.Width`. Focused headers also support `mod+Left/Right` (10 px steps).
- Sorting is controlled by stable column ID (`ui.TableSort{ColumnID, Descending}`): plain click or `Enter`/`Space` toggles a single primary sort (`AllowUnsort(true)` enables ascending → descending → unsorted), while `Shift+Click` or `Shift+Enter`/`Shift+Space` appends, flips, or removes secondary sorts when `MultiSort` is enabled (default `true`, optional `MaxSortColumns(n)`). Multi-sorted headers show priority badges (`1`, `2`, ...). Agents sort by `activate` (`interact`) on the header.
- Reordering, visibility, and column menu: `.ReorderableColumns(true)` enables dragging movable headers (with a 2 px accent insertion line and horizontal edge auto-scroll) and pressing `Alt+Left/Right` (mirrored in RTL), using controlled `.ColumnOrder([]string)` / `.OnColumnOrderChange` or uncontrolled state. `.HiddenColumns([]string)` / `.OnColumnVisibilityChange` manage visibility while always keeping at least one column visible; per-column `.Movable(false)` and `.Hideable(false)` lock ordering and visibility. `.ColumnMenu(true)` enables the built-in right-click/`Shift-F10` column menu (localized via `Strings`, including visibility checkboxes and `ResetColumns`); `.ColumnContextMenu(fn)` supplies or appends custom items.
- With `OnSelect`, typeahead searches the first `TextCol` (Section 8, "Typeahead"); if all columns are custom, specify `.Typeahead(fn)`.
- `.Selection(&v.sel)` enables multi-row selection matching `List.Selection` (Cmd/Ctrl and Shift clicks on cells work identically).
- Selection, activation, keyboard navigation, and context menus mirror `List`; the inner row list ID is `<table>/rows`:
  `cx.Focus("files/rows")`, `cx.ScrollToIndex("files/rows", i, ui.ScrollOptions{})`, or attach `.Ref(&v.files)` on the table, which binds directly to the row list (`v.files.Focus(cx)`, `v.files.ScrollToIndex(cx, i, ui.ScrollOptions{})`). `.FocusStyle` highlights the whole table when rows have focus.
- `OnCellClick` makes body cells Tab-focusable and activatable with Enter/Space (and Agent `activate` with `interact`). Callback receives the 0-based model row index and stable column ID. With `OnSelect`, it also selects the row; when a cell has focus, Enter activates the cell rather than the row. Right-click still opens the row menu. Scroll virtualized offscreen rows into view before targeting cells.
- IDs & semantics: table `files` (`table`) → header row `files/header` (`row`) → header `files/header/size` (`columnheader`; sorted columns expose structured `SortDirection` / JSON `sort_direction` as `"ascending"`/`"descending"` mapped to AccessKit `sort_direction` instead of writing English words into `Value`); row `files/rows/<key>` (`row`) → cell `files/rows/<key>/size` (`cell`, label from cell text; text inside cells needs no ID).
- Wrapping: `.Wrap(maxLines)` allows cells taller than `RowHeight`: `TextCol` text (single-line ellipsis by default) wraps to column width, breaking unbreakable long words (compact JSON, request IDs) on grapheme clusters and clipping to cell bounds up to `maxLines` with trailing ellipsis (`0` = unlimited); `Col` cells take their content height. Whenever any column wraps, each row expands to its tallest cell (at least `RowHeight`), measured at build time like `List.EstimatedRowHeight` and remeasured on column/table width changes while keeping the top visible row anchored. Toggling `.Wrap` dynamically preserves scroll anchor; wrapped text cells pad 4 px top/bottom while single-line rows keep `RowHeight`.
- Cell width is finite: use `.Truncate()` for long single-line text or `.Wrap(n)` on the column.

### Tabs, Split Panes, Progress, Notifications

```go
// Tabs: active tab is controlled by the app (like other controls); panel contents are rendered by the app.
tabs := ui.Tabs("queries", v.active).Label("Queries").Grow(1).
	OnSelect(func(cx *ui.Cx, key string) { v.active = key }).
	OnClose(func(cx *ui.Cx, key string) { v.close(key) })   // Shows × only when OnClose is set; middle-click and Delete also close
for _, q := range v.queries {
	tab := ui.Tab(q.key, q.title).Icon(ui.IconFile).Tooltip(q.path)
	if q.key == v.active {
		dot := ui.Div().Size(6).Shrink(0).Radius(3).Background(ui.RGB(0x3377aa))
		tab.Content(ui.Row(ui.Text(q.title), dot).Gap(4))
	}
	tabs.Add(tab)
}
tabs.Add(ui.Tab("home", "Home").Closable(false))
tabs.Tab("help", "Help") // Shorthand for title-only tab
bar := ui.Div().Row().Child(tabs).Child(ui.Button("new", "").Icon(ui.IconPlus).Label("New query").OnClick(...))
panel := ui.Div().ID("panel").Role(ui.RoleTabPanel).Grow(1).Child(v.render(v.active))

// v.close: delete tab; if active was closed, select the following tab or previous if last
i := slices.IndexFunc(v.queries, func(q query) bool { return q.key == key })
if i < 0 {
	return // May receive an already-deleted key before next frame (e.g. double-tap Delete)
}
v.queries = slices.Delete(v.queries, i, i+1)
if key == v.active && len(v.queries) > 0 {
	v.active = v.queries[min(i, len(v.queries)-1)].key
}

ui.ProgressBar(0.42).Label("Export")                         // 0..1; set .Grow(1) or .Width() in Row
ui.ProgressBar(0).Indeterminate().Label("Loading")           // Indeterminate progress
ui.Spinner().Size(16).Label("Loading")                       // Color from TextColor (defaults to accent)

cx.Toast(ui.Toast{Text: "Query saved"})                     // Bottom-end corner, auto-dismisses after 5s (pauses on hover)
id := cx.Toast(ui.Toast{Text: "Query failed", Kind: ui.ToastError, Duration: -1,  // -1: persistent until dismissed
	Action: "Retry", OnAction: func(cx *ui.Cx) { v.retry() }})
cx.DismissToast(id)

ui.InfoBar("sync-err", ui.InfoBarError).Title("Sync failed").
	Message("Could not reach the server.").
	Button("Retry", func(cx *ui.Cx) { v.retry() }).
	OnClose(func(cx *ui.Cx) { v.showBanner = false })
```

- `Add` and shorthand `Tab` append in call order; `key` is the tab ID within the bar (must not contain `/`). `Content` replaces previous custom content (pass `nil` or typed nil to revert to visible title), inherits tab text style, and can vary by active tab; embedding interactive controls or Radio-forbidden handlers fails the build and keeps the old frame. To pin a badge to the top edge via `Absolute().Top(0)`, give the wrapper `AlignSelf(ui.Stretch)`.
- When the tab bar has focus, Left/Right (wrapping) and Home/End switch tabs; overflowing bars scroll horizontally (wheel supported) and auto-scroll the selected tab into view. `Tab.Disabled(true)` skips the tab for pointer, keyboard, and Agents and disables closing (the app may still set it active). `Closable(false)` removes the close button and blocks middle-click close. `MiddleClickClose(false)` disables middle-click close while keeping the close button and keyboard close shortcut (Delete, and Backspace on macOS) enabled. Disabling the whole bar (`Tabs.Disabled` or ancestor disabled) dims the bar once without double-fading tabs, while `TabStyle`'s `Disabled` callback still targets individually disabled tabs. Pressing plain Delete while focused closes the selected closable tab (also Backspace on macOS, matching the key labeled delete) and invokes `OnClose`: if tabs remain, focus stays on the bar with focus ring; if empty or removed, focus advances to the next focusable element (or previous, or cleared; inside a `Toolbar`, stays on an adjacent item); if the app leaves the tab open, focus stays put; calling `cx.Focus` inside `OnClose` takes precedence. Ignore stale keys in `OnClose` (e.g. rapid double Delete). Add buttons, shortcuts (`mod-w`), and post-close selection belong to the app (`Tabs` never mutates selection; follow `v.close` above). Semantics: `tablist` → `tab` (`selected`), label from title, close button `<tab>/close`; Agent `activate` selects with `interact` and closes with `mutate`.
- `TabContextMenu` passes the key under the pointer (right-clicking either the tab or its close button opens that tab's menu without changing selection). Shift-F10 / Menu key opens the selected tab's menu when focused; Agents call `context_menu` (`interact`) on a tab or the bar. Menu ID is `<tabs>/<key>/menu`, items `<tabs>/<key>/menu/<item ID>`. Individually disabled tabs still expose menus (disable items or return `nil`); a disabled bar absorbs tab right-clicks. For blank-area menus, wrap `Tabs` in an ID-bearing `Div` with `ContextMenu` (when `TabContextMenu` is set, tabs always handle their own right-clicks even if returning empty).
- Tabs share uniform height sized to the tallest tab, at least `Theme.ControlHeight + 2` (32 in default theme); fix height via `Tabs.Height(h)` or floor via `Tabs.MinHeight(h)`. General rule across all controls: explicit `Height` or `Width` (including percentages, `HeightFull`, `WidthFull`, `Size`) overrides default axis minimums; explicit minimums take precedence, explicit max caps clamp default minimums, and parent stretch or state styles do not clear default minimums (use `MinHeight(0)` / `MinWidth(0)` to clear).
- The active indicator defaults to the bottom edge, full tab width, 2 logical pixels thick, tinted `Theme.Accent`. Customize via `IndicatorPosition`, `IndicatorWidth`, `IndicatorThickness`, `IndicatorColor`, `IndicatorRadius`, or hide with `IndicatorHidden(true)` + `TabStyle(ui.PartStyle{Selected: ...})` for card tabs. `TabStyle` and `TabCloseStyle` accept a `PartStyle`: `Base` applies above defaults, `Selected` refines the active tab after `Base`, and `Hover` (unselected tabs only), `Active`, and `Disabled` (individually disabled tabs only) attach to state styles without rebuilding the view. Because `Tabs` keeps a single Tab stop on the bar itself, individual tabs and close buttons never receive focus, so `Focus` on `TabStyle`/`TabCloseStyle` does not trigger:

```go
tabs.IndicatorPosition(ui.TabIndicatorTop).IndicatorWidth(ui.TabIndicatorContentWidth).
	IndicatorThickness(3).IndicatorColor(ui.RGB(0x3377aa)).IndicatorRadius(1.5).
	TabStyle(ui.PartStyle{
		Base:     func(s *ui.Style) { s.PaddingX(10) },
		Selected: func(s *ui.Style) { s.Background(ui.RGB(0xe9f3ff)) },
	}).
	TabCloseStyle(ui.PartStyle{
		Hover: func(s *ui.Style) { s.Background(ui.RGB(0xdce6f2)) },
	})

tabs.TabContextMenu(func(cx *ui.Cx, key string) []ui.MenuItem {
	return []ui.MenuItem{
		{ID: "close-others", Title: "Close Other Tabs", OnSelect: func(cx *ui.Cx) { v.closeOthers(key) }},
	}
})
```

- Animated indicators (indeterminate progress, `Spinner`) request frames only when visible: removing, `Hidden`, or scrolling offscreen stops repaints with zero idle CPU. While spinning they repaint without re-running `Render`, `List` row builders, or layout (unless another animation/mutation coincides); `Spinner` updates every 100 ms and skips intermediate refreshes. Without `ManualClock`, headless windows render them static for deterministic snapshots; test animation with `ManualClock` + `w.Advance` and check `w.Animating()`. Agent `wait {idle: true}` never blocks on spinners.
- Toasts belong to the window and can be triggered from any view or `Handle.Update` (at most 5 stacked, newest at the bottom). They never steal focus, paint above modals, stay clickable, expose `status` (or `alert` on errors) with text label and `toasts/t<N>/close` (`interact` `activate`), and reserve the root `toasts` scope. Test auto-dismiss with `ManualClock` + `w.Advance(5 * time.Second)` and middle-click close with `w.MiddleClick(id)`.
- In-page banners (`InfoBar`) sit inside layout flow for persistent notices (offline, misconfiguration, sync success):
  - Four severities: `InfoBarInformational` (`Accent` + `IconInfo`), `InfoBarSuccess` (`Success` + `IconCheck`), `InfoBarWarning` (`Warning` + `IconWarning`), and `InfoBarError` (`Danger` + `IconError`). Uses `Surface` fill and `Border` stroke with a 3 px start-edge accent bar (override with style setters if desired).
  - `Title` (bold, also semantic name; defaults to `Message` if empty) and wrapping `Message` sit horizontally; `Content` sits between message and buttons (last call wins; `nil` clears).
  - `Button` / `ButtonAction` (ID `action`, last wins) and `OnClose` (shows close button ID `close` labeled `"Dismiss"` when set) join normal Tab order. Visibility is entirely app-controlled: clicking close only fires `OnClose`, and Esc does not close it.
  - Semantics: `InfoBarError` uses `RoleAlert`, others `RoleStatus`; icon is decorative; RTL mirrors row and start bar; enter/exit fade uses `DurationFast`.

  | Aspect | InfoBar | Toast |
  | --- | --- | --- |
  | Placement | Inline in layout, pushes siblings | Floating at window bottom-end corner |
  | Lifetime | Stays until removed by app | 5 seconds by default |
  | Focus | Buttons join Tab order | Never takes focus |
  | Count | As many as app renders | Up to 5 stacked |
  | Relation to modals | Inside page, covered by modals | Painted above modals |

#### Split Panes

`Split` requires at least two panes, at least one of which is flexible. The workbench below puts sessions and changes on the sides with chat filling the middle, all resizable via dividers without storing widths in view state:

```go
ui.Split("workbench",
	ui.Pane("sessions", sessions).Size(240).MinSize(180).MaxSize(400).Label("Sessions"),
	ui.Pane("chat", chat).MinSize(360).Label("Chat"),
	ui.Pane("changes", changes).Size(320).MinSize(280).Label("Changes").Collapsible(),
)
```

- `Size(px)` requests fixed logical pixels; `Flex(weight)` distributes remaining space proportionally (`Flex(1)`, `Flex(3)` give 1/4 and 3/4). Weights are strictly relative; individual panes may have weight 0 (and saved zero weights work on new windows) provided at least one flexible pane has positive weight. Default is `Flex(1)`, and calling both `Size` and `Flex` keeps the last call. `Vertical()` stacks vertically so sizes refer to height. Panes are full-stretch column containers and can nest another `Split`.
- `MinSize` and `MaxSize` bound actual dimensions. Shrinking a window takes space from flex panes first before compressing fixed panes proportionally, clipping once all reach their minimums; enlarging restores fixed panes first before distributing surplus among flex panes up to their maximums.
- Uncontrolled by default: `Split` remembers dragged, key-adjusted, and Agent-adjusted values by pane ID (surviving temporary pane removal; switching fixed/flex resets the pane, and removing the whole `Split` drops its state).
- Setting `OnResize` makes a pane controlled: pass the desired pixel size to `Size` or weight to `Flex` each frame and write updates back in the callback for the next render. Dragging reports updates only for the two adjacent panes until either hits its bounds (pixels for fixed, weights for flex; a single flex pane keeps its own weight without reporting).

When controlled, write back both reported panes to keep other panes steady; accepting only one side or hitting compressed fixed bounds can cause neighboring panes to adjust.

To persist layout across launches without making panes controlled, load initial values from config and save in `OnResizeEnd`. Each reporting pane receives one `OnResizeEnd` on pointer release or drag cancel (even if unchanged), as well as after keyboard, Agent `set_value`, or accessibility adjustments (Enter toggles collapse; End or accessibility increment from collapsed only requests expand). Window resizing does not trigger it.

```go
ui.Pane("sessions", sessions).Size(cfg.Sessions).MinSize(180).
	OnResizeEnd(func(cx *ui.Cx, px float32) {
		cfg.Sessions = px
		save(cfg)
	})
```

Pane IDs are `<split>/<pane>` (e.g. `workbench/sessions/list`). Dividers take the preceding pane's name, e.g. `workbench/chat-divider` resizing `Changes`. Pane IDs must be unique within a `Split`, non-empty, and must not end in `-divider`. Panes with `Label` appear as `group` in the semantic tree; dividers have role `separator` labeled from their primary pane (e.g. `Resize Changes`, or unlabeled if the primary pane lacks a label).

Between a fixed and a flex pane, the fixed pane is primary; between two flex panes, the first is primary; between two fixed panes, the preceding pane wins before the first flex pane, the trailing pane wins after the last flex pane, or between flex panes an exclusively collapsible pane wins (otherwise the first). Every collapsible pane has an operable divider. Dividers highlight with theme hover color on hover and selection color while dragged (even past bounds), reverting on release. When Tab-focused, the focus ring draws inside the divider; arrows move 10 px in the arrow direction, and Home/End jump to min/max bounds. Agents set the primary pane's logical pixel size with `set_value`, and screen-reader increment/decrement adjust the same size. Semantics publish current value, `min`, and layout-dependent `max`.

**Collapsing fixed panes:** `Changes` above sets `Collapsible()`. Focusing `workbench/chat-divider` and pressing Enter toggles collapse. Dragging inward below half of `MinSize` (140 px here) snaps collapsed: pane width becomes 0 while divider, hidden inputs, and scroll offsets persist. Dragging back past the threshold expands to the dragged size (`>= MinSize`). Enter, End, expanding arrow keys, or accessibility increment restore the remembered size (pressing End again jumps to `MaxSize`; Home while collapsed finishes at the preserved size). Agent `set_value` uses the same collapse threshold, and dragging into collapse triggers `OnResizeEnd` with the pre-drag size. Rapid consecutive inputs within one frame (including collapse/expand) continue from recalculated row layout even across dividers.

Size and collapse can be controlled independently. By default `Split` remembers collapse state (`Collapsed(true)` sets initial state). To let menu commands toggle a pane, store collapsed state in the app and update it in `OnCollapse` (setting `Collapsed` programmatically does not trigger `OnCollapse`):

```go
ui.Pane("changes", changes).Size(320).MinSize(280).Collapsible().
	Collapsed(v.changesHidden).
	OnCollapse(func(cx *ui.Cx, collapsed bool) { v.changesHidden = collapsed })
```

**Migrating from the two-pane API:** move sizes, minimums, labels, and callbacks onto individual `Pane`s:

```go
// Legacy two-pane API (removed)
ui.Split("main", sidebar, content).Position(v.sidebarW).MinSizes(160, 320).Label("Sidebar width").
	OnResize(func(cx *ui.Cx, px float32) { v.sidebarW = px })

// Current multi-pane API
ui.Split("main",
	ui.Pane("sidebar", sidebar).Size(v.sidebarW).MinSize(160).Label("Sidebar").
		OnResize(func(cx *ui.Cx, px float32) { v.sidebarW = px }),
	ui.Pane("content", content).MinSize(320),
)
```

Update paths in tests and Agent scripts accordingly: `main/divider` becomes `main/sidebar-divider`, and `main/list` becomes `main/sidebar/list`; element state keyed by the old IDs resets when paths change.

## 7. Actions & Shortcuts

```go
var (
	AddTodo    = ui.NewAction("todo.add", ui.Mutate)
	ToggleTodo = ui.NewActionOf[int]("todo.toggle", ui.Mutate)
)

root := ui.Div().ID("todo").
	On(AddTodo.Handle(func(cx *ui.Cx) error { … })).
	On(ToggleTodo.Handle(func(cx *ui.Cx, id int) error { … }))

ui.Button("add", "Add").Action(AddTodo)
ui.Checkbox("done", it.Done).Action(ToggleTodo.With(it.ID))
// Menu item Keys also work as shortcuts (active under Linux and headless without a native menu bar),
// so there is no need to register them again with BindKeys.
// Keys without mod/ctrl (e.g., "delete", "alt-left") are not handed to macOS native menus so they don't steal typing keys.
app.SetMenus(ui.Menu{Title: "Tasks", Items: []ui.MenuItem{{Title: "New", Keys: "mod-n", Action: AddTodo}}})
app.BindKeys(ui.Key("mod-k", Search))                       // Shortcuts outside menus; mod = Cmd on macOS / Ctrl on Linux
// Key names: single printable character ("mod-,", "mod-shift-.", "alt-ß") or named keys
// enter escape tab backspace delete insert space up down left right home end pageup pagedown menu f1…f12;
// modifiers: mod shift alt ctrl cmd.
// Write unshifted characters for shifted punctuation: "shift-/" instead of "?". Invalid key names ("esc", "pgup")
// never trigger: BindKeys, SetKeyBindings, and SetMenus return an error and report to app.OnError (stderr by default),
// while the remaining valid bindings stay active.
```

- Dispatch path: walks from the triggering element (or focused element; or the root element when nothing is focused) up the ancestor chain to the first matching handler.
- Contextual actions: attach handlers to the element itself—for example on each card
  `.On(MoveUp.Handle(func(cx *ui.Cx) error { return v.move(card.ID, -1) }))`. Shortcuts and menus dispatch from the focused element along its ancestor chain, so a "Move Card Up" menu item needs no arguments and moves whichever card holds focus.
- Errors returned by handlers are reported (`app.OnError`, printed to stderr by default), and Agent invocations receive `failed`.
- When user input fails validation (and you have already shown an error in the UI), return `fmt.Errorf("%w: amount must be greater than 0", ui.ErrInvalidInput)`: the action still fails and Agent callers receive `failed` with your message, without reporting an unexpected error to `OnError`.
- Capability levels: `ui.Read < ui.Interact < ui.Mutate < ui.Sensitive`, governing which actions an Agent session can invoke.
- Action scoping: action declarations are managed per `*ui.App` instance (no global registry). Actions mounted in an active tree via `.Action` / `.On` / `Menu` / `Toolbar` / `Dialog` / `InfoBar`, registered via `SetMenus` / `BindKeys` / `NewTray`, or explicitly registered via `app.RegisterActions(actions...)` are tracked automatically by that `App` (same-name distinct instances within the same `App` report to `app.OnError`); closing a window automatically unregisters actions only mounted in that window.

### Customizable Shortcuts

```go
k, err := ui.ParseKeystroke("mod-shift-k")      // Parse user config; returns error rather than panicking
k.String()                                      // "mod-shift-k": portable saved format (mod means Cmd on macOS, Ctrl on Linux)
app.KeystrokeLabel(k)                           // "⇧⌘K" (macOS) / "Ctrl+Shift+K" (follows App.Strings) for display
json.Marshal(settings)                          // Keystroke implements TextMarshaler; empty string is zero value (unset)
app.SetKeyBindings(k.Bind(Search), ui.Key("mod-j", Jump)) // Replaces BindKeys bindings; call SetMenus to change menu item keys
app.KeyBindings()                               // App's BindKeys and keyed menu items (KeyUse: Keys, Action, Menu)
app.KeyUses(k)                                  // All uses of key k, including built-in framework uses (KeyUse.Builtin, e.g. "text editing")
app.KeyConflicts()                              // Keys used by multiple bindings/menus, shadowed by macOS standard menus (Quit, Close Window…), or blocking Windows Alt+F4 / Alt+Space
if e.Key == ui.KeyEscape { … }                  // Named keys have constants (KeyEnter, KeyLeft, KeyF5…); printable keys are strings like "k"
```

- Recording: add `.RecordKeys(func(cx *ui.Cx, k ui.Keystroke) {…})` to your "Press new shortcut" element (automatically focusable) and call `ref.Focus(cx)` when starting. While it or a descendant holds focus, every keystroke goes solely to `fn`: text inputs, `OnKeyDown`, shortcuts, menus (including macOS `⌘Q`, `⌘W`, etc.), and defaults like Tab/Escape do not receive it; lone modifier presses and auto-repeat are not reported, and OS-reserved combinations (app switching, input source switching) are never delivered. Attach it only while recording, and let `fn` decide when to finish (e.g., Escape to cancel). Recording starts on the frame the element appears and gains focus: real-window automation must wait a frame after clicking "Start recording" before sending keys (headless `Click` already waits through frame processing).
- Conflicts: reported, not blocked. Apply the new key first and inspect `KeyConflicts()` for it; most built-in entries in `KeyUses(k)` only apply in specific contexts (editing keys inside text fields, arrows inside lists), so showing a warning notice is usually sufficient. See `examples/notes/shortcuts.go` for a full example.
- Not provided: multi-key chords (such as `Ctrl-K Ctrl-S`), focus-area-conditional bindings, global OS hotkeys, physical keycode bindings, or a built-in shortcut settings UI/storage schema (owned by the app).

### Back & Forward

Use `ui.NavigationHistory[T]` for in-app navigation history with back/forward stacks, bound to actions triggered by platform-conventional shortcuts and toolbar buttons:

```go
var (
	Back    = ui.NewAction("nav.back", ui.Interact)
	Forward = ui.NewAction("nav.forward", ui.Interact)
)

type Browser struct {
	history ui.NavigationHistory[Page] // Zero value is usable with zero-value Page; use ui.NewNavigationHistory(home) for a non-zero initial page
}

func (b *Browser) Render(cx *ui.Cx) ui.Element {
	return ui.Div().ID("browser").Column().
		On(Back.Handle(func(cx *ui.Cx) error { b.history.Back(); return nil })).
		On(Forward.Handle(func(cx *ui.Cx) error { b.history.Forward(); return nil })).
		Child(ui.Row().Gap(4).Child(
			ui.Button("back", "").Icon(ui.IconChevronBackward).Label("Back").
				Action(Back).Disabled(!b.history.CanGoBack()),
			ui.Button("forward", "").Icon(ui.IconChevronForward).Label("Forward").
				Action(Forward).Disabled(!b.history.CanGoForward()),
		))
}

// Bind platform-conventional shortcuts at startup (Cmd+[ / Cmd+] on macOS, Alt+Left / Alt+Right on Windows and Linux)
backKey, forwardKey := "alt-left", "alt-right"
if runtime.GOOS == "darwin" {
	backKey, forwardKey = "mod-[", "mod-]"
}
app.BindKeys(ui.Key(backKey, Back), ui.Key(forwardKey, Forward))
```

- A zero-value `NavigationHistory[T]{}` is immediately usable, starting with the zero value of `T` as current item. For a non-zero start page, use `ui.NewNavigationHistory(initial)` (or call `Replace(initial)` on a zero value); use `Reset(initial)` to clear back/forward stacks when switching workspaces or reloading root state.
- Entry count is unlimited by default. Long-running apps or heavy items can call `h.SetMaxEntries(n)` (e.g., `100`) to cap total retained entries (oldest back entries are dropped first, always keeping the current entry); `h.MaxEntries()` queries the current limit (`0` means unlimited), and passing `n <= 0` restores unlimited retention. `Reset` preserves the configured limit.
- History list and multi-step jumps: inspect oldest-to-newest with `h.Len()`, `h.Index()`, `h.At(i)`, and the zero-allocation iterator `h.All()` (useful for a long-press or right-click history dropdown on Back/Forward buttons), and jump directly via `h.Go(delta)` or `h.GoTo(i)` (retains all entries; returns `false` if out of bounds or unchanged).
- Removing stale entries: when closing a document or deleting a record, use `h.RemoveAt(i)` or `h.RemoveFunc(match)` to prune stale entries in place (`Len() == 1` keeps the single entry; if `RemoveFunc` matches all entries, the original current entry is retained; removing the current entry prefers stepping back to the previous entry; do not reentrantly mutate `h` during `All()` iteration or `RemoveFunc` callbacks):

```go
// Build a multi-step jump list and clean up history entries when closing a file
for i, page := range b.history.All() {
	if i == b.history.Index() { … } // Mark current entry; call b.history.GoTo(i) when selected
}
b.history.RemoveFunc(func(p Page) bool { return p.ID == closedID })
```

- `Push(v)` clears any forward stack past the current cursor (matching browser history); `Replace(v)` swaps only the current entry while preserving both stacks; `Back()`, `Forward()`, `Go()`, and `GoTo()` return `false` without mutating state when at boundaries or unchanged.
- Use `IconChevronBackward` or `IconArrowBackward` for Back buttons (`IconChevronForward` or `IconArrowForward` for Forward buttons) so icons mirror automatically in RTL layouts; when the button text is empty, always set `.Label("Back")` for accessibility and Agents.
- macOS avoids `alt-left` / `alt-right` because Option+Arrow moves the caret by word inside text inputs and would be consumed by text editing while an input is focused.
- Mouse side back/forward buttons, Android back gesture, iOS edge-swipe back, and Web browser history integration will connect to the same action path as those backends land.

## 8. Focus & Keyboard

`ui.Dialog` and `ui.Overlay(id)` are modal: while visible, pointer input and focus are trapped inside the modal; shortcuts, menus, and Agent `invoke` only dispatch actions bound in (or handled inside) the modal so content behind it cannot be triggered accidentally. When a modal opens, it saves the currently focused element and restores focus to it on close if that element still exists and is focusable.

**When Overlays Close** (`OnDismiss` on `Anchored`, `Popover`, `Select`, and `Menu`; tooltips are unaffected): pressing the pointer outside the overlay, pressing Esc (closes the topmost layer), and **non-pointer actions originating outside the overlay**—Agent `activate` / `toggle` / `set_value` / `focus` / `context_menu` on outside elements, `invoke` targeting outside the overlay, accessibility `press`, keyboard Enter/Space activating an outside focused element, or moving focus outside (Tab, `cx.Focus`, Agent, accessibility)—all invoke `OnDismiss` just like an outside click. `Popover` is an exception for **focus moves**: moving focus out via Tab, `cx.Focus`, Agent, or accessibility does not dismiss a `Popover` (while outside activations and value changes still close it just like outside clicks). Pressing the pointer on the trigger element closes the overlay and primary press swallows only that activation while handling focus and selection normally; clicking outside both closes the overlay and moves focus to the pressed location. When `Trigger` is declared on an overlay, keyboard/Agent/accessibility activations of the trigger also only close the overlay, while the trigger and its descendants count as inside the overlay for focus moves and other non-pointer actions. When no `Trigger` is declared, the declaring element and its descendants count as inside for non-pointer actions, keeping e.g. an autocomplete dropdown open while focus stays in its input. `cx.Focus` targeting an element that only appears on the next frame, untargeted `invoke`, and shortcuts leave the overlay open. `OnDismiss` is invoked at most once per frame.

Tab / Shift-Tab moves focus in tree order (`RadioGroup` stops only on the selected item, with arrow keys moving inside the group); a non-modal `Popover` splices into Tab order immediately after its trigger subtree (or at its declaration point if untethered) and Tab/Shift-Tab exits without closing the popover; setting `FocusOnOpen(true)` moves focus into the first focusable item upon opening (or the popover container if none exist), and closing via `Esc` or programmatically returns focus to a focusable trigger first (or otherwise the pre-open focused element) when focus is still inside, leaving focus untouched if already outside; use `Dialog` when a modal focus loop is needed. Enter / Space activates focused buttons or checkboxes; Escape clears focus.
Keyboard-driven focus moves (Tab, `cx.Focus`, Agent, and accessibility focus) automatically scroll the element into view; pointer clicks do not scroll.
Key handling order: `OnKeyDown` on the focused element and its ancestors (innermost to outermost) → app shortcuts (`BindKeys`, menus) → built-in default behavior (Tab, Enter/Space activation, Escape, `RadioGroup` arrows, scroll keys). While a Dialog is open, neither key events nor wheel events reach content behind it.
When a text field holds focus, editing keys (characters, arrow keys, Enter submit, `mod-a/c/x/v/z`, etc.) are consumed by the field and do not reach shortcuts; a single-line `TextField` without `OnSubmit` or `Action` passes `Enter` up to ancestor `OnKeyDown` (matching HTML implicit form submission, which `Dialog` uses for confirmation). Escape is an exception: it passes through shortcuts and ancestor `OnKeyDown` first (for instance so an `Overlay` dialog closes on Escape) before clearing focus if unhandled.
Handle key events with `.OnKeyDown(func(cx *ui.Cx, e ui.KeyEvent) bool {…})` (fires when focus is on the element or any descendant).

**Typeahead** (`Select`, `Menu`, `List` with `Typeahead`, `Table` with `OnSelect`): while focus is on the control, typing letters jumps to the next item starting with the typed prefix (case-insensitive, leading whitespace ignored). Characters typed within 1 second append to the prefix; repeating the same letter cycles among items starting with it; if nothing matches, selection does not move. Space does not start a prefix (it activates or opens as usual) but can continue an active prefix. Only printable characters without Ctrl/Cmd/Alt participate. `Select` and `List` select the matched item immediately (like `↑`/`↓`), whereas `Menu` moves the highlight only. For `List`, matching strings come from the `Typeahead` callback rather than row elements because off-viewport rows are not built.

### Focusing & Scrolling in Code: Use `ui.Ref`

To focus or scroll an element programmatically, **use `ui.Ref` instead of piecing together full ID strings**. A full ID is the path of all ancestor IDs, so wrapping a view inside `Split("main", …)`'s `content` pane or moving UI across views changes `"app/work/query"` into `"app/main/content/work/query"` and silently breaks hard-coded strings; a `Ref` follows its element automatically.

```go
type Search struct {
	query string
	field ui.Ref // Zero value usable; store on view (pointer) or model
	lines ui.Ref
}

// Attach in Render (every element type supports .Ref; elements still need IDs):
ui.TextField("query", s.query).OnChange(func(cx *ui.Cx, v string) { s.query = v }).Ref(&s.field)
ui.List("lines", model, row).RowHeight(22).Grow(1).Ref(&s.lines)

// In any handler (works across any view in the same window):
s.field.Focus(cx) // Equivalent to cx.Focus(fullID)
s.lines.ScrollToIndex(cx, i, ui.ScrollOptions{}) // Scroll list to row i
s.field.ScrollIntoView(cx, ui.ScrollOptions{})   // Scroll into view
s.lines.ScrollTo(cx, float32(math.Inf(1)), ui.ScrollOptions{Smooth: true})
```

- Requests take effect on the next frame, so the target can be added in the very same handler (e.g., opening a dialog and focusing an input inside it); if no element has that `Ref` attached on the next frame (deleted, unrendered, or placed in another window) or the element cannot be focused, it reports to `OnError` just like `cx.Focus`.
- `r.ID()` returns the element's full ID from the last rendered frame (or `""` if absent), letting tests call `w.Click(v.save.ID())` or `w.Focus(v.field.ID())`.
- A `Ref` can be attached to at most one element per frame; attaching it twice is a build error (like duplicate IDs). Inside a `List` row builder, attach only to the target row (e.g. `if it.ID == v.editing { field.Ref(&v.editField) }`), and use the list's own `Ref` for `ScrollToIndex`. Many homogeneous items (e.g. Kanban cards) can use `map[int]*ui.Ref` (see `examples/kanban`).
- A `Table`'s `Ref` points to its row list (`<table>/rows`), which is the part that receives focus and supports `ScrollToIndex`.
- Do not copy an already-attached `Ref` (`go vet` warns via `copylocks`-style checks if copied incorrectly): attach and use the same struct field directly.

String IDs remain important: they key persistent element state (scroll offsets, text editor state) and identify elements in the semantic tree, Agents (`act` targets), accessibility, and tests (`w.Click("todo/items/1/done")`). `cx.Focus(id)`, `cx.ScrollIntoView(id, opts)`, `cx.ScrollToIndex(listID, i, opts)`, `cx.ScrollTo(id, y, opts)`, and `cx.ID(path)` (view-relative path) all work as before, and typos report suggested full ID matches on the next frame.

#### Smooth Scrolling

All three scroll methods on `Cx` and `Ref` take a required `ui.ScrollOptions`. The zero value jumps immediately on the next frame; `Smooth: true` animates with timing derived from distance and the current theme. With Reduced Motion enabled, both reduced presets settle within the next committed frame. Headless windows without a manual clock also settle immediately.

```go
s.lines.ScrollToIndex(cx, i, ui.ScrollOptions{
	Smooth: true,
	OnSettled: func(cx *ui.Cx) { s.status = "Reached row" },
})
```

`OnSettled` fires once asynchronously on the UI thread after the settled frame commits. If a wheel scroll, trackpad gesture, scrollbar drag, or keyboard scroll takes over mid-flight, scrolling continues from the last presented offset; replaced, interrupted, or invalidated requests do not invoke `OnSettled`.
`ScrollIntoView` reveals the target through any nested scroll containers and calls `OnSettled` only after every involved container settles. `ScrollToIndex` tracks the target row key and may run a short adjustment once actual variable row heights are measured.
`ScrollTo` also positions `TextArea` and `Editor` viewports, overriding any caret-follow scroll queued earlier in the same frame.
Every presented intermediate frame along the scroll path updates hit-testing, focus, and Agent/accessibility bounds.

`OnScroll` fires at most once per container per committed frame whenever the container first appears or its offset, content extent, or viewport changes. By default, `StickToBottom` yields to an active smooth scroll request, tracks growing content while targeting the bottom edge, and remains pinned once settled. Scrolling away from the bottom pauses tailing; scrolling back to the bottom resumes it.

#### Scrollbars

Custom-painted overlay scrollbars sit inside the viewport without altering layout. Visibility defaults to the system preference on macOS, Windows, Linux X11, and native Wayland. On Wayland, ambi reads GNOME's `overlay-scrolling` boolean via the Settings portal and updates live when changed.
Windows falls back to auto-hide when no preference is readable; Linux without a valid setting, as well as Web and default headless windows without platform preference providers, keep scrollbars visible whenever an axis overflows.

When auto-hiding, initial overflow, active scrolling, or pointer entry into the 10-logical-px scrollbar track reveals the corresponding axis. Hovering or dragging keeps it shown; after 800 ms idle, it fades out.
Fully hidden thumbs pass clicks through. macOS Reduced Motion preserves fade transitions, whereas platforms with instant-motion presets hide directly after the same 800 ms idle timeout. Scroll range, keyboard scrolling, Agent actions, and accessibility match the container itself.

Use `ScrollbarVisibility` to set both axes at once, or `ScrollbarVisibilityX` / `ScrollbarVisibilityY` per axis. Settings apply only to the current container, and state styles can override a single axis.

```go
ui.Div().ID("viewport").OverflowScroll().
	ScrollbarVisibilityX(ui.ScrollbarVisibilityHidden).
	ScrollbarVisibilityY(ui.ScrollbarVisibilityAutomatic)
```

- `ScrollbarVisibilityAutomatic` follows the system default.
- `ScrollbarVisibilityHidden` overrides the system preference to hide thumbs and tracks. Because pointer users lose the drag thumb, ensure an obvious alternative scroll affordance (such as Previous/Next page buttons) when using it.
- `ScrollbarVisibilityVisible` forces scrollbars visible whenever overflowing, overriding system preference; reserve it for places requiring persistent position indicators.

Call `cx.FlashScrollbars(id)` (full ID) or `ref.FlashScrollbars(cx)` inside an event handler to hint scrollability on the next frame.
Any overflowing axis set to auto-hide flashes briefly and hides after 800 ms idle under the current Reduced Motion setting. Passing a `Table` ID, its `rows` ID, or its `Ref` flashes both axes together.
`Tabs` hides its horizontal scrollbar by default; restore system behavior with `ScrollbarVisibilityX(ui.ScrollbarVisibilityAutomatic)`.
`TextArea` and `Editor` only expose vertical scrollbars, configurable via `ScrollbarVisibilityY` and `FlashScrollbars`.

## 9. Testing (Headless Window)

```go
w := ui.NewHeadless(&Counter{}, ui.HeadlessOptions{Width: 360, Height: 240})
defer w.Close()
w.Click("inc")                    // Runs real hit-testing; returns an error if occluded or invisible
w.Type("Buy milk"); w.Press("enter"); w.Press("mod-a")
n := w.Find("todo/items/1/done")  // Semantic node: Role, Label, Value, Checked, Disabled…
w.DoubleClick(id); w.RightClick(id); w.Clipboard()
w.HoverAt(x, y); w.LeaveWindow()   // Move pointer without pressing (hover styles, OnPointerMove); leave window
w.Drag(x0, y0, x1, y1)            // Press, step across points, release
w.PressAt(x, y); w.MoveAt(x, y); w.ReleaseAt(x, y) // Stepped drag (e.g., send w.Press("escape") mid-drag)
w.ClickWith(id, ui.ModCmd)        // Click while holding modifiers; handler reads cx.Modifiers()
img, err := w.Screenshot()        // Offscreen GPU render (requires wgpu-native and a GPU/software renderer)
c := w.Agent()                    // In-process Agent v2 client
err = w.Dispatch(Search.With("q")) // Dispatch action from focused element like a shortcut; returns handler error
```

`HeadlessOptions{ManualClock: true}` + `w.Advance(d)` tests intermediate animation frames deterministically.

Title-bar layouts can be tested by simulating areas via `HeadlessOptions`:

```go
w := ui.NewHeadless(&Workspace{}, ui.HeadlessOptions{
	Width: 800, Height: 520,
	TitleBar:     ui.TitleBarOverlay,
	TitleBarArea: ui.TitleBarArea{Height: 40, LeftInset: 80},
})
defer w.Close()
```

- `TitleBar` selects Standard or Overlay. With `TitleBarOverlay`, `cx.TitleBarArea()` returns `TitleBarArea` verbatim.
- `PlaceWindowControls` corresponds to the window option of the same name. Set `true` to test app-placed window controls and populate any remaining platform insets as needed; headless windows render no native buttons.
- Leave `TitleBarArea` at its zero value to test Overlay fallback behavior.

**Always check `w.Errors()`**: when a build or paint error occurs (such as invalid chart options), the frame is dropped and the previous frame stays presented; if the very first frame errors, the window stays blank, `Find` finds nothing, and tests fail with "no element". Checking `w.Errors()` right after opening and after each step surfaces the root error immediately.

`Click`, `Press`, and `Type` wait until frame processing finishes, but do not wait for background work launched via `Handle.Go`; call `w.Settle()` to observe background completion.
A `Handle` is bound to its window: once the window closes, `Update`/`Go` results sent to it are discarded—for data that must outlive the window, write into your own locked model in the goroutine first and notify the UI via `Update`.

Run background tasks with `cx.Handle().Go(func() func(cx *ui.Cx) {…})`: the outer function runs in a new goroutine and its returned callback runs back on the UI thread. While any such task is in flight, the window counts as busy: `w.Settle()` and Agent `wait {idle: true}` wait for it without custom test hooks, whereas Agent `wait {stable: true}` does not wait and `observe` reports `busy`/`tasks`. (`Handle.Update` only posts work and does not mark busy.) `NewHeadless` also waits for tasks started during the initial render before returning.

For background work superseded by newer actions (search, filtered reload, pagination), use `cx.Task(key, func(ctx context.Context) func(cx *ui.Cx) {…})`: launching a new task with the same `key` on the same view cancels the previous task's `ctx` and drops its callback so only the latest result applies. Call `cx.CancelTask(key)` to cancel manually and `cx.TaskRunning(key)` to inspect; tasks also cancel when the window closes or the view leaves the window. Passing `ctx` into HTTP requests or DB queries aborts in-flight I/O as well. A canceled task immediately stops counting as busy so `Settle` and `wait idle` do not wait for it. Use `Handle.Go` for one-shot work that should not be canceled.

- Menus and global shortcuts: extract the setup callback passed to `ui.Run` in `main` into a reusable function and call `w.Run(setup)` in tests.
- Only elements with an ID or role (plus text, images, and controls) appear in the semantic tree; wrapper `Div`s with neither ID nor role flatten out and promote their children directly.
- Multi-window: `OpenWindow` returns `*ui.Window` (`Activate()` raises an open window, plus `Close()`, `SetTitle`); `WindowOptions.OnClosed` runs when the window closes for any reason. Windows opened by an app via `cx.App().OpenWindow(…)` are accessible in tests via `w.Windows()` (sharing the same `App` and UI thread, e.g., `ws[1].Click(…)`, `ws[1].Title()`). When multiple windows show shared data, call `cx.NotifyView(v)` after edits to re-render across every window displaying `v`. Use `w.Window()` for the headless window handle and `w.Active()` to inspect `Activate` state.
- Scroll position is keyed by element ID: swapping content inside the same scroll container (like switching chat threads) preserves scroll offset. Give the scroll container a content-keyed ID (`"messages-"+id`) to keep separate positions, or call `cx.ScrollTo(id, float32(math.Inf(1)), ui.ScrollOptions{})` to jump to the bottom.
- Close confirmation: `WindowOptions{OnCloseRequest: func(cx *ui.Cx) bool {…}}` returns `false` to prevent closing (e.g., show an "Unsaved changes" dialog and call `cx.Window().Close()` upon confirmation); in tests use `HeadlessOptions.OnCloseRequest` and `w.RequestClose()`.
- Misspelled IDs include full-path suggestions in the error (`did you mean "budget/summary/total"?`).
- Select dropdowns: open with `w.Click("form/category")` (option IDs are `form/category/options/opt<N>`); Agents can pass the option text directly via `set_value` (available options are listed in the semantic node's `Options`).

### Profiling Diagnostic Builds

Build the app with `go build -tags ambi_metrics` and set `AMBI_PROFILE` to an output directory at runtime. Each process creates a subdirectory under it.
On clean exit, `run.txt` records `startup_ms` from OS process creation to the first successful present of the first window, alongside `startup_before_profile_ms` and `startup_after_profile_ms` split at profiling init; apps launched via `ui.Run` also emit four-bucket attribution and timeline breakdown keys (`startup_pre_go_ms` with `startup_pre_ui_init_ms` and `startup_ui_init_to_run_ms`, `startup_single_instance_ms`, `startup_platform_ms`, `startup_fonts_ms`, `startup_app_ms`, `startup_platform_run_ms`, `startup_setup_ms`, `startup_window_ms`, `startup_first_frame_wait_ms`, `startup_first_frame_ms`, and first-frame `startup_first_frame_{ui,build,layout,paint,acquire,render}_ms`).
All fields are in milliseconds; OS process spawn timestamps currently cover macOS, Linux, and Windows (gracefully keeping in-process buckets when unavailable).
Run `go run ./internal/cmd/profile-summary <run-subdir>` to print the four-bucket summary, ordered timeline table, sum check, and other profile samples.

### Layout Debug Overlay

Default builds on platforms supporting process environment variables (desktop macOS/Linux/Windows and iOS Xcode Schemes) support overlaying layout bounds on top of the rendered scene via `AMBI_DEBUG_LAYOUT` (case-insensitive, trimmed), without rebuilding or changing layout, hit testing, semantics, or idle frame behavior:

| Value | Effect |
| --- | --- |
| unset / `""` / `0` / `off` | Disabled (default, zero scene primitives added) |
| `1` | Recommended preset: `bounds,clip,zero` |
| `all` / `box` | Full box overlay: `bounds,clip,zero,padding` |
| `bounds` | Outer 1 physical-pixel borders: cyan for `Div` containers, magenta for leaf nodes (`Text`/`Image`/`Icon`/`TextField`/`WebView`), amber for anchored layer roots. Coinciding anonymous zero-padding non-clipping `Div` wrappers are deduplicated, and `presentational` subtrees are dimmed |
| `clip` | Orange viewport borders for scrollable and `OverflowHidden` containers |
| `zero` | Red collapse markers (`4×4` px dot when both dimensions are `0`, `2 px` strip when one dimension is `0`) for non-hidden zero-size nodes |
| `padding` | Translucent green 4-strip fills between each node's padding box and content box |

Atomic flags can be combined with commas (for example, `AMBI_DEBUG_LAYOUT=bounds,padding go run ./examples/gallery`). Unknown or malformed tokens disable the overlay and report one diagnostic message listing valid values via `app.OnError` (stderr by default) without blocking startup. The overlay renders in live windows, `Headless.Screenshot()`, and Agent screenshots alike; `.Private()` elements draw only their own outer border and do not recurse into private descendants so redacted screenshots stay clean.

## 10. Agent

Launch any ambi app with `AMBI_AGENT=stdio` (or `AMBI_AGENT=unix:/tmp/app.sock` to attach anytime; supported on macOS, Linux, and Windows `AF_UNIX` obeying directory DACLs) to drive it over JSON Lines; CLI helper: `go run ./cmd/ambi-agent -socket /tmp/app.sock tree` (or `windows` to list windows).
Agent protocol v2 flow: send `hello` to handshake and retrieve active `actions` allowed by the session capability → query open windows and `tray_panel` instances at runtime via `windows` → `observe` to get the semantic tree and revision → `act` (`activate` / `focus` / `set_value` / `toggle` / `scroll_to` / `context_menu` / `select` / `deselect` / `expand` / `collapse`) or `invoke` (named action; parameterized `ActionOf` requires a valid `arg`) → `wait` → `screenshot`.
Hidden windows (including collapsed `tray_panel` surfaces) allow `observe` and `screenshot`; `act` and `invoke` on them are gated by `App.SetAgentHiddenWindowCapability` (default `read`).
`focus` requires `interact`. Navigable `List`, `Table`, and `Tree` rows can be focused directly, while plain `Table` cells forward focus to their containing row. Navigation behaves like unmodified arrow keys and selects the target row when selection is enabled. `GridView` cells retain independent focus and selection.
`activate` / `toggle` require the capability declared by the element's bound action; `set_value` always requires `mutate`. Row `select` (plus `deselect` on multi-select lists) and tree `expand` / `collapse` require only `interact` and no-op if already in the target state; other nodes carrying `expanded` (menu buttons, etc.) treat `expand` / `collapse` as `activate` when state differs. If an `interact`-level session needs to adjust filters, expose an explicit `ui.Interact` action (e.g., `files.filter`) for `invoke`.
`observe` with `max_depth: 1` returns only the root and its direct children.
During slow background loads (queries taking seconds), the app keeps rendering frames normally: `wait {stable: true}` only waits for frame stability and returns immediately while `observe` reports `busy: true` / `tasks`; wait for completion with `wait {idle: true}` and an appropriately long timeout.
In the CLI, `tree`, `observe`, `act`, and `screenshot` wait only for frame stability by default (`tree` prints `busy` on the header line); pass `-wait-tasks` to also wait for background tasks, `wait` always waits for background tasks, and `-timeout 60s` adjusts the timeout.

Sensitive content: `.Secure()` password inputs never report values to any session, and `set_value` requires the `sensitive` capability (grant only to explicitly trusted Agents via `app.SetAgentCapability(ui.Sensitive)`). `.Private()` elements and their subtrees (including anchored popovers, dropdowns, and tooltips they open) strip labels, values, and options from `observe` (`private: true`, keeping role, ID, bounds, states, and actions for navigation/clicks) and mask the element bounds with solid color in `screenshot` for sessions below `sensitive`; `sensitive` sessions see everything. Detached overlays placed elsewhere (custom root overlays, `Overlay`, notifications) must declare `.Private()` themselves (`ContextMenu` / `Menu` inherit from the opening element). Handler errors are returned verbatim to the Agent—never put secrets in error strings.
See full test examples in `e2e/e2e_test.go` and `examples/todo/todo_test.go`.

## 11. Common Errors

| Symptom | Cause / Fix |
| --- | --- |
| `interactive element needs an ID` | Add `.ID()` to any `Div` with `OnClick`/`Action`/`OnDrag`/`OnPointerMove`/`OnWheel`/`OnSizeChange`/`OnVisibilityChange`, etc. |
| `scroll container needs an ID` | Scroll containers require an ID to persist scroll position |
| `duplicate element ID` | Sibling ID collision in the same scope; scope list rows by item key instead of building flat global IDs |
| List pushes following elements off-screen | Give the list `.Grow(1)` (sets basis 0 automatically) or a fixed `.Height()` |
| Text squeezes buttons in a row | Put `.Truncate().Grow(1)` on the text; buttons default to non-shrinking |
| Text input loses focus when a button is clicked | Expected behavior; call `v.field.Focus(cx)` (`Ref`) in the handler |
| Wrapping a container breaks `cx.Focus("…")` with `no element` | Full IDs include all ancestor IDs; use `ui.Ref` instead (Section 8) |
| `Ref attached to two elements` | Attach each `Ref` to at most one element per frame (e.g., only the active `List` row, or one `Ref` per item) |
| State changed but UI did not update | Mutated outside a handler: call `cx.Notify()` or use `Handle.Update`; run with `AMBI_VERIFY_NOTIFY=1` to catch missed views (Section 2) |
| `chart "id": Curve has no effect: no Lines or Areas layer` | Chart-level option has no layer using it: remove it or add the corresponding layer (Section 6, "Charts") |
| Blank window / `Find` locates nothing in tests | Frame error on first render (e.g., invalid chart option) left previous frame empty: inspect `w.Errors()` or stderr |
| Layout overflows, clips unexpectedly, or collapses to `0 px` | Run with `AMBI_DEBUG_LAYOUT=1` (or `AMBI_DEBUG_LAYOUT=all` to include padding strips) to inspect container, leaf, clip-viewport, and zero-size markers (Section 9) |

<a id="gpu-troubleshooting"></a>

### GPU Troubleshooting

ambi initializes the GPU lazily when the first window (or tray popover panel) opens. If GPU initialization fails or the GPU device is lost beyond bounded recovery, the framework delivers `*ui.GPUError` to `app.OnError` (stderr by default), shows a native non-GPU error dialog on desktop platforms according to policy, closes all windows, and returns `*ui.GPUError` from `ui.Run` instead of leaving a blank window running with exit code 0.

**Handling Errors by Stage and Controlling Error Dialogs**

`*ui.GPUError` implements `Unwrap()` and matches `errors.Is(err, ui.ErrNoRenderer)`, distinguishing five stages via `Stage`:

| Constant | Meaning | Common Action |
| --- | --- | --- |
| `ui.GPUStageLibrary` | Matching `wgpu-native` shared library not found / failed to load (or instance creation failed) | Run `go run ./cmd/ambi-dependencies install -components wgpu` or set `AMBI_WGPU_LIB` |
| `ui.GPUStageAdapter` | No usable GPU adapter on the active backend, or no candidate meets filter/surface requirements | Check GPU drivers, Vulkan ICD (`vulkaninfo --summary`), `AMBI_GPU_ADAPTER`, or install software driver (Mesa lavapipe / Windows WARP) |
| `ui.GPUStageDevice` | Adapter found, but logical device, queue, or shader pipeline creation failed | Update drivers; capture diagnostics with `AMBI_GPU_INFO=1` & `AMBI_GPU_LOG=warn`, or try `AMBI_GPU_ADAPTER=software` |
| `ui.GPUStageSurface` | Window native surface creation, configuration, or present failed | Check display server / compositor setup; on Linux compare `AMBI_WINDOW_BACKEND=x11` vs `wayland` |
| `ui.GPUStageDeviceLost` | Runtime GPU device loss remained unrecoverable after bounded recovery (including software fallback) | Follow the recovery policy & driver diagnostics below |

```go
if err := ui.Run(ui.AppOptions{}, func(app *ui.App) {
	// Disable the native startup dialog for headless services, custom launchers, or integration tests:
	app.SetGPUErrorDialog(false)
	app.OpenWindow(ui.WindowOptions{Title: "App", Width: 800, Height: 600}, root)
}); err != nil {
	var gpuErr *ui.GPUError
	if errors.As(err, &gpuErr) {
		fmt.Fprintf(os.Stderr, "GPU failed at stage %s: %v\n", gpuErr.Stage, gpuErr)
	}
	os.Exit(1)
}
```

- On desktop platforms with visible windows, a native alert dialog displays by default (macOS `NSAlert`, Windows `MessageBoxW`, Linux probing `kdialog`/`zenity` with a 60 s timeout and stderr fallback if missing); alerts are suppressed automatically for headless windows (`ui.NewHeadless`), `go test` processes, unattended `AMBI_AGENT` mode, `Hidden: true`-only runs, `app.SetGPUErrorDialog(false)`, or `AMBI_GPU_ERROR_DIALOG=0`.

**Diagnostic and Adapter-Selection Environment Variables**

| Variable | Values & Effect |
| --- | --- |
| `AMBI_GPU_INFO=1` | Prints a version-1 structured diagnostic report to `stderr` (window backend, chosen adapter, surface format/present mode, candidate list with skip/failure reasons, `AMBI_*` vars, and error stage)—attach this output to bug reports |
| `AMBI_GPU_LOG` | `error`, `warn`, `info`, `debug`, `trace`: enables and forwards `wgpu-native` internal logs to `stderr` (disabled by default with no callback registered) |
| `AMBI_GPU_ADAPTER` | `auto` (default: low-power hardware first → virtual GPU → software fallback, up to 4 candidates), `hardware` (hardware/virtual only, forbids software), `software` (WARP / lavapipe only), `0x<deviceID>`, `0x<vendorID>:0x<deviceID>`, or case-insensitive adapter name substring |
| `AMBI_WGPU_LIB` | Overrides the exact path to the `wgpu-native` dynamic library |
| `AMBI_GPU_ERROR_DIALOG=0` | Externally disables native startup/fatal GPU error dialogs (useful in CI, remote scripts, and automated tests) |

- On normal startup, ambi logs a summary `slog.Info("ambi GPU adapter", ...)` line (adapter name, driver, backend, type, `vendorID`/`deviceID`, `wgpuVersion`, `maxTextureDimension2D`, and Wayland driver info), and logs `slog.Warn("ambi GPU using software adapter", ...)` when selecting a software adapter.
- **Runtime recovery policy**: single-window surface errors while the device remains healthy retry surface recreation with backoff (`100 / 250 / 500 / 1000 ms`) up to 4 attempts, resetting after a successful frame present; if the context accumulates over the abandoned-surface cap (8) or exhausts all 4 window retries, recovery escalates to process-wide device recreation. Device-level recovery is bounded to 3 attempts within 2 s and 10 s total recovery time, trying hardware candidates first; when budget runs out under `auto` without having tried software yet, ambi attempts 1 software fallback before failing with `ui.GPUStageDeviceLost`, notifying per policy, and closing all windows to exit.
- **Common symptoms**:
  - **Linux without hardware Vulkan / VM black screen or startup failure**: run `AMBI_GPU_INFO=1 AMBI_GPU_LOG=warn ./app`; ensure `libvulkan1` and an ICD (`mesa-vulkan-drivers` for lavapipe if no physical GPU) are installed, and test with `AMBI_GPU_ADAPTER=software` or `AMBI_WINDOW_BACKEND=x11`.
  - **macOS sandbox or missing Metal access**: if the app sandbox blocks IOKit/Metal, `wgpu` reports `GPUStageAdapter` (`no Metal adapters found`); grant Metal GPU access in the host entitlements.
  - **Release fault-injection testing**: default builds contain zero fault-injection code. Build test binaries with `-tags ambi_gpufault` and set `AMBI_GPU_FAULT=<stage>[:<count>]` (`instance`, `adapter`, `device`, `surface`, `present`, `lost`, e.g., `AMBI_GPU_FAULT=lost:4`) to exercise each stage deterministically.

## 12. System Appearance & Packaging

### Following System Light / Dark

When providing a "System / Light / Dark" selector, update both `SetTheme` and `SetWindowAppearance`. `SetTheme` changes ambi's content palette, while `SetWindowAppearance` sets supported native window chrome. Drive both from the same user preference:

```go
ui.Run(ui.AppOptions{}, func(app *ui.App) {
	// Default follows ThemeForPreferences(app.SystemPreferences()) unless app.SetTheme(custom) was called.
	// To lock light/dark while keeping system accent color & high contrast, derive in both SetTheme and OnSystemPreferencesChange:
	applyTheme := func(mode ui.WindowAppearance, sys ui.SystemPreferences) {
		app.SetWindowAppearance(mode)
		switch mode {
		case ui.WindowAppearanceLight:
			sys.Appearance = ui.AppearanceLight
			app.SetTheme(ui.ThemeForPreferences(sys))
		case ui.WindowAppearanceDark:
			sys.Appearance = ui.AppearanceDark
			app.SetTheme(ui.ThemeForPreferences(sys))
		default:
			app.SetTheme(nil) // Restore automatic system tracking
		}
	}
	applyTheme(ui.WindowAppearanceSystem, app.SystemPreferences())
	app.OnSystemPreferencesChange(func(p ui.SystemPreferences) {
		if mode := app.WindowAppearance(); mode != ui.WindowAppearanceSystem && mode != ui.WindowAppearanceDefault {
			applyTheme(mode, p)
		}
	})
	app.OpenWindow(…)
})
```

- `app.SystemPreferences()` returns a normalized snapshot (appearance, accent color, reduce motion / transparency, high contrast / forced colors, bold text, `TextScale`, double-click interval, drag threshold, cursor blink interval, full keyboard access, and screen reader state); views and `Derived` / `BackgroundFrom` bindings can subscribe granularly via field accessors (`cx.Appearance()`, `cx.TextScale()`, etc.) or `app.PreferenceSources()` (`ReadSource[T]`). Callbacks execute on the UI thread. Native windows also follow the system by default; `WindowAppearanceDefault` is equivalent to `WindowAppearanceSystem`.
- On macOS, windows, traffic-light buttons, and newly opened file panels adopt the chosen appearance, while menu bars and tray menus keep following the system. `WKWebView` inherits the window appearance so web content can respond to `prefers-color-scheme`. When "Increase Contrast" is active, forcing fixed light/dark renders standard variants in those native controls while preserving chosen light/dark contrast; system mode lets AppKit use high-contrast variants. On Windows, standard title bars use the chosen appearance. On Linux, custom-drawn window controls follow the content theme while WM/compositor-drawn decorations follow the desktop theme.
- macOS reads `NSApp.effectiveAppearance`, accent color, and `NSWorkspace` accessibility toggles; Linux X11 prefers the XDG Settings portal and falls back per field to XSETTINGS (`Net/ThemeName`, `Xft/DPI`, `Gdk/WindowScalingFactor`, etc.); native Wayland receives preference changes via the XDG Settings portal (Reduced Motion maps to zero-displacement transitions).
- Headless defaults to Light appearance, no accent color, and `TextScale = 1.0`; use `h.SetSystemPreferences(ui.SystemPreferences{Appearance: ui.AppearanceDark, ...})` to simulate updates and fire callbacks.

### System Language & Locale

`app.SystemLocale()` returns a `ui.Locale`. `Languages` is an ordered list of preferred languages for choosing translations, while `RegionalFormat` identifies the locale for dates, times, and numbers (such as `en-GB`), allowing UI language and formatting region to differ. Calendar/date controls use ambi's embedded CLDR subset, while apps can pair with Go ecosystem libraries for translation lookups and formatting.

```go
ui.Run(ui.AppOptions{}, func(app *ui.App) {
	tr := pickTranslation(app.SystemLocale().Languages) // Your own translation table
	app.OnSystemLocaleChange(func(l ui.Locale) { tr = pickTranslation(l.Languages) })
	app.OpenWindow(…) // Format inside Render using cx.App().SystemLocale().RegionalFormat
})
```

- Tags normalize to `language[-Script][-REGION]` (`zh-Hans-CN`, `en-US`), or empty `Languages` / `""` `RegionalFormat` if unavailable. Script subtags stay as reported by the OS—Simplified Chinese can arrive as `zh-Hans-CN` or `zh-CN`—so match via `golang.org/x/text/language` rather than raw string equality. Returned values are copies safe to store and mutate.
- Callbacks fire on the UI thread only when values change; all windows re-render afterward, so views reading `SystemLocale` in `Render` stay updated even without a separate callback. Callbacks do not call `SetLang` automatically; call `SetLang` yourself if your UI language switches dynamically.
- Sources:
  - macOS: Preferred Languages and Region (`AppleLocale`), notifying on region or language-order changes; regional format's language follows the top preferred language.
  - Windows: Display Language and Regional Format, notifying on regional format changes (display language changes take effect after re-login).
  - Linux: read from environment variables at startup; `RegionalFormat` uses the first non-empty of `LC_ALL`, `LC_TIME`, `LC_NUMERIC`, `LANG`. GNOME first-weekday and hour-cycle notify via portal on both X11 and Wayland.
- `FirstWeekday` and `HourCycle` represent per-item OS overrides and trigger callbacks on change. `ResolvedFirstWeekday()` and `ResolvedHourCycle()` check those overrides first, falling back to CLDR via `RegionalFormat` (e.g., `ui.Locale{RegionalFormat: "de-DE"}` resolves to Monday and 24-hour clock).
- Headless defaults both language and regional format to `en-US` (Sunday, 12-hour clock); simulate changes with `w.SetSystemLocale(ui.Locale{…})`.
- Overriding built-in framework strings (control tooltips, calendar/dialog/titlebar buttons, text field context menus, Windows/Linux key labels, and macOS standard menus): start with `s := ui.DefaultStrings()`, populate translated strings or formatter functions, and pass to `app.SetStrings(s)`; empty fields and missing `KeyNames` fall back automatically to English defaults, and `app.Strings()` returns the resolved copy. `SetStrings` supports live switching at runtime, re-rendering all windows and updating native menus, tray key labels, and screen-reader names (`App.KeystrokeLabel` also updates dynamically). Because screen readers and Agents see the overridden strings, always target controls in automation via element `ID`s rather than built-in display text.

### Title Bar

Passing `TitleBar: ui.TitleBarOverlay` extends client content into the title bar on macOS, Windows, and X11 desktops supporting client-side decorations. macOS renders native traffic lights. Windows renders Minimize, Maximize, and Close buttons (46 logical px wide each) swapped automatically to the right in LTR and the left in RTL. Linux CSD uses GNOME-style circular controls matching desktop layout preferences and mirroring physical ends in RTL; non-resizable windows omit Maximize.
`cx.TitleBarArea()` returns the shared region's height and reserved horizontal insets in logical pixels (`LeftInset` and `RightInset` are physical edges); views reading it in `Render` re-render on updates. Windows defaults to 32 logical px (`TitleBarHeightTall` is 48); X11 CSD defaults to 47 (`TitleBarHeightTall` is 70). Setting `TitleBarCustomHeight > 0` requests a custom height floored at the platform standard, and layout always uses the actual reported height.

**Sidebar and Tabs Leaving Default Native Control Positions**

```go
app.OpenWindow(ui.WindowOptions{
	Title: "Workspace", Width: 800, Height: 520,
	TitleBar: ui.TitleBarOverlay, TitleBarHeight: ui.TitleBarHeightTall,
}, workspace)

func (v *Workspace) Render(cx *ui.Cx) ui.Element {
	bar := cx.TitleBarArea()
	const sidebarWidth = 200
	startInset, endInset := bar.LeftInset, bar.RightInset
	if cx.LayoutDirection() == ui.LayoutDirectionRightToLeft {
		startInset, endInset = endInset, startInset
	}
	sidebar := ui.Div().Column().Width(sidebarWidth).Shrink(0).
		Child(ui.Div().Height(bar.Height)).
		Child(v.navigation(cx))
	tabs := ui.Div().Row().MinHeight(bar.Height).
		PaddingStart(max(0, startInset-sidebarWidth)).PaddingEnd(endInset).
		AlignItems(ui.Center).Child(v.tabs(cx))
	content := ui.Div().Column().Grow(1).Child(tabs, v.page(cx))
	return ui.Div().Row().Child(sidebar, content)
}
```

This keeps the sidebar at the logical start edge with header clearance equal to `bar.Height`, converting physical insets into logical edges (`RightInset` becomes start in RTL). Text at the top of the sidebar uses `PaddingStart(startInset)`, while the remaining tab bar adds `max(0, startInset-sidebarWidth)` so collapsed sidebars still clear `startInset`. Because Linux CSD configurations may place buttons on both ends, reserve space for both insets in default mode or place control elements explicitly in app-placed mode.
Empty background areas inside the title bar drag the window automatically while interactive buttons, selectable text, and tab bar whitespace work normally. Extend dragging onto additional headers or sidebars via `ui.Div().MovesWindow()`. macOS and Windows handle title-bar double-clicks natively; Linux CSD follows desktop title-bar click settings. On Windows and Linux desktops supporting window menus, right-clicking a drag area opens the system window menu unless intercepted via `OnContextMenu` or `ContextMenu`.

**Letting the App Position Window Controls**

Combine `TitleBar: ui.TitleBarOverlay` with `PlaceWindowControls: true` and place both control slots in your header layout:

```go
bar := cx.TitleBarArea()
content := ui.Div().LayoutDirection(cx.LayoutDirection()).Row().Grow(1).AlignItems(ui.Center).
	Child(ui.MenuBar(), v.tabs(cx), ui.Div().Grow(1))
header := ui.Div().LayoutDirection(ui.LayoutDirectionLeftToRight).Row().MinHeight(bar.Height).AlignItems(ui.Center).
	PaddingLeft(bar.LeftInset + 12).PaddingRight(bar.RightInset + 12).
	Child(ui.WindowControlsLeft(), content, ui.WindowControlsRight())
```

On macOS, native traffic lights track the active slot vertically within the title bar (normally the left slot, or right slot in RTL, with the opposite slot at zero width). Windows draws controls in `WindowControlsRight()` for LTR and `WindowControlsLeft()` for RTL (zero width on the unused side). Always mount both slots on their physical ends; when app placement is active, both `LeftInset` and `RightInset` report zero. Windows uses Windows 10 or Windows 11 icons and close-hover colors based on OS version. Validation mode catches duplicate control slots, missing active slots, or using these elements without `PlaceWindowControls: true`.
X11 requires `_NET_WM_MOVERESIZE` WM support for Overlay CSD; otherwise it falls back to Server-Side Decorations. Wayland currently falls back from Overlay to Standard based on compositor negotiation. In fallback mode, `TitleBarArea()` returns zeros, both control slots collapse to zero width, and `MovesWindow()` is a no-op. macOS fullscreen also reports a zero area. When Overlay is active, `cx.WindowSize().Height` and `WindowOptions.MinHeight` include the shared bar area.

`ui.MenuBar()` can live inside this row to display menus set via `SetMenus`: menu titles handle clicks while spaces between and beside them remain draggable.

`w.Minimize()` and `w.ToggleMaximize()` also work on standard windows; call `w.Activate()` to restore from minimized. Non-resizable windows can minimize while `ToggleMaximize()` keeps current state. On macOS, `ToggleMaximize()` invokes native Zoom. Calls while hidden, minimized, or macOS fullscreen preserve current state. Headless windows run cooperative window management: `Minimize()`, `ToggleMaximize()`, `SetMaximized()`, and `SetFullScreen()` apply on the next message pump and fire state updates, or tests can drive state and active transitions directly via `h.SetWindowState()` and `h.SetWindowActive()`.

Run `go run ./examples/gallery` and check the **Title bar** page to try both layouts live.

### Window Geometry, State & Active Status

- **Size constraints**: alongside `MinWidth` / `MinHeight`, `WindowOptions` supports `MaxWidth` / `MaxHeight` per axis (`<= 0` means unconstrained; if `Max < Min` on an axis, the effective max clamps up to `Min`). Query current logical size with `w.Size()`; in `ui.WindowStateNormal`, `w.SetSize(ui.Size{...})` clamps to `[Min, Max]` and resizes the window (ignored when maximized, fullscreen, or minimized). Query the current physical-to-logical scale factor with `w.Scale()` (no dependency; returns `1` when unavailable, detached, or closed) or `cx.WindowScale()` (tracks window-scale changes for `View`, `Component`, `Memo`, and `Observed`).
- **Four mutually exclusive states**: `w.State()` returns `ui.WindowStateNormal`, `ui.WindowStateMaximized`, `ui.WindowStateFullScreen`, or `ui.WindowStateMinimized`. Transition via `w.SetMaximized(bool)`, `w.SetFullScreen(bool)`, `w.Minimize()`, `w.ToggleMaximize()`, and restore with `w.Activate()`. Reading `cx.WindowState()` in `Render` / component `Build` registers a granular state dependency, or subscribe via `w.WindowStateSource()` (`ui.ReadSource[ui.WindowState]`) inside `ui.Derive` and paint bindings so only state transitions invalidate consumers.
- **Window active state**: `w.Active()` and `cx.WindowActive()` report foreground active status (`cx.WindowActive()` registers granular dependency automatically; `w.WindowActiveSource()` exposes `ui.ReadSource[bool]` for `ui.Derive`, `BackgroundFrom`, and `TextColorFrom` so active-tint swaps run 0-build, 0-layout paint-only updates and windows without subscribers skip rebuilds on focus changes). `app.ActiveWindow()` returns the active regular `*ui.Window`, or `nil` when none is active or only a tray panel holds focus. `WindowOptions.OnActiveChange` fires only on actual active transitions and refreshes affected views.
- **Geometry snapshots & callbacks**: `w.Geometry()` returns a comparable, serializable `ui.WindowGeometry` (implementing `encoding.TextMarshaler` / `encoding.TextUnmarshaler` as single-line `v1 ...` text, automatically stripping non-persistent `WindowStateMinimized`) and stays readable after window close with the last valid snapshot; pass it back via `WindowOptions.Geometry` to restore bounds and state on reopen. `WindowOptions.OnGeometryChange` coalesces same-frame size/state/position changes into a single callback and pure window moves do not invalidate regular views.
- **Headless & desktop support**: `HeadlessOptions` supports `MinWidth` / `MinHeight` / `MaxWidth` / `MaxHeight` / `Geometry` / `OnGeometryChange` / `OnActiveChange`, paired with `h.SetWindowState(...)` and `h.SetWindowActive(...)` to test state transitions, dependency skipping, and paint-phase `Source[T]` bindings headlessly. macOS, Windows, and Linux (X11/Wayland) support window geometry states, max size constraints, initial multi-monitor/DPI placement clamping, and desktop active-state tracking.

### Hiding Windows & Quitting

```go
ui.Run(ui.AppOptions{}, func(app *ui.App) {
	var main *ui.Window
	main = app.OpenWindow(ui.WindowOptions{Title: "Logs",
		OnCloseRequest: func(cx *ui.Cx) bool { cx.Window().Hide(); return false }, // Close hides window
	}, root)
	app.OnActivation(func(ev ui.ActivationEvent) { // Reopen via Dock icon click
		if ev.Kind == ui.ActivationReopen {
			main.Activate()
		}
	})
	app.OnQuitRequest(func() bool {              // Cmd-Q, Dock Quit, app.RequestQuit()
		main.Activate()
		v.confirmQuit = true // Prompt user, then call app.Quit() once confirmed
		return false
	})
	app.OnQuit(func() { v.save() }) // Runs once on exit for any reason
})
```

- `w.Hide()` hides the window without destroying views, state, or background tasks (Agent frames continue without rendering); `w.Activate()` reveals, unminimizes, and raises it; `w.Visible()` queries visibility; `WindowOptions.Hidden` starts hidden. On macOS, a fullscreen window exits fullscreen before hiding to avoid leaving a black Space behind.
- Apps exit when the last window closes by default (hidden windows still count as open). Call `app.SetQuitOnLastWindowClosed(false)` to keep running with zero windows; the macOS convention is `app.SetQuitOnLastWindowClosed(runtime.GOOS != "darwin")`. Handle `ActivationReopen` in `OnActivation` to show or recreate a window when clicking the Dock icon. Because Linux has no Dock, provide another re-entry mechanism (such as a tray icon below) before hiding or closing the last window.
- Returning `false` from `OnQuitRequest` vetoes exit; `app.Quit()` exits unconditionally without prompting. OS logoff and shutdown bypass prompts (quit cannot block logout).
- `OnQuit` executes synchronously once on exit (`Quit`, last window closed, macOS logoff/shutdown, Linux `SIGTERM`) while windows still exist and the event loop has stopped: keep it fast. On macOS logoff, `ui.Run` never returns, so do not put cleanup after `ui.Run`. Asynchronous shutdown work (like waiting on a WebView round-trip) belongs in `OnQuitRequest` before calling `app.Quit()`.
- When no windows are open, menu items and Agent `invoke` still dispatch to app-level handlers registered via `app.On`, receiving `cx.Window() == nil` (window methods are no-ops).
- Agent: `hello` includes `hidden` on hidden windows; hidden windows default to `ui.Read` capability—allowing `observe`, `screenshot`, and `invoke` for `<= ui.Read` actions—while `act` and `invoke` calls requiring above `ui.Read` (`ui.Interact` / `ui.Mutate`) are denied unless opened via `app.SetAgentHiddenWindowCapability(ui.Interact)` (focus, scroll, select, and `Interact` actions) or `ui.Mutate`.
- Testing: `HeadlessOptions.Hidden`, `w.Visible()`, `w.RequestQuit()` (returns whether app would quit), `w.Activate(ui.ActivationEvent{Kind: ui.ActivationReopen})`; quitting a headless app closes all windows immediately.

### System Tray

```go
var (
	ShowMain = ui.NewAction("app.show", ui.Interact)
	QuitApp  = ui.NewAction("app.quit", ui.Mutate)
)

ui.Run(ui.AppOptions{}, func(app *ui.App) {
	var tray *ui.Tray
	main := app.OpenWindow(ui.WindowOptions{Title: "Logs",
		OnCloseRequest: func(cx *ui.Cx) bool {
			if tray != nil && app.TrayAvailable() {
				cx.Window().Hide() // Minimize to tray
				return false
			}
			return true
		},
	}, root)
	app.On(ShowMain.Handle(func(*ui.Cx) error { main.Activate(); return nil }))
	app.On(QuitApp.Handle(func(*ui.Cx) error { app.RequestQuit(); return nil }))
	tray, _ = app.NewTray(ui.TrayOptions{
		Icon: icon, Tooltip: "Logs", // image.Image, at least 36 px; set Template: true for monochrome alpha macOS menu bar icons
		Menu: []ui.MenuItem{
			{Title: "Show Window", Action: ShowMain},
			ui.MenuSeparator,
			{Title: "Quit", Keys: "mod-q", Action: QuitApp},
		},
		OnActivate: main.Activate, // Primary click; if omitted, primary click toggles menu or panel
	})
})
```

- Tray menu items only dispatch `Action` to app-level `app.On` handlers without targeting any window's focus; handlers receive the active window's `cx` (or first window, including hidden ones), or `cx.Window() == nil` when no windows exist. Supports `Disabled`, `MenuCheckboxItem`, `MenuRadioGroup` with `Action` (item IDs `<group>/<item>`), and `Items` submenus (`<parent>/<child>`). Leaf `Keys` display right-aligned shortcut hints in the native tray menu (`⌘Q` on macOS, `Ctrl+Q` on Windows/Linux depending on tray host); **they do not register app-wide or global hotkeys** (absent from `KeyBindings`), do not intercept keys while the menu is closed, and only activate under platform native menu rules while open (on macOS pressing `⌘Q` while the tray menu is open triggers the menu item rather than another foreground app). Separators and submenu parents ignore `Keys`; invalid leaf `Keys`, `OnSelect` (including on `MenuRadioGroup`), or invalid checkbox/radio options reject the whole menu (`NewTray`/`SetMenu` returns an error and preserves the old menu). Replace menu state atomically via `tray.SetMenu(…)`; re-selecting an already-checked item still dispatches so handlers should be idempotent. `SetIcon`, `SetTitle` (macOS only), `SetTooltip`, and `tray.Close()` manage lifecycle dynamically.
- Only the tray menu is guaranteed across all platforms: `OnActivate` is best-effort (macOS left click opens `OnActivate` and right/Ctrl-left click opens menu; Linux varies by tray host), so always mirror the primary action inside the menu.
- Linux uses D-Bus StatusNotifierItem (SNI): supported out of the box on KDE, Ubuntu, and most desktops (GNOME needs the AppIndicator extension). Check `app.TrayAvailable()` and listen via `app.OnTrayAvailableChange` so you never hide the last window when no tray host exists. `NewTray` returns an error when no D-Bus session bus is available. Always available on macOS.
- Tray popover panels (`TrayOptions.Panel` / `tray.SetPanel(&ui.TrayPanelOptions{Width: 320, Height: 420, Root: view})`, or `FitContent: true` with optional `MinHeight`/`MaxHeight` defaulting to 80% of target work area height or `640`, wrapping overflowing content in a root or inner `OverflowYScroll()` container with an ID and explicit `.Shrink(0)` on fixed/scrolling items) open a full custom-painted `View` even with zero main windows while preserving tab/scroll/input state while closed. Control programmatically with `OpenPanel`, `ClosePanel`, `TogglePanel`, `PanelOpen`, and `SetPanelSize` (adjusts width and remeasures height under `FitContent`). Primary click toggles the panel when `OnActivate` is unset (`OnActivate` takes priority and can call `tray.TogglePanel()` conditionally); opening a right-click/native menu closes the panel first, clicking outside dismisses focused panels by default (`KeepOpenOnDeactivate: true` opts out), and `Escape` walks `IME composition → drag → SearchField / MenuBar / overlays (Popover/Select/Menu) → OnKeyDown → close panel`. Supported on macOS `NSPanel`, Windows native panel, Linux (SNI/X11/Wayland), and headless (`Kind: "tray_panel"` in `HelloResult.Windows` and `windows`).
- Agents invoke tray actions via `invoke` (tray icons themselves are outside the semantic tree); once lazily opened, tray popover panels appear in `HelloResult.Windows` and `windows` with `Kind: "tray_panel"`, supporting `observe`, `act`, `screenshot`, and `invoke` (when closed, `act` and `> Read` `invoke` are rejected by default per `SetAgentHiddenWindowCapability`). Headless testing provides `w.Trays()`, `w.ActivateTray(0)`, `w.SelectTrayItem(0, "item0")`, `w.SetTrayAvailable(false)`, `w.OpenTrayPanel(0)`, `w.CloseTrayPanel(0)`, `w.TrayPanelOpen(0)`, `w.DeactivateTrayPanel(0)`, `w.TrayPanelWindow(0)`, and `w.SetTrayPanelWorkArea(0, w, h)`.

### Open & Save File Panels

```go
app.OpenFiles(cx.WindowContext(), ui.OpenFileOptions{Title: "Open log", Multiple: true, Suffixes: []string{".log"}},
	func(files []ui.FileHandle, err error) { … }) // files is nil on cancel, err is ui.ErrCanceled or nil (Linux/portal no handle); call Close when done
app.SaveFile(cx.WindowContext(), ui.SaveFileOptions{Title: "Export", Name: "result.csv", Dir: v.lastDir, Suffixes: []string{".csv"}},
	func(file ui.FileHandle, err error) {        // file is nil on cancel
		if err == nil && file != nil {
			defer file.Close()
			v.startExport(file)                   // Stream via file.OpenWrite(); inspect file.Path() only when required
		}
	})
```

- Non-blocking; callbacks execute on the UI thread, and passing `cx.WindowContext()` automatically cancels the panel with `ui.ErrCanceled` if that window closes.
- macOS uses native panels (one open/save panel at a time; concurrent calls return an error). Linux defaults to XDG Desktop Portal `FileChooser` (falling back sequentially to `zenity` and `kdialog`), returning `ui.ErrUnsupported` when none are present and in headless runs.
- Save panels prompt for overwrite confirmation when choosing an existing file. macOS appends the first `Suffixes` entry if no extension is typed; Linux returns the user's input verbatim, so apps should not append extensions post-selection (since the modified path bypassed overwrite confirmation).
- Pick the file handle before starting expensive exports so cancellation aborts upfront; for local files, write to a temp file in the same directory and rename on completion, using `FileHandle.OpenWrite()`/`Close()` consistently for future sandboxed/mobile/Web compatibility.
- Open external URLs or files in system default apps via `app.OpenURL` / `app.OpenFile` or `cx.OpenURL` / `cx.OpenFile` (`FileHandle` input; `file:` URLs are rejected). Headless tests assert opened targets via `w.OpenedTargets()` without invoking `os/exec`.
- Agents and accessibility cannot drive native file dialogs: let Agents/tests supply paths via action arguments for end-to-end export coverage while keeping file panels as the human UI flow.

<a id="packaging-and-distribution"></a>

### Packaging & Distribution

Install and SHA-256-verify native libraries for your target platforms first (`scripts/fetch-*.sh` scripts remain thin wrappers around `cmd/ambi-dependencies`):

```sh
go run ./cmd/ambi-dependencies install                 # Installs & SHA-256-verifies host platform libs by default
go run ./cmd/ambi-dependencies install -target all     # Install libs for all supported platforms before cross-bundling
```

`cmd/ambi-bundle` compiles apps (`CGO_ENABLED=0`, cross-compilation supported) and verifies the SHA-256 checksums of bundled shared libraries and license/`VERSION` files against `internal/nativedeps`. Libraries default to `AMBI_WGPU_LIB`, `AMBI_ACCESSKIT_LIB` (Linux/Windows), or `third_party/<component>/<os>-<arch>/`, and can be passed explicitly via `-wgpu`, `-accesskit`, and `-webview2` (macOS uses built-in `NSAccessibility` and omits `libaccesskit.dylib` unless `-accesskit` is passed; Linux/Windows can pass `-without-accesskit`, and Windows can pass `-without-webview2`).

```sh
# macOS: dist/Todos.app (Contents/MacOS/todo, Contents/Frameworks/libwgpu_native.dylib, Resources/{LICENSE,THIRD-PARTY-NOTICES.txt}, Info.plist; pass -accesskit to include libaccesskit.dylib), ad-hoc signed by default
go run ./cmd/ambi-bundle -name Todos -id com.example.todos -version 1.0.0 -icon todo.png ./examples/todo
# Linux: dist/todo-1.0.0-linux-amd64.tar.gz (bin/ lib/{libwgpu_native,libaccesskit}.so share/); add -deb for dist/todo_1.0.0_amd64.deb
go run ./cmd/ambi-bundle -target linux/amd64 -name Todos -id com.example.todos -version 1.0.0 -icon todo.png -deb ./examples/todo
# Linux arm64 produces dist/todo-1.0.0-linux-arm64.tar.gz and dist/todo_1.0.0_arm64.deb
go run ./cmd/ambi-bundle -target linux/arm64 -name Todos -id com.example.todos -version 1.0.0 -icon todo.png -deb ./examples/todo
# Windows: dist/todo-1.0.0-windows-amd64.zip (exe, wgpu_native.dll, accesskit.dll, accesskit.dll.VERSION, WebView2Loader.dll, LICENSE, THIRD-PARTY-NOTICES.txt, plus install-aumid.ps1 when -id is set)
go run ./cmd/ambi-dependencies install -target windows-amd64
go run ./cmd/ambi-bundle -target windows/amd64 -name Todos -id com.example.todos -version 1.0.0 -icon todo.png ./examples/todo
```

Keep `AppOptions.Identity.ID` **identical** to `ambi-bundle -id` so Windows AUMID notifications and single-instance activation line up:

```go
ui.Run(ui.AppOptions{
	Identity: ui.AppIdentity{
		ID:      "com.example.todos", // Must match ambi-bundle -id com.example.todos verbatim
		Name:    "Todos",
		Version: "1.0.0",
	},
}, func(app *ui.App) {
	// ...
})
```

- Common flags: `-name` display name, `-id` bundle ID (required on macOS; `.desktop` ID on Linux; injects manifest `<assemblyIdentity>`, PE `InternalName`, and `install-aumid.ps1` on Windows), `-version`, `-build-number N` (`1..65535`; pre-release versions such as `-version 1.2.3-rc.1` **require** `-build-number`, mapping to macOS `CFBundleVersion` and Windows PE version segment 4 with `VS_FF_PRERELEASE`), `-icon` (macOS: square power-of-2 PNG `16..1024` or `.icns`; Linux: square PNG or `.svg`; Windows: square PNG), `-description`, `-o` output directory, `-ldflags` (default `-s -w`), `-min-macos` (default `11.0`).
- Bundled license notices: macOS (`Contents/Resources/`), Linux tarballs (`share/doc/<exe>/`), `.deb` (`/usr/share/doc/<pkg>/copyright`), and Windows zip roots all embed `LICENSE` and `THIRD-PARTY-NOTICES.txt` automatically (aggregating Go module licenses, `wgpu-native` MIT/Apache-2.0 plus Windows `wgpu_native.dll` MinGW/GCC/Rust crate disclosures, AccessKit `LICENSE-MIT`/`LICENSE-APACHE`/`LICENSE.chromium` plus Linux `linuxsong/accesskit-c` Apache-2.0 §4(b) modification notice, WebView2 notices, etc., automatically stripping `## Test-only material` dev-only sections).
- Windows zip bundles are named by `-exe` and version (executable defaults to the main package directory's base name). Unpacking keeps `<exe>/<exe>.exe`, `wgpu_native.dll`, `accesskit.dll` + `accesskit.dll.VERSION` (unless `-without-accesskit`), `WebView2Loader.dll` (unless `-without-webview2`), `LICENSE`, and `THIRD-PARTY-NOTICES.txt` side by side. When `-id` is provided, `install-aumid.ps1` is included so installers or users can run `powershell -ExecutionPolicy Bypass -File install-aumid.ps1` without elevation to register the Start Menu `<id>.lnk` (`System.AppUserModel.ID`) and `HKCU\Software\Classes\AppUserModelId\<id>` (`DisplayName` / `IconUri`), with `-Uninstall` for removal; custom WiX / Inno Setup installers should write the same `<id>` (matching runtime `AppOptions.Identity.ID`) for Action Center notifications and single-instance activation.
- `-webview2` locates the loader (`third_party/webview2/windows-amd64/` by default; omit with `-without-webview2`). For custom DLLs, place `LICENSE.MIT` / `LICENSE.APACHE` next to wgpu, `LICENSE-MIT` / `LICENSE-APACHE` / `LICENSE.chromium` / `VERSION` next to `accesskit.dll`, and SDK `LICENSE.txt` / `NOTICE.txt` next to `WebView2Loader.dll`.
- Windows icons scale to `16..256` px (omitted uses default system icon). File version numbers take 1–4 segments `0..65535` plus `-build-number`; string metadata stays verbatim; pre-releases (`1.2.3-rc.1`) require `-build-number N` so PE writes `1.2.3.N` and sets `VS_FF_PRERELEASE`. Defaults to GUI subsystem; pass `-ldflags ""` to keep debug symbols.
- Pass a `main` **package path** when bundling: `ambi-bundle` exclusively creates `ambi_bundle_windows_amd64.syso` in that directory (delete any stale leftover only after ensuring no concurrent bundle is running). Because linkers only accept one Windows resource object per `windows/amd64` build, copy and remove any existing resource-bearing `.syso` in the package/dependencies beforehand (other architectures or non-resource `.syso` files are unaffected). Bundle from a writable checkout rather than a read-only module cache.
- Linux `tar.gz` bundles follow a prefix layout (`bin/<exe>`, `lib/`, `share/`—extract and run `bin/<exe>` or install into `~/.local`). `.deb` packages install to `/opt/<pkg>/`, symlink `/usr/bin/<exe>`, and place desktop entries/icons in `/usr/share`; `.deb` `Depends` derives the minimum `libc6` version from ELF symbols and includes `libaccesskit.so` unless `-without-accesskit` is passed.
- Linux WebView in `v0.1.0-alpha.1` **only loads system-installed `WPEPlatform` 2.54.3+ (`libWPEWebKit-2.0.so.1`) on demand** (zero overhead if WebView is unused; degrades cleanly when absent):
  - **Bundling & Flatpak status**: `v0.1.0-alpha.1` **does not provide** bundled WPE runtime (`ambi-bundle -wpe`) or experimental Flatpak manifests (`ambi-bundle -wpe` is gated off in `v0.1.0-alpha.1` until pinned upstream digests, per-file manifests, Bubblewrap sandboxing, and `.deb`/Flatpak packaging are completed).
- Linux `amd64` and `arm64` both require glibc 2.28+ (wgpu-native baseline), a Vulkan loader (`libvulkan1`), and a working Vulkan driver. X11 requires `libx11-6`; native Wayland requires `libwayland-client0` and `libxkbcommon0`.
- `linux/arm64` is a preview target verified in VMs (Ubuntu 24.04.5 LTS / Ubuntu 26.10 / Debian 13.7 across offscreen GPU, X11, native Wayland, and bundling), not yet verified on bare-metal arm64 hardware.
- Monotonic build numbers and signing policy: `-build-number` spans your app's full lifetime and must increase monotonically across every release including stable versions (e.g., `1` for `0.1.0-alpha.1`, `2` for `0.1.0-alpha.2`, `4` for `0.1.0`) so platforms never treat a stable release as older than a pre-release. ambi never signs apps on your behalf or distributes pre-signed app binaries; developers own code signing and notarization.
- macOS distribution (outside CI): `-sign "Developer ID Application: …"` signs bundled dylibs (`libwgpu_native.dylib`, plus `libaccesskit.dylib` only when `-accesskit` is passed) first, then the `.app` with hardened runtime and timestamps. Whenever `-sign` or `-build-number` changes, rerun `ambi-bundle` before creating the notarization archive. **Important: notarization tickets cannot be stapled to `.zip` files—after running `xcrun stapler staple` on the `.app`, re-package a fresh `.zip` or `.dmg` for distribution** rather than shipping the pre-notarization zip:

```sh
go run ./cmd/ambi-bundle -name Todos -id com.example.todos -version 0.1.0-alpha.1 -build-number 1 -sign "Developer ID Application: Your Name (TEAMID)" ./examples/todo
ditto -c -k --keepParent dist/Todos.app Todos-notarize.zip
xcrun notarytool submit Todos-notarize.zip --keychain-profile <profile> --wait   # Setup first: xcrun notarytool store-credentials <profile>
xcrun stapler staple dist/Todos.app
xcrun stapler validate dist/Todos.app
# Create distribution .zip after stapling (do NOT distribute Todos-notarize.zip above)
ditto -c -k --keepParent dist/Todos.app dist/Todos-0.1.0-alpha.1-macos-arm64.zip
# Or create and staple a .dmg:
# hdiutil create -volname Todos -srcfolder dist/Todos.app -ov -format UDZO dist/Todos-0.1.0-alpha.1-macos-arm64.dmg
# xcrun notarytool submit dist/Todos-0.1.0-alpha.1-macos-arm64.dmg --keychain-profile <profile> --wait
# xcrun stapler staple dist/Todos-0.1.0-alpha.1-macos-arm64.dmg
```

- Ad-hoc signed apps open locally on your own Mac, while downloaded apps are blocked by Gatekeeper unless opened via Finder right-click or signed with Developer ID + notarized. With hardened runtime enabled, pointing `AMBI_WGPU_LIB` at a third-party signed library may fail macOS Library Validation.
- Windows Authenticode signing and repack checklist: `ambi-bundle` has no built-in Windows signing step. Sign the unsigned binaries (`<exe>.exe`, `wgpu_native.dll`, and `accesskit.dll` unless `-without-accesskit`) before re-zipping or wrapping in an installer; leave `WebView2Loader.dll` untouched as it already carries Microsoft's signature:

```powershell
signtool sign /fd SHA256 /tr <RFC 3161 TSA URL> /td SHA256 <exe>.exe wgpu_native.dll accesskit.dll
```

  Ensure the re-packaged archive or installer retains the complete bundle manifest: `<exe>.exe`, `wgpu_native.dll`, `accesskit.dll` + `accesskit.dll.VERSION` (unless `-without-accesskit`), `WebView2Loader.dll` (unless `-without-webview2`), `LICENSE`, `THIRD-PARTY-NOTICES.txt`, plus `install-aumid.ps1` if `-id` was used. Use an OV certificate or Azure Artifact Signing; unsigned downloads trigger Windows SmartScreen warnings until reputation builds up. On non-Windows hosts, `osslsigncode` can be used (exact flags untested in this repo).
- Linux distribution: `tar.gz` and `.deb` files themselves are unsigned; distributors sign APT repositories or package feeds.
