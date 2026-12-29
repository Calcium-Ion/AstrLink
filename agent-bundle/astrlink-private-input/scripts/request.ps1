#Requires -Version 5.1
# Windows PowerShell 5.1 or PowerShell 7.
[CmdletBinding()]
param(
    [Parameter(Mandatory, Position=0)][string] $Path,
    [Parameter(Position=1)][string] $Reason,
    [Parameter(Position=2)][string] $Fields,
    [string] $Reuse,
    [switch] $SwitchAccount,
    [switch] $Dev
)
$ErrorActionPreference = 'Stop'
$OutputEncoding = [System.Text.UTF8Encoding]::new($false)

if (($Path + $Reason + $Fields) -match '[\x00-\x1f\x7f]' -or
    ($PSBoundParameters.ContainsKey('Reuse') -and ($SwitchAccount -or $Reuse -cnotmatch '\Aalr_[A-Z2-7]{26,64}\z'))) {
    throw 'Invalid request arguments.'
}
$headers = @('X-AstrLink-Client: local-skill')
$isTerminal = $Path -ceq '/terminal'
$isForm = $Path -ceq '/input' -or $Path -ceq '/api' -or $isTerminal
if ($isForm) {
    if (!$Reason -or $Fields -or $SwitchAccount -or $Reuse) { throw 'Expected only an input declaration.' }
    $Path = '/v2' + $Path
} elseif ($Path -ceq '/capabilities') {
    if ($Reason -or $Fields -or $SwitchAccount -or $Reuse) { throw 'Unexpected discovery arguments.' }
} else {
    if ($Path -cnotmatch '^/(basic|bearer|api-key|fields)/' -or !$Reason) { throw 'Missing request target or reason.' }
    $Path = '/v2' + $Path
    $headers += "X-AstrLink-Reason: $Reason"
    if ($Fields) { $headers += "X-AstrLink-Fields: $Fields" }
    if ($SwitchAccount) { $headers += 'X-AstrLink-Switch-Account: true' }
    if ($Reuse) { $headers += "X-AstrLink-Reuse: $Reuse" }
}
$hints = @{}
if ($Path -cne '/capabilities') {
    $sessions = @{
        claude = $env:CLAUDE_CODE_SESSION_ID
        codex = $env:CODEX_THREAD_ID
        gemini = $env:GEMINI_SESSION_ID
        pi = $env:PI_SESSION_ID
        oi = $env:OI_SESSION_ID
        opencode = $env:OPENCODE_SESSION_ID
    }
    foreach ($entry in $sessions.GetEnumerator()) {
        if ($entry.Value -cmatch '\A[a-zA-Z0-9_.:-]{16,128}\z') {
            if ($isForm) {
                $hints[$entry.Key] = $entry.Value
            } else {
                $headers += "X-AstrLink-Session-$($entry.Key): $($entry.Value)"
            }
        }
    }
}

$directory = if ($Dev) { 'requests-dev' } else { 'requests' }
$file = Join-Path $env:USERPROFILE ".astrlink\$directory\api.json"
$endpoint = Get-Content -LiteralPath $file -Raw | ConvertFrom-Json
$port = [uint16]$endpoint.port
$pin = [string]$endpoint.pin
if (!$port -or $pin -cnotmatch '\Asha256//[A-Za-z0-9+/]{43}=\z') { throw 'Invalid local endpoint.' }

# The desktop generates a new self-signed key on each start. Require that
# exact public key on the local connection. The site uses normal HTTPS.
$curl = Join-Path $env:SystemRoot 'System32\curl.exe'
# Windows PowerShell 5.1 can write the console encoding's BOM before
# the first piped header, even when $OutputEncoding has no BOM. Keep
# the UTF-8 code page and restore the original encoding on every exit.
$previous = $null
$oldOutput = [Console]::OutputEncoding
if ($PSVersionTable.PSEdition -eq 'Desktop') {
    $encoding = [Console]::InputEncoding
    if ($encoding.CodePage -eq 65001 -and $encoding.GetPreamble().Length -gt 0) {
        $previous = $encoding
    }
}
try {
    if ($null -ne $previous) { [Console]::InputEncoding = $OutputEncoding }
    if ($isForm) {
        [Console]::OutputEncoding = $OutputEncoding
        $payload = '{"request":' + $Reason + ',"sessions":' + (ConvertTo-Json -InputObject $hints -Compress) + '}'
        if ($isTerminal) {
            $terminal = Join-Path $env:USERPROFILE ".astrlink\$directory\astrlink-input.exe"
            $result = @($payload | & $terminal $directory)
            if ($LASTEXITCODE -ne 0) { throw 'Terminal host unavailable.' }
            $result -join "`n"
            return
        }
        $reply = @($payload | & $curl -q -sS --globoff --noproxy '*' --proto '=https' --insecure --pinnedpubkey $pin `
            --header 'X-AstrLink-Client: local-skill' --header 'Content-Type: application/json' `
            --data-binary '@-' --include "https://127.0.0.1:$port$Path")
    } else {
        $reply = @($headers | & $curl -q -sS --globoff --noproxy '*' --proto '=https' --insecure --pinnedpubkey $pin `
            --header '@-' --include "https://127.0.0.1:$port$Path")
    }
    if ($LASTEXITCODE -ne 0) { throw "Local request failed ($LASTEXITCODE)." }
} finally {
    if ($isForm) { [Console]::OutputEncoding = $oldOutput }
    if ($null -ne $previous) { [Console]::InputEncoding = $previous }
}

# Read only the local response headers. curl 7.81 cannot extract an
# individual header with --write-out. Never scan the JSON for a reference.
$end = [Array]::IndexOf($reply, '')
if ($end -lt 1 -or $end + 1 -ge $reply.Length -or $reply[0] -notmatch '^HTTP/') {
    throw 'Invalid local response.'
}
$selector = $null
for ($i = 1; $i -lt $end; $i++) {
    if ($reply[$i] -match '^X-AstrLink-Reuse-Ref:\s*(.*)$') {
        $value = $Matches[1]
        if ($selector -or $value -cnotmatch '\Aalr_[A-Z2-7]{26,64}\z') {
            throw 'Invalid approval reference.'
        }
        $selector = $value
    }
}
if ($selector) { [Console]::Error.WriteLine($selector) }
$reply[($end + 1)..($reply.Length - 1)] -join "`n"
