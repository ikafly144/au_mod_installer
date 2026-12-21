param(
    [string]$OutputPath = "client\bundled\profileisolation\ProfileIsolationPatcher.dll",
    [string]$Configuration = "Release"
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

$repoRoot = Resolve-Path (Join-Path $PSScriptRoot "..")
$projectDir = Join-Path $repoRoot "patchers\profile-isolation"
$csprojPath = Join-Path $projectDir "ProfileIsolationPatcher.csproj"

if (-not (Test-Path $csprojPath)) {
    throw "ProfileIsolationPatcher.csproj not found: $csprojPath"
}

$destFull = if ([System.IO.Path]::IsPathRooted($OutputPath)) {
    [System.IO.Path]::GetFullPath($OutputPath)
} else {
    [System.IO.Path]::GetFullPath((Join-Path $repoRoot $OutputPath))
}

$env:DOTNET_NOLOGO = "true"
$env:DOTNET_CLI_TELEMETRY_OPTOUT = "true"
$env:DOTNET_ROLL_FORWARD = "LatestMajor"

Push-Location $projectDir
try {
    dotnet restore $csprojPath --nologo
    if ($LASTEXITCODE -ne 0) {
        throw "dotnet restore failed with exit code $LASTEXITCODE"
    }

    dotnet build $csprojPath --configuration $Configuration --no-restore --nologo -v minimal
    if ($LASTEXITCODE -ne 0) {
        throw "dotnet build failed with exit code $LASTEXITCODE"
    }
}
finally {
    Pop-Location
}

$builtDll = Join-Path $projectDir "bin\$Configuration\net6.0\ProfileIsolationPatcher.dll"
if (-not (Test-Path $builtDll)) {
    throw "Built ProfileIsolationPatcher.dll not found: $builtDll"
}

$destDir = Split-Path -Path $destFull -Parent
if (-not (Test-Path $destDir)) {
    New-Item -ItemType Directory -Path $destDir -Force | Out-Null
}
Copy-Item -Path $builtDll -Destination $destFull -Force

$info = Get-Item -Path $destFull
if ($info.Length -le 0) {
    throw "Output ProfileIsolationPatcher.dll is empty: $destFull"
}
$hash = (Get-FileHash -Path $destFull -Algorithm SHA256).Hash.ToLowerInvariant()
Write-Host "Bundled ProfileIsolationPatcher.dll written: $destFull ($($info.Length) bytes, sha256=$hash)"
