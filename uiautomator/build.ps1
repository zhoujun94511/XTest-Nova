param(
    [string]$AndroidHome=$env:ANDROID_HOME,
    [string]$OutputDir="$PSScriptRoot\..\dist",
    [string]$KeyStore,
    [string]$KeyAlias='xtest-recovery',
    [securestring]$StorePassword,
    [securestring]$KeyPassword
)
$ErrorActionPreference='Stop'
& "$PSScriptRoot\..\scripts\sync-lexicon.ps1"
. "$PSScriptRoot\..\scripts\apk-signing.ps1"
if(-not $AndroidHome){throw 'ANDROID_HOME is required'}
$policyClasses=Join-Path $PSScriptRoot 'build\policy-classes'
Remove-Item -LiteralPath $policyClasses -Recurse -Force -ErrorAction SilentlyContinue
New-Item -ItemType Directory -Force $policyClasses|Out-Null
$policySource=Join-Path $PSScriptRoot 'test\src\main\java\com\openatx\xtest\nova\uiautomator\test\AccessibilityRecyclingPolicy.java'
javac --release 11 -d $policyClasses $policySource
if($LASTEXITCODE-ne 0){throw "Accessibility recycling policy javac failed: $LASTEXITCODE"}
java -cp $policyClasses com.openatx.xtest.nova.uiautomator.test.AccessibilityRecyclingPolicy
if($LASTEXITCODE-ne 0){throw "Accessibility recycling policy self-test failed: $LASTEXITCODE"}
$previousAndroidHome=$env:ANDROID_HOME
try {
    $env:ANDROID_HOME=$AndroidHome
    & "$PSScriptRoot\gradlew.bat" --project-dir $PSScriptRoot --no-daemon :host:assembleRelease :test:assembleRelease
    if($LASTEXITCODE-ne 0){throw "UiAutomator build failed: $LASTEXITCODE"}
} finally {
    $env:ANDROID_HOME=$previousAndroidHome
}
New-Item -ItemType Directory -Force $OutputDir|Out-Null
$toolchain=Import-PowerShellDataFile "$PSScriptRoot\..\tools\build-toolchain.psd1"
$signer=Join-Path $AndroidHome "build-tools\$($toolchain.AndroidBuildTools)\apksigner.bat"
$artifacts=@(
    [ordered]@{label='host';source="$PSScriptRoot\host\build\outputs\apk\release\host-release-unsigned.apk";base='xtest-nova-uiautomator-host'},
    [ordered]@{label='test-arm64';source="$PSScriptRoot\test\build\outputs\apk\release\test-arm64-v8a-release-unsigned.apk";base='xtest-nova-uiautomator-test-arm64'},
    [ordered]@{label='test-armv7';source="$PSScriptRoot\test\build\outputs\apk\release\test-armeabi-v7a-release-unsigned.apk";base='xtest-nova-uiautomator-test-armv7'}
)
foreach($item in $artifacts){
    $unsigned="$OutputDir\$($item.base)-unsigned.apk"
    $signed="$OutputDir\$($item.base).apk"
    Copy-Item -LiteralPath $item.source -Destination $unsigned -Force
    if($KeyStore){
        if(-not $StorePassword-or-not $KeyPassword){throw 'StorePassword and KeyPassword are required when signing'}
        try{Invoke-ApkSigner -Signer $signer -KeyStore $KeyStore -KeyAlias $KeyAlias -StorePassword $StorePassword -KeyPassword $KeyPassword -OutputPath $signed -InputPath $unsigned}catch{throw "UiAutomator $($item.label) signing failed: $($_.Exception.Message)"}
    }else{
        Remove-Item -LiteralPath $signed -Force -ErrorAction SilentlyContinue
    }
}
@('xtest-nova-uiautomator.apk','xtest-nova-uiautomator.apk.idsig','xtest-nova-uiautomator-unsigned.apk')|ForEach-Object{Remove-Item -LiteralPath (Join-Path $OutputDir $_) -Force -ErrorAction SilentlyContinue}
Write-Host "UiAutomator: $OutputDir\xtest-nova-uiautomator-{host,test-arm64,test-armv7}[-unsigned].apk"
