param(
    [string]$Version = "",
    [switch]$AddToPath
)

$ErrorActionPreference = "Stop"
[Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

$ScriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$ManifestPath = Join-Path (Split-Path -Parent $ScriptDir) ".claude-plugin\plugin.json"

if (-not $Version -and (Test-Path $ManifestPath)) {
    $manifest = Get-Content -Raw $ManifestPath | ConvertFrom-Json
    if ($manifest.version) {
        $Version = [string]$manifest.version
    }
}

if (-not $Version) {
    $release = Invoke-RestMethod -Uri "https://api.github.com/repos/zinin/atlctl/releases/latest"
    $Version = [string]$release.tag_name
}

$Version = $Version.TrimStart("v")
if (-not $Version) {
    throw "Could not determine atlctl version to install."
}

switch ($env:PROCESSOR_ARCHITECTURE) {
    "AMD64" { $Arch = "amd64" }
    "ARM64" { $Arch = "arm64" }
    default { throw "Unsupported architecture: $($env:PROCESSOR_ARCHITECTURE)" }
}

$BaseUrl = if ($env:ATLCTL_INSTALL_BASE_URL) { $env:ATLCTL_INSTALL_BASE_URL.TrimEnd("/") } else { "https://github.com/zinin/atlctl/releases/download" }
$Archive = "atlctl_${Version}_windows_${Arch}.zip"
$ArchiveUrl = "${BaseUrl}/v${Version}/${Archive}"
$ChecksumsUrl = "${BaseUrl}/v${Version}/checksums.txt"

$TmpDir = Join-Path ([System.IO.Path]::GetTempPath()) ("atlctl-install-" + [System.Guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Path $TmpDir | Out-Null

try {
    $ArchivePath = Join-Path $TmpDir $Archive
    $ChecksumsPath = Join-Path $TmpDir "checksums.txt"

    Invoke-WebRequest -Uri $ArchiveUrl -OutFile $ArchivePath -UseBasicParsing
    Invoke-WebRequest -Uri $ChecksumsUrl -OutFile $ChecksumsPath -UseBasicParsing

    $Expected = $null
    foreach ($line in Get-Content $ChecksumsPath) {
        $parts = $line.Trim() -split "\s+", 2
        if ($parts.Length -eq 2 -and ($parts[1].TrimStart("*") -eq $Archive)) {
            $Expected = $parts[0].ToLowerInvariant()
            break
        }
    }
    if (-not $Expected) {
        throw "Checksum entry for $Archive not found in checksums.txt."
    }

    if (Get-Command Get-FileHash -ErrorAction SilentlyContinue) {
        $Actual = (Get-FileHash -Path $ArchivePath -Algorithm SHA256).Hash.ToLowerInvariant()
    } else {
        $sha = [System.Security.Cryptography.SHA256]::Create()
        $stream = [System.IO.File]::OpenRead($ArchivePath)
        try {
            $hashBytes = $sha.ComputeHash($stream)
        } finally {
            $stream.Dispose()
            $sha.Dispose()
        }
        $Actual = ([System.BitConverter]::ToString($hashBytes) -replace "-", "").ToLowerInvariant()
    }
    if ($Actual -ne $Expected) {
        throw "SHA-256 checksum mismatch for $Archive (expected $Expected, got $Actual)."
    }

    if (Get-Command Expand-Archive -ErrorAction SilentlyContinue) {
        Expand-Archive -Path $ArchivePath -DestinationPath $TmpDir -Force
    } else {
        Add-Type -AssemblyName System.IO.Compression.FileSystem
        [System.IO.Compression.ZipFile]::ExtractToDirectory($ArchivePath, $TmpDir)
    }
    $BinSrc = Join-Path $TmpDir "atlctl.exe"
    if (-not (Test-Path $BinSrc)) {
        throw "atlctl.exe not found in archive $Archive."
    }

    $InstallDir = Join-Path $env:USERPROFILE ".local\bin"
    New-Item -ItemType Directory -Path $InstallDir -Force | Out-Null
    $Dest = Join-Path $InstallDir "atlctl.exe"
    $TmpDest = Join-Path $InstallDir ("atlctl.exe.tmp." + [System.Guid]::NewGuid().ToString("N"))
    Copy-Item -Path $BinSrc -Destination $TmpDest -Force
    Move-Item -Path $TmpDest -Destination $Dest -Force

    Write-Output "installed atlctl $Version to $Dest"

    $UserPath = [Environment]::GetEnvironmentVariable("Path", "User")
    $PathEntries = if ($UserPath) { $UserPath -split ";" } else { @() }
    if ($PathEntries -notcontains $InstallDir) {
        if ($AddToPath) {
            $NewPath = if ($UserPath) { "$UserPath;$InstallDir" } else { $InstallDir }
            [Environment]::SetEnvironmentVariable("Path", $NewPath, "User")
            Write-Output "added $InstallDir to user PATH (open a new shell or call $Dest directly in this session)"
        } else {
            Write-Output "note: $InstallDir is not in PATH; re-run with -AddToPath or invoke $Dest directly"
        }
    }
} finally {
    Remove-Item -Recurse -Force $TmpDir -ErrorAction SilentlyContinue
}
