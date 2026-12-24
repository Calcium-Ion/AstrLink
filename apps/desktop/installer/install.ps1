# Install the latest Windows x64 release for the current user.
$ErrorActionPreference = 'Stop'
$base = 'https://github.com/Calcium-Ion/AstrLink/releases/latest/download'
$checksums = (Invoke-WebRequest -UseBasicParsing "$base/SHA256SUMS").Content
if ($checksums -is [byte[]]) { $checksums = [Text.Encoding]::UTF8.GetString($checksums) }
if ($checksums -notmatch '(?m)^([0-9a-f]{64})\s+\*?(astrlink-setup-[0-9A-Za-z.+_-]+-amd64\.exe)\r?$') {
  throw 'Missing Windows checksum'
}
$hash, $name = $Matches[1], $Matches[2]
$work = New-Item -ItemType Directory -Path (Join-Path ([IO.Path]::GetTempPath()) ([guid]::NewGuid()))
try {
  $file = Join-Path $work.FullName $name
  Invoke-WebRequest -UseBasicParsing "$base/$name" -OutFile $file
  if ((Get-FileHash -LiteralPath $file -Algorithm SHA256).Hash -ne $hash) { throw 'Setup checksum mismatch' }
  $setup = Start-Process -FilePath $file -ArgumentList '/S' -PassThru -Wait
  if ($setup.ExitCode -eq 3010) { Write-Warning 'Restart Windows to complete setup.' }
  elseif ($setup.ExitCode -ne 0) { throw "AstrLink installation failed ($($setup.ExitCode))" }
} finally {
  Remove-Item -LiteralPath $work.FullName -Recurse -Force
}
