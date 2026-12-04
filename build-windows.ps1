param(
    [string] $Sdk = $env:ANDROID_HOME,
    [switch] $SkipGuest
)

$ErrorActionPreference = 'Stop'
$bundle = Join-Path $PSScriptRoot 'build\windows'
$compiler = Join-Path $env:WINDIR 'Microsoft.NET\Framework64\v4.0.30319\csc.exe'
$source = Join-Path $PSScriptRoot 'desktop\RegionAVD.cs'
$panel = Join-Path $bundle 'regionavd-gui.exe'

New-Item -ItemType Directory -Path $bundle -Force | Out-Null
Push-Location -LiteralPath $PSScriptRoot
try {
    go build -o (Join-Path $bundle 'regionavd.exe') ./cmd/regionavd
    if ($LASTEXITCODE -ne 0) { throw 'Go build failed.' }

    $compilerArgs = @('/nologo', '/target:winexe', '/platform:x64', '/codepage:65001',
        '/reference:System.Windows.Forms.dll', '/reference:System.Drawing.dll',
        '/reference:System.Net.Http.dll', '/reference:System.Web.Extensions.dll', "/out:$panel", $source)
    & $compiler @compilerArgs
    if ($LASTEXITCODE -ne 0) { throw 'Windows panel build failed.' }

    if (!$SkipGuest) {
        & (Join-Path $PSScriptRoot 'guest\build.ps1') -Sdk $Sdk
        Copy-Item -LiteralPath (Join-Path $PSScriptRoot 'build\guest-probe.apk') -Destination $bundle -Force
        if (!$Sdk) { $Sdk = Join-Path $env:LOCALAPPDATA 'Android\Sdk' }
        Set-Content -LiteralPath (Join-Path $bundle 'android-sdk.txt') -Encoding UTF8 -Value (Resolve-Path -LiteralPath $Sdk).Path
    }
    Write-Output "Built $panel"
}
finally { Pop-Location }
