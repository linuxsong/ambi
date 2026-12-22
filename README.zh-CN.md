# ambi

[English](README.md)

[![Go Reference](https://pkg.go.dev/badge/github.com/linuxsong/ambi.svg)](https://pkg.go.dev/github.com/linuxsong/ambi)
[![CI](https://github.com/linuxsong/ambi/actions/workflows/ci.yml/badge.svg)](https://github.com/linuxsong/ambi/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

**一款面向 Go 的 GPU 加速 UI 框架。**

构建跨平台应用，支持系统原生无障碍与内置 Agent 协议：GPUI 风格的保留式视图与链式样式 API，Taffy flexbox 与 CSS Grid 布局（纯 Go 移植），桌面端基于 `purego` 接入 `wgpu-native` 渲染（无需 cgo），原生窗口 / 输入法 / 无障碍；人类、AI Agent 与无头测试共用同一套语义树与动作模型。

> **状态：** v0 alpha（`v0.1.0-alpha.1`）。alpha 版本之间 API、最低 Go 版本与锁定的原生库基线均可变更，暂不做 `v1.0` 稳定承诺，已发布 tag 不可移动。日常追主干开发可使用 `go get github.com/linuxsong/ambi@main`。完整兼容规则与迁移说明见 [CHANGELOG.md](CHANGELOG.md)。

## 快速开始

在外部模块中显式固定版本 `v0.1.0-alpha.1`（或使用 `@main` 追踪主干开发），并安装经过 SHA-256 校验的原生依赖库：

```sh
mkdir hello && cd hello
go mod init example.com/hello
go get github.com/linuxsong/ambi@v0.1.0-alpha.1   # 或 @main 追踪主干
go run github.com/linuxsong/ambi/cmd/ambi-dependencies install
```

将下面的最小示例保存为 `main.go`：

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

整理依赖并运行：

```sh
go mod tidy && go run .
```

不在已有 Go 模块目录内时，运行取库工具须显式指定版本：

```sh
go run github.com/linuxsong/ambi/cmd/ambi-dependencies@v0.1.0-alpha.1 install
```

在 ambi 仓库本地检出中可直接运行内置示例与 Agent 命令行：

```sh
go run ./cmd/ambi-dependencies install        # 下载并校验当前宿主机所需的原生库（wgpu-native v29.0.1.1 等）
go run ./examples/todo                        # hello / counter / todo / notes / budget / kanban / files / chat / gallery / logviewer / markdown / dashboard / query / webview
go run ./examples/logviewer -generate 1000000
AMBI_AGENT=unix:/tmp/todo.sock go run ./examples/todo &
go run ./cmd/ambi-agent -socket /tmp/todo.sock tree
```

Windows 也支持 `AMBI_AGENT=unix:`。在 `cmd.exe` 运行 `set "AMBI_AGENT=unix:%LOCALAPPDATA%\ambi-todo.sock"` 后启动应用，再用 `go run ./cmd/ambi-agent -socket "%LOCALAPPDATA%\ambi-todo.sock" tree` 连接。套接字的父目录须由当前用户所有，DACL 只能向本人、`SYSTEM` 和 `Administrators` 授权，并允许其中至少一方的授权继承到套接字。完整路径最多 107 个 UTF-8 字节。

## 无头测试

`ui.NewHeadless` 无需真实窗口和 GPU，即可运行完整的布局、命中测试、键盘与焦点路由、语义树及动作管线。将下面的测试保存为与上述 `Counter` 同目录的 `main_test.go`，运行 `go test ./...`：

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

## 构建与分发

Go 代码不用 cgo（`CGO_ENABLED=0`，可交叉编译），运行时经 `purego` 动态加载原生库（macOS `libwgpu_native.dylib`、Linux `libwgpu_native.so`、Windows `wgpu_native.dll`，Linux/Windows 默认随包、macOS 可选的 AccessKit 库，以及 Windows 可选的 `WebView2Loader.dll`）。`wgpu-native` 查找顺序：`AMBI_WGPU_LIB` → 可执行文件同目录 → `../Frameworks`（macOS）/ `../lib`（Linux）→ 从工作目录向上查找 `third_party/wgpu/<os>-<arch>/`。

先安装目标平台所需的原生依赖，再用 `cmd/ambi-bundle` 打包发布：

```sh
# 交叉打包前先安装全平台原生依赖
go run github.com/linuxsong/ambi/cmd/ambi-dependencies install -target all

# macOS arm64（生成 .app，默认 ad-hoc 签名）
go run github.com/linuxsong/ambi/cmd/ambi-bundle \
  -target darwin/arm64 -exe hello -name Hello -id com.example.hello \
  -version 0.1.0-alpha.1 -build-number 1 .

# Linux amd64（生成 .tar.gz 与 .deb；预览版 arm64 请传 -target linux/arm64）
go run github.com/linuxsong/ambi/cmd/ambi-bundle \
  -target linux/amd64 -exe hello -name Hello -id com.example.hello \
  -version 0.1.0-alpha.1 -build-number 1 -deb .

# Windows amd64（生成 .zip，含 exe、wgpu_native.dll、accesskit.dll、WebView2Loader.dll、许可声明，传 -id 时附带 install-aumid.ps1）
go run github.com/linuxsong/ambi/cmd/ambi-bundle \
  -target windows/amd64 -exe hello -name Hello -id com.example.hello \
  -version 0.1.0-alpha.1 -build-number 1 .
```

应用代码中的 `AppOptions.Identity.ID` 必须与打包命令传入的 `-id` **保持完全同值**（例如 `"com.example.hello"`），Windows 系统通知 AUMID 注册（`install-aumid.ps1`）、单实例互斥与桌面集成才能正确对齐：

```go
type Hello struct{}

func (Hello) Render(cx *ui.Cx) ui.Element { return ui.Text("Hello") }

func main() {
	if err := ui.Run(ui.AppOptions{
		Identity: ui.AppIdentity{
			ID:      "com.example.hello", // 须与 ambi-bundle -id 完全一致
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

说明：
- 打包路径为 `.` 时须通过 `-exe` 指定可执行文件名（传入子目录如 `./examples/todo` 时默认取路径末段名）。
- 预发布版本（如 `0.1.0-alpha.1`）必须传入 `-build-number N`（`1..65535`）。构建号贯穿整个应用生命周期，一旦开始使用就应在后续每次发布（含正式版）中单调递增，确保 macOS `CFBundleVersion` 与 Windows `FILEVERSION` 正确排序。
- macOS 默认使用内置纯 Go `NSAccessibility` 后端且默认不随包 `libaccesskit.dylib`（仅显式传 `-accesskit <path>` 时打包）；Linux 或 Windows 不需要 AccessKit 时可传 `-without-accesskit`（Windows 将省略 `accesskit.dll`）；Windows 不使用 `ui.WebView` 时可传 `-without-webview2`。
- 各平台产物均自动附带 `LICENSE` 与 `THIRD-PARTY-NOTICES.txt`（`.deb` 写入 `/usr/share/doc/<pkg>/copyright`）。
- Windows 打包期间会在 main 包目录临时创建 `ambi_bundle_windows_amd64.syso`；请从可写目录打包，确认无其他打包进程占用后再清理残留 `.syso`。
- 框架不代签应用，也不发布已签名的二进制。macOS Developer ID 签名、公证装订与重新打包以及 Windows Authenticode 签名与重打包清单（含 `<exe>.exe`、`wgpu_native.dll` 与默认 `accesskit.dll`）详见 [打包发布](docs/GUIDE.zh-CN.md#打包发布)。

## 系统要求

- **Go**：**1.27**（`go 1.27.0`）
- **macOS（`darwin/arm64`）**：macOS 11+（Apple Silicon），Metal — **正式支持**
- **Windows（`windows/amd64`）**：Windows 10 22H2 或 Windows 11，Direct3D 12 — **正式支持**
- **Linux（`linux/amd64`）**：glibc ≥ 2.28、Vulkan 加载器（`libvulkan1`）与可用 Vulkan 驱动、X11（`libx11-6`）或原生 Wayland（`libwayland-client0`、`libxkbcommon0`；`AMBI_WINDOW_BACKEND=auto` 在存在 `DISPLAY` 时当前仍优先选 X11）— **正式支持**
- **Linux（`linux/arm64`）**：**预览**（已在虚拟机验证，尚未经真机硬件验证）
- **软件 GPU 适配器**：Mesa `lavapipe`（Linux）与 Microsoft `WARP`（Windows）

由 `cmd/ambi-dependencies` 锁定并按文件校验 SHA-256 的原生依赖：
- `wgpu-native` `v29.0.1.1`（全部桌面目标）
- `AccessKit` `0.23.2`（`windows/amd64` 默认；`darwin/arm64` 可选）与 `0.23.2+ambi.1`（`linux/amd64`、`linux/arm64` 默认）
- `WebView2` 加载器 `1.0.4314.35`（`windows/amd64`，可用 `-without-webview2` 省略）

## 功能

- **布局**：CSS flexbox 与 CSS Grid（纯 Go Taffy 移植；`ui.Grid`、显式/隐式轨道、`fr`/`minmax`/`fit-content`/`repeat(n/auto-fill/auto-fit)`、跨行跨列、自动放置、文字首行基线与 RTL）、绝对定位、百分比、滚动容器、虚拟列表、按窗口尺寸切换布局。
- **控件**：`Button`、`Checkbox`、`Switch`、`RadioGroup`/`Radio`、`Slider`、`RangeSlider`、`TextField`、`TextArea`、`NumberField`、`SearchField`、`Combobox`、`Select`、`DateField`/`TimeField`/`Calendar`、`ColorPicker`/`ColorField`、`Disclosure`、`InfoBar`、`SectionHeader`、`Popover`、`Sheet`、`Toolbar`（动态溢出）、`List`（可变行高）、`Table`（表头固定、排序、列宽拖动）、`Tree`、`GridView`、`Tabs`、`Split`、`Dialog`、`ProgressBar`/`Spinner`、`Toast`、`Image`（本地/内嵌/远程 URL）、`Icon`（126 个内置矢量图标，图形来自 Lucide，+ 静态 SVG 子集）、`Editor`、`WebView`、`Overlay`、`Anchored`、`Tooltip`、右键菜单、拖放、滚动条、可选中文本。
- **Canvas 2D 与图像绘制**：统一的五动词族 `Painter`（`Fill*`、`Stroke*`、`ClipRect`、`DrawText`/`DrawImage`、`MeasureText`，辅以 2D 仿射变换栈）、`Brush` 渐变描边与填充（`LinearGradient`/`RadialGradient`）、`DrawImage`（`DrawImageOptions` 支持浮点源区裁剪防渗色、最近邻与线性采样、仿射变换及 GPU 同纹理自动合批），以及 `ImageData.Update` 跨窗口主动只重画联动。
- **文字与本地化**：HarfBuzz 成形、中日韩回退、彩色 emoji、`TextRole` 语义文字角色、`TextSpan` 行内装饰盒（`Background`、`Border`、`Radius`、`Padding`、`PaddingX`、`PaddingY`）与行内语义（`SpanRole`）、换行 / 省略 / 最大行数、1/4 像素子像素定位、撤销重做、RTL 布局与运行时可覆盖的内置文案（`ui.Strings`）。
- **渲染与状态**：圆角与边框、`Elevation` 语义层级与阴影、圆角裁剪、`WithTheme` 局部主题作用域、`Handle.OnNextFrame` 帧回调、图片缓存、常驻字形图集（LRU）、样式过渡与动效、跟随系统明暗主题、可观察状态（`Value[T]`、`Derived[T]`、`Memo`、`Observed`、`Model[T]`、`ForEach[T]`）以及可选线程渲染执行器（`AMBI_RENDER_THREAD=1`）。
- **桌面集成**：系统托盘与托盘弹出面板、原生菜单与菜单角色、原生文件打开/保存面板（含 Linux XDG Desktop Portal）、单实例与统一激活、系统通知、外部 URL/文件打开与外部文件拖入。
- **Agent 协议 v2 与测试**：stdio / Unix socket（含 Windows `AF_UNIX`），支持 `hello` / `windows` / `observe` / `act` / `invoke` / `wait` / `screenshot`，具备能力分级、`.Private()`/`Secure()` 隐私脱敏、有界幂等重放与无头测试。

## 已知限制（`v0.1.0-alpha.1`）

- Windows 和 Linux 的读屏仍在完善中，`v0.1.0-alpha.1` 的正式读屏支持面为 **macOS**（VoiceOver）。
- Linux `ui.WebView` 在 `v0.1.0-alpha.1` 仅支持按需加载目标系统已安装的 `WPEPlatform` 2.54.3+（缺失时安全降级为不可用占位）；实验性 `ambi-bundle -wpe` 随包在 `v0.1.0-alpha.1` 处于门禁封存状态，暂不对外承诺随包打包。
- 触摸输入目前只按鼠标处理（统一指针与桌面触屏属于后续版本规划）。
- Linux X11 与 Wayland 上的触控板尚无松手后惯性滚动（属于后续版本规划）。
- `chart` 包（`github.com/linuxsong/ambi/chart`）为**实验性 API**，变更不保证迁移期。
- 不支持打印。
- `linux/arm64` 为预览目标。
- 虚拟机与远程桌面会话只记录实测结果，不作支持承诺。

## 排错

- **缺少或版本不匹配的原生库**：
  在模块内运行 `go run github.com/linuxsong/ambi/cmd/ambi-dependencies install`（模块外请附加 `@v0.1.0-alpha.1`），并用 `verify` 子命令核对已安装文件的 SHA-256 摘要。
- **使用自编译原生库**：
  设置 `AMBI_WGPU_LIB=/path/to/libwgpu_native.{dylib,so,dll}` 覆盖 `wgpu-native` 查找（或在启用 AccessKit 时——Linux/Windows 默认，或 macOS 显式设 `AMBI_ACCESSKIT=1`——设置 `AMBI_ACCESSKIT_LIB`）。
- **Linux Vulkan 与软件渲染**：
  确保已安装 `libvulkan1` 与可用的 Vulkan 驱动；Debian/Ubuntu 上安装 `mesa-vulkan-drivers` 即可获得 Mesa 驱动及 `lavapipe` 软件适配器。
- **代理、镜像与离线安装**：
  - 支持标准代理环境变量 `HTTPS_PROXY`、`NO_PROXY`（Linux 自定义根证书支持 `SSL_CERT_FILE`）。
  - 可用 `AMBI_DEPENDENCIES_CACHE` 修改缓存目录（设为空字符串 `""` 禁用缓存）。
  - 自建镜像：用 `ambi-dependencies download -o DIR` 导出目录并经 HTTPS（本机回环地址支持 `http://`）托管，再设 `AMBI_DEPENDENCIES_MIRROR=<URL 前缀>`。
  - 离线安装：用 `ambi-dependencies install -from DIR` 从预下载目录安装（可加 `-offline` 禁止网络回退；始终强制执行 SHA-256 校验）。

## 文档

- [CHANGELOG.md](CHANGELOG.md) — 兼容规则、版本变更与迁移说明
- [docs/GUIDE.md](docs/GUIDE.md) — 使用指南（英文主稿，[简体中文](docs/GUIDE.zh-CN.md)）
- [SECURITY.md](SECURITY.md) — 支持版本范围与私密安全漏洞报告
- [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md) — 第三方移植代码与随包原生库许可声明

## 反馈、安全报告与许可

- **问题反馈与贡献边界**：欢迎提交可复现的 Bug 报告与使用反馈（alpha 期间 Discussions 保持关闭），请使用 GitHub Issue 模板提交。由于框架处于 `v0 alpha` 快速演进期，暂不接受大型功能 PR；提交代码变更前请先开 Issue 讨论。
- **安全漏洞**：**请勿**在公开 Issue 中披露安全漏洞，详见 [SECURITY.md](SECURITY.md) 并通过 GitHub 私密漏洞报告入口提交。
- **许可**：MIT，见 [LICENSE](LICENSE)。第三方移植代码与随包原生库声明见 [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)。
