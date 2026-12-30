param(
    [Parameter(Mandatory = $true)]
    [string]$Tag,

    [string]$OutputPath = 'RELEASE_NOTES.md',

    [string]$Repo = ''
)

# 从 Git 提交记录生成 GitHub Release 更新日志（供 .github/workflows/release.yml 调用）。
# 规则：
#   1. 若 tag 附注除 tag 名外还有文字，则作为摘要放在最前（可用 git tag -a vX.Y.Z -m "摘要"）；
#   2. 取「上一个 v* tag 到当前 tag」之间的非合并提交，按 Conventional Commits 前缀分组：
#      feat -> 新功能；fix -> 问题修复；perf/refactor -> 优化改进；其余 -> 其他变更；
#   3. 末尾追加下载链接与 Full Changelog（compare）链接。

$ErrorActionPreference = 'Stop'
Set-Location -LiteralPath $PSScriptRoot

function Invoke-Git {
    param([string[]]$GitArgs)
    $prevEap = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    try {
        $out = & git @GitArgs 2>$null
        $code = $LASTEXITCODE
    } finally {
        $ErrorActionPreference = $prevEap
    }
    return [pscustomobject]@{
        Lines = @($out)
        Code  = $code
    }
}

$tag = $Tag.Trim()
$verify = Invoke-Git @('rev-parse', '-q', '--verify', "refs/tags/$tag")
if ($verify.Code -ne 0) {
    throw "未找到 Git 标签: $tag（请先执行 git fetch --tags）"
}

if (-not $Repo) {
    $remote = Invoke-Git @('remote', 'get-url', 'origin')
    if ($remote.Code -eq 0 -and $remote.Lines.Count -gt 0) {
        $url = [string]$remote.Lines[0]
        if ($url -match 'github\.com[:/](?<slug>[^/\s]+/[^/\s]+?)(?:\.git)?$') {
            $Repo = $Matches['slug']
        }
    }
}
$Repo = $Repo.Trim().Trim('/')

# 上一个版本 tag（当前 tag 的父提交可达的最近 v* 标签）
$prevTag = $null
$prevDesc = Invoke-Git @('describe', '--tags', '--abbrev=0', '--match', 'v*', "$tag^")
if ($prevDesc.Code -eq 0 -and $prevDesc.Lines.Count -gt 0 -and ([string]$prevDesc.Lines[0]).Trim()) {
    $prevTag = ([string]$prevDesc.Lines[0]).Trim()
}

# tag 附注摘要：仅当 refs/tags/<tag> 仍为附注标签对象时读取（轻量标签的 %(contents) 是提交信息，不可当摘要）
$tagObjectType = ''
$typeRes = Invoke-Git @('cat-file', '-t', "refs/tags/$tag")
if ($typeRes.Code -eq 0 -and $typeRes.Lines.Count -gt 0) {
    $tagObjectType = ([string]$typeRes.Lines[0]).Trim()
}
$summaryLines = @()
if ($tagObjectType -eq 'tag') {
    $annot = Invoke-Git @('for-each-ref', "refs/tags/$tag", '--format=%(contents)')
    if ($annot.Code -eq 0) {
        $summaryLines = @($annot.Lines | Where-Object { $_.Trim() -ne '' -and $_.Trim() -ne $tag })
    }
}

$order = @('新功能', '问题修复', '优化改进', '其他变更')
$icons = @{ '新功能' = '✨'; '问题修复' = '🐛'; '优化改进' = '⚡'; '其他变更' = '🔧' }
$groups = @{}
foreach ($key in $order) {
    $groups[$key] = New-Object 'System.Collections.Generic.List[string]'
}
$typeMap = @{
    'feat'     = '新功能'
    'fix'      = '问题修复'
    'perf'     = '优化改进'
    'refactor' = '优化改进'
}

$range = "$tag"
if ($prevTag) {
    $range = "$prevTag..$tag"
}
$log = Invoke-Git @('log', '--no-merges', '--reverse', '--pretty=format:%H%x09%s', $range)

foreach ($line in @($log.Lines)) {
    $text = [string]$line
    if (-not $text.Trim()) { continue }

    $parts = $text -split "`t", 2
    $sha = ([string]$parts[0]).Trim()
    $subject = ''
    if ($parts.Count -gt 1) {
        $subject = ([string]$parts[1]).Trim()
    }
    if (-not $subject) { $subject = $sha }

    $type = 'other'
    $desc = $subject
    $m = [regex]::Match($subject, '^(?<type>[A-Za-z]+)(?:\((?<scope>[^)]*)\))?!?:\s*(?<desc>.+)$')
    if ($m.Success) {
        $type = $m.Groups['type'].Value.ToLowerInvariant()
        $desc = $m.Groups['desc'].Value.Trim()
    }

    # 去掉提交信息末尾附带的版本号，例如 "(v2.3.2)"
    $desc = [regex]::Replace($desc, '\s*[（(]\s*v?\d+(?:\.\d+)+(?:[-.]\w+)*\s*[)）]\s*$', '').Trim()
    if (-not $desc) { $desc = $subject }

    $entry = "- $desc"
    if ($Repo -and $sha.Length -ge 7) {
        $short = $sha.Substring(0, 7)
        $entry += " ([$short](https://github.com/$Repo/commit/$sha))"
    }

    $key = $typeMap[$type]
    if (-not $key) { $key = '其他变更' }
    $groups[$key].Add($entry)
}

$sb = New-Object System.Text.StringBuilder

if ($summaryLines.Count -gt 0) {
    [void]$sb.AppendLine(($summaryLines -join "`n").Trim())
    [void]$sb.AppendLine()
}

foreach ($key in $order) {
    if ($groups[$key].Count -eq 0) { continue }
    [void]$sb.AppendLine("### $($icons[$key]) $key")
    [void]$sb.AppendLine()
    foreach ($entry in $groups[$key]) {
        [void]$sb.AppendLine($entry)
    }
    [void]$sb.AppendLine()
}

if ($sb.Length -eq 0) {
    [void]$sb.AppendLine('本版本为常规维护更新。')
    [void]$sb.AppendLine()
}

if ($Repo) {
    $exeName = "thinkbook-tools-$tag.exe"
    [void]$sb.AppendLine('---')
    [void]$sb.AppendLine()
    [void]$sb.AppendLine("**下载**：[$exeName](https://github.com/$Repo/releases/download/$tag/$exeName) · [SHA256SUMS.txt](https://github.com/$Repo/releases/download/$tag/SHA256SUMS.txt)")
    if ($prevTag) {
        [void]$sb.AppendLine()
        [void]$sb.AppendLine("**完整变更**：[$prevTag...$tag](https://github.com/$Repo/compare/$prevTag...$tag)")
    }
}

$fullPath = $OutputPath
if (-not [System.IO.Path]::IsPathRooted($fullPath)) {
    $fullPath = Join-Path (Get-Location).Path $fullPath
}
$parent = Split-Path -Parent $fullPath
if ($parent -and -not (Test-Path -LiteralPath $parent)) {
    New-Item -ItemType Directory -Force -Path $parent | Out-Null
}

$notes = $sb.ToString().Replace("`r`n", "`n").TrimEnd() + "`n"
$utf8NoBom = New-Object System.Text.UTF8Encoding($false)
[System.IO.File]::WriteAllText($fullPath, $notes, $utf8NoBom)

Write-Host "已生成更新日志: $fullPath"
Write-Host '---------- RELEASE NOTES ----------'
Write-Host $notes
