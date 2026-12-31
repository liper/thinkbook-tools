# 架构与产品决策记录（ADR）

本文档记录 `thinkbook-tools` 演进过程中的关键技术决策、备选方案对比以及真机实测证据，供后续维护者与 AI Agent 查阅，避免反复推翻已验证的结论或踩回历史旧坑。

---

## ADR-001：坚持纯 Go 零外部依赖 + WebView2 按需子进程（不迁 Rust / GPUI）

- **状态**：已采纳并落地（2026-12）
- **背景**：曾评估过将整体重写为「Rust + GPUI 原生界面」以及「Rust 后端 + 复用现有 WebView2 前端」两种重构路径，并对 GPUI 进行了 Phase 0 真机验证。
- **实测证据（ThinkBook 14 G8+ IPH，Windows 11）**：
  1. **GPUI 方案否决原因**：
     - 实测 Win11 Acrylic / Mica / Tabbed 背景在 GPUI 窗口下深浅模式均未生效（表现为纯黑/纯白）；
     - 独立弹窗冷启动耗时 ~335ms，运行期内存占用仍达 ~86MB，相较 WebView2 并无决定性内存优势，反而大幅增加原生复杂 UI（自定义下拉、拖拽排序、弹窗、动画）的维护成本。
  2. **Rust 后端 + WebView2 前端方案回退原因**：
     - 虽然单 exe 体积可压缩到 ~1.1MB，但 Go 版本本身已零外部依赖、构建极快（~3 秒）、Win32/COM/WMI 维护成本更低，继续在 Go 代码库深挖体验与性能收益更高。
- **最终决策**：保持纯 Go（`CGO_ENABLED=0`、零第三方依赖）+ 托盘常驻 + 独立 WebView2 设置窗口按需子进程架构。

---

## ADR-002：设置窗口「冷启动并行预载 + 首帧双 rAF 现身 + 5 分钟隐藏保活」

- **状态**：已采纳并落地（`v2.3.4`）
- **背景**：纯按需子进程在每次点击托盘时都要重新冷启动 WebView2（500–800ms），且原有 `600ms` 兜底显示定时器会在页面尚未拿到首屏数据时提前显示窗口，导致用户明显看到“先出一个空框，再渲染页面”。
- **权衡对比**：
  - 永久隐藏常驻：二次打开 <20ms，但后台永久多占 60–90MB 内存；
  - 关闭即销毁：内存最低（~10MB），但连续操作时每次都要等冷启动。
- **最终决策（方案 A + B2）**：
  1. **冷启动并行预载**：调用 `webview2.CreateAsync` 的同一时刻后台并发跑 `collectUIState()`，就绪时直接内联注入 `window.__INITIAL_STATE__` 与 `window.__INITIAL_NOTICE__`，省掉首屏 RPC 往返；
  2. **消除空框闪现**：前端完成渲染后再经双 `requestAnimationFrame`（确保 DirectComposition 提交首帧）发送 `ready` 触发 `revealWindow()`，兜底定时器放宽至 `2500ms`；
  3. **5 分钟隐藏保活**：点击关闭按钮改为 `SW_HIDE` + `wv.SetVisible(false)`（暂停渲染与 5 秒轮询，主动修剪工作集），5 分钟内再次点击托盘通过 `ipcRevealMsg` 实现 `<20ms` 秒开；超时自动销毁进程回归 ~10MB 纯托盘状态；托盘退出或关机通过 `ipcForceCloseMsg` / `WM_ENDSESSION` 立即销毁。

---

## ADR-003：BIOS 设置采用「分号语法兼容 + 安全探测过滤 + 重启前叠加层」

- **状态**：已采纳并落地（`v2.3.3`）
- **背景**：在 ThinkBook 14 G8+（BIOS `SWCN24WW`）真机测试中暴露出三个典型固件差异：
  1. `Lenovo_BiosSetting` 可免管理员直读，但 `Lenovo_SetBiosSetting` 传 `"Item,Value"` 时全部返回 `Not Supported`，加上末尾分号 `"Item,Value;"` 后立即返回 `Success`；
  2. `Lenovo_GetBiosSelections` 实测可用，且 `WakeOnLan` 合法开启值为带空格的 `"AC Only"`（而非 ThinkPad 常见的 `"ACOnly"`）；
  3. `SaveBiosSettings` 提交成功后，重启前 `Lenovo_BiosSetting.CurrentSetting` 仍继续返回开机时的旧值，导致回读校验误判“未修改”。
- **最终决策**：
  1. **写语法双向兼容**：`SetBiosSetting` 优先发送 `"Item,Value;"`，遇 `Not Supported` / `Invalid Parameter` 回退 `"Item,Value"`；`SaveBiosSettings` 同步兼容 `""` 与 `";"`；
  2. **首次空白居中探测 + 按 BIOS 版本缓存**：未探测前 BIOS 页列表为空并在中央显示「立即探测」按钮；探测逐项调用 `GetBiosSelections + SetBiosSetting(相反值) + DiscardBiosSettings("")`（**绝不调用 `SaveBiosSettings`**），将可写结果与精确候选值写入 `bios-capabilities.json` 并绑定 `SMBIOSBIOSVersion`（升级 BIOS 自动失效重测），固件不支持修改的项自动隐藏；
  3. **开机周期待重启叠加层**：`bios-pending.json` 通过 `GetTickCount64()` 绑定本次开机周期，同时保存每项修改前的 `baseline` 与已提交的 `target`；重启前界面自动叠加目标状态、展示 `待重启生效` 标签并在顶部显示「立即重启」按钮；改回原值或系统重启后自动清除。

---

## ADR-004：统一应用内 WinUI 3 弹窗，淘汰非致命 Win32 `MessageBoxW`

- **状态**：已采纳并落地（`v2.3.3`）
- **背景**：此前 BIOS 修改与开盖开机在 UAC 之后还会连续弹出两次原生 Win32 `MessageBoxW`（确认框 + 结果框），托盘「电池健康详情」和程序重复启动提示也使用原生系统弹窗，与 WinUI 3 深色/亚克力界面严重割裂。
- **最终决策**：
  - 去掉 BIOS 修改前的二次确认框（UAC 本身已是显式授权），提权子进程全部静默运行（`SW_HIDE`）；
  - 新增跨进程提示通道 `internal/app/ui_notice.go`（`ui-notice.json` + 定向 `ipcReloadMsg`），由设置窗口以统一 WinUI 3 `ContentDialog`（`#appNoticeModal`）展示结果与错误（BIOS 保存成功弹窗附带「立即重启」按钮）；
  - 托盘「电池健康详情」直接打开设置页并弹出 `#batteryModal`；重复双击主程序直接激活/打开设置窗口；
  - 仅在尚无 WebView2 窗口的致命启动故障（托盘启动失败、WebView2 Runtime 缺失或建窗失败）保留系统 `MessageBoxW`。

---

## ADR-005：前端乐观更新必须配合「`optimisticLocks` + 后端 `statePushSeq`」防闪回

- **状态**：已采纳并落地（`v2.3.3`）
- **背景**：将普通硬件开关改为乐观更新 + 局部 patch 后，切换充电模式（如养护 ↔ 常规）会出现 `b → a → b` 闪回。根因是 EC 改充电状态会触发系统 `WM_POWERBROADCAST`，后台快照在 `SetBatteryMode` 尚未完全落盘前采到了旧值 `a` 并推回前端。
- **最终决策（双层防闪回）**：
  1. **后端代际丢弃**：`settingsWindow.statePushSeq` 在每次写 RPC 开始与结束时自增，任何采集期间序号过期的后台 `pushStateAsync()` 快照直接在 Go 层丢弃；
  2. **前端乐观锁 + 1.5s 保护窗**：请求飞行期间锁住目标态，成功后用服务端确认值保持 1500ms 保护窗，覆盖 `WM_POWERBROADCAST` 延迟回推；失败立即解锁回滚，手动「刷新状态」清空全部锁。

---

## ADR-006：后端 7 组并发采集 + 5 秒轻量遥测 + 托盘异步去重

- **状态**：已采纳并落地（`v2.3.3`–`v2.3.4`）
- **背景**：
  - 早期 `collectUIState()` 串行执行 18 项硬件/系统查询，且每 5 秒轮询重复枚举 53 个 BIOS WMI 实例并重写 `bios-cache.json`（每小时 720 次无意义 WMI + SSD 写入）；
  - 托盘 `refreshState()` 同步跑在 Win32 消息循环主线程上，Dolby RPC 或电池 IOCTL 抖动会阻塞右键菜单。
- **最终决策**：
  - 全量采集分为 7 组并发执行（`\\.\EnergyDrv` IOCTL 组内顺序防驱动冲突，其余跨子系统并行）；
  - 提权单模块回调走定向掩码（`reloadMaskBios` / `reloadMaskHPD` / `reloadMaskOSD` / `reloadMaskFlip`）+ `statePatch` 局部推送；
  - 5 秒定时轮询仅调用 `collectLiveTelemetryPatch()` 刷新动态遥测（电池/功率/温度、充放电与性能模式、背光、刷新率/HDR），跳过 BIOS WMI、Dolby RPC、WCS 色彩与 SCM 服务查询；
  - `SaveBiosCacheIfChanged` 仅在数据变化时落盘；
  - 托盘 `refreshStateAsync()` 改为 3 组并发 + 单飞去重后台协程，回主线程刷新图标，主线程零阻塞。

---

## ADR-007：前端 DOM 差量更新与交互保护

- **状态**：已采纳并落地（`v2.3.4`）
- **背景**：周期性推送若无条件重写 `innerHTML`，会在任务栏拖拽排序（`tbDrag`）时销毁被拖动节点、在 WinUI 下拉框展开（`openCombo`）时破坏选项、或在等待 BIOS UAC（`activeBiosBusyName`）时冲掉「执行中…」提示。
- **最终决策**：
  - 引入 `setHtmlIfChanged` 与 `setSelectOptionsIfChanged`，内容未变不碰 DOM，下拉展开期间不重建 `<option>`；
  - `tbDrag` 期间跳过 `#tbItemsList` 重建；`renderBiosPage` 重建后自动恢复 `activeBiosBusyName` 视觉态；
  - `applyState` 收拢 `syncAllWinUISelects()` 为单次调用，避免同帧 4 次重复同步。
