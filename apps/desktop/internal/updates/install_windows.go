package updates

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

const (
	windowsHelperReadyFile    = "helper-ready"
	windowsHelperStartTimeout = 15 * time.Second
	windowsHelperPollInterval = 25 * time.Millisecond
)

// windowsUpdateSysProcAttr launches Windows PowerShell 5.1 hidden without
// DETACHED_PROCESS. PowerShell is a console-subsystem binary whose host exits
// immediately with status 0 when started detached without a console (#179);
// CREATE_NO_WINDOW gives it a hidden console host without flashing a window.
func windowsUpdateSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NO_WINDOW,
	}
}

func installPlatform(work, dir, target, _ string) (bool, error) {
	return installPlatformWithParent(work, dir, target, os.Getpid(), relaunchArgs(os.Args[1:]))
}

func installPlatformWithParent(work, dir, target string, parentPID int, launchArgs []string) (bool, error) {
	plan, err := planFiles(dir, target, "AstrLink.exe")
	if err != nil {
		return false, err
	}
	var args []string
	for _, arg := range launchArgs {
		args = append(args, syscall.EscapeArg(arg))
	}
	data, err := json.Marshal(struct {
		filePlan
		Parent      int
		Target, Dir string
		Args        []string
	}{plan, parentPID, target, dir, args})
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
	cmd.SysProcAttr = windowsUpdateSysProcAttr()
	if err = startWindowsHelper(cmd, filepath.Join(work, windowsHelperReadyFile), windowsHelperStartTimeout); err != nil {
		return false, err
	}
	return true, nil
}

// startWindowsHelper starts cmd and waits until the PowerShell script atomically
// publishes readyPath with its own PID while still alive. If PowerShell exits
// prematurely (even with exit code 0) or hangs, the caller keeps the app running
// and recovers Core instead of quitting into an uninstalled update.
func startWindowsHelper(cmd *exec.Cmd, readyPath string, timeout time.Duration) error {
	if err := cmd.Start(); err != nil {
		return err
	}
	return waitWindowsHelperReady(cmd, readyPath, timeout)
}

func waitWindowsHelperReady(cmd *exec.Cmd, readyPath string, timeout time.Duration) error {
	handle, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(cmd.Process.Pid))
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return fmt.Errorf("inspect update helper: %w", err)
	}
	defer windows.CloseHandle(handle)

	wantPID := strconv.Itoa(cmd.Process.Pid)
	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(windowsHelperPollInterval)
	defer ticker.Stop()
	for {
		wait, waitErr := windows.WaitForSingleObject(handle, 0)
		if waitErr != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return fmt.Errorf("wait update helper: %w", waitErr)
		}
		if wait == windows.WAIT_OBJECT_0 {
			var code uint32
			_ = windows.GetExitCodeProcess(handle, &code)
			_ = cmd.Wait()
			return fmt.Errorf("update helper exited before starting (exit code %d)", code)
		}
		if data, readErr := os.ReadFile(readyPath); readErr == nil && strings.TrimSpace(string(data)) == wantPID {
			// Re-verify the helper is still alive before releasing it.
			wait, waitErr = windows.WaitForSingleObject(handle, 0)
			if waitErr != nil {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
				return fmt.Errorf("wait update helper: %w", waitErr)
			}
			if wait == windows.WAIT_OBJECT_0 {
				var code uint32
				_ = windows.GetExitCodeProcess(handle, &code)
				_ = cmd.Wait()
				return fmt.Errorf("update helper exited before starting (exit code %d)", code)
			}
			_ = cmd.Process.Release()
			return nil
		}
		if time.Now().After(deadline) {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return errors.New("update helper timed out before starting")
		}
		<-ticker.C
	}
}

// Use literal paths, retry locked workers, and keep the plan, journal and
// remaining backups on failure. Never remove a directory from the install.
const replaceWindows = `
$ErrorActionPreference = 'Stop'
$work = $PWD.Path
$p = Get-Content -LiteralPath .\plan.json -Raw -Encoding UTF8 | ConvertFrom-Json
$readyTmp = Join-Path $work 'helper-ready.tmp'
[IO.File]::WriteAllText($readyTmp, "$PID")
[IO.File]::Move($readyTmp, (Join-Path $work 'helper-ready'))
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
  $updateError = $_ | Out-String
  try { $updateError | Set-Content -LiteralPath .\update-error.txt -Encoding UTF8 } catch { }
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
