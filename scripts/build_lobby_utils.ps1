param(
    [string]$LibsDir = "",
    [string]$OutputPath = "client\bundled\lobbyutils\LobbyUtils.dll",
    [string]$Configuration = "Release"
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

$repoRoot = Resolve-Path (Join-Path $PSScriptRoot "..")
$submoduleDir = Join-Path $repoRoot "lobby-utils"
$csprojPath = Join-Path $submoduleDir "LobbyUtils.csproj"
$slnPath = Join-Path $submoduleDir "lobby-utils.sln"

if (-not (Test-Path $csprojPath)) {
    throw "LobbyUtils.csproj not found: $csprojPath"
}
if (-not (Test-Path $slnPath)) {
    throw "lobby-utils.sln not found: $slnPath"
}

[xml]$csproj = Get-Content -Path $csprojPath -Raw
$gameLibsRef = $csproj.SelectNodes("//PackageReference[@Include='AmongUs.GameLibs.Steam']") | Select-Object -First 1
if ($null -eq $gameLibsRef -or [string]::IsNullOrWhiteSpace($gameLibsRef.Version)) {
    throw "Could not determine AmongUs.GameLibs.Steam version from $csprojPath"
}
$gameLibsVersion = $gameLibsRef.Version.Trim()

if ([string]::IsNullOrWhiteSpace($LibsDir)) {
    $LibsDir = Join-Path ([System.IO.Path]::GetTempPath()) "lobby-utils-libs"
} else {
    $LibsDir = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($LibsDir)
}
$destFull = if ([System.IO.Path]::IsPathRooted($OutputPath)) {
    [System.IO.Path]::GetFullPath($OutputPath)
} else {
    [System.IO.Path]::GetFullPath((Join-Path $repoRoot $OutputPath))
}

$env:DOTNET_NOLOGO = "true"
$env:DOTNET_CLI_TELEMETRY_OPTOUT = "true"
$env:DOTNET_ROLL_FORWARD = "LatestMajor"

$coreDir = Join-Path $LibsDir "core"
$interopDir = Join-Path $LibsDir "interop"
$stampPath = Join-Path $LibsDir ".interop-version"
$needInterop = $true

if ((Test-Path $stampPath) -and (Test-Path $coreDir) -and (Test-Path $interopDir)) {
    $currentStamp = (Get-Content -Path $stampPath -Raw).Trim()
    $coreDlls = @(Get-ChildItem -Path $coreDir -Filter "*.dll" -File -ErrorAction SilentlyContinue)
    $interopDlls = @(Get-ChildItem -Path $interopDir -Filter "*.dll" -File -ErrorAction SilentlyContinue)
    if ($currentStamp -eq $gameLibsVersion -and $coreDlls.Count -ge 5 -and $interopDlls.Count -gt 0) {
        $needInterop = $false
        Write-Host "Reusing cached lobby-utils interop libs ($gameLibsVersion) from $LibsDir"
    }
}

Push-Location $submoduleDir
try {
    $prevAmongUs = $env:AmongUs
    $prevAmongUsBuild = $env:AmongUsBuild
    Remove-Item Env:AmongUs -ErrorAction SilentlyContinue
    Remove-Item Env:AmongUsBuild -ErrorAction SilentlyContinue
    try {
        dotnet restore $slnPath --nologo
        if ($LASTEXITCODE -ne 0) {
            throw "dotnet restore failed with exit code $LASTEXITCODE"
        }
    } finally {
        if ($null -ne $prevAmongUs) { $env:AmongUs = $prevAmongUs }
        if ($null -ne $prevAmongUsBuild) { $env:AmongUsBuild = $prevAmongUsBuild }
    }

    if ($needInterop) {
        Write-Host "Generating lobby-utils interop libs for AmongUs.GameLibs.Steam $gameLibsVersion..."
        $nugetRoot = if (-not [string]::IsNullOrWhiteSpace($env:NUGET_PACKAGES)) {
            $env:NUGET_PACKAGES
        } else {
            Join-Path $env:USERPROFILE ".nuget\packages"
        }
        $source = Join-Path $nugetRoot "amongus.gamelibs.steam\$gameLibsVersion\build"
        if (-not (Test-Path $source)) {
            throw "AmongUs.GameLibs.Steam build folder not found: $source"
        }

        if (Test-Path $LibsDir) {
            Remove-Item -Path $LibsDir -Recurse -Force
        }
        $generatedInterop = Join-Path $LibsDir "generated-interop"
        $toolsDir = Join-Path $LibsDir "tools"
        New-Item -ItemType Directory -Path $coreDir -Force | Out-Null
        New-Item -ItemType Directory -Path $interopDir -Force | Out-Null
        New-Item -ItemType Directory -Path $generatedInterop -Force | Out-Null
        New-Item -ItemType Directory -Path $toolsDir -Force | Out-Null

        dotnet tool update il2cppinterop.cli --tool-path $toolsDir --version 1.5.1 --add-source https://nuget.bepinex.dev/v3/index.json
        if ($LASTEXITCODE -ne 0) {
            throw "Failed to install il2cppinterop.cli"
        }
        $il2cppinterop = Join-Path $toolsDir "il2cppinterop.exe"
        if (-not (Test-Path $il2cppinterop)) {
            throw "il2cppinterop tool not found: $il2cppinterop"
        }

        & $il2cppinterop generate --input $source --output $generatedInterop --unity $source --no-xref-cache
        if ($LASTEXITCODE -ne 0) {
            throw "Il2CppInterop wrapper generation failed with exit code $LASTEXITCODE"
        }
        Copy-Item -Path (Join-Path $generatedInterop "*.dll") -Destination $interopDir -Force
        Remove-Item -Path $generatedInterop -Recurse -Force
        Remove-Item -Path $toolsDir -Recurse -Force

        $copySpecs = @(
            @{ Pkg = "harmonyx"; Filter = "0Harmony.dll"; Pattern = "netstandard2\.0" },
            @{ Pkg = "bepinex.core"; Filter = "BepInEx.Core.dll"; Pattern = "netstandard2\.0" },
            @{ Pkg = "bepinex.unity.il2cpp"; Filter = "BepInEx.Unity.IL2CPP.dll"; Pattern = "" },
            @{ Pkg = "il2cppinterop.runtime"; Filter = "Il2CppInterop.Runtime.dll"; Pattern = "" },
            @{ Pkg = "il2cppinterop.common"; Filter = "Il2CppInterop.Common.dll"; Pattern = "" }
        )
        foreach ($spec in $copySpecs) {
            $pkgDir = Join-Path $nugetRoot $spec.Pkg
            $candidates = Get-ChildItem -Path $pkgDir -Recurse -File -Filter $spec.Filter
            if ($spec.Pattern -ne "") {
                $candidates = $candidates | Where-Object { $_.FullName -match $spec.Pattern }
            }
            $picked = $candidates | Sort-Object FullName -Descending | Select-Object -First 1
            if ($null -eq $picked) {
                throw "$($spec.Filter) not found under $pkgDir"
            }
            Copy-Item -Path $picked.FullName -Destination $coreDir -Force
        }

        Set-Content -Path $stampPath -Value $gameLibsVersion -NoNewline
    }

    Remove-Item Env:AmongUs -ErrorAction SilentlyContinue
    $env:AmongUsBuild = $LibsDir
    dotnet build $slnPath --configuration $Configuration --no-restore --nologo -v minimal
    if ($LASTEXITCODE -ne 0) {
        throw "dotnet build failed with exit code $LASTEXITCODE"
    }
}
finally {
    Pop-Location
}

$builtDll = Join-Path $submoduleDir "bin\$Configuration\net6.0\LobbyUtils.dll"
if (-not (Test-Path $builtDll)) {
    throw "Built LobbyUtils.dll not found: $builtDll"
}

$destDir = Split-Path -Path $destFull -Parent
if (-not (Test-Path $destDir)) {
    New-Item -ItemType Directory -Path $destDir -Force | Out-Null
}
Copy-Item -Path $builtDll -Destination $destFull -Force

$info = Get-Item -Path $destFull
if ($info.Length -le 0) {
    throw "Output LobbyUtils.dll is empty: $destFull"
}
$hash = (Get-FileHash -Path $destFull -Algorithm SHA256).Hash.ToLowerInvariant()
Write-Host "Bundled LobbyUtils.dll written: $destFull ($($info.Length) bytes, sha256=$hash)"
