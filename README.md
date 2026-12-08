# ThinkBook Tools

![Platform](https://img.shields.io/badge/platform-Windows%2010%2F11-0078D6)
![Go](https://img.shields.io/badge/Go-1.21%2B-00ADD8)
![License](https://img.shields.io/badge/license-MIT-green)

专为联想 ThinkBook / IdeaPad / Yoga 等使用 `AcpiVpc.sys`（`\\.\EnergyDrv`）驱动的笔记本设计的**零依赖、纯 Go 原生 Windows 系统托盘与命令行工具**，无需安装或常驻联想电脑管家 / Lenovo Vantage，即可随时切换充电模式与性能模式。

## 界面预览

| 托盘右键主菜单 | 展开二级子菜单 |
| :---: | :---: |
| <img src="assets/tray-menu.webp" alt="托盘右键主菜单" width="240" /> | <img src="assets/tray-submenu.webp" alt="充电模式二级菜单" width="460" /> |

## 功能特性

- **零外部依赖、零 CGO、无需管理员权限**：仅使用 Go 标准库调用 Win32 API，单文件 `.exe`，内存占用极低。
- **高分屏原生清晰渲染**：内置 Per-Monitor V2 DPI 感知与 ComCtl32 v6 清单，在 150% / 200% 及多屏混合缩放环境下托盘菜单与图标均原生锐利显示。
- **分类动态图标与精简二级菜单**：
  - **应用主图标**：ThinkBook 风格深色能量徽章（内嵌多分辨率 `.exe` 图标、托盘与状态行一致展示）
  - **充电模式**（二级菜单，电池状态图标）：养护模式（限充）/ 常规模式（满充）/ 智能快充
  - **性能模式**（二级菜单，动态仪表盘图标）：节能模式 / 智能模式 / 性能模式
- **自动状态同步**：每 15 秒及插拔电源 / 睡眠唤醒时自动回读硬件状态；支持 Explorer 重启后自动恢复托盘图标。
- **内置开机自启**：勾选菜单「开机自启」即可写入当前用户注册表 `HKCU\...\Run`，无需管理员权限。
- **命令行模式**：支持脚本或快捷键快速查询与切换。

## 适用环境

- **操作系统**：Windows 10 / Windows 11（`amd64`）
- **驱动前提**：系统已安装联想 `Lenovo ACPI Virtual Power Controller`（`AcpiVpc.sys` / `\\.\EnergyDrv`）驱动（Windows Update 或联想官方电源管理驱动提供）。
- **已实测机型**：ThinkBook 14 G8+ IPH（理论上兼容绝大多数使用 `AcpiVpc.sys` 与 DYTC 固件接口的 ThinkBook / IdeaPad / Yoga 机型）。

## 使用方法

### 1. 系统托盘模式

直接双击运行 `thinkbook-tools.exe`，点击任务栏右下角托盘图标即可通过二级菜单切换充电模式与性能模式。

### 2. 命令行模式

因编译为无黑框 GUI 程序（`-H=windowsgui`），在 PowerShell 中如需回显输出可配合 `| Out-String`：

```powershell
# 查看当前充电模式、性能模式与电池电量
.\thinkbook-tools.exe status | Out-String

# 切换充电模式
.\thinkbook-tools.exe conservation | Out-String   # 养护模式（限充）
.\thinkbook-tools.exe normal | Out-String         # 常规模式（满充）
.\thinkbook-tools.exe rapid | Out-String          # 智能快充

# 切换性能模式
.\thinkbook-tools.exe quiet | Out-String          # 节能模式
.\thinkbook-tools.exe balanced | Out-String       # 智能模式
.\thinkbook-tools.exe performance | Out-String    # 性能模式
```

## 从源码编译

需要 Go 1.21+（可通过 `winget install GoLang.Go` 安装）：

```powershell
# 方式一：执行构建脚本
.\build.ps1

# 方式二：直接编译（自动链接 resource_windows_amd64.syso 中的图标与清单）
$env:GOOS='windows'; $env:GOARCH='amd64'; $env:CGO_ENABLED='0'
go build -trimpath -ldflags "-H=windowsgui -s -w" -o thinkbook-tools.exe .
```

如修改了 [icon.go](icon.go) 中的应用图标或 [icon_test.go](icon_test.go) 中的应用清单，可通过以下命令重新生成内嵌资源文件：

```powershell
$env:GENERATE_SYSO='1'; go test -v -run TestAppIconSyso .; Remove-Item Env:GENERATE_SYSO
```

## 项目结构

```text
.
├── main.go                     # 程序入口与 CLI 子命令
├── tray.go                     # 系统托盘与二级菜单交互
├── energy.go / energy_test.go  # 充电模式控制（EnergyDrv IOCTL 0x831020F8）
├── performance.go / *_test.go  # 性能模式双路联动（Power Overlay + DYTC 0x8310213C）
├── icon.go / icon_test.go      # 矢量超采样图标绘制与 .syso 资源生成
├── dpi.go / dpi_test.go        # Per-Monitor V2 高 DPI 感知初始化
├── autostart.go                # 当前用户开机自启管理
├── resource_windows_amd64.syso # 内嵌多分辨率应用图标与 ComCtl32 v6 / DPI 清单
├── assets/                     # README 界面预览截图
├── build.ps1                   # Windows 构建脚本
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

## 注意事项与免责声明

- 若同时开启了联想电脑管家的开机自启服务（`LenovoPcManagerService`），重启后管家可能会将其保存的配置重新写回硬件；如完全使用本工具接管，建议关闭联想电脑管家的自启或卸载管家。
- 本项目通过公开及社区验证的 Win32 / ACPI 驱动接口与硬件通信，按「现状（AS IS）」提供，使用前请确认机型兼容性。

## License

[MIT](LICENSE)
