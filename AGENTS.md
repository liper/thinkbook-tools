# AGENTS.md — ThinkBook Tools 项目开发与协作指南

本文件是本仓库面向所有 AI Agent（Antigravity、Claude Code、Codex、Cursor、Copilot、Gemini CLI 等）的**唯一事实源（Single Source of Truth）**。修改代码或提出架构方案前请先遵循以下约束。

## 1. 项目定位与核心技术铁律

- **定位**：面向 Lenovo ThinkBook（实测基准机型：ThinkBook 14 G8+ IPH，BIOS `SWCN24WW`）的 Windows 轻量级硬件控制与效率托盘工具。
- **零外部依赖纯 Go**：`go.mod` 不引入任何第三方库，禁用 CGO（`CGO_ENABLED=0`），所有 Windows API / COM / WMI / IOCTL / RPC / WebView2 均通过标准库 `syscall` 手写封装。**严禁引入第三方 Go 依赖或 CGO**。
- **严格分层**：
  - `internal/hw`：纯硬件控制层（EnergyDrv IOCTL、Lenovo WMI BIOS、Dolby RPC、SmartSense HPD、键盘背光/OSD、显示刷新率/HDR、WCS 色彩、UEFI 开盖开机、插拔电联动），**严禁依赖任何 UI/窗口代码**。
  - `internal/app`：系统托盘（`tray.go`）、按需独立 WinUI 3 设置窗口（`settings_window.go` / `settings_rpc.go` / `settings_ipc.go` / `ui_notice.go`）、任务栏监控（`taskbar_monitor.go`）、CLI 入口（`main.go`）及单文件内嵌前端（`internal/app/webui/index.html`）。
  - `internal/webview2`：纯 Go WebView2 COM + DirectComposition 封装。
  - `internal/sysmon`、`internal/reminder`、`internal/filelock`、`internal/autostart`、`internal/applog`、`internal/update`、`internal/winreg`：各自独立的功能模块。

## 2. 构建、校验与发布命令（Windows PowerShell）

```powershell
# 代码格式与静态检查（CI 强校验，提交前必跑）
gofmt -l .
go vet ./...
go test ./...

# 构建带版本号的发布单文件（-H=windowsgui -s -w，优先取 tag，否则取 internal/app/version.go）
.\build.ps1

# 前端热重载开发模式（修改 internal/app/webui/index.html 自动重载）
.\dev.ps1
```

- **沙箱测试提示**：受限沙箱环境下 `internal/filelock`（`RmStartSession`）和 `internal/sysmon`（PDH 计数器）可能因权限失败，其余包（`hw`、`app`、`webview2`、`applog`、`autostart`、`reminder`、`update`）均可在沙箱内全绿通过；发版前须确认 CI 或非沙箱环境全量通过。
- **发版规范**：同步更新 `internal/app/version.go` 与 `README.md` 中的版本号，提交遵循 Conventional Commits（`feat:` / `fix:` / `perf:` / `chore:`），打附注标签 `git tag -a vX.Y.Z -m "中文更新摘要"` 并推送标签，由 `.github/workflows/release.yml` 与 `release-notes.ps1` 自动生成双语 Release Notes 并发布。

## 3. 架构与交互红线（不可轻易打破）

1. **进程模型（托盘常驻 + 设置窗口按需子进程 + 5 分钟保活）**：
   - 托盘常驻内存保持 ~10MB；点击关闭设置窗口（`WM_CLOSE`）改为 `SW_HIDE` + `wv.SetVisible(false)` 暂停渲染与轮询，**隐藏保活 5 分钟**（`settingsIdleKeepaliveMs`），超时自动销毁进程释放 WebView2 内存；托盘退出时通过 `ipcForceCloseMsg` 强制销毁。
   - **冷启动防空框**：`runSettingsWindow` 在调用 `webview2.CreateAsync` 同时并行预采集硬件快照，通过 `prepareSettingsHTMLWithBootstrap` 注入 `window.__INITIAL_STATE__`，前端渲染完经**双 `requestAnimationFrame`** 再发送 `ready` 触发 `revealWindow()`，兜底定时器保持 `2500ms`。
   - **Windows GUI 子进程陷阱**：本程序以 `-H=windowsgui` 构建，拉起设置窗口子进程时**严禁设置 `SysProcAttr.HideWindow = true`**，否则首次 `ShowWindow` 会被系统强制隐藏。
2. **弹窗统一规范（禁用系统提示弹窗）**：
   - 除 WebView2 缺失或主窗口/托盘尚未创建时的致命启动错误外，**禁止新增 Win32 `MessageBoxW`**。
   - 所有应用内提示与提权结果（BIOS 修改/失败、开盖开机、BIOS 探测失败、托盘查看电池详情等）统一通过应用内 WinUI 3 弹窗（`#appNoticeModal` / `#batteryModal`）呈现；提权子进程静默执行（`SW_HIDE`），通过 `%APPDATA%\ThinkBookTools\ui-notice.json` + 定向 `ipcReloadMsg` 推送到设置窗口。
3. **BIOS WMI 固件铁律（ThinkBook 实测结论）**：
   - `Lenovo_BiosSetting` 可免管理员读取；`Lenovo_GetBiosSelections` / `Lenovo_SetBiosSetting` / `Lenovo_DiscardBiosSettings` / `Lenovo_SaveBiosSettings` 需管理员权限。
   - `SetBiosSetting` 必须优先传末尾带分号格式 `"Item,Value;"`（ThinkBook Insyde 固件缺少分号会返回 `Not Supported`），失败再回退 `"Item,Value"` 兼容 ThinkPad；`SaveBiosSettings` 同步兼容 `""` 与 `";"`。
   - `WakeOnLan` 固件合法值为带空格的 `"AC Only"` / `"Disabled"`，优先采用 `Lenovo_GetBiosSelections` 探测到的真实选项。
   - **先探测后展示**：未完成当前 BIOS 版本（`HKLM\HARDWARE\DESCRIPTION\System\BIOS\BIOSVersion`）的能力探测前，BIOS 页仅展示居中「立即探测」按钮；探测仅调用 `SetBiosSetting + DiscardBiosSettings`（**绝不调用 `SaveBiosSettings`**），将结果缓存在 `bios-capabilities.json` 并自动隐藏不可写项。
   - **重启前读回旧值处理**：ThinkBook 固件提交 `SaveBiosSettings` 后，重启前 `Lenovo_BiosSetting` 仍返回开机旧值，必须以 `bios-pending.json`（按 `GetTickCount64` 开机周期绑定 `baseline` 与 `target`）叠加展示目标状态与 `待重启生效` 标签，并显示顶部「立即重启」按钮。
4. **性能与防闪回铁律**：
   - **EnergyDrv 串行、跨子系统并行**：`collectUIState()` 与 `collectTraySnapshot()` 内，所有 `\\.\EnergyDrv` IOCTL 必须在同一 goroutine 内顺序执行避免驱动争抢，与 BIOS WMI / Dolby RPC / 电池健康 / 显示等慢路径并行。
   - **托盘主线程零阻塞**：托盘定时刷新与电源广播一律走 `refreshStateAsync()` 单飞后台协程 + `postMainUI()`，禁止在 Win32 消息循环主线程同步查硬件。
   - **5 秒轮询必须轻量**：`timerSettingsPollID` 仅走 `collectLiveTelemetryPatch()` 刷新动态遥测，**严禁在 5 秒轮询中查 BIOS WMI、写 `bios-cache.json` 或重绘非遥测页面**。
   - **前端乐观更新防 `b → a → b` 闪回**：所有普通开关走乐观更新 + 局部 patch（不调全量 `reloadState`），且必须同时保留前端 `optimisticLocks`（含 1.5s 落盘保护窗）与后端 `statePushSeq` 代际丢弃机制。
   - **保护交互中的 DOM**：任务栏拖拽（`tbDrag`）、WinUI 下拉展开（`openCombo`）、BIOS 等待授权（`activeBiosBusyName`）期间禁止破坏对应 DOM，优先使用 `setHtmlIfChanged` / `setSelectOptionsIfChanged`。

## 4. 延伸文档索引（按需阅读）

- 架构决策、否决方案与真机实测依据：[docs/DECISIONS.md](docs/DECISIONS.md)
- 驱动 IOCTL、ACPI/WMI 接口与硬件实测真值：[docs/驱动功能扫描与开发指导.md](docs/驱动功能扫描与开发指导.md)
- 用户功能与 CLI 文档：[README.md](README.md)
