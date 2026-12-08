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

$ldflags = '-H=windowsgui -s -w'
$gitCmd = Get-Command git -ErrorAction SilentlyContinue
if ($gitCmd) {
    $exactTag = & $gitCmd.Source describe --tags --exact-match 2>$null
    if ($LASTEXITCODE -eq 0 -and $exactTag) {
        $ldflags = "$ldflags -X main.appVersion=$($exactTag.Trim())"
    }
}

& $goExe build -trimpath -ldflags $ldflags -o 'thinkbook-tools.exe' .
Write-Host "构建成功: $(Join-Path $PSScriptRoot 'thinkbook-tools.exe')" -ForegroundColor Green
