package updates

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/QuantumNous/astrlink/desktop/internal/realpath"
	"github.com/QuantumNous/astrlink/desktop/internal/updatearchive"
)

func waitHandleExited(h windows.Handle, timeout time.Duration) bool {
	if h == 0 {
		return true
	}
	wait, err := windows.WaitForSingleObject(h, uint32(timeout.Milliseconds()))
	return err == nil && wait == windows.WAIT_OBJECT_0
}

func terminateAndCloseHandle(h *windows.Handle) {
	if h == nil || *h == 0 {
		return
	}
	handle := *h
	*h = 0
	defer windows.CloseHandle(handle)
	if !waitHandleExited(handle, 0) {
		_ = windows.TerminateProcess(handle, 1)
		_, _ = windows.WaitForSingleObject(handle, 5000)
	}
}

func openVerifiedProcessHandle(pid int, wantExe string) windows.Handle {
	if pid <= 0 {
		return 0
	}
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return 0
	}
	var buf [windows.MAX_PATH]uint16
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &n); err != nil {
		_ = windows.CloseHandle(h)
		return 0
	}
	gotExe := windows.UTF16ToString(buf[:n])
	resolvedGot, err := realpath.Resolve(gotExe)
	if err != nil || resolvedGot == "" {
		_ = windows.CloseHandle(h)
		return 0
	}
	resolvedWant, err := realpath.Resolve(wantExe)
	if err != nil || resolvedWant == "" || !strings.EqualFold(resolvedGot, resolvedWant) {
		_ = windows.CloseHandle(h)
		return 0
	}
	return h
}

func TestWindowsUpdateSysProcAttrUsesCreateNoWindow(t *testing.T) {
	attr := windowsUpdateSysProcAttr()
	if !attr.HideWindow {
		t.Fatal("expected HideWindow=true")
	}
	if attr.CreationFlags&windows.DETACHED_PROCESS != 0 {
		t.Fatalf("DETACHED_PROCESS breaks Windows PowerShell 5.1 startup: flags=%#x", attr.CreationFlags)
	}
	if attr.CreationFlags&windows.CREATE_NO_WINDOW == 0 || attr.CreationFlags&windows.CREATE_NEW_PROCESS_GROUP == 0 {
		t.Fatalf("expected CREATE_NEW_PROCESS_GROUP|CREATE_NO_WINDOW, got %#x", attr.CreationFlags)
	}
}

func TestStartWindowsHelperRejectsEarlyExitWithoutReadyMarker(t *testing.T) {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	cmd := exec.Command(filepath.Join(system, "WindowsPowerShell/v1.0/powershell.exe"), "-NoProfile", "-NonInteractive", "-Command", "exit 0")
	cmd.Dir = work
	cmd.SysProcAttr = windowsUpdateSysProcAttr()
	err = startWindowsHelper(cmd, filepath.Join(work, windowsHelperReadyFile), 5*time.Second)
	if err == nil || !strings.Contains(err.Error(), "exited before starting (exit code 0)") {
		t.Fatalf("startWindowsHelper = %v, want early exit code 0 error", err)
	}
	if cmd.ProcessState == nil {
		t.Fatal("expected cmd.Wait() to reap the early-exiting helper")
	}
}

func TestWindowsReadyWriteFailureLeavesNoEmptyBackup(t *testing.T) {
	work, target := t.TempDir(), t.TempDir()
	dir := filepath.Join(work, "payload")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "AstrLink.exe"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := updatearchive.WriteFileList(target, []string{"AstrLink.exe"}); err != nil {
		t.Fatal(err)
	}
	// Fail after the helper has created backup but before it can signal readiness.
	if err := os.Mkdir(filepath.Join(work, windowsHelperReadyFile+".tmp"), 0o700); err != nil {
		t.Fatal(err)
	}
	commit, err := preparePlatform(work, dir, target, "")
	if err != nil {
		t.Fatal(err)
	}
	detached, err := commit()
	if detached || err == nil || !strings.Contains(err.Error(), "exited before starting") || hasBackup(work) {
		t.Fatalf("failed readiness: detached=%v err=%v backup=%v", detached, err, hasBackup(work))
	}
}

func TestStartWindowsHelperRejectsDeadHelperEvenWithReadyMarker(t *testing.T) {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	readyPath := filepath.Join(work, windowsHelperReadyFile)
	cmd := exec.Command(filepath.Join(system, "WindowsPowerShell/v1.0/powershell.exe"), "-NoProfile", "-NonInteractive", "-Command",
		`$tmp = Join-Path $PWD.Path 'helper-ready.tmp'; [IO.File]::WriteAllText($tmp, "$PID"); [IO.File]::Move($tmp, (Join-Path $PWD.Path 'helper-ready')); exit 0`)
	cmd.Dir = work
	cmd.SysProcAttr = windowsUpdateSysProcAttr()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(cmd.Process.Pid))
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	// Wait for the child to exit while keeping its handle un-reaped inside cmd.
	if !waitHandleExited(h, 5*time.Second) {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatal("child did not exit before readiness check")
	}
	data, err := os.ReadFile(readyPath)
	if err != nil || strings.TrimSpace(string(data)) != strconv.Itoa(cmd.Process.Pid) {
		_ = cmd.Wait()
		t.Fatalf("expected valid helper-ready marker for PID %d before rejection check, got %q (err=%v)", cmd.Process.Pid, data, err)
	}
	err = waitWindowsHelperReady(cmd, readyPath, 2*time.Second)
	if err == nil || !strings.Contains(err.Error(), "exited before starting (exit code 0)") {
		t.Fatalf("waitWindowsHelperReady = %v, want rejection of already-exited helper", err)
	}
	if cmd.ProcessState == nil {
		t.Fatal("expected cmd.Wait() to reap the dead helper")
	}
}

func TestStartWindowsHelperTimesOutAndReapsHungHelper(t *testing.T) {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	cmd := exec.Command(filepath.Join(system, "WindowsPowerShell/v1.0/powershell.exe"), "-NoProfile", "-NonInteractive", "-Command", "Start-Sleep -Seconds 30")
	cmd.Dir = work
	cmd.SysProcAttr = windowsUpdateSysProcAttr()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, uint32(cmd.Process.Pid))
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatal(err)
	}
	t.Cleanup(func() { terminateAndCloseHandle(&h) })

	err = waitWindowsHelperReady(cmd, filepath.Join(work, windowsHelperReadyFile), 250*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "timed out before starting") {
		t.Fatalf("waitWindowsHelperReady = %v, want timeout error", err)
	}
	if cmd.ProcessState == nil {
		t.Fatal("expected cmd.Wait() to reap the timed-out helper")
	}
	if !waitHandleExited(h, 3*time.Second) {
		t.Fatal("timed-out helper process was not terminated")
	}
	_ = windows.CloseHandle(h)
	h = 0
}

func buildWindowsGUITestBinary(t *testing.T, name, source string) string {
	t.Helper()
	srcDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(srcDir, "go.mod"), []byte("module example.com/winupdatetest\n\ngo 1.24\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mainGo := filepath.Join(srcDir, "main.go")
	if err := os.WriteFile(mainGo, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(srcDir, name)
	cmd := exec.CommandContext(t.Context(), "go", "build", "-ldflags=-H=windowsgui", "-o", out, ".")
	cmd.Dir = srcDir
	env := slices.DeleteFunc(os.Environ(), func(entry string) bool {
		k, _, _ := strings.Cut(entry, "=")
		return strings.EqualFold(k, "GOFLAGS") || strings.EqualFold(k, "GOWORK")
	})
	cmd.Env = append(env, "GOWORK=off")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build %s: %v\n%s", name, err, output)
	}
	return out
}

func TestWindowsGUISubsystemUpdateReplacesAndRelaunches(t *testing.T) {
	// Build a genuine GUI-subsystem PE executable (no console attached, matching
	// AstrLink.exe) used as the replacement target so Start-AstrLink executes a
	// real Windows binary and proves relaunch arguments, working directory and
	// clean exit.
	newExe := buildWindowsGUITestBinary(t, "AstrLink.exe", `package main
import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)
func main() {
	wd, _ := os.Getwd()
	tmp := filepath.Join(wd, "relaunch-ok.tmp")
	dst := filepath.Join(wd, "relaunch-ok.txt")
	payload := strconv.Itoa(os.Getpid()) + "|" + wd + "|" + strings.Join(os.Args[1:], ",")
	_ = os.WriteFile(tmp, []byte(payload), 0o600)
	_ = os.Rename(tmp, dst)
}
`)
	newBytes, err := os.ReadFile(newExe)
	if err != nil {
		t.Fatal(err)
	}

	// Build a second GUI-subsystem parent (no console attached) that invokes
	// powershell.exe with the exact production flags (CREATE_NEW_PROCESS_GROUP |
	// CREATE_NO_WINDOW, HideWindow: true, no redirected stdio) to verify #179
	// directly from a GUI-subsystem process.
	guiLauncher := buildWindowsGUITestBinary(t, "gui-launcher.exe", `package main
import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)
func main() {
	script := os.Args[1]
	sys := os.Args[2]
	cmd := exec.Command(filepath.Join(sys, "WindowsPowerShell/v1.0/powershell.exe"), "-NoProfile", "-NonInteractive", "-Command", script)
	cmd.Dir = os.TempDir()
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: 0x00000200 | 0x08000000, // CREATE_NEW_PROCESS_GROUP | CREATE_NO_WINDOW
	}
	if err := cmd.Run(); err != nil {
		os.Exit(2)
	}
}
`)

	parent := t.TempDir()
	target := filepath.Join(parent, "O'Brien [1] AstrLink [v1")
	work := filepath.Join(parent, ".astrlink-update-gui")
	dir := filepath.Join(work, "payload")
	for _, sub := range []string{"bin", "licenses"} {
		if err := os.MkdirAll(filepath.Join(target, sub), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(target, "AstrLink.exe"), []byte("old-exe"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "AstrLink.exe"), newBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	for root, content := range map[string]string{target: "old", dir: "new"} {
		if err := os.WriteFile(filepath.Join(root, "THIRD_PARTY_NOTICES.txt"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "bin", "worker.txt"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "licenses", "LICENSE"), []byte(content), 0o444); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(target, "user-file.txt"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := updatearchive.WriteFileList(target, []string{"AstrLink.exe", "THIRD_PARTY_NOTICES.txt", "bin", "licenses"}); err != nil {
		t.Fatal(err)
	}

	// Start a dummy parent process that stays alive until we stop it after the
	// helper signals helper-ready, proving both the handshake and parent wait.
	system, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	powershellExe := filepath.Join(system, "WindowsPowerShell/v1.0/powershell.exe")
	waiter := exec.Command(powershellExe, "-NoProfile", "-NonInteractive", "-Command", "Start-Sleep -Seconds 30")
	waiter.SysProcAttr = windowsUpdateSysProcAttr()
	if err := waiter.Start(); err != nil {
		t.Fatal(err)
	}
	var waiterDone bool
	var helperHandle, relaunchedHandle windows.Handle
	t.Cleanup(func() {
		if !waiterDone && waiter.Process != nil {
			_ = waiter.Process.Kill()
			_ = waiter.Wait()
		}
		// Use only handles opened against verified processes so cleanup never
		// reopens a recycled PID after exit.
		terminateAndCloseHandle(&helperHandle)
		terminateAndCloseHandle(&relaunchedHandle)
	})

	// First, exercise the production installPlatformWithParent handshake directly.
	args := []string{"--profile", "O'Brien [canary]", `a "quoted" value`, `C:\path with spaces\`, ""}
	plan, err := planFiles(dir, target, "AstrLink.exe")
	if err != nil {
		t.Fatal(err)
	}
	detached, err := installPlatformWithParent(work, dir, target, plan, waiter.Process.Pid, args)
	if err != nil || !detached {
		t.Fatalf("installPlatformWithParent = (%v, %v), want (true, nil)", detached, err)
	}
	readyBytes, err := os.ReadFile(filepath.Join(work, windowsHelperReadyFile))
	if err != nil {
		t.Fatalf("missing %s after installPlatformWithParent: %v", windowsHelperReadyFile, err)
	}
	helperPID, err := strconv.Atoi(strings.TrimSpace(string(readyBytes)))
	if err != nil || helperPID <= 0 {
		t.Fatalf("invalid helper PID in %s: %q (%v)", windowsHelperReadyFile, readyBytes, err)
	}
	// Capture the live helper handle while waiter is still running so the PID
	// cannot be recycled before we observe its exit.
	helperHandle = openVerifiedProcessHandle(helperPID, powershellExe)
	if helperHandle == 0 {
		t.Fatalf("helper PID %d is not a live powershell.exe process", helperPID)
	}

	if info, err := os.Stat(filepath.Join(work, "backup")); err != nil || !info.IsDir() {
		t.Fatalf("missing backup directory at readiness: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(target, "AstrLink.exe")); err != nil || string(got) != "old-exe" {
		t.Fatalf("installation changed before parent exit: %v", err)
	}
	// End the simulated parent process so WaitForExit unblocks and replacement runs.
	_ = waiter.Process.Kill()
	_ = waiter.Wait()
	waiterDone = true

	if !waitHandleExited(helperHandle, 25*time.Second) {
		updateErr, _ := os.ReadFile(filepath.Join(work, "update-error.txt"))
		t.Fatalf("detached update helper PID %d did not exit (update-error=%q)", helperPID, updateErr)
	}
	_ = windows.CloseHandle(helperHandle)
	helperHandle = 0

	relaunchMarker := filepath.Join(target, "relaunch-ok.txt")
	deadline := time.Now().Add(10 * time.Second)
	var relaunched []byte
	for time.Now().Before(deadline) {
		relaunched, err = os.ReadFile(relaunchMarker)
		if err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		updateErr, _ := os.ReadFile(filepath.Join(work, "update-error.txt"))
		t.Fatalf("updated binary did not relaunch: %v (update-error=%q)", err, updateErr)
	}
	parts := strings.SplitN(string(relaunched), "|", 3)
	if len(parts) != 3 {
		t.Fatalf("unexpected relaunch marker: %q", relaunched)
	}
	relaunchedPID, _ := strconv.Atoi(parts[0])
	relaunchedHandle = openVerifiedProcessHandle(relaunchedPID, filepath.Join(target, "AstrLink.exe"))
	if relaunchedHandle != 0 {
		if !waitHandleExited(relaunchedHandle, 5*time.Second) {
			t.Fatalf("relaunched binary PID %d did not exit", relaunchedPID)
		}
		_ = windows.CloseHandle(relaunchedHandle)
		relaunchedHandle = 0
	}
	resolvedGot, err := realpath.Resolve(parts[1])
	if err != nil || resolvedGot == "" {
		t.Fatalf("resolve relaunch directory %q: %v", parts[1], err)
	}
	resolvedTarget, err := realpath.Resolve(target)
	if err != nil || resolvedTarget == "" {
		t.Fatalf("resolve target %q: %v", target, err)
	}
	if !strings.EqualFold(resolvedGot, resolvedTarget) || !slices.Equal(strings.Split(parts[2], ","), args) {
		t.Fatalf("relaunch marker = %q (resolved %q vs %q), want target + %q", relaunched, resolvedGot, resolvedTarget, args)
	}
	for file, want := range map[string]string{
		"THIRD_PARTY_NOTICES.txt": "new",
		"bin/worker.txt":          "new",
		"licenses/LICENSE":        "new",
		"user-file.txt":           "keep",
	} {
		got, err := os.ReadFile(filepath.Join(target, file))
		if err != nil || string(got) != want {
			t.Fatalf("%s = %q, %v, want %q", file, got, err, want)
		}
	}
	if _, err := os.Stat(work); !os.IsNotExist(err) {
		t.Fatalf("work directory was not removed: %v", err)
	}

	// Second, prove a genuine -H=windowsgui parent (no console) launches
	// powershell.exe cleanly with CREATE_NEW_PROCESS_GROUP | CREATE_NO_WINDOW.
	guiMarker := filepath.Join(t.TempDir(), "gui-ps-ok.txt")
	script := "[IO.File]::WriteAllText('" + strings.ReplaceAll(guiMarker, "'", "''") + "', 'ok')"
	guiCmd := exec.CommandContext(t.Context(), guiLauncher, script, system)
	if err := guiCmd.Run(); err != nil {
		t.Fatalf("gui-launcher failed: %v", err)
	}
	got, err := os.ReadFile(guiMarker)
	if err != nil || string(got) != "ok" {
		t.Fatalf("PowerShell from GUI-subsystem parent did not write marker: got=%q err=%v", got, err)
	}
}
