//go:build windows

// Command thinkbook-tools 是面向联想 ThinkBook / IdeaPad / Yoga 笔记本的
// 零依赖原生托盘与命令行工具，直接读写 AcpiVpc.sys（`\\.\EnergyDrv`）驱动的
// 充电模式、性能模式、关机 USB 供电与开盖开机状态，并提供电池健康、
// 内置屏刷新率与插拔电自动联动。
//
// 用法：不带参数启动托盘常驻；带子命令时执行一次性查询或切换并退出。
// 具体命令见 `-h` 输出与 README。
package main
