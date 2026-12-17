//go:build windows

package main

// appVersion 默认版本号（与发布 tag 同步；CI 或 build.ps1 在 tag 构建时会通过 -ldflags "-X main.appVersion=..." 注入精确 tag）。
var appVersion = "v1.8.2.beta"
