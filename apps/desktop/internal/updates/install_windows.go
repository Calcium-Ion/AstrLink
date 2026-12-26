package updates

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/windows"
)

func installPlatform(work, dir, target, _ string) (bool, error) {
	plan, err := planFiles(dir, target, "AstrLink.exe")
	if err != nil {
		return false, err
	}
	var args []string
	for _, arg := range relaunchArgs(os.Args[1:]) {
		args = append(args, syscall.EscapeArg(arg))
	}
	data, err := json.Marshal(struct {
		filePlan
		Parent      int
		Target, Dir string
		Args        []string
	}{plan, os.Getpid(), target, dir, args})
	if err != nil {
		return false, err
	}
	if err = os.WriteFile(filepath.Join(work, "plan.json"), data, 0600); err != nil {
		return false, err
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return false, err
	}
	cmd := exec.Command(filepath.Join(system, "WindowsPowerShell/v1.0/powershell.exe"), "-NoProfile", "-NonInteractive", "-Command", replaceWindows)
	cmd.Dir = work
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS}
	err = detach(cmd)
	return err == nil, err
}

// Use literal paths, retry locked workers, and keep the plan, journal and
// remaining backups on failure. Never remove a directory from the install.
const replaceWindows = `
$ErrorActionPreference = 'Stop'
$work = $PWD.Path
$p = Get-Content -LiteralPath .\plan.json -Raw -Encoding UTF8 | ConvertFrom-Json
Wait-Process -Id $p.Parent -ErrorAction SilentlyContinue
$backup = New-Item -ItemType Directory -Path .\backup
$journal = [Collections.Stack]::new()
function Move-WithRetry($a, $b) {
  for ($n=0; ; $n++) {
    try {
      # Never nest an old directory inside a replacement we couldn't move back.
      if (Test-Path -LiteralPath $b) { throw "Destination already exists: $b" }
      Move-Item -LiteralPath $a -Destination $b -Force
      return
    }
    catch { if ($n -ge 60) { throw }; Start-Sleep -Milliseconds 250 }
  }
}
function Move-Entry($from, $to, $name) {
  $a = Join-Path $from $name
  $b = Join-Path $to $name
  Move-WithRetry $a $b
  $journal.Push(@($b,$a))
  @($b,$a) | ConvertTo-Json -Compress | Add-Content -LiteralPath .\rollback.jsonl -Encoding UTF8
}
$exe = Join-Path $p.Target 'AstrLink.exe'
try {
  foreach ($name in $p.Old) {
    if (Test-Path -LiteralPath (Join-Path $p.Target $name)) { Move-Entry $p.Target $backup.FullName $name }
  }
  foreach ($name in $p.New) { Move-Entry $p.Dir $p.Target $name }
  $launch = @{ FilePath=$exe; WorkingDirectory=$p.Target }
  if ($p.Args) { $launch.ArgumentList=$p.Args }
  Start-Process @launch
} catch {
  $rollbackFailed = $false
  while ($journal.Count) {
    $move = $journal.Pop()
    try { Move-WithRetry $move[0] $move[1] }
    catch {
      $rollbackFailed = $true
      Write-Warning "Rollback failed for $($move[1]): $_"
    }
  }
  if ((-not $rollbackFailed) -and (Test-Path -LiteralPath $exe -PathType Leaf)) {
    Start-Process -FilePath $exe -WorkingDirectory $p.Target
  } elseif ($rollbackFailed) {
    $message = "Rollback incomplete. AstrLink was not restarted. Recover manually using $work\backup and $work\rollback.jsonl."
    $message | Set-Content -LiteralPath .\rollback-error.txt -Encoding UTF8
    throw $message
  }
  throw
}
Set-Location -LiteralPath $p.Target
[Environment]::CurrentDirectory = $p.Target
for ($n=0; $n -lt 8; $n++) {
  try { Remove-Item -LiteralPath $work -Recurse -Force; break }
  catch { Start-Sleep -Milliseconds 250 }
}`
