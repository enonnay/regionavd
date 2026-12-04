param([string] $Sdk = $env:ANDROID_HOME)

$ErrorActionPreference = 'Stop'
if (!$Sdk) { $Sdk = Join-Path $env:LOCALAPPDATA 'Android\Sdk' }
$Sdk = (Resolve-Path -LiteralPath $Sdk).Path
$repo = Split-Path -Parent $PSScriptRoot
$output = Join-Path $repo 'build'
$tools = Join-Path $Sdk 'build-tools\35.0.0'
$androidJar = Join-Path $Sdk 'platforms\android-35\android.jar'
$keystore = Join-Path $output 'probe.keystore'
$scratch = Join-Path $output ('guest.' + [guid]::NewGuid().ToString('N'))

function Get-JdkTool([string] $name) {
    if ($env:JAVA_HOME) {
        return (Resolve-Path -LiteralPath (Join-Path $env:JAVA_HOME "bin\$name")).Path
    }
    return (Get-Command $name -CommandType Application).Source
}

function Invoke-Tool([string] $executable, [string[]] $arguments) {
    & $executable @arguments
    if ($LASTEXITCODE -ne 0) {
        throw "$([IO.Path]::GetFileName($executable)) exited with code $LASTEXITCODE"
    }
}

if (!(Test-Path -LiteralPath $androidJar -PathType Leaf) -or
    !(Test-Path -LiteralPath $tools -PathType Container)) {
    throw 'Install Android SDK packages platforms;android-35 and build-tools;35.0.0.'
}

$javac = Get-JdkTool 'javac.exe'
$java = Get-JdkTool 'java.exe'
$keytool = Get-JdkTool 'keytool.exe'
$classes = Join-Path $scratch 'classes'
$dex = Join-Path $scratch 'dex'
$unsigned = Join-Path $scratch 'probe-unsigned.apk'
$aligned = Join-Path $scratch 'probe-aligned.apk'
$signed = Join-Path $scratch 'guest-probe.apk'
$aapt = Join-Path $tools 'aapt.exe'
$aapt2 = Join-Path $tools 'aapt2.exe'
$zipalign = Join-Path $tools 'zipalign.exe'
$d8 = Join-Path $tools 'lib\d8.jar'
$apksigner = Join-Path $tools 'lib\apksigner.jar'

New-Item -ItemType Directory -Path $classes, $dex -Force | Out-Null
try {
    Invoke-Tool $javac @('--release', '8', '-classpath', $androidJar, '-d', $classes, (Join-Path $PSScriptRoot 'GuestProbe.java'))
    Invoke-Tool $java @('-cp', $d8, 'com.android.tools.r8.D8', '--lib', $androidJar, '--min-api', '35',
        '--output', $dex, (Join-Path $classes 'local\regionavd\probe\GuestProbe.class'))
    Invoke-Tool $aapt2 @('link', '-I', $androidJar, '--manifest', (Join-Path $PSScriptRoot 'AndroidManifest.xml'), '-o', $unsigned)
    Push-Location -LiteralPath $dex
    try { Invoke-Tool $aapt @('add', $unsigned, 'classes.dex') | Out-Null }
    finally { Pop-Location }
    Invoke-Tool $zipalign @('-f', '4', $unsigned, $aligned)
    if (!(Test-Path -LiteralPath $keystore -PathType Leaf)) {
        Invoke-Tool $keytool @('-genkeypair', '-noprompt', '-dname', 'CN=RegionAVD local test probe',
            '-alias', 'regionavd', '-keyalg', 'RSA', '-keysize', '2048', '-validity', '3650',
            '-keystore', $keystore, '-storepass', 'regionavd-local', '-keypass', 'regionavd-local')
    }
    Invoke-Tool $java @('-jar', $apksigner, 'sign', '--ks', $keystore, '--ks-key-alias', 'regionavd',
        '--ks-pass', 'pass:regionavd-local', '--key-pass', 'pass:regionavd-local', '--out', $signed, $aligned)
    Invoke-Tool $java @('-jar', $apksigner, 'verify', $signed)
    Copy-Item -LiteralPath $signed -Destination (Join-Path $output 'guest-probe.apk') -Force
    Write-Output "Built $output\guest-probe.apk"
}
finally {
    $resolved = (Resolve-Path -LiteralPath $scratch).Path
    $parent = (Resolve-Path -LiteralPath $output).Path
    if ([string]::Equals((Split-Path -Parent $resolved), $parent, [StringComparison]::OrdinalIgnoreCase)) {
        Remove-Item -LiteralPath $resolved -Recurse -Force
    }
}
