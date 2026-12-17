$ErrorActionPreference = 'Stop'

# 右键“使用 PowerShell 运行”时当前目录通常不是脚本目录，先切换到项目根目录。
Set-Location -LiteralPath $PSScriptRoot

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
$ver = $null
$gitCmd = Get-Command git -ErrorAction SilentlyContinue
if ($gitCmd) {
    $prevErrorAction = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    $exactTag = & $gitCmd.Source describe --tags --exact-match 2>$null
    $tagExit = $LASTEXITCODE
    $ErrorActionPreference = $prevErrorAction
    if ($tagExit -eq 0 -and $exactTag) {
        $ver = $exactTag.Trim()
        $ldflags = "$ldflags -X thinkbook-tools/internal/app.appVersion=$ver"
    }
}
if (-not $ver) {
    $versionFile = Join-Path $PSScriptRoot 'internal\app\version.go'
    if (Test-Path $versionFile) {
        $match = Select-String -Path $versionFile -Pattern 'var\s+appVersion\s*=\s*"([^"]+)"' | Select-Object -First 1
        if ($match -and $match.Matches.Count -gt 0) {
            $ver = $match.Matches[0].Groups[1].Value
        }
    }
}
if (-not $ver) {
    $ver = 'dev'
}

$exeName = "thinkbook-tools-$ver.exe"
$exePath = Join-Path $PSScriptRoot $exeName
& $goExe build -trimpath -ldflags $ldflags -o $exePath .
Write-Host "构建成功: $exePath" -ForegroundColor Green
