$ErrorActionPreference='Stop'
$repoRoot=Split-Path -Parent $PSScriptRoot
$deployPath=Join-Path $repoRoot 'deploy.ps1'
$deployAst=[Management.Automation.Language.Parser]::ParseFile($deployPath,[ref]$null,[ref]$null)
foreach($name in @('Get-RunningAgentArgs','Restart-PreviousAgent','Wait-Health')){
    $node=$deployAst.Find({param($n) $n -is [Management.Automation.Language.FunctionDefinitionAst] -and $n.Name -eq $name},$true)
    . ([scriptblock]::Create($node.Extent.Text))
}

& {
    $NoPopup=$true
    $listenerReady=$false
    function Invoke-RestMethod($Uri,$TimeoutSec){
        if($Uri.EndsWith('/v1/health')){return @{status='ok';version='test'}}
        $ready=@('runtimeBootstrap','runnerPayload','companionPayload','uiautomatorHostPayload','uiautomatorTestPayload')|ForEach-Object{@{name=$_;ready=$true}}
        return @{components=$ready+@(@{name='companion';ready=$listenerReady})}
    }
    $failure=''
    try{Wait-Health 1 'test' $false 0|Out-Null}catch{$failure=$_.Exception.Message}
    if($failure -notmatch 'Missing: companion$'){throw 'Deployment accepted an unavailable Companion listener'}
    $listenerReady=$true
    if((Wait-Health 1 'test' $false 0).status -ne 'ok'){throw 'Healthy Companion listener was rejected'}
}

& {
    $binary='/data/local/tmp/xtest-nova-agent'
    $script:deviceSerial='offline-mock'
    function Invoke-Adb([string[]]$Arguments){
        if($Arguments[0] -eq 'forward' -and $Arguments[1] -eq '--remove'){return}
        if($Arguments[1] -eq 'readlink'){return $binary}
        if($Arguments[1] -ne 'base64'){throw 'Unexpected mock ADB command'}
        return $encodedCmdline
    }
    function Add-ServiceForward([int]$RequestedPort,[int]$RemotePort){$script:restoredPort=$RemotePort;return 55532}
    function Wait-Health([int]$Port,[string]$ExpectedVersion,[bool]$UseLAN,[bool]$SkipPopup){$script:restoredNoPopup=$SkipPopup}
    function adb {$script:lastRemoteCommand=$args[-1];$global:LASTEXITCODE=0}
    $options=@('--allow-lan','--listen','0.0.0.0:8172','--api-token-file','/data/local/tmp/original token','--no-popup','--hierarchy-provider=nova')
    $raw=(@($binary,'server')+$options) -join [char]0
    $encodedCmdline=[Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes($raw+[char]0))
    $saved=@(Get-RunningAgentArgs '123')
    if(($saved -join [char]0) -cne ($options -join [char]0)){throw 'Previous launch options changed during capture'}
    Restart-PreviousAgent $saved
    if($script:restoredPort -ne 8172 -or !$script:restoredNoPopup){throw 'Rollback checked the wrong port or popup startup mode'}
    if($script:lastRemoteCommand -notmatch "^printf %s '([A-Za-z0-9+/=]+)' \| base64 -d \| xargs -0 /data/local/tmp/xtest-nova-agent server -d$"){throw 'Rollback did not replay stored arguments'}
    $roundTrip=[Text.Encoding]::UTF8.GetString([Convert]::FromBase64String($matches[1]))
    if($roundTrip -cne (($options -join [char]0)+[char]0)){throw 'Restored LAN configuration differs from the previous configuration'}
    $encodedCmdline=[Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes($binary+[char]0))
    Restart-PreviousAgent @(Get-RunningAgentArgs '123')
    if($script:restoredPort -ne 7912 -or $script:restoredNoPopup){throw 'Default rollback skipped the popup or checked the wrong port'}
    if($script:lastRemoteCommand -cne "$binary server -d"){throw 'A loopback deployment gained extra options on rollback'}
    $encodedCmdline=''
    $failure=''
    try{Get-RunningAgentArgs '123'|Out-Null}catch{$failure=$_.Exception.Message}
    if($failure -notmatch 'unavailable'){throw 'An unreadable cmdline was accepted'}
}

$tempRoot=[IO.Path]::GetTempPath()
$testDir=[IO.Path]::Combine($tempRoot,'xtest-runtime-delivery-'+[Guid]::NewGuid().ToString('N'))
$source=Join-Path $testDir 'inputs'
$target=Join-Path $testDir 'bundle'
$bundle=Join-Path $repoRoot 'agent/internal/runtimebundle/assets'
$sync=Join-Path $PSScriptRoot 'sync-runtime-bundle.ps1'
try{
    [IO.Directory]::CreateDirectory($source)|Out-Null
    Copy-Item -LiteralPath $bundle -Destination $target -Recurse
    $runner='xtest-nova-runner.jar'
    $oldRunner=(Get-FileHash -LiteralPath (Join-Path $target $runner)).Hash
    $oldManifest=(Get-FileHash -LiteralPath (Join-Path $target 'manifest.json')).Hash
    [IO.File]::WriteAllText((Join-Path $source $runner),'changed test runner')
    $failure=''
    try{& $sync -SourceDir $source -TargetDir $target}catch{$failure=$_.Exception.Message}
    if($failure -notmatch 'Missing signed runtime component'){throw "Expected a missing APK error, got $failure"}
    if((Get-FileHash -LiteralPath (Join-Path $target $runner)).Hash -ne $oldRunner -or (Get-FileHash -LiteralPath (Join-Path $target 'manifest.json')).Hash -ne $oldManifest){throw 'Failed synchronization modified the previous bundle'}
    # Simulate interruption between the two directory renames, then retry the bad input.
    [IO.Directory]::Move($target,"$target.sync-previous")
    try{& $sync -SourceDir $source -TargetDir $target}catch{if($_.Exception.Message -notmatch 'Missing signed runtime component'){throw}}
    if((Get-FileHash -LiteralPath (Join-Path $target $runner)).Hash -ne $oldRunner){throw 'Interrupted bundle promotion did not restore the previous bundle'}
    foreach($apk in Get-ChildItem -LiteralPath $bundle -Filter '*.apk'){Copy-Item -LiteralPath $apk.FullName -Destination $source}
    & $sync -SourceDir $source -TargetDir $target
    & (Join-Path $PSScriptRoot 'validate-runtime-bundle.ps1') -BundleDir $target
    if((Get-FileHash -LiteralPath (Join-Path $target $runner)).Hash -ne (Get-FileHash -LiteralPath (Join-Path $source $runner)).Hash){throw 'Validated runner was not published'}
    if((Test-Path -LiteralPath "$target.sync-staged") -or (Test-Path -LiteralPath "$target.sync-previous")){throw 'Bundle sync left transaction data'}
}finally{
    if(([IO.Path]::GetDirectoryName($testDir) -eq $tempRoot.TrimEnd([IO.Path]::DirectorySeparatorChar)) -and ([IO.Path]::GetFileName($testDir) -match '^xtest-runtime-delivery-[0-9a-f]{32}$') -and (Test-Path -LiteralPath $testDir)){
        Remove-Item -LiteralPath $testDir -Recurse -Force
    }
}
Write-Host 'Runtime delivery regressions passed'
