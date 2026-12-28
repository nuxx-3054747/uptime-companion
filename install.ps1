# Installs the Uptime companion on Windows.
#
#   powershell -ExecutionPolicy Bypass -c "irm https://uptime.nuxx.lol/install.ps1 | iex"
#
# It downloads the release for this computer from
# https://github.com/nuxx-3054747/uptime-companion/releases, checks it against the release's
# checksums.txt, puts the one file in %LOCALAPPDATA%\Programs\uptime-companion and adds that
# folder to your PATH. Nothing runs as administrator, and nothing is started.
#
# Settings, all optional:
#   $env:UPTIME_COMPANION_VERSION = "v1.2.3"   a particular release instead of the latest
#   $env:UPTIME_COMPANION_DIR = "C:\some\dir"  where to put it

$ErrorActionPreference = "Stop"
$ProgressPreference = "SilentlyContinue" # the progress bar makes downloads far slower

$repo = "nuxx-3054747/uptime-companion"
$name = "uptime-companion"

# Windows PowerShell 5.1 may not offer TLS 1.2 unless asked.
[Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

$arch = switch ($env:PROCESSOR_ARCHITECTURE) {
    "AMD64" { "amd64" }
    "ARM64" { "arm64" }
    default {
        # 32-bit PowerShell on 64-bit Windows reports x86 here.
        switch ($env:PROCESSOR_ARCHITEW6432) {
            "AMD64" { "amd64" }
            "ARM64" { "arm64" }
            default { throw "There is no build for $env:PROCESSOR_ARCHITECTURE processors." }
        }
    }
}

$version = if ($env:UPTIME_COMPANION_VERSION) { $env:UPTIME_COMPANION_VERSION } else { "latest" }
$base = if ($version -eq "latest") {
    "https://github.com/$repo/releases/latest/download"
} else {
    "https://github.com/$repo/releases/download/$version"
}
$dir = if ($env:UPTIME_COMPANION_DIR) { $env:UPTIME_COMPANION_DIR } else { Join-Path $env:LOCALAPPDATA "Programs\$name" }
$archive = "${name}_windows_$arch.zip"

$tmp = Join-Path ([IO.Path]::GetTempPath()) ([IO.Path]::GetRandomFileName())
New-Item -ItemType Directory -Path $tmp | Out-Null
try {
    Write-Host "Downloading $archive ($version)"
    Invoke-WebRequest -UseBasicParsing -Uri "$base/$archive" -OutFile (Join-Path $tmp $archive)
    Invoke-WebRequest -UseBasicParsing -Uri "$base/checksums.txt" -OutFile (Join-Path $tmp "checksums.txt")

    $want = Get-Content (Join-Path $tmp "checksums.txt") |
        ForEach-Object { $parts = $_ -split "\s+"; if ($parts[1] -eq $archive) { $parts[0] } } |
        Select-Object -First 1
    if (-not $want) { throw "checksums.txt has no line for $archive" }
    $got = (Get-FileHash -Algorithm SHA256 (Join-Path $tmp $archive)).Hash.ToLower()
    if ($got -ne $want.ToLower()) {
        throw "The download doesn't match its checksum, so it wasn't installed (expected $want, got $got)"
    }
    Write-Host "Checksum matches: $got"

    Expand-Archive -Path (Join-Path $tmp $archive) -DestinationPath (Join-Path $tmp "out") -Force
    New-Item -ItemType Directory -Path $dir -Force | Out-Null
    $exe = Join-Path $dir "$name.exe"
    # Windows can't replace a running .exe, but it can rename it.
    if (Test-Path $exe) {
        Remove-Item "$exe.old" -Force -ErrorAction SilentlyContinue
        Move-Item $exe "$exe.old" -Force
    }
    Move-Item (Join-Path $tmp "out\$name.exe") $exe -Force
    Remove-Item "$exe.old" -Force -ErrorAction SilentlyContinue
} finally {
    Remove-Item $tmp -Recurse -Force -ErrorAction SilentlyContinue
}

Write-Host "Installed $(& $exe -version) in $dir"

$userPath = [Environment]::GetEnvironmentVariable("Path", "User")
if (-not (($userPath -split ";") -contains $dir)) {
    $newPath = if ($userPath) { "$userPath;$dir" } else { $dir }
    [Environment]::SetEnvironmentVariable("Path", $newPath, "User")
    $env:Path = "$env:Path;$dir"
    Write-Host "Added $dir to your PATH. Windows opened before now won't see it until reopened."
}

Write-Host ""
Write-Host "Start it with:  $name"
Write-Host "It shows a code to enter on the website, then keeps running while you play."
