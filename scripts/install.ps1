# 703070 agent installer for Windows (PowerShell)
#   powershell -NoProfile -ExecutionPolicy Bypass -c "irm https://api.703070.xyz/agent/install.ps1 | iex"
$ErrorActionPreference = "Stop"

$App = "703070"
$RepoBase = "https://github.com/ujujkm337/703070-agent/releases/latest/download"
$InstallDir = if ($env:AGENT_INSTALL_DIR) { $env:AGENT_INSTALL_DIR } else { Join-Path $env:LOCALAPPDATA "703070\bin" }

# Architecture: prefer amd64 builds; arm64 Windows is rare for this tool.
$Arch = "amd64"
if ($env:PROCESSOR_ARCHITECTURE -match "ARM64") { $Arch = "amd64" } # x64 build runs under ARM64 emulation; no native arm64 Windows build
$BinName = "${App}_windows_${Arch}.exe"

$Tmp = Join-Path $env:TEMP "703070-install"
New-Item -ItemType Directory -Force -Path $Tmp | Out-Null

try {
    if ($env:AGENT_BINARY_URL) {
        $DownloadUrl = $env:AGENT_BINARY_URL
        $ExpectedSha = $null
    } else {
        $DownloadUrl = "$RepoBase/$BinName"
        $ExpectedSha = $null
        try {
            $Sums = (Invoke-WebRequest -Uri "$RepoBase/checksums.txt" -UseBasicParsing).Content -split "`n"
            foreach ($line in $Sums) {
                $parts = $line.Trim() -split '\s+'
                if ($parts.Count -ge 2 -and ($parts[1].TrimStart('*') -eq $BinName)) { $ExpectedSha = $parts[0]; break }
            }
        } catch { Write-Host "warning: could not download checksums.txt" }
    }

    New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
    $Dest = Join-Path $InstallDir "$App.exe"
    Write-Host "Downloading $DownloadUrl ..."
    Invoke-WebRequest -Uri $DownloadUrl -OutFile $Dest -UseBasicParsing

    if ($ExpectedSha) {
        $ActualSha = (Get-FileHash -Path $Dest -Algorithm SHA256).Hash.ToLowerInvariant()
        if ($ActualSha -ne $ExpectedSha.ToLowerInvariant()) {
            Remove-Item $Dest -Force -ErrorAction SilentlyContinue
            throw "Checksum mismatch (got $ActualSha, want $ExpectedSha)"
        }
        Write-Host "Checksum OK"
    }

    # Add install dir to the user PATH if missing.
    $UserPath = [Environment]::GetEnvironmentVariable("Path", "User")
    $Parts = @()
    if ($UserPath) { $Parts = $UserPath -split ";" }
    if ($Parts -notcontains $InstallDir) {
        $NewPath = (@($Parts) + $InstallDir) -join ";"
        [Environment]::SetEnvironmentVariable("Path", $NewPath, "User")
        Write-Host "Added $InstallDir to your user PATH (open a new terminal to pick it up)."
    }

    Copy-Item -Path $Dest -Destination (Join-Path $InstallDir "agent.exe") -Force
    & $Dest version

    Write-Host ""
    Write-Host "Done. Start 703070 with:"
    Write-Host "  703070"
    Write-Host "First run will ask you to log in via the browser (device code)."
}
finally {
    Remove-Item $Tmp -Recurse -Force -ErrorAction SilentlyContinue
}
