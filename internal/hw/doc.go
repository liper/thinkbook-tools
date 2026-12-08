//go:build windows

// Package hw 封装 ThinkBook 硬件与固件控制能力：
// 充电模式与电池健康（`\\.\EnergyDrv` IOCTL）、DYTC 性能模式与电源 Overlay、
// 内置屏刷新率、开盖开机（UEFI 变量 FBSWIF）以及插电/离电自动场景联动。
//
// 全部通过 Win32 API、WMI 与固件变量直连，不依赖联想电脑管家等宿主进程。
package hw
