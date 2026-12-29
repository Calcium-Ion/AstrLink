$ErrorActionPreference = "Stop"

$bundleDir = Join-Path $env:RUNNER_TEMP "astrlink-bundle-scan"
$smokeDir = Join-Path $env:RUNNER_TEMP "astrlink-smoke"
$installDir = Join-Path $env:RUNNER_TEMP "astrlink-installed"
Remove-Item $bundleDir, $smokeDir, $installDir -Recurse -Force -ErrorAction SilentlyContinue
New-Item -ItemType Directory -Force -Path $bundleDir, $smokeDir, $installDir | Out-Null

# What the NSGo packaging scripts write for Windows x64: the installer and, with updates,
# the archive the app updates from.
$installers = @(Get-ChildItem "build/windows-amd64/astrlink-setup-*-amd64.exe")
if ($installers.Count -ne 1) { throw "Expected one Windows NSIS installer, found $($installers.Count)" }
$installer = $installers[0]
Write-Host "Installer SHA-256: $((Get-FileHash $installer.FullName -Algorithm SHA256).Hash.ToLowerInvariant())"

& 7z x $installer.FullName "-o$bundleDir" -y | Out-Null
if ($LASTEXITCODE -ne 0) { throw "Unable to inspect installer" }
$archives = @(Get-ChildItem $bundleDir -Recurse -Filter "*.7z")
foreach ($archive in $archives) {
  $inner = Join-Path $bundleDir ("inner-" + [guid]::NewGuid().ToString("N"))
  New-Item -ItemType Directory -Force -Path $inner | Out-Null
  & 7z x $archive.FullName "-o$inner" -y | Out-Null
  if ($LASTEXITCODE -ne 0) { throw "Unable to inspect embedded archive" }
}

foreach ($archive in @(Get-ChildItem "build/windows-amd64/astrlink-*-windows-amd64.tar.gz")) {
  $inner = Join-Path $bundleDir "update-archive"
  New-Item -ItemType Directory -Force -Path $inner | Out-Null
  & tar -xzf $archive.FullName -C $inner
  if ($LASTEXITCODE -ne 0) { throw "Unable to inspect update archive" }
}

& bun ../../scripts/check-no-production-models.mjs --packaged $bundleDir
if ($LASTEXITCODE -ne 0) { throw "Production model artifact found" }
$vc = Get-Content "scripts/windows-vc-runtime.json" -Raw | ConvertFrom-Json
$redists = @(Get-ChildItem $bundleDir -Recurse -Filter "vc_redist.x64.exe")
if ($redists.Count -ne 1) { throw "Expected one bundled VC runtime" }
if ((Get-FileHash $redists[0].FullName -Algorithm SHA256).Hash.ToLowerInvariant() -ne $vc.sha256) { throw "Bundled VC runtime hash mismatch" }
$webview = @(Get-ChildItem $bundleDir -Recurse -Filter "MicrosoftEdgeWebview2Setup.exe")
if ($webview.Count -ne 1) { throw "Missing Evergreen bootstrapper" }
$sig = Get-AuthenticodeSignature -LiteralPath $webview[0].FullName
if ($sig.Status -ne 'Valid' -or $sig.SignerCertificate.Subject -notmatch 'O=Microsoft Corporation') { throw "Invalid Evergreen signature" }
$directml = @(Get-ChildItem $bundleDir -Recurse -Filter "DirectML.dll" | Where-Object { $_.FullName -notlike "*\update-archive\*" })
if ($directml.Count -ne 1) { throw "Expected one bundled DirectML.dll" }

$install = Start-Process -FilePath $installer.FullName -ArgumentList @("/S", "/D=$installDir") -PassThru
if (-not $install.WaitForExit(120000)) {
  $install.Kill()
  throw "Silent installer timed out"
}
if ($install.ExitCode -notin @(0,3010)) { throw "Silent installer failed: $($install.ExitCode)" }
$marker = Join-Path $installDir "licenses\user-file.txt"
Set-Content -LiteralPath $marker -Value "preserve"

function Invoke-SilentUpgrade {
  $upgrade = Start-Process -FilePath $installer.FullName -ArgumentList @("/S", "/UPDATE") -PassThru
  if (-not $upgrade.WaitForExit(120000)) {
    $upgrade.Kill()
    throw "Silent upgrade timed out"
  }
  return $upgrade.ExitCode
}

function Get-InstallSnapshot {
  Get-ChildItem -LiteralPath $installDir -File -Force -Recurse | ForEach-Object {
    Get-FileHash -LiteralPath $_.FullName -Algorithm SHA256
  }
}

# Simulate a distinct previous release in this disposable install. A same-build
# reinstall alone would hide an early version write or a partial overwrite.
$appKey = "HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\com.astrlink.desktop"
$registration = Get-ItemProperty -LiteralPath $appKey
if ($registration.InstallLocation -ne $installDir -or -not $registration.DisplayVersion) { throw "Invalid test install registration" }
$packageFiles = @(Get-InstallSnapshot)
$previousVersion = "0.0.0-lock-test"
Set-ItemProperty -LiteralPath $appKey -Name DisplayVersion -Value $previousVersion
foreach ($name in @("AstrLink.exe", "bin\astrlink-core.exe", "bin\DirectML.dll")) {
  [IO.File]::AppendAllText((Join-Path $installDir $name), $previousVersion)
}
$previousFiles = @(Get-InstallSnapshot)
$lock = [IO.File]::Open((Join-Path $installDir "bin\DirectML.dll"), [IO.FileMode]::Open, [IO.FileAccess]::Read, [IO.FileShare]::None)
try {
  $lockedExit = Invoke-SilentUpgrade
  if ($lockedExit -ne 1603) { throw "Expected locked upgrade to fail with 1603, got $lockedExit" }
} finally {
  $lock.Dispose()
}
if ((Get-ItemPropertyValue -LiteralPath $appKey -Name DisplayVersion) -ne $previousVersion -or
    (Compare-Object $previousFiles @(Get-InstallSnapshot) -Property Path,Hash)) {
  throw "Locked upgrade changed the installed version or files"
}

$upgradeExit = Invoke-SilentUpgrade
if ($upgradeExit -notin @(0,3010)) { throw "Silent upgrade failed: $upgradeExit" }
if ((Get-ItemPropertyValue -LiteralPath $appKey -Name DisplayVersion) -ne $registration.DisplayVersion -or
    (Compare-Object $packageFiles @(Get-InstallSnapshot) -Property Path,Hash)) {
  throw "Unlocked upgrade did not restore the packaged version and files"
}
if (-not (Test-Path $marker) -or -not (Test-Path "$installDir/.mygo-files")) { throw "Upgrade lost portable data or ownership" }
$repository = (Resolve-Path (Join-Path $PSScriptRoot "../../..")).Path
foreach ($name in @("LICENSE", "LICENSING.md", "LICENSES/AGPL-3.0.txt")) {
  $installed = Join-Path $installDir "licenses/$name"
  $source = Join-Path $repository $name
  if ((Get-FileHash $installed -Algorithm SHA256).Hash -ne (Get-FileHash $source -Algorithm SHA256).Hash) {
    throw "Packaged $name does not match the repository license file"
  }
}
$names = @("AstrLink.exe", "astrlink-core.exe", "astrlink-cli.exe", "astrlink-input.exe", "astrlink-privacy-worker.exe", "astrlink-classifier-worker.exe", "DirectML.dll")
$files = @{}
foreach ($name in $names) {
  $matches = @(Get-ChildItem $installDir -Recurse -File -Filter $name)
  if ($matches.Count -ne 1) { throw "Expected one installed $name" }
  $files[$name] = $matches[0].FullName
}

foreach ($name in @("AstrLink.exe", "astrlink-core.exe", "astrlink-cli.exe", "astrlink-input.exe", "astrlink-privacy-worker.exe", "astrlink-classifier-worker.exe")) {
  $bytes = [IO.File]::ReadAllBytes($files[$name])
  if ($bytes.Length -lt 64 -or $bytes[0] -ne 0x4D -or $bytes[1] -ne 0x5A) { throw "$name is not PE" }
  $offset = [BitConverter]::ToInt32($bytes, 0x3C)
  if ($offset -lt 0 -or $offset + 24 -gt $bytes.Length -or $bytes[$offset] -ne 0x50 -or $bytes[$offset + 1] -ne 0x45) { throw "$name has invalid PE header" }
  if ([BitConverter]::ToUInt16($bytes, $offset + 4) -ne 0x8664) { throw "$name is not x64" }
}

function Start-WorkerSmoke([string]$path) {
  $stdout = Join-Path $smokeDir ((Split-Path $path -Leaf) + ".stdout.log")
  $stderr = Join-Path $smokeDir ((Split-Path $path -Leaf) + ".stderr.log")
  $process = Start-Process -FilePath $path -WorkingDirectory (Split-Path $path) -RedirectStandardOutput $stdout -RedirectStandardError $stderr -PassThru
  # No model is passed: reaching the argument validator proves that the native
  # loader succeeded. Both workers deliberately exit 1 in this case.
  if (-not $process.WaitForExit(15000)) {
    $process.Kill()
    throw "$(Split-Path $path -Leaf) startup timed out"
  }
  if ($process.ExitCode -ne 1 -or (Get-Content $stderr -Raw) -notmatch "startup_or_protocol_failure") {
    throw "$(Split-Path $path -Leaf) failed to load its runtime: exit $($process.ExitCode)"
  }
  Write-Host "Verified worker loader: $(Split-Path $path -Leaf)"
}
Start-WorkerSmoke $files["astrlink-privacy-worker.exe"]
Start-WorkerSmoke $files["astrlink-classifier-worker.exe"]

function Stop-SmokeDesktop($desktopProcess, $coreProcess) {
  # The desktop owns Core's kill-on-close Job Object. Both the desktop stop
  # and the resulting Core termination are asynchronous on Windows.
  try {
    if (-not $desktopProcess.HasExited) {
      Stop-Process -InputObject $desktopProcess -Force -ErrorAction SilentlyContinue
    }
    if (-not $desktopProcess.WaitForExit(15000)) {
      throw "Desktop PID $($desktopProcess.Id) did not exit before uninstall"
    }
    if ($null -ne $coreProcess -and -not $coreProcess.WaitForExit(15000)) {
      throw "Core PID $($coreProcess.Id) did not exit with the desktop"
    }
  } finally {
    $desktopProcess.Dispose()
    if ($null -ne $coreProcess) { $coreProcess.Dispose() }
  }
}

$desktopStdout = Join-Path $smokeDir "AstrLink.stdout.log"
$desktopStderr = Join-Path $smokeDir "AstrLink.stderr.log"
$smokeCore = $null
$desktop = Start-Process -FilePath $files["AstrLink.exe"] -WorkingDirectory (Split-Path $files["AstrLink.exe"]) -RedirectStandardOutput $desktopStdout -RedirectStandardError $desktopStderr -PassThru
try {
  $ready = $false
  for ($attempt = 0; $attempt -lt 30; $attempt++) {
    Start-Sleep -Seconds 1
    if ($desktop.HasExited) { throw "AstrLink.exe exited during startup" }
    # The desktop spawns Core to serve inference. A different listener may
    # answer /v1/models while this instance has fallen back to a random port.
    $listener = Get-NetTCPConnection -LocalAddress 127.0.0.1 -LocalPort 18317 -State Listen -ErrorAction SilentlyContinue
    if (-not $listener) { continue }
    $owner = Get-CimInstance Win32_Process -Filter "ProcessId = $($listener.OwningProcess)"
    if ($owner.ParentProcessId -ne $desktop.Id -or $owner.ExecutablePath -ne $files["astrlink-core.exe"]) {
      throw "Port 18317 is not owned by the launched desktop's Core process"
    }
    try {
      $response = Invoke-WebRequest -Uri "http://127.0.0.1:18317/v1/models" -NoProxy -SkipHttpErrorCheck -TimeoutSec 2
    } catch { continue }
    if ($desktop.HasExited) { throw "AstrLink.exe exited before readiness" }
    if ($response.StatusCode -in @(200, 401, 403)) {
      # Pin the verified listener's process handle while it is still alive.
      $smokeCore = [System.Diagnostics.Process]::GetProcessById($owner.ProcessId)
      $null = $smokeCore.Handle
      $ready = $true
      break
    }
  }
  if (-not $ready) { throw "desktop did not expose /v1/models" }
} finally {
  Stop-SmokeDesktop $desktop $smokeCore
}
$protocol = (Get-Item "HKCU:\Software\Classes\astrlink\shell\open\command").GetValue("")
if ($protocol -ne ('"{0}\AstrLink.exe" "%1"' -f $installDir)) { throw "Unexpected URL scheme handler" }
$elapsed = [System.Diagnostics.Stopwatch]::StartNew()
$uninstall = Start-Process -FilePath "$installDir\Uninstall.exe" -ArgumentList "/S _?=$installDir" -PassThru
$exited = $uninstall.WaitForExit(120000)
if (-not $exited -or $uninstall.ExitCode -ne 0) {
  $reason = if ($exited) { "exit code $($uninstall.ExitCode)" } else { "timeout" }
  $remaining = foreach ($file in $packageFiles) {
    if ($file.Path -notin @($marker, "$installDir\Uninstall.exe") -and (Test-Path -LiteralPath $file.Path)) {
      [IO.Path]::GetRelativePath($installDir, $file.Path)
    }
  }
  $report = "Uninstall failed ($reason, $($elapsed.ElapsedMilliseconds) ms). Registered: $(Test-Path -LiteralPath $appKey). Remaining payload: $($remaining -join ', ')"
  Set-Content -LiteralPath (Join-Path $smokeDir "uninstall.log") -Value $report
  throw $report
}
if ((Test-Path -LiteralPath $appKey) -or -not (Test-Path -LiteralPath $marker)) { throw "Unsafe uninstall" }
# _?= runs Uninstall.exe in place, so Windows can keep that image mapped.
foreach ($file in $packageFiles) {
  if ($file.Path -in @($marker, "$installDir\Uninstall.exe")) { continue }
  if (Test-Path -LiteralPath $file.Path) { throw "Uninstall left an owned file: $($file.Path)" }
}
Write-Host "Windows install, upgrade and uninstall verification passed"
