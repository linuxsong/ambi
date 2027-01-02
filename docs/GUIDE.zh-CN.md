# ambi 使用指南

[English](GUIDE.md)

> 中文指南在每次版本发布时与英文主稿 [GUIDE.md](GUIDE.md) 同步。

写给要用 ambi 写应用的人和 AI。所有 API 都在 `github.com/linuxsong/ambi/ui` 一个包里；
Agent 客户端在 `github.com/linuxsong/ambi/agent`；图表在 `github.com/linuxsong/ambi/chart`（第 6 节“图表”）。

## 1. 运行

外部模块快速开始（显式固定版本 `v0.1.0-alpha.1`）：

```sh
go mod init example.com/hello
go get github.com/linuxsong/ambi@v0.1.0-alpha.1
go run github.com/linuxsong/ambi/cmd/ambi-dependencies install
```

在 ambi 仓库检出中运行示例：

```sh
go run ./cmd/ambi-dependencies install   # 下载并校验当前宿主机所需的原生库（wgpu-native v29.0.1.1 等）到 third_party/
go run ./examples/counter                # 或 todo / gallery / logviewer
```

跨目标拉取请传 `-target`，例如 `go run ./cmd/ambi-dependencies install -target linux/amd64` 或 `-target all`（旧脚本 `scripts/fetch-*.sh` 保留为调用它的薄包装）。

wgpu-native 的查找顺序：环境变量 `AMBI_WGPU_LIB`（只用它）→ 可执行文件所在目录（解析符号链接）→
打包位置（macOS `../Frameworks`，Linux `../lib`）→ 从当前目录向上查找 `third_party/wgpu/<os>-<arch>/`。
GPU 启动失败处理、适配器选择与诊断排障见[第 11 节“GPU 排障”](#gpu-troubleshooting)；发布应用见第 12 节。

### 渲染线程开关

macOS、Windows、Linux X11 与 Linux Wayland 当前默认使用内联渲染执行器。设置 `AMBI_RENDER_THREAD=1` 可启用每进程一条 OS 锁定的渲染线程（将 `wgpu-native`、字形光栅化与交换链呈现移出 UI 线程），启动日志会记录 `ambi render executor` 模式与原因；设 `AMBI_RENDER_THREAD=0` 或不设置可回退内联。开启 macOS 宿主事务同步（`hostTransactions`）或运行 Web / 常规无头路径时自动回退内联。`AMBI_PROFILE` 诊断构建在线程模式下保持 `frame_scope=handoff` 并按 generation 严格保序写出 `frames.csv`；单一复用看门狗会在 GPU 阻塞超过 1 s 时输出诊断日志。

<a id="wayland-check"></a>

### Linux 窗口后端

Linux amd64 和 arm64 各自的可执行文件都包含 Wayland 和 X11。默认 `AMBI_WINDOW_BACKEND=auto`。Wayland 下的剪贴板、输入法和光标形状已就绪；在 GNOME 和 KDE 的实机验收全面完成前，默认仍以 X11 优先。
目前只要 `DISPLAY` 非空就选 X11，启动日志会说明选择原因。
没有 `DISPLAY` 时，`auto` 在 `WAYLAND_DISPLAY` 或 `WAYLAND_SOCKET` 非空时检查 Wayland 窗口协议、fifo-v1、驱动和 Vulkan 表面，检查失败或没有可用显示时报告原因。
`AMBI_WINDOW_BACKEND=wayland` 和 `AMBI_WINDOW_BACKEND=x11` 可显式选择，启动失败时错误含后端和原因。

Linux 原生 Wayland 与 X11 均支持基于系统已安装 `WPEPlatform` 2.54.3+（`libWPEWebKit-2.0.so.1`）的离屏合成型 WebView；
仅在挂载 `ui.WebView` 时按需 `dlopen`，未安装 WPE 2.54.3+ 时自动降级为不可用占位并回调 `OnLoad{Err}`（`v0.1.0-alpha.1` 暂不提供或承诺 WPE 运行时随包分发）。两个后端各自在选中时加载所需的动态库。

严格模式会检查合成器的 fifo-v1、实际 Vulkan 表面的 FIFO 能力和驱动覆盖设置。启动日志
`Wayland Vulkan adapter` 包含设备、驱动 ID、版本和呈现模式。连接或能力检查失败时，可对照
`wayland-info`、`vulkaninfo --summary` 与应用错误中的原因排查。

#### Wayland 桌面服务与输入验证

在 Gallery 的 **Display & input** 运行以下检查。启动时设 `AMBI_WINDOW_BACKEND=wayland`。

1. 用 **Copy text and image**、**Read clipboard** 和 **Clear** 核对文本与图片格式与内容。在同一桌面和 GTK、Qt、XWayland 应用之间
   双向复制文本及透明 PNG。用 **Copy marked text** 检查 `x-kde-passwordManagerHint` 的 `secret` 标记，剪贴板管理器是否遵守由它决定。
   另用 Agent 在窗口焦点移入前和移出后触发复制，记录报错并确认旧内容未变。有焦点时才能读取外部选区，最近一次有效输入 serial 已用于选区时需新输入。
2. 悬停七种光标和自绘标题栏的四边四角。用 `WAYLAND_DEBUG=client` 查 `set_shape` 或 `wl_pointer.set_cursor`。
   缺光标协议时按 `XCURSOR_THEME`、`XCURSOR_SIZE`、GNOME 设置门户和默认值逐项取主题。主题库缺失看启动后的诊断。
3. GNOME 50 选 IBus 拼音，Plasma 6.6 将虚拟键盘设为 Fcitx 5 后选拼音。在 125% 和 150% 各跑一次中文组字、候选窗位置、
   空格和数字选词、快速输入、Escape、连续提交及组字中点另一个编辑框。检查 TextArea 组字时的 Enter 和密码框直输。
   可设 `AMBI_WAYLAND_IME_TRACE=1` 记录 commit 次数及类型，诊断不打印输入内容。需要协议细节时，用测试文本开启 `WAYLAND_DEBUG=client`，
   比较 `set_surrounding_text`、`set_cursor_rectangle` 与 `done`。真实 Fcitx5 的无头复测入口为 `scripts/linux/wayland-ime-test.sh`。
4. 点 **Activate test window** 打开并激活隐藏窗口，用该窗口的 **Hide test window** 测重新映射。
   从活动窗口输入后、无活动窗口无可用 serial 时及托盘单击／菜单项各试一次。
   比较有无 `set_serial`、`ProvideXdgActivationToken` 和 `activate` 的跟踪，记录置前、仅提示或无可见效果。
   启动令牌用桌面从一个已有焦点的启动器启动 Gallery 验证，令牌在第一次显示时消费。
5. 实机用触控板、触摸屏和数位板验证 **Pinch scale**、点击、拖动和自绘标题栏缩放。跨不同缩放的两个屏幕，
   核对光标的大小、清晰度和候选窗位置。主触点和笔尖对应现有指针；额外触点、笔压力及按住或滑动手势留待以后。

#### GNOME 和 KDE 实机验收

在 Linux amd64 上从同一次构建取得以下程序。在 GNOME 和 KDE 两个 Wayland 会话间复用这些文件。
换机器时将整个 `bin` 目录复制过去，用 SHA-256 确认两次启动的是同一个 Gallery。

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

在每个桌面自己的终端运行。下列命令使用 Bash，以及 `wayland-info`、`vulkaninfo`、`gdbus`。
关闭 Vulkan 呈现模式或驱动的调试覆盖，用桌面的正常配置采样。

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

1. 在启动日志中确认当前后端（例如 `Wayland Vulkan adapter`），打开 **Display & input**，分别把显示器设成 125% 和 150%，
   等待比例显示 1.25×、1.5×。将窗口拖过两台不同缩放和刷新率的显示器，停在每一侧，改变窗口大小并检查文字和点击命中。
   鼠标和触控板在滚动区分别应显示 `Precise = false` 和 `true`。在 **Forms & inputs** 试 Tab、
   普通文字、组合死键以及按住按键重复输入。对照下列跟踪中的 preferred_scale（单位 1/120）、
   viewport destination（逻辑尺寸）与创建的物理缓冲尺寸。60 Hz 的刷新间隔约 16.67 ms，120 Hz 约 8.33 ms。
   `presented` 第四个参数是合成器报告的刷新间隔（ns），为零表示未知。
2. 在 KDE 核对 `zxdg_toplevel_decoration_v1.configure(2)` 和服务端标题栏。在 GNOME 核对自绘标题、
   最小化、最大化、关闭按钮，拖动、双击、四边四角缩放与右键菜单。在 **Title bar** 打开 Overlay 示例，
   核对其降级到 Standard。用下方命令监视设置门户，再从系统设置切换浅色/深色、减少动态效果，检查已打开窗口的
   外观及 **Motion** 页的动效时长随通知改变。
3. 在 GNOME 上打开 Gallery 的可滚动长列表，记下 `gsettings get org.gnome.desktop.interface overlay-scrolling` 的原值。
   执行 `gsettings set org.gnome.desktop.interface overlay-scrolling false`，确认滚动条静止时始终可见。
   执行 `gsettings set org.gnome.desktop.interface overlay-scrolling true`，在同一窗口滚动，确认滚动条出现并在停下后淡出。
   核对门户日志中两次 `SettingChanged` 的布尔值，最后将设置恢复为原值。

```sh
grep -F 'Wayland Vulkan adapter' "$log/gallery.trace"
grep -E 'preferred_scale|set_destination|create_(immed|buffer)|wl_surface.*(enter|leave)|wl_output.*mode|sync_output|presented\(|zxdg_toplevel_decoration_v1.*configure' "$log/gallery.trace" | tail -100
gdbus monitor --session --dest org.freedesktop.portal.Desktop --object-path /org/freedesktop/portal/desktop >"$log/settings" &
monitor_pid=$!
```

单独验证整数回退时，关闭首个 Gallery 并以
`AMBI_WINDOW_BACKEND=wayland AMBI_WAYLAND_DISABLE_FRACTIONAL_SCALE=1 WAYLAND_DEBUG=client "$bin/gallery" 2>"$log/integer.trace"`
重启，将缩放从 100% 调到 200% 再回到 100%。桌面公布 `wl_compositor` v6 以上时检查
`wl_surface.preferred_buffer_scale`，较旧版本检查 `wl_output.scale`、表面的 enter/leave 与
`set_buffer_scale`。此开关仅用于此次整数路径检查。

**最小化、遮挡、工作区与恢复。** 在同一终端启动双窗口样例。它按顺序创建 `WSI target`（w1）和
`WSI peer`（w2），两个窗口持续动画。下列 `probe` 在目标窗口提交一次真实修改，然后读取两次同一进程中两扇窗的语义。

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

确认最大化的 peer 完全盖住 target，再运行 `probe`。执行 `agent w1 invoke fixture.control '"uncover"'`
还原 peer。执行 `agent w1 invoke fixture.control '"minimize"'` 最小化 target，运行 `probe` 后从桌面任务切换器
恢复 target。把 target 移到另一个工作区，让 peer 与终端留在当前工作区，再次运行 `probe` 并切回。
每个状态都检查 w1 的 value 加一、w2 的 tick 增长、恢复后画出新值，记录命令耗时。
以 `agent w1 invoke fixture.control '"choose"'` 打开文件选择器，选择或取消。需要托盘的桌面可运行
`go run ./e2e/testdata/lifecycle "$log/quit-marker"`（同样设置 `AMBI_WINDOW_BACKEND=wayland`），核对窗口的
tray 状态和托盘菜单。GNOME 需有 StatusNotifier/AppIndicator 宿主。

将 `xdg_toplevel.set_title` 经 `get_toplevel`、`get_xdg_surface` 关联到各自的 `wl_surface`，再按
`get_fifo` 和 `frame` 分配的对象 ID 核对 barrier 与回调。遮挡、最小化和恢复分别记下操作时间及相应的
回调、buffer 提交和 peer 的呈现进展。xdg-shell v6 以上的 `suspended` 是 `xdg_toplevel.configure`
状态数组中的枚举 9。若跟踪工具只输出数组长度，则将该状态记为未确认。保留实际捕获的协议和驱动日志。

```sh
grep -E 'get_xdg_surface|get_toplevel|set_title|get_fifo|set_barrier|wait_barrier|wl_surface.*(frame|attach|commit)|wl_callback.*done|xdg_toplevel.*configure|presentation_feedback.*presented' "$log/two-windows.trace" | tail -160
kill "$two_pid" "$monitor_pid"
```

要直接查看内部 `FrameInfo.Interval`，可在有兼容 Delve 的机器上从仓库根目录另起一次调试。
用可跨屏拖动的 Gallery，停在 `Frame` 入口查看新输出或刷新率变化后的值。继续执行后再移动窗口。
当表面跨多个输出且尚无可选的输出时，允许为零。调试器暂停会改变回调耗时。
实际动画节拍以上面独立运行的协议时间戳为准。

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

### Linux 无障碍（X11 与原生 Wayland）

Linux amd64 与 arm64 上的 X11（含 XWayland）和原生 Wayland 窗口均经 AccessKit 向 AT-SPI 发布无障碍树。
用 `AMBI_WINDOW_BACKEND=x11` 或 `AMBI_WINDOW_BACKEND=wayland` 选择后端；原生 Wayland 发布窗口和父节点相对的逻辑坐标，全局屏幕坐标因协议无顶层原点而退化为窗口局部坐标。

```bash
scripts/fetch-wgpu.sh "linux-$(go env GOARCH)"
scripts/fetch-accesskit.sh "linux-$(go env GOARCH)"
AMBI_WINDOW_BACKEND=x11 go run ./examples/gallery       # X11 / XWayland
AMBI_WINDOW_BACKEND=wayland go run ./examples/gallery   # 原生 Wayland
```

开启 Orca 后进入 Gallery 的 **Accessibility** 页。该页提供固定的按钮、勾选和禁用状态、列表、树、滑块，
以及单行、多行、只读、密码与从右到左的文本样本。在 **Forms & inputs**、**Collections** 和 **Virtual list**
继续走查复杂表单、虚拟行和滚动。树可用方向键展开与收起，当前锁定库缺少 AT-SPI 树项展开状态和专用动作。
实机验收时建议记录系统架构、窗口后端与桌面会话组合、Orca 开启顺序以及实际播报与事件日志。

应用只在桌面启用辅助总线、AccessKit 库可用且 AT-SPI 注册表有事件监听时发布窗口树。缺库或总线未启用时应用仍可运行。
排查时先核对当前窗口后端（日志含 `Wayland Vulkan adapter` 表示原生 Wayland）、Orca 已启动以及启动输出中的 `AccessKit unavailable`。
`AMBI_ACCESSKIT_LIB` 可指定库的绝对路径，设置后只查这一处。用 `AMBI_ACCESSKIT=0` 可关闭发布做对照。

无头外部树复测分两个入口：

- **X11：** `scripts/linux/atspi-test.sh`。先在 Linux 安装 Xvfb、`xauth`、`x11-utils`、`libxtst6`、D-Bus、`at-spi2-core`、`python3-gi`、`gir1.2-atspi-2.0` 和 Mesa lavapipe，并用上面的脚本获取锁定库。脚本以无 cgo 构建 Gallery，在隔离会话中对照独立 AT-SPI 客户端与 Agent 的树，并验证监听进出及缺库、总线关闭时的可用性。
- **原生 Wayland：** `scripts/linux/wayland-atspi-test.sh`。需要 `weston`（16.0.0+，带 `--fake-seat` 与 fifo-v1）、D-Bus、`at-spi2-core`、`python3-gi`、`gir1.2-atspi-2.0` 和 Mesa lavapipe。脚本在 Weston headless 下运行 1× 四场景（`external-tree`、`missing-library`、`disabled-bus`、`disabled-env`）和 2× 输出缩放的逻辑坐标外部树检查，兼容 `at-spi2-core 2.52` 与 `2.61+`（`IsEnabled` 随监听自动开关）。

性能复测在原生 Linux amd64 或 arm64 上运行 `scripts/linux/atspi-bench.sh <baseline-commit>`。
除上述依赖外，需要 Git 和 PATH 上的 `benchstat`。脚本交替运行十轮，输出缺库、辅助功能关闭、无监听和已激活
四组帧耗时和分配，以及启动到首帧、空闲唤醒和包体积。需要针对特定基准子集进行短项对比时，可用
`AMBI_ATSPI_BENCH_CASES`、`AMBI_ATSPI_BENCH_PATTERN` 和 `AMBI_ATSPI_BENCH_ITERATIONS=5000` 选择相同负载。
两版比较包体积时可加 `GOFLAGS=-buildvcs=false` 排除 VCS 元数据。

## 2. 最小应用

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

规则：

- 视图（View）是你的结构体指针，状态就放在字段里。`Render` 每次返回新的元素树；返回后不要再修改它，
  视图未失效时框架会继续使用这次的输出。
- `Render` 和组件的 `Build` 必须幂等：状态不变时连续调用两次，返回相同的树，第二次也不改变任何状态。
  按自己的字段给子视图字段赋值再 `cx.NotifyView` 满足这一条；在里面递增计数、追加切片、取走队列里的数据不满足。
  框架可能多调用几次，例如下面的 `AMBI_VERIFY_NOTIFY`。
- 事件处理器运行后，它所在的视图自动重新渲染；不需要 setState。
- 事件之外改了状态：`cx.Notify()`；后台 goroutine：先在 Render 或处理器里拿 `h := cx.Handle()`，
  之后 `h.Update(func(cx *ui.Cx){ ... })`（任意 goroutine 安全）。
- 在 `Render` 或组件 `Build` 里读取 `cx.WindowSize()` 后，窗口宽高变化时这个视图自动重新渲染；只改缩放比例不会。读取 `cx.WindowState()` / `cx.WindowActive()` 或订阅 `w.WindowStateSource()` / `w.WindowActiveSource()` 后，窗口展示状态或活跃态变化时仅对应的视图、组件或绘制期绑定自动刷新。
  调用 `cx.WindowScale()` 或 `cx.MeasureText` 后，缩放比例变化时重新渲染（`w.Scale()` 读取当前缩放倍率但不建立依赖）。
- 子视图：`ui.Embed(child)`；子视图只在自己失效时重新渲染。

`AMBI_VERIFY_NOTIFY=1` 检查遗漏的 `Notify`，所有构建都可用：每次 `Render`、`Build` 之后立即再调用一次，输出不同就报告不幂等；
每个完整构建的帧之后，再调用一次没有失效的视图和其中的组件，输出与缓存不同就报告“状态变了但没有 `Notify`”，并给出第一处不同的位置。
报告走 `app.OnError`（默认打印到 stderr，无头测试里是 `w.Errors()`），每处一次。检查期间 `Notify`、`NotifyView`、新建的 `Handle` 等不生效，
但拦不住通过你自己的指针做的写入，所以依赖上面的幂等规则。它只覆盖实际跑到的状态，只在闭包（列表行、Canvas 绘制函数）里读的状态查不到；
开着它时 `Render` 每次输出调用两三次，统计调用次数的测试会失败。

### 把频繁变化的部分放进独立视图

计数器、状态标签、列表行等经常变化的部分可以各自实现 `View`，通过 `Embed` 放入父视图。
只通知发生变化的视图，框架就能复用输入和元素状态未变的其他视图的构建结果，减少节点重建。
通常只重建失效的视图和通往它的祖先节点，其他视图不再逐个访问；但祖先要复制自己的子列表，成本随同级子节点数增长。
悬停、按下和焦点等元素状态变化不必再次调用视图的 `Render`；普通事件处理器或 `Notify` 引起的视图失效仍会重新渲染。
仅改变背景色、边框色、文字色或光标的悬停／按下，在满足快路径条件时可复用几何和语义，只重新绘制，成本通常更小。
其他状态变化仍需相关视图重新 build；包含 WebView、布局／进退场动画等情况也会完整处理。
构建之后的各阶段也按改动量计费：布局沿改动的路径重算，place 原样保留未变的子树，语义与无障碍只重算改动的节点及通往它们的路径，
绘制只访问可见的节点（屏幕外的子树不绘制，其中的 spinner 也不驱动帧）。所以“每行一个视图”时，改一行的帧只有路径上的祖先
复制子列表随同级子节点数增长，绘制随可见内容增长，其余与总行数基本无关。大量数据、成千上万个同级子节点继续使用虚拟化 `List`。

<a id="dynamic-child-ids"></a>

### 动态子元素使用稳定的数据 ID

会增删或重排的子元素，应使用数据自身的 ID，例如 `.ID(item.ID)` 或 `Slice(items, func(item Item) string { return item.ID })`。
不要用循环下标：中间插入或排序后，下标会指向另一条数据，悬停、焦点、编辑状态也可能跟到错误的行。
稳定 ID 同时帮助布局和视图缓存找到原来的节点。没有 ID 的静态装饰元素按父节点、子序号与种类匹配。

`AMBI_VERIFY_INCREMENTAL=1` 会比较增量帧与全量重建；同一父节点的全匿名子列表数量变化时，还会提示一次稳定 ID 的建议。
正常运行不收集这项诊断数据。

### 可复用组件（ComponentBase、KeyedState）

`ui.Element` 不能在 `ui` 包外直接实现。要写能放进 `.Child(...)` 的可复用组件，嵌入 `ui.ComponentBase`，
再用指针接收者写 `Build`：

```go
type Section struct {
	ui.ComponentBase
	ID, Title string
	Body      ui.Element
}

type sectionState struct{ open bool } // 私有类型，不会和别的组件的状态混用

func (s *Section) Build(cx *ui.Cx) ui.Element {
	st := ui.KeyedState[sectionState](cx, s.ID) // 跨帧保留；第一次是零值
	d := ui.Div().ID(s.ID).Column().Gap(4).
		Child(ui.Button("toggle", s.Title).OnClick(func(cx *ui.Cx) { st.open = !st.open }))
	if st.open {
		d.Child(s.Body)
	}
	return d
}

// 在任意视图的 Render 里：
ui.Div().Child(&Section{ID: "net", Title: "Network", Body: ui.Text("Proxy: off")})
// 测试与 Agent 用 "net/toggle" 定位按钮
```

规则：

- 组件本身不产生节点、不占 ID 层级：`Build` 返回的元素按组件所在位置的作用域取完整 ID；`Build` 里的
  `cx.ID(...)` 也从组件所在位置算起。`cx` 属于组件所在的视图，组件里的事件处理器运行后，重新渲染的是这个视图。
- `Build` 是所在视图输出的一部分：视图重新渲染时才调用；视图没有失效时直接复用上次的结果
  （`List` 行里的组件每帧都会构建）。`Build` 和 `Render` 一样不能阻塞，也不要调用 `cx.Notify()`。
- 嵌入了 `ComponentBase` 却没有 `Build`、组件嵌套超过 64 层（递归），都是帧构建错误，旧帧保留。
- `ui.KeyedState[T](cx, id)` 按（所在视图、`cx.ID(id)` 得到的完整 ID、类型 `T`）保存状态。所在视图重新渲染时
  没有再取用的状态会丢弃；视图没有重新渲染时全部保留；视图离开窗口或窗口关闭时释放。
- 组件需要按自己的事件（悬停、拖动）频繁重绘、又不想让所在视图跟着重新渲染时，用 `KeyedState` 持有一个内部视图：
  `Build` 里更新它的字段、`cx.NotifyView(inner)`，返回 `ui.Embed(inner)`。所在视图重新渲染时内部视图在同一帧
  按新属性重新渲染；内部视图自己的事件处理器只让内部视图失效。

```go
func (c *Chart) Build(cx *ui.Cx) ui.Element {
	inner := ui.KeyedState[chartView](cx, c.ID) // chartView 实现 ui.View
	inner.data = c.Data
	cx.NotifyView(inner)
	return ui.Embed(inner)
}
```

完整示例见 `examples/gallery/components.go` 的 `Rating`：Canvas 自绘、悬停只重绘内部视图、键盘、无障碍信息和 Agent 动作。

### 按键选择状态（SelectedKey、KeySelector）

大量自定义行组件共享同一个单选状态时，直接让每行读共享的 `ui.Value` 会在换选时唤醒全部行。可以由应用持有一个
`ui.Value[ui.SelectedKey[K]]` 作为权威来源，再用 `ui.NewKeySelector` 创建按键选择器，让行组件直接传自己的业务键查询：

```go
type fileRow struct {
	ui.ComponentBase
	id       string
	name     string
	selector *ui.KeySelector[string]
	onPick   func(string)
}

func (r *fileRow) Build(cx *ui.Cx) ui.Element {
	selected := r.selector.IsSelected(cx, r.id) // 只跟踪 r.id；换选时仅旧、新两行重建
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
	selected ui.Value[ui.SelectedKey[string]] // 零值表示无选中；不要按值放进动态切片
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
		return // 非法键（如不可比较的接口动态值或 NaN）在写入前被拒绝，保留旧选择
	}
	v.selected.Set(next)
}

func (v *fileList) clearSelection() {
	v.selected.Set(ui.SelectedKey[string]{}) // 写入零值即清空选中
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

规则：

- `SelectedKey[K]` 的零值表示无选中，`""` 和 `0` 经 `ui.NewSelectedKey` 构造后均可作为合法选中键；`Key()` 返回 `(key, ok)`。
- 键类型须满足动态可比较、自反且业务身份稳定：`NewSelectedKey` 对非法键返回错误，`IsSelected` 收到非法查询键时在登记订阅前 panic。
- 来源初始为空时，行端对合法键的 `IsSelected` 仍会登记订阅，后续选中对应键即可唤醒该行。
- 现有集合控件（`List`、`Table`、`Tree`、`RadioGroup`）继续使用各自既有的选择契约。

### 显式按键跳过（ui.Memo）

父视图因外层状态重新渲染时，未改变的数据行或子树可以用 `ui.Memo(key, build)` 按显式键跳过重建与重布局；内层依然支持读取 `ui.Value`、`ui.Derived`、`ui.KeySelector` 和保存 `ui.KeyedState`，内部来源变化时仍会沿路径独立重建该子树：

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

规则：

- `key` 必须包含 `build` 闭包含有的除可观察状态与环境接口（`WindowSize`、`WindowScale`、`MeasureText`、`TitleBarArea`、`LayoutDirection`、`Theme`、`WindowState`、`WindowActive`）外的全部可变输入；同一位置相同键必须返回等效子树，幂等要求与 `Render`/`Build` 相同。
- 键必须动态可比较且自反；传入 `nil` 回调、切片等不可比较接口动态值或 `NaN`（含复合键字段中的不可比较值与 `NaN`）会在登记前立即 panic，走帧错误回滚保留上一帧。
- 位置键由所在父节点与声明子索引决定；增删兄弟节点导致后续元素移动索引时会触发对应槽位按新键安全重建并在提交时清理旧槽位与订阅，不会泄漏。

### 按属性自动跳过组件（ui.Observed）

将 `ui.Observed` 嵌入指针组件并随父视图重建时，若组件字段仅由可跳过属性构成，帧构建器会按属性值与环境快照自动跳过未变化行的 `Build` 与子树重排，同时保留其内部对 `ui.Value`、`ui.Derived`、`ui.KeySelector` 的独立增量订阅与重算：

```go
type orderRow struct {
	ui.ComponentBase
	ui.Observed
	id       string
	tick     int
	selector *ui.KeySelector[string]
	onTap    func(*ui.Cx) // 运行期若保持 nil 则可跳过；传入非 nil 回调时保守重建
}

func (r *orderRow) Build(cx *ui.Cx) ui.Element {
	sel := r.selector.IsSelected(cx, r.id)
	return ui.Div().ID(r.id).Row().
		Child(ui.Text(fmt.Sprintf("%s #%d (sel=%v)", r.id, r.tick, sel)))
}
```

规则：

- `Observed` 与 `Memo` 不同：不要求字段实现静态 `comparable`，由框架按组件字段语义对比；同一位置、同一组件指针类型的纯值字段（含嵌套结构体、定长数组与浮点数，其中 `NaN` 恒视作变化）以及 `*ui.Value[T]`、`*ui.Derived[T]`、`*ui.KeySelector[K]`（按指针身份相等）未变且环境读取（`WindowSize`、`WindowScale`、`MeasureText`、`TitleBarArea`、`LayoutDirection`、`Theme`、`MenuBar`、`WindowState`、`WindowActive`）一致时直接跳过 `Build`。
- 为避免错误跳过可变状态与闭包捕获，只要组件含普通指针、切片、`map`、`interface`（含 `ui.Element`、`ui.Source[T]`、`any`）、通道、`unsafe.Pointer`，或首次传入了非 `nil` `func` 字段，组件都不会建立跳过槽位，而保持普通增量规则；若已建立槽位后传入非 `nil` `func`，当帧会强制重建。需要跳过携带回调闭包或切片的组件时，请改用 `ui.Memo(key, build)` 显式提供可比较键。
- 组件及其非边界子组件若读取或保存非可观察类型的 `ui.KeyedState[T]`（如普通可变结构体），当帧之后会保守退回每次重建，待不再使用普通 `KeyedState` 后自动恢复跳过；`ui.KeyedState[*ui.Value[T]]`、`ui.KeyedState[*ui.Derived[T]]`、`ui.KeyedState[*ui.KeySelector[K]]`、`ui.Animated` 及仅含它们的定长数组/结构体允许跳过。嵌入的子视图（`ui.Embed`）及其内层 `ui.Memo` 的状态独立隔离，不影响外层组件跳过判断。

### 绘制期反应式属性绑定（XxxFrom / PaintStyle / Animated.Value）

颜色、边框色、文字色、文字下划线、不透明度与纯绘制变换（`ScaleEffect`/`RotationEffect`）发生变化而布局不变时，可将 `ui.Source[T]`（含 `Value`、`Derived`、框架只读状态源 `ReadSource[T]` 及 `Animated`）直接绑在任意内置元素（全 40 种公开元素均已生成）的绘制期槽位上，由绘制阶段按当前帧时间实时求值并以只重画帧更新，不触发 `Render`、`Build` 或布局计算，且仅对视口内实际绘制的节点保持订阅，离开视口或关闭窗口时自动清理（其中 `ReadSource[T]` 内嵌 `Source[T]`，可同时在 `Derive(func(at ui.ReadContext) ...)` 中纯读取并直接传给绘制期与文本绑定；`Animated[T]` 仅暴露唯一读取入口 `Value(ui.FrameClock)` 并仅实现 `Source[T]`，在 `Derive` 内误用会在编译期直接报错拦截）：

```go
// 单属性零闭包绑定；Animated[T] 也可直接传入，在视口内以只重画方式 120 Hz 推进
card := ui.Div().ID(row.ID).Row().Padding(12).
	BackgroundFrom(&row.bgColor).
	OpacityFrom(&row.fadeAnim).
	ScaleEffectFrom(&row.scaleAnim).
	Child(ui.Text(row.Title).TextColorFrom(&row.fgColor))

// 组合多源并按选区或状态切换样式时使用 PaintStyle（仅允许绘制期属性；回调内另支持 Underline）
card.PaintStyle(func(at ui.FrameClock, s *ui.Style) {
	if sel.IsSelected(at, row.ID) {
		s.BorderColor(th.Accent).Background(th.Selection)
	}
})
```

规则：

- 全 40 种公开元素均提供 `.BackgroundFrom(Source[Color])`、`.BorderColorFrom(Source[Color])`、`.TextColorFrom(Source[Color])`、`.OpacityFrom(Source[float32])`、`.ScaleEffectFrom(Source[float32])`、`.RotationEffectFrom(Source[float32])` 与 `.PaintStyle(func(at ui.FrameClock, s *ui.Style))`；传入 `nil` 来源可清除对应单属性绑定。
- `PaintStyle` 仅允许修改 `Background`、`BorderColor`、`TextColor`、`Underline`、`Opacity`、`ScaleEffect`、`RotationEffect`；在回调中设置会影响布局或结构/物理边宽度等属性会报清晰帧错误并回滚保留上一帧。
- 优先级顺序为：`控件默认` < `静态样式` < `动态绘制绑定` < `交互状态样式（Hover/Focus/Active/Disabled/Dragging）` < `Transition 时间插值`。
- `Opacity` 仅在 `(0, 1]` 之间变化时全程只重画；跨过 `<= 0 ↔ > 0` 且影响语义树可见性或原生宿主（如 `WebView`）时会自动退回一次完整构帧以同步语义/宿主，其余场景继续只重画。

### 局部内容与内联观察边界（TextFrom / TextFunc / Observe）

仅局部文本或一个小片段子树随状态更新时，不需单独定义 `ComponentBase` 结构体，可直接使用 `ui.TextFrom`、`ui.TextFunc` 或内联局部边界 `ui.Observe`：

```go
// 1. 直接显示 Source[string]（如 Value[string]、Derived[string]），支持与静态/绘制样式链式组合
ui.TextFrom(&quote.priceText).FontSize(18).Mono().TextColorFrom(&quote.color)

// 2. 在无单独组件结构体的场景用 TextFunc 组合多源并格式化，仅重建该文本节点及路径
ui.TextFunc(func(at ui.FrameClock) string {
	return fmt.Sprintf("%d/%d (sel=%v)", done.Get(at), total.Get(at), sel.IsSelected(at, id))
}).Bold()

// 3. 对需要随条件或环境动态变化的局部小子树使用 ui.Observe，不连带外层 Observed 视图重渲染
ui.Observe(func(cx *ui.Cx) ui.Element {
	if !expanded.Get(cx) {
		return nil
	}
	return ui.Div().ID("detail").Column().Child(ui.Text(detail.Get(cx)))
})
```

选型对照：

| 需求 | 推荐原语 | 触发阶段与范围 |
| --- | --- | --- |
| 颜色、边框、不透明度、缩放/旋转 | `BackgroundFrom` / `TextColorFrom` / `OpacityFrom` / `PaintStyle` | 仅绘制重画（0 节点构建、0 布局，视口外 0 订阅） |
| 仅更新单个文本字符串 | `TextFrom(Source[string])` / `TextFunc(func(FrameClock) string)` | 仅局部文本组件路径重建与单节点重排 |
| 文本输入双向绑定状态 | `TextField`/`TextArea`/`Editor`/`SearchField`/`Combobox` `.Bind(*Value[string])` | 输入框内联组件读订阅与局部重建，不连带外层 `Observed` 视图重渲染 |
| 根据状态增删/切换局部元素或读 `Cx` | `Observe(func(*Cx) Element)` | 仅重算该内联边界子树，保留祖先缓存 |
| 多行列表跳过未变化数据行 | `Memo(key, build)` 或嵌入 `Observed` 的组件 | 父视图重渲染时整行跳过 `Build` 与布局，仍允许内部局部更新 |

规则：

- `TextFrom(nil)` 退化为空静态文本；`TextFunc(nil)` 与 `Observe(nil)` 会立即触发安全构帧回滚错误并保留上一帧。
- `Observe` 在外层 `Observed` 视图未重渲染（或外层 `Memo`/`Observed` 跳过）时作为稳定增量边界按路径局部重建；当外层重新执行 `Render` 时，`Observe` 会以最新闭包重新求值以防捕获的 Go 局部变量陈旧。
- 虚拟化容器（如 `List`）行滑出视口后，行内的 `TextFrom` / `TextFunc` / `Observe` / 绘制期绑定都会在提交时自动退订；`Render`/`Build` 幂等与不在构帧/绘制中写 `Value` 的规则同样适用。

## 3. 布局（CSS flexbox 与网格）

只为排列元素时用 `ui.Row(a, b)`、`ui.Column(a, b)` 或 `ui.Grid(a, b, ...)`。Row 默认交叉轴居中，Column 默认交叉轴伸展，Grid 默认行列两轴都伸展，都没有默认间距；
可用 `.Gap(8)`、`.GapX(12)`、`.GapY(8)` 或 `.AlignItems(...)` / `.JustifyItems(...)` 调整。有自己的背景、边框或内边距的盒子用 `ui.Div()`。

| 想要 | 写法 |
| --- | --- |
| 横排 / 竖排 | `.Row()`（默认）/ `.Column()` |
| 间距 | `.Gap(8)`、`.GapX()`、`.GapY()` |
| 内边距 / 外边距 | `.Padding(16)`、`.PaddingX()`、`.PaddingTop()`…；`.Margin…` 同理 |
| 固定尺寸 | `.Width(200)`、`.Height(40)`、`.Size(16)` |
| 自适应 / 取消上限 | `.WidthAuto()`、`.HeightAuto()`（还原默认固定宽高为自适应）；`.MaxWidthNone()`、`.MaxHeightNone()`（去掉 `Dialog`/`Tabs` 等默认最大尺寸上限；`MaxWidth(+Inf)` 报错并提示改用 `MaxWidthNone()`） |
| 撑满父元素 | `.WidthFull()`、`.HeightFull()`、`.SizeFull()`；百分比 `.WidthPercent(50)` |
| 占剩余空间 | `.Grow(1)`；等分 `.Flex1()`；不许被压缩 `.Shrink(0)` |
| 主轴对齐 | `.JustifyContent(ui.Center / ui.SpaceBetween / ui.End …)` |
| 交叉轴对齐 | `.AlignItems(ui.Center / ui.Stretch / ui.Baseline …)`、单个元素 `.AlignSelf(…)` |
| 换行 | `.FlexWrap()` |
| 绝对定位 | `.Absolute().Top(8).Right(8)`（相对父元素的内边距盒）；铺满 `.Absolute().Inset(0)` |
| 百分比偏移 | `.LeftPercent(25)` / `.RightPercent(25)` 以父元素内边距盒的宽为基准；`.TopPercent(25)` / `.BottomPercent(25)` 以高为基准 |
| 推开右侧元素 | 中间放 `ui.Spacer()` |
| 分割线 | `ui.Divider()` |
| 裁剪 / 滚动 | `.OverflowHidden()`、`.OverflowYScroll()`（滚动容器必须有 ID） |

- 滚动：`.OverflowYScroll()`（要 ID）。`.OnScroll(func(cx *ui.Cx, s ui.ScrollInfo) {…})` 在偏移、范围或视口
  变化后调用（`s.AtBottom()` 判断是否在底部，比如显示“新消息”按钮）；`.StickToBottom()` 从底部开始并在
  内容增长时保持贴底（向上滚动后脱离，滚回底部重新贴住）。`v.log.ScrollTo(cx, y, ui.ScrollOptions{})` 定位到逻辑偏移，
  `float32(math.Inf(1))` 定位到底部。获得焦点的滚动容器（`.Focusable()`）响应方向键、PageUp/PageDown、Home/End。
  键盘连续按键把步长累加到当前目标；减少动态效果开启时立即定位。`.ColumnReverse()` 的滚动
  容器从末尾开始、向上滚出内容（与 CSS 一致）。长列表用 `ui.List`（虚拟化）；行高不固定时用 `.EstimatedRowHeight(h)`（见第 6 节）。
- 根视图的元素自动填满窗口，所以根元素上的 `.Width/.Height` 不起作用；需要固定尺寸时包一层。
- 与 CSS 一样，固定 `.Width()` 的元素在一行放不下时仍会被压缩；不想被压缩就加 `.Shrink(0)`
  （按钮默认不收缩）。
- 设置了 `Grow` 的滚动容器 / List 自动 `flex-basis: 0`，用来“占满剩余空间并滚动”。
- 基线对齐（`ui.Baseline`）：容器设置 `.AlignItems(ui.Baseline)` 或子元素设置 `.AlignSelf(ui.Baseline)` 时，同一行（flex 行或网格行）按文字首行基线对齐：
  - 普通 `Text` 与富文本 `Rich` 取首行（有不同字号片段时按该行最大字号后的基线）；`Text("")` 保留一行支撑行基线，文本变空或不空时位置不跳动；
  - 单行 `TextField` 取框内垂直居中后的单行基线；
  - 多行 `TextArea` 与 `Editor` 取内容盒顶部未滚动时的第 0 行首行基线，不随内部滚动或增高而跳动；
  - 图标、图片、画布与无文字盒子没有文字基线，沿用 CSS 规则从自身边框底边合成基线。

### 网格布局（CSS Grid）

用 `ui.Grid(children...)` 或在 `Div` 上调用 `.Grid()` 开启二维网格布局。`Row()`、`Column()`、`RowReverse()`、`ColumnReverse()` 与 `Grid()` 互斥，最后调用生效。容器方法（`Grid`、`GridColumns`、`GridRows`、`GridColumnCount`、`GridAutoRows`、`GridAutoColumns`、`GridAutoFlow`、`JustifyItems`）仅暴露在 `*DivElement` 和 `*Style` 上，子项放置方法（`GridColumn`、`GridRow`、`GridColumnAuto`、`GridRowAuto`、`GridColumnSpan`、`GridRowSpan`、`JustifySelf`）适用于所有元素（在非网格父容器中忽略）。

```go
// 两列表单：标签列共享 max-content 宽度，输入列占满剩余空间，同行按首行基线对齐
form := ui.Grid(
	ui.Text("Name"), nameField,
	ui.Text("Notes").AlignSelf(ui.Start), notesArea,
	ui.Row(cancel, save).Gap(8).GridColumn(1).JustifySelf(ui.End),
).GridColumns(ui.TrackMaxContent, ui.TrackFraction(1)).
	GapX(12).GapY(8).
	AlignItems(ui.Baseline)

// 固定 3 等宽列（每列 minmax(0, 1fr)，不受超长内容撑宽）
equalCards := ui.Grid(items...).GridColumnCount(3).Gap(16)

// 自适应列数（按容器宽度自动填充至少 160px 的列）
responsiveCards := ui.Grid(items...).
	GridColumns(ui.TrackRepeatAutoFill(ui.TrackMinMax(ui.TrackFixed(160), ui.TrackFraction(1)))).
	GridAutoRows(ui.TrackFixed(96)).
	Gap(12)
```

| 能力 | 写法与说明 |
| --- | --- |
| 显式轨道 | `.GridColumns(tracks...)`、`.GridRows(tracks...)`；无参调用清除前层轨道 |
| 等宽列数 | `.GridColumnCount(n)` 等价于 `n × minmax(0, 1fr)`；注意单独的 `ui.TrackFraction(1)` 最小值为 `auto`、不比内容窄 |
| 轨道种类 | `ui.TrackFixed(px)`、`ui.TrackPercent(0..100)`、`ui.TrackFraction(fr)`、`ui.TrackMinMax(min, max)`、`ui.TrackFitContent(px)`、`ui.TrackAuto`、`ui.TrackMinContent`、`ui.TrackMaxContent` |
| 重复轨道 | `ui.TrackRepeat(n, tracks...)`、`ui.TrackRepeatAutoFill(tracks...)`、`ui.TrackRepeatAutoFit(tracks...)`（自动重复子轨须含定长或百分比分量，同轴最多一个且不可与无定长分量轨道混用） |
| 隐式轨道 | `.GridAutoRows(track)`、`.GridAutoColumns(track)`（默认 `ui.TrackAuto`，不接受 `TrackRepeat*`） |
| 自动放置顺序 | `.GridAutoFlow(ui.GridAutoFlowRow / Column / RowDense / ColumnDense)`，默认按行稀疏放置 |
| 子项位置与跨度 | `.GridColumn(index)`、`.GridRow(index)`（从 `0` 起，传 `< 0` 报构帧错误；回归自动放置用 `.GridColumnAuto()` / `.GridRowAuto()`）；`.GridColumnSpan(n)`、`.GridRowSpan(n)`（`n >= 1`） |
| 对齐与间距 | `.JustifyItems(a)` / `.JustifySelf(a)` 管行内方向（`Baseline` 按 `Start` 处理）；`.AlignItems(a)` / `.AlignSelf(a)` 管块方向；`.GapX()` / `.GapY()` 为列距与行距 |

- **分工**：`ui.Grid` 适合表单、仪表盘与中小规模卡片网格；大量同构条目用虚拟化的 `ui.GridView`（见第 6 节），列数据与表头排序用 `ui.Table`。
- **焦点、读屏与 RTL**：Tab 焦点与读屏始终遵循元素的源码声明顺序。`GridAutoFlowRowDense` / `GridAutoFlowColumnDense` 会回填前方空位、改变视觉顺序；需要视觉与键盘顺序一致时，优先保持默认稀疏流或按阅读次序声明子项。RTL 下第 `0` 列位于右侧、跨度向左延伸、`Start` / `End` 自动镜像。同一格内放置多项时，后声明者绘制在上层且优先命中。
- **构帧校验**：非法轨道（负值、`NaN`/无穷大、`TrackMinMax` 非法种类或同单位 `min > max`、隐式轨道传 `TrackRepeat*`、空或无定长分量的 `auto-fill`/`auto-fit`、同轴多个自动重复或混用非定长轨道、显式轨道数超 `10000`）以及非法索引（`< 0` 或 `>= 10000`）/ 跨度（`<= 0` 或 `> 10000`）都会明确返回构帧错误。

### 界面方向与逻辑边

新代码默认用开始/结束边。系统首选语言决定应用的初始方向。应用可以跟随自己的界面语言设置方向，每个窗口也可以单独覆盖。
在任意一层设置 `LayoutDirectionAutomatic` 即恢复继承。无头窗口可以通过 `HeadlessOptions.LayoutDirection` 固定测试方向。

```go
app.SetLayoutDirection(ui.LayoutDirectionRightToLeft)
w := app.OpenWindow(ui.WindowOptions{LayoutDirection: ui.LayoutDirectionLeftToRight}, preview)
w.SetLayoutDirection(ui.LayoutDirectionAutomatic)
```

`Row` 从开始边排列，RTL 下第一个子项在右边，声明次序和 Tab 次序保持稳定。`cx.LayoutDirection()` 在视图和组件中返回其继承的方向，在事件处理器中返回已呈现目标的方向。
子树可以覆盖方向，例如在 RTL 面板中保留从左到右的代码。内外边距、边框和逻辑圆角（`RadiusTopStart`、`RadiusTopEnd`、`RadiusBottomStart`、`RadiusBottomEnd`）按元素自己的方向解析，绝对定位的 `InsetStart` / `InsetEnd` 按定位容器的方向解析。

```go
ui.Div().Row().PaddingStart(16).PaddingEnd(8).Child(
    ui.Text("الحالة").MarginEnd(6),
    ui.Text("id = 12").LayoutDirection(ui.LayoutDirectionLeftToRight),
)
ui.Div().Absolute().InsetStartPercent(10).InsetEnd(8).BorderStartWidth(2).BorderColor(ui.Black)
```

同一侧同时有物理声明和逻辑声明时，逻辑声明优先，显式的零也有效。状态样式要用同名逻辑属性覆盖基础值，例如
`ui.Div().PaddingStart(12).HoverStyle(func(s *ui.Style) { s.PaddingStart(0) })`。
对接平台给出的物理插入量时可继续使用 `PaddingLeft`、`PaddingRight`。

普通横排滚动容器从逻辑开始边显示。RTL 下起点为 `X == 0`，向左滚动时偏移变为负值。方向切换后横向回到起点，纵向位置保留，同帧的显式揭示请求随后按新位置处理。

```go
ui.Div().ID("items").Row().OverflowXScroll().
    Child(ui.Button("first", "الأول").Shrink(0), ui.Button("last", "الأخير").Shrink(0)).
    OnScroll(func(cx *ui.Cx, s ui.ScrollInfo) {
        // In RTL, MinX is the leftmost position and MaxX is zero.
        log.Print(s.MinX, s.X, s.MaxX)
    })
```

#### 控件按键

| 控件 | LTR 左键 / 右键 | RTL 左键 / 右键 | 其他按键 |
| --- | --- | --- | --- |
| 横向 Slider、RangeSlider | 减 / 加 | 加 / 减 | 上加、下减，Home / End 到当前滑块数值的两端 |
| 横向 Split | 分隔条向左 / 右 | 分隔条向左 / 右 | 首个窗格位于开始侧，纵向 Split 仍使用上下键 |
| Tabs、单选 Segmented、RadioGroup | 上一项 / 下一项 | 下一项 / 上一项 | 沿用绕回规则，Tabs 的 Home / End 选择首末项，RadioGroup 和单选 Segmented 的上 / 下选择上一项 / 下一项 |
| 多选 Segmented | 上一分段 / 下一分段（仅移焦） | 下一分段 / 上一分段（仅移焦） | 单 Tab 位游走；Home / End 跳到首 / 末个启用分段；Space / Enter 切换当前焦点分段选中态；与最近的外层 Toolbar 或游走组同轴时融入其左右 / Home / End 游走序列，正交时保持独立 |
| MenuBar 标题 | 向左 / 右移动 | 向左 / 右移动 | 按屏幕上相邻的菜单标题移动 |
| Menu 子菜单 | 返回父菜单 / 进入子菜单 | 进入子菜单 / 返回父菜单 | 子菜单临时翻边时沿用同一组键，上下按菜单项顺序移动 |
| Tree | 折叠或到父项 / 展开或到首个子项 | 展开或到首个子项 / 折叠或到父项 | 上下按可见行移动 |
| Table | 横滚 −40 / +40 px | 横滚 −40 / +40 px | RTL 的左键向 `MinX` 移动，列宽拖柄位于结束边 |
| GridView | 移到左 / 右侧单元格 | 移到左 / 右侧单元格 | 数据列号和选择索引沿用模型顺序 |
| 自绘输入框和 Editor | 插入点向视觉左 / 右移动 | 插入点向视觉左 / 右移动 | 选择、删除和索引遵循逻辑文本顺序。Select 和 Combobox 的上下选择沿用数据顺序 |
| Switch | — | — | Space、Enter 切换，滑块从关闭的开始边移到开启的结束边 |

数字的增减、展开、选择和设值按控件的模型语义执行。数据索引和 Tab 焦点顺序沿用声明次序。

#### 图标与弹出层

- 导航和层级入口用 `ui.IconChevronForward`、`ui.IconChevronBackward`、`ui.IconArrowForward`、`ui.IconArrowBackward`。LTR 分别向右、向左，RTL 自动镜像。
- 描述物理方向时用 `ui.IconChevronLeft`、`ui.IconChevronRight`、`ui.IconArrowLeft`、`ui.IconArrowRight`，在两种界面方向下都指向字面方向。
- 以下普通图标也在 RTL 下自动镜像：`ui.IconUndo`、`ui.IconRedo`、`ui.IconExternalLink`、`ui.IconSidebar`、`ui.IconSidebarEnd`、`ui.IconSend`、`ui.IconReply`、`ui.IconReplyAll`、`ui.IconForwardMessage`、`ui.IconList`、`ui.IconLogOut`、`ui.IconTextAlignStart`、`ui.IconTextAlignEnd`。其余内置图标（包括 `ui.IconHelp`、`ui.IconFile`、`ui.IconMessage`、`ui.IconBook`、`ui.IconRotateClockwise`、`ui.IconHistory`、音量和媒体控制）不自动镜像。
- 不想让某个自动镜像的图标在 RTL 中翻转时，在它或它的祖先上设 `.LayoutDirection(ui.LayoutDirectionLeftToRight)`，例如 `ui.Icon(ui.IconUndo).LayoutDirection(ui.LayoutDirectionLeftToRight)`；是否镜像只看图标节点自己的布局方向。
- 需要为单个图标声明方向语义时用 `ui.Icon(name).MirrorInRightToLeft()`。自动镜像与实例声明同时出现时只翻转一次。镜像发生在图标方框内，随后应用显式变换。
- `ui.Anchored(child)` 默认放在锚点下方并对齐开始边。`Beside()` 优先放在结束侧，LTR 在右，RTL 在左，空间不足时尝试开始侧。
- `Position(x, y)` 使用窗口坐标指定左上角，右侧放不下时翻到给定点左侧，再挤进窗口。
  `AnchorRect(r)` 用窗口坐标中的矩形代替父元素边界，优先放在下方并对齐开始边，放不下时翻边再挤进窗口。框架的 `ContextMenu` 和 `Table.RowContextMenu` 对齐触发点的开始侧，RTL 优先从指针向左展开。
- 应用浮层用 `Trigger(&ref)` 声明打开它的元素，触发元素用 `Ref(&ref)` 绑定。配合 `OnDismiss`，再次按下触发元素会关闭浮层并吞掉本次激活，按其他元素则照常响应。用 `AnchorRect` 或 `Position` 的浮层若省略 `Trigger`，再点打开它的文本会在双击间隔后重开。
- 非菜单弹层用 `ui.Popover(id)`（非模态 `RoleDialog`），适合包含复选框、输入框或表单项的轻量浮层；建议设 `Label` 供读屏识别（若漏设触发元素时的 `OnDismiss` 或空 ID，会通过 `OnError` 报告且保持显示）。锚点按 `AnchorRect`、已绑定且非隐藏的 `Trigger(&ref)`、声明父元素的优先级选取，默认放在下方对齐开始边，`Above()` 放在上方，`Beside()` 放在结束侧（空间不足时自动翻边），`Gap(px)` 设置间距，`FocusOnOpen(true)` 在打开时聚焦内容首项（无焦点子孙时聚焦容器）：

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
- 内置 Tooltip 默认对齐锚点开始边并保持原焦点。换向时已打开的层按新方向重新布局，保留原焦点。
- `cx.Toast` 在窗口的底部结束角堆叠消息（LTR 右下、RTL 左下），方向取窗口。

### 按窗口尺寸切换布局

`cx.WindowSize()` 返回窗口内容区的逻辑像素尺寸。Overlay 窗口的内容区包含标题栏那一条。
X11 客户端装饰的边框画在内容边缘，系统边框在内容区之外。
在 `Render` 或组件 `Build` 中读取时，宽或高变化会重新渲染读取它的视图：

```go
func (v *Shell) Render(cx *ui.Cx) ui.Element {
	if cx.WindowSize().Width < 768 {
		return v.compactLayout(cx)
	}
	return v.wideLayout(cx)
}
```

- 断点由应用决定；框架不提供 media query 或预设断点名。
- 事件处理器、`Handle.Update` 和 `List` 行函数中也能读当前尺寸，但不会建立依赖。
- 在外层布局视图里读取，正文等内容放进 `ui.Embed`。拖动窗口时外层布局重新渲染，未失效的子视图不调用 `Render`。
- 读取 `WindowSize` 只跟随窗口尺寸；分栏或面板自己的尺寸用 `OnSizeChange`（见下节）。
- 若需读取当前窗口的物理到逻辑缩放倍率（例如选择高清资源或显示诊断信息），可在 `Render` 或组件 `Build` 中调用 `cx.WindowScale()`（仅在窗口缩放变化时重新渲染读取方），或在非响应式上下文中调用 `w.Scale()`（不建立依赖）。不可用、无窗或已关闭时二者均返回 `1`（无窗应用级上下文调用 `cx.WindowScale()` 也返回 `1`）。

### 跟随元素尺寸

`.OnSizeChange(func(cx *ui.Cx, s ui.Size) {…})` 在布局之后、绘制之前调用：元素首次出现时调用一次，之后每次尺寸变化再调用。
`s` 是边框盒的逻辑像素尺寸，已取整到物理像素。只移动位置不调用，隐藏时收到 0。元素要有 ID。

```go
ui.Div().ID("graph").Grow(1).OnSizeChange(func(cx *ui.Cx, s ui.Size) {
	if !v.fitted && s.Width > 0 {
		v.zoom = min(s.Width/v.content.Width, s.Height/v.content.Height) // 首次显示时适配容器
		v.fitted = true
	}
})
```

- 回调改了状态时，这一帧会在显示前重新构建，所以第一帧已经是适配后的样子，不会闪。回调所在视图自动重新渲染，不用调 `cx.Notify()`。
- 重新构建的次数有上限。尺寸一直在变时（例如回调又改变了元素自己的尺寸），这一帧照常显示，回调在显示后调用，变化出现在下一帧。
- 一帧里有多个元素尺寸变化时，按文档顺序调用。

### 观察视口可见性

`.OnVisibilityChange(opts ui.VisibilityOptions, fn func(cx *ui.Cx, info ui.VisibilityInfo))` 在帧提交后异步调用 `fn`：元素首次观察时调用一次，之后每当 `Visible` 布尔值翻转时再调用，并在曾为可见的元素卸载或移除观察器时补发一次 `Visible: false, Ratio: 0`（关闭窗口期间静默）。元素必须设置 `.ID()`。

```go
ui.Div().ID("chart").Height(240).OnVisibilityChange(
	ui.VisibilityOptions{
		Threshold: 0.25,
		Margin:    ui.EdgeMargins{Bottom: 400}, // 视口下方提前 400 px 预加载
	},
	func(cx *ui.Cx, info ui.VisibilityInfo) {
		v.active = info.Visible
	},
)
```

- `EdgeMargins` 为四边独立的逻辑像素有符号边距，仅作用于视口裁剪（窗口及滚动容器）：正值向外扩展（对齐 Web `IntersectionObserver` 的 `rootMargin`），负值向内收缩（内缩到空矩形时视为不可见）。非滚动 `OverflowHidden` 裁剪不会被 `Margin` 放大或缩小，因此被非滚动容器裁死的内容不会被正边距误复活，也不会因负边距误杀。可用 `ui.UniformMargins(v)` 同时设置四边。
- `VisibilityOptions.Threshold` 必须在 `[0, 1]` 内；为 0 时只要出现任意正面积交集（或 `Height(0)` 等零面积哨兵触碰扩边视口边界）即报告 `Visible: true`（零面积哨兵返回 `Ratio: 1`）。`Margin` 四边必须有限。
- `VisibilityInfo.Ratio`（范围 `[0, 1]`）是通知发生时刻的快照，不会在每帧滚动时连续推送。稳态滚屏未翻转 `Visible` 时零回调、零堆分配（最多 8 层嵌套滚区）。
- 同帧内多个观察者通知或卸载时按文档序回调；若元素保持相同 ID 但更换了所属视图或节点槽位，旧观察者会先收到 `Visible: false, Ratio: 0` 清理回调，新观察者再收到首次报告。
- 可见性真值由布局边界、滚动偏移、祖先及窗口裁剪（含表格固定列裁剪）、`ContentTransform` 和 `Hidden`/折叠态计算；`Opacity(0)` 与纯重画帧不计为不可见。
- 传入 `nil` 仅清除可见性观察器，不影响同一元素上的 `OnSizeChange`；两者可同时挂载在同一 `Div` 上互不干扰。

### 构建前测量文字

`cx.MeasureText(s, ui.TextStyle{Size, Bold, Mono})` 返回同样式的 `Text` 元素显示 `s` 所需的尺寸（逻辑像素），
不换行，`"\n"` 另起一行；`Size` 为 0 时用主题字号。宽度与文字元素的测量完全一致：把元素设成这个宽度，文字不会换行。
用于布局前就要知道尺寸的场合，例如给图布局算法提供边标签尺寸：

```go
label := cx.MeasureText("12.5 ms", ui.TextStyle{Size: 11})
edges = append(edges, Edge{From: a, To: b, LabelWidth: label.Width + 4, LabelHeight: label.Height})
```

- 结果随窗口缩放比例变化（取整到物理像素）。在 `Render` 或组件 `Build` 中调用时，缩放比例变化会重新渲染该视图。
- 字形按应用语言（`App.SetLang`）选择，不读元素上的 `.Lang`。
- 没有窗口的应用级上下文按缩放比例 1 测量。
- 绘制期在 `Canvas` 中用 `Painter.MeasureText`，它返回画布文字的实际宽度，不含文字元素的取整余量。

### 用绝对定位摆放 24 列网格

百分比参数用 0～100（例如 `25` 是四分之一）。固定行高时，横向按比例、纵向用像素。
绝对定位的子元素不撑开父元素，因此容器高度由最下面的面板决定；在面板的外层盒内加内边距留出间隙。

```go
const cols, rowH = 24, 30
bottom := 0
for _, p := range panels { // p 含 X、Y、W、H 和 Content（ui.Element）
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

## 4. 样式

`.Background(c)`、`.Border(1, c)`、`.Radius(8)`（或分角 `.RadiusTopLeft()` / `.RadiusTopRight()` / `.RadiusBottomRight()` / `.RadiusBottomLeft()` 与随 RTL 镜像的逻辑角 `.RadiusTopStart()` / `.RadiusTopEnd()` / `.RadiusBottomStart()` / `.RadiusBottomEnd()`；超大值按 CSS 规则等比缩放，`+Inf` 画成圆或胶囊，同一角上逻辑声明优先于物理声明，背景、边框、阴影、图片、焦点环与指针命中均跟随圆角轮廓）、`.Opacity(0.5)`、`.TextColor(c)`、`.FontSize(14)`、
`.Bold()` / `.FontWeight(ui.Semibold)`、`.Mono()`、`.TextAlign(ui.Center)`、`.LineHeight(1.4)`、
`.Cursor(ui.CursorPointer)`、`.Transition(150 * time.Millisecond)`（背景/边框/文字颜色与透明度渐变；更多动画见下面的“动画”）。
光标还有 `CursorText`、`CursorResizeEW`/`CursorResizeNS`（分隔条）和 `CursorGrab`/`CursorGrabbing`（平移）。
状态样式里也能设光标，按下即生效：平移画布写 `.Cursor(ui.CursorGrab).ActiveStyle(func(s *ui.Style) { s.Cursor(ui.CursorGrabbing) })`。
X11 的光标字体没有抓手，显示为手指和四向箭头。

颜色：`ui.RGB(0x2f6fde)`、`ui.RGBA(0x000000, 0.4)`、`ui.Hex("#2f6fde")`，主题令牌含前景色 `cx.Theme().Accent / Surface / Border / Text / TextMuted / Danger / Success / Warning / Scrim / Knob`、实心填充角色 `AccentFill / DangerFill / DangerHover / DangerActive / DangerText / SuccessFill / WarningFill` 与圆角阶梯 `RadiusSmall / Radius / RadiusLarge / RadiusExtraLarge`（`LightTheme()` 与 `DarkTheme()` 全部文字前景与实心填充组合均满足 WCAG 2.2 ≥ 4.5∶1）。换主题：
全局使用 `cx.App().SetTheme(ui.DarkTheme())`，局部子树换肤使用 `ui.WithTheme(theme, func(cx *ui.Cx) ui.Element { ... })`（`theme == nil` 时沿用外层主题；支持零根或单根容器嵌套且最内层胜出，不可直接返回 `ForEach`；进入边界会重置默认文字色/字号/字体族/字重/行高五项基线并让内置控件、滚动条、焦点环及内部或锚点于该作用域的弹层自动切换；自定义主题建议基于 `ui.LightTheme()` / `ui.DarkTheme()` 拷贝修改，若旧版字面量留空新增填充或 `Danger*` 令牌，`SetTheme` 与 `WithTheme` 均会按 `AccentFill→Accent`、`DangerFill→Danger`、`DangerHover/Active→DangerFill`、`DangerText→AccentText` 或白色、`SuccessFill→Success`、`WarningFill→Warning` 自动回退）。

状态样式（闭包里用同一套方法）：

```go
ui.Div().ID("card").Background(th.Surface).
	HoverStyle(func(s *ui.Style) { s.Background(th.SurfaceHover) }).
	ActiveStyle(func(s *ui.Style) { s.Background(th.SurfaceActive) }).
	FocusStyle(func(s *ui.Style) { s.BorderColor(th.Accent) })
```

状态样式闭包只能依赖传入的 `*ui.Style` 和闭包创建时已确定的值（如上面的主题色），不读视图字段、`Value` 或其他会变的数据，也不产生副作用。
框架可能在任一帧调用它，调用次数不定：悬停、按下等状态变化时，视图不重新 `Render`，框架按当前状态重新求样式。
要随数据变化的样式写在 `Render` 里，或用绑定（如 `BackgroundFrom`）。只改颜色、光标、下划线的状态样式不重建视图，也不重新布局；改尺寸、边距等布局属性时，所在视图会重新构建。

文字样式会继承（颜色、字号、粗细、等宽、对齐、行高）。

`ui.Text` 的状态样式需要 ID，没有 ID 时不生效。它们的变化立即到位，不随 `Transition` 过渡。
文字下划线用 `.Underline(ui.UnderlineSolid)`（还有 `UnderlineDotted`、`UnderlineDashed`、`UnderlineWavy`），按每行实际文字绘制，不画在省略号下，也不继承。
写在 `HoverStyle` 里只重画、不重新布局，例如可点击值的悬停提示
`ui.Text(v).ID("value").Selectable().HoverStyle(func(s *ui.Style) { s.Underline(ui.UnderlineDashed) })`。
`Rich` 片段自己的下划线和链接下划线优先。

### 样式复用

ambi 不提供全局通用逃生舱 `.Apply(func(*ui.Style))`，也不提供 Tailwind 数值档位或 `ShadowSm/Md/Lg` 这类缩写预设方法：布局与视觉属性各自使用显式类型化方法，色板、间距与时长刻度集中在 `*ui.Theme` 与值类型（如 `ui.BoxShadow`）中。跨视图或跨控件复用组合样式推荐以下三种纯 Go 写法：

1. **普通 Go 构造函数（推荐首选）**：把一组结构化外观和子元素插槽直接封装成函数，既能静态编译检查也方便增量复用：

```go
func inboxCard(th *ui.Theme, children ...ui.Element) *ui.DivElement {
	return ui.Div().Column().Gap(8).Padding(16).
		Background(th.Surface).Border(1, th.Border).Radius(th.Radius).
		Shadow(ui.BoxShadow{Offset: ui.Point{Y: 4}, Blur: 12, Color: ui.RGBA(0x000000, 0.16)}).
		Child(children...)
}
```

2. **带方法集约束的 Go 泛型样式 helper**：同一组链式样式需要复用到多个元素类型（如 `*ui.DivElement` 与 `*ui.TextElement`）时，用精准收敛的方法集接口约束泛型类型参数：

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

3. **状态闭包具名函数**：多处需要相同的悬停、按下或聚焦覆盖样式时，提取具名构造函数返回 `func(*ui.Style)`，只捕获传入的不可变值（如 `th *ui.Theme`），遵守上文状态样式的无副作用约束：

```go
func cardHoverStyle(th *ui.Theme) func(*ui.Style) {
	return func(s *ui.Style) {
		s.Background(th.SurfaceHover).BorderColor(th.Accent)
	}
}
```

### 动画

动画都是声明式的：写出目标状态，框架负责过渡，不需要逐帧代码。

```go
ui.Div().ID(card.ID).                    // 需要 ID：动画状态按元素 ID 保存
	AnimateLayout().                     // 排序、插入、删除、尺寸变化后滑到新位置/新尺寸（FLIP）
	Enter(ui.Motion{Y: -8}).             // 出现时从上方 8px、透明滑入
	Exit(ui.Fade).                       // 删除或 Hidden(true) 时淡出
	Transition(250 * time.Millisecond).Ease(ui.Spring) // 显式时长与曲线
ui.Overlay("confirm").Enter(ui.Fade).Exit(ui.Fade) // 对话框淡入淡出
```

- 曲线：`ui.EaseOut`（默认）、`ui.EaseIn`（加速离开，适合退场）、`ui.EaseInOut`（跨越屏幕的移动）、`ui.Linear`、
  `ui.Spring`（略欠阻尼的弹簧，`Transition` 的时长是它的响应周期；目标中途变化时保留速度，适合拖动、频繁重排）。
  自定义曲线：`ui.CubicBezier(x1, y1, x2, y2)` 与 CSS `cubic-bezier()` 相同（x 夹到 [0, 1]，y 可以超出 [0, 1] 做过冲）；
  `ui.SpringBounce(b)` 是回弹为 b 的弹簧（0 不过冲，最大 0.9，`ui.Spring` 就是 `SpringBounce(0.25)`）。
  曲线是可比较的值，可以存在包级变量里复用。
- `Transition(d)`（传入 `time.Duration`，如 `200 * time.Millisecond`）控制颜色、透明度、缩放和旋转的过渡时长，也控制 `AnimateLayout`、`Enter`、`Exit` 的时长。
  后三种动画默认使用主题的 `DurationMedium`（200 ms）。布局动画未声明 `Ease` 时使用 `EasingStandard`。
  应用元素的颜色、透明度、缩放和旋转过渡须显式设置正数 `Transition`。
  注意三态正交语义与 `Timing{}` 的区别（亦见 `ui.Style.Transition` 与 `ui.Timing` 的 godoc）：省略 `Transition` 表示不启用普通过渡、布局与进退场沿用 200 ms 默认值；显式传入 `Transition(0)`（或负数，统一归一为 `0`）表示主动禁用元素自身与未另设时序的布局/进退场动画（零计时器、立即到位）；而 `ui.Timing{}` 零值在 `EnterTiming`/`ExitTiming` 中代表“回退默认 `DurationMedium`（200 ms）+ `EaseOut` + 零延迟”，`ui.Timing{}.Duration(0)` 则显式请求 0 ms 立即到位。
- 延迟：`.Delay(d)`（`time.Duration`，负值归一为 `0`）推迟元素所有动画的开始（颜色、透明度、缩放、旋转、`AnimateLayout`、`Enter`、`Exit`），
  延迟期间停在当前值，中途改目标时从当时的值重新延迟。错峰进场：第 i 行写 `.Delay(time.Duration(i) * 20 * time.Millisecond)`。
  没有 `Transition` 的样式变化和被减少动态效果抑制的变化立即到位。拖放松手后立刻开始回位。写在 `HoverStyle` 等状态样式里时，
  延迟只影响进入该状态的过渡。延迟期间窗口也按刷新率出帧。
- 进场、退场分开设：`.EnterTiming(ui.Timing{}.Duration(300 * time.Millisecond).Ease(ui.SpringBounce(0.3)))`、
  `.ExitTiming(ui.Timing{}.Duration(120 * time.Millisecond).Ease(ui.EaseIn))`。设了就整体替代该方向的
  `Transition`、`Delay`、`Ease`；未指定的选项分别使用 `DurationMedium`、`EaseOut` 和零延迟（调用 `.Duration(0)` 显式设为 0 ms 立即到位）。
- `Motion{Opacity, X, Y, Scale}` 是进入的起点/退出的终点：零值 `ui.Fade` 为完全透明、原地；`Motion{Y: 8}` 淡入并从下方
  8px 滑入；`Motion{Opacity: 1, X: -24}` 只滑动不淡化；`Motion{Scale: 0.96}` 淡入并从 96% 放大（0 与 1 都是不缩放）。
- 缩放、旋转：`.ScaleEffect(0.97)`、`.RotationEffect(math.Pi / 4)`（弧度，顺时针），原点 `.EffectOrigin(x, y)`
  （边框盒的比例，默认 (0.5, 0.5)，也作用于 `Motion.Scale`）。写了 `Transition` 时它们像颜色一样过渡，例如按下时略缩小：
  `.Transition(120 * time.Millisecond).ActiveStyle(func(s *ui.Style) { s.ScaleEffect(0.97) })`。它们只改绘制，布局、命中仍按原盒子；
  要连命中一起变换，用外层 Div 的 `ContentTransform`。WebView 和平台文本框不能缩放、旋转（构建错误）。
- 透明度：`.Opacity(0.5)` 默认把元素及整个子树作为一组整体淡化，重叠的子元素不会互相透出；当子树仅包含单图元或少数互不重叠且无旋转缩放的图元时，渲染层自动乘入图元透明度而免建离屏纹理。
  进场、退场的淡化同样整组生效。
- 只动画“绘制”：布局、命中测试、焦点、语义树和 Agent 立即看到最终状态。滑动中的元素按最终位置响应点击；
  `w.Click`、`w.Find` 不需要等待动画。
- 进入只在元素出现在“已经显示的容器”里时播放（最近的带 ID 祖先上一帧就在）：窗口第一帧、整块新出现的面板
  内部、滚动进入可见区的 List 行都不播放。退出时元素立刻从语义树、命中测试和 Tab 顺序中移除，框架把它最后
  一帧的画面作为“残影”画完退出动画（不可点、不可聚焦、Agent 看不到），容器本身被移除时不画残影。
- 退场中以同一 ID 或 List 行 key 重新出现时，从残影已呈现的透明度、偏移和缩放接续。重新出现的帧只绘制当前元素，
  同一帧恢复命中、焦点资格和语义。
- `List` 的行：把 `Enter/Exit/AnimateLayout` 写在行函数返回的 Div 上（不必加 ID），按行 key 生效：
  删除一行时它淡出、下面的行滑上来（见 `examples/todo`）。通知（toast）默认滑入、淡出，新通知把旧的推上去时也会滑动。
- 换父元素：ID 是路径，元素移到另一个容器后 ID 就变了，`AnimateLayout` 会当成“旧的退出 + 新的进入”。
  用 `.AnimateLayoutAs(key)`（key 在窗口内唯一，例如 `"card-42"`）按 key 而不是 ID 追踪：看板卡片移到另一列时
  从原位置滑过去，滑动期间画在最上层（不被两列的裁剪截断），不播放退出/进入（见 `examples/kanban`）。
- 拖放：带 `AnimateLayout` 的拖动源松开后从预览（指针）位置滑到新位置，取消拖动时滑回原位。
- 尺寸动画只改变盒子自身（背景、边框、圆角裁剪）的绘制尺寸，子元素直接在最终位置；文字不会在动画中重排。
- 不可见（滚出视口、被裁剪、`Hidden`）的元素不请求帧；动画结束后不再请求帧；纯动画帧不改变语义修订号，
  Agent 的 `wait {idle: true}` 不等动画。
- 开销：静止的动画元素不影响视图复用；滑动、进入、退出的动画帧只重画，不重新调用 `Render`、List 行函数，
  也不重新布局。同时有颜色/透明度/缩放/旋转过渡在动、窗口里有 WebView、正在拖放或有别的界面变化时，这些帧完整构建。
  静止的缩放直接按缩放绘制；旋转、缩放的动画和需要离屏合成的整组透明（存在重叠子图元、旋转缩放、非均匀边框或超限图元数）在离屏层里合成，每层多一次绘制和合成，
  铺满窗口的复杂子树整组淡化就要建窗口大小的层；纯叶子或少数互不重叠图元的 `.Opacity` 零离屏合成。
- 减少动态效果开启时，macOS、iOS 保留颜色与透明度过渡，进退场只淡化，缩放、旋转、布局滑动和拖放回位立即到位。
  其他平台一切立即完成。Spinner 和不定进度指示器照常。应用可用 `cx.App().SetReducedMotionOverride(true)` 覆盖系统设置，
  开启时采用平台对应行为，`ClearReducedMotionOverride()` 恢复跟随系统。
- 测试：`HeadlessOptions{ManualClock: true}` + `w.Advance(d)` 推进动画，`w.Animating()` 查看是否在请求帧；
  不开手动时钟时动画立即完成，原有测试不受影响。

#### 内置控件动效

`LightTheme()` 和 `DarkTheme()` 的 `DurationFast`、`DurationMedium`、`DurationSlow` 分别为 120、200、300 ms，
`EasingStandard`、`EasingEnter`、`EasingExit` 分别为 `EaseOut`、`EaseOut`、`EaseIn`。
从内置主题复制并覆盖所需字段，再通过 `App.SetTheme` 应用。时长为零或负数时统一归一为 `0`（立即到位，可在主题级关闭内置动效）；仅传入 `nil` 主题时回退 `LightTheme()` 默认时长。
曲线的零值即 `EaseOut`，所以主题字面量省略 `EasingExit` 时使用 `EaseOut`。
应用元素仍可通过 `Transition(0)` 立即到位。

Switch 拇指和 Tabs 指示条随状态变化滑动。Tooltip、Menu、Select 的退出残影不占用点击或焦点，
Menu 和 Select 关闭时只淡出。Dialog 在打开首帧建立模态范围，遮罩淡入和卡片进场分别采样。
键盘换焦时，新焦点环立即以 `Theme.Focus` 的强度绘制，旧环淡出。布局、命中、焦点和语义都使用最终盒子。
macOS、iOS 的减少动态效果保留淡化、轨道颜色与焦点环过渡。Windows、X11 的减少档使这些动效立即完成。
Gallery 的 Motion 页面可体验这些交互。

#### 动画值

样式表达不了的数值（进度、图表、自绘内容、抖动的偏移）用 `ui.Animated[T]`，T 是 `float32`、`Point`、`Size`、`Color` 或 `Rect`：

```go
type upload struct {
	progress ui.Animated[float32] // 零值静止在 0
	shake    ui.Animated[float32]
	done     bool
}

func (u *upload) Render(cx *ui.Cx) ui.Element {
	bar := ui.Canvas(func(p *ui.Painter) {
		w, _ := p.Size()
		p.FillRect(0, 0, w*u.progress.Value(p), 8, ui.RGB(0x3b82f6)) // 在 Canvas 里读：只重画
	}).Width(200).Height(8)
	return ui.Div().Column().Gap(8).Child(bar,
		ui.Button("start", "Upload").OnClick(func(cx *ui.Cx) {
			u.progress.AnimateTo(cx, 1, ui.Timing{}.Duration(time.Second).Ease(ui.EaseInOut)).
				OnSettled(func(cx *ui.Cx) { u.done = true })
		}),
		ui.Text("Wrong code").MarginLeft(u.shake.Value(cx))) // 在 Render 里读：动的期间每帧重渲
}

// 抖动：u.shake.Keyframes(cx, ui.Timing{}.Duration(450 * time.Millisecond), 0, -8, 8, -6, 6, 0)
```

- 动画值由应用持有（视图结构体的字段，或 `KeyedState`），只在 UI 线程使用。
- `AnimateTo(cx, target, timing)` 从当前值出发，弹簧保留速度；目标与当前目标相同时什么都不做，所以也可以在 `Render` 里声明式地调用。
  `Keyframes(cx, timing, values...)` 依次经过各值，`Duration` 是总时长、各段等分；`Loop` 像 `Keyframes` 一样走完后从头重复，永不结束。
  未指定时长（`ui.Timing{}`）时取当前主题的 `DurationMedium`，调用 `Timing{}.Duration(0)`（或负数）则显式请求 0 ms 立即到位；进行中的动画保持开始时解析的时序。
  开启减少动态效果后，`AnimateTo` 到目标，`Keyframes` 到最后一个值，macOS、iOS 的 `Animated[Color]` 仍可过渡；`Loop` 停在首值。
  `Set(v)` 立即跳到 v 并停止动画（包括 `Loop`）；`Target()` 是最近的目标。`.Delay(d)` 推迟开始，`Loop` 只推迟第一遍。
- 在哪里读决定开销：`Render` 里 `Value(cx)` 在动的期间每帧重渲所在视图（与 `RequestAnimationFrame` 相同）；
  `Canvas` 绘制回调里 `Value(p)` 只重画，不调用 `Render`、不布局（与 Spinner 相同）；事件处理里读只取值，不请求帧。
  视图不渲染、`Canvas` 不绘制（隐藏、滚出视口）时不请求帧。只改绘制的动画尽量放在 `Canvas` 里读，
  尤其是 `Loop`：在常显的视图里它让窗口一直按刷新率出帧。
- `OnSettled(fn)`：最近一次 `AnimateTo`、`Keyframes` 结束后在 UI 线程运行一次，按修改处理，之后重渲开始动画时的视图；按定时器触发，
  视图不可见时也运行。动画已经结束（例如减少动态效果下立即完成）时调用，回调稍后运行一次，不在调用里同步运行。
  动画被新的 `AnimateTo`、`Keyframes`、`Loop` 或 `Set` 取代时不运行；还没运行时再调用会替换原来的回调，运行过之后再调用不做事，
  所以在 `Render` 里每次写 `AnimateTo(…).OnSettled(…)` 不会叠加，也只运行一次。窗口关闭后不运行。重复的动画用 `Loop`，
  不要在 `OnSettled` 里反复 `AnimateTo`。

### 按显示节拍自定义更新（OnNextFrame）

需要按显示刷新节拍推进自定义模拟（如物理积分、惯性减速、视频帧采样）且只在数据真变化时出帧，用 `cx.Handle().OnNextFrame`（一次性可取消回调，也可从后台 goroutine 持有 `*ui.Handle` 调度与取消）：

```go
h := cx.Handle()
var cancel func()
cancel = h.OnNextFrame(func(frameTime time.Time) {
	if !stepPhysics(frameTime) {
		return // 未更新任何 Value 或视图状态时，当拍直接跳过构建、绘制与 GPU 提交
	}
	offset.Set(curOffset) // 修改 Canvas 独占读取的 Value，当拍直接只重画、0 Render/0 布局
	if moving {
		cancel = h.OnNextFrame(...) // 需要下一拍时再单次续订，停拍即回零唤醒空闲
	}
})
```

- 回调收到同拍单调视觉采样时间 `frameTime`（与 `Painter` / `Animated` 共用同一帧时钟），且早于派生值稳定和绘制决策执行。
- 仅运行一次，不在同一拍里再次执行回调内新登记的续订；调用 `cancel()` 可幂等取消尚未开始执行的回调（若回调已开始执行，`cancel()` 不阻塞并允许该次执行自然结束）。
- 窗口隐藏、完全遮挡或视图卸载/关窗期间自动暂停或清理释放闭包，恢复可见时不逐拍补发跳过的节拍。
- 声明式定起终点插值动画仍首选 `ui.Animated[T]`；每帧强制重渲整个视图时用 `cx.RequestAnimationFrame()`。

## 5. 文字

- `ui.Text(s)` 默认在容器宽度内换行。
- `.Truncate()`：单行，放不下以“…”结尾；`.MaxLines(2)`：最多两行。
- 字体族：`ui.FontFamilies("Inter", ui.FontSansSerif)` 构造有序、可比较的族列表，定义一次反复使用。
  `.FontFamily(f)` 作用于元素及其子树（继承），`ui.Span(…).FontFamily(f)` 只作用于片段，`Theme.FontFamily` 是窗口和浮层的默认值。
  每个参数是一个完整族名，不区分大小写，逗号和引号都是名字的一部分。通用族是 `ui.FontSansSerif`、`ui.FontSerif`、
  `ui.FontMonospace`、`ui.FontSystemUI`；`.Mono()` 等于 `.FontFamily(ui.FontFamilies(ui.FontMonospace))`，后写的生效。
  找不到的名字跳过；列表里没有通用族时，缺的字符由 `sans-serif` 兜底。
- 应用字体：`app.RegisterFont(data)`、`app.RegisterFontFS(fsys, "fonts/*.ttf")` 返回登记的族名，原样传给 `ui.FontFamilies` 即可
  （如 `Acme, Inc.`）。注册后所有窗口重排；应用字体只在被点名时使用。
- 长词折行 `.OverflowWrap(…)`（继承）。默认 `ui.OverflowWrapNormal`：只在空格等处换行，放不下的长词溢出。
  窄容器里显示 URL 或文件路径时用 `ui.OverflowWrapBreakWord`，长词在行内拆开：

  ```go
  ui.Text("/Users/me/Library/Application Support/ambi/settings.json").OverflowWrap(ui.OverflowWrapBreakWord)
  ```

  `ui.OverflowWrapAnywhere` 同样拆开长词，区别在最小内容宽度：Anywhere 按拆开后最宽的字素算，BreakWord 仍按最宽的词算。
  所以在最小内容宽度的网格列里，前者收窄到一个字素，后者保持整词宽（`MaxLines` 不影响最小内容宽度）：

  ```go
  ui.Grid(ui.Text(url).OverflowWrap(ui.OverflowWrapBreakWord)).GridColumns(ui.TrackMinContent) // 列宽 = 最长的词
  ui.Grid(ui.Text(url).OverflowWrap(ui.OverflowWrapAnywhere)).GridColumns(ui.TrackMinContent)  // 列宽 = 最宽的字素
  ```

  `TextArea`、`Editor` 和 `Table` 的换行列默认 `Anywhere`；`TextArea`、`Editor` 设成 `Normal` 时，长行横向滚动。
- 语义标签（Agent、无障碍、测试）始终是完整文本。
- 中文、日文、韩文自动回退到系统字体。
- 语言：同一个汉字在简体、繁体、香港、日文、韩文中写法不同，按语言选字体。默认跟随系统首选语言；
  `app.SetLang("ja")` 设应用默认，`.Lang("ko")` 作用于元素及其子树（继承，任何元素都可设），
  `ui.Span("直角").Lang("ja")` 只作用于片段。值为 BCP 47 标签：`zh-Hans`、`zh-Hant`、`zh-HK`、`ja`、`ko`、`en-US`…
  只有内容语言与界面语言不同时才需要设置。
- 富文本：`ui.Rich(ui.Span("运行 "), ui.Span("go test").Mono(), ui.Span(" 通过").Bold().TextColor(th.Accent))`，
  片段可加粗、斜体（`.Italic()`，字体没有斜体时自动倾斜）、等宽、着色、下划线、删除线、单独字号
  （`.FontSize(20)`：这一行按最大的片段加高，所有片段共用基线）、以及行内装饰盒
  （`.Background(c)`、`.Border(w, c)`、`.Radius(r)`、`.Padding(v)` / `.PaddingX(v)` / `.PaddingY(v)`，
  跨行或 Bidi 拆段按 CSS `slice` 模式仅首尾计费 `PaddingX` 并在切口保持开口，`PaddingY` 纯视觉外扩不改默认行高），
  像一段文字一样换行；它就是 Text
  （Truncate、MaxLines、Selectable、ID 都可用），语义标签是纯文本。
- 链接：`ui.Span("文档").Href("https://...")` 默认在激活时通过 `cx.OpenURL` 打开外部链接（禁止 `file:`；未设自定义动作时默认需 `ui.Mutate` 能力）；需要应用内跳转时用 `.Link(func(cx *ui.Cx) {…})` 或 `.LinkAction(OpenDoc.With(id))`（同时设置时优先于 `.Href` 默认打开行为；Agent 需要的能力取自动作，`Link` 与 `OnClick` 一样按 mutate 处理）。链接用强调色，悬停或键盘聚焦时加
  下划线、指针变成手形；Tab 能聚焦每个链接，Enter 激活。含链接的 Rich 必须有 ID：每个链接是它的语义子节点
  （role `link`、标签为链接文字），完整 ID 是 `<文字 ID>/link0`、`link1`…（按链接出现顺序），测试里
  `w.Click("doc/p3/link0")`。可选中的文字上，从非链接处拖动照常选择。示例：`examples/markdown`。
- `.Selectable()`（需要 ID）：可用指针选择并 mod-c 复制，mod-a 全选；没有选区时 mod-c 交给快捷键。
  双击选词，三击选段（硬行及其换行），按住拖动可按词或按段扩展。
  `OnClick` 可以激活可选文本并得到所点行的窗口矩形。指针单击在双击间隔后确认，Enter、空格与 Agent 立即触发。
  每个窗口保留一处只读文本选区。失焦时用 `Theme.SelectionInactive` 绘制，在另一段文本开始选择或按下输入框时清除。
  `cx.SelectedText(id)` 用完整 ID 读取所选原文，可用于应用的右键菜单。该 ID 下没有可见的只读文本选区时返回空字符串。

## 6. 控件

```go
ui.Button("save", "Save").Primary().Action(Save)           // 或 .OnClick(func(cx *ui.Cx){…})
ui.Button("del", "Delete").Destructive().OnClick(…)         // 实心危险填充（Toolbar 内亦保持实心）；配 .Subtle().Destructive() 为轻量红字
ui.Button("submit", "Submit").Loading(v.submitting)         // 加载态：纯文字 0 px 防抖居中 Spinner，有图标原地替换，保留焦点与语义 Busy，屏蔽点击/快捷键/Menu/悬停跳变
ui.Button("add", "Add").Icon(ui.IconPlus)                   // 图标 + 文字；只要图标：Button("del", "").Icon(ui.IconTrash).Label("Delete")
ui.Button("deploy", "Deploy").Content(ui.Row(ui.Icon(ui.IconFile), ui.Text("Deploy")).Gap(6))
// ↑ 自定义纯展示内容（传 nil 恢复默认图标/文字，默认改用 MinHeight 可随内容增高；放入可交互子元素会让构建报错并保留旧帧）。内容无文字时请设 Label；Menu 下拉箭头仍仅在构造标签非空时显示，可溢出 Toolbar 的菜单标题取构造标签或 Label。
ui.Button("bold", "B").Label("Bold").Checked(v.bold).OnToggle(func(cx *ui.Cx, on bool) { v.bold = on })
// ↑ 切换按钮：语义是带 checked 的 button（macOS AXCheckBox/AXToggle），Agent 用 toggle。几个独立切换放进
//   ui.Div().Role(ui.RoleGroup).Label("Format")
ui.Segmented("view", v.view).Label("View").
	Add(
		ui.Segment("edit", "Edit").Icon(ui.IconEdit).Tooltip("Edit mode"),
		ui.Segment("preview", "Preview").Icon(ui.IconEye).Tooltip("Preview mode"),
	).
	OnSelect(func(cx *ui.Cx, key string) { v.view = key })
// ↑ 分段控件单选模式：语义同 RadioGroup（分段 view/edit、view/preview 是 radio），Tab 停在选中项，方向键移动并选中；也可直接用 .Option(key, title)

ui.Segmented("style", "").Label("Text style").
	SelectedKeys(v.styles).
	Add(
		ui.Segment("bold", "").Icon(ui.IconBold).Tooltip("Bold"),
		ui.Segment("italic", "").Icon(ui.IconItalic).Tooltip("Italic"),
		ui.Segment("underline", "").Icon(ui.IconUnderline).Tooltip("Underline").Disabled(true),
	).
	AllowEmpty(true).
	OnToggle(func(cx *ui.Cx, key string, selected bool) { v.toggleStyle(key, selected) })
// ↑ 分段控件多选模式：纯图标段省略 Text 节点并以 Tooltip 作为无障碍名称回落；组语义为 RoleGroup + 独立 toggle RoleButton，单 Tab 位内方向键/Home/End 仅移焦、Space/Enter 切换选中态
ui.Checkbox("done", item.Done).Text("Done").OnToggle(func(cx *ui.Cx, v bool) { item.Done = v })
ui.Checkbox("wifi", v.wifi).Text("Wi-Fi").Switch().OnToggle(…)  // 开关样式（role "switch"）
ui.Checkbox("all", allDone).Mixed(someDone && !allDone).Text("All").OnToggle(…) // 三态：画横线，语义 mixed；点一下变成选中
ui.Checkbox("sync", v.sync).Text(longLabel).Wrap().OnToggle(…) // 标签默认单行截断；Wrap() 按宽度折行，Wrap(2) 最多两行再加省略号
// ↑ 折行时指示框（复选框、Switch 轨道、单选圆点）与第一行文字的中线对齐，读屏标签总是完整文字。Radio 同样有 Wrap，设了 Content 时忽略
ui.RadioGroup("size", v.size).Label("Size").
	OnSelect(func(cx *ui.Cx, size int) { v.size = size }). // 或 .Action(SetSize)（*ui.ActionOf[T]）
	Child(
		ui.Radio("small", 0).Text("Small"),
		ui.Radio("medium", 1).Text("Medium"),
		ui.Radio("large", 2).Text("Large"),
	) // 单选组（role radiogroup，竖排，Gap 8）；组保存选中值，选项声明自己的值，没有匹配值时整组不勾
// ↑ 组是一个 Tab 停靠点：选中的那项，没有选中时是第一个可用项。方向键在组内移动并请求改选（↑← 上一个，↓→ 下一个，
//   首尾循环，跳过禁用项）；再次选择已勾选的项不派发。不在组里、值类型与组不符、组内值重复或接口类型的 T 都是构建错误
//   （经 OnError 报告，这一帧照常构建：不在组里或类型不符画成未勾选且无效果，重复值只有第一项能勾选和停靠）
ui.RadioGroup("theme", v.theme).Label("主题").Row().Gap(12).
	OnSelect(func(cx *ui.Cx, theme ThemeMode) { v.theme = theme }).
	Child(ui.Radio("light", Light).Label("浅色").Padding(12).Radius(10).Border(1, border).
		Content(ui.Column(preview, ui.Text("浅色")).Gap(6)))
// ↑ 卡片式选项：Content 接收一个元素，替换圆点和文字；nil 恢复默认。读屏只看到一个 radio；内容里不能有按钮、输入框等接收输入的元素，
//   也不能挂 OnWheel、OnPointerMove、OnPointerLeave、OnDragOver、OnKeyDown
ui.Disclosure("details", "More details", v.open).
	OnToggle(func(cx *ui.Cx, open bool) { v.open = open }).
	Content(ui.Text("Hidden until expanded").ID("note"))
// ↑ 单项展开区：标题行（<id>/title，role button、带 expanded）响应点击、Enter/Space 及 Agent 的 expand / collapse。
//   内容包在 <id>/content 下（子 ID 为 <id>/content/<子 ID>），只在展开时降成节点，传 nil 清除；Disabled(true) 禁用整个子树
ui.Toolbar("format").Label("Formatting").
	OverflowItems(ui.MenuItem{Title: "Customize…", Action: OpenCustomize}).
	Child(
		ui.ToolbarItem(ui.Button("new", "New").Icon(ui.IconPlus).OnClick(…)).Pin(),
		ui.Button("bold", "Bold").Checked(v.bold).OnToggle(…),
		ui.Divider(),
		ui.Spacer(),
		ui.ToolbarItem(
			ui.RadioGroup("mode", v.mode).Row().Label("View mode").OnSelect(…).
				Child(ui.Radio("list", 0).Text("List"), ui.Radio("grid", 1).Text("Grid")),
		).Priority(ui.ToolbarPriorityLow).Overflow(
			ui.MenuRadioGroup("mode", v.mode).
				Item(0, ui.MenuItem{ID: "list", Title: "List"}).
				Item(1, ui.MenuItem{ID: "grid", Title: "Grid"}).
				OnSelect(…),
		),
	)
// ↑ 工具栏（role toolbar，必须有非空 ID）：默认横排（.Vertical() 切换竖排），内部 Button 默认轻量无边框外观（.Primary()
//   或显式 Background/Border 可覆盖；普通视图之外也可用 Button.Subtle()）。Tab 只在当前停靠项停留一次，方向键 / Home / End
//   在栏内游走（RTL 自动镜像）。空间不足时优先将低优先级或靠近末端的 Button/Divider 自动投影到末尾溢出菜单（"<id>/overflow"），
//   并将聚焦项迁往留存项或溢出按钮；可用 ToolbarItem.Pin()/.Priority() 固定或分级，复合控件通过 .Overflow(...) 提供等价菜单项。
//   需要自行滚动或折行时设 .OverflowMode(ui.ToolbarOverflowNone)
ui.Slider("vol", v.volume, 0, 100).Step(1).OnChange(func(cx *ui.Cx, x float32) { v.volume = x })
ui.Slider("zoom", v.zoom, 1, 8).Vertical().Height(160).
	OnChange(func(cx *ui.Cx, x float32) { v.zoom = x }).OnChangeEnd(func(cx *ui.Cx, x float32) { v.save() })
// ↑ Vertical：最小值在底部。OnChangeEnd 在松开指针、每次按键、Agent set_value、读屏增减之后调用（值没变也调用），
//   适合保存、查询这类不该每次 OnChange 都做的事。语义节点带 min/max；VoiceOver 可以增减（等同方向键）
ui.RangeSlider("price", v.low, v.high, 0, 1000).Step(10).Label("Price").
	OnChange(func(cx *ui.Cx, start, end float32) { v.low, v.high = start, end })
// ↑ 区间：两个滑块（price/start、price/end）各是一个 slider，可以重合、不能交叉，各自响应按键和 Agent set_value；
//   按下轨道拖动最近的滑块。默认标签 "Price start"/"Price end"，用 .ThumbLabels 替换。也有 Vertical、OnChangeEnd
ui.TextField("name", v.name).Placeholder("Name").
	OnChange(func(cx *ui.Cx, s string) { v.name = s }).OnSubmit(func(cx *ui.Cx) {…})
ui.TextField("secret", "").Bind(&v.secret).Secure().Label("Secret key") // 密码框（或用 Bind 直接双向绑定 *ui.Value[string]）
ui.TextField("path", v.path).ReadOnly(true)                             // 只读：可聚焦、选中、复制，不能编辑，不开输入法，外观不变灰
ui.NumberField("port", v.port).Min(1).Max(65535).Label("Port").OnChange(func(cx *ui.Cx, x float64) { v.port = x })
ui.NumberField("ratio", v.ratio).Step(0.1).Precision(1).Max(1).OnChange(…)
// ↑ 数字框（role spinbutton，min/max 进语义）：文字可以随意编辑，Enter、失焦、步进时才变成数字（只认 '.' 作小数点；
//   不是数字就还原；超出范围夹到边界；Precision 设了才四舍五入）。↑/↓ 一步、PageUp/PageDown 十步、Home/End 到最小/最大
//   （没设时移动光标）。右侧的步进按钮不进 Tab 顺序和语义树（同浏览器），ReadOnly 时隐藏。所有平台都由 ambi 自绘。
//   Agent set_value 传数字文本（夹到范围，非数字返回 bad_request），读屏的增减等于步进
ui.Calendar("booking", v.date).Label("Booking date").
	Min(v.firstBookingDate).Max(v.lastBookingDate).
	OnChange(func(cx *ui.Cx, date ui.Date) { v.date = date })
// ↑ 公历月历。Tab 进入日期网格后，方向键移动焦点，Enter、Space 或点击提交日期。
//   PageUp/PageDown 翻月，按住 Shift 翻年，Home/End 移到本周首尾。
//   未设置 Min/Max 时，年份选择器默认展示 1900–2100；仅设单边时，未设边独立套用 1900 或 2100（若已设边超出默认窗则顺延 100 年防倒置）
//   并自动并入当前值、锚点、焦点日与展示年（不突破显式边界）；双边同时设置时严格按给定边界展示。
ui.Field("Booking date", ui.DateField("booking-date", v.date).
	Min(v.firstBookingDate).Max(v.lastBookingDate).
	OnChange(func(cx *ui.Cx, date ui.Date) { v.date = date }))
ui.Field("Booking time", ui.TimeField("booking-time", v.clock).ShowSeconds(true).
	OnChange(func(cx *ui.Cx, clock ui.TimeOfDay) { v.clock = clock }))
// ↑ 分段输入。Tab 或左右方向键换段，上下键在段内循环。日历按钮或 Alt+↓ 打开月历，Esc 关闭并保留草稿。
//   可以粘贴 ISO 日期、时间或当前区域的数字格式。只填一部分时保留草稿，失焦后标为无效。
//   全部清空或输入完整合法的值时调用 OnChange。时间默认到分钟，编辑时把秒设为 0。
//   Agent set_value 接受 YYYY-MM-DD、HH:MM（显示秒时用 HH:MM:SS）或空字符串。
ui.RangeCalendar("trip", v.dates).Months(2).MinSpan(2).MaxSpan(14).
	Unavailable(func(d ui.Date) bool { return d.Weekday() == time.Sunday }).
	OnChange(func(cx *ui.Cx, r ui.DateRange) { v.dates = r })
ui.Field("Travel dates", ui.DateRangeField("trip-range", v.dates).Clearable(true).
	Presets(ui.DateRangePreset{Label: "Next 3 days", Range: v.nextThreeDays()}).
	OnChange(func(cx *ui.Cx, r ui.DateRange) { v.dates = r }))
// ↑ 日期范围月历与范围字段：DateRangeOf(start, end) 自动归一化逆序起止日期（含 Contains/Days/ParseDateRange）。
//   RangeCalendar 默认显示双月并在窄容器/窄弹层下通过布局回调自适应缩减至单月；支持两步点选、悬停预览、
//   连续区间或 AllowNonContiguous、MinSpan/MaxSpan、跨月方向键与两段式 Escape（先取消半选锚点再关弹层）及 RTL 镜像。
//   可选 UnavailableRange(func(ui.DateRange) bool) 以区间级回调校验连续性（无阻断仅调用 1 次，悬停截断通过二分在 0001–9999 全跨度内最多探测 22 次定位最近阻断日）。
//   仅配单日 Unavailable 且未设 MaxSpan、未开 AllowNonContiguous、未配 UnavailableRange 时，连续扫描硬上限为 400 年（146,097 天），超限按无效拒绝；更长跨度请改用 MaxSpan、UnavailableRange 或 AllowNonContiguous(true)。
//   DateRangeField 复用分段编辑器（支持粘贴 YYYY-MM-DD/YYYY-MM-DD）、Clearable 一键清除、Presets 快捷预设与 Popover；
//   语义角色为 RoleDateRangeField，Agent set_value 接受 "YYYY-MM-DD/YYYY-MM-DD" 或 ""。
ui.ColorPicker("accent-picker", v.accent).Alpha(true).
	Swatches(ui.ColorSwatch{Color: ui.RGB(0x2563eb), Label: "Blue"}).
	OnChange(func(cx *ui.Cx, c ui.Color) { v.accent = c }).
	OnChangeEnd(func(cx *ui.Cx, c ui.Color) { v.saveAccent(c) })
ui.Field("Accent", ui.ColorField("accent", v.accent).Alpha(true).
	Unset(v.accentUnset).Placeholder("Automatic").
	OnChange(func(cx *ui.Cx, c ui.Color) { v.accent, v.accentUnset = c, false }).
	OnClear(func(cx *ui.Cx) { v.accentUnset = true }))
// ↑ 颜色选择器与字段：ColorPicker 提供 2D SV 色板（2D 方向键及 Shift 大步进、RTL 下保持 S 左→右不镜像，
//   拖动或切入纯黑/纯白保 Hue）、Hue 条、可选 Alpha 棋盘格条（默认 Alpha(false)）、新旧色对比预览、
//   Hex/RGB/HSL/HSV 切换输入与预设色块；可用 Color.HSV/HSL/HexString/HexAlphaString 及 ui.HSV/HSVA/HSL/HSLA。
//   ColorField 复用 Popover（Alt+↓ 或点击开关、Esc 收起并归还焦点），支持 Compact(true) 纯色块与 Unset/Placeholder/OnClear
//   区分未设置与透明黑；语义角色为 RoleColorWell（AccessKit ColorWell），Agent set_value 接受 #RGB/#RRGGBB/#RRGGBBAA 或 ""。
ui.Combobox("city", v.city, v.matches()).Placeholder("City").
	OnChange(func(cx *ui.Cx, s string) { v.city = s; v.search(s) }).OnSelect(func(cx *ui.Cx, i int) { … })
// ↑ 自动补全输入框：建议由应用按当前文字算（Render 里过滤，或在任务里取回）。获得焦点不弹出，输入或按 ↓ 后建议非空就显示
//   列表（city/suggestions，role list，项是 city/suggestions/0…，role row），匹配部分加粗。↑/↓/PageUp/PageDown 高亮，
//   Enter 或点击把建议填入（先 OnChange 再 OnSelect，焦点留在框里）；没有高亮时 Enter 照常提交（OnSubmit）。Esc 只关列表，
//   列表已关时同普通输入框（取消焦点，不清空文字）。文字不必是建议之一。语义：可编辑 combobox（macOS AXComboBox），
//   value 是文字，options 是建议；Agent set_value 接受任意文字，等于某个建议时也调用 OnSelect
ui.Field("Email", ui.TextField("email", v.email).Placeholder("name@example.com").
	OnChange(func(cx *ui.Cx, s string) { v.email = s })).
	Required().Description("用于登录").Error(v.emailError)
// ↑ 表单字段：标签在上，说明或错误（非空时替换说明，红色）在下，必填时标签后有红色 *。适用于任何单个控件
//   （TextField、TextArea、Select、Slider、Checkbox、RadioGroup…）。不单独进语义树，而是合并到控件节点：控件没有名称时
//   用标签作 label（Checkbox、Radio、Button 的文字优先），description 为显示中的说明或错误，required、invalid。
//   点标签让控件获得焦点（RadioGroup 是选中项）。框架不做校验：应用检查值并设置 Error。Field 没有 ID，也不接受 Ref
ui.SectionHeader("Profile")                                  // 表单与内容分组头：TextMuted、加粗、默认字号、上方留间距（与 Field 组一致，第一组可用 .MarginTop(0) 去掉），角色为 heading
ui.Div().ID("cloud").Private().Child(…)                     // 子树里的文字对低权限 Agent 隐藏
ui.List("rows", ui.Slice(items, keyOf), func(cx *ui.Cx, it Item, i int) ui.Element {…}).RowHeight(28).Grow(1)
ui.List(…).Selected(v.sel).OnSelect(func(cx *ui.Cx, i int) { v.sel = i }).OnActivate(func(cx *ui.Cx, i int) { v.open(i) }).
	Typeahead(func(it Item) string { return it.Name })    // 输入字母跳到下一个以它们开头的行（见第 8 节“输入跳转”）
// ↑ 可选择的列表：点击/方向键/PageUp/PageDown/Home/End 选择并自动滚动，Enter/双击激活，自带悬停与选中高亮
//   （行内容不要再设悬停背景）；Shift-F10 打开选中行的右键菜单；Agent 以 interact 能力 activate 行即选择。
//   List 也有 .Role(ui.RoleTree)、.Label、.OnKeyDown（先于内置按键）、.OnContextMenu。
//   只设 OnActivate 时，Tab 进入列表，方向键或单击移动当前行（只画焦点环），Enter 或双击打开。
//   焦点在行内的按钮或带 OnClick 的可选文本上时，Enter 由该控件处理，不打开当前行。
ui.List("messages", ui.Slice(msgs, keyOf), func(cx *ui.Cx, m Msg, i int) ui.Element {…}).
	EstimatedRowHeight(72).StickToBottom().OnScroll(fn).Focusable().Grow(1)
// ↑ 行高不固定（聊天消息、信息流、换行的日志）：每行和内容一样高，构建时测量，按行 key 缓存（插入、重排不丢），
//   列表宽度变化时重新测量；没测量过的行按估计值算。上方的行被测量或变高时，第一个可见行保持不动；在末尾时保持在末尾。
//   仍然只构建视口附近的行。行高统一时用 RowHeight（不测量，更快）。Focusable 让不可选择的列表能用按键滚动。
//   List 的 Padding 计入滚动范围（第一行、最后一行滚到时连同内边距一起显示）；.ColumnReverse() 让第 0 行在底部、
//   向上排列（与 ColumnReverse 的 Div 一致，偏移从 0 往负数滚），方向键按屏幕方向移动选择。
ui.List("files", model, row).Selection(&v.sel).OnSelectionChange(func(cx *ui.Cx) { v.sync() })  // v.sel 是 ui.Selection
// ↑ 多选：按行 key 记录（增删、重排数据不丢），控件直接更新 v.sel；应用用 Has/Keys 读，
//   Set/Add/Remove/Clear 改。点击只选该行，Cmd/Ctrl 点击增减一行，Shift 点击从上次点击的行选到这里；方向键等只选到达的行，
//   加 Shift 扩展范围，Space 增减键盘所在的行（Cmd/Ctrl+A 全选）；Windows、Linux 上 Ctrl+方向键只移动不选择（macOS 不支持，
//   与 AppKit 一致）。焦点环画在键盘所在的行上，Enter 激活它，Shift-F10 打开它的菜单。语义：列表 multiselectable、count，
//   行 index；Agent 以 interact 能力对行 select / deselect（幂等）。Table、Tree 也有 Selection。
ui.List("logs", ui.Slice(rows, keyOf), func(cx *ui.Cx, r Row, i int) ui.Element {
	if r.Header {
		return ui.SectionHeader(r.Title).PaddingX(12).HeightFull().Row().AlignItems(ui.Center)
	}
	return rowContent(cx, r)
}).SectionHeaders(func(i int) bool { return rows[i].Header }).RowHeight(28)
// ↑ 分组头行：方向键、Home、End、翻页与 Typeahead 都跳过标题行（翻页落在标题行上时继续向同方向找普通行，找不到再反向）；
//   单选、多选、Shift 范围与全选都不包含标题行，单击标题行不改选择也不移动键盘所在行，双击不触发 OnActivate；
//   标题行语义角色为 heading（无 index 与可选状态），普通行的 index 与列表的 count 只数普通行，Agent 对标题行 select / deselect 报错；
//   标题行无额外顶距，高度由 RowHeight / EstimatedRowHeight 决定；返回 ui.SectionHeader 时列表自动去掉内层重复的 heading 角色与顶部外边距
ui.Tree("files", ui.TreeOf(roots, func(e *Entry) string { return e.ID }, func(e *Entry) []*Entry { return e.Children }),
	func(cx *ui.Cx, e *Entry) ui.Element { return ui.Text(e.Name) }).
	Expanded(func(key string) bool { return v.open[key] }).
	OnExpand(func(cx *ui.Cx, key string, open bool) { v.open[key] = open }).
	Selected(v.sel).OnSelect(func(cx *ui.Cx, key string) { v.sel = key }).Grow(1)
// ↑ 树：展开的项下面接着是它的子项，按层级缩进，有子项的项前面画箭头。仍是虚拟化列表：只构建视口附近的行，
//   行 ID 是 <树>/<key>（key 在整棵树里唯一）。展开状态由应用保存（Expanded 读、OnExpand 改），只对展开的项调用
//   Children；数据懒加载时实现 ui.TreeModel，用 HasChildren 先画出箭头。按键（WAI-ARIA tree）：→ 展开，已展开时到第一个
//   子项；← 折叠，已折叠时到父项；* 展开同级的所有项（还没有键盘所在的行时展开顶层项）；↑/↓、Home/End、Page、Typeahead、Enter
//   与 List 相同。这些键和多选的 Space、Cmd/Ctrl+A 只在列表本身有焦点时生效，行里的输入框、按钮照常收到它们。点击箭头
//   展开或折叠。选择按 key：Selected/OnSelect 单选，Selection 多选。语义：tree → treeitem（level 从 1 开始、expanded、index），
//   Agent 以 interact 能力 expand / collapse（幂等），select 选择行。
ui.AlertDialog("delete").Title("删除 3 个文件？").Message("删除后不能恢复。").
	ConfirmAction("删除", DeleteFiles).Destructive().Cancel("取消", nil).
	OnDismiss(func(cx *ui.Cx) { v.deleting = false })
ui.Dialog("unsaved").Title("关闭前保存修改？").Message("当前草稿有未保存改动。").
	Confirm("保存", func(cx *ui.Cx) { v.save() }).
	Secondary("不保存", func(cx *ui.Cx) { v.discard() }).SecondaryDestructive().
	Cancel("取消", nil).DismissOnBackdrop(true).
	OnDismiss(func(cx *ui.Cx) { v.confirmClose = false })
// ↑ 对话框：打开期间渲染它，声明在哪里都行（画在窗口最上层，遮住整个窗口）。按钮 ID 是 <id>/confirm、<id>/secondary、<id>/cancel，
//   顺序随平台并随 RTL 自动镜像：macOS/Linux 为“次要、取消、确认”靠逻辑末端对齐（设 Destructive 时主确认按钮为实心危险填充；设 SecondaryDestructive 且存在另一按钮时次要按钮保持轻量
//   Danger 前景色并推至逻辑起点侧）；Windows 为“确认、次要、取消”靠逻辑末端对齐。Esc 等于取消（没有取消按钮时只调 OnDismiss），
//   Enter 触发确认（焦点在按钮或带 OnClick 的可选文本上、在 TextArea 里、确认被禁用或 Destructive 时除外）；两者都不触发 Secondary。
//   初始焦点：内容里第一个可聚焦元素，没有时是确认按钮，Destructive 时是取消按钮（Secondary 永不抢占首焦）；关闭后焦点回到打开前的位置。
//   OnDismiss 在任一按钮、Esc 及开启 DismissOnBackdrop(true) 后主按键点击遮罩时调用（ConfirmAction/SecondaryAction/CancelAction 返回
//   error 时保持打开）；默认点遮罩不关闭；若对话框内打开了 Select/Menu/Popover，开启 DismissOnBackdrop 后首次点遮罩只关闭上层浮层。
//   SecondaryDisabled(bool) 与 Secondary/SecondaryAction 链式顺序无关。
//   .Content(element) 设置消息下方的内容，多个表单项用 ui.Column 组合，nil 清除。ID 在 <id>/body/ 下，内容过高时滚动。
//   样式设置项作用于卡片（默认宽 400）。
//   ui.Dialog 与它相同，只是角色是 dialog 而不是 alertdialog。语义：label 为标题，description 为正文，modal。
ui.Overlay("confirm").Child(card)                          // 自己画的模态层：放在根元素最后，按键、按钮自己处理
ui.Sheet("inspector").Edge(ui.SheetEdgeEnd).Modal(false). // 四边边缘工作表：Start/End/Bottom/Top，支持模态与非模态
	Title("Inspector").Trigger(&v.trigRef).
	OnDismiss(func(cx *ui.Cx) { v.open = false }).
	Child(ui.Text("Details")).
	Footer(ui.Button("done", "Done").OnClick(func(cx *ui.Cx) { v.open = false }))
// ↑ Sheet：条件渲染或配合 .Open(open) / .Hidden(hidden) 控制显示。默认 Modal(true)（带遮罩、焦点陷阱、默认 DismissOnBackdrop(true)）
//   与 SheetEdgeStart（LTR 左 / RTL 右，End 自动镜像）。.Size(px) / .MinSize(px) / .MaxSize(px) 控制滑出轴尺寸（默认 Start/End 320，
//   Bottom/Top 360）并夹取至可用工作区；关闭按钮 ID 为 <id>/close（有 Title 时默认显示，ShowCloseButton(bool) 覆盖），可滚动正文通过 .Child(...) 追加（自动跳过 nil）并位于 <id>/body/。
//   非模态 Modal(false) 默认 DismissOnBackdrop(false)，接入非模态 Tab 序（位于 Trigger 之后，Esc 在焦点仍在表内时归还触发器），不阻塞主内容。
```

- **可交互元素必须有 ID**（控件第一个参数；`Div` 用 `.ID()`）。ID 在最近的带 ID 祖先下唯一，
  完整 ID 是路径，例如 `todo/items/42/done`。`List` 用行 key 自动建立作用域。ID 和 List key 里不能有 `/`
  （文件路径之类用编号或替换掉斜杠做 key，把真实路径放在动作参数里）。
- 双击：`.OnDoubleClick(fn)`（第二次点击的 OnClick 之后调用）；右键菜单：`.ContextMenu(items)`（见下面的
  “菜单”），回调返回空列表时不弹出；底层的 `.OnContextMenu(fn)` 只给你位置，键盘 Shift-F10 / Menu 键和 Agent 的 `context_menu` 操作也会
  调用它。树：`.Role(ui.RoleTree)`、`.Role(ui.RoleTreeItem).Expanded(open)`。
- `TextField`、`TextArea`、`Editor`、`SearchField`、`Combobox` 采用受控字符串值（`value string` + `OnChange`）或
  `.Bind(*ui.Value[string])` 双向绑定（二者互斥，不可同时传入非空初值与 `Bind`），只写入已提交的输入（输入法组合中不写）；
  未接受更新时自动回滚至编辑前文本并保留光标、选区与撤销历史。`Placeholder` 在没有 `Label` 时作名称，
  否则作语义的 `placeholder`（`Private` 时对低权限 Agent 去掉）。
- `ReadOnly(true)` 的 `TextField`/`TextArea` 在所有平台由 ambi 自绘；删除、剪切、粘贴、撤销等编辑键不改值，交给
  `OnKeyDown` 和快捷键；语义节点 `read_only`，没有 `set_value`（Agent 的 `set_value` 返回 `bad_request`）。
- 输入框在所有平台都由 ambi 自绘，输入法、读屏、密码保护经系统协议接入。每个输入框自带右键菜单
  （剪切、拷贝、粘贴、全选，ID `<输入框>/menu/cut`、`copy`、`paste`、`selectAll`），右键、Shift-F10 / Menu 键和 Agent 的
  `context_menu` 都能打开；右键未聚焦的输入框会先聚焦并把光标放在按下处。
- `TextArea` 和 `Editor` 里的文字可以用滚轮、触控板和纵向滚动条滚动，未聚焦时也能滚；到达边界后，外层滚动容器接手。
  `ReadOnly(true)` 的 `TextArea` 仍可滚动和选字；`Disabled(true)` 屏蔽用户的滚轮和滚动条操作，程序仍可用 `ScrollTo` 定位。
  失焦或应用替换绑定文字后，滚动位置保留并夹取到新范围；编辑、移动插入点或组字时，视口跟随到插入点。PageUp/PageDown 按视口的 90% 翻页，
  在 macOS 上与 Home/End 一样只滚动视口（Option-PageUp/PageDown 移动插入点），其他平台移动插入点；拖选越过上下边缘时，指针不动也继续滚动。
  切换文档需要回顶时，用 `cx.ScrollTo(id, 0, ui.ScrollOptions{})`（`id` 是完整 ID）或字段的 `Ref`。
- 需要语法高亮或补全的输入（查询框、短代码）用 `ui.Editor`。它和 `TextArea` 一样多行、按宽度换行，另有装饰和补全：

  ```go
  ui.Editor("query", v.query).Placeholder("level:error | SELECT …").MaxRows(6).SubmitOnEnter().
  	OnChange(func(cx *ui.Cx, s string) { v.query = s }).Action(RunQuery).
  	Decorations(colors).               // func(text string) []ui.Decoration，例如 ui.Decorate(start, end).TextColor(c).Bold()
  	Complete(func(cx *ui.Cx, r *ui.CompletionRequest) {
  		from := wordStart(r.Text, r.Caret)
  		r.Show(matches(r.Text[from:r.Caret], from, r.Caret)) // []ui.Completion{Label, Detail, From, To, Insert, Retrigger, Info}
  		// 慢的候选：r.Go(func(ctx context.Context) []ui.Completion {…})，新的输入会取消 ctx
  	})
  ```

  - 装饰只改显示（颜色、粗细、斜体、下划线、删除线），不改值、撤销和 Agent 看到的内容。偏移是字节，必须落在字符边界；
    可以重叠、顺序任意，重叠处每个属性取最后设置它的装饰。语法高亮由应用自己分词、按主题选颜色（见
    `examples/query/cls.go`），框架不内置 token 类别和配色。
  - 补全在输入、删除、获得焦点、Ctrl-Space（macOS 还有 Option-Esc / F5）时请求；粘贴、撤销、程序或 Agent 改值不请求。
    列表打开时不预选：↓/↑ 选择，Enter 接受选中项（没选中时 Enter 照常换行或提交），点击接受，Esc 只关列表；移动光标、
    失焦、提交都会关闭。框架不过滤也不排序候选；需要模糊匹配时用 `ui.FilterCompletions(query, items)`：按前缀、词首
    （`gb` → `GROUP BY`）、子串、带间隔四档排序，同档保持传入顺序，并填好 `Completion.Matched`。
  - `Completion.Matched`（`[]ui.TextRange`，`Label` 的字节偏移）标出匹配部分，默认画成主色加 Semibold（选中行只加粗）。
    要换整行外观（图标、两行、别的匹配样式）用 `.CompletionRow`，框架仍负责选中、悬停、点击接受、滚动和语义：

    ```go
    ui.Editor("q", q).OnChange(func(cx *ui.Cx, s string) { q = s }).Complete(src).
    	CompletionRow(func(cx *ui.Cx, it ui.Completion, selected bool) ui.Element {
    		spans := ui.MatchedSpans(it.Label, it.Matched, func(s ui.TextSpan) ui.TextSpan { return s.Underline() })
    		return ui.Div().Row().Gap(8).
    			Child(ui.Rich(spans...).Mono().Truncate().Grow(1)).
    			Child(ui.Text(it.Detail).TextColor(cx.Theme().TextMuted))
    	})
    ```

  - `.OnKeyDown` 在补全列表的按键之后、编辑按键之前运行（例如光标在首行时用 ↑ 浏览历史，配合 `cx.EditorSelection(id)`）。
  - 语义：列表是 `<编辑器 ID>/completions`（role `list`），候选是 `…/completions/0`、`1`…（role `row`，选中项 `selected`），
    Agent 激活候选即接受；详情面板是 `<编辑器 ID>/completion-info`。完整示例：`examples/query`。
- 密码、云密钥用 `.Secure()`：每个字符画一个圆点（输入法组合也是），不能复制/剪切（可以粘贴）；macOS 上聚焦时开启
  安全键盘输入（挡住其他应用的键盘监听），只允许罗马字输入源（中文输入法自动切到英文，死键仍可用），与系统密码框一致。语义节点 `Secure` 为真、没有 `Value`
  （对所有 Agent 和无障碍都一样），测试里用绑定的状态（`Value[string]` / `OnChange` 字段）或 `w.FieldText` 读值。`TextArea` 没有 `Secure`。
- `.Private()`（所有元素都有）：密钥 ID、账号这类不该给普通 Agent 看的内容。只影响 Agent（见第 10 节），
  窗口、无障碍和无头测试照常显示。
- 复选框不会自己改变状态：在 `OnToggle` 或动作里改你的数据。
- 自定义可点击元素：`ui.Div().ID("x").OnClick(…)`；可聚焦：`.Focusable()`；语义：`.Role(ui.RoleButton).Label("…")`。
- 页面地标（WAI-ARIA 1.2）：给布局容器挂 `ui.RoleBanner`、`ui.RoleNavigation`、`ui.RoleMain`、`ui.RoleComplementary`、
  `ui.RoleContentInfo`、`ui.RoleRegion`、`ui.RoleForm`、`ui.RoleSearch`，无需 `ID` 即可进入语义树且不拼合子孙文本
  （`RoleRegion` 与 `RoleForm` 须同时设非空 `.Label(...)` 才会作为地标暴露给读屏，Agent 语义树保留声明角色）：

  ```go
  ui.Div().Row().SizeFull().Child(
      ui.Div().Role(ui.RoleNavigation).Label("Sidebar").Width(220).Child(nav),
      ui.Div().Role(ui.RoleMain).Grow(1).Child(
          ui.Div().Role(ui.RoleSearch).Label("Filter").Child(searchField),
          ui.Div().Role(ui.RoleRegion).Label("Results").Child(results),
      ),
  )
  ```
- 文档结构与标题层级：
  - **文档结构角色**：`ui.RoleDocument`（独立阅读边界内容区）、`ui.RoleArticle`（独立理解单元）、`ui.RoleParagraph`（段落边界）、`ui.RoleBlockquote`（引用块）、`ui.RoleListItem`（配合 `ui.RoleList` 表达静态文档列表项）。五者均无需 `.ID(...)` 即可在可见且未被隐藏时保留结构节点，且不把后代正文拼合进父 `Label`。静态 `Div().Role(RoleList)` 配 `Div().Role(RoleListItem)` 即使列表项内含按钮、链接或复选框也始终保持普通列表语义（虚拟可选列表仍使用 `ui.List` 与 `RoleRow`，勿拿 `RoleRow` 写静态列表项）。
  - **主题分隔线**：默认 `ui.Divider()` 为纯视觉分割线（不进语义树）；需要暴露语义分隔线时写 `ui.Divider().Role(ui.RoleSeparator)`（无焦点、无范围值、无调整动作）。
  - **标题层级**：`ui.Div().HeadingLevel(1..6)`（也可配合 `SectionHeader("…").HeadingLevel(2)`）在 `Role == RoleNone` 时自动推导 `RoleHeading`；与显式非标题角色混用或传入 `> 6` 均报构建错误（与 `.Role(...)` 链式顺序无关），传入 `<= 0` 清除层级并撤回隐式 `RoleHeading`（保留显式 `.Role(ui.RoleHeading)`）。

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
- 实时区与主动播报：
  - **声明式实时区**：对实际进入语义树投影的元素（有非空 `Role` 或显式 `ID`），可用 `Live(ui.LiveOff / ui.LivePolite / ui.LiveAssertive)` 控制播报策略，用 `LiveAtomic(true)` 控制是否整区播报；显式 `.Live(ui.LiveOff)` 会覆盖 `RoleStatus` / `RoleAlert` 默认值并向下阻断祖先 `live` 继承。传入 `0` 或 `LiveAtomic(false)` 清除声明。
  - **命令式主动播报**：在事件处理器、动作处理器或 `App.Post` 回调中（UI 线程）调用 `cx.Announce(message, politeness)` 或 `win.Announce(message, politeness)`（`LivePolite` / `LiveAssertive`）；不改变 `semRev` 也不触发重建。严禁在 `Render` 或组件 `Build` 中调用（会报构建错误）；无头测试可通过 `Headless.Announcements()` 与 `Headless.ClearAnnouncements()` 断言播报队列。

### 虚拟化网格视图

`GridView` 适合等尺寸的集合项。模型提供稳定的 key，网格根据内边距内的可用宽度排出整列，只构建可见行及相邻的预建行。缩放窗口会改变列数，格 ID 始终是 `<网格 ID>/<key>`。下面的程序展示 1,000 个色样，键入名称可跳转，Shift 加方向键可跨行扩选。

```go
package main

import (
	"fmt"
	"log"

	"github.com/linuxsong/ambi/ui"
)

type palette struct {
	names []string
	selected ui.Selection
	grid ui.Ref
}

func (p *palette) Render(cx *ui.Cx) ui.Element {
	name := func(s string) string { return s }
	grid := ui.GridView("colors", ui.Slice(p.names, name), func(cx *ui.Cx, s string, i int) ui.Element {
		return ui.Div().Column().Padding(4).Child(
			ui.Div().Height(32).Background(ui.RGB(uint32(i * 7919) & 0xffffff)), ui.Text(s))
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

`Selected(i).OnSelect(...)` 用于单选，`Selection` 和 `OnSelectionChange` 用于多选。方向键及按名称跳转会独选目标，Shift 扩选。F2 将焦点移进格内控件，Tab 在格内循环，Esc 交给子控件处理后可返回网格。配置 `OnActivate` 后 Enter 打开当前项。传入 `ui.ScrollOptions{Smooth: true}` 可平滑定位，换列时目标跟随格的稳定 key；启用减少动态效果时直接到位。需要在成功到位后执行操作时使用 `OnSettled`。Agent 树依次为 `grid → row → gridcell`。网格报告全模型格数、行数及列数，已构建格报告从零开始的模型下标和行列位置。

### 搜索框

`ui.SearchField("query", v.query)` 接收受控字符串并在每次编辑时调用 `OnChange`（也可使用
`ui.SearchField("query", "").Bind(&v.query)` 双向绑定 `*ui.Value[string]`），
可以在下一次 `Render` 直接用查询过滤本地列表。Enter 触发 `OnSubmit`，回调从当前状态读取查询，空串也会提交。
用 `Field` 为搜索框提供可见标签，用 `Placeholder` 提示可查的内容。

应用通过 `Suggestions` 提供当前查询的候选。上下键移动高亮，Enter、点击或触摸候选都会先写入并触发
`OnChange`，再触发 `OnSubmit`。Esc 在组字时由输入法处理，之后依次关闭建议、清空查询、交还给外层。
清除按钮和 Esc 清空都可撤销，焦点留在搜索框。只读时仍可复制或提交，Esc 直接交还外层。

下面的示例可以直接运行。输入 `go` 后稍停，再按 ↓、Enter 选中并提交候选。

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

远程查询也把延迟和请求放在同一个 `Cx.Task` 里。把示例中的本地过滤循环换成调用
`client.Search(ctx, query)`，在返回的 UI 更新函数里处理结果或错误。新输入会替换同一 key 的任务，
清空和提交时取消待执行的任务，旧结果不会回填。因为 `OnChange` 在返回前已登记任务，去抖等待和请求都计入窗口忙碌，
Agent 在 `set_value` 后用 `wait {idle: true}` 能等到结果。单独用普通定时器延后启动任务时，
定时器等待期间窗口可能已报告空闲。Gallery 的 Forms & inputs 页提供即时过滤和带去抖建议的两个搜索框。

### 图片、阴影、浮层

```go
avatar := ui.NewImage(img)                                   // 加载一次并保存
ui.Image(avatar).Size(48).Radius(24).Fit(ui.FitCover).Label("Ada") // 圆形头像；非正方形照片裁剪填满
ui.Icon(ui.IconSearch).FontSize(16).TextColor(th.TextMuted)  // 内置矢量图标：大小取 FontSize，颜色取 TextColor；状态图标另有 IconInfo / IconWarning / IconError / IconCheck
ui.Div().Background(th.Surface).Radius(10).Shadow(ui.BoxShadow{Offset: ui.Point{Y: 4}, Blur: 12, Color: ui.RGBA(0x000000, 0.16)}) // 卡片阴影（Shadow(ui.BoxShadow{}) 显式清除）
ui.Div().Radius(12).OverflowHidden().Child(…)                // 圆角裁剪子元素
ui.SelectStrings("size", []string{"S", "M", "L"}).SelectedKey(v.size).OnSelect(func(cx *ui.Cx, key, item string) { v.size = key }) // 语义 combobox，弹层为虚拟化 RoleListBox/RoleOption，expanded 表示打开
ui.Select("country", countryModel, func(c Country) string { return c.Name }).SelectedKey(v.country).Searchable().OnSelect(…) // 泛型虚拟化长列表：打开时顶部有搜索框（country/search，拿到焦点），
// 输入按“包含、忽略大小写”过滤选项（匹配部分加粗，空结果默认显示 "No matches"，无命中分组自动隐藏标题），↑/↓/Home/End/PageUp/PageDown 移动高亮，Enter/Space 或点击选择，Esc 关闭，
// Tab 关闭并移到下一个元素；之后焦点回到下拉框。关闭时按字母仍直接选择（不打开搜索）。
// 弹层选项节点 ID 为不透明标识（不泄漏逻辑键或私密值）；Agent Node.Options 最多列出 200 个普通项（超过省略，仍可用 set_value 精确匹配键或标签）。
// OptionContent 与 ValueContent 仅用于展示；语义名称与值仍由 label 函数提供。
ui.Button("help", "?").Tooltip("Shows help")                // 有名称时提示是语义 description；没有名称（只有图标）时是名称
ui.Div().ID("swatch").Child(ui.Anchored(card).OnDismiss(func(cx *ui.Cx) { v.open = false })) // 自己画的浮层（菜单用下面的组件）
ui.Div().ID("split").Width(6).Cursor(ui.CursorResizeEW).OnDrag(func(cx *ui.Cx, e ui.DragEvent) { … })
```

#### 内置矢量图标（126 图形 + 4 方向别名）

内置图标的图形来自 [Lucide](https://lucide.dev) 1.87.0（ISC 许可，见 `THIRD_PARTY_NOTICES.md`），由 `internal/gen/icongen` 生成为 24×24 网格的纯 Go 图元并自动对齐像素（零字体依赖）；尺寸继承 `FontSize`，颜色继承 `TextColor`，支持传入 `IconSource` 的 `ui.Icon(source)`、`Button.Icon(source)` 与 `Tab.Icon(source)`（内置 `IconName` 与自定义矢量图标走同一入口）。未设 `Label` 且无 `ID` 时为纯装饰不入语义树；纯图标按钮应配 `.Label(...)`。

| 分类 | 图标常量（`ui.Icon*`） |
| --- | --- |
| 导航与方向（17 + 4 别名） | `IconChevronDown`、`IconChevronUp`、`IconChevronLeft`、`IconChevronRight`、`IconChevronForward`\*、`IconChevronBackward`\*、`IconChevronsLeft`、`IconChevronsRight`、`IconArrowLeft`、`IconArrowRight`、`IconArrowUp`、`IconArrowDown`、`IconArrowForward`\*、`IconArrowBackward`\*、`IconHome`、`IconExternalLink`\*、`IconMenu`、`IconMore`、`IconMoreVertical`、`IconGrip`、`IconSidebar`\* |
| 文件与编辑（34） | `IconPlus`、`IconMinus`、`IconClose`、`IconCheck`、`IconSearch`、`IconTrash`、`IconEdit`、`IconFolder`、`IconFolderOpen`、`IconFile`、`IconCalendar`、`IconSave`、`IconCopy`、`IconCut`、`IconPaste`、`IconUndo`\*、`IconRedo`\*、`IconDownload`、`IconUpload`、`IconRefresh`、`IconFilter`、`IconSort`、`IconShare`、`IconLink`、`IconPaperclip`、`IconDocument`、`IconFolderAdd`、`IconPlusCircle`、`IconCloseCircle`、`IconPrint`、`IconImage`、`IconText`、`IconRotateClockwise`、`IconHistory` |
| 界面与状态（33） | `IconInfo`、`IconWarning`、`IconError`、`IconCheckCircle`、`IconHelp`、`IconSettings`、`IconUser`、`IconBell`、`IconLock`、`IconUnlock`、`IconEye`、`IconEyeOff`、`IconStar`、`IconPin`、`IconBookmark`、`IconClock`、`IconZoomIn`、`IconZoomOut`、`IconMaximize`、`IconMinimize`、`IconBan`、`IconShield`、`IconSun`、`IconMoon`、`IconPalette`、`IconSliders`、`IconWrench`、`IconKeyboard`、`IconGlobe`、`IconLocation`、`IconMap`、`IconBook`、`IconShoppingCart` |
| 媒体与文本（21） | `IconPlay`、`IconPause`、`IconVolume`、`IconVolumeMute`、`IconBold`、`IconItalic`、`IconUnderline`、`IconCode`、`IconStop`、`IconSkipNext`、`IconSkipPrevious`、`IconFastForward`、`IconRewind`、`IconRepeat`、`IconShuffle`、`IconCamera`、`IconMicrophone`、`IconVideo`、`IconTextAlignStart`\*、`IconTextAlignCenter`、`IconTextAlignEnd`\* |
| 通信与人员（16） | `IconMail`、`IconPhone`、`IconPhoneOff`、`IconSend`\*、`IconReply`\*、`IconReplyAll`\*、`IconForwardMessage`\*、`IconMessage`、`IconUsers`、`IconUserAdd`、`IconLogOut`\*、`IconEmoji`、`IconHeart`、`IconThumbsUp`、`IconThumbsDown`、`IconFlag` |
| 布局与视图（5） | `IconList`\*、`IconGridView`、`IconDashboard`、`IconSidebarEnd`\*、`IconPanelBottom` |

4 个方向别名是 `IconChevronForward`、`IconChevronBackward`、`IconArrowForward`、`IconArrowBackward`，分别画 `IconChevronRight`、`IconChevronLeft`、`IconArrowRight`、`IconArrowLeft` 的图形。标 `*` 的 17 个常量（4 个别名加 13 个普通常量）在 `LayoutDirectionRightToLeft` 下自动镜像，其余不镜像；退出写法与逐实例镜像见[图标与弹出层](#图标与弹出层)。完整网格预览见 Gallery 的 `Icons` 页。

#### 自定义矢量图标与静态 SVG（`IconSource`）

除内置 `IconName` 外，`ui.Icon(...)`、`Button.Icon(...)` 与 `Tab.Icon(...)` 均直接接收封闭可比较接口 `IconSource` 的另外两个值实现 `SVGIcon` 与 `PathIcon`，可传入 `ui.Memo` 比较；传入 `nil`、`IconName(0)`、`SVGIcon{}` 或 `PathIcon{}` 均视作清除图标：

```go
//go:embed assets/icons
var iconAssets embed.FS

var (
	resIcon  = ui.IconFromSVGResource(iconAssets, "assets/icons/brand.svg") // embed.FS 后台读取解析
	fileIcon = ui.IconFromSVGFile("local.svg").WithVersion("2")            // 本地文件（Web 端返回 ui.ErrUnsupported）
	rawIcon  = ui.IconFromSVGBytes(svgBytes)                               // Render 外预编译，首帧同步绘制
	pathIcon = ui.IconFromPath(myPath, 24, 24).WithStroke(ui.Stroke{Width: 2, Cap: ui.CapRound})
)

ui.Button("brand", "Brand").Icon(resIcon)
ui.Icon(fileIcon).FontSize(20).TextColor(th.Accent).OnError(func(cx *ui.Cx, err error) { ... })
```

- **支持的静态 SVG 子集**：纯 Go 自研 `internal/svg` 解析器支持 `<svg>`（`viewBox`/`width`/`height`/`preserveAspectRatio` 与嵌套 `<svg>`）、`<g>` 样式/变换继承与组级 `opacity`、`<defs>`/`#id` 索引/`<use>`/`<symbol>`、`<clipPath>`（`userSpaceOnUse`/`objectBoundingBox` 与嵌套交集）、静态 `<style>` CSS 子集（标签/类/ID/复合选择器、逗号分组与 `!important`）、`<path>`（全套 `M/L/H/V/C/S/Q/T/A/Z` 与紧凑参数）、`<circle>`、`<ellipse>`、`<rect rx/ry>`、`<line>`、`<polyline>`、`<polygon>`、`fill`/`stroke`（含 `evenodd`、`stroke-dasharray`/`dashoffset`、`stroke-miterlimit`）、2D `transform`、`display="none"`、`visibility`、内联 `style` 与 148 个 W3C CSS 命名色/`#RGB`/`#RRGGBB`/`rgb()`/`rgba()`/`currentColor`。
- **渲染模式与缓存边界**：单份图标 SVG 上限 512 KiB、最多 4096 个元素、32 层嵌套与累计 8192 条路径指令，禁止 `<!DOCTYPE`/`<!ENTITY` 声明与外部 URI；默认 `IconRenderingTemplate` 单色模板光栅至 R8 掩码（≤ 512 px 切分为 `64×64` 块进 16 MiB 应用级 LRU 缓存，悬停/切暗色主题零 CPU 重光栅、零 GPU 上传，且交叉笔画在半透明 `TextColor` 下不叠深；> 512 px 按裁剪区实时流式分块）；调用 `.WithRenderingMode(ui.IconRenderingOriginal)` 或 `Icon(...).RenderingMode(ui.IconRenderingOriginal)` 启用多色原始模式，保留 SVG 原始颜色与透明度并将未覆盖的 `currentColor` 解析为 `TextColor`（≤ 512 px 进独立 16 MiB 预乘 RGBA LRU 缓存，未引用 `currentColor` 时改 `TextColor` 零重光栅，> 512 px 按可见裁剪区实时光栅）；不兼容导出建议先用 SVGO 展平基础几何，加载或解析错误走 `IconElement.OnError`（未设时回退 `App.OnError` 并去重直至 `WithVersion` 变更或重新挂载）。
- **构造期规范**：`IconFromSVGBytes` 与 `IconFromPath`（及不可比较自定义 `fs.FS`）应在 `Render` 外构造并复用；`IconFromSVGFile` 与基于 `embed.FS`/`os.DirFS` 的 `IconFromSVGResource` 在 `Render` 内构造亦可命中增量相等比较。Web（`js/wasm`）环境下 `IconFromSVGFile` 返回包装 `ui.ErrUnsupported` 的错误，打包 SVG 请使用 `embed.FS` + `IconFromSVGResource`。

#### 选项内容

`Select.OptionContent` 显示选项行，默认也用于按钮上的当前值。`ValueContent` 可以单独指定按钮上的显示。
`Combobox.SuggestionContent` 和 `SearchField.SuggestionContent` 只用于建议行。回调接收原始文字列表的索引和 `ui.OptionState`，
返回一个只用于显示的元素，多个元素可用 `ui.Row` 或 `ui.Column` 组合。内容里放按钮、输入框或其他接收输入的元素会让构建报错。
选项文字必需，用于 Agent 和无障碍标签、键入查找及搜索过滤，接受建议时也把这段文字写回输入框。

- `Selected` 表示当前选中的 Select 项，按钮上的当前值也为 true。Combobox 和 SearchField 的值是输入框文字，建议项的 `Selected` 为 false。
- `Highlighted` 表示键盘高亮的行，按 Enter 会选择它。在可搜索的 Select 以及两个建议控件中，方向键移动高亮；
  在普通 Select 的弹层中，高亮随选中项变化。按钮上的当前值为 false。

Gallery 的 Forms & inputs 页在 Pickers 的 Accent color 里用色块显示每项，并在高亮行显示色值。

<a id="image-sources"></a>

### 图片来源

用 `ImageFromSource` 显示文件、打包资源、编码字节、HTTP(S) URL 或自定义 `ImageFetcher`。加载在后台进行，同一应用中使用同一来源的视图和窗口共享在途请求及解码结果。

| 来源 | 写法与身份 |
| --- | --- |
| 桌面文件 | `ui.ImageFile(path)`。相对路径以应用启动时的工作目录为准，可以在 `Render` 中构造。Web（`js/wasm`）下返回包装 `ui.ErrUnsupported` 的错误。 |
| 打包资源 | `ui.ImageResource(assets, "images/logo@2x.png")`。资源名须满足 `fs.ValidPath`。使用 `embed.FS`、`os.DirFS` 等可比较的文件系统时，可以在 `Render` 中构造。传入的文件系统须支持后台并发读取。 |
| 编码字节 | `ui.ImageBytes(encoded)`。构造时复制字节。把来源存在视图或应用状态中，供各次 `Render` 复用。不可比较的文件系统（如 `fstest.MapFS`）也需要保存构造后的来源。 |
| 远程 URL | `ui.ImageURL(rawURL)`。只允许无凭据的 `http`/`https`，可以在 `Render` 中构造；忽略 `#fragment`、保留查询串参与身份，禁止 `https → http` 降级重定向与跨跳 `Referer` 泄露。 |
| 自定义异步源 | `ui.ImageFetch(fetcher, key)`。实现 `ui.ImageFetcher`（`FetchImage(ctx, key) (io.ReadCloser, error)`），支持取消。把认证凭据、加密流或私有传输放进可比较的 `fetcher`（例如携带 `accountID`），按 `(fetcher, key)` 自动隔离并复用缓存。 |

远程请求默认安全隔离（独立 `http.Client`、环境变量代理、总超时 30s、全局并发 6 / 单主机 4、`16 MiB` 可缓存响应编码字节 LRU 与 `Cache-Control: no-store` 豁免）。需要调优连接池（例如 `MaxIdleConnsPerHost`）、企业代理/私有 CA、并发数或挂接标准 HTTP 磁盘缓存中间件时，在应用启动时调用 `app.SetImageHTTPOptions(ui.ImageHTTPOptions{...})`。

支持 PNG、JPEG、GIF 首帧、静态 WebP、BMP、经典 TIFF 首幅以及静态 SVG 子集（复用 `internal/svg`，单份编码输入独立上限 `4 MiB`，遵循 4096 元素 / 32 层深度 / 8192 路径指令安全上限并禁止 `<!DOCTYPE`/`<!ENTITY>`），按内容识别格式。JPEG 默认按 EXIF 方向变换像素。
用 `WithEmbeddedOrientation(false)` 可让 JPEG 按编码方向显示。
`WithScale(2)` 把 192×192 像素位图的自然尺寸设为 96×96 逻辑像素（同源位图不同密度共享解码像素）；对静态 SVG，`WithScale(scale)` 按 `viewBox * scale` 矢量密度光栅化并在布局时换算回逻辑尺寸，保持高分屏清晰锐利。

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

`Placeholder` 和 `Fallback` 接受任意元素，分别在加载中和失败时挂载。示例固定宽高，让加载、成功和失败共享同一块布局空间。
省略宽高时，由当前活动内容参与自然尺寸测量。失败分支里的重试按钮可以用 Tab 聚焦，用 Enter 触发。
给 `WithVersion` 一个新版本会重新读取该来源，适合刷新内容或重试。同一应用内仍使用旧版本的图片继续显示原结果。

`OnLoad(func(cx *ui.Cx, load ui.ImageLoad))` 在结果帧提交后收到方向校正后的像素宽高。逻辑尺寸按 `WithScale` 另行换算。
`OnError(func(cx *ui.Cx, err error))` 可用 `errors.Is` 区分文件不存在（`fs.ErrNotExist`）、格式未开放（`image.ErrFormat`）、
超限（`ui.ErrImageTooLarge`）、超时（`context.DeadlineExceeded`）和来源/重定向无效（`fs.ErrInvalid`），
用 `errors.As` 取得 HTTP 非 200 状态（`*ui.ImageHTTPError`），以及检查具体解码错误。

Gallery 的 **Visuals & popups → Image sources** 区域可切换打包资源、编码字节、本地文件、远程 URL 和自定义 `ImageFetcher`，
也可模拟一次读取失败并用键盘重试。2× 网格用来核对自然尺寸与显示密度。**Open switch test** 打开一个带慢速读取的子窗口，
可以在 Tiles、Stripes 之间快速切换并关闭窗口。

### WebView

```go
ui.WebView("docs").URL(v.url).Grow(1).                        // 原生 WebView 宿主（命令用 cx.WebView("docs")）
	OnLoad(func(cx *ui.Context, e ui.WebLoad) { … }).
	OnMessage(func(cx *ui.Context, m ui.WebMessage) { /* m.Origin, m.Data */ })
```

Windows 需要目标系统安装 WebView2 Runtime。`ambi-bundle` 默认随包提供 `WebView2Loader.dll`，可用 `-without-webview2` 省略。
显式配置 `AppIdentity.ID` 时，默认网站数据目录为 `%LOCALAPPDATA%\<AppIdentity.ID>\WebView2`；未配置时回退到
`%LOCALAPPDATA%\<exe 名>\WebView2`（去掉 `.exe`），此时同名程序可能共享网站数据。

WebView2 的原生子窗口位于交换链上方，
自绘浮层需要等宿主快照就绪并呈现后，才能覆盖对应区域。宿主与 GPU 内容在滚动和缩放时可能短暂错位。请把宿主放在标题栏
区域之外，以保留拖动和顶边缩放。Windows 的文件选择直接由 WebView2 打开系统文件框，`FileChooser` 事件由支持拦截的平台提供。
Windows 的 Ephemeral 实例使用独立的 InPrivate 存储，运行时可能留下 profile 目录和配置元数据。应用可通过导航策略显式允许 file URL。
Windows 会按 Chromium 规则解析页面引用的本地子资源，读取范围比 macOS 当前的入口文件单独授权更宽。

macOS 上，默认 WebView 把 cookie、localStorage、IndexedDB 和缓存交给 WebKit 写入磁盘。同一应用的默认 WebView
共享这份存储。已打包的应用按 bundle ID 隔离；未打包时（包括 `go run`）按进程名隔离，同名程序可能共享数据。
未沙箱应用的目录包括 `~/Library/WebKit/<标识>/` 和 `~/Library/Caches/<标识>/WebKit/`；沙箱应用用自己的容器。
多个进程同时写同一个默认存储时，会丢失部分写入（文件不会损坏）。打包后的应用从 Finder、Dock 或 `open` 启动时，
macOS 只保留一个实例；直接运行可执行文件、`open -n` 或用 `go run` 多次启动时才会出现多个进程。

Linux（原生 Wayland 与 X11）统一使用零 CGO 按需加载的 `WPEPlatform` 2.54.3+（`libWPEWebKit-2.0.so.1`）离屏纹理合成：网页纹理与 ambi 自绘圆角裁剪、菜单/弹窗/模态框和拖拽预览同屏无空域合成，无需 GTK。支持 Wayland `text-input-v3` 与 X11 XIM 中文输入法、双向剪贴板、`<select>` 与右键菜单（经 ambi 浮层呈现）、以及 AccessKit 与 WPE AT-SPI 同进程共存。可通过 `AMBI_WPE_LIB` 指定自定义库路径；未安装 WPE 2.54.3+ 时优雅降级为不可用占位并回调 `OnLoad{Err}`。`v0.1.0-alpha.1` 仅支持目标系统自备 WPE 2.54.3+，暂不对外承诺 `ambi-bundle -wpe` 运行时随包或实验性 Flatpak 清单（`-wpe` 在 `v0.1.0-alpha.1` 默认门禁封存，详见第 12 节）。

需要保留旧版的纯内存行为，或要展示 OAuth 登录、敏感内容时，调用 `ui.WebView("login").Ephemeral()`。每个实例有一份
独立的内存存储，销毁时丢弃；在同一 ID 上切换该设置会重建 WebView。退出登录或重置网站数据时，可在 UI 线程调用
`app.ClearWebsiteData(done)` 清除整个默认存储；`done` 在完成后收到错误或 `nil`，也可传 `nil` 省略通知。该操作不影响
`Ephemeral` 实例。

WebKit 的智能防跟踪（ITP）可能清理长期没有交互的站点中由脚本写入的数据。未设置有效期的会话 cookie 重启后也不会保留。

网页进程崩溃或被系统回收时，WebView 默认自动重载一次；KeepAlive 实例不在视图树中时，等它重新出现再重载。自动重载后
30 秒内再次终止，就不再重载，改为显示 `WebView stopped` 占位，直到应用调用 `Reload()`、`Navigate()` 或修改 `URL`。
需要自己处理（例如提示用户、换页面）时设置 `OnProcessGone`，设置后不会自动重载：

```go
ui.WebView("docs").URL(v.url).
	OnProcessGone(func(cx *ui.Context) { cx.WebView("docs").Reload() })
```

页面调用 `alert`、`confirm`、`prompt` 时，WebView 默认在自己的可见区中央显示对话框，窗口其余部分照常可用。标题写明来源，
例如 `example.com says`；iframe 打开的写作 `An embedded page at … says`，本地页面为 `This page says`。焦点在该 WebView 上
（或没有焦点）时移入对话框，`Enter` 确认，`Escape` 取消。WebView 不可见时（KeepAlive 不在视图树中、滚出可见区、窗口隐藏），
alert 立即关闭，等可见时再显示；confirm 和 prompt 直接取消。需要自己的界面时设置 `OnDialog`，可以稍后作答，作答前页面脚本一直等待：

```go
ui.WebView("docs").URL(v.url).
	OnDialog(func(cx *ui.Context, d *ui.WebDialog) {
		// d.Kind, d.Message, d.Default（prompt 默认值）, d.Origin, d.MainFrame
		v.pending = d // 稍后调用 d.Accept(text) 或 d.Cancel()，只有第一次生效
	})
```

WebView 导航（`Navigate`、`Back`、`Reload`、修改 `URL`，或页面自己跳转）、关闭或网页进程终止时，未作答的对话框自动取消。

`<input type="file">` 打开系统文件面板，取消时页面收不到文件。macOS 不提供 `accept` 类型过滤。

`target="_blank"` 链接和用户操作触发的 `window.open` 不会创建新窗口：默认在当前 WebView 打开该地址（仍经过
`AllowNavigation`），没有用户操作的 `window.open` 被拦截。要在新标签页或系统浏览器打开时设置 `OnNewWindow`。
页面拿不到 `window.opener`，依赖它回传结果的登录流程（部分 OAuth 弹窗）无法使用。

```go
ui.WebView("docs").URL(v.url).
	OnNewWindow(func(cx *ui.Context, url string) { v.openTab(url) })
```

### 画布（Canvas）

自己画的东西（图表、迷你折线、仪表、示意图）用 `ui.Canvas`：它是一个 Div，先画背景和边框，再调用绘制函数，最后画子元素。
坐标是逻辑像素，原点是元素自身左上角；绘制只在元素范围内可见。

```go
ui.Canvas(func(p *ui.Painter) {
    w, h := p.Size()
    line := ui.NewPath().MoveTo(0, h).LineTo(w/2, 10).LineTo(w, h)
    area := ui.NewPath().MoveTo(0, h).LineTo(w/2, 10).LineTo(w, h).Close()
    p.FillPath(area, ui.LinearGradient(0, 0, 0, h, ui.Stop(0, th.Accent.WithAlpha(0.4)), ui.Stop(1, th.Accent.WithAlpha(0))))
    p.StrokePath(line, ui.Stroke{Width: 2, Join: ui.JoinRound}, th.Accent)
    p.StrokeLine(0, h/2, w, h/2, ui.Stroke{Dash: []float32{4, 4}}, th.Border) // 横竖实线走 GPU Quad，虚线走路径
    p.FillRect(10, 20, 30, 40, th.Accent)                                     // 形状填充与描边走统一的 Fill*/Stroke* 动词族
    p.StrokeRoundedRect(48, 20, 36, 24, 6, ui.Stroke{Width: 2}, th.Accent)
    p.FillCircle(w/2, 10, 3, th.Accent)
    p.StrokeEllipse(w/2, 24, 18, 8, ui.Stroke{Width: 1.5}, th.Border)
    p.FillPath(ui.NewPath().MoveTo(50, 50).Arc(50, 50, 20, 0, math.Pi/2).Close(), th.Danger) // 扇形
    p.DrawText(w/2, h-4, "15:00", ui.TextStyle{Size: 11, Color: th.TextMuted, Align: ui.Center, Baseline: ui.BaselineBottom})
    p.ClipRect(0, 0, w/2, h, func() { /* 只在左半边可见 */ })
}).ID("spark").Height(80).WidthFull().
    OnPointerMove(func(cx *ui.Cx, e ui.PointerEvent) { v.hoverX = e.LocalX }). // 悬停：LocalX/LocalY 是元素坐标
    OnPointerLeave(func(cx *ui.Cx) { v.hoverX = -1 })
```

- 绘图动词族：`Painter` 按五个动词族组织——填充（`FillRect`、`FillRoundedRect`、`FillCircle`、`FillEllipse`、`FillPath`、`FillPathEvenOdd`）、描边（`StrokeRect`、`StrokeRoundedRect`、`StrokeCircle`、`StrokeEllipse`、`StrokeLine`、`StrokePath`）、裁剪（`ClipRect`）、绘制（`DrawText`、`DrawImage`）与测量（`MeasureText`）。
- 图片绘制与动态更新（`DrawImage` 与 `ImageData.Update`）：`p.DrawImage(img, dst, opts...)` 将 `*ImageData` 绘制到目标矩形 `dst`；可选 `ui.DrawImageOptions{Source, Filter}` 指定图像素坐标系子矩形（零值表示整图；部分越界 `[0, w]×[0, h]` 时按 X/Y 轴等比收缩 `dst` 而不拉伸）及采样器（默认 `ui.FilterLinear` 在源区半纹素内严格钳制防图集渗色；`ui.FilterNearest` 保留锐利像素边界）。同纹理、同滤波的连续 `DrawImage` 自动合批为单次 GPU Draw Call，支持旋转/镜像与旋转 `ClipRect`。当 `img.Update(...)` 更新像素或尺寸时，所有可见绘制并订阅了该 `ImageData` 的 `Canvas`（哪怕当前为空图或源区全越界）会并发安全地自动只重画（0 Render / 0 Layout）：同 `App` UI 线程/`OnNextFrame` 内调用**当帧生效**，跨 `App` 投递到各自 UI 线程下一可用帧生效，隐藏、移出视口、停绘或关窗后自动退订。
- 路径：`MoveTo`、`LineTo`、`QuadTo`、`CubicTo`、`Arc(cx, cy, r, 起始角, 结束角)`（弧度，0 指向右，角度增大是顺时针；
  结束角小于起始角就逆时针）、`Close`；`FillPath` 用非零规则，`FillPathEvenOdd` 用奇偶规则。含 NaN/Inf 坐标的路径整条不画（数据里的缺失值请自己断开）。
- 描边 `ui.Stroke{Width, Cap, Join, Dash}`：宽度 0 当 1；端点 `CapButt`（默认）/`CapRound`/`CapSquare`；拐角
  `JoinMiter`（默认，尖角超过线宽 4 倍时变斜切）/`JoinRound`/`JoinBevel`；`Dash` 是线段、间隔交替的长度。
- 画刷（`ui.Brush`）：所有 `Fill*` 与 `Stroke*` 方法最后一个参数均接收 `Brush`，支持 `ui.Color`、线性渐变 `ui.LinearGradient` 与径向渐变 `ui.RadialGradient`（任意数量色标，同时支持填充与描边）。
- 文字：`DrawText` 不换行（`\n` 换行），`Align` 用 `ui.Start`/`ui.Center`/`ui.End`，`Baseline` 默认字母基线；
  `TextStyle` 的 `Size`、`Color` 不填时取元素的字号和文字颜色。`MeasureText` 返回宽高。
- 性能：纯色实线下的形状填充（`FillRect`、`FillRoundedRect`、`FillCircle`、`FillEllipse` 等半径）、中心线描边形状
  （`StrokeCircle`、`StrokeRoundedRect`、`StrokeRect` 的 `JoinMiter`/`JoinRound` 等）以及轴对齐实线 `StrokeLine`
  在正向等比缩放、无旋转且无旋转裁剪时直出 GPU `Quad`（极端亚像素窄缝自动回退 `StrokePath`），不经过 CPU 光栅化；几何不变的帧（如悬停只移动十字线与高亮点）也不会重新光栅化底图路径。
  路径、渐变、虚线、`JoinBevel` 矩形描边与非等轴椭圆在 CPU 上光栅化并按内容缓存；1000 个点、1200×400 的折线约 3 ms。
- 悬停：`OnPointerMove` 在指针移到元素（或其子元素）上方、在上方移动时调用，按住按钮在本元素上拖动时也调用；
  另一个元素在拖动（滑块、分割条）时不调用。`OnPointerLeave` 在指针离开、离开窗口、被别的元素或模态遮住时调用。
  两者都要求元素有 ID。测试里用 `w.HoverAt(x, y)` 和 `w.LeaveWindow()`。
- 滚轮、触控板滚动与捏合：`OnWheel(func(cx, e ui.WheelEvent) bool)`，用于缩放、平移画布。事件从指针下的元素向外传：
  途中的滚动容器先滚，处理器收到剩下的 `DeltaX`、`DeltaY`（逻辑像素，正 `DeltaY` 向下；鼠标一格在 Windows、Linux 上是 40，macOS 带系统加速，慢拨约 4，拨得快更大）；滚动全被用掉就不再调用。
  捏合的 `Zoom` 是本步比例（大于 1 放大），不经过滚动容器；其他事件 `Zoom` 为 1。返回 true 表示处理了，事件不再外传，所在视图重新渲染；
  返回 false 原样外传（改了状态请 `cx.Notify()`）。
  - 触控板手势有阶段：`WheelStart`、若干 `WheelMove`、`WheelEnd`，抬手后的惯性是 `Momentum` 为 true 的 `WheelMove`，
    最后一个 `WheelEnd` 也带 `Momentum`。开始和结束不带增量，总会传给处理器（滚动容器不拦），用来在手势结束后补画或吸附。
    鼠标滚轮每格是单独的 `WheelMove`。
  - 处理器处理了手势中的一个事件后，本手势余下的事件（含惯性）都只交给它，不管指针移到哪里、返回什么；
    滚动和捏合分别锁定。下一个手势、鼠标滚轮，或元素消失、禁用、被模态遮住时解除。
  - 触控板滚动一旦滚动过某个滚动容器，本手势余下的 `WheelMove`（含惯性）就不再交给任何处理器，滚动容器用剩的增量
    只传给更外层的滚动容器：在竖向列表上斜着滑，横向的那一点不会让画布接管手势；列表滚到头，本手势也不会转去平移画布。
    `WheelEnd` 照常收到，但处理它不锁定手势。从列表已经滚到头的方向开始的手势没有滚动列表，处理器照常接管。
  - `WheelStart` 不经过滚动容器，处理器一旦处理它，就在里面的滚动容器滚动之前拿走了整个手势。可平移的画布里
    有可滚动内容（列表、代码框）时，对 `WheelStart`、`WheelEnd` 返回 false（`e.Phase != ui.WheelMove`），
    只处理 `WheelMove`；这样在列表上滚动先滚列表，从空白处开始的手势平移画布。
  - 框架不改写 Ctrl+滚轮，`Mods` 原样给出；按浏览器惯例把 Ctrl+滚轮也当缩放，例如 `k *= exp(-e.DeltaY/200)`，
    捏合 `k *= e.Zoom`。macOS、Windows 精确式触控板（DirectManipulation，捏合以 `Zoom` 到达，不再是 Ctrl+滚轮）
    和原生 Wayland 支持触控板手势阶段和捏合；Windows 在没有精确式触控板、DirectManipulation 不可用或设置
    `AMBI_WIN32_DIRECT_MANIPULATION=0` 回退 `WM_MOUSEWHEEL` 时只报滚轮（`Precise` 为 false，捏合由驱动发 Ctrl+滚轮）；
    X11 用 XI 2.1 读取平滑滚动，可识别的触控板按 150 ms 空闲阈值合成滚动阶段，XI 2.4 提供捏合（Ctrl+滚轮缩放仍可用）。
    要求元素有 ID；禁用的元素收不到事件。
  - `Precise` 为 true 表示事件来自触控板类设备（触控板、Magic Mouse，捏合也是），不只是增量平滑：高分辨率鼠标滚轮报小数格时
    仍为 false。按它区分设备，例如鼠标滚轮缩放、触控板双指平移（图表或节点画布编辑器的常见做法）。X11 按从设备的属性识别触控板，
    XWayland 与来源不明的滚动保持 `Precise = false`。缺少 `libXi.so.6` 或 XI 2.1 时用核心协议的滚轮按钮。
- 跟随指针的提示框：`ui.Anchored(tip).Position(e.X+12, e.Y+12).PassThrough()`——`PassThrough` 浮层只显示、
  不接收指针，不会抢走下面画布的悬停。

### 图表（`chart` 包）

`github.com/linuxsong/ambi/chart`（实验性：v1.0 API 承诺前允许不兼容调整，重大变更记在 [CHANGELOG.md](../CHANGELOG.md)）画折线、面积、柱状
（分类柱和时间桶柱）、饼图/环形和迷你折线。图表是组件，直接放进 `.Child(...)`；悬停只重建图表自己，系列的
路径在悬停时不变、不会重新光栅化。先用现成的图，不够再用容器加图层，最后用 `Draw` 自己画。

**现成的图**（`Line`、`Area`、`Bar`、`Sparkline` 返回 `*chart.XYChart`，`Pie` 返回 `*chart.PieChart`）：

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
			OnClick(func(cx *ui.Cx, h chart.Hover) { d.picked = h.Label })). // 回调运行后 Dash 重新渲染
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

- X 数据三选一：`XTime([]time.Time)`、`XValues([]float64)`、`XCategories([]string)`；都不设时 X 是下标。
  系列 `chart.S(name, values)` 与 X 等长，`math.NaN()` 是缺失值（折线、面积在这里断开）。时间按 `time.Local` 标注。
- 容器选项：`XTimeDomain`/`XDomain`/`YDomain`、`YFromZero`（包含零，仍可包含负值）、`YMin(v)`（固定下界，上界自动圆整；`YDomain` 优先）、`YInclude(v...)`（Y 默认
  范围一定包含这些值，阈值线用）、`Height`（默认 200，含标题和图例）、`FillHeight`（在 Column 父元素里占满剩余高度）、
  `Padding`（默认按坐标轴标签实测）、`Legend(chart.Top/Bottom/Right)`、`Colors`（默认 10 色，亮/暗主题各一套，
  `chart.Palette(th)`）、`XFormat`/`XTimeFormat`/`YFormat`（`YFormat` 同时用于坐标轴、提示框、Agent 摘要和高亮点的
  `Value`）、`Title`（显示标题，也是无障碍标签）、`Label`（只设无障碍标签、不显示标题）、`Private`。
- **缩放用定义域**：保留全部数据，设 `XTimeDomain(from, to)`（数值轴 `XDomain`）。系列在绘图区左右边缘被严格裁剪
  （上下给线宽、点留余量），Y 默认范围、悬停、键盘导航和 Agent 摘要都只算定义域内的点（摘要写
  `12 of 60 points; x 11-10 09:38 to 11-10 09:49`）。不需要自己切片数据；只有要重新分桶（直方图）时才重算数据。
- 样式选项是给图层的默认值，图层上的设置优先：`Curve(chart.Linear/Monotone/Step)`、`LineWidth`（2）、`Points`、
  `PointSize`（3）、`FillOpacity`（0.25）、`Gradient`、`BarRadius`（2）、`Until`。**设了却没有图层用到**（例如柱状图上设
  `Curve`）是帧错误：`chart "codes": Curve has no effect: no Lines or Areas layer`，旧帧保留，第一次运行就能看到。
- 提示框：默认是卡片，标题是格式化的 x，每个可见系列一行（色块、名称、数值），缺失值（NaN）的行不显示（`Hover.Values`
  里仍有）。`Tooltip().Content(fn)` 只替换卡片里的内容，卡片（背景、边框、圆角、内边距、阴影）保留；
  `chart.DefaultTooltip(cx, h)` 返回默认内容（不含卡片），要“默认行 + 额外一行”就把它和自己的元素放进一个 Column：

  ```go
  chart.Tooltip().TimeFormat(func(t time.Time) string { return t.Format("15:04") }).Content(func(cx *ui.Cx, h chart.Hover) ui.Element {
      return ui.Div().Column().Gap(6).Child(chart.DefaultTooltip(cx, h)).
          Child(ui.Text("above threshold").TextColor(cx.Theme().Danger))
  })
  ```

  `Tooltip().TimeFormat(fn)`（与坐标轴的 `TimeFormat` 一样接收函数）只改提示框标题和 `Hover.Label` 的时间格式，不影响坐标轴和摘要。
  饼图的 `Tooltip(fn)` 同样只替换内容，`DefaultTooltip` 给出扇区名、数值和占比。
- 图例（`*XYChart`）可以点：单击一项只显示该系列，再单击恢复全部；Cmd/Shift+单击单独隐藏或显示该系列（至少留一个）。
  隐藏的系列不画、不参与 Y 范围、提示框、`Hover` 和摘要（摘要写 `1 series (p99; hidden: p50, p95)`），图例色块变空心。
  图例项是带 `Checked` 状态的按钮（ID `<图表>/legend/<序号>`，显示时 `Checked=true`、隐藏时 `Checked=false`，不再把 `"visible"`/`"hidden"` 写入 `Value`；可 Tab 聚焦、Enter 切换），Agent 用 `activate`/`toggle` 点它，或对图表
  `invoke chart.legend`（参数是序号），都只需要 `interact` 能力。系列名集合变化时恢复全部显示。自己的处理器里要读
  修饰键用 `cx.Modifiers()`。
- 交互：悬停显示高亮和提示框；`OnClick(func(cx, chart.Hover))`（按下松开移动不到 4 像素）；
  `OnBrush(func(cx, chart.Range))` 打开拖选（Esc 取消；时间轴用 `r.FromTime()`/`r.ToTime()`）。
  回调用图表所在视图的 `cx` 运行，之后那个视图重新渲染，和它自己元素的处理器一样。
  `Hover` 带下标 `Index`、x 值 `X`、时间轴的 `Time`、标题 `Label` 和各系列的 `Values`；时间桶柱还带该点的桶终点 `End`
  （`Until` 里同一下标的原值；超出 `Until` 长度的点和没有时间桶柱的图为零值），不必在回调外按 `Index` 反查 `ends`。
- 键盘与 Agent：图表是一个 `chart` 角色的节点，`Value` 是摘要（系列、点数、x 范围、各系列最小/最大/最新）；
  能聚焦，←/→/Home/End 移动高亮点（`Value` 变成该点的值，提示框同步），Esc 取消，设了 `OnClick` 时 Enter 等于点击。
  默认英文摘要、高亮点描述与缺失值文案可通过 `chart.SetStrings(app, chart.Strings{...})` 本地化（传入 `XYSummary`/`XYPoint`/`PieSummary`/`PieSlice` 模板函数与 `Missing`，未填写字段自动回退 `chart.DefaultStrings()`，支持运行中实时切换并重绘全部窗口）。
  Agent 用 `invoke chart.point`（参数是下标）读每个点；设了 `OnBrush` 时用 `invoke chart.brush`
  （`{"from": ..., "to": ...}`：数字、RFC 3339 时间或分类名），target 填图表 ID。Agent 触发 `OnClick`：先
  `invoke chart.point` 高亮，再对图表 `act activate`（`OnClick` 没有绑定动作，所以 `activate` 需要 `mutate` 能力）。
  只有键盘和 `chart.point` 设置的高亮会改 `Value`；指针悬停只显示高亮和提示框。
- `Sparkline` 没有轴和提示框，高 24，系列名取 `Label`（没设时是 `value`），摘要写 `60 points`；`Bar` 只画一个系列
  （分组/堆叠柱不支持）。分类轴标签放不下时用省略号截断到每格宽度，格子窄到放不下约 3 个字符才隔几个显示一个。
- 折线默认只给前后都缺失的孤立数据点画带背景色描边的圆点（半径 `max(PointSize+1, 4)`），否则会看不见；`Points()` 给每个值画点，`NoPoints()` 一个点都不画（孤立点也不画）。
- 默认提示框在所有可见系列都缺失的位置不显示（不会出现只有标题的空卡片）；自定义 `Content` 时照常显示，由应用决定内容。
- 饼图选项：`Donut(比例)`、`PadAngle(弧度)`、`Legend`（默认在右，`chart.NoLegend` 隐藏）、`Colors`、`Tooltip(内容)`、
  `OnClick`、`Title`、`Label`、`Height`、`Private`。几何：饼图在 `<id>/plot` 画布里居中，外半径 = 画布短边的一半 − 2，
  内半径 = 外半径 × `Donut`；扇区从 12 点方向顺时针排列——测试里按这个算点击位置。饼图的高亮语义与 XY 图相同：
  键盘和 `chart.point` 高亮扇区（`Value` 变成 `500: 12 (1.3%)`，显示提示框），悬停只显示提示框；扇区本身不变色。

**容器加图层**：图层按顺序绘制。现成的图就是预设了图层的容器，`Add(...)` 在后面追加（例如阈值线），
`Layers(...)` 整个替换。下面是带拖选的日志直方图（时间桶柱）：

```go
chart.XY("hist").
    XTime(starts).XTimeDomain(from, to).YFromZero().Height(140).
    Layers(
        chart.Grid().Y(),
        chart.AxisLeft().Ticks(3),
        chart.AxisBottom().TickTimes(from, mid, to).Rule(),
        chart.Bars(chart.S("logs", counts)).Until(ends), // 第 i 根柱子从 starts[i] 到 ends[i]
        chart.Highlight(),
        chart.Tooltip().Sort(chart.Desc), // .Content(fn) 替换卡片里的内容，.TimeFormat(fn) 改标题格式
        chart.Brush(),
    ).
    OnBrush(func(cx *ui.Cx, r chart.Range) { v.zoom(r.FromTime(), r.ToTime()) })
```

| 图层 | 选项 |
| --- | --- |
| `Grid()` | `.X()`、`.Y()`（都不设时两向都画） |
| `AxisLeft()`、`AxisBottom()` | `.Ticks(n)`、`.TickValues(...)`/`.Format(fn)`（数值轴）、`.TickTimes(...)`/`.TimeFormat(fn)`（时间轴）、`.Rule()`；标签会重叠时自动减少 |
| `Lines(series...)` | `.Curve`、`.LineWidth`、`.Points()`、`.PointSize`；不传系列时画图表自己的系列 |
| `Areas(series...)` | `.Curve`、`.FillOpacity`、`.Gradient()`（整个绘图区）/`.GradientInArea()`（每个系列的面积范围）；默认从夹到绘图区内的零线填到线，`.BaselineBottom()` 改为从底边填充 |
| `Bars(series)` | `.Until(ends)`（时间桶）、`.Radius`；需要 `XCategories`，或 `XTime` 加 `Until` |
| `Points(series...)` | `.Size` |
| `Highlight()`、`Tooltip()`、`Brush()` | 悬停高亮（`.PointSize(r)` 配置彩色圆半径，默认 3.5，外圈多 1.5；不影响高亮带）、提示框（最后一个 `Tooltip` 生效）、拖选选区（只有 `OnBrush` 时才能用） |
| `Draw(fn)` | `.Hit(fn)` 自定义悬停命中 |

需要“从零开始，上界自适应”时用 `YMin(0)`。没有高于下界的值（全负、全零或空数据）时，
自动上界从 `v + max(1, abs(v)*0.1)` 起算；低于下界的图形裁掉，提示框与键盘/Agent 仍可读原始值。
`YMin` 的下界必须有限，圆整、缩放或隐藏系列都不会改变它。

下面的面积选项适合还原 SVG 图表：各系列从自己的最高点渐隐到底边，不同峰值的系列都能显示设定的不透明度。
缺失值仍会断开，渐变范围包含全部分段和缩放前的完整路径。已有 `Gradient()` 继续按整个绘图区渐隐；
两种渐变方法后调用者优先。普通点和悬停点分别设置半径。

```go
chart.XY("requests").XTime(ts).YMin(0).Layers(
    chart.AxisLeft(), chart.AxisBottom(),
    chart.Areas(series...).Curve(chart.Monotone).BaselineBottom().GradientInArea().FillOpacity(0.25),
    chart.Lines(series...).Curve(chart.Monotone).Points().PointSize(3),
    chart.Highlight().PointSize(6), chart.Tooltip(),
)
```

阈值线这类自绘内容不在数据里，用 `YInclude(阈值)` 让 Y 默认范围包含它，不必自己算 `YDomain`。

**自绘**：`Draw` 图层拿到同一套比例尺 `chart.Scales`（`X`、`XTime`、`Y`、`InvertX`、`InvertY`、`Band`、
`Left/Right/Top/Bottom`，坐标是画布坐标）：

```go
chart.Line("latency", chart.S("p99", p99)).XTime(ts).
    Add(chart.Draw(func(p *ui.Painter, s chart.Scales) {
        y := s.Y(slo)
        p.StrokeLine(s.Left(), y, s.Right(), y, ui.Stroke{Dash: []float32{4, 4}}, th.Danger)
    }))
```

`Draw` 每帧都会调用，不要有副作用；悬停时它画的路径如果不变，也不会重新光栅化。

### 菜单

```go
// 右键菜单：任何带 ID 的元素。items 在菜单显示期间调用，打开/关闭状态由框架保存。
ui.Div().ID("row").ContextMenu(func(cx *ui.Cx) []ui.MenuItem {
	return []ui.MenuItem{
		{Title: "Open", Action: OpenNote.With(id)},                 // 动作：从 row 沿祖先链分发
		{Title: "Rename", Keys: "f2", OnSelect: func(cx *ui.Cx) { v.renaming = id }}, // 或闭包
		ui.MenuSeparator,
		ui.MenuCheckboxItem(note.Pinned, ui.MenuItem{ID: "pinned", Title: "Pinned", OnSelect: func(cx *ui.Cx) { note.Pinned = !note.Pinned }}),
		ui.MenuRadioGroup("sort", v.sort).
			Item("date", ui.MenuItem{ID: "date", Title: "By Date"}).
			Item("name", ui.MenuItem{ID: "name", Title: "By Name"}).
			OnSelect(func(cx *ui.Cx, by string) { v.sort = by }),
		{Title: "Move to", Items: []ui.MenuItem{{Title: "Inbox", …}, {Title: "Archive", …}}}, // 一级子菜单
		{Title: "Delete…", Disabled: !canDelete, Action: AskDelete.With(id)},
	}
})
// 菜单按钮：点击、Enter/Space/↓ 在按钮下方打开（替代 OnClick/Action）；有文字时自动加 ▾。
// 菜单打开时，再次按下按钮立即关闭。
ui.Button("more", "").Icon(ui.IconMore).Label("More").Menu(items...)
ui.Button("history", "History").Menu(historyItems...)
// 可选文本菜单：单击确认后，或按 Enter/Space 时，打开菜单。
ui.Text(value).ID("value").Selectable().Menu(valueItems)
// 表格每行的菜单（每个单元格上都能右键；OnRowContextMenu 仍先运行，可用来选中行）
ui.Table(…).RowContextMenu(func(cx *ui.Cx, e Entry, i int) []ui.MenuItem { … })
```

- `Text.Menu(items)` 要求 `Selectable()` 和 ID。指针单击等双击间隔后在点中的行下方打开，Enter、Space 或 Agent 激活立即在第一可见行下方打开。配置了 `Menu` 时优先打开菜单。再次按下该文本关闭菜单，关闭时焦点回到文本。
- 弹出菜单和菜单栏（`SetMenus`）共用 `MenuItem`，包括一级子菜单 `Items`、`Disabled`、自绘菜单的 `ID`，以及两类带勾选状态的菜单项：
  - 勾选项：`ui.MenuCheckboxItem(checked, item)`（动作和回调仍写在 `item` 上；语义角色 `menuitemcheckbox`，无论是否勾上都带 `checked` 状态）。
  - 单选组：`ui.MenuRadioGroup(id, selected).Item(value, item)…Action(action)` 或 `.OnSelect(fn)`。组保存当前值 `selected`，由框架算出哪项勾选并保证组内互斥，没有匹配值时整组不勾；组在当前菜单层平铺为各个选项（语义为 `menu > group > menuitemradio`，组带 `count`，选项带组内 `index`）。可用构建器的 `.Disabled(true)` 或在返回的组项上设 `Disabled` 禁用整组。
  - 同一层菜单里只要有一项是勾选或单选，整层都会留出勾选列（勾选项画勾、单选项画圆点；RTL 下在右侧）。
  - 再次选择已勾选的项也会派发动作或回调，处理函数应当幂等。
  - 右键菜单、菜单按钮和文本菜单还支持 `OnSelect`（闭包，Agent 需要 mutate，与 OnClick 一致）。`Keys` 在这三类菜单里**只显示**
    （右侧，macOS 显示 `⇧⌘N`，Linux 显示 `Ctrl+Shift+N`），快捷键本身照旧用 `SetMenus` / `BindKeys` 绑定。
- 选中一项：先关闭菜单、焦点回到打开前的位置（打开者或它最近的可聚焦祖先，例如右键的那一行所在的列表），再运行
  `OnSelect` 或分发 `Action`，所以处理器里的 `cx.Focus` 照常生效。每次选择只运行一次。
- 键盘：菜单打开时拿到焦点（右键打开不预选，键盘/Agent 打开选中第一项）。↑/↓（跳过禁用项和分隔线，循环）、
  Home/End、输入首字母跳转、Enter/Space 选择、→/← 打开/关闭子菜单、Esc 先关子菜单再关菜单并把焦点还回去、
  Tab 关闭菜单并移到打开者的下一个元素。菜单打开时其他按键（包括应用快捷键）都不会到达后面的内容。
  鼠标悬停高亮，与键盘共用一个高亮项；悬停在有子菜单的项上打开子菜单。
- ID：菜单是 `<元素>/menu`（role `menu`），普通项与勾选项是 `<元素>/menu/<ID>`（默认 ID `item<N>`，N 是它在应用切片里的原始下标，分隔线和单选组各占一个下标），单选组是 `<元素>/menu/<组 ID>`（role `group`），其选项是 `<元素>/menu/<组 ID>/<项 ID>`（选项默认 `item<组内序号>`），子菜单是 `<项>/menu/…`。所以带菜单的元素里不要再有 ID 为 `menu` 的子元素。
  菜单按钮和文本菜单的触发元素有 `expanded`；当前高亮项为 `selected`。Agent 的 `has_popup`（Go 字段 `HasPopup`）在菜单按钮和文本上是 `menu`，在 `Select` 上是 `listbox`。测试：`w.RightClick("row")`、`w.Click("row/menu/item0")`、
  `w.Press("shift-f10")`。
- Agent：`context_menu` 打开右键菜单、`activate` 菜单按钮或带菜单的文本（都只要 interact）；`activate` 一项需要它的 `Action` 的
  能力，闭包项需要 mutate；勾选项与单选项无论当前是否已勾都支持 `toggle`。菜单在模态框里照常工作；`.Private()` 元素的菜单也是
  Private（继承自打开它的元素）。
- 一次只开一个：打开新菜单会关闭其他菜单和浮层（见第 8 节“浮层何时关闭”）。
- `ContextMenu`、`RowContextMenu`、`TabContextMenu` 和 `Text.Menu` 的回调返回空列表时不弹出，打开请求仍由该元素处理。
  右键菜单把焦点和焦点环还原到请求前，文本菜单把焦点还给文本。已关闭的其他浮层不会恢复。如果已显示的菜单变为空，按常规关菜单的规则归还焦点。

**应用菜单栏**

在窗口的布局中放一个 `ui.MenuBar()`，例如 `ui.Div().Column().Child(ui.MenuBar(), v.content(cx))`。
调用 `app.SetMenus` 设置菜单数据和快捷键。X11 窗口和 Windows 的 Overlay、`NoMenuBar` 窗口会显示这一排标题。
macOS 和使用原生菜单的 Windows 窗口中，自绘元素为零宽。菜单为空时也为零宽。窗口太窄时，标题保持单行，超出的部分裁掉。

- 点击标题打开菜单，再点关闭。菜单打开时，移动鼠标到另一标题即可切换。
- F10 打开第一个菜单，应用已有的 F10 绑定优先。Windows 上单独按下并松开 Alt 会聚焦第一个标题，再按 Down、Enter 或 Space 打开。
  菜单栏已激活时，再按 F10 或单按 Alt 会关闭整组菜单（包括子菜单）、退出菜单模式并归还焦点。
- Right 打开高亮项的子菜单。Enter、Space、悬停和点击也能打开。子菜单里按 Left 返回上一级，按 Right 切换到下一标题。
  其余情况下左右键在标题间切换。Esc 依次关闭子菜单、下拉菜单，再归还进入前的焦点。Tab 跳过菜单标题。
- 原生菜单栏与自绘菜单都支持一级 `Items`、`Disabled`、`MenuCheckboxItem` 和带 `Action` 的 `MenuRadioGroup`（菜单栏里单选组用 `OnSelect` 会报错并丢掉回调；再次选择已勾选项也会派发，处理函数应当幂等）。子菜单父项忽略 `Action` 和 `Keys`，空子菜单显示为禁用。
  禁用项及禁用父项下的子项不参与应用的快捷键派发。macOS 原生菜单保留它们的 Command 或 Control 键等价，
  显示灰色快捷键并占用按键。第二层 `Items` 会被忽略，`SetMenus` 返回错误，写明菜单项全路径。
  状态变化后重新调用 `SetMenus`。选中自绘菜单项时关闭整组菜单、归还焦点，再从菜单栏所在窗口的焦点元素派发动作。
- 自绘菜单使用自定义 `ID`，默认用 `item<N>`（下标包含分隔线和单选组）；单选组选项多一段组 ID，如 `menubar/menu0/menu/show/menu/filter/all`。Agent 用 `activate`（interact）打开标题 `menubar/menu0` 和子菜单父项，
  再依动作所需权限选择 `menubar/menu<N>/menu/<项 ID>/menu/<子项 ID>`（或单选组项 `…/<组 ID>/<项 ID>`）；勾选项与单选项无论当前是否已勾都支持 `toggle`。示例见 `examples/todo` 的 Tasks ▸ Show。
- macOS 的应用菜单包含标准 About、Services、Hide 和 Quit。系统给标记 `Role: ui.MenuRoleHelp` 的顶层菜单加搜索框。
  用 `Role: ui.MenuRoleEdit` 标记编辑菜单（不再插入默认 Edit），用 `Role: ui.MenuRoleWindow` 标记窗口菜单（注册系统窗口列表并替代默认 Window），不再按英文标题自动识别。
  默认 Edit 和 Window 排在 `MenuRoleHelp` 前面；应用提供的菜单按给出的顺序显示，建议把帮助菜单放在最后。
- 用 `MenuItem.Role`（类型 `ui.MenuItemRole`）标记标准菜单项，例如 `Role: ui.MenuItemRoleAbout`、`Role: ui.MenuItemRoleSettings`、`Role: ui.MenuItemRoleQuit`（macOS 上移入应用菜单），以及标准编辑（`MenuItemRoleUndo`～`MenuItemRoleSelectAll`）和窗口命令（`MenuItemRoleMinimize`～`MenuItemRoleFullScreen`）。
  例如把设置项放在 File 并填 `Role: ui.MenuItemRoleSettings, Keys: "mod-,"`。标准角色条目的 `Title` 留空时默认取自 `App.Strings`；快捷键由应用填写。
  应用/窗口角色项在其他平台和 `MenuBar` 中保留原位置；编辑命令角色（`MenuItemRoleUndo`～`MenuItemRoleSelectAll`）未设 `Action` 时在 Windows 与 `MenuBar` 中自动作用于当前聚焦文本框。弹出菜单与托盘菜单忽略 `MenuItemRole`。

### 拖放（排序、在列表间移动）

```go
ui.Div().ID("card").Draggable(card.ID).                       // 拖动源：携带任意数据
	DraggingStyle(func(s *ui.Style) { s.Opacity(0.4) }).       // 被拖时原位置的样子
	DragOverStyle(func(s *ui.Style) { s.BorderColor(th.Accent) }). // 有东西拖到我上面时
	OnDrop(func(cx *ui.Cx, e ui.DropEvent) {                    // 放下：e.Data 是源数据
		before := e.Y < e.Height/2                              // e.X/e.Y 相对目标左上角
		v.move(e.Data.(int), card.ID, before)
	})
ui.Div().ID("column").OnDrop(…)                               // 外层也可以是目标（放到空白处 = 追加）
```

- 按下后移动 4px 才开始拖动；开始后不会触发点击。从卡片里的按钮上开始拖也可以。
- 指针下最内层的 `OnDrop` 元素接收放下；在被拖元素自己上方松开等于放回原处（谁都不接收）；Escape 取消。
- 随位置变化的指示（插入线在上方还是下方）用 `OnDragOver(func(cx, e))`：拖动在目标上移动时反复调用，
  离开、放下或取消时最后调用一次且 `e.Leave` 为 true。插入线用 `.Absolute().Top(-6)` 之类定位，
  不要插入新元素占位（会挤动卡片导致抖动）。见 `examples/kanban`。
- 拖动时有半透明预览跟随指针；靠近滚动容器上下边缘会自动滚动。
- `OnDrag` 是底层手势（分隔条、滑块、画布），立即开始、没有阈值，与拖放无关。
- Agent 不能拖动：把同样的操作也做成动作（例如 `MoveCard`）。
- 测试：`w.DragTo("board/todo/cards/3", "board/done")`，或 `w.StartDrag(…)`、`w.DragOver(…)` /
  `w.DragOverAt(id, x, y)`（此时可以检查样式）、`w.Drop()`。
- 外部文件拖入：在目标 `DivElement` 上注册 `.OnExternalDrop(ui.DataFormatFiles, func(cx *ui.Cx, e ui.ExternalDropEvent) bool { ... })`（成功接收返回 `true`，失败或拒绝返回 `false`；当前文件拖入仅支持 `ui.DropCopy`，Move-only 来源会在悬停阶段直接拒绝），需要按命中区动态返回操作或高亮反馈时配合 `.OnExternalDragOver(...)` 与 `DragOverStyle`；通过 `e.Data.Files` 中的 `ui.FileHandle` 读取文件（兼容流式句柄与本地路径）。无头测试用 `w.DropFiles(id, ui.LocalFile(path))` 或 `w.DropExternalAt(x, y, ui.FilesPackage(...))`（配合 `w.DragExternalAt` / `w.LeaveExternalDrag`）。

### 表格

```go
ui.Table("files", ui.Slice(v.rows, func(e Entry) string { return e.ID }),
	ui.Col("name", "Name", func(cx *ui.Cx, e Entry, i int) ui.Element {   // 自定义单元格
		return ui.Div().Row().Gap(6).Child(ui.Icon(ui.IconFile)).Child(ui.Text(e.Name).Truncate())
	}).MinWidth(120).Sortable(),                                         // 默认弹性宽度 Flex(1)
	ui.TextCol("size", "Size", func(e Entry) string { return e.Size }).Width(80).Align(ui.End).Sortable(),
	ui.TextCol("note", "Note", func(e Entry) string { return e.Note }).Flex(2).Wrap(3), // 纯文本单元格，折行，最多 3 行
).RowHeight(26).Grow(1).
	Sort(v.sorts...).                                                  // 当前排序列表（稳定列 ID，ui.TableSort）
	OnSort(func(cx *ui.Cx, sorts []ui.TableSort) { v.sorts = sorts; v.sort() }).
	Selected(v.sel).OnSelect(func(cx *ui.Cx, i int) { v.sel = i }).OnActivate(…).
	OnCellClick(func(cx *ui.Cx, row int, colID string) { … }).        // 可选：用单元格的值下钻
	OnRowContextMenu(func(cx *ui.Cx, e Entry, i int, x, y float32) { … })
```

- 表头固定，行虚拟化（只构建可见行；行高默认统一，为 `Theme.ControlHeight`）。列宽合计超过表格宽度时，
  表头和行一起横向滚动（触控板/横向滚轮；行获得焦点时 Left/Right）。表格要有高度：`.Grow(1)` 或 `.Height()`。
- 列宽：`.Width(px)` 固定；默认弹性，`.Flex(n)` 按比例分剩余宽度，不小于 `.MinWidth(px)`（默认 40）。
  拖动表头右缘的分隔条改列宽（变为固定宽度，不小于 MinWidth），框架按表格 ID 记住；想自己保存就用
  `.OnColumnResize(func(cx, colID, w))`，然后在下次渲染时把 w 传给该列的 `.Width`。聚焦表头时也可用 `mod+Left/Right` 按 10 px 调宽。
- 排序是受控的，统一使用稳定列 ID（`ui.TableSort{ColumnID, Descending}`）：普通点击或 `Enter`/`Space` 切换单列主排序
  （默认升序/降序两态，`.AllowUnsort(true)` 开启三态取消）；`Shift+Click` 或 `Shift+Enter`/`Shift+Space` 在
  `.MultiSort(true)`（默认开启，可选 `.MaxSortColumns(n)`）下追加、翻转或移除次级排序，多列时表头显示序号徽标 `1`、`2`…。Agent 以 interact 能力 activate 表头即排序。
- 列重排、显隐与列菜单：`.ReorderableColumns(true)` 开启表头拖拽重排（带 2 px 主题色插入线与横向边缘自动滚屏）与 `Alt+Left/Right`（RTL 镜像），
  配合受控 `.ColumnOrder([]string)` / `.OnColumnOrderChange` 或非受控内部状态使用。`.HiddenColumns([]string)` / `.OnColumnVisibilityChange` 控制列显隐，
  强制至少保留 1 列可见；单列可设 `.Movable(false)` / `.Hideable(false)`。`.ColumnMenu(true)` 开启内置右键/`Shift-F10` 列管理菜单（文案收口在 `Strings`，含显隐勾选与重置列）；`.ColumnContextMenu(fn)` 提供或追加自定义菜单项。
- 有 `OnSelect` 时输入字母按第一个 `TextCol` 跳转（第 8 节“输入跳转”）；全是自定义列时用 `.Typeahead(fn)` 指定文字。
- `.Selection(&v.sel)` 多选行，与 `List.Selection` 相同（点击单元格时按 Cmd/Ctrl、Shift 同样生效）。
- 选择、激活、键盘、右键菜单与 `List` 完全相同；行列表的 ID 是 `<表格>/rows`：
`cx.Focus("files/rows")`、`cx.ScrollToIndex("files/rows", i, ui.ScrollOptions{})`；更简单的是给表格 `.Ref(&v.files)`，Ref 指向的就是行列表
  （`v.files.Focus(cx)`、`v.files.ScrollToIndex(cx, i, ui.ScrollOptions{})`）。`.FocusStyle` 在行获得焦点时作用于整个表格。
- `OnCellClick` 让表体单元格可用 Tab 聚焦、用 Enter 或 Space 激活；Agent 可用 interact 能力 activate 同一个单元格。
  回调收到当前数据模型的行下标（从 0 开始）和稳定列 ID。有 `OnSelect` 时同时选中该行；单元格获得焦点时 Enter 激活单元格，
  行列表获得焦点时 Enter 仍激活选中行。右键仍打开行菜单。虚拟化范围外的行要先滚动到对应位置。
- ID 与语义：表格 `files`（role `table`）→ 表头行 `files/header`（`row`）→ 表头 `files/header/size`
  （`columnheader`，排序列通过结构化 `SortDirection`（JSON `sort_direction`）报告 `"ascending"`/`"descending"` 并导出到 AccessKit `sort_direction`，不再把英文排序状态词写入 `Value`）；行 `files/rows/<key>`（`row`）→ 单元格
  `files/rows/<key>/size`（`cell`，标签是单元格里的文字）。单元格里的文字不必再加 ID。
- 换行：列的 `.Wrap(maxLines)` 让单元格高于行高：`TextCol` 的文字（默认单行省略）按列宽折行，
  放不下一行的长词（紧凑 JSON、请求 ID 等）按字素簇拆开，单元格裁切文字，不会盖住相邻列；最多 maxLines 行、
  末尾省略（0 为不限）；`Col` 的单元格取内容的高度。只要有一列换行，每行就和它最高的单元格一样高、不低于 `RowHeight`；
  行在构建时测量（同 `List.EstimatedRowHeight`），改列宽或表格宽度后重新测量，第一条可见行保持不动。按条件调用
  `.Wrap` 就能开关换行，开关时也不会跳到别的行。单元格内容垂直居中，换行的文字单元格上下各留 4 px；只有单行文字的行
  和不换行时一样高。
- 单元格内容宽度有限：长文字用 `.Truncate()`，或给列 `.Wrap(n)`。

### 标签页、分割面板、进度、通知

```go
// 标签页：选中哪个由应用决定（和其他控件一样受控）；面板也由应用自己渲染。
tabs := ui.Tabs("queries", v.active).Label("Queries").Grow(1).
	OnSelect(func(cx *ui.Cx, key string) { v.active = key }).
	OnClose(func(cx *ui.Cx, key string) { v.close(key) })   // 有 OnClose 才显示 ×，中键点击和栏上的 Delete 也关闭
for _, q := range v.queries {
	tab := ui.Tab(q.key, q.title).Icon(ui.IconFile).Tooltip(q.path)
	if q.key == v.active {
		dot := ui.Div().Size(6).Shrink(0).Radius(3).Background(ui.RGB(0x3377aa))
		tab.Content(ui.Row(ui.Text(q.title), dot).Gap(4))
	}
	tabs.Add(tab)
}
tabs.Add(ui.Tab("home", "Home").Closable(false))
tabs.Tab("help", "Help") // 只有文字时可用简写
bar := ui.Div().Row().Child(tabs).Child(ui.Button("new", "").Icon(ui.IconPlus).Label("New query").OnClick(…))
panel := ui.Div().ID("panel").Role(ui.RoleTabPanel).Grow(1).Child(v.render(v.active))

// v.close：删掉标签；关的是选中项时，选原来紧跟其后的标签，没有就选前一个
i := slices.IndexFunc(v.queries, func(q query) bool { return q.key == key })
if i < 0 {
	return // 下一帧前再次收到已删掉的键（例如连按两次 Delete）
}
v.queries = slices.Delete(v.queries, i, i+1)
if key == v.active && len(v.queries) > 0 {
	v.active = v.queries[min(i, len(v.queries)-1)].key
}

ui.ProgressBar(0.42).Label("Export")                         // 0～1；在 Row 里给 .Grow(1) 或 .Width()
ui.ProgressBar(0).Indeterminate().Label("Loading")           // 不确定进度
ui.Spinner().Size(16).Label("Loading")                       // 颜色取 TextColor（默认强调色）

cx.Toast(ui.Toast{Text: "Query saved"})                     // 窗口底端末尾角，5 秒后消失（指针停留时不消失）
id := cx.Toast(ui.Toast{Text: "Query failed", Kind: ui.ToastError, Duration: -1,  // -1：直到关闭
	Action: "Retry", OnAction: func(cx *ui.Cx) { v.retry() }})
cx.DismissToast(id)

ui.InfoBar("sync-err", ui.InfoBarError).Title("Sync failed").
	Message("Could not reach the server.").
	Button("Retry", func(cx *ui.Cx) { v.retry() }).
	OnClose(func(cx *ui.Cx) { v.showBanner = false })
```

- `Add` 和简写 `Tab` 按调用顺序追加，key 是标签在栏内的 ID（不能含 `/`）。`Content` 接收一个元素，后一次设置替换前一次，
  传 nil 或 typed nil 恢复可见标题。内容继承标签的文字样式，可以按当前选中项提供不同内容。
  加入按钮等接收输入的元素，或挂 Radio 内容同样禁止的处理器，会让构建报错并保留旧帧。
  要用 `Absolute().Top(0)` 贴到标签上边，在容纳标记的元素上设 `AlignSelf(ui.Stretch)`。
- 标签栏获得焦点后 Left/Right（循环）/Home/End 切换；放不下时横向滚动（滚轮也可以），选中的标签自动滚到可见。
  `Tab.Disabled(true)` 让鼠标、键盘和 Agent 跳过该项，也禁用关闭操作；应用仍可把它设为选中。`Closable(false)` 同时移除该项的关闭按钮和中键关闭。`MiddleClickClose(false)` 仅禁用中键关闭，保留关闭按钮和键盘关闭（Delete，macOS 上也含 Backspace）。
  整栏禁用（`Tabs.Disabled` 或祖先禁用）时只有栏变淡，标签不再叠加透明；`TabStyle` 的 `Disabled` 回调仍作用于单独禁用的标签。
  栏获得焦点时，不带修饰键按 Delete 关闭选中的可关闭标签（macOS 上 Backspace 也行，即键盘上标着 delete 的那个键），
  调用 `OnClose`。键盘关闭后栏里还有可用标签时，焦点留在栏上并显示焦点环；栏空了或被移除时，焦点移到其后第一个可聚焦元素，
  没有就移到其前最近的一个，都没有就清空（栏在工具栏里时留在工具栏的相邻项）。应用拦下关闭（标签还在）时焦点不动；
  应用在 `OnClose` 里调 `cx.Focus` 时以应用为准。`OnClose` 可能在下一帧前再次收到已删掉的键（例如连按两次 Delete），要忽略它。
  “+”按钮、关闭快捷键（例如 mod-w 绑定到应用自己的“关闭当前标签”动作）、关闭后选哪个都是应用的事：
  Tabs 不会自己改选中，推荐按上面 `v.close` 的规则选原来紧跟其后的标签，没有就选前一个。
  语义：`tablist` 下是 `tab`（`selected`），语义标签取 title，关闭按钮 ID 是 `<tab>/close`；Agent 以 interact 能力 activate
  标签即选择，关闭按钮需要 mutate。
- `TabContextMenu` 的回调收到右键位置所在标签的 key，右键标签或关闭按钮都打开该标签的菜单，保持原有选中项。
  栏获得焦点时 Shift-F10、Menu 键打开选中标签的菜单。Agent 可用 interact 能力对标签或栏调用 `context_menu`；
  菜单 ID 是 `<tabs>/<key>/menu`，菜单项是 `<tabs>/<key>/menu/<item ID>`。
  单独禁用的标签仍能提供菜单，应用可逐项设 `MenuItem.Disabled` 或返回空列表。整栏禁用时标签上的右键由栏吞掉。
  栏的空白处如需菜单，在 Tabs 外包一层带 ID 和 `ContextMenu` 的 Div。有 `TabContextMenu` 时，标签上的右键由标签处理，
  即使回调返回空列表也是如此。
- 标签等高，随最高内容增高，默认至少为 `Theme.ControlHeight + 2`（默认主题 32）。`Tabs.Height(h)` 固定整栏高度，`Tabs.MinHeight(h)` 可改下限。
  通用规则同样适用于其他控件：显式 `Height` 或 `Width`（含百分比、`HeightFull`、`WidthFull` 和 `Size`）让对应轴的默认最小值让位。
  显式最小值仍优先；只有显式最大值时，它会截低默认最小值。父容器拉伸和状态样式不清除默认最小值，可用 `MinHeight(0)` 或 `MinWidth(0)` 清除。
- 选中指示条默认在底边，与标签同宽，厚 2 个逻辑像素，颜色取 `Theme.Accent`。下例把它移到顶边并缩到内容宽度。
  `TabStyle` 与 `TabCloseStyle` 接收 `PartStyle`：`Base` 覆盖默认样式，`Selected` 在 `Base` 后细化选中标签，
  `Hover`（标签仅作用于未选中项）、`Active` 与 `Disabled`（标签仅作用于单独禁用项）挂到状态样式上，切换时不重建视图。
  `Tabs` 采用整栏单 Tab 停靠点，单个标签与关闭钮不单独获焦，因此 `TabStyle`/`TabCloseStyle` 的 `Focus` 不会触发。
  用 `IndicatorHidden(true)` 隐藏指示条，再用 `TabStyle(ui.PartStyle{Selected: ...})` 加选中背景，可做卡片式标签。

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

- 动画指示器（不确定进度、Spinner）只在可见时请求帧：移除、`Hidden`、滚出可见区域后不再重绘，空闲时不占 CPU；
  转动时只重画，不重新调用 `Render`、List 行函数，也不重新布局（同时有别的动画或界面变化的帧除外）；Spinner
  每 100ms 才变一次样子，中间的刷新不绘制也不呈现。
  无头窗口不开 `ManualClock` 时它们静止（截图确定）；`ManualClock` + `w.Advance` 可测试动画，`w.Animating()`
  查看是否在请求帧。Agent 的 `wait {idle: true}` 不会因为转圈而一直等待。
- 通知（toast）属于窗口：任何视图、后台任务（在 `Handle.Update` 里）都可以显示；最多 5 条，新的在最下面。
  不抢焦点（点击它也不改变焦点），显示在模态对话框之上且始终可点；语义角色是 `status`（错误为 `alert`），
  标签是文字；关闭按钮 `toasts/t<N>/close` 可由 Agent 以 interact 能力 activate。窗口根部的 ID 作用域
  `toasts` 保留给通知。测试：`ManualClock` + `w.Advance(5 * time.Second)` 让它消失；`w.MiddleClick(id)` 测中键关闭。
- 页面内通知条（`InfoBar`）嵌入页面布局中，用来提示持续存在的状态（如离线、配置有误、同步成功）：
  - 四个级别：`InfoBarInformational`（`Accent` + `IconInfo`）、`InfoBarSuccess`（`Success` + `IconCheck`）、`InfoBarWarning`（`Warning` + `IconWarning`）、`InfoBarError`（`Danger` + `IconError`）。底色用 `Surface`、边框用 `Border`，只在起始边画 3 px 级别色条；不按级别染底色，需要时可用样式方法覆盖。
  - `Title`（加粗，同时作为语义名称；未设标题时取 `Message`）与 `Message` 横排，放不下时消息自动换行不截断。`Content` 放在消息之后、按钮之前（后一次调用替换前一次，传 nil 清除）。
  - `Button` / `ButtonAction`（ID `action`，后一次覆盖前一次）和 `OnClose`（设了才显示关闭按钮，ID `close`，标签 `"Dismiss"`）都参与正常 Tab 顺序。通知条显隐完全由应用控制：按下关闭按钮只调用 `OnClose`，按 Esc 不关闭。
  - 语义角色：`InfoBarError` 用 `RoleAlert`，其他用 `RoleStatus`；图标为纯装饰不进语义树；RTL 下整行镜像、色条在起始边；进退场用 `DurationFast` 淡入淡出。

  | 方面 | InfoBar | Toast |
  | --- | --- | --- |
  | 位置 | 嵌在布局里，推开后面的内容 | 浮在窗口底角 |
  | 存在时间 | 应用移除它才消失 | 默认 5 秒 |
  | 焦点 | 按钮在 Tab 顺序里 | 永不取焦点 |
  | 数量 | 应用放几条就是几条 | 最多 5 条堆叠 |
  | 和模态的关系 | 在页面里，被模态盖住 | 画在模态之上 |

#### 分割面板

`Split` 至少需要两个面板，其中至少一个是弹性面板。下面的工作台把会话和改动放在两侧，聊天占剩余宽度。
三个面板都可以用分隔条调整，无需在视图里保存宽度。

```go
ui.Split("workbench",
	ui.Pane("sessions", sessions).Size(240).MinSize(180).MaxSize(400).Label("Sessions"),
	ui.Pane("chat", chat).MinSize(360).Label("Chat"),
	ui.Pane("changes", changes).Size(320).MinSize(280).Label("Changes").Collapsible(),
)
```

- `Size(px)` 给出固定面板想要的逻辑像素数。`Flex(weight)` 按权重分配剩余空间，例如 `Flex(1)`、`Flex(3)` 各分一份和三份。
  权重只表示比例。个别面板可为零，保存的零权重在新窗口也可使用。至少一个弹性面板的权重须为正。
  默认是 `Flex(1)`，同时调用 `Size` 和 `Flex` 时以后调用的为准。`Vertical()` 上下排列，像素数对应高度。
  面板是内容自动填满的列容器，也可以把另一个 `Split` 作为内容来组合横竖布局。
- `MinSize` 和 `MaxSize` 限制实际尺寸。缩小窗口时弹性面板先让出空间，到达下限后固定面板按比例收缩。
  所有面板都到下限时容器裁剪溢出。放大窗口时固定面板恢复期望尺寸，弹性面板都到上限后余下空间留空。
- 默认非受控。`Split` 按面板 ID 记住拖动、按键和 Agent 调整后的值。临时移除面板后加回来可以恢复。
  改换固定／弹性类型会重置该面板的尺寸，移除整个 `Split` 会清除它保存的状态。
- 设置 `OnResize` 后，该面板的尺寸由应用控制。每帧传给 `Size` 的是当前期望像素数，传给 `Flex` 的是当前权重。
  在回调里把新值写回，下次渲染即生效。拖动只向相邻两块报值，到任一侧的尺寸界限就停。
  固定面板回报像素，弹性面板回报权重。只有一个弹性面板时，它沿用自己的权重，无需回报。

受控时应将两侧报出的值都写回，使其余面板保持原宽。应用只接受一侧或固定面板已被窗口压缩时，其他面板也可能变宽或变窄。

只想跨启动保存布局时，可从配置读取初始值，在 `OnResizeEnd` 里写回配置。面板仍然可以非受控。
每个参与报值的面板会在指针松开或拖动取消时收到一次结束回调，即使值没变。用按键、Agent 设值和无障碍增减调整尺寸后也会收到结束回调。Enter 切换折叠状态；从折叠状态按 End 或执行“增加”只请求展开。
调整窗口大小不会触发回调。

```go
ui.Pane("sessions", sessions).Size(cfg.Sessions).MinSize(180).
	OnResizeEnd(func(cx *ui.Cx, px float32) {
		cfg.Sessions = px
		save(cfg)
	})
```

面板 ID 是 `<split>/<pane>`，内容在它之下，例如 `workbench/sessions/list`。分隔条按前一个面板命名，例如
`workbench/chat-divider` 调整右侧的 Changes。面板 ID 在同一 Split 内唯一，不能为空或以 `-divider` 结尾。
有 `Label` 的面板在语义树中是 `group`。分隔条是 `separator`，标签取自主面板，如 `Resize Changes`。主面板无标签时分隔条也无标签。

一侧固定一侧弹性时，固定的一侧是主面板。两侧都弹性时取前一块。相邻两块都固定时，在第一个弹性面板之前取前一块，在最后一个弹性面板之后取后一块；夹在弹性栏之间取唯一可折叠的一块，否则取前一块。每个可折叠面板都有一个分隔条可以操作。
分隔条悬停时显示主题悬停色，拖动期间显示主题选中色，即使指针越过尺寸界限。松手后按指针位置恢复悬停色或透明背景。
用 Tab 聚焦时，焦点环画在分隔条内。聚焦后，方向键沿箭头方向移动 10px，Home/End 到可用的最小／最大尺寸。
Agent 用 `set_value` 设置主面板的屏幕尺寸（逻辑像素），读屏的增减也作用在这个尺寸上。
语义树发布当前值和 `min`，最大值取决于相邻面板的布局。

**折叠固定面板。** 上例的 Changes 调用了 `Collapsible()`。聚焦 `workbench/chat-divider` 按 Enter 即可来回切换。
向内拖到小于 `MinSize` 一半（这里是 140px）会吸附折叠。面板宽度变成 0，分隔条保留，输入框和滚动位置随隐藏内容一起保留。
回拖越过阈值会展开到拖到的位置，至少为 `MinSize`。Enter、End、增大方向键或无障碍“增加”可恢复记住的宽度。展开后再按 End 调到上限。折叠时按 Home 会以保留的尺寸结束本次调整。
Agent 的 `set_value` 使用相同的折叠阈值。拖到折叠后松开，`OnResizeEnd` 收到拖动开始时的尺寸。
同一帧内连续输入时（包括折叠和展开），后续输入按整行重新分配后的尺寸继续，即使操作的是另一条分隔条。

尺寸和折叠可以分别受控。默认由 `Split` 记住折叠状态，`Collapsed(true)` 可以指定初始折叠。
要让菜单也能切换该面板，可在应用里保存当前折叠状态，并在 `OnCollapse` 中写回。应用直接设置 `Collapsed` 时不会触发回调。

```go
ui.Pane("changes", changes).Size(320).MinSize(280).Collapsible().
	Collapsed(v.changesHidden).
	OnCollapse(func(cx *ui.Cx, collapsed bool) { v.changesHidden = collapsed })
```

**从双面板 API 迁移。** 把尺寸、最小值、标签和回调移到各自的 `Pane` 上。下面两种写法都让侧栏保持受控。

```go
// 旧版双面板写法（已移除）
ui.Split("main", sidebar, content).Position(v.sidebarW).MinSizes(160, 320).Label("Sidebar width").
	OnResize(func(cx *ui.Cx, px float32) { v.sidebarW = px })

// 当前多面板写法
ui.Split("main",
	ui.Pane("sidebar", sidebar).Size(v.sidebarW).MinSize(160).Label("Sidebar").
		OnResize(func(cx *ui.Cx, px float32) { v.sidebarW = px }),
	ui.Pane("content", content).MinSize(320),
)
```

同步更新测试和 Agent 脚本中的路径。原来的 `main/divider` 现在是 `main/sidebar-divider`，侧栏里的
`main/list` 现在是 `main/sidebar/list`。按旧 ID 保存的元素状态随路径变更而重置。

## 7. 动作与快捷键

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
// 菜单项的 Keys 同时是快捷键（Linux/无头下没有原生菜单栏也生效），无需再 BindKeys。
// 不带 mod/ctrl 的 Keys（"delete"、"alt-left"）不交给 macOS 原生菜单，以免抢走文本框里的按键。
app.SetMenus(ui.Menu{Title: "Tasks", Items: []ui.MenuItem{{Title: "New", Keys: "mod-n", Action: AddTodo}}})
app.BindKeys(ui.Key("mod-k", Search))                       // 不在菜单里的快捷键；mod = macOS 的 Cmd / Linux 的 Ctrl
// 键名：单个可打印字符（"mod-,"、"mod-shift-."、"alt-ß"）或命名键 enter escape tab backspace delete insert
// space up down left right home end pageup pagedown menu f1…f12；修饰键 mod shift alt ctrl cmd。
// 带 Shift 的标点写未按 Shift 的字符："shift-/" 而不是 "?"。写错键名（"esc"、"pgup"）的绑定不触发：BindKeys、
// SetKeyBindings、SetMenus 返回 error 并报告到 app.OnError（默认打印到 stderr），其余绑定照常生效。
```

- 分发路径：从触发元素（或焦点元素；没有焦点时从根元素）沿祖先链找第一个处理器。
- 上下文动作：把处理器挂在元素自己身上，例如每张卡片
  `.On(MoveUp.Handle(func(cx *ui.Cx) error { return v.move(card.ID, -1) }))`；快捷键和菜单从焦点元素
  沿祖先链分发，所以“移动当前卡片”可以是不带参数的菜单项，焦点在哪张卡片上就移动哪张。
- 处理器返回的 error 会报告（`app.OnError`，默认打印到 stderr），Agent 调用会收到 `failed`。
- 用户输入校验失败（已经在界面上提示了）返回 `fmt.Errorf("%w: 金额必须大于 0", ui.ErrInvalidInput)`：
  动作照样失败、Agent 照样收到 `failed` 和消息，但不会报告到 `OnError`。
- 能力等级：`ui.Read < ui.Interact < ui.Mutate < ui.Sensitive`，决定 Agent 能否调用。
- 动作作用域：动作声明由 `*ui.App` 实例管理（无全局注册表）。经 `.Action` / `.On` / `Menu` / `Toolbar` / `Dialog` / `InfoBar` 挂载到活跃树、通过 `SetMenus` / `BindKeys` / `NewTray` 登记，或通过 `app.RegisterActions(actions...)` 显式注册的动作会自动纳管到该 `App`（同 `App` 内同名不同实例冲突报告给 `app.OnError`）；关闭窗口会自动撤销仅在该窗挂载的动作。

### 可修改的快捷键

```go
k, err := ui.ParseKeystroke("mod-shift-k")      // 用户配置用它解析，错误返回 error，不 panic
k.String()                                      // "mod-shift-k"：可移植的保存格式，Mac 上的 Cmd 和 Linux 上的 Ctrl 都写成 mod
app.KeystrokeLabel(k)                           // "⇧⌘K"（macOS）/ "Ctrl+Shift+K"（随 App.Strings）：显示用
json.Marshal(settings)                          // Keystroke 实现 TextMarshaler；空字符串是零值（未设置）
app.SetKeyBindings(k.Bind(Search), ui.Key("mod-j", Jump)) // 整体替换 BindKeys 的绑定；菜单项的键改了就重新 SetMenus
app.KeyBindings()                               // 应用的绑定和带键的菜单项（KeyUse：Keys、Action、Menu）
app.KeyUses(k)                                  // 这个键的所有用途，含框架自己的（KeyUse.Builtin，如 "text editing"）
app.KeyConflicts()                              // 被多个绑定/菜单项占用、被 macOS 标准菜单（Quit、Close Window…）抢先，或会挡住 Windows 的 Alt+F4、Alt+空格的键
if e.Key == ui.KeyEscape { … }                  // 命名键有常量（KeyEnter、KeyLeft、KeyF5…），可打印键直接写 "k"
```

- 录制：给“按下新快捷键”的元素加 `.RecordKeys(func(cx *ui.Cx, k ui.Keystroke) {…})`（自动可聚焦），开始录制时
  `ref.Focus(cx)`。它或子孙有焦点时，每次按键都只交给 fn：文本框、`OnKeyDown`、快捷键、菜单（包括 macOS 的
  ⌘Q、⌘W 等标准菜单项）和 Tab/Escape 等默认键都收不到；单独按修饰键和自动重复不报告。系统保留的组合（切换应用、
  切换输入法）收不到。只在录制时设置它，由 fn 决定何时结束，例如 Escape 取消。录制从该元素出现并获得焦点的那一帧
  开始：自动化操作真实窗口时，点击“开始录制”后要等下一帧再按键（无头测试的 `Click` 已等到帧处理完）。
- 冲突：只报告，不阻止。把新键先设上，再看 `KeyConflicts()` 是否包含它；`KeyUses(k)` 里的框架用途大多只在特定
  场景生效（文本框里的编辑键、列表里的方向键），通常提示一下即可。完整示例见 `examples/notes/shortcuts.go`。
- 不提供：多键序列（如 Ctrl-K Ctrl-S）、按焦点区域生效的条件、全局热键、按物理键位绑定、快捷键设置界面和保存格式
  （由应用自己做）。

### 后退与前进

应用内部导航用 `ui.NavigationHistory[T]` 维护历史游标与前进/后退栈，后退和前进绑定到动作，由平台惯例快捷键与界面按钮共同触发：

```go
var (
	Back    = ui.NewAction("nav.back", ui.Interact)
	Forward = ui.NewAction("nav.forward", ui.Interact)
)

type Browser struct {
	history ui.NavigationHistory[Page] // 零值可用，当前项为 Page 的零值；非零初始页用 ui.NewNavigationHistory(home)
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

// 启动时按平台惯例绑定快捷键（macOS 为 Cmd+[ / Cmd+]，Windows 与 Linux 为 Alt+Left / Alt+Right）
backKey, forwardKey := "alt-left", "alt-right"
if runtime.GOOS == "darwin" {
	backKey, forwardKey = "mod-[", "mod-]"
}
app.BindKeys(ui.Key(backKey, Back), ui.Key(forwardKey, Forward))
```

- 零值 `NavigationHistory[T]{}` 可以直接使用，初始当前项为 `T` 的零值。若首页不是零值，使用 `ui.NewNavigationHistory(initial)`（或先在零值上调用 `Replace(initial)`）；切换工作区或重新载入根页时用 `Reset(initial)` 清空前后历史。
- 默认不设条目上限；长时运行的应用或条目数据较大时可调用 `h.SetMaxEntries(n)`（如 `100`）限制保留的总条目数（超出时优先丢弃最旧的后退项，始终保留当前项），`h.MaxEntries()` 查询当前上限（`0` 表示不限），传入 `n <= 0` 恢复不限。`Reset` 会保留已设的上限。
- 历史列表与多步跳转：用 `h.Len()`、`h.Index()`、`h.At(i)` 与零分配迭代器 `h.All()` 按从旧到新顺序读取历史（可用于长按/右键后退按钮的下拉历史菜单），再用 `h.Go(delta)` 或 `h.GoTo(i)` 一次跳到目标位置（不丢弃条目；越界或位置未变时返回 `false`）。
- 清理失效历史项：关闭文档或删除记录后，可用 `h.RemoveAt(i)` 按下标删除，或 `h.RemoveFunc(match)` 按谓词一次原地清除失效条目（`Len() == 1` 时保留唯一条目，`RemoveFunc` 全部命中时保留原当前项，若删当前项则优先退向前一项；迭代 `All()` 与 `RemoveFunc` 回调期间不要重入修改 `h`）：

```go
// 构建可多步跳转的历史列表并在关闭文件时清理对应历史项
for i, page := range b.history.All() {
	if i == b.history.Index() { … } // 标记当前项；选中某项时调用 b.history.GoTo(i)
}
b.history.RemoveFunc(func(p Page) bool { return p.ID == closedID })
```

- `Push(v)` 会清除当前位置之后的前进栈（与浏览器历史一致）；`Replace(v)` 只替换当前项并保留前后栈；`Back()`、`Forward()`、`Go()`、`GoTo()` 在边界或未移动时返回 `false` 且不改动状态。
- 返回按钮使用 `IconChevronBackward` 或 `IconArrowBackward`（前进按钮使用 `IconChevronForward` 或 `IconArrowForward`），在 RTL 界面下图标会自动镜像；按钮文本为空时务必设置 `.Label("Back")` 供无障碍与 Agent 识别。
- macOS 不使用 `alt-left` / `alt-right`，因为 Option+方向键在 macOS 文本框里是按词移动光标，焦点在输入框时会被编辑键消费。
- 鼠标侧键（后退/前进键）、Android 返回手势、iOS 侧滑返回与 Web 浏览器历史同步将在后续平台层接入同一动作路径。

## 8. 焦点与键盘

`ui.Dialog`、`ui.Overlay(id)` 是模态的：显示期间指针和焦点限制在对话框内；快捷键、菜单、Agent invoke 只能触发
对话框里绑定（或在对话框内处理）的动作，对话框后面的内容不会被快捷键误操作。模态层出现时记下当时的焦点，
关闭后若那个元素还在、可聚焦，焦点回到它。

**浮层何时关闭**（`Anchored` 的 `OnDismiss`、`Popover`、下拉框、菜单；提示不受影响）：在浮层外按下指针、按 Esc（关最上层的），
以及**来自浮层外的非指针操作**——Agent 对浮层外元素的 activate / toggle / set_value / focus / context_menu、带浮层外
target 的 invoke、无障碍的 press、键盘 Enter/Space 激活浮层外的焦点元素、焦点（Tab、`cx.Focus`、Agent、无障碍）移到
浮层外——都与点击外部一样调用 `OnDismiss`。`Popover` 是对**焦点移动**的例外：Tab、`cx.Focus`、Agent 和无障碍把焦点移到弹层外时不会关闭 `Popover`（但浮层外的激活和改值操作仍与点击外部一致地关闭 `Popover`）。指针按在触发元素上时关闭浮层，主键按下只吞掉本次激活，焦点与选区照常处理；点在弹层外部关闭时焦点跟随这次按下。
在应用浮层上声明 `Trigger` 后，键盘、Agent 和无障碍激活该元素也只关闭浮层。对焦点移动等其他非指针操作，触发元素及子孙算作浮层内部。
没有触发元素时，非指针操作把声明浮层的元素及子孙算作内部，因此焦点留在输入框时它的补全列表不会关。`cx.Focus` 到下一帧才出现的元素，
以及不带 target 的 invoke 和快捷键，保持浮层的打开状态。同一帧内 `OnDismiss` 最多调用一次。

Tab / Shift-Tab 按树顺序移动焦点（`RadioGroup` 只停在选中项，组内用方向键）；非模态 `Popover` 有触发元素时按内部顺序接在触发元素子树之后，无触发元素时按声明位置接入，Tab / Shift-Tab 穿出不会关闭弹层；设 `FocusOnOpen(true)` 只在打开时把焦点移入第一个可聚焦项（无子孙可聚焦时聚焦弹层容器），`Esc` 或程序关闭时若焦点仍在弹层内则优先归还给可聚焦的触发元素（否则尝试恢复打开前焦点），焦点已在外部时保留；需要模态焦点循环时使用 `Dialog`。Enter / Space 激活焦点按钮或复选框；Escape 取消焦点。
键盘方式移动的焦点（Tab、`cx.Focus`、Agent 和辅助功能的 focus）会把元素自动滚到可见；鼠标点击获得焦点不滚动。
按键顺序：焦点元素及其祖先的 `OnKeyDown`（由内向外）→ 应用的快捷键（`BindKeys`、菜单）→ 默认行为
（Tab、Enter/Space 激活、Escape、单选组方向键、滚动键）。对话框显示时，按键和滚轮都不会到达对话框后面的内容。
文本框获得焦点时，编辑键（字符、方向键、Enter 提交、mod-a/c/x/v/z 等）由文本框处理，不会到达快捷键；
单行文本框没有 `OnSubmit`、`Action` 时，Enter 交给祖先的 `OnKeyDown`（同 HTML 表单的隐式提交，`Dialog` 借此确认）；
Escape 例外：它先经过快捷键和祖先的 `OnKeyDown`（例如对话框在 `Overlay` 上处理 Escape 关闭自己），
都没处理才取消焦点。
`.OnKeyDown(func(cx *ui.Cx, e ui.KeyEvent) bool {…})` 处理按键（焦点在该元素或其子孙时）。

**输入跳转**（`Select`、菜单、设了 `Typeahead` 的 `List`、有 `OnSelect` 的 `Table`）：焦点在控件上时输入字母，跳到下一个
以已输入字母开头的项（忽略大小写和开头空白）。一秒内连续输入的字母组成一个前缀；重复同一个字母则在以它开头的项之间
循环；没有匹配时不动。空格不开始前缀（照常激活或打开），但可以接在前缀里。只有不带 Ctrl/Cmd/Alt 的可打印字符参与。
`Select` 和列表跳转即选中（同 ↑/↓），菜单只移动高亮。列表的文字来自 `Typeahead` 函数而不是行元素，因为视口外的行
没有构建。

### 在代码里聚焦、滚动：用 `ui.Ref`

程序性地聚焦或滚动某个元素时，**用 Ref，不要拼完整 ID**。完整 ID 是所有带 ID 祖先的路径，外面多包一层
（比如把内容放进 `Split("main", …)` 的 `content` 面板）或者把一块界面挪到别的视图，`"app/work/query"` 就可能变成 `"app/main/content/work/query"`，
所有拼出来的字符串一起失效；Ref 跟着元素走。

```go
type Search struct {
	query string
	field ui.Ref // 零值可用；放在视图（指针）或模型里
	lines ui.Ref
}

// Render 里挂上（每种元素都有 .Ref；元素仍然要有 ID）：
ui.TextField("query", s.query).OnChange(func(cx *ui.Cx, v string) { s.query = v }).Ref(&s.field)
ui.List("lines", model, row).RowHeight(22).Grow(1).Ref(&s.lines)

// 任何处理器里（同一窗口的任何视图都行）：
s.field.Focus(cx) // 等价于 cx.Focus(完整 ID)
s.lines.ScrollToIndex(cx, i, ui.ScrollOptions{}) // 列表滚到第 i 行
s.field.ScrollIntoView(cx, ui.ScrollOptions{})   // 滚到可见
s.lines.ScrollTo(cx, float32(math.Inf(1)), ui.ScrollOptions{Smooth: true})
```

- 请求在下一帧生效，所以元素可以是同一个处理器里刚加上的（打开对话框并聚焦里面的输入框）；下一帧里没有挂这个
  Ref 的元素（被删了、没渲染、写在别的窗口里）或者它不能获得焦点，就报告给 `OnError`，和 `cx.Focus` 一样。
- `r.ID()` 返回已显示的帧里元素的完整 ID（没有就是 `""`），测试里 `w.Click(v.save.ID())`、`w.Focus(v.field.ID())`。
- 一个 Ref 在一帧里只能挂在一个元素上，挂两次是构建错误（和重复 ID 一样）。`List` 的行函数里只给一行挂
  （例如正在编辑的那一行：`if it.ID == v.editing { field.Ref(&v.editField) }`），其他行用列表自己的 Ref
  `ScrollToIndex`。很多同类元素（看板的每张卡片）可以用 `map[int]*ui.Ref`（见 `examples/kanban`）。
- 表格的 Ref 指向它的行列表（`<表格>/rows`）：能获得焦点、能 `ScrollToIndex` 的就是它。
- 不要复制已经挂上的 Ref（`go vet` 会报告）：挂和用都写同一个字段。

字符串 ID 仍然有用：它是元素状态（滚动位置、文本框编辑状态）的键，也是语义树、Agent（`act` 的 target）、
无障碍和测试定位元素的方式（`w.Click("todo/items/1/done")`），这些地方继续写完整 ID。`cx.Focus(id)`、
`cx.ScrollIntoView(id, opts)`、`cx.ScrollToIndex(listID, i, opts)`、`cx.ScrollTo(id, y, opts)` 和 `cx.ID(path)`（视图内的相对路径）
照常可用，ID 写错会在下一帧报告并提示同名的完整路径。

#### 平滑滚动

`Cx` 和 `Ref` 的三个滚动入口均接收必填的 `ui.ScrollOptions`。零值在下一帧即时定位，`Smooth: true` 按距离使用当前主题的时序。
开启减少动态效果时，两种减少档都在下一次可提交的帧中到位。没有手动时钟的无头窗口同样即时定位。

```go
s.lines.ScrollToIndex(cx, i, ui.ScrollOptions{
	Smooth: true,
	OnSettled: func(cx *ui.Cx) { s.status = "Reached row" },
})
```

`OnSettled` 在到位帧提交后于 UI 线程异步调用一次。滚轮、触控板、滚动条或键盘接管时，从最后呈现的偏移继续；被替换、打断或失效的请求不触发完成回调。
`ScrollIntoView` 揭示嵌套滚动容器中的目标，所有涉及的容器都到位后才调用完成回调。`ScrollToIndex` 跟踪目标行的 key，可能在测到真实行高后追加短修正。
`ScrollTo` 也可以定位 `TextArea` 和 `Editor` 的文字视口；同一帧里先于它的插入点跟随会被它覆盖。
滚动经过的每个已呈现位置都更新命中、焦点及 Agent 和无障碍 bounds。

`OnScroll` 每个容器每个提交帧最多触发一次，首次出现及偏移、范围或视口变化都会通知。默认 `StickToBottom` 在平滑请求推进时交由请求控制偏移，
目标为底边时追随增长的范围，到位后继续贴底。滚离底部后，滚回底部即可恢复跟尾。

#### 滚动条

自绘滚动条覆盖在视口内，显隐切换不影响布局。默认跟随 macOS、Windows、Linux X11 和原生 Wayland 的系统显示偏好。Wayland 从设置门户读取 GNOME 的布尔键 `overlay-scrolling`，并在运行时更新。
Windows 读取不到设置时自动隐藏。Linux 缺少有效设置时，以及 Web、默认无头窗口等无法取得偏好的场景，始终显示有溢出的轴。

自动隐藏时，首次溢出、实际滚动或指针进入 10 逻辑像素宽的轨道都会显示相应的轴。悬停和拖动保持显示，空闲 800 ms 后淡出。
滑块完全隐藏时点击穿透。macOS 的减少动态效果保留淡入淡出，使用即时档的平台在同样的空闲时间后直接隐藏。
滚动范围、键盘、Agent 和无障碍操作沿用容器本身的行为。

用 `ScrollbarVisibility` 同时设置两轴，或用 `ScrollbarVisibilityX` 和 `ScrollbarVisibilityY` 分别设置横轴和纵轴。设置只作用于当前容器，状态样式可以单独覆盖一轴。

```go
ui.Div().ID("viewport").OverflowScroll().
	ScrollbarVisibilityX(ui.ScrollbarVisibilityHidden).
	ScrollbarVisibilityY(ui.ScrollbarVisibilityAutomatic)
```

- `ScrollbarVisibilityAutomatic` 默认跟随系统。
- `ScrollbarVisibilityHidden` 优先于系统偏好，隐藏滑块与轨道。指针用户会失去拖动滑块的入口，内容需要提供另一种容易发现的滚动方式，例如上一页、下一页按钮。
- `ScrollbarVisibilityVisible` 在有溢出时强制常显，会压过用户的系统偏好，只在需要常驻位置提示时使用。

在事件处理器里调用 `cx.FlashScrollbars(id)`（传完整 ID）或 `ref.FlashScrollbars(cx)`，可以在下一帧提示内容可滚动。
有溢出且按系统偏好自动隐藏的轴会短暂显现，空闲 800 ms 后按当前减少动态效果设置隐藏。`Table` 的表格 ID、rows ID 和 Ref 都会同时请求两轴闪现。
`Tabs` 默认隐藏横向滚动条，可用 `ScrollbarVisibilityX(ui.ScrollbarVisibilityAutomatic)` 恢复跟随系统。
`TextArea` 和 `Editor` 只有纵向滚动条，可用 `ScrollbarVisibilityY` 设置显隐，并可用 `FlashScrollbars` 提示可滚动。

## 9. 测试（无头窗口）

```go
w := ui.NewHeadless(&Counter{}, ui.HeadlessOptions{Width: 360, Height: 240})
defer w.Close()
w.Click("inc")                    // 走真实命中测试；被遮挡或不可见会返回错误
w.Type("Buy milk"); w.Press("enter"); w.Press("mod-a")
n := w.Find("todo/items/1/done")  // 语义节点：Role、Label、Value、Checked、Disabled…
w.DoubleClick(id); w.RightClick(id); w.Clipboard()
w.HoverAt(x, y); w.LeaveWindow()   // 不按键移动指针（悬停样式、OnPointerMove）；移出窗口
w.Drag(x0, y0, x1, y1)            // 按下、分几步移动、松开
w.PressAt(x, y); w.MoveAt(x, y); w.ReleaseAt(x, y) // 分步拖动（例如中途 w.Press("escape")）
w.ClickWith(id, ui.ModCmd)        // 按住修饰键点击；处理器里 cx.Modifiers() 读到
img, err := w.Screenshot()        // 离屏 GPU 渲染（需要 wgpu-native 和 GPU/软件渲染器）
c := w.Agent()                    // 进程内 Agent v2 客户端
err = w.Dispatch(Search.With("q")) // 像快捷键一样从焦点元素分发动作，返回处理器的 error
```

`HeadlessOptions{ManualClock: true}` + `w.Advance(d)` 可测试动画中间帧。

标题栏布局测试可以用 `HeadlessOptions` 模拟区域。

```go
w := ui.NewHeadless(&Workspace{}, ui.HeadlessOptions{
	Width: 800, Height: 520,
	TitleBar:     ui.TitleBarOverlay,
	TitleBarArea: ui.TitleBarArea{Height: 40, LeftInset: 80},
})
defer w.Close()
```

- `TitleBar` 选择标准或 Overlay 标题栏。设置 `TitleBarOverlay` 后，视图里的 `cx.TitleBarArea()` 原样返回 `TitleBarArea`。
- `PlaceWindowControls` 对应同名开窗选项。测试应用放置模式时可设为 `true`，然后按需要填写平台仍占用的 insets。无头窗口没有原生按钮。
- 将 `TitleBarArea` 留为零值可测试 Overlay 降级。

**检查 `w.Errors()`**：构建或绘制出错（例如图表选项无效）时帧被丢弃、旧帧保留；如果第一帧就出错，窗口是空白的，
`Find` 什么都找不到，测试只会看到“no element”。打开窗口后和每步操作后都检查 `w.Errors()`，就能直接看到原因。

`Click`、`Press`、`Type` 会等到帧处理完，但不等 `Handle.Go` 的后台任务；要看到后台结果就调用 `w.Settle()`。
Handle 绑定在窗口上：窗口关闭后，它的 `Update`/`Go` 结果会被丢弃——需要比窗口活得久的数据，先在 goroutine
里写进你自己的（加锁的）模型，再用 `Update` 通知界面。

后台任务用 `cx.Handle().Go(func() func(cx *ui.Cx) {…})`：函数在新 goroutine 里运行，返回的更新函数回到
UI 线程执行。这类任务没完成时窗口算“忙”：`w.Settle()` 和 Agent 的 `wait {idle: true}` 会等它，测试不用
自己加钩子；Agent 的 `wait {stable: true}` 不等它，`observe` 用 `busy`/`tasks` 报告它。（`Handle.Update` 只是投递，不计入。）NewHeadless 返回前也会等首次渲染启动的任务。

会被新操作取代的后台工作（搜索、按条件加载、翻页）用 `cx.Task(key, func(ctx context.Context) func(cx *ui.Cx) {…})`：
同一个视图里用同一个 key 再启动时，上一个任务的 `ctx` 被取消、它的更新函数不会执行，只有最新的结果落到界面上；
`cx.CancelTask(key)` 手动取消，`cx.TaskRunning(key)` 查询；窗口关闭、视图离开窗口时任务也会取消。把 `ctx`
传给 HTTP 请求、数据库查询，取消时 I/O 也会停；被取消的任务立刻不再算“忙”，`Settle` 和 `wait idle` 不会等它。
不需要取消的一次性工作仍用 `Handle.Go`。

- 菜单和全局快捷键：把 `main` 里传给 `ui.Run` 的 setup 写成函数，测试里 `w.Run(setup)` 复用。
- 语义树里只出现有 ID 或 role 的元素（以及文字、图片、控件）；没有 ID 也没有 role 的包装 Div 会被“压平”，
  它的子节点直接挂到上一级。
- 多窗口：`OpenWindow` 返回 `*ui.Window`（`Activate()` 把已打开的窗口提到前面，`Close()`、`SetTitle`）；
  `WindowOptions.OnClosed` 在窗口关闭后调用（任何原因）。应用用 `cx.App().OpenWindow(…)` 打开的窗口，测试里用 `w.Windows()` 取到（共享同一个应用和
  UI 线程，`ws[1].Click(…)`、`ws[1].Title()`）。几个窗口显示同一份数据时，改完调用 `cx.NotifyView(v)`，
  它会在所有显示 v 的窗口里重新渲染。`w.Window()` 取到窗口句柄，`w.Active()` 查看 `Activate` 的结果。
- 滚动位置按元素 ID 保存：同一个滚动容器换了内容（切换会话）时位置不变；想各自记住就把 ID 带上内容的
  key（`"messages-"+id`），想回到底部就 `cx.ScrollTo(id, float32(math.Inf(1)), ui.ScrollOptions{})`。
- 关闭确认：`WindowOptions{OnCloseRequest: func(cx *ui.Cx) bool {…}}` 返回 false 不关闭（例如先弹出
  “是否保存”对话框，确认后 `cx.Window().Close()`）；测试里用 `HeadlessOptions.OnCloseRequest` 和
  `w.RequestClose()`。
- ID 写错时错误信息会提示同名的完整路径（`did you mean "budget/summary/total"?`）。
- 下拉框：`w.Click("form/category")` 打开，选项 ID 是 `form/category/options/opt<N>`；
  Agent 直接 `set_value` 选项文字（语义节点的 `Options` 列出所有选项）。

### 诊断构建的剖析

用 `go build -tags ambi_metrics` 构建应用，运行时把 `AMBI_PROFILE` 设为输出目录。每个进程使用一个子目录。
正常退出时，`run.txt` 记录从进程创建到第一个窗口第一次成功提交的 `startup_ms`，以及以剖析开始为界的
`startup_before_profile_ms`、`startup_after_profile_ms`；经由 `ui.Run` 启动时会同时写出四段归因与时间线明细键
（`startup_pre_go_ms` 含 `startup_pre_ui_init_ms` 与 `startup_ui_init_to_run_ms`、`startup_single_instance_ms`、
`startup_platform_ms`、`startup_fonts_ms`、`startup_app_ms`、`startup_platform_run_ms`、`startup_setup_ms`、
`startup_window_ms`、`startup_first_frame_wait_ms`、`startup_first_frame_ms` 与首帧 `startup_first_frame_{ui,build,layout,paint,acquire,render}_ms`）。
所有字段的单位均为毫秒，OS 进程创建时间当前支持 macOS、Linux、Windows（缺少 OS 创建时间时自动降级保留进程内分段）。
`go run ./internal/cmd/profile-summary <运行子目录>` 输出四段归因汇总、时间线顺序表、求和校验及其他采样信息。

### 布局调试框线叠加

在支持进程环境变量的平台（桌面端 macOS/Linux/Windows 及 iOS Xcode Scheme）上，默认构建均支持通过 `AMBI_DEBUG_LAYOUT` 环境变量（不区分大小写、自动去除首尾空白）在窗口画面顶层叠加布局调试框线，无需重新编译，也不影响布局尺寸、命中测试、语义树与空闲 0 帧行为：

| 取值 | 效果 |
| --- | --- |
| 未设置 / `""` / `0` / `off` | 关闭（默认，不增加任何场景图元） |
| `1` | 默认推荐组合：`bounds,clip,zero` |
| `all` / `box` | 完整盒调试组合：`bounds,clip,zero,padding` |
| `bounds` | 1 物理像素内边框：容器（`Div`）青色、叶子节点（`Text`/`Image`/`Icon`/`TextField`/`WebView`）洋红、浮层根琥珀黄；自动跳过与父框重合、无内边距且非裁剪/滚动的匿名 `Div` 包装容器，并对控件内部 `presentational` 子树降淡显示 |
| `clip` | 滚动容器与 `OverflowHidden` 裁剪容器的橙色视口框 |
| `zero` | 未隐藏但宽或高为 `0` 的节点红色坍缩警示（双 0 为 `4×4` 物理像素红点，单维为 `0` 为 `2 px` 红条） |
| `padding` | `paddingBox` 与 `contentBox` 之间的四边浅绿半透明填充带 |

原子标志可用逗号自由组合（例如 `AMBI_DEBUG_LAYOUT=bounds,padding go run ./examples/gallery`）。遇到未知或非法值时关闭叠加，并通过 `app.OnError`（默认 stderr）去重告警一次（列出有效取值），不阻断窗口启动。实窗、`Headless.Screenshot()` 与 Agent 截图自动共享同一叠加结果；`.Private()` 元素仅绘制自身外框且不向子树递归，确保脱敏截图不泄露私有子元素结构。

## 10. Agent

以 `AMBI_AGENT=stdio`（或 `AMBI_AGENT=unix:/tmp/app.sock`，可随时附着；macOS、Linux 及遵循目录 DACL 规则的 Windows `AF_UNIX` 均支持）启动任意 ambi 应用，
即可通过 JSON Lines 驱动它；命令行：`go run ./cmd/ambi-agent -socket /tmp/app.sock tree`（或 `windows` 查询窗口列表）。
Agent 协议 v2 流程：先发 `hello` 完成握手并按授予能力获取当前应用活跃 `actions` → 用 `windows` 在运行期查询窗口与 `tray_panel` → `observe` 取语义树和修订号 → `act`（activate / focus /
set_value / toggle / scroll_to / context_menu / select / deselect / expand / collapse）或 `invoke`（具名动作；带参数动作 `ActionOf` 必须传合法 `arg`）→ `wait` → `screenshot`。
隐藏窗口（含收起后的 `tray_panel`）允许 `observe` 和 `screenshot`，其上的 `act` 与 `invoke` 均受 `App.SetAgentHiddenWindowCapability`（默认 `read`）限制。
`focus` 需要 `interact`。可导航的 List、Table、Tree 行可以直接作为目标，Table 的普通单元格将焦点转给所在行。
移动效果和无修饰键的方向键一致，配置选择时选中目标行。GridView 的格保留独立的焦点和选择。
`activate`/`toggle` 需要的能力取自元素绑定的动作；`set_value` 总是需要 `mutate`。列表行的 `select`（多选列表还有
`deselect`）和树项的 `expand`/`collapse` 只要 `interact`，已经是目标状态时什么也不做；其他带 `expanded` 的节点（菜单按钮等）
的 `expand`/`collapse` 等于状态不同时 activate。只读会话（`interact`）
想改筛选条件，就由应用提供一个 `ui.Interact` 级别的具名动作（例如 `files.filter`）供 `invoke`。
`observe` 的 `max_depth: 1` 返回根及其子节点。
慢的后台加载（几十秒的查询）期间应用照常出帧：`wait {stable: true}` 只等界面稳定、立即返回，`observe` 的
`busy: true` / `tasks` 说明加载还没结束；要拿到加载结果就 `wait {idle: true}`（等后台任务结束，超时要设够长）。
命令行的 `tree`、`observe`、`act`、`screenshot` 默认只等界面稳定（`tree` 首行显示 `busy`），`-wait-tasks` 改为也等
后台任务，`wait` 命令总是等后台任务；`-timeout 60s` 调整等待上限。

敏感内容：`Secure()` 密码框对任何会话都不报告值，`set_value` 要 `sensitive` 能力（只给明确信任、需要代填
密码的 Agent；应用用 `app.SetAgentCapability(ui.Sensitive)` 放开上限）。`.Private()` 元素及其子树（包括它弹出
的下拉框、提示等锚定浮层）对低于 `sensitive` 的会话：`observe` 去掉标签、值和选项（`private: true`，角色、ID、
边界、状态和动作保留，照样能导航、点击），`screenshot` 把元素范围涂成不透明色块；`sensitive` 会话看到全部。
放在别处的浮层（根上自己画的浮层、`Overlay`、通知）要自己加 `.Private()`（`ContextMenu` / `Menu` 的菜单继承打开它的元素）；处理器返回的 error 会原样给 Agent，
不要把密钥写进错误信息。
示例见 `e2e/e2e_test.go` 和 `examples/todo/todo_test.go`。

## 11. 常见错误

| 现象 | 原因 / 做法 |
| --- | --- |
| `interactive element needs an ID` | 给有 OnClick/Action/OnDrag/OnPointerMove/OnWheel/OnSizeChange/OnVisibilityChange 等处理器的 Div 加 `.ID()` |
| `scroll container needs an ID` | 滚动容器要 ID（保存滚动位置） |
| `duplicate element ID` | 同一作用域下 ID 重复；列表里用行 key 作用域，不要拼全局 ID |
| 列表把下面的元素挤没了 | 给列表 `.Grow(1)`（自动 basis 0），或固定 `.Height()` |
| 一行里文字把按钮挤小 | 文字 `.Truncate().Grow(1)`，按钮默认不收缩 |
| 点击按钮后输入框失去焦点 | 正常行为；在处理器里 `v.field.Focus(cx)`（Ref）放回去 |
| 包了一层容器后 `cx.Focus("…")` 报 `no element` | 完整 ID 随祖先变化；改用 `ui.Ref`（第 8 节） |
| `Ref attached to two elements` | 一个 Ref 只挂一个元素；List 行里只给一行挂，或者每个元素一个 Ref |
| 修改了状态但界面没变 | 在事件之外改的：调用 `cx.Notify()` 或用 `Handle.Update`；用 `AMBI_VERIFY_NOTIFY=1` 运行找出漏掉的视图（第 2 节） |
| `chart "id": Curve has no effect: no Lines or Areas layer` | 图表级样式选项没有图层用到：去掉它，或加上对应图层（第 6 节“图表”） |
| 窗口空白 / 测试里 `Find` 找不到任何元素 | 第一帧有帧错误（例如无效的图表选项），旧帧为空：看 `w.Errors()` 或终端输出 |
| 布局溢出、裁剪异常或元素坍缩为 `0 px` | 用 `AMBI_DEBUG_LAYOUT=1`（需要看内边距时用 `AMBI_DEBUG_LAYOUT=all`）运行，叠加查看容器、叶子、视口裁剪框与零尺寸警示（第 9 节） |

<a id="gpu-troubleshooting"></a>

### GPU 排障

ambi 在首次打开窗口（或托盘弹出面板）时惰性初始化 GPU。GPU 启动失败或运行中反复丢失无法恢复时，框架会先将 `*ui.GPUError` 发送到 `app.OnError`（默认写 stderr），在桌面环境下按策略弹出不依赖 GPU 的原生错误框，随后关闭全部窗口并让 `ui.Run` 返回该 `*ui.GPUError`（而非保留空白窗口退出码 0）。

**按阶段处理错误与控制弹框**

`*ui.GPUError` 实现 `Unwrap()` 与 `errors.Is(err, ui.ErrNoRenderer)`，并通过 `Stage` 字段区分五个阶段：

| 常量 | 含义 | 常见处理 |
| --- | --- | --- |
| `ui.GPUStageLibrary` | 未找到或无法加载匹配版本的 `wgpu-native` 动态库（或创建实例失败） | 运行 `go run ./cmd/ambi-dependencies install -components wgpu` 或设置 `AMBI_WGPU_LIB` |
| `ui.GPUStageAdapter` | 当前后端下没有可用 GPU 适配器，或全部候选均不满足筛选/表面能力 | 检查显卡驱动、Vulkan ICD（`vulkaninfo --summary`）、`AMBI_GPU_ADAPTER` 或安装软件驱动（Mesa lavapipe / Windows WARP） |
| `ui.GPUStageDevice` | 已找到适配器，但创建逻辑设备、队列或着色器管线失败 | 更新显卡驱动；用 `AMBI_GPU_INFO=1` 与 `AMBI_GPU_LOG=warn` 采集详情，或尝试 `AMBI_GPU_ADAPTER=software` |
| `ui.GPUStageSurface` | 窗口原生表面创建、配置或呈现失败 | 检查显示服务器/合成器配置，Linux 可对照 `AMBI_WINDOW_BACKEND=x11` / `wayland` |
| `ui.GPUStageDeviceLost` | 运行中 GPU 设备丢失且有界恢复（含软件兜底）仍无法恢复 | 见下方恢复策略与驱动排查 |

```go
if err := ui.Run(ui.AppOptions{}, func(app *ui.App) {
	// 无头服务、自定义启动器或集成测试可关闭原生启动错误框：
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

- 桌面环境下默认在有可见窗口时弹出原生错误框（macOS `NSAlert`、Windows `MessageBoxW`、Linux 探测 `kdialog`/`zenity` 并在 60 s 超时或缺失工具时回退 stderr）；无头测试（`ui.NewHeadless`）、`go test` 进程、启用 `AMBI_AGENT` 无人值守模式、仅打开 `Hidden: true` 后台窗、`app.SetGPUErrorDialog(false)` 或设置环境变量 `AMBI_GPU_ERROR_DIALOG=0` 时不弹框。

**诊断与选择环境变量**

| 环境变量 | 取值与效果 |
| --- | --- |
| `AMBI_GPU_INFO=1` | 向 `stderr` 输出版本 1 结构化诊断报告（窗口后端、已选适配器、表面格式/呈现模式、候选列表及跳过/失败原因、`AMBI_*` 环境变量与错误阶段），提交问题报告时请附带此输出 |
| `AMBI_GPU_LOG` | `error`、`warn`、`info`、`debug`、`trace`：开启并转发 `wgpu-native` 底层日志到 `stderr`（默认关闭，不注册回调） |
| `AMBI_GPU_ADAPTER` | `auto`（默认，低功耗硬件优先 → 虚拟 GPU → 软件兜底，最多尝试 4 个候选）、`hardware`（仅硬件/虚拟 GPU，禁止软件适配器）、`software`（仅 WARP / lavapipe 软件适配器）、`0x<deviceID>`、`0x<vendorID>:0x<deviceID>` 或适配器名称子串（不区分大小写） |
| `AMBI_WGPU_LIB` | 指定 `wgpu-native` 动态库的唯一路径 |
| `AMBI_GPU_ERROR_DIALOG=0` | 外部禁用原生启动/致命 GPU 错误消息框（适合 CI、远程脚本与自动化测试） |

- 正常启动时框架会输出一条 `slog.Info("ambi GPU adapter", ...)` 摘要日志（含名称、驱动、后端、适配器类型、`vendorID`/`deviceID`、`wgpuVersion`、`maxTextureDimension2D` 及 Wayland 驱动信息）；选中软件适配器时额外输出 `slog.Warn("ambi GPU using software adapter", ...)`。
- **运行期恢复策略**：设备仍健康时的单窗表面错误按 `100 / 250 / 500 / 1000 ms` 退避重建表面最多 4 次，首帧呈现成功后归零；若同上下文内不可安全释放的 `abandoned` 表面超过上限（8）或 4 次窗口重建耗尽，自动升级为全进程设备级重建。设备级恢复限制为 2 s 内最多 3 次且总恢复耗时不超过 10 s，先优先硬件重试；`auto` 模式下预算耗尽且尚未使用软件适配器时会再尝试 1 次软件兜底，仍失败则报 `ui.GPUStageDeviceLost`、按策略提示并关闭所有窗口退出。
- **常见现象速查**：
  - **Linux 无硬件 Vulkan / 虚拟机黑屏或启动失败**：先执行 `AMBI_GPU_INFO=1 AMBI_GPU_LOG=warn ./app`；确认已安装 `libvulkan1` 与对应 Mesa/NVIDIA ICD（无物理 GPU 时可安装 `mesa-vulkan-drivers` 提供 lavapipe），并用 `AMBI_GPU_ADAPTER=software` 或 `AMBI_WINDOW_BACKEND=x11` 对照验证。
  - **macOS 沙盒或无 Metal 权限**：应用沙盒阻断 IOKit/Metal 访问时 `wgpu` 会返回 `GPUStageAdapter`（`no Metal adapters found`），需在宿主权限配置中允许 Metal 设备访问。
  - **发布验收与故障注入**：默认构建不包含任何故障注入代码。使用 `-tags ambi_gpufault` 编译测试产物后，可通过 `AMBI_GPU_FAULT=<stage>[:<count>]` 逐阶段注入受控失败（支持 `instance`、`adapter`、`device`、`surface`、`present`、`lost`，例如 `AMBI_GPU_FAULT=lost:4` 验证设备丢失走到最终退出）。

## 12. 系统外观与打包

### 跟随系统浅色 / 深色

应用提供“跟随系统 / 浅色 / 深色”选项时，同时调用 `SetTheme` 和 `SetWindowAppearance`。
`SetTheme` 更换 ambi 内容配色，`SetWindowAppearance` 改变受支持的原生窗口外观。用同一个选项驱动两个入口：

```go
ui.Run(ui.AppOptions{}, func(app *ui.App) {
	// 未调 app.SetTheme(custom) 时默认自动跟随 ThemeForPreferences(app.SystemPreferences())。
	// 若需锁定深浅色但保留系统强调色与高对比度，可在 SetTheme 与 OnSystemPreferencesChange 中派生：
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
			app.SetTheme(nil) // 恢复默认自动跟随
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

- `app.SystemPreferences()` 返回规范化后的系统偏好快照（深浅外观、系统强调色、减少动态效果/透明度、高对比度/强制颜色、粗体、`TextScale`、双击间隔、拖动阈值、光标闪烁间隔、全键盘控制与读屏活跃态）；视图和 `Derived`/`BackgroundFrom` 可通过 `cx.Appearance()` / `cx.TextScale()` 等按字段方法或 `app.PreferenceSources()`（`ReadSource[T]`）细粒度订阅。回调在 UI 线程运行。
  原生窗口默认也跟随系统，应用级的 `WindowAppearanceDefault` 与 `WindowAppearanceSystem` 等效。
- macOS 的窗口、红黄绿按钮和新打开的文件面板使用所选外观，菜单栏和托盘菜单仍跟随系统。WKWebView 继承窗口外观，
  网页可通过 `prefers-color-scheme` 使用对应配色。开启“增强对比度”时，固定浅色或深色下这些原生部件用普通变体，
  深浅仍与所选外观一致；跟随系统时由 AppKit 显示高对比度样式。Windows 的标准标题栏使用所选外观。
  Linux 的自绘窗口控件使用内容配色，由窗口管理器或合成器绘制的装饰沿用桌面外观。
- macOS 读 `NSApp.effectiveAppearance`、强调色与 `NSWorkspace` 辅助功能开关；Linux X11 优先读 XDG Settings 门户并在缺项时按字段回退至 XSETTINGS（`Net/ThemeName`、`Xft/DPI` 与 `Gdk/WindowScalingFactor` 等）；原生 Wayland 通过 XDG Settings 门户接收偏好变更（减动效映射无位移过渡）。
- 无头测试默认浅色、无强调色、`TextScale = 1.0`；`h.SetSystemPreferences(ui.SystemPreferences{Appearance: ui.AppearanceDark, ...})` 模拟切换并调用回调。

### 系统语言与区域

`app.SystemLocale()` 返回 `ui.Locale`。`Languages` 是按偏好排列的语言列表，用来选翻译。`RegionalFormat`
是格式化日期、时间和数字的区域，例如 `en-GB`。界面语言和区域格式可分别设置。
日期控件用框架内置的 CLDR 子集，应用自己的翻译查找和格式化可用 Go 生态的库。

```go
ui.Run(ui.AppOptions{}, func(app *ui.App) {
	tr := pickTranslation(app.SystemLocale().Languages) // 应用自己的翻译表
	app.OnSystemLocaleChange(func(l ui.Locale) { tr = pickTranslation(l.Languages) })
	app.OpenWindow(…) // Render 里按 cx.App().SystemLocale().RegionalFormat 格式化
})
```

- 标签规范为 `语言[-文字][-地区]`（`zh-Hans-CN`、`en-US`），取不到时 `Languages` 为空、`RegionalFormat` 为 `""`。
  文字子标签按系统原样保留，同一个中文设置可能是 `zh-Hans-CN` 和 `zh-CN`；比较时用 `golang.org/x/text/language` 匹配，
  不要直接比较字符串。
  返回的是副本，可以保存和修改。
- 回调只在值变化时调用，在 UI 线程运行；之后所有窗口重新渲染，所以在 `Render` 里读 `SystemLocale` 的视图不用回调也会更新。
  回调里不会自动调用 `SetLang`；按系统语言切换界面文字的应用，在回调里自己调用 `SetLang`。
- 来源：
  - macOS：首选语言和“地区”设置（`AppleLocale`），改“地区”或首选语言顺序时都通知；区域格式的语言部分跟随第一首选语言；
  - Windows：显示语言和“区域格式”，改区域设置时通知（改显示语言要重新登录才生效）；
  - Linux：语言与区域格式在启动时从环境变量读取。区域格式取 `LC_ALL`、`LC_TIME`、`LC_NUMERIC`、`LANG` 中第一个非空的。
    GNOME 的首日和时制经 portal 通知，X11 和 Wayland 均支持。
- `FirstWeekday`、`HourCycle` 是系统单项设置，变化时也会触发回调。`ResolvedFirstWeekday()` 与 `ResolvedHourCycle()`
  先用单项设置，缺省时按 `RegionalFormat` 查 CLDR。例如 `ui.Locale{RegionalFormat: "de-DE"}` 解析为周一、24 小时制。
- 无头测试默认语言与区域格式都是 `en-US`，解析为周日、12 小时制。`w.SetSystemLocale(ui.Locale{…})` 模拟切换并调用回调。
- 覆盖框架内置文案（控件提示、日历/对话框/标题栏按钮、文本框右键菜单、Windows/Linux 快捷键键名及 macOS 默认菜单）：
  `s := ui.DefaultStrings()` 后按语言填写需要翻译的字段或函数字段，调用 `app.SetStrings(s)`；未填写或空字符串字段及缺失 `KeyNames` 自动回退英文默认值，`app.Strings()` 返回当前补全后的副本。
  `SetStrings` 支持运行中随时切换，会重绘全部窗口并同步更新原生菜单、托盘菜单快捷键标签与无障碍读屏名称（`App.KeystrokeLabel` 亦随当前 `Strings` 更新）。
  读屏与 Agent 看到的同样是覆盖后的文案，因此自动化或 Agent 定位控件时应使用元素 `ID`，避免依赖内置文本内容。

### 标题栏

开窗时指定 `TitleBar: ui.TitleBarOverlay`，macOS、Windows 和支持客户端装饰的 X11 窗口的内容会延伸进标题栏。
macOS 使用系统红黄绿按钮。Windows 的最小化、最大化和关闭按钮随窗口方向换边，LTR 在右端，RTL 在左端，每个按钮宽 46 逻辑像素。
Linux 客户端装饰使用 GNOME 式圆形按钮，桌面设置决定两组的控件，RTL 时按窗口方向交换物理端。固定大小的窗口省去最大化按钮。
`cx.TitleBarArea()` 返回共享区域的高度和两端应留出的宽度，单位为逻辑像素。`LeftInset` 和 `RightInset` 对应物理左右。
在 `Render` 中读取的视图会随区域变化重新渲染。Windows 的标准高度为 32 逻辑像素，`TitleBarHeightTall` 为 48。
X11 客户端装饰的标准高度为 47 逻辑像素，Tall 为 70。
`TitleBarCustomHeight > 0` 时优先使用自定义值，至少为平台标准高度。布局使用报告的实际高度。

**侧栏和标签栏保留平台默认按钮位置**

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

示例把侧栏放在窗口的逻辑开始端，并在顶部留出整条高度。用窗口方向把物理插入量换成逻辑边，RTL 时开始边取 `RightInset`，结束边取 `LeftInset`。
在侧栏顶部放文字时对该行用 `PaddingStart(startInset)`，折叠侧栏时由剩下的标题栏留出整个 `startInset`。
Linux 的按钮可能两端都有。默认布局要为两端插入量留出空间，应用放置布局则使用两端的控件元素。
条内空白默认可以拖动窗口。按钮、可选择文字等照常响应按下，标签列表的空白也能拖。
通过 `ui.Div().MovesWindow()` 可以把拖动区延伸到额外的工具栏或侧栏。macOS 和 Windows 的拖动区由系统处理双击。
Linux 客户端装饰按桌面设置处理标题栏点击。在 Windows 和支持窗口菜单的 Linux 桌面上，拖动区的右键默认打开系统窗口菜单。
应用可通过 `OnContextMenu` 或 `ContextMenu` 提供自己的菜单。

**让应用决定按钮位置**

开窗时同时设置 `TitleBar: ui.TitleBarOverlay` 和 `PlaceWindowControls: true`，在布局中各放一个控件元素。

```go
bar := cx.TitleBarArea()
content := ui.Div().LayoutDirection(cx.LayoutDirection()).Row().Grow(1).AlignItems(ui.Center).
	Child(ui.MenuBar(), v.tabs(cx), ui.Div().Grow(1))
header := ui.Div().LayoutDirection(ui.LayoutDirectionLeftToRight).Row().MinHeight(bar.Height).AlignItems(ui.Center).
	PaddingLeft(bar.LeftInset + 12).PaddingRight(bar.RightInset + 12).
	Child(ui.WindowControlsLeft(), content, ui.WindowControlsRight())
```

macOS 上原生按钮跟随占位元素，垂直方向留在标题栏范围内。控件通常在左端，RTL 时在右端，另一端零宽。
Windows 在 LTR 时由 `WindowControlsRight()` 绘制按钮，RTL 时由 `WindowControlsLeft()` 绘制，另一端为零宽。
应用应放入两个元素并保持它们的物理端。启用应用放置后，两端插入量都为零。
Windows 的两种 Overlay 布局都随系统版本使用 Windows 10 或 Windows 11 的图标和关闭悬停色。
校验模式会报告重复元素、缺少实际有控件的一端以及在未启用放置选项时使用元素的情况。
X11 需要窗口管理器支持 `_NET_WM_MOVERESIZE`，才能由 ambi 绘制 Overlay 装饰，否则降级为服务端装饰。
Wayland 的 Overlay 降级为 Standard，由合成器协商是否自绘。降级时 `TitleBarArea()` 返回零，两个控件元素为零宽，`MovesWindow()` 无效果。
macOS 全屏时同样报告零区域。Overlay 生效时，`cx.WindowSize().Height` 和 `WindowOptions.MinHeight` 都包含共享区域。

可以在这一行放 `ui.MenuBar()` 显示 `SetMenus` 的菜单。在共享区域内，菜单标题响应点击，标题之间和两侧的空白仍可拖动窗口。

`w.Minimize()` 与 `w.ToggleMaximize()` 同样适用于标准窗口。用 `w.Activate()` 从最小化恢复。
固定大小窗口可以最小化，最大化切换对它保持当前状态。`ToggleMaximize()` 在 macOS 上调用原生 Zoom。
隐藏、最小化以及 macOS 全屏状态下，两项操作保持当前状态。无头窗口采用配合式窗口管理：调用 `Minimize()`、`ToggleMaximize()`、`SetMaximized()` 或 `SetFullScreen()` 后会在下一次泵消息时生效并触发状态更新，测试也可用 `h.SetWindowState()` 与 `h.SetWindowActive()` 直接驱动状态与活跃态切换。

用 `go run ./examples/gallery` 打开 Gallery，在 **Title bar** 页可以分别试用两种布局。

### 窗口几何、状态与活跃态

- **尺寸上下限**：`WindowOptions` 除 `MinWidth` / `MinHeight` 外，还支持单轴或双轴的 `MaxWidth` / `MaxHeight`（`<= 0` 表示不限制；同轴出现 `Max < Min` 时有效上限自动抬高至 `Min`）。运行中可通过 `w.Size()` 读取当前逻辑尺寸，在 `ui.WindowStateNormal` 状态下调用 `w.SetSize(ui.Size{...})` 会按 `[Min, Max]` 夹取后调整窗口大小；最大化、全屏或最小化状态下忽略 `SetSize`。当前物理到逻辑缩放倍率可通过 `w.Scale()`（无依赖；不可用、无窗或已关闭时返回 `1`）或 `cx.WindowScale()`（为 `View`、`Component`、`Memo` 和 `Observed` 登记缩放依赖）查询。
- **互斥四态与切换**：`w.State()` 返回 `ui.WindowStateNormal`、`ui.WindowStateMaximized`、`ui.WindowStateFullScreen` 或 `ui.WindowStateMinimized`。可通过 `w.SetMaximized(bool)`、`w.SetFullScreen(bool)`、`w.Minimize()`、`w.ToggleMaximize()` 请求状态变化，`w.Activate()` 用于显示并从最小化恢复；在 `Render` 或组件 `Build` 中调用 `cx.WindowState()` 会自动登记细粒度状态依赖，亦可通过 `w.WindowStateSource()` 返回只读 `ui.ReadSource[ui.WindowState]`（内嵌 `ui.Source[ui.WindowState]`）接入 `ui.Derive` 或绘制期属性绑定，仅在状态变化时精确失效订阅者。
- **窗口活跃态**：`w.Active()` 与 `cx.WindowActive()` 返回窗口是否处于前台活跃态（在 `Render`/`Build` 中读取 `cx.WindowActive()` 会自动登记依赖；`w.WindowActiveSource()` 返回只读 `ui.ReadSource[bool]`（内嵌 `ui.Source[bool]`），接入 `ui.Derive` 与 `BackgroundFrom`/`TextColorFrom` 时仅外观配色变更可走 0 构建、0 布局只重画路径，静态窗口收到无消费者订阅的焦点事件时也不触发全窗重建）；`app.ActiveWindow()` 返回当前活跃的普通 `*ui.Window`，无活跃普通窗口或仅托盘面板获焦时返回 `nil`（`Window.Active()`、`Cx.WindowActive()` 与 `WindowActiveSource()` 均由运行时及四端 `FocusChanged` 回调提供支持）。`WindowOptions.OnActiveChange` 仅在活跃态实际变更时触发，并在回调后刷新受影响的视图。
- **几何快照与变化回调**：`w.Geometry()` 返回可比较、可序列化的 `ui.WindowGeometry`（实现 `encoding.TextMarshaler` / `encoding.TextUnmarshaler`，编码为单行 `v1 ...` 文本并自动剥离不持久化的 `WindowStateMinimized`），且窗口关闭后仍可读最后有效快照；重新开窗时传给 `WindowOptions.Geometry` 即可按最近可用尺寸与状态恢复。`WindowOptions.OnGeometryChange` 对同帧多次尺寸/状态/位置变更合并为一次回调，且纯移动窗口不失效普通视图。
- **无头测试支持**：`HeadlessOptions` 支持 `MinWidth` / `MinHeight` / `MaxWidth` / `MaxHeight` / `Geometry` / `OnGeometryChange` / `OnActiveChange`，配合 `h.SetWindowState(...)` 与 `h.SetWindowActive(...)` 可在无头下测试全套状态机、跳过依赖与绘制期 `Source[T]` 绑定。macOS、Windows 与 Linux（X11/Wayland）已支持窗口几何状态、最大尺寸约束、首显位置与多屏/DPI 夹取以及全桌面活跃态追踪。

### 隐藏窗口与退出

```go
ui.Run(ui.AppOptions{}, func(app *ui.App) {
	var main *ui.Window
	main = app.OpenWindow(ui.WindowOptions{Title: "Logs",
		OnCloseRequest: func(cx *ui.Cx) bool { cx.Window().Hide(); return false }, // 关闭 = 隐藏
	}, root)
	app.OnActivation(func(ev ui.ActivationEvent) { // 点 Dock 图标找回
		if ev.Kind == ui.ActivationReopen {
			main.Activate()
		}
	})
	app.OnQuitRequest(func() bool {              // Cmd-Q、Dock 退出、app.RequestQuit()
		main.Activate()
		v.confirmQuit = true // 弹出确认框，确认后 app.Quit()
		return false
	})
	app.OnQuit(func() { v.save() }) // 退出时（任何原因）执行一次
})
```

- `w.Hide()` 隐藏窗口但不关闭：视图、状态、后台任务都保留，照常出帧给 Agent，只是不画；`w.Activate()` 显示、取消最小化并置前；
  `w.Visible()` 查看；`WindowOptions.Hidden` 打开时就隐藏。macOS 全屏中的窗口先退出全屏再隐藏（直接隐藏会留下黑屏的全屏空间）。
- 默认最后一个窗口关闭时退出，隐藏的窗口也算打开。`app.SetQuitOnLastWindowClosed(false)` 让应用没有窗口也继续运行；
  macOS 惯例写 `app.SetQuitOnLastWindowClosed(runtime.GOOS != "darwin")`。这时要在 `OnActivation` 里响应 `ActivationReopen` 找回或新开窗口，否则点 Dock 图标
  没有反应。Linux 没有 Dock：隐藏或关掉所有窗口之后必须另有入口（下面的托盘），否则用户找不回窗口。
- `OnQuitRequest` 返回 false 不退出；`app.Quit()` 不询问。注销、关机不询问（不能阻塞注销）。
- `OnQuit` 在退出时执行一次（`Quit`、最后一个窗口关闭、macOS 注销/关机、Linux SIGTERM），这时窗口还在、事件循环已停：
  同步完成，越快越好。macOS 注销时 `ui.Run` 不返回，收尾不要写在 `ui.Run` 之后。需要异步保存（例如等 WebView 回传）的，
  在 `OnQuitRequest` 里做完再 `app.Quit()`。
- 没有窗口时，菜单项和 Agent `invoke` 照样分发到 `app.On` 注册的应用级动作，此时 `cx.Window()` 为 nil，窗口操作不起作用。
- Agent：`hello` 的窗口带 `hidden`；隐藏窗口默认能力上限为 `ui.Read`，仅允许 `observe`、`screenshot` 及 `<= ui.Read` 能力的 `invoke`，`act` 与需要高于 `ui.Read` 能力（`ui.Interact` / `ui.Mutate`）的 `invoke` 默认拒绝（用户看不到发生了什么），可通过 `app.SetAgentHiddenWindowCapability(ui.Interact)`（放开聚焦、滚动、选择与 `Interact` 动作）或 `ui.Mutate` 放开。
- 测试：`HeadlessOptions.Hidden`、`w.Visible()`、`w.RequestQuit()`（返回是否退出）、`w.Activate(ui.ActivationEvent{Kind: ui.ActivationReopen})`；无头应用退出时立即关闭所有窗口。

### 托盘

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
				cx.Window().Hide() // 关闭到托盘
				return false
			}
			return true
		},
	}, root)
	app.On(ShowMain.Handle(func(*ui.Cx) error { main.Activate(); return nil }))
	app.On(QuitApp.Handle(func(*ui.Cx) error { app.RequestQuit(); return nil }))
	tray, _ = app.NewTray(ui.TrayOptions{
		Icon: icon, Tooltip: "Logs", // image.Image，至少 36 px；macOS 菜单栏图标用黑色加透明度时设 Template: true
		Menu: []ui.MenuItem{
			{Title: "显示窗口", Action: ShowMain},
			ui.MenuSeparator,
			{Title: "退出", Keys: "mod-q", Action: QuitApp},
		},
		OnActivate: main.Activate, // 主点击；不设时主点击切换菜单或面板
	})
})
```

- 托盘菜单项只把 `Action` 分发给 `app.On` 注册的应用级动作，不经过任何窗口的焦点；有窗口时处理器拿到活动窗口（或第一个窗口，
  隐藏的也算）的 `cx`，没有窗口时 `cx.Window()` 为 nil。支持 `Disabled`、`MenuCheckboxItem`、带 `Action` 的 `MenuRadioGroup`（选项 ID 为 `<组 ID>/<项 ID>`）、`Items`（子菜单，ID 为 `父/子`）；
  叶节点上的 `Keys` 会在菜单右侧显示快捷键提示并写入原生托盘菜单属性（macOS 为 `⌘Q`，Windows/Linux 为 `Ctrl+Q` 等，Linux 实际呈现由托盘宿主决定）；它**不注册应用级或全局热键**（不进入 `KeyBindings`），菜单关闭时不拦截按键，仅在菜单展开期按平台原生菜单规则响应（macOS 上在菜单展开时按 `⌘Q` 会触发该项而非前台其他应用）；分隔线与子菜单父项忽略 `Keys`，叶节点非法 `Keys`、`OnSelect`（包括单选组上的 `OnSelect`）以及非法勾选/单选选项会拒绝整个菜单（`NewTray`、`SetMenu` 返回错误并保留原菜单）。改勾选或单选状态等用 `tray.SetMenu(…)` 整体替换；再次选择已勾选项也会派发，处理函数应当幂等。
  `SetIcon`、`SetTitle`（仅 macOS）、`SetTooltip`；`tray.Close()` 移除（设置项“关闭到托盘”关掉时用，打开时再 `NewTray`）。
- 只有菜单在所有平台上都可靠：`OnActivate` 尽力而为（macOS 左键；右键或 Control-左键打开菜单；Linux 取决于托盘宿主），
  菜单里要有与它等价的项。
- Linux 走 D-Bus 的 StatusNotifierItem：KDE、Ubuntu 等大多数桌面默认支持，GNOME 要装 AppIndicator 扩展。
  `app.TrayAvailable()` 报告现在有没有托盘宿主，`app.OnTrayAvailableChange` 在它变化时调用；没有宿主时不要隐藏最后一个窗口
  （上面的 `OnCloseRequest`）。没有 D-Bus 会话总线时 `NewTray` 返回错误。macOS 上总是可用。
- 托盘可附着弹出面板（`TrayOptions.Panel` / `tray.SetPanel(&ui.TrayPanelOptions{Width: 320, Height: 420, Root: view})`；若需随内容自适应高度，设 `FitContent: true` 并可选 `MinHeight`/`MaxHeight`，未设 `MaxHeight` 时默认取目标工作区高度的 80% 或 `640`，需超限滚动时由面板根或内层带 ID 的 `OverflowYScroll()` 容器承接且内部固定行/滚动内容显式 `.Shrink(0)`），点击图标在没有主窗口时也能弹出完整自绘 `View` 并保留收起后的标签页／滚动／输入状态；可按需调用 `OpenPanel`、`ClosePanel`、`TogglePanel`、`PanelOpen`、`SetPanelSize`（`FitContent` 下仅更新宽度并重测高度）。未设 `OnActivate` 时主点击自动切换面板（有 `OnActivate` 时优先走 `OnActivate`，可在回调里按条件调 `tray.TogglePanel()`）；右键或打开原生菜单时框架先收起面板，面板获焦状态下默认点击外部自动收起（`KeepOpenOnDeactivate: true` 可关闭），并按 `IME 组字 → 拖拽 → SearchField／MenuBar／浮层（Popover/Select/Menu） → OnKeyDown → 收起面板` 顺序响应 `Escape`。已支持 macOS 原生 `NSPanel`、Windows 原生面板、Linux（SNI/X11/Wayland）及无头测试（`HelloResult.Windows` 与 `windows` 中带 `Kind: "tray_panel"`）。
- Agent 用 `invoke` 调用托盘菜单的动作（托盘图标本身不在语义树里）；已打开过懒创建的弹出面板会带 `Kind: "tray_panel"` 出现在 `HelloResult.Windows` 与 `windows` 查询中，支持 `observe`、`act`、`screenshot` 与 `invoke`，收起后默认拒绝 `act` 及高于 `Read` 的 `invoke`（见 `SetAgentHiddenWindowCapability`）。测试：`w.Trays()`、`w.ActivateTray(0)`、`w.SelectTrayItem(0, "item0")`、`w.SetTrayAvailable(false)`，以及面板方法 `w.OpenTrayPanel(0)`、`w.CloseTrayPanel(0)`、`w.TrayPanelOpen(0)`、`w.DeactivateTrayPanel(0)`、`w.TrayPanelWindow(0)`、`w.SetTrayPanelWorkArea(0, w, h)`。

### 打开与保存文件面板

```go
app.OpenFiles(cx.WindowContext(), ui.OpenFileOptions{Title: "Open log", Multiple: true, Suffixes: []string{".log"}},
	func(files []ui.FileHandle, err error) { … }) // 用户取消时 files 为 nil，err 为 ui.ErrCanceled 或 nil（Linux/portal 无句柄）；需释放时调 Close
app.SaveFile(cx.WindowContext(), ui.SaveFileOptions{Title: "Export", Name: "result.csv", Dir: v.lastDir, Suffixes: []string{".csv"}},
	func(file ui.FileHandle, err error) {        // 取消时 file 为 nil
		if err == nil && file != nil {
			defer file.Close()
			v.startExport(file)                   // 建议通过 file.OpenWrite() 流式写入，仅在必需时读取 file.Path()
		}
	})
```

- 都不阻塞，`done` 在 UI 线程运行，传入 `cx.WindowContext()` 可在对应窗口关闭时自动取消面板并回报 `ui.ErrCanceled`。
- macOS 用原生面板，同一时间只显示一个（打开或保存），再调用会得到 error；Linux 默认优先通过 XDG Desktop Portal `FileChooser`（无 Portal 时依次回退 `zenity`、`kdialog`），都没有时以及无头运行时返回 error（`ui.ErrUnsupported`）。
- 保存面板在文件已存在时请用户确认覆盖。macOS 在名字没有后缀时补上 `Suffixes` 的第一个；Linux 的选择器按用户输入原样返回，应用不要自己补后缀再写（补出来的文件名没经过覆盖确认）。
- 先选好句柄再开始耗时的导出，取消就不必白做；若底层是本地文件，写到同一目录的临时文件、完成后改名可以避免留下半个文件，统一通过 `FileHandle.OpenWrite()`/`Close()` 管理资源即可兼容未来沙箱和移动端/Web 后端。
- 用系统默认应用打开外部 URL 或文件时使用 `app.OpenURL`/`app.OpenFile` 或窗口内的 `cx.OpenURL`/`cx.OpenFile`（接收 `ui.FileHandle`，拒绝 `file:` URL）；无头测试用 `w.OpenedTargets()` 断言打开记录，避免应用自行调用 `os/exec`。
- Agent 和无障碍操作不了系统文件面板：要让 Agent 或测试走完导出流程，就让它们能直接给出路径（例如导出动作带一个
  路径参数），面板只是人用的入口。

### 打包发布

先运行统一取库工具安装并校验全部目标所需的原生依赖（各平台的 `scripts/fetch-*.sh` 保留为调用它的薄包装）：

```sh
go run ./cmd/ambi-dependencies install                 # 默认仅安装当前宿主机所需的库并做每文件 SHA-256 校验
go run ./cmd/ambi-dependencies install -target all     # 交叉打包前安装全平台依赖
```

`cmd/ambi-bundle` 编译应用（`CGO_ENABLED=0`，可交叉编译）并在打包前按 `internal/nativedeps` 校验所选动态库及其随包许可/AccessKit `VERSION` 的 SHA-256；库默认取 `AMBI_WGPU_LIB`、`AMBI_ACCESSKIT_LIB`（Linux/Windows）或 `third_party/<component>/<os>-<arch>/`，也可通过 `-wgpu`、`-accesskit`、`-webview2` 显式指定（macOS 默认使用内置 `NSAccessibility` 且不随包 `libaccesskit.dylib`，仅显式传 `-accesskit` 时打包；Linux/Windows 可传 `-without-accesskit`，不需要 WebView 时 Windows 可传 `-without-webview2`）。

```sh
# macOS：dist/Todos.app（Contents/MacOS/todo、Contents/Frameworks/libwgpu_native.dylib、Resources/{LICENSE,THIRD-PARTY-NOTICES.txt}、Info.plist；仅显式传 -accesskit 时附带 libaccesskit.dylib），默认 ad-hoc 签名
go run ./cmd/ambi-bundle -name Todos -id com.example.todos -version 1.0.0 -icon todo.png ./examples/todo
# Linux：dist/todo-1.0.0-linux-amd64.tar.gz（bin/ lib/{libwgpu_native,libaccesskit}.so share/），加 -deb 再生成 dist/todo_1.0.0_amd64.deb
go run ./cmd/ambi-bundle -target linux/amd64 -name Todos -id com.example.todos -version 1.0.0 -icon todo.png -deb ./examples/todo
# Linux arm64 生成 dist/todo-1.0.0-linux-arm64.tar.gz 与 dist/todo_1.0.0_arm64.deb
go run ./cmd/ambi-bundle -target linux/arm64 -name Todos -id com.example.todos -version 1.0.0 -icon todo.png -deb ./examples/todo
# Windows：dist/todo-1.0.0-windows-amd64.zip（含 exe、wgpu_native.dll、accesskit.dll、accesskit.dll.VERSION、WebView2Loader.dll、LICENSE、THIRD-PARTY-NOTICES.txt；传入 -id 时附带 install-aumid.ps1）
go run ./cmd/ambi-dependencies install -target windows-amd64
go run ./cmd/ambi-bundle -target windows/amd64 -name Todos -id com.example.todos -version 1.0.0 -icon todo.png ./examples/todo
```

应用代码中的 `AppOptions.Identity.ID` 必须与 `ambi-bundle -id` **保持完全同值**，Windows AUMID 通知与单实例集成才能对齐：

```go
ui.Run(ui.AppOptions{
	Identity: ui.AppIdentity{
		ID:      "com.example.todos", // 须与 ambi-bundle -id com.example.todos 完全一致
		Name:    "Todos",
		Version: "1.0.0",
	},
}, func(app *ui.App) {
	// ...
})
```

- 常用参数：`-name` 显示名、`-id` 包标识（macOS 必填；Linux 设 `.desktop` 标识；Windows 注入 manifest `<assemblyIdentity>`、PE `InternalName` 与生成 AUMID 注册脚本）、`-version`、`-build-number N`（1～65535；预发布版本如 `-version 1.2.3-rc.1` **必须**传入 `-build-number`，映射到 macOS `CFBundleVersion` 与 Windows PE 第四段并设 `VS_FF_PRERELEASE`）、`-icon`（macOS 接受 16～1024 的 2 的幂边长的正方形 PNG 或 `.icns`，Linux 接受正方形 PNG 或 `.svg`，Windows 接受正方形 PNG）、`-description`、`-o` 输出目录、`-ldflags`（默认 `-s -w`）、`-min-macos`（默认 11.0）。
- 许可随包清单：macOS（`Contents/Resources/`）、Linux tarball（`share/doc/<exe>/`）、Debian（`/usr/share/doc/<pkg>/copyright`）与 Windows zip 根目录均自动随包嵌入 `LICENSE` 与 `THIRD-PARTY-NOTICES.txt`（汇总 Go 依赖模块许可、`wgpu-native` MIT/Apache-2.0 与 Windows `wgpu_native.dll` MinGW/GCC/静态 Rust crates 声明、AccessKit `LICENSE-MIT`/`LICENSE-APACHE`/`LICENSE.chromium` 与 Linux `linuxsong/accesskit-c` Apache-2.0 §4(b) 修改披露、`WebView2` 许可等，并自动剔除 `## Test-only material` 仅测试数据）。
- Windows 的 zip 以 `-exe` 和版本命名，默认的可执行文件名取包路径末段。解压后，`<exe>/<exe>.exe` 与 `wgpu_native.dll`、默认随包的 `accesskit.dll` + `accesskit.dll.VERSION`（传 `-without-accesskit` 可省略）、可选 `WebView2Loader.dll`（传 `-without-webview2` 可省略）、`LICENSE`、`THIRD-PARTY-NOTICES.txt` 在同一目录。若打包时传入 `-id`，还会同目录产出 `install-aumid.ps1`：安装器或用户以普通权限执行 `powershell -ExecutionPolicy Bypass -File install-aumid.ps1` 即可创建由校验后 `<id>` 派生的开始菜单 `<id>.lnk`（写入 `System.AppUserModel.ID` 属性）并注册 `HKCU\Software\Classes\AppUserModelId\<id>`（`DisplayName` / `IconUri`），加 `-Uninstall` 可反向清理；使用 WiX / Inno Setup 打正式安装包时亦应在开始菜单快捷方式与 `AppUserModelId` 注册表中写入相同 `<id>`（并与运行期 `AppOptions.Identity.ID` 同值），以确保 Windows Action Center 系统通知与单实例激活生效。
- `-webview2` 可指定加载器，默认从当前目录及上级的 `third_party/webview2/windows-amd64/` 查找，不需要 WebView 时传 `-without-webview2`。自备 DLL 时，把 `LICENSE.MIT`、`LICENSE.APACHE` 放在 wgpu 的 DLL 旁，把 `LICENSE-MIT`、`LICENSE-APACHE`、`LICENSE.chromium`、`VERSION` 放在 `accesskit.dll` 旁，把 SDK 的 `LICENSE.txt`、`NOTICE.txt` 放在加载器旁。
- Windows 图标会缩放至 16～256 像素，省略时使用系统默认图标。文件属性的数字版本接受 1～4 段 0～65535 的整数与 `-build-number`；字符串保留原文；预发布版本（如 `1.2.3-rc.1`）必须传 `-build-number N`，使 PE 文件属性写入 `1.2.3.N` 并标记 `VS_FF_PRERELEASE`。默认使用 GUI 子系统，传 `-ldflags ""` 可保留调试信息。
- 构建时传 main **包路径**，打包器在该包目录中独占创建 `ambi_bundle_windows_amd64.syso`。如果同名文件已存在，先确认其他打包已结束，再删除残留后重试。链接器只接受一个带 Windows 资源的对象，所以 main 包或其依赖里会链接进 windows/amd64 构建、且带资源的 `.syso` 会报错，请准备去掉它的源码副本；其他架构的或不含资源的 `.syso` 不受影响。如果目录只读（例如 Go 模块缓存），请从可写的检出目录打包。
- tar.gz 是前缀目录结构：解压后运行 `bin/<exe>`，或把 `bin`、`lib`、`share` 放进 `~/.local`。`.deb` 装到
  `/opt/<包名>/`，`/usr/bin/<exe>` 是指向它的符号链接，桌面文件和图标在 `/usr/share`；`.deb` 的 `Depends` 按实际打入的 ELF 动态符推导最低 `libc6` 版本，默认含 `libaccesskit.so`（传 `-without-accesskit` 省略）。
- Linux WebView 在 `v0.1.0-alpha.1` **仅支持按需加载目标系统已安装的 `WPEPlatform` 2.54.3+（`libWPEWebKit-2.0.so.1`）**，不使用 WebView 时零额外体积，未安装时安全降级为不可用占位：
  - **随包与 Flatpak 现状**：`v0.1.0-alpha.1` **暂不对外承诺** `ambi-bundle -wpe` 随包分发与实验性 Flatpak 清单（`ambi-bundle -wpe` 已在 `v0.1.0-alpha.1` 默认门禁拒绝并封存，待后续独立补齐锁定上游来源与摘要校验、逐文件哈希清单、Bubblewrap 沙箱以及 `.deb`/Flatpak 完整闭环后再行开放）。
- Linux amd64 与 arm64 都需要 glibc 2.28+（wgpu-native 的下限）、Vulkan 加载器（`libvulkan1`）和可用的 Vulkan 驱动。
  X11 需要 `libx11-6`。原生 Wayland 需要 `libwayland-client0` 与 `libxkbcommon0`。
- Linux arm64 为预览目标，已在虚拟机环境验证离屏 GPU、X11、原生 Wayland 与打包（Ubuntu 24.04.5 LTS / Ubuntu 26.10 / Debian 13.7），尚未经真机硬件验证。
- 构建号与分发签名原则：`-build-number` 贯穿整个应用生命周期，一旦开始使用就应在后续每次发布（含正式版）中单调递增（例如 `0.1.0-alpha.1` 传 `1`、`0.1.0-alpha.2` 传 `2`、`0.1.0` 传 `4`），避免省略构建号导致正式版被系统判定为比预发布更旧。ambi 框架不代签应用，也不发布已签名的二进制，代码签名与公证由应用开发者自行负责。
- macOS 正式分发（不在 CI 里跑）：`-sign "Developer ID Application: …"` 会先签内嵌 dylib（`libwgpu_native.dylib`，仅在显式传 `-accesskit` 时含 `libaccesskit.dylib`），再签 `.app`，同时开启 hardened runtime 和时间戳。若公证前改动 `-sign` 或 `-build-number`，须按正式版本重新执行 `ambi-bundle` 打包后再压 zip 提交公证。**注意：ZIP 归档本身不能装订公证票据，必须在 `xcrun stapler staple` 装订 `.app` 之后重新打 `.zip` 或 `.dmg` 用于对外分发**，不可直接分发公证前提交的 zip：

```sh
go run ./cmd/ambi-bundle -name Todos -id com.example.todos -version 0.1.0-alpha.1 -build-number 1 -sign "Developer ID Application: Your Name (TEAMID)" ./examples/todo
ditto -c -k --keepParent dist/Todos.app Todos-notarize.zip
xcrun notarytool submit Todos-notarize.zip --keychain-profile <profile> --wait   # 先 xcrun notarytool store-credentials <profile>
xcrun stapler staple dist/Todos.app
xcrun stapler validate dist/Todos.app
# 重新打 .zip 用于分发（勿直接分发上面提交公证用的 Todos-notarize.zip）
ditto -c -k --keepParent dist/Todos.app dist/Todos-0.1.0-alpha.1-macos-arm64.zip
# 或制作 .dmg 并单独公证装订：
# hdiutil create -volname Todos -srcfolder dist/Todos.app -ov -format UDZO dist/Todos-0.1.0-alpha.1-macos-arm64.dmg
# xcrun notarytool submit dist/Todos-0.1.0-alpha.1-macos-arm64.dmg --keychain-profile <profile> --wait
# xcrun stapler staple dist/Todos-0.1.0-alpha.1-macos-arm64.dmg
```

- ad-hoc 签名的应用在本机可直接打开；从网上下载的会被 Gatekeeper 拦下（需要右键打开或 Developer ID + 公证）。开启 hardened runtime 签名后的应用若通过 `AMBI_WGPU_LIB` 指向其他团队签名的动态库，可能被 macOS 库验证（Library Validation）拒绝。
- Windows 签名与重打包清单：`ambi-bundle` 不内置 Windows 签名参数。正式分发前，先对未带官方签名的随包二进制（`<exe>.exe`、`wgpu_native.dll`，以及未传 `-without-accesskit` 时默认随包的 `accesskit.dll`）进行 Authenticode 签名，再重新打包 `.zip` 或送入安装器；`WebView2Loader.dll` 已带 Microsoft 官方签名，**不要重签**：

```powershell
signtool sign /fd SHA256 /tr <RFC 3161 TSA URL> /td SHA256 <exe>.exe wgpu_native.dll accesskit.dll
```

  签名后重新打包 `.zip` 或制作安装器时，须完整保留以下随包清单：`<exe>.exe`、`wgpu_native.dll`、`accesskit.dll` 与 `accesskit.dll.VERSION`（未传 `-without-accesskit` 时）、`WebView2Loader.dll`（未传 `-without-webview2` 时）、`LICENSE`、`THIRD-PARTY-NOTICES.txt`，以及打包传入 `-id` 时生成的 `install-aumid.ps1`。证书可选用 OV 证书或 Azure Artifact Signing。未签名的下载包会触发 SmartScreen“Windows 已保护你的电脑”拦截；新证书签出的程序需随分发逐步积累 SmartScreen 信誉。非 Windows 主机可考虑 `osslsigncode`（具体参数未在仓库内实测核验）。
- Linux 分发：`tar.gz` 与 `.deb` 产物本身不签名；APT 仓库或软件源的签名由分发方负责。

