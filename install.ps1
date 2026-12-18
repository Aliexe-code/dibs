# SPDX-License-Identifier: Apache-2.0
#
# dibs installer for Windows (PowerShell 5.1 and 7).
#   irm https://raw.githubusercontent.com/Aliexe-code/dibs/main/install.ps1 | iex
#
# Environment:
#   DIBS_VERSION      release to install, e.g. v0.5.0 or 0.5.0 (default: latest)
#   DIBS_INSTALL_DIR  target directory (default: $env:LOCALAPPDATA\Programs\dibs)

function Install-Dibs {
    $ErrorActionPreference = 'Stop'
    $ProgressPreference = 'SilentlyContinue'
    try {
        [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
    } catch { }

    $repo = 'Aliexe-code/dibs'

    $archRaw = $env:PROCESSOR_ARCHITEW6432
    if (-not $archRaw) { $archRaw = $env:PROCESSOR_ARCHITECTURE }
    switch ($archRaw) {
        'AMD64' { $arch = 'amd64' }
        'ARM64' { $arch = 'arm64' }
        default { throw "unsupported architecture $archRaw" }
    }

    $tag = $env:DIBS_VERSION
    if (-not $tag) {
        $api = "https://api.github.com/repos/$repo/releases/latest"
        $headers = @{ 'User-Agent' = 'dibs-installer' }
        $release = $null
        if ($env:GITHUB_TOKEN) {
            # A token avoids the anonymous rate limit; a stale one must not break the install.
            try {
                $release = Invoke-RestMethod -Uri $api -Headers ($headers + @{ 'Authorization' = "Bearer $($env:GITHUB_TOKEN)" })
            } catch { $release = $null }
        }
        if (-not $release) { $release = Invoke-RestMethod -Uri $api -Headers $headers }
        $tag = $release.tag_name
        if (-not $tag) { throw 'could not determine the latest release' }
    }
    if (-not $tag.StartsWith('v')) { $tag = "v$tag" }
    $ver = $tag.Substring(1)

    $dir = $env:DIBS_INSTALL_DIR
    if (-not $dir) { $dir = Join-Path $env:LOCALAPPDATA 'Programs\dibs' }

    $asset = "dibs_${ver}_windows_${arch}.zip"
    $base = "https://github.com/$repo/releases/download/$tag"
    $tmp = Join-Path ([IO.Path]::GetTempPath()) ("dibs-" + [Guid]::NewGuid().ToString('N'))
    New-Item -ItemType Directory -Path $tmp | Out-Null
    try {
        Write-Host "downloading dibs $tag (windows/$arch)"
        $zip = Join-Path $tmp $asset
        $sums = Join-Path $tmp 'checksums.txt'
        Invoke-WebRequest -UseBasicParsing -Uri "$base/$asset" -OutFile $zip
        Invoke-WebRequest -UseBasicParsing -Uri "$base/checksums.txt" -OutFile $sums

        $want = $null
        foreach ($line in Get-Content -Path $sums) {
            $parts = $line.Trim() -split '\s+'
            if ($parts.Count -ge 2 -and $parts[1].TrimStart('*') -eq $asset) { $want = $parts[0]; break }
        }
        if (-not $want) { throw "no checksum for $asset in checksums.txt" }
        $got = (Get-FileHash -Algorithm SHA256 -Path $zip).Hash
        if ($got -ne $want) {
            throw "checksum mismatch for $asset (expected $want, got $got); nothing installed"
        }

        $extract = Join-Path $tmp 'x'
        Expand-Archive -Path $zip -DestinationPath $extract -Force
        New-Item -ItemType Directory -Force -Path $dir | Out-Null
        $target = Join-Path $dir 'dibs.exe'
        Copy-Item -Path (Join-Path $extract 'dibs.exe') -Destination $target -Force
    } finally {
        Remove-Item -Path $tmp -Recurse -Force -ErrorAction SilentlyContinue
    }

    $installed = $tag
    try {
        $out = (& $target version) -join ' '
        if ($out -match '^dibs\s+(\S+)') { $installed = $Matches[1] }
    } catch { }
    Write-Host "installed dibs $installed to $target"

    $userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
    $entries = @()
    if ($userPath) { $entries = $userPath -split ';' | Where-Object { $_ } }
    $norm = $dir.TrimEnd('\')
    if (-not ($entries | Where-Object { $_.TrimEnd('\') -ieq $norm })) {
        $newPath = if ($userPath) { $userPath.TrimEnd(';') + ';' + $dir } else { $dir }
        [Environment]::SetEnvironmentVariable('Path', $newPath, 'User')
        Write-Host "added $dir to your user PATH; new terminals pick it up"
    }
    if (-not (($env:Path -split ';') | Where-Object { $_.TrimEnd('\') -ieq $norm })) {
        $env:Path = $env:Path.TrimEnd(';') + ';' + $dir
    }

    Write-Host ''
    Write-Host 'next steps:'
    Write-Host '  gh auth login            (or set GITHUB_TOKEN=...; dibs works without one, at 60 requests an hour)'
    Write-Host '  dibs doctor              check the token, rate limits and terminal'
    Write-Host '  dibs                     open the interactive TUI'
}

Install-Dibs
