param([string]$AndroidHome=$env:ANDROID_HOME,[string]$OutputPath="$PSScriptRoot\dist\release-manifest.json")
$ErrorActionPreference='Stop'
. "$PSScriptRoot\scripts\release-reproducibility.ps1"
$toolchain=Import-PowerShellDataFile "$PSScriptRoot\tools\build-toolchain.psd1"
$buildTools=Get-Item "$AndroidHome\build-tools\$($toolchain.AndroidBuildTools)" -ErrorAction Stop
$signer=Join-Path $buildTools.FullName 'apksigner.bat';$aapt2=Join-Path $buildTools.FullName 'aapt2.exe'
$agentPaths=@("$PSScriptRoot\dist\xtest-nova-agent-arm64","$PSScriptRoot\dist\xtest-nova-agent-armv7")
foreach($path in $agentPaths){if(-not(Test-Path -LiteralPath $path)){throw "Missing release Agent: $path"}}
& "$PSScriptRoot\scripts\validate-artifact-size.ps1"
& "$PSScriptRoot\scripts\validate-runtime-bundle.ps1" -AndroidHome $AndroidHome
$bundleDir="$PSScriptRoot\agent\internal\runtimebundle\assets"
$bundleArm64Path=Join-Path $bundleDir 'manifest-arm64.json'
$bundleArmv7Path=Join-Path $bundleDir 'manifest-armv7.json'
if(-not(Test-Path -LiteralPath $bundleArm64Path)-or-not(Test-Path -LiteralPath $bundleArmv7Path)){throw 'Embedded runtime bundle manifests (arm64/armv7) are missing'}
$bundleArm64=Get-Content -LiteralPath $bundleArm64Path -Raw|ConvertFrom-Json
$bundleArmv7=Get-Content -LiteralPath $bundleArmv7Path -Raw|ConvertFrom-Json
$bundle=$bundleArm64
$runtimeBundles=[ordered]@{arm64=$bundleArm64;armv7=$bundleArmv7}
$versionSource=Get-Content -LiteralPath "$PSScriptRoot\agent\internal\buildinfo\version.go" -Raw;$versionMatch=[regex]::Match($versionSource,'const Version = "([^"]+)"');if(-not$versionMatch.Success){throw 'Unable to read Agent version'}
$artifacts=@($agentPaths|ForEach-Object{$item=Get-Item -LiteralPath $_;[ordered]@{name=$item.Name;size=$item.Length;sha256=(Get-FileHash -LiteralPath $_ -Algorithm SHA256).Hash}})
$directory=Split-Path -Parent $OutputPath;if($directory){New-Item -ItemType Directory -Force -Path $directory|Out-Null}
$noticeSource=Join-Path $PSScriptRoot 'THIRD_PARTY_NOTICES.md';$sbomSource=Join-Path $PSScriptRoot 'docs\compliance\third-party-sbom.json'
$licenseSources=@(
    [ordered]@{name='github.com/coder/websocket ISC license';path=(Join-Path $PSScriptRoot 'vendor\github.com\coder\websocket\LICENSE.txt')},
    [ordered]@{name='github.com/creack/pty MIT license';path=(Join-Path $PSScriptRoot 'vendor\github.com\creack\pty\LICENSE')},
    [ordered]@{name='Genymobile scrcpy Apache-2.0 license';path=(Join-Path $PSScriptRoot 'agent\internal\scrcpy\LICENSE.scrcpy')}
)
if(-not(Test-Path -LiteralPath $noticeSource)-or-not(Test-Path -LiteralPath $sbomSource)){throw 'Third-party notice or SBOM source is missing'}
$noticeParts=@((Get-Content -LiteralPath $noticeSource -Raw).Trim())
foreach($license in $licenseSources){if(-not(Test-Path -LiteralPath $license.path)){throw "Missing third-party license: $($license.path)"};$noticeParts+="`n`n===== $($license.name) =====`n`n$((Get-Content -LiteralPath $license.path -Raw).Trim())"}
$noticePath=Join-Path $directory 'THIRD_PARTY_NOTICES.txt';$sbomPath=Join-Path $directory 'third-party-sbom.json'
Write-Utf8NoBomText -Path $noticePath -Text ($noticeParts-join'')
Write-Utf8NoBomText -Path $sbomPath -Text (Get-Content -LiteralPath $sbomSource -Raw)
$dependencyDocuments=@($noticePath,$sbomPath|ForEach-Object{$item=Get-Item -LiteralPath $_;[ordered]@{name=$item.Name;size=$item.Length;sha256=(Get-FileHash -LiteralPath $_ -Algorithm SHA256).Hash}})
$manifest=[ordered]@{schemaVersion='xtest-nova-release/v2';generatedAt=(Get-ReleaseTimestamp -RepoRoot $PSScriptRoot);agentVersion=$versionMatch.Groups[1].Value;toolchain=$toolchain;runtimeBundle=$bundle;runtimeBundles=$runtimeBundles;artifacts=$artifacts;dependencyDocuments=$dependencyDocuments}
$manifestJson=$manifest|ConvertTo-Json -Depth 8
Write-Utf8NoBomText -Path $OutputPath -Text $manifestJson
$manifestJson
