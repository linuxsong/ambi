# WebView Gallery

在 macOS arm64、Windows amd64 或安装 `WPEPlatform` 2.54+（`libWPEWebKit-2.0.so.1`）的 Linux（原生 Wayland 与 X11 均支持）上从仓库根目录运行：

```sh
go run ./examples/webview
```

Linux 上可通过 `AMBI_WINDOW_BACKEND=wayland` 或 `AMBI_WINDOW_BACKEND=x11` 切换窗口后端，通过 `AMBI_WPE_LIB` 指定自定义 `libWPEWebKit-2.0.so.1` 路径；未安装 WPE 2.54+ 时自动降级显示不可用占位并回调 `OnLoad{Err}`。独立分发可参考 `scripts/linux/flatpak/` 或 `ambi-bundle -wpe <dir>`。

示例把内嵌 HTML 写到临时文件，通过 `file://` 打开；不启动 HTTP 服务。白名单只允许这一份文件，页面中的外链会被拒绝。

- 点击 **Send to page**，网页会显示 Go 发来的消息并回执；在网页输入文字并点 **Send to Go**，窗口底部会显示网页发来的消息。
- 滚动外层面板可以裁剪网页。指针在网页上时滚轮由 WebKit 处理，拖右侧滚动条可以直接滚动外层面板。
- **Menu**、**Tooltip**、**Modal** 和 **Toast** 展示自绘浮层覆盖网页。再次点击 **Tooltip** 可关闭提示框。
- 将 **Drag over page** 拖入网页，观察自绘拖拽预览覆盖网页，松开后消失。
- 用 Tab 进入网页，在边界按 Tab / Shift+Tab 离开；Ctrl+Tab / Ctrl+Shift+Tab 可随时离开。在输入框中可验证系统中文输入法、双向剪贴板复制/粘贴、`<select>` 下拉菜单与右键菜单。

## 无障碍人工检查

### macOS VoiceOver

打开 Gallery 并启用 VoiceOver。VO 是当前设置的 VoiceOver 修饰键，默认可用 Control+Option 或 Caps Lock；详见 [Apple 键盘操作指南](https://support.apple.com/en-tm/guide/voiceover/vo2681/mac)。

- [ ] 用 VO+方向键移动到网页滚动区，必要时按 VO+Shift+↓ 进入嵌套内容。
- [ ] 确认读出网页标题 **Local HTML** 和它下方的操作说明。
- [ ] 在网页内依次切换到 **Message** 输入框、**Choice** 下拉框、**Send to Go** 和外链，核对朗读名称及控件类型。
- [ ] 用 VO+Shift+↑ 退出网页，再移动到 ambi 的 **After the page** 按钮。
- [ ] 激活 **Modal**，核对只浏览到对话框内容；关闭前不应再次进入网页。

### Linux Orca（AT-SPI + AccessKit 共存）

在 GNOME / KDE 桌面启用 Orca（确保 `libaccesskit.so` 与 `libWPEWebKit-2.0.so.1` 均可用）：

- [ ] 确认 Orca 同时读出 ambi 宿主控件（**Send to page**、**After the page**）与网页 DOM 控件（**Local HTML**、**Message**、**Choice**、**Send to Go**）。
- [ ] 验证在网页输入框使用 fcitx5 / IBus 中文输入法时，候选窗位置贴合光标，组字与提交正常。
