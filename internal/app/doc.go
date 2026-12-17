//go:build windows

// Package app 实现 thinkbook-tools 的命令行子命令、系统托盘、浮层面板与任务栏监控逻辑。
// 入口 Run 由根目录 main 包调用：不带参数启动托盘常驻，带子命令时执行一次性查询或切换并退出。
package app
