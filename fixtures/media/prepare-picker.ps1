[CmdletBinding()]
param(
    [Parameter(Mandatory)][string]$Serial,
    [string]$Image = (Join-Path $PSScriptRoot 'coffee.jpg')
)
$ErrorActionPreference = 'Stop'
function Invoke-FixtureAdb([string[]]$Arguments) {
    $output = & adb -s $Serial @Arguments
    if ($LASTEXITCODE -ne 0) { throw "adb command failed for device $Serial" }
    return ($output -join [Environment]::NewLine).Trim()
}
$path = (Resolve-Path -LiteralPath $Image).Path
$stream = [IO.File]::OpenRead($path)
try {
    if ($stream.ReadByte() -ne 255 -or $stream.ReadByte() -ne 216 -or $stream.ReadByte() -ne 255) {
        throw 'The picker fixture must be a JPEG image'
    }
} finally { $stream.Dispose() }
$sha = (Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash.ToLowerInvariant()
$short = $sha.Substring(0, 16)
$album = "NovaFixture-$short"
$name = "nova-$short.jpg"
$directory = "/sdcard/Pictures/$album"
$devicePath = "$directory/$name"
$null = Invoke-FixtureAdb -Arguments @('shell','mkdir','-p',$directory)
$existing = Invoke-FixtureAdb -Arguments @('shell','ls','-A',$directory)
if ($existing -eq '') {
    $null = Invoke-FixtureAdb -Arguments @('push',$path,$devicePath)
} elseif ($existing -cne $name) {
    throw "The fixture album already contains different files: $directory"
}
$verified = Invoke-FixtureAdb -Arguments @('shell','sha256sum',$devicePath)
if ($verified -cne "$sha  $devicePath") { throw 'Device fixture digest mismatch' }
$null = Invoke-FixtureAdb -Arguments @('shell','am','broadcast','-a','android.intent.action.MEDIA_SCANNER_SCAN_FILE','-d',"file://$devicePath")
$expected = "Row: 0 _display_name=$name, relative_path=Pictures/$album/"
$query = "content query --uri content://media/external/file --projection _display_name:relative_path --where `"bucket_display_name='$album' AND media_type IN (1,3)`""
for ($attempt = 0; $attempt -lt 10; $attempt++) {
    $rows = Invoke-FixtureAdb -Arguments @('shell',$query)
    if ($rows -ceq $expected) {
        [pscustomobject]@{pickerFixtureSha256=$sha; devicePath=$devicePath}
        return
    }
    Start-Sleep -Milliseconds 400
}
throw 'MediaStore did not index exactly one fixture image in its dedicated album'
