# ThinkBook Tools

![Platform](https://img.shields.io/badge/platform-Windows%2010%2F11-0078D6)
![Go](https://img.shields.io/badge/Go-1.21%2B-00ADD8)
![License](https://img.shields.io/badge/license-MIT-green)

专为联想 ThinkBook / IdeaPad / Yoga 等使用 `AcpiVpc.sys`（`\\.\EnergyDrv`）驱动的笔记本设计的**零依赖、纯 Go 原生 Windows 系统托盘与命令行工具**，无需安装或常驻联想电脑管家 / Lenovo Vantage，即可一站式控制充电模式、夜间充电、性能模式、关机 USB 供电、开盖开机、显示刷新率 / HDR / WCS 色彩、杜比音效、键盘背光 / OSD、SmartSense 人体感应与常用 BIOS 开关，实时监控电池健康度，并在任务栏常驻显示网速、CPU / 内存占用与电池功率 / 剩余时间。

## 界面预览

<img src="assets/app-preview.webp" alt="ThinkBook Tools 主界面" width="760" />

## 功能特性

- **零外部依赖、零 CGO、日常无需管理员权限**：仅使用 Go 标准库调用 Win32 API，单文件 `.exe`，内存占用极低。
- **高分屏原生清晰渲染**：内置 Per-Monitor V2 DPI 感知与 ComCtl32 v6 清单，在 150% / 200% 及多屏混合缩放环境下托盘菜单与图标均原生锐利显示。
- **WinUI 3 独立设置窗口与精简托盘快捷菜单**：
  - **左键点击托盘图标**打开独立 WinUI 3 风格设置窗口（纯 Go 零依赖按需加载系统内置 WebView2 + DirectComposition 视觉托管，采用 Win11 无边框融合标题栏，支持侧栏展开/收起及状态记忆、亚克力毛玻璃 / 云母 Mica / 纯色材质切换（材质仅作用于标题栏与侧栏，内容区始终纯色展示）、浅色 / 深色 / 跟随系统主题切换，记住上次关闭时的窗口尺寸）
  - **冷启动防空框 + 5 分钟保活秒开**：硬件状态采集与 WebView2 冷启动并行预载，前端首帧真正合成后再现身窗口；点击关闭先隐藏保活 5 分钟（暂停渲染与轮询），期间再次点击托盘 `<20ms` 秒开，超时自动销毁进程回归 ~10MB 纯托盘常驻内存；托盘退出时自动清理
  - **统一应用内 WinUI 3 弹窗**：除 WebView2 缺失等无窗口致命启动故障外，所有提示与提权反馈（BIOS 修改、开盖开机、电池健康报告等）均通过应用内 WinUI 3 弹窗呈现，拒绝割裂的原生系统提示框；普通开关支持乐观更新 + 双层防闪回机制，即点即响应
  - **右键点击托盘图标**弹出精简原生快捷菜单，可一键快速切换充电模式、性能模式、关机 USB 供电、夜间充电、键盘背光、杜比音效、开关开机自启或打开主界面；托盘刷新采用后台异步单飞去重，点击零阻塞
  - **应用主图标**：ThinkBook 显示器 + 蓝色 T 线稿徽标（透明背景；托盘 / 窗口 / 菜单图标随系统深浅主题自动切换描边颜色，内嵌多分辨率 `.exe` 图标带淡描边以适配浅色资源管理器背景）
- **电源与电池**：
  - **电池健康度监控**：展示电量圆环、充放电功率、健康度 %、循环次数与实时温度，点击可弹出完整电池健康报告（设计/满充容量、电压、充放电功率、电芯厂商、序列号、出厂及首用日期）
  - **充电模式与夜间充电**：养护 / 常规 / 智能快充三段式一键切换；支持「夜间充电模式」独立开关（自动识别与养护模式的互斥状态）
  - **性能模式**：节能 / 智能 / 性能三段式一键切换（Windows Power Overlay + DYTC 双路联动）
  - **关机 USB 供电（Always-On USB）**：免管理员权限直接切换开关
  - **开盖开机（Flip to Boot）**：读写 UEFI 变量 `FBSWIF`；普通权限下按需静默 UAC 提权切换并在应用内弹窗反馈，管理员启动时直接切换
- **显示与音效**：
  - **内置屏刷新率与动态刷新率（DRR）**：识别笔记本内置屏可选档位并安全切换，支持动态刷新率开关
  - **DisplayHDR 与 WCS 厂校色彩配置**：一键开关内置屏 HDR（同步显示色深），支持切换 Windows 色彩管理（WCS / ICC）厂校配置
  - **杜比音效（Dolby）**：纯 Go 原生 RPC 控制杜比开关与 6 种音效模式（动态 / 电影 / 音乐 / 游戏 / 语音 / 自定义）
- **输入与感应**：
  - **键盘背光控制**：支持关闭 / 低亮 / 高亮 / 自动（感应环境光）四档切换，并通过 `VPCEventWatcher` 订阅 `\\.\EnergyDrv` 硬件事件，按 `Fn+Space` 等快捷键时界面毫秒级同步
  - **按键状态屏幕提示（OSD）**：支持开关 CapsLock / NumLock 屏幕提示（按需静默 UAC 提权）
  - **SmartSense 人体存在感应（HPD）**：支持靠近自动唤醒（含距离档位）、离开自动锁屏（含等待时间与距离档位）与离开自动暂停视频（按需静默 UAC 提权）
- **BIOS 设置（安全探测 + 待重启追踪）**：
  - 免管理员直读 `Lenovo_BiosSetting`；首次进入页面展示居中「立即探测」按钮，仅通过 `GetBiosSelections + SetBiosSetting + DiscardBiosSettings`（**绝不调用 `SaveBiosSettings`**）安全探测本机固件可写项，按当前 BIOS 版本（`SMBIOSBIOSVersion`）缓存并自动隐藏不支持修改的项
  - 兼容 ThinkBook（末尾分号 `Item,Value;`）与 ThinkPad 写入语法；提交修改后自动备份原配置，在重启前叠加展示目标状态与 `待重启生效` 标签，顶部提供一键「立即重启」按钮与二次确认弹窗
- **插拔电自动场景联动**：内置「插拔电联动」开关与配置页，插电 / 离电自动切换性能模式、内置屏刷新率与动态刷新率（默认插电「智能 + 120Hz」、离电「节能 + 60Hz」，仅作用于内置屏，仅在电源状态变化时触发，启动时不干扰手动设置）
- **任务栏系统监控（多显示器）**：
  - 将监控窗格嵌入主屏 / 副屏任务栏，每 500ms 刷新，可独立开关并拖拽排序三类显示项目：**网速**（↑ / ↓ 实时速率，整数紧凑显示如 `12K`、`128M`）、**性能**（CPU / 内存占用率，按负载分级着色：<60% 默认色、60%–84% 琥珀色、≥85% 红色）、**电量**（电池充放电功率 + 预计剩余 / 充满时间，插电已充满或养护停充时显示「状态：已充满 / 已停充」；功率采用紧凑格式并保留正负号（如 `+12.3W` / `-8.4W` / `0.0W`），充电显示绿色，放电按 10/20/30/40W 分档由黄到软红着色，放电剩余时间按 120/90/60/30 分钟分档着色；默认启用静置自动隐藏，仅在电池充放电功率 ≥ 0.5W 时自动展开，并带 2 秒显示 / 5 秒隐藏非对称防抖，静置或满电停充时自动收起）；配置页列表从上到下的顺序对应任务栏从左到右的列顺序，开关或排序变更会立即同步到任务栏
  - 显示位置支持「仅主屏 / 指定副屏 / 全部屏幕」，指定副屏断开时自动临时回退主屏；仅支持顶部/底部任务栏，检测到任务栏位于屏幕左侧/右侧时自动不显示监控，并在主面板“任务栏监控”行以黄色文字提示「仅支持上下」；自动跟随 Windows 11 任务栏深浅色与强调色；双击监控区打开任务管理器，右键监控区直接进入任务栏监控配置页；配置保存于 `HKCU\Software\ThinkBookTools\TaskbarMonitor`
  - 电池时间估算：放电（负功率）与充电（正功率）各自维护独立的连续时间指数移动平均（EMA，时间常数 30 秒，互不污染，休眠唤醒重置，长时间无同号样本后自动失效）；放电显示「剩余」使用时长，充电显示「充满」所需时长；展示层带 2 分钟滞回与 10 秒刷新节流，临近耗尽/充满（<30 分钟）收紧为 1 分钟滞回与 5 秒节流，文本不再频繁跳动
- **自动状态同步与轻量轮询**：托盘每 15 秒后台异步刷新，插拔电源 / 睡眠唤醒 / `Fn+Space` 等硬件事件实时推送；设置窗口 5 秒轮询仅拉取轻量动态遥测（跳过 BIOS WMI 与写盘）并做前端 DOM 差量更新，保护拖拽、下拉框展开与加载态不被打断；支持 Explorer 重启后自动恢复托盘图标。
- **自动更新检测**：启动后延迟 5 秒并每 24 小时检查 GitHub Releases 最新正式版本；发现新版本时通过托盘气泡提醒，面板标题右侧显示「新版本」并可点击打开下载页，右键菜单提供「检查更新 / 打开下载页」；仅检测与跳转下载，不自动下载安装。已提醒版本记录于 `HKCU\Software\ThinkBookTools\Update`，避免重复气泡打扰。
- **内置开机自启**：勾选菜单「开机自启」即可写入当前用户注册表 `HKCU\...\Run`，无需管理员权限；托盘启动时会自动校验 Run 项路径，版本升级更换 exe 文件名后自动更新为当前路径。
- **定时提醒**：在面板「定时提醒」页用原生日期时间控件选择时间（上下微调或键盘直接输入），并填写不超过 20 个字的文字，到点通过 Windows 托盘气泡提醒；重复方式支持「不重复 / 每天 / 自定义（勾选周一至周日）」，选择前两者时星期不可编辑，并自动全部取消或全部选中（选中态仍显示，仅呈锁定色并带提示）；「不重复」提醒触发后自动从列表移除。数据存于 `%APPDATA%\ThinkBookTools\reminders.json`，错过补发窗口（2 分钟）不补发。
- **文件占用查找**：在面板「文件占用」页开启「拖拽查找」后，将文件拖入设置窗口任意位置即悬停提示、松手查询占用进程（基于 Windows Restart Manager，无需管理员）；也可点「选择文件检查…」用系统对话框选取（`IFileOpenDialog` + `FOS_NOVALIDATE`，被独占锁定的文件也能选）。结果弹窗列出占用进程（名称 / PID / 窗口标题 / 路径，服务与系统关键进程标记保护），勾选后「结束选中进程」二次确认，先 `WM_CLOSE` 优雅关闭、3 秒超时再强杀，结束后自动复查占用是否解除；开关状态存于 `HKCU\Software\ThinkBookTools\FileLocker`。
- **轻量运行日志与崩溃落盘**：默认以 `INFO` 级别写入 `%APPDATA%\ThinkBookTools\logs\app.log`，单文件上限 `1 MB`、最多保留 `3` 份自动轮转；记录启停退出原因、硬件模式切换、插拔电联动、任务栏重挂、提醒触发与未捕获 `panic` 堆栈（Go 1.23+ 额外接入 `debug.SetCrashOutput` 兜底），可通过 `log` 命令行子命令查看/调级/清理。
- **命令行模式**：支持脚本或快捷键快速查询与切换。

## 适用环境

- **操作系统**：Windows 10 / Windows 11（`amd64`）
- **驱动前提**：系统已安装联想 `Lenovo ACPI Virtual Power Controller`（`AcpiVpc.sys` / `\\.\EnergyDrv`）驱动（Windows Update 或联想官方电源管理驱动提供）。
- **已实测机型**：ThinkBook 14 G8+ IPH（理论上兼容绝大多数使用 `AcpiVpc.sys` 与 DYTC 固件接口的 ThinkBook / IdeaPad / Yoga 机型）。

## 使用方法

### 1. 系统托盘模式

直接双击运行编译生成的 `thinkbook-tools-<版本>.exe`（如 `thinkbook-tools-v2.3.4.exe`），左键点击任务栏右下角托盘图标打开独立 WinUI 3 设置窗口，右键点击弹出快捷菜单快速切换模式；右键任务栏监控区可直达「任务栏监控」配置页。

### 2. 命令行模式

因编译为无黑框 GUI 程序（`-H=windowsgui`），在 PowerShell 中如需回显输出可配合 `| Out-String`（以下示例以 `thinkbook-tools.exe` 代称，请替换为实际带版本号的 exe 文件名）：

```powershell
# 查看当前全部状态（充电模式、性能模式、USB、开盖开机与电池健康）
.\thinkbook-tools.exe status | Out-String
.\thinkbook-tools.exe health | Out-String

# 切换充电模式与夜间充电
.\thinkbook-tools.exe conservation | Out-String   # 养护模式（限充）
.\thinkbook-tools.exe normal | Out-String         # 常规模式（满充）
.\thinkbook-tools.exe rapid | Out-String          # 智能快充
.\thinkbook-tools.exe night status | Out-String   # 夜间充电（status|on|off）
.\thinkbook-tools.exe night on | Out-String

# 切换性能模式
.\thinkbook-tools.exe quiet | Out-String          # 节能模式
.\thinkbook-tools.exe balanced | Out-String       # 智能模式
.\thinkbook-tools.exe performance | Out-String    # 性能模式

# 关机 USB 供电（Always-On USB）
.\thinkbook-tools.exe usb status | Out-String
.\thinkbook-tools.exe usb on | Out-String
.\thinkbook-tools.exe usb off | Out-String

# 开盖开机（Flip to Boot，需管理员权限）
.\thinkbook-tools.exe flip status | Out-String
.\thinkbook-tools.exe flip on | Out-String
.\thinkbook-tools.exe flip off | Out-String

# 内置屏刷新率、动态刷新率、HDR、色彩配置与插拔电联动
.\thinkbook-tools.exe hz status | Out-String
.\thinkbook-tools.exe hz 120 | Out-String
.\thinkbook-tools.exe hz dynamic on | Out-String
.\thinkbook-tools.exe hdr status | Out-String     # status|on|off
.\thinkbook-tools.exe color list | Out-String     # 列出可用 WCS 色彩配置
.\thinkbook-tools.exe color <文件名> | Out-String # 切换色彩配置
.\thinkbook-tools.exe scene status | Out-String   # status|on|off|apply
.\thinkbook-tools.exe scene on | Out-String

# 杜比音效、键盘背光、OSD 提示与人体存在感应（HPD）
.\thinkbook-tools.exe dolby status | Out-String   # status|on|off|profile <dynamic|movie|music|game|voice|custom>
.\thinkbook-tools.exe kbl status | Out-String     # status|off|low|high|auto
.\thinkbook-tools.exe osd status | Out-String     # status|<caps|num> <on|off>（写需管理员）
.\thinkbook-tools.exe hpd status | Out-String     # status|set <字段> <值>（写需管理员）

# BIOS 设置（读取免管理员，探测与修改需管理员权限）
.\thinkbook-tools.exe bios list | Out-String
.\thinkbook-tools.exe bios probe | Out-String     # 安全探测可写项（绝不保存）并写入本地缓存
.\thinkbook-tools.exe bios set <Name> <Value> | Out-String

# 查看已保存的定时提醒与下次触发时间
.\thinkbook-tools.exe reminders | Out-String

# 查看与管理运行日志
.\thinkbook-tools.exe log path | Out-String       # 查看日志路径与当前级别
.\thinkbook-tools.exe log open                    # 打开日志目录
.\thinkbook-tools.exe log tail 50 | Out-String    # 查看最近 50 行日志
.\thinkbook-tools.exe log level debug | Out-String # 切换日志级别（debug|info|warn|error）
.\thinkbook-tools.exe log clear | Out-String      # 清空历史日志文件
```

## 从源码编译

需要 Go 1.21+（可通过 `winget install GoLang.Go` 安装）：

```powershell
# 方式一：执行构建脚本（按版本号输出 thinkbook-tools-<版本>.exe，优先取当前 tag，否则取 internal/app/version.go）
.\build.ps1

# 方式二：直接编译（自动链接 resource_windows_amd64.syso 中的图标与清单）
$env:GOOS='windows'; $env:GOARCH='amd64'; $env:CGO_ENABLED='0'
go build -trimpath -ldflags "-H=windowsgui -s -w" -o thinkbook-tools.exe .
```

`build.ps1` 生成的文件名示例：`thinkbook-tools-v2.3.4.exe`。

### 发布新版本

推送 `v*` 标签即触发 GitHub Actions 自动测试、构建并创建 Release，更新日志由 `release-notes.ps1` 根据「上一个版本标签..当前标签」的提交自动生成，分中英双语两段（上面中文、下面英文）：按 `feat` / `fix` / `perf` / `refactor` 等前缀分组为 新功能 / 问题修复 / 优化改进 / 其他变更（英文段对应 New Features / Bug Fixes / Improvements / Other Changes），中文段条目经免费翻译接口自动翻译（失败时保留原文），末尾附下载链接与 Full Changelog：

```powershell
git tag -a v2.3.5 -m "本次更新摘要（可选，将显示在更新日志顶部）"
git push origin v2.3.5
```

开发调试时可直接运行 `.\dev.ps1` 启动开发模式（支持 `index.html` 毫秒级热重载、Go 代码自动增量重编与内置 DevTools）。

如修改了 [internal/app/icon.go](internal/app/icon.go) 中的应用图标或 [internal/app/icon_test.go](internal/app/icon_test.go) 中的应用清单，可通过以下命令重新生成内嵌资源文件：

```powershell
$env:GENERATE_SYSO='1'; go test -v -run TestAppIconSyso ./internal/app; Remove-Item Env:GENERATE_SYSO
```

## 项目结构

```text
.
├── main.go                     # 唯一根目录 Go 入口（转调 internal/app.Run）
├── internal/
│   ├── app/                    # 托盘、WinUI 3 独立设置窗口、任务栏监控、CLI 与资源绘制
│   │   ├── doc.go              # 包说明
│   │   ├── main.go             # Run 入口与 CLI 子命令（含 ui 子命令）
│   │   ├── tray.go             # 系统托盘生命周期、右键快捷菜单与事件分发
│   │   ├── settings_window.go  # WinUI 3 独立设置窗口（DirectComposition + 并行预载 + 5 分钟隐藏保活 + 轻量 5 秒遥测）
│   │   ├── settings_ipc.go     # 托盘与独立窗口跨进程同步、唤醒置顶、定向模块刷新与退出联动
│   │   ├── settings_rpc.go / settings_rpc_test.go # 前后端 JSON RPC 桥接、7 组并发状态采集与单测
│   │   ├── ui_notice.go        # 提权子进程 / 托盘到设置窗口的跨进程 WinUI 弹窗提示通道
│   │   ├── webui/index.html    # 100% 离线内嵌 WinUI 3 / Fluent 2 前端页面（乐观更新、防闪回锁、DOM 差量更新）
│   │   ├── win32_common.go     # 公共 Win32 原语、DPI 换算与任务栏 DIB 文字绘制辅助
│   │   ├── taskbar_monitor.go / taskbar_monitor_test.go # 任务栏监控：嵌入主/副屏任务栏、分层窗口绘制、采样调度与展示防抖
│   │   ├── remindertray.go     # 提醒调度与到点气泡通知
│   │   ├── update.go / update_test.go # GitHub Releases 更新检测调度、托盘提醒与下载页跳转
│   │   ├── crashlog.go         # 后台协程与主线程 panic 统一落盘入口
│   │   ├── icon.go / icon_test.go      # 矢量超采样图标绘制与 .syso 资源生成
│   │   ├── filelocker.go / filelocker_drop.go  # 文件占用查询编排、自绘 IDropTarget 拖放与 IFileOpenDialog 选文件
│   │   ├── dpi.go / dpi_test.go        # Per-Monitor V2 高 DPI 感知初始化
│   │   └── version.go          # 版本号兜底值（构建时由 tag 通过 -ldflags 注入）
│   ├── webview2/               # 纯 Go 零依赖 WebView2 COM 与 DirectComposition 视觉托管层
│   ├── applog/                 # 轻量文件日志器（1 MB × 3 自动轮转、节流、Go 1.23+ 致命崩溃捕获）
│   ├── hw/                     # 硬件与固件控制层（不依赖任何 UI）
│   │   ├── doc.go              # 包说明
│   │   ├── winapi.go           # 本包统一声明的 Win32 模块句柄
│   │   ├── energy.go / *_test.go      # 充电模式（0x831020F8）、夜间充电、关机 USB 供电（0x831020E8）与电池健康度（原生电池 API + 0x83102138/0x83102120）
│   │   ├── performance.go / *_test.go # 性能模式双路联动（Power Overlay + DYTC 0x8310213C）
│   │   ├── display.go          # 笔记本内置屏识别（QueryDisplayConfig）、刷新率 / 动态刷新率与 DisplayHDR 切换
│   │   ├── color.go            # 内置屏 WCS / ICC 色彩配置枚举与切换
│   │   ├── dolby.go            # 杜比音效纯 Go 原生 RPC 控制
│   │   ├── keyboard.go / *_test.go    # 键盘背光（0x83102144）与按键状态屏幕提示（OSD）
│   │   ├── smartsense.go / *_test.go  # SmartSense 人体存在感应（HPD）配置读写
│   │   ├── vpcevent.go         # \\.\EnergyDrv 异步硬件事件监听（Fn+Space 等热键实时同步）
│   │   ├── bios.go / dolby_bios_test.go # Lenovo WMI BIOS 读取、分号兼容写入、安全可写探测与待重启叠加层
│   │   ├── fliptoboot.go       # 开盖开机 UEFI 变量读写（FBSWIF）与按需静默 UAC 提权
│   │   └── autoscene.go / *_test.go   # 插拔电自动场景联动策略
│   ├── reminder/               # 提醒模型、重复规则与 JSON 持久化（纯逻辑，可单测）
│   ├── filelock/               # Restart Manager 文件占用查询与进程优雅关闭/强杀（纯逻辑，可单测）
│   ├── update/                 # GitHub Releases 查询（原生 winhttp.dll，支持系统代理）与语义化版本比较
│   ├── sysmon/                 # 系统监控采样（网速/CPU/内存/电池功率与剩余时间）与任务栏监控配置持久化
│   ├── autostart/autostart.go  # 当前用户开机自启管理
│   └── winreg/winreg.go        # 注册表读写原语（DWORD / REG_SZ / 子键生命周期）
├── resource_windows_amd64.syso # 内嵌多分辨率应用图标与 ComCtl32 v6 / DPI 清单
├── AGENTS.md / CLAUDE.md       # 跨 AI Agent 协作规范与项目开发红线（唯一事实源）
├── docs/                       # 架构决策记录（DECISIONS.md）与硬件驱动扫描指南
├── assets/                     # README 界面预览截图
├── build.ps1                   # Windows 正式版构建脚本
├── dev.ps1                     # Windows 开发模式脚本（WebUI 热重载 + Go 自动重编）
├── release-notes.ps1           # GitHub Release 中英双语更新日志生成脚本（提交分组 + 自动翻译）
└── .github/workflows/release.yml # GitHub Actions CI 与 Tag 自动发布
```

## 底层原理

1. **充电模式**：通过 `CreateFileW("\\.\EnergyDrv", ...)` 与 `DeviceIoControl` 发送 IOCTL `0x831020F8`：
   - `0xFF`：查询状态位掩码（Bit 5 = 养护模式，Bit 2 = 智能快充，Bit 17 = 支持快充）
   - `0x03` / `0x05`：开启 / 关闭养护模式
   - `0x07` / `0x08`：开启 / 关闭智能快充
2. **性能模式（节能 / 智能 / 性能）**：采用「Windows Power Mode Overlay + 硬件 DYTC」双路联动：
   - 先调用 `powrprof.dll!PowerSetActiveOverlayScheme` 切换 Windows 电源模式（`961cc777-...` 节能 / `00000000-...` 智能 / `ded574b5-...` 性能）；
   - 再通过 `\\.\EnergyDrv` 发送 DYTC IOCTL `0x8310213C` 回读校验（`0x00000002`），若未跟随变更则直接补发硬件命令（`0x0013B001` 节能 / `0x000FB001` 智能 / `0x0012B001` 性能），即使关闭或卸载联想服务也依然生效。
3. **关机 USB 供电（Always-On USB）**：通过 `\\.\EnergyDrv` 发送 IOCTL `0x831020E8`（`HALS` / `SALS`）：
   - `0x02`：查询硬件状态位掩码（Bit 6 = 硬件支持，Bit 7 = 当前开关状态）
   - `0x0A` / `0x0B`：开启 / 关闭关机 USB 供电
4. **电池健康度与温度**：融合 Windows 原生电池接口（`SetupDiGetClassDevs(GUID_DEVCLASS_BATTERY)` + `IOCTL_BATTERY_QUERY_INFORMATION` / `STATUS`）与 `\\.\EnergyDrv` 智能电池接口（`0x83102138` 83 字节结构体获取温度/电芯厂商/出厂及首用日期，`0x83102120` 循环次数兜底）。
5. **开盖开机（Flip to Boot）**：启用进程令牌 `SeSystemEnvironmentPrivilege` 后调用 `Get/SetFirmwareEnvironmentVariableExW` 读写 UEFI NVRAM 变量 `FBSWIF`（GUID `{d743491e-f484-4952-a87d-8d5dd189b70c}`，第 0 字节 `0x01` 开 / `0x00` 关）。
6. **任务栏系统监控**：
   - **数据采集**：`GetIfTable2` 统计活跃物理网卡收发字节差得到上下行速率；CPU 优先读取 PDH 英文计数器 `\Processor(_Total)\% Processor Time`（失败回退 `GetSystemTimes` 差值）；`GlobalMemoryStatusEx` 读取内存占用；电池功率与容量通过原生电池设备 IOCTL `IOCTL_BATTERY_QUERY_STATUS` / `INFORMATION` 读取，剩余电量来自 `GetSystemPowerStatus`。
   - **时间估算**：功率按正负拆分为充电 / 放电两个方向的连续时间指数移动平均，剩余时间 = 可用容量 ÷ 放电平均功率，充满时间 = 待充容量 ÷ 充电平均功率（80% 以上叠加 CC-CV 衰减）；展示层常规时段按 ≥2 分钟且 ≥10 秒更新，短时长区间（<30 分钟）收紧为 ≥1 分钟且 ≥5 秒；插电停充时切换为状态文案。
   - **窗口嵌入与绘制**：`SetParent` 将子窗口挂载到 `Shell_TrayWnd` / `Shell_SecondaryTrayWnd` 并定位在通知区域 / 时钟左侧，`WS_EX_LAYERED` + `UpdateLayeredWindow` 透明绘制文字；深浅色跟随任务栏注册表项 `SystemUsesLightTheme`，支持 Explorer 重启、休眠唤醒、显示器热插拔与 DPI 变化后的自动重建。
7. **自动更新检测**：通过 Windows 原生 `winhttp.dll`（自动复用系统代理与 SChannel TLS，无需静态引入 Go `net/http` / `crypto/tls`，显著减小可执行文件体积）访问 GitHub REST API `GET /repos/liper/thinkbook-tools/releases/latest` 获取最新正式 Release（自动排除草稿与预发布），解析 `tag_name` / `html_url` 后与当前 `appVersion` 做语义化版本比较；仅当远端版本更高时提示，并校验下载链接必须为 `https://github.com/` 后才调用 `ShellExecuteW` 打开。
8. **BIOS WMI 控制与安全探测**：通过纯 Go 手写 COM 调用 `root\wmi` 命名空间下的 `Lenovo_BiosSetting`（免管理员直读）、`Lenovo_GetBiosSelections`、`Lenovo_SetBiosSetting`、`Lenovo_DiscardBiosSettings` 与 `Lenovo_SaveBiosSettings`；优先使用 ThinkBook/Insyde 固件要求的分号结尾格式（`Item,Value;`）并自动兼容回退无分号格式；能力探测仅执行 `Set + Discard`（绝不写入 NVRAM），按 `SMBIOSBIOSVersion` 缓存至 `bios-capabilities.json`，并通过 `GetTickCount64` 绑定开机周期的 `bios-pending.json` 解决重启前 WMI 仍回读旧值的问题。
9. **显示色彩、杜比音效与键盘/感应联动**：内置屏 HDR 与动态刷新率基于 `DisplayConfigGet/SetDeviceInfo`，色彩配置基于 `mscms.dll` WCS 接口；杜比音效通过纯 Go 封装 `rpcrt4.dll` 直连 Dolby 服务 RPC；键盘背光使用 `\\.\EnergyDrv` IOCTL `0x83102144` 并配合 `VPCEventWatcher` 监听硬件事件实时刷新；SmartSense HPD 与键盘 OSD 通过读写对应服务配置与注册表实现。

## 注意事项与免责声明

- 若同时开启了联想电脑管家的开机自启服务（`LenovoPcManagerService`），重启后管家可能会将其保存的配置重新写回硬件；如完全使用本工具接管，建议关闭联想电脑管家的自启或卸载管家。
- 本项目通过公开及社区验证的 Win32 / ACPI / UEFI 接口与硬件通信，按「现状（AS IS）」提供，使用前请确认机型兼容性。

## License

[MIT](LICENSE)
