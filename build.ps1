$ErrorActionPreference = 'Stop'

$goCmd = Get-Command go -ErrorAction SilentlyContinue
if (-not $goCmd) {
    $fallback = @(
        'C:\Program Files\Go\bin\go.exe',
        'C:\Go\bin\go.exe',
        "$env:LOCALAPPDATA\Programs\Go\bin\go.exe"
    ) | Where-Object { Test-Path $_ } | Select-Object -First 1

    if ($fallback) {
        $goExe = $fallback
    } else {
        Write-Error "未检测到 Go，请先安装 Go（例如运行: winget install GoLang.Go）后再执行本脚本。"
        exit 1
    }
} else {
    $goExe = $goCmd.Source
}

$env:GOOS = 'windows'
$env:GOARCH = 'amd64'
$env:CGO_ENABLED = '0'

& $goExe build -trimpath -ldflags '-H=windowsgui -s -w' -o 'thinkbook-tools.exe' .
Write-Host "构建成功: $(Join-Path $PSScriptRoot 'thinkbook-tools.exe')" -ForegroundColor Green
