# Updates this dreambridge folder to the newest release. Run update.bat
# (double-click), or: powershell -ExecutionPolicy Bypass -File update.ps1 [-Yes]
#
# It replaces the program files only (dreambridge.exe, sdcpp\, the scripts and
# the READMEs); models\, logs\, outputs\ and settings.json stay. The files it
# replaces are kept in .update\previous\ until the next update.
# Stop dreambridge first: Windows cannot replace a running program.
param([switch]$Yes)

$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue' # the progress bar slows downloads down a lot in PowerShell 5
[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12

$api = $env:DREAMBRIDGE_UPDATE_API
if (-not $api) { $api = 'https://api.github.com/repos/olecve/dreambridge/releases?per_page=10' }
$platform = $env:DREAMBRIDGE_UPDATE_PLATFORM
if (-not $platform) { $platform = 'windows-x64-vulkan' }
$dir = $PSScriptRoot
$work = Join-Path $dir '.update'

function Fail($msg) {
    Write-Host "update: $msg" -ForegroundColor Red
    exit 1
}

# The install folder may have [ ] in its name, which PowerShell's path
# parameters take as wildcards: the helpers below use .NET or -LiteralPath.
function Download($url, $path) {
    $client = New-Object Net.WebClient
    try { $client.DownloadFile($url, $path) } finally { $client.Dispose() }
}
function Move-Literal($from, $to) {
    if ([IO.Directory]::Exists($from)) { [IO.Directory]::Move($from, $to) } else { [IO.File]::Move($from, $to) }
}
function Remove-Literal($path) {
    if (Test-Path -LiteralPath $path) { Remove-Item -LiteralPath $path -Recurse -Force }
}

$exe = Join-Path $dir 'dreambridge.exe'
if (-not (Test-Path -LiteralPath $exe)) { Fail "no dreambridge.exe in ${dir}: run this script from the dreambridge folder" }

# A running dreambridge or sd-server from this folder holds its files: Windows
# lets no one open a running program or its DLLs for writing. Asking the files
# works however the path is spelled (a short C:\Users\RUNNER~1 or the long name),
# which comparing process paths did not.
function Test-InUse($path) {
    try {
        $stream = [IO.File]::Open($path, 'Open', 'ReadWrite', 'None')
        $stream.Dispose()
        return $false
    } catch [IO.IOException] {
        return $true
    } catch {
        return $false # read-only or no access: not a sign that it runs
    }
}
$programs = @($exe)
$sdcpp = Join-Path $dir 'sdcpp'
if (Test-Path -LiteralPath $sdcpp) {
    $programs += Get-ChildItem -LiteralPath $sdcpp -File | Where-Object { $_.Extension -in '.exe', '.dll' } | ForEach-Object { $_.FullName }
}
$running = $programs | Where-Object { Test-InUse $_ }
if ($running) { Fail 'dreambridge is running from this folder: stop it (q in the dashboard), then run the update again' }

$current = ''
try { $current = ((& $exe -version) -split ' ')[1] } catch {}
Write-Host "Installed: $current"

Write-Host 'Checking for a newer release...'
try {
    $releases = Invoke-RestMethod -Uri $api -Headers @{ Accept = 'application/vnd.github+json' } -UseBasicParsing
} catch {
    Fail "could not reach GitHub; check the connection and try again ($($_.Exception.Message))"
}
$releases = @($releases)
if ($releases.Count -eq 0) { Fail 'no releases found' }
$latest = $releases[0] # the newest comes first, pre-releases included
$tag = $latest.tag_name
Write-Host "Newest:    $tag"
if ($tag -eq $current) {
    Write-Host 'Already up to date.'
    exit 0
}

$name = "dreambridge-$tag-$platform"
$zipAsset = $latest.assets | Where-Object { $_.name -eq "$name.zip" } | Select-Object -First 1
$sumsAsset = $latest.assets | Where-Object { $_.name -eq 'SHA256SUMS' } | Select-Object -First 1
if (-not $zipAsset) { Fail "release $tag has no $name.zip" }
if (-not $sumsAsset) { Fail "release $tag has no SHA256SUMS to check the download against" }

if (-not $Yes) {
    $mb = [math]::Round($zipAsset.size / 1MB)
    $answer = Read-Host "Download and install $tag ($mb MB)? [y/N]"
    if ($answer -notmatch '^(y|yes)$') {
        Write-Host 'Not updated.'
        exit 0
    }
}

[void][IO.Directory]::CreateDirectory($work)
# One update at a time: two would share .update\. The lock file stays open,
# shared with no one, until this script ends; Windows closes it then, even
# when the script was killed, so a lock never outlives its update.
try {
    $lock = [IO.File]::Open((Join-Path $work 'lock'), 'OpenOrCreate', 'ReadWrite', 'None')
} catch {
    Fail 'another update of this folder is running; wait for it to finish'
}
$zip = Join-Path $work "$name.zip"
$sums = Join-Path $work 'SHA256SUMS'
Write-Host "Downloading $name.zip..."
try {
    Download $zipAsset.browser_download_url "$zip.part"
    Download $sumsAsset.browser_download_url $sums
} catch {
    Fail "the download failed; run the update again ($($_.Exception.Message))"
}
$want = ''
foreach ($line in Get-Content -LiteralPath $sums) {
    $parts = $line -split '\s+'
    if ($parts.Count -ge 2 -and $parts[1] -eq "$name.zip") { $want = $parts[0] }
}
# .NET directly, not Get-FileHash or Expand-Archive: those live in modules
# that fail to load when PowerShell 7 started this Windows PowerShell.
$stream = [IO.File]::OpenRead("$zip.part")
try {
    $got = [BitConverter]::ToString([Security.Cryptography.SHA256]::Create().ComputeHash($stream)) -replace '-', ''
} finally {
    $stream.Dispose()
}
if (-not $want -or $want -ne $got) { # -ne ignores case: the sums are lower case, the hash upper
    Remove-Literal "$zip.part"
    Fail 'the download does not match SHA256SUMS; nothing was changed'
}
Remove-Literal $zip
Move-Literal "$zip.part" $zip

$newRoot = Join-Path $work 'new'
Remove-Literal $newRoot
try {
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    [IO.Compression.ZipFile]::ExtractToDirectory($zip, $newRoot)
} catch {
    Fail "could not unpack $name.zip; nothing was changed"
}
$new = Join-Path $newRoot $name
if (-not (Test-Path -LiteralPath (Join-Path $new 'dreambridge.exe'))) { Fail "$name.zip has no dreambridge.exe; nothing was changed" }

# Move the old program files aside, then the new ones in. If a move fails (a
# file held open by another program, an antivirus scan), put back what was
# moved, so the folder is never half old and half new, and keep the last good
# backup (.update\previous) until the new one is complete.
$previous = Join-Path $work 'previous'
$backup = Join-Path $work 'previous.new'
Remove-Literal $backup
[void][IO.Directory]::CreateDirectory($backup)
$swapped = @()
$failed = $null
foreach ($item in Get-ChildItem -LiteralPath $new -Force) {
    if (@('models', 'logs', 'outputs', 'settings.json') -contains $item.Name) { continue }
    $target = Join-Path $dir $item.Name
    $existed = Test-Path -LiteralPath $target
    $swapped += [pscustomobject]@{ Name = $item.Name; Existed = $existed }
    try {
        if ($existed) { Move-Literal $target (Join-Path $backup $item.Name) }
        Move-Literal $item.FullName $target
    } catch {
        $e = $_.Exception
        if ($e.InnerException) { $e = $e.InnerException } # .NET errors come wrapped
        $failed = "$($item.Name) ($($e.Message))"
        break
    }
}
if ($failed) {
    $restored = $true
    foreach ($s in $swapped) {
        $target = Join-Path $dir $s.Name
        $old = Join-Path $backup $s.Name
        try {
            if (Test-Path -LiteralPath $old) { # moved aside: the old one goes back
                Remove-Literal $target
                Move-Literal $old $target
            } elseif (-not $s.Existed) { # new in this release: take it out again
                Remove-Literal $target
            }
        } catch {
            $restored = $false
        }
    }
    if ($restored) { Fail "could not replace $failed; the previous version was put back, nothing changed" }
    Fail "could not replace $failed, nor put everything back: the old files are in .update\previous.new"
}
Remove-Literal $previous
Move-Literal $backup $previous
foreach ($p in $newRoot, $zip, $sums) { Remove-Literal $p }

Write-Host "Updated to $tag. The previous version is in .update\previous\."
Write-Host 'Start it again with dreambridge.exe'
