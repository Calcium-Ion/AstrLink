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
	for _, arg := range os.Args[1:] {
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
function Move-Entry($from, $to, $name) {
  $a = Join-Path $from $name
  $b = Join-Path $to $name
  for ($n=0; ; $n++) {
    try { Move-Item -LiteralPath $a -Destination $b; break }
    catch { if ($n -ge 60) { throw }; Start-Sleep -Milliseconds 250 }
  }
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
  while ($journal.Count) {
    $move = $journal.Pop()
    Move-Item -LiteralPath $move[0] -Destination $move[1]
  }
  Start-Process -FilePath $exe -WorkingDirectory $p.Target
  throw
}
Set-Location -LiteralPath $p.Target
[Environment]::CurrentDirectory = $p.Target
Remove-Item -LiteralPath $work -Recurse -Force`
