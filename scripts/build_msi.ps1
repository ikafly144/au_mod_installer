param(
    [Parameter(Mandatory = $true)]
    [string]$Version,
    [string]$DistDir = "dist",
    [string]$BuildDirName = "mod-of-us_windows_x86_64",
    [string]$BinaryName = "Mod of Us.exe",
    [string]$OutputName = "mod-of-us_windows_x86_64.msi"
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

function Get-MsiVersion {
    param([string]$InputVersion)

    $normalized = $InputVersion.Trim()
    if ($normalized.StartsWith("v")) {
        $normalized = $normalized.Substring(1)
    }
    $normalized = $normalized.Split("-", 2)[0]
    if ([string]::IsNullOrWhiteSpace($normalized)) {
        throw "Version is empty after normalization."
    }

    $parts = $normalized.Split(".")
    $numbers = @()
    foreach ($part in $parts) {
        if ($numbers.Count -ge 3) { break }
        if ($part -notmatch '^\d+$') {
            throw "Invalid version part: $part"
        }
        $numbers += [int]$part
    }
    while ($numbers.Count -lt 3) {
        $numbers += 0
    }
    if ($numbers[0] -gt 255 -or $numbers[1] -gt 255 -or $numbers[2] -gt 255) {
        throw "Version parts must be between 0 and 255 for MSI compatibility."
    }

    return ($numbers -join ".")
}

$msiVersion = Get-MsiVersion -InputVersion $Version
$repoRoot = Resolve-Path (Join-Path $PSScriptRoot "..")
$distPath = Join-Path $repoRoot $DistDir
$buildPath = Join-Path $distPath $BuildDirName
$exePath = Join-Path $buildPath $BinaryName
$dllPath = Join-Path $repoRoot "mus-libs\discord_partner_sdk.dll"
$krispDllPath = Join-Path $repoRoot "mus-libs\discord_krisp.dll"
$kefFiles = @(Get-ChildItem -Path (Join-Path $repoRoot "mus-libs") -Filter "*.kef" -File | Sort-Object Name)
$iconPath = Join-Path $repoRoot "client\icon.ico"
$wxsPath = Join-Path $repoRoot "installer\wix\product.wxs"
$stagePath = Join-Path $distPath "wix"
$outputPath = Join-Path $distPath $OutputName

if (-not (Test-Path $exePath)) {
    $candidate = Get-ChildItem -Path $distPath -Directory -ErrorAction SilentlyContinue | Where-Object {
        Test-Path (Join-Path $_.FullName $BinaryName)
    } | Select-Object -First 1
    if ($candidate) {
        $buildPath = $candidate.FullName
        $exePath = Join-Path $buildPath $BinaryName
    }
}
if (-not (Test-Path $exePath)) {
    throw "Executable not found: $exePath"
}
if (-not (Test-Path $dllPath)) {
    throw "Discord SDK DLL not found: $dllPath"
}
if (-not (Test-Path $krispDllPath)) {
    throw "Discord Krisp DLL not found: $krispDllPath"
}
if ($kefFiles.Count -eq 0) {
    throw "No Krisp .kef model files found in mus-libs"
}
if (-not (Test-Path $iconPath)) {
    throw "Icon not found: $iconPath"
}
if (-not (Test-Path $wxsPath)) {
    throw "WiX source not found: $wxsPath"
}

if (Test-Path $stagePath) {
    Remove-Item -Path $stagePath -Recurse -Force
}
New-Item -Path $stagePath -ItemType Directory | Out-Null

try {
    Copy-Item -Path $exePath -Destination $stagePath -Force
    Copy-Item -Path $dllPath -Destination $stagePath -Force
    Copy-Item -Path $krispDllPath -Destination $stagePath -Force

    function Get-DeterministicGuid {
        param([Parameter(Mandatory = $true)][string]$Name)

        $sha = [System.Security.Cryptography.SHA256]::Create()
        try {
            $bytes = $sha.ComputeHash([System.Text.Encoding]::UTF8.GetBytes("mod-of-us:krisp-kef:$Name"))
        }
        finally {
            $sha.Dispose()
        }
        $guidBytes = New-Object byte[] 16
        [Array]::Copy($bytes, 0, $guidBytes, 0, 16)
        # RFC 4122 version 5 & variant bits (little-endian layout for System.Guid)
        $guidBytes[7] = ($guidBytes[7] -band 0x0F) -bor 0x50
        $guidBytes[8] = ($guidBytes[8] -band 0x3F) -bor 0x80
        return ("{" + ([guid]::new($guidBytes)).ToString("D").ToUpperInvariant() + "}")
    }

    $krispComponents = New-Object System.Collections.Generic.List[string]
    foreach ($kef in $kefFiles) {
        Copy-Item -Path $kef.FullName -Destination $stagePath -Force
        $safeId = [regex]::Replace($kef.BaseName, '[^A-Za-z0-9_]', '_')
        if ($safeId -match '^\d') {
            $safeId = "_$safeId"
        }
        $guid = Get-DeterministicGuid -Name $kef.Name
        $escapedName = [System.Security.SecurityElement]::Escape($kef.Name)
        $krispComponents.Add("      <Component Id=""DiscordKrispKef_$safeId"" Guid=""$guid"">")
        $krispComponents.Add("        <File Id=""DiscordKrispKefFile_$safeId"" Source=""`$(var.SourceDir)\$escapedName"" KeyPath=""yes"" />")
        $krispComponents.Add("      </Component>")
    }

    $krispWxsPath = Join-Path $stagePath "krisp_models.wxs"
    $krispWxsLines = @(
        '<Wix xmlns="http://wixtoolset.org/schemas/v4/wxs">',
        '  <Fragment>',
        '    <ComponentGroup Id="DiscordKrispModels" Directory="INSTALLFOLDER">'
    ) + $krispComponents + @(
        '    </ComponentGroup>',
        '  </Fragment>',
        '</Wix>'
    )
    $utf8NoBom = New-Object System.Text.UTF8Encoding($false)
    [System.IO.File]::WriteAllLines($krispWxsPath, $krispWxsLines, $utf8NoBom)

    $updaterPath = Join-Path $buildPath "updater.exe"
    if (-not (Test-Path $updaterPath)) {
        $updaterCandidate = Get-ChildItem -Path $distPath -Directory -ErrorAction SilentlyContinue | Where-Object {
            Test-Path (Join-Path $_.FullName "updater.exe")
        } | Select-Object -First 1
        if ($updaterCandidate) {
            $updaterPath = Join-Path $updaterCandidate.FullName "updater.exe"
        }
        else {
            Write-Host "Building updater.exe for staging..."
            & go build -ldflags "-s -w -H=windowsgui" -o (Join-Path $stagePath "updater.exe") ./cmd/updater
        }
    }
    if (Test-Path $updaterPath) {
        Copy-Item -Path $updaterPath -Destination $stagePath -Force
    }

    $clientStage = Join-Path $stagePath 'client'
    if (-not (Test-Path $clientStage)) { New-Item -Path $clientStage -ItemType Directory | Out-Null }
    Copy-Item -Path $iconPath -Destination (Join-Path $clientStage (Split-Path $iconPath -Leaf)) -Force
    Copy-Item -Path $iconPath -Destination (Join-Path $stagePath "app.ico") -Force

    $licenseRtfPath = Join-Path $repoRoot "installer\wix\LICENSE.rtf"
    if (Test-Path $licenseRtfPath) {
        Copy-Item -Path $licenseRtfPath -Destination $stagePath -Force
    }

    $imagesPath = Join-Path $repoRoot "installer\wix\*.png"
    if (Test-Path $imagesPath) {
        Copy-Item -Path $imagesPath -Destination $stagePath -Force
    }

    $globalTools = Join-Path $env:USERPROFILE '.dotnet\tools'
    if ((Test-Path $globalTools) -and -not ($env:PATH -split ';' | Where-Object { $_ -eq $globalTools })) {
        $env:PATH = "$globalTools;$env:PATH"
    }

    $global:LASTEXITCODE = 0
    $wixReady = $false
    $wixCmd = Get-Command wix -ErrorAction SilentlyContinue
    if ($wixCmd) {
        $wixVerLines = @(& wix --version 2>$null)
        $wixExit = $LASTEXITCODE
        $wixVer = if ($wixVerLines.Count -gt 0) { [string]$wixVerLines[0] } else { "" }
        if ($wixExit -eq 0 -and $wixVer.Trim().StartsWith("7.")) {
            $wixReady = $true
            Write-Host "Using pre-installed WiX ($($wixVer.Trim()))"
        }
    }

    if (-not $wixReady) {
        $dotnetCmd = Get-Command dotnet -ErrorAction SilentlyContinue
        if ($dotnetCmd) {
            Write-Host "Installing or updating WiX dotnet global tool (v7)..."
            # Try update first; if that fails, try install
            & dotnet tool update --global wix --version 7.* 2>$null
            if ($LASTEXITCODE -ne 0) {
                & dotnet tool install --global wix --version 7.*
                if ($LASTEXITCODE -ne 0) {
                    Write-Warning "Failed to install WiX dotnet tool; will try to use system 'wix' if available."
                }
            }
            if (-not ($env:PATH -split ';' | Where-Object { $_ -eq $globalTools })) {
                $env:PATH = "$globalTools;$env:PATH"
            }
        }
        else {
            throw "WiX v7 not found and dotnet is unavailable. Install dotnet and run 'dotnet tool install --global wix --version 7.*'."
        }
    }

    & wix eula accept wix7 | Out-Null
    if ($LASTEXITCODE -ne 0) {
        throw "Failed to accept WiX EULA (wix7)."
    }

    $installedExts = (& wix extension list -g 2>$null) -join "`n"
    foreach ($ext in @("WixToolset.UI.wixext", "WixToolset.Util.wixext")) {
        if ($installedExts -notmatch [regex]::Escape($ext)) {
            Write-Host "Installing WiX extension: $ext..."
            & wix extension add -g $ext
            if ($LASTEXITCODE -ne 0) {
                throw "Failed to install WiX extension: $ext."
            }
        }
    }

    $wxlPath = Join-Path $repoRoot "installer\wix\locale_ja.wxl"

    # Use absolute path for SourceDir and LicenseRtf to avoid directory change issues
    $wixArgs = @(
        "build",
        "-nologo",
        "-acceptEula", "wix7",
        "-ext", "WixToolset.UI.wixext", "-ext", "WixToolset.Util.wixext",
        "-culture", "ja-JP",
        "-d", "SourceDir=$stagePath",
        "-d", "ProductVersion=$msiVersion",
        "-d", "LicenseRtfPath=$licenseRtfPath",
        "-out", $outputPath,
        $wxsPath,
        $krispWxsPath
    )
    if (Test-Path $wxlPath) {
        $wixArgs += $wxlPath
    }

    Write-Host "Building MSI version $msiVersion"
    & wix @wixArgs
    if ($LASTEXITCODE -ne 0) {
        throw "wix build failed with exit code $LASTEXITCODE"
    }

    Write-Host "MSI generated: $outputPath"
}
finally {
    if (Test-Path $stagePath) {
        Remove-Item -Path $stagePath -Recurse -Force -ErrorAction SilentlyContinue
    }
}

# Build the bootstrapper
Write-Host "Building bootstrapper..."
$bootstrapperSource = Join-Path $repoRoot "cmd\bootstrapper"
$embeddedMsiPath = Join-Path $bootstrapperSource "mod-of-us.msi"
Copy-Item -Path $outputPath -Destination $embeddedMsiPath -Force

$bootstrapperOutName = "mod-of-us_windows_x86_64.exe"
$bootstrapperOutPath = Join-Path $distPath $bootstrapperOutName

Push-Location $bootstrapperSource
try {
    # Use -ldflags "-H=windowsgui" to hide console if desired, 
    # but for an installer a console or progress is sometimes okay.
    # The user asked for a "binary", we'll keep it simple.
    & go build -ldflags "-s -w -H=windowsgui" -o $bootstrapperOutPath -tags bootstrapper
    if ($LASTEXITCODE -ne 0) {
        throw "Bootstrapper build failed"
    }
}
finally {
    Remove-Item -Path $embeddedMsiPath -Force
    Pop-Location
}

Write-Host "Bootstrapper generated: $bootstrapperOutPath"
