param(
    [string]$SourceDir=(Join-Path $PSScriptRoot '..\dist'),
    [string]$TargetDir=(Join-Path $PSScriptRoot '..\agent\internal\runtimebundle\assets'),
    [string]$AndroidHome=$env:ANDROID_HOME
)
$ErrorActionPreference='Stop'
$toolchain=Import-PowerShellDataFile (Join-Path $PSScriptRoot '..\tools\build-toolchain.psd1')
$buildTools=Get-Item (Join-Path $AndroidHome "build-tools\$($toolchain.AndroidBuildTools)") -ErrorAction Stop
$aapt2=Join-Path $buildTools.FullName 'aapt2.exe';$signer=Join-Path $buildTools.FullName 'apksigner.bat'
$sharedDefinitions=@(
    [ordered]@{name='runner';file='xtest-nova-runner.jar';kind='jar';package='';target='/data/local/tmp/xtest-nova-runner.jar'},
    [ordered]@{name='companion';file='xtest-nova-companion.apk';kind='apk';package='com.openatx.xtest.popup';target='/data/local/tmp/xtest-nova-companion.apk'},
    [ordered]@{name='uiautomatorHost';file='xtest-nova-uiautomator-host.apk';kind='apk';package='com.openatx.xtest.nova.uiautomator';target='/data/local/tmp/xtest-nova-uiautomator-host.apk'}
)
$abiTestDefinitions=@(
    [ordered]@{abi='arm64';manifest='manifest-arm64.json';name='uiautomatorTest';file='xtest-nova-uiautomator-test-arm64.apk';kind='apk';package='com.openatx.xtest.nova.uiautomator.test';target='/data/local/tmp/xtest-nova-uiautomator-test.apk'},
    [ordered]@{abi='armv7';manifest='manifest-armv7.json';name='uiautomatorTest';file='xtest-nova-uiautomator-test-armv7.apk';kind='apk';package='com.openatx.xtest.nova.uiautomator.test';target='/data/local/tmp/xtest-nova-uiautomator-test.apk'}
)
$TargetDir=[IO.Path]::GetFullPath($TargetDir).TrimEnd([IO.Path]::DirectorySeparatorChar)
$allowedFiles=@('manifest-arm64.json','manifest-armv7.json')+@($sharedDefinitions.file)+@($abiTestDefinitions.file)
$staging="$TargetDir.sync-staged"
$previous="$TargetDir.sync-previous"

function Get-BundleFiles([string]$Directory){
    $dir=Get-Item -Force -LiteralPath $Directory
    if(!$dir.PSIsContainer -or ($dir.Attributes -band [IO.FileAttributes]::ReparsePoint)){throw "Expected a regular bundle directory: $Directory"}
    $items=@(Get-ChildItem -Force -LiteralPath $Directory)
    foreach($item in $items){
        if($item.PSIsContainer -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) -or $item.Name -notin $allowedFiles){
            throw "Unexpected content in dedicated bundle directory: $($item.FullName)"
        }
    }
    return $items
}
function Remove-SyncDirectory([string]$Directory){
    if($Directory -notin @($staging,$previous)){throw "Unexpected sync directory: $Directory"}
    if(Test-Path -LiteralPath $Directory){
        foreach($item in @(Get-BundleFiles $Directory)){Remove-Item -LiteralPath $item.FullName -Force}
        [IO.Directory]::Delete($Directory)
    }
}

$hasher=[Security.Cryptography.SHA256]::Create()
try{$lockId=[BitConverter]::ToString($hasher.ComputeHash([Text.Encoding]::UTF8.GetBytes($TargetDir.ToUpperInvariant()))).Replace('-','')}finally{$hasher.Dispose()}
$mutex=New-Object Threading.Mutex($false,"XTestNovaBundle-$lockId")
$locked=$false
try{
    try{$locked=$mutex.WaitOne()}catch [Threading.AbandonedMutexException]{$locked=$true}
    # Finish an interrupted swap before starting the next one.
    if((Test-Path -LiteralPath $previous) -and !(Test-Path -LiteralPath $TargetDir)){
        Get-BundleFiles $previous|Out-Null
        [IO.Directory]::Move($previous,$TargetDir)
    }
    if(Test-Path -LiteralPath $TargetDir){Get-BundleFiles $TargetDir|Out-Null}
    Remove-SyncDirectory $previous
    Remove-SyncDirectory $staging
    [IO.Directory]::CreateDirectory($staging)|Out-Null
    $sharedComponents=@();$script:certificates=@()
    function Stage-Component($definition){
        $source=Join-Path $SourceDir $definition.file
        if(!(Test-Path -LiteralPath $source -PathType Leaf)){throw "Missing signed runtime component: $source"}
        $copy=Join-Path $staging $definition.file
        Copy-Item -LiteralPath $source -Destination $copy
        $entry=[ordered]@{name=$definition.name;file=$definition.file;kind=$definition.kind;package=$definition.package;target=$definition.target;size=(Get-Item -LiteralPath $copy).Length;sha256=(Get-FileHash -LiteralPath $copy -Algorithm SHA256).Hash}
        if($definition.kind -eq 'apk'){
            $badging=(& $aapt2 dump badging $copy|Out-String)
            $package=[regex]::Match($badging,"package: name='([^']+)' versionCode='([^']+)' versionName='([^']+)'")
            if($LASTEXITCODE -ne 0 -or !$package.Success -or $package.Groups[1].Value -ne $definition.package){throw "Unexpected APK metadata: $source"}
            $signature=(& $signer verify --verbose --print-certs $copy|Out-String)
            $certificate=[regex]::Match($signature,'Signer #1 certificate SHA-256 digest:\s*([a-fA-F0-9]{64})')
            if($LASTEXITCODE -ne 0 -or !$certificate.Success){throw "APK signature verification failed: $source"}
            $entry.versionCode=[int]$package.Groups[2].Value
            $entry.versionName=$package.Groups[3].Value
            $entry.certificateSha256=$certificate.Groups[1].Value.ToUpperInvariant()
            $script:certificates+=$entry.certificateSha256
        }
        return [pscustomobject]$entry
    }
    foreach($definition in $sharedDefinitions){
        $sharedComponents+=(Stage-Component $definition)
    }
    foreach($abiDef in $abiTestDefinitions){
        $testComp=Stage-Component $abiDef
        $manifest=[ordered]@{schemaVersion='xtest-nova-runtime-bundle/v1';components=@($sharedComponents+$testComp)}
        [IO.File]::WriteAllText((Join-Path $staging $abiDef.manifest),($manifest|ConvertTo-Json -Depth 6),(New-Object Text.UTF8Encoding($false)))
    }
    if(@($certificates|Select-Object -Unique).Count -ne 1){throw 'Embedded APK signing certificates do not match'}
    if(Test-Path -LiteralPath $TargetDir){[IO.Directory]::Move($TargetDir,$previous)}
    try{[IO.Directory]::Move($staging,$TargetDir)}
    catch{
        if(Test-Path -LiteralPath $previous){[IO.Directory]::Move($previous,$TargetDir)}
        throw
    }
    Remove-SyncDirectory $previous
}finally{
    try{if($locked){Remove-SyncDirectory $staging}}
    finally{if($locked){$mutex.ReleaseMutex()};$mutex.Dispose()}
}
Write-Host "Runtime bundle synchronized: arm64 & armv7 (4 components each); validation fixture excluded"
