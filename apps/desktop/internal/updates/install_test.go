package updates

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/astrlink/desktop/internal/updatearchive"
)

func TestCleanLegacyLeftoversRemovesOnlyMyGoSwapEntries(t *testing.T) {
	dir := t.TempDir()
	for _, file := range []string{
		".AstrLink.exe.old-4212",
		".astrlink.old-99",
		".plugin.old-123",
		"AstrLink.exe",
		".bin.old-12",
		".AstrLink.exe.old-backup",
		".AstrLink.exe.old-+123",
		".notes.old-42",
		"notes.old-12",
	} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := updatearchive.WriteFileList(dir, []string{"AstrLink.exe", "astrlink", "bin", "plugin", ".bin.old-12"}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, ".bin.old-777", "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	cleanLegacyLeftoversIn(dir)
	for _, removed := range []string{".AstrLink.exe.old-4212", ".astrlink.old-99", ".bin.old-777", ".plugin.old-123"} {
		if _, err := os.Stat(filepath.Join(dir, removed)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s was not removed (err=%v)", removed, err)
		}
	}
	for _, kept := range []string{"AstrLink.exe", ".mygo-files", ".bin.old-12", ".AstrLink.exe.old-backup", ".AstrLink.exe.old-+123", ".notes.old-42", "notes.old-12"} {
		if _, err := os.Stat(filepath.Join(dir, kept)); err != nil {
			t.Errorf("%s should have been kept: %v", kept, err)
		}
	}
}

func TestCleanLegacyLeftoversRequiresExplicitOwnership(t *testing.T) {
	for _, mode := range []string{"missing", "empty", "unlisted"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			var owned []string
			if mode == "unlisted" {
				owned = []string{"plugin"}
			}
			if mode != "missing" {
				if err := updatearchive.WriteFileList(dir, owned); err != nil {
					t.Fatal(err)
				}
			}
			var files []string
			for _, base := range []string{"lib", "share", "notes", "bin", "AstrLink.exe", "astrlink"} {
				path := filepath.Join(dir, "."+base+".old-2026", "user.txt")
				if err := os.Mkdir(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte("personal"), 0o600); err != nil {
					t.Fatal(err)
				}
				files = append(files, path)
			}
			cleanLegacyLeftoversIn(dir)
			for _, path := range files {
				if data, err := os.ReadFile(path); err != nil || string(data) != "personal" {
					t.Errorf("%s changed: %q, %v", path, data, err)
				}
			}
		})
	}
}

func TestLegacyLeftoverWindowsCaseAliases(t *testing.T) {
	const name = ".Bin.old-2026"
	if !isLegacyUpdateLeftover("windows", name, []string{"bin"}) ||
		isLegacyUpdateLeftover("windows", name, []string{"bin", ".BIN.old-2026"}) ||
		isLegacyUpdateLeftover("linux", name, []string{"bin"}) {
		t.Fatal("legacy cleanup did not respect platform name matching")
	}
}

func TestLauncherArgsPreserveLoginBeforeNSGoFiltering(t *testing.T) {
	const launcher = "/opt/astrlink/astrlink-launch"
	const marker = "--nsgo-launched-at-login"
	filtered := []string{"astrlink", "--profile", "A B"}
	for _, tc := range []struct {
		cmdline string
		want    []string
	}{
		{"astrlink\x00" + marker + "\x00", []string{launcher, marker}},
		{"/usr/bin/astrlink\x00--profile\x00A B\x00" + marker + "\x00\x00", []string{launcher, "--profile", "A B", marker, ""}},
		{"astrlink\x00", []string{launcher}},
		{"", []string{launcher, "--profile", "A B"}},
		{"truncated\x00--nsgo-laun", []string{launcher, "--profile", "A B"}},
	} {
		if got := launcherArgs(launcher, []byte(tc.cmdline), filtered); !slices.Equal(got, tc.want) {
			t.Errorf("launcherArgs(%q) = %q, want %q", tc.cmdline, got, tc.want)
		}
	}
}

func TestDesktopInitKeepsLauncherEnvironment(t *testing.T) {
	values := []string{
		"ASTRLINK_ORIGINAL_LIBS=/session/lib", "ASTRLINK_ORIGINAL_DATA=/session/share",
		"LD_LIBRARY_PATH=/bundle/lib:/session/lib", "XDG_DATA_DIRS=/bundle/share:/session/share",
	}
	if os.Getenv("ASTRLINK_TEST_LAUNCHER") == "1" {
		for _, item := range values {
			if !slices.Contains(os.Environ(), item) {
				t.Errorf("desktop initialization lost %s", item)
			}
		}
		return
	}
	// Start a fresh desktop package init with the launcher's native environment.
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestDesktopInitKeepsLauncherEnvironment$")
	cmd.Env = append(append(os.Environ(), "ASTRLINK_TEST_LAUNCHER=1"), values...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("desktop init: %v\n%s", err, out)
	}
}

func windowsUpdateScript(t *testing.T) string {
	t.Helper()
	// The PowerShell literal is in a Windows-only file. Check it on every host.
	source, err := os.ReadFile("install_windows.go")
	if err != nil {
		t.Fatal(err)
	}
	_, script, ok := strings.Cut(string(source), "const replaceWindows = `")
	if !ok {
		t.Fatal("missing Windows update script")
	}
	script, _, _ = strings.Cut(script, "`")
	return strings.ReplaceAll(script, "\r\n", "\n")
}

func TestWindowsRollbackRetriesEveryEntryBeforeRelaunch(t *testing.T) {
	source, err := os.ReadFile("install_windows.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(source), "windows.CREATE_NO_WINDOW") || strings.Contains(string(source), "windows.DETACHED_PROCESS") {
		t.Fatal("install_windows.go must use CREATE_NO_WINDOW and never DETACHED_PROCESS")
	}
	script := windowsUpdateScript(t)
	setup, forward, ok := strings.Cut(script, "[IO.File]::Move($readyTmp, (Join-Path $work 'helper-ready'))")
	if !ok || strings.Contains(script, "Wait-Process") || strings.Contains(script, "Start-Process") || strings.Contains(setup, "catch [System.ArgumentException]") {
		t.Fatal("expected atomic readiness, bounded parent wait and literal process launch")
	}
	_, parent, found := strings.Cut(setup, "[Diagnostics.Process]::GetProcessById([int]$p.Parent)")
	_, ready, pinned := strings.Cut(parent, "$null = $parentProc.Handle")
	if !found || !pinned || !strings.Contains(ready, "[IO.File]::WriteAllText($readyTmp, \"$PID\")") {
		t.Fatal("must acquire the parent handle before creating or publishing helper-ready")
	}
	for _, step := range []string{
		"Test-Path -LiteralPath $p.Target -PathType Container",
		"Test-Path -LiteralPath $p.Dir -PathType Container",
		"$backup = New-Item -ItemType Directory -Path .\\backup", "$journal = [Collections.Stack]::new()",
		"function Start-AstrLink", "$psi.UseShellExecute = $false", "[void][Diagnostics.Process]::Start($psi)",
	} {
		if !strings.Contains(setup, step) {
			t.Fatalf("missing pre-ready step %q", step)
		}
	}
	retry, move, ok := strings.Cut(setup, "function Move-Entry")
	if !ok || !strings.Contains(retry, "function Move-WithRetry") || !strings.Contains(retry, "Move-Item -LiteralPath $a -Destination $b -Force") ||
		!strings.Contains(retry, "if ($n -ge 60) { throw }; Start-Sleep -Milliseconds 250") || !strings.Contains(move, "Move-WithRetry $a $b") ||
		!strings.Contains(move, "Add-Content -LiteralPath .\\rollback.jsonl") {
		t.Fatal("missing bounded retry for file moves")
	}
	const launch = "Start-AstrLink $exe $p.Target $p.Args"
	beforeMoves, install, ok := strings.Cut(forward, "foreach ($name in $p.Old)")
	if !ok || !strings.Contains(beforeMoves, "if (-not $parentProc.WaitForExit(30000)) { throw") ||
		!strings.Contains(beforeMoves, "finally {\n    $parentProc.Dispose()") ||
		strings.Contains(beforeMoves, "Move-Entry") || !strings.Contains(beforeMoves, "$parentExited = $true") {
		t.Fatal("must wait for parent exit before replacing any files")
	}
	success, rollback, ok := strings.Cut(install, "\n} catch {\n")
	if !ok || strings.Contains(rollback, "Move-Item") || strings.Contains(rollback, "$journal.Push") {
		t.Fatal("rollback must retry moves without journaling them again")
	}
	if strings.Contains(rollback, "Remove-Item") || strings.Count(rollback, launch) != 1 ||
		!strings.Contains(success, "Remove-Item -LiteralPath $work") || !strings.Contains(success, launch) {
		t.Fatal("failed rollback must retain the work directory, journal and backups")
	}
	for _, step := range []string{
		"try { $_ | Out-String | Set-Content -LiteralPath .\\update-error.txt -Encoding UTF8 } catch { }",
		"if (-not $parentExited) { throw }", "$rollbackFailed = $false", "while ($journal.Count) {",
		"$move = $journal.Pop()",
		"try { Move-WithRetry $move[0] $move[1] }",
		"catch {\n      $rollbackFailed = $true", "Write-Warning", "\n  }",
		"if ((-not $rollbackFailed) -and (Test-Path -LiteralPath $exe -PathType Leaf)) {",
		launch,
		"} elseif ($rollbackFailed) {", "Rollback incomplete", "$work\\backup", "$work\\rollback.jsonl",
		"Set-Content -LiteralPath .\\rollback-error.txt", "throw $message",
	} {
		_, rollback, ok = strings.Cut(rollback, step)
		if !ok {
			t.Fatalf("missing or out-of-order rollback step %q", step)
		}
	}
}

func TestWindowsRollbackFaultInjection(t *testing.T) {
	shell := "pwsh"
	if runtime.GOOS == "windows" {
		shell = "powershell.exe"
	} else if _, err := exec.LookPath(shell); err != nil {
		t.Skip("PowerShell unavailable")
	}
	const (
		exitedPID = 2147483647
		start     = "[void][Diagnostics.Process]::Start($psi)"
	)
	for _, invalid := range []string{"installed", "payload", "backup", "parent"} {
		t.Run("invalid_"+invalid, func(t *testing.T) {
			work := t.TempDir()
			for _, name := range []string{"installed", "payload"} {
				if name == invalid {
					continue
				}
				if err := os.Mkdir(filepath.Join(work, name), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			parent := os.Getpid()
			if invalid == "parent" {
				parent = exitedPID
			} else if err := os.WriteFile(filepath.Join(work, invalid), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			plan, err := json.Marshal(map[string]any{
				"Target": filepath.Join(work, "installed"), "Dir": filepath.Join(work, "payload"), "Parent": parent,
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(work, "plan.json"), plan, 0o600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(t.Context(), shell, "-NoProfile", "-NonInteractive", "-Command", windowsUpdateScript(t))
			cmd.Dir = work
			if out, err := cmd.CombinedOutput(); err == nil {
				t.Fatalf("invalid %s accepted: %s", invalid, out)
			}
			if _, err := os.Stat(filepath.Join(work, "helper-ready")); !os.IsNotExist(err) {
				t.Fatalf("published readiness despite invalid %s: %v", invalid, err)
			}
		})
	}
	for _, tc := range []struct {
		name     string
		locked   bool
		logFails bool
		timeout  bool
	}{
		{name: "locked", locked: true},
		{name: "restored"},
		{name: "log_write_fails", logFails: true},
		{name: "parent_timeout", timeout: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			work := t.TempDir()
			target, dir := filepath.Join(work, "installed"), filepath.Join(work, "payload")
			for root, version := range map[string]string{target: "old", dir: "new"} {
				if err := os.MkdirAll(filepath.Join(root, "bin"), 0755); err != nil {
					t.Fatal(err)
				}
				for _, name := range []string{"AstrLink.exe", "bin/worker"} {
					if err := os.WriteFile(filepath.Join(root, name), []byte(version), 0600); err != nil {
						t.Fatal(err)
					}
				}
			}
			// The last forward move fails after both replacements are in place.
			plan, err := json.Marshal(map[string]any{
				"Target": target, "Dir": dir, "Parent": os.Getpid(), "Locked": tc.locked, "LogFails": tc.logFails,
				"Old": []string{"AstrLink.exe", "bin"}, "New": []string{"AstrLink.exe", "bin", "missing"},
				"Args": []string{"--profile", `"O'Brien [1]"`},
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(work, "plan.json"), plan, 0600); err != nil {
				t.Fatal(err)
			}
			// Exercise the real retry loop, journal, best-effort error logging
			// and filesystem. Inject a sharing violation on inverse move or a
			// disk-full error while recording update-error.txt.
			const harness = `
function Start-Sleep { }
function Set-Content($LiteralPath, $Encoding, [Parameter(ValueFromPipeline=$true)]$Value) {
  process {
    if ($p.LogFails -and $LiteralPath -eq '.\update-error.txt') {
      throw 'disk full'
    }
    Microsoft.PowerShell.Management\Set-Content -LiteralPath $LiteralPath -Encoding $Encoding -Value $Value
  }
}
function Move-Item($LiteralPath, $Destination, [switch]$Force) {
  if ($p.Locked -and $LiteralPath -eq (Join-Path $p.Target 'bin') -and $Destination -eq (Join-Path $p.Dir 'bin')) {
    throw 'replacement bin locked'
  }
  Microsoft.PowerShell.Management\Move-Item -LiteralPath $LiteralPath -Destination $Destination -Force:$Force
}
`
			script := strings.Replace(windowsUpdateScript(t), start, `Microsoft.PowerShell.Management\Set-Content -LiteralPath .\started -Value $psi.Arguments -Encoding UTF8`, 1)
			if tc.timeout {
				script = strings.Replace(script, "WaitForExit(30000)", "WaitForExit(0)", 1)
			} else {
				// Pin the live test process, then simulate its exit after readiness.
				script = strings.Replace(script, "$parentProc.WaitForExit(30000)", "$true", 1)
			}
			cmd := exec.CommandContext(t.Context(), shell, "-NoProfile", "-NonInteractive", "-Command", harness+script)
			cmd.Dir = work
			out, err := cmd.CombinedOutput()
			if err == nil {
				t.Fatal("missing update entry did not abort installation")
			}
			check := func(name, want string) {
				t.Helper()
				data, err := os.ReadFile(filepath.Join(work, name))
				if err != nil || !strings.Contains(string(data), want) {
					t.Fatalf("%s: %q, %v, PowerShell: %s", name, data, err, out)
				}
			}
			check("installed/AstrLink.exe", "old")
			if tc.timeout {
				check("update-error.txt", "Parent process did not exit within 30s")
				check("installed/bin/worker", "old")
				check("payload/AstrLink.exe", "new")
				for _, file := range []string{"started", "rollback.jsonl"} {
					if _, err := os.Stat(filepath.Join(work, file)); !os.IsNotExist(err) {
						t.Fatalf("parent timeout created %s: %v", file, err)
					}
				}
			} else if tc.locked {
				if _, err := os.Stat(filepath.Join(work, "started")); !os.IsNotExist(err) {
					t.Fatal("started a partially restored installation")
				}
				check("backup/bin/worker", "old")
				check("installed/bin/worker", "new")
				check("rollback.jsonl", "bin")
				check("rollback-error.txt", "Rollback incomplete")
			} else {
				check("installed/bin/worker", "old")
				check("started", `--profile "O'Brien [1]"`)
				if !tc.logFails {
					check("update-error.txt", "missing")
				}
			}
		})
	}
	t.Run("success", func(t *testing.T) {
		parent := t.TempDir()
		target := filepath.Join(parent, "O'Brien [1] AstrLink [v1")
		work := filepath.Join(parent, ".astrlink-update-test")
		dir := filepath.Join(work, "payload")
		for root, version := range map[string]string{target: "old", dir: "new"} {
			for _, sub := range []string{"bin", "licenses"} {
				if err := os.MkdirAll(filepath.Join(root, sub), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			for _, file := range []string{"AstrLink.exe", "THIRD_PARTY_NOTICES.txt", "bin/worker", "licenses/LICENSE"} {
				mode := os.FileMode(0o600)
				if file == "licenses/LICENSE" {
					mode = 0o444
				}
				if err := os.WriteFile(filepath.Join(root, file), []byte(version), mode); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := os.WriteFile(filepath.Join(target, "user-file.txt"), []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := updatearchive.WriteFileList(target, []string{"AstrLink.exe", "THIRD_PARTY_NOTICES.txt", "bin", "licenses"}); err != nil {
			t.Fatal(err)
		}
		plan, err := planFiles(dir, target, "AstrLink.exe")
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(struct {
			filePlan
			Parent      int
			Target, Dir string
			Args        []string
		}{plan, os.Getpid(), target, dir, nil})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(work, "plan.json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
		marker := filepath.Join(parent, "launched.txt")
		record := fmt.Sprintf(`Set-Content -LiteralPath '%s' -Value ($psi.FileName + '|' + $psi.WorkingDirectory) -Encoding UTF8`, strings.ReplaceAll(marker, "'", "''"))
		script := strings.Replace(windowsUpdateScript(t), start, record, 1)
		script = strings.Replace(script, "$parentProc.WaitForExit(30000)", "$true", 1)
		cmd := exec.CommandContext(t.Context(), shell, "-NoProfile", "-NonInteractive", "-Command", script)
		cmd.Dir = work
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("success update failed: %v\n%s", err, out)
		}
		for file, want := range map[string]string{
			"AstrLink.exe":            "new",
			"THIRD_PARTY_NOTICES.txt": "new",
			"bin/worker":              "new",
			"licenses/LICENSE":        "new",
			"user-file.txt":           "keep",
		} {
			got, err := os.ReadFile(filepath.Join(target, file))
			if err != nil || string(got) != want {
				t.Fatalf("%s = %q, %v, want %q", file, got, err, want)
			}
		}
		launched, err := os.ReadFile(marker)
		if err != nil || !strings.Contains(string(launched), filepath.Join(target, "AstrLink.exe")+"|"+target) {
			t.Fatalf("Start-AstrLink marker = %q, %v", launched, err)
		}
		if _, err := os.Stat(work); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("update work directory was not cleaned up: %v", err)
		}
	})
}

func TestMacOSReplaceBundleReusesDockTileAndOmitsEmptyArgs(t *testing.T) {
	source, err := os.ReadFile("install_darwin.go")
	if err != nil {
		t.Fatal(err)
	}
	_, script, ok := strings.Cut(string(source), "const replaceBundle = `")
	if !ok {
		t.Fatal("missing macOS replaceBundle script")
	}
	script, _, _ = strings.Cut(script, "`")
	if strings.Contains(script, "/usr/bin/open -n") {
		t.Fatal("replaceBundle must not pass -n to open after the previous process exited")
	}
	if !strings.Contains(script, `/usr/bin/open "$target" --args "$@"`) || !strings.Contains(script, `/usr/bin/open "$target"`) {
		t.Fatalf("unexpected open invocation in replaceBundle:\n%s", script)
	}
	if runtime.GOOS == "windows" {
		return
	}
	// Run the script logic with a stub open command and a dead PID to verify
	// both argument handling and rollback behavior.
	for _, tc := range []struct {
		name     string
		args     []string
		failOpen bool
		wantVer  string
		wantLog  string
	}{
		{name: "no args", wantVer: "new", wantLog: "TARGET\n"},
		{name: "with args", args: []string{"--flag", "a b"}, wantVer: "new", wantLog: "TARGET|--args|--flag|a b\n"},
		{name: "rollback on open failure", failOpen: true, wantVer: "old", wantLog: "TARGET\nTARGET\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			target := filepath.Join(root, "AstrLink.app")
			work := filepath.Join(root, ".astrlink-update-test")
			staged := filepath.Join(work, "payload", "AstrLink.app")
			for dir, ver := range map[string]string{target: "old", staged: "new"} {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "ver"), []byte(ver), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			openLog := filepath.Join(root, "open.log")
			stubOpen := filepath.Join(root, "fake-open")
			stub := "#!/bin/sh\n" +
				"IFS='|'; printf '%s\\n' \"$*\" >> \"$STUB_OPEN_LOG\"\n" +
				"if [ -n \"$STUB_FAIL_ONCE\" ] && [ ! -f \"$STUB_FAIL_ONCE\" ]; then : > \"$STUB_FAIL_ONCE\"; exit 1; fi\n" +
				"exit 0\n"
			if err := os.WriteFile(stubOpen, []byte(stub), 0o755); err != nil {
				t.Fatal(err)
			}
			patched := strings.ReplaceAll(script, "/usr/bin/open", `"`+stubOpen+`"`)
			// Use a process that has already exited so kill -0 returns at once.
			dead := exec.Command("/bin/sh", "-c", "exit 0")
			if err := dead.Run(); err != nil {
				t.Fatal(err)
			}
			shArgs := append([]string{"-c", patched, "astrlink-update", strconv.Itoa(dead.Process.Pid), target, staged, work}, tc.args...)
			cmd := exec.Command("/bin/sh", shArgs...)
			cmd.Env = append(os.Environ(), "STUB_OPEN_LOG="+openLog)
			if tc.failOpen {
				cmd.Env = append(cmd.Env, "STUB_FAIL_ONCE="+filepath.Join(root, "failed-once"))
			}
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("replaceBundle failed: %v\n%s", err, out)
			}
			gotVer, err := os.ReadFile(filepath.Join(target, "ver"))
			if err != nil || string(gotVer) != tc.wantVer {
				t.Fatalf("installed version = %q (%v), want %q", gotVer, err, tc.wantVer)
			}
			gotLog, err := os.ReadFile(openLog)
			if err != nil {
				t.Fatal(err)
			}
			wantLog := strings.ReplaceAll(tc.wantLog, "TARGET", target)
			if string(gotLog) != wantLog {
				t.Fatalf("open calls = %q, want %q", gotLog, wantLog)
			}
			_, workErr := os.Stat(work)
			if !tc.failOpen && !errors.Is(workErr, os.ErrNotExist) {
				t.Fatalf("work dir was not cleaned up on success: %v", workErr)
			}
		})
	}
}

func TestDesktopExecQuoting(t *testing.T) {
	for exe, want := range map[string]string{
		"/opt/My App/astrlink-launch":  `Exec="/opt/My App/astrlink-launch"`,
		"/opt/100% %U/astrlink-launch": `Exec="/opt/100%% %%U/astrlink-launch"`,
		"/opt/\"$HOME\"/astrlink":      `Exec="/opt/\\"\\$HOME\\"/astrlink"`,
		"/opt/\\`/astrlink":            "Exec=\"/opt/" + strings.Repeat("\\", 6) + "`/astrlink\"",
	} {
		if got := desktopExec(exe); got != want {
			t.Errorf("desktopExec(%q) = %q, want %q", exe, got, want)
		}
	}
}

func TestBundleSignatures(t *testing.T) {
	for _, mode := range []string{"absent", "present", "bad-app", "bad-widget", "not-directory"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			widget := filepath.Join(dir, "Contents/PlugIns/AstrLinkWidgets.appex")
			if mode != "absent" {
				if err := os.MkdirAll(filepath.Dir(widget), 0755); err != nil {
					t.Fatal(err)
				}
				if mode == "not-directory" {
					if err := os.WriteFile(widget, nil, 0644); err != nil {
						t.Fatal(err)
					}
				} else if err := os.Mkdir(widget, 0755); err != nil {
					t.Fatal(err)
				}
			}
			var calls [][]string
			err := verifyBundleSignatures(dir, func(args ...string) ([]byte, error) {
				calls = append(calls, args)
				if (mode == "bad-app" && len(calls) == 1) || (mode == "bad-widget" && len(calls) == 2) {
					return nil, errors.New("invalid signature")
				}
				return nil, nil
			})
			if (err == nil) != (mode == "absent" || mode == "present") {
				t.Fatalf("verification result: %v", err)
			}
			if len(calls) == 0 || len(calls[0]) != 5 || !slices.Equal(calls[0][:3], []string{"--verify", "--strict", "-R"}) ||
				!strings.Contains(calls[0][3], `identifier "com.astrlink.desktop"`) || calls[0][4] != dir {
				t.Fatalf("missing outer identity check: %q", calls)
			}
			if mode == "present" || mode == "bad-widget" {
				if len(calls) != 2 || !slices.Equal(calls[1], []string{"--verify", "--strict", widget}) {
					t.Fatalf("unexpected widget check: %q", calls)
				}
			} else if len(calls) != 1 {
				t.Fatalf("unexpected nested check: %q", calls)
			}
		})
	}
}

func TestFilePlanWindowsCaseAliases(t *testing.T) {
	target := t.TempDir()
	if err := os.Mkdir(filepath.Join(target, "Bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Feed names individually so the duplicate is tested even when the
	// host filesystem cannot store both spellings in one directory.
	plan := filePlan{Old: []string{"bin"}}
	if err := plan.addEntry("windows", target, "Bin"); err != nil {
		t.Fatalf("owned entry rejected: %v", err)
	}
	if err := plan.addEntry("windows", target, "BIN"); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("case alias accepted: %v", err)
	}
	plan.New = nil
	if err := plan.addEntry("linux", target, "Bin"); err == nil {
		t.Fatal("unowned case variant accepted on Linux")
	}
}

func TestPortableInstallOwnershipAndRollback(t *testing.T) {
	for _, mode := range []string{"ok", "locked", "collision"} {
		t.Run(mode, func(t *testing.T) {
			work, dir, target := t.TempDir(), t.TempDir(), t.TempDir()
			write := func(root, name, content string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0755); err != nil {
					t.Fatal(err)
				}
			}
			write(target, "app", "old")
			write(target, "obsolete", "old")
			write(target, "personal", "mine")
			if err := updatearchive.WriteFileList(target, []string{"app", "obsolete"}); err != nil {
				t.Fatal(err)
			}
			write(dir, "app", "new")
			write(dir, "helper", "new")
			if mode == "collision" {
				write(dir, "personal", "conflict")
			}
			plan, err := planFiles(dir, target, "app")
			if mode == "collision" {
				if err == nil {
					t.Fatal("overwrite permitted")
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				err = swapFiles(work, dir, target, plan, func(a, b string) error {
					if mode == "locked" && a == filepath.Join(dir, "helper") {
						return errors.New("locked")
					}
					return os.Rename(a, b)
				})
				if (err != nil) != (mode == "locked") {
					t.Fatal(err)
				}
			}
			want := "old"
			if mode == "ok" {
				want = "new"
			}
			for name, content := range map[string]string{"app": want, "personal": "mine"} {
				if b, err := os.ReadFile(filepath.Join(target, name)); err != nil || string(b) != content {
					t.Fatalf("%s=%q %v", name, b, err)
				}
			}
			if _, err := os.Stat(filepath.Join(target, "obsolete")); os.IsNotExist(err) != (mode == "ok") {
				t.Fatal("obsolete ownership")
			}
		})
	}
}
