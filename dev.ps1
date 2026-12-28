param(
    [ValidateSet('ui', 'tray')]
    [string]$Mode = 'ui',

    [ValidateSet('power', 'display', 'input', 'bios', 'scene', 'taskbar', 'reminder', 'system')]
    [string]$Page = 'power',

    [switch]$NoWatch
)

$ErrorActionPreference = 'Stop'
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
        Write-Error "未检测到 Go，请先安装 Go 后再运行开发模式。"
        exit 1
    }
} else {
    $goExe = $goCmd.Source
}

$env:GOOS = 'windows'
$env:GOARCH = 'amd64'
$env:CGO_ENABLED = '0'

$uiFile = Join-Path $PSScriptRoot 'internal\app\webui\index.html'
$env:THINKBOOK_DEV_UI = $uiFile
$env:THINKBOOK_WEBVIEW2_DEVTOOLS = '1'

$devDir = Join-Path $env:TEMP 'thinkbook-tools-dev'
New-Item -ItemType Directory -Force -Path $devDir | Out-Null
$script:buildSeq = 0
$script:childProc = $null

function Build-DevExe {
    $script:buildSeq++
    $outExe = Join-Path $devDir ("thinkbook-tools-dev-{0}.exe" -f $script:buildSeq)
    $sw = [System.Diagnostics.Stopwatch]::StartNew()
    & $goExe build -o $outExe .
    $code = $LASTEXITCODE
    $sw.Stop()
    if ($code -ne 0) {
        Write-Host ("[dev {0}] Go 编译失败 ({1}ms)，保持当前进程并等待修复..." -f (Get-Date -Format 'HH:mm:ss'), $sw.ElapsedMilliseconds) -ForegroundColor Red
        return $null
    }
    Write-Host ("[dev {0}] Go 编译成功 ({1}ms)" -f (Get-Date -Format 'HH:mm:ss'), $sw.ElapsedMilliseconds) -ForegroundColor Green
    return $outExe
}

function Stop-DevProcess {
    if ($null -eq $script:childProc) {
        return
    }
    try {
        if (-not $script:childProc.HasExited) {
            [void]$script:childProc.CloseMainWindow()
            if (-not $script:childProc.WaitForExit(1500)) {
                $script:childProc.Kill()
                [void]$script:childProc.WaitForExit(1500)
            }
        }
    } catch {
        # 忽略已退出进程异常
    }
    $script:childProc = $null
}

function Start-DevProcess([string]$exePath) {
    $argList = @()
    if ($Mode -eq 'ui') {
        $argList = @('ui', $Page)
    }
    $psi = New-Object System.Diagnostics.ProcessStartInfo
    $psi.FileName = $exePath
    $psi.WorkingDirectory = $PSScriptRoot
    $psi.UseShellExecute = $false
    if ($argList.Count -gt 0) {
        $psi.Arguments = ($argList -join ' ')
    }
    $script:childProc = [System.Diagnostics.Process]::Start($psi)
    # 清理旧版本临时 exe
    Get-ChildItem -Path $devDir -Filter 'thinkbook-tools-dev-*.exe' -ErrorAction SilentlyContinue |
        Where-Object { $_.FullName -ne $exePath } |
        ForEach-Object { Remove-Item -LiteralPath $_.FullName -Force -ErrorAction SilentlyContinue }
}

function Get-GoSnapshot {
    $files = Get-ChildItem -Path $PSScriptRoot -Recurse -File -Include '*.go', 'go.mod' -ErrorAction SilentlyContinue |
        Where-Object { $_.FullName -notmatch '\\\.git\\' -and $_.Name -notlike '*_test.go' }
    $map = @{}
    foreach ($f in $files) {
        $map[$f.FullName] = "$($f.LastWriteTimeUtc.Ticks):$($f.Length)"
    }
    return $map
}

function Test-SnapshotChanged($prev, $curr) {
    if ($prev.Count -ne $curr.Count) {
        return $true
    }
    foreach ($k in $curr.Keys) {
        if (-not $prev.ContainsKey($k) -or $prev[$k] -ne $curr[$k]) {
            return $true
        }
    }
    return $false
}

Write-Host "========================================" -ForegroundColor Cyan
Write-Host ("ThinkBook Tools 开发模式  Mode={0}  Page={1}" -f $Mode, $Page) -ForegroundColor Cyan
Write-Host "  • 修改 internal\app\webui\index.html -> WebView2 毫秒级热重载（不重启窗口）" -ForegroundColor DarkCyan
if (-not $NoWatch) {
    Write-Host "  • 修改任意 *.go 文件               -> 自动增量重编并重启预览窗口" -ForegroundColor DarkCyan
}
Write-Host "  • 已开启 F12 / 右键审查元素（DevTools），与正式版托盘窗口互相隔离" -ForegroundColor DarkCyan
Write-Host "  • 关闭预览窗口或按 Ctrl+C 退出开发模式" -ForegroundColor DarkCyan
Write-Host "========================================" -ForegroundColor Cyan

$exe = Build-DevExe
if (-not $exe) {
    exit 1
}

try {
    Start-DevProcess $exe

    if ($NoWatch) {
        $script:childProc.WaitForExit()
        exit $script:childProc.ExitCode
    }

    $lastSnap = Get-GoSnapshot
    while ($true) {
        Start-Sleep -Milliseconds 400

        if ($null -ne $script:childProc -and $script:childProc.HasExited) {
            Write-Host ("[dev {0}] 预览窗口已关闭，退出开发模式。" -f (Get-Date -Format 'HH:mm:ss')) -ForegroundColor Yellow
            break
        }

        $currSnap = Get-GoSnapshot
        if (Test-SnapshotChanged $lastSnap $currSnap) {
            $lastSnap = $currSnap
            # 防抖：等待编辑器连续保存完成
            Start-Sleep -Milliseconds 150
            $lastSnap = Get-GoSnapshot
            Write-Host ("[dev {0}] 检测到 Go 代码变更，正在增量重编..." -f (Get-Date -Format 'HH:mm:ss')) -ForegroundColor Cyan
            $newExe = Build-DevExe
            if ($newExe) {
                Stop-DevProcess
                Start-DevProcess $newExe
            }
        }
    }
} finally {
    Stop-DevProcess
}
