param(
    [Parameter(Mandatory)][string]$Serial,
    [Parameter(Mandatory)][string]$OutputDir,
    [int[]]$Seeds=@(41,73),
    [ValidateRange(10,1800)][int]$DurationSeconds=90
)
$ErrorActionPreference='Stop'
. (Join-Path $PSScriptRoot 'lib/device-validation-safety.ps1')
$package='com.xtest.nova.discovery'
$launcher="$package/.LibraryActivity"
$target=$package+'/.LibraryActivity$Record'
function Invoke-Device([string[]]$Arguments) {
    $result=& adb -s $Serial @Arguments
    if($LASTEXITCODE -ne 0){throw "adb failed on $Serial for $($Arguments[0])"}
    return $result
}
if(@($Seeds | Sort-Object -Unique).Count -ne $Seeds.Count -or !$Seeds.Count){throw 'Specify distinct seeds'}
$port=[int](Invoke-Device @('forward','tcp:0','tcp:7912'))
$base="http://127.0.0.1:$port"
$archives=@()
$owned=$null
try {
    $resolved=(Invoke-Device @('shell','cmd','package','resolve-activity','--brief','-a','android.intent.action.MAIN','-c','android.intent.category.LAUNCHER',$package) | Select-Object -Last 1).Trim()
    if($resolved -cne $launcher){throw "Install the discovery fixture first. Resolved $resolved"}
    $deviceBuild=(Invoke-Device @('shell','getprop','ro.build.fingerprint') | Out-String).Trim()
    $apkPath=(Invoke-Device @('shell','pm','path',$package) | Select-Object -First 1) -replace '^package:',''
    $fixtureHash=((Invoke-Device @('shell','sha256sum',$apkPath.Trim())) -split '\s+')[0]
    $agentPid=(Invoke-Device @('shell','pidof','xtest-nova-agent') | Out-String).Trim()
    if($agentPid -notmatch '^\d+$'){throw 'Expected one running Agent'}
    $agentHash=((Invoke-Device @('shell','sha256sum',"/proc/$agentPid/exe")) -split '\s+')[0]
    foreach($seed in $Seeds) {
        $current=Invoke-RestMethod "$base/v1/exploration/sessions/current" -TimeoutSec 10
        if($current.running -or $current.stopping -or $current.finalizing){throw 'Another exploration is active'}
        $id="discovery-$seed-$([DateTimeOffset]::UtcNow.ToUnixTimeMilliseconds())"
        $dir=New-Item -ItemType Directory -Path (Join-Path $OutputDir $id) -Force
        # Distinct fresh processes and launcher intents for every seed. The
        # benchmark has no persistent application data or artificial start extras.
        Invoke-Device @('shell','am','force-stop',$package) | Out-Null
        Invoke-Device @('shell','am','start','-W','-a','android.intent.action.MAIN','-c','android.intent.category.LAUNCHER','-n',$launcher) | Out-Null
        $body=@{package=$package;requestId=$id;activityMode='none';execute=$true;seed=$seed;durationSeconds=$DurationSeconds;intervalMillis=350;skipScreenshots=$true;enableScroll=$true;enableBacktrack=$true;recoverPopups=$true;freshnessMode='fast'}
        $owned=Invoke-RestMethod "$base/v1/exploration/sessions" -Method Post -ContentType 'application/json' -Body ($body|ConvertTo-Json) -TimeoutSec 20
        $deadline=[DateTime]::UtcNow.AddSeconds($DurationSeconds+90)
        do {
            Start-Sleep -Seconds 2
            $state=Invoke-RestMethod "$base/v1/exploration/sessions/current" -TimeoutSec 10
            if($state.requestId -cne $id -or $state.identity.sessionId -cne $owned.identity.sessionId){throw 'Exploration identity changed'}
            if([DateTime]::UtcNow -gt $deadline){throw 'Exploration finalization timed out'}
        } while($state.running -or $state.finalizing -or $state.stopping)
        $owned=$null
        if(!$state.artifactDir -or !$state.endedAt){throw 'Missing terminal archive'}
        Invoke-Device @('pull',"$($state.artifactDir)/.",$dir.FullName) | Out-Null
        [ordered]@{requestId=$id;serial=$Serial;deviceBuild=$deviceBuild;fixtureSha256=$fixtureHash;
            agentSha256=$agentHash;versionCode=$state.config.versionCode;launcher=$resolved;
            startMode='force_stop_main_launcher';activityMemory='retained';seed=$seed;budgetSeconds=$DurationSeconds} |
            ConvertTo-Json | Set-Content -LiteralPath (Join-Path $dir.FullName 'conditions.json') -Encoding utf8
        $archives+=$dir.FullName
    }
    $summary=& python (Join-Path $PSScriptRoot 'validate-blind-discovery.py') --launcher $launcher --target $target --marker 'discovery-fixture-record' --min-detected $Seeds.Count --require-conditions @archives
    $code=$LASTEXITCODE
    $summary | Set-Content -LiteralPath (Join-Path $OutputDir 'discovery-summary.json') -Encoding utf8
    $summary
    if($code -ne 0){throw "Discovery gate failed. See $OutputDir"}
} finally {
    try {
        if($owned){Stop-XTestOwnedExecution $base '/v1/exploration/sessions/current' $owned 10 | Out-Null}
    } finally {
        & adb -s $Serial forward --remove "tcp:$port" | Out-Null
    }
}
