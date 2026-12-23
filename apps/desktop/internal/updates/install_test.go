package updates

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/QuantumNous/astrlink/desktop/internal/updatearchive"
)

func TestWindowsRollbackRetriesEveryEntryBeforeRelaunch(t *testing.T) {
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
	retry, forward, ok := strings.Cut(script, "function Move-Entry")
	if !ok || !strings.Contains(retry, "function Move-WithRetry") || !strings.Contains(retry, "Move-Item -LiteralPath $a -Destination $b") ||
		!strings.Contains(retry, "if ($n -ge 60) { throw }; Start-Sleep -Milliseconds 250") || !strings.Contains(forward, "Move-WithRetry $a $b") {
		t.Fatal("missing bounded retry for file moves")
	}
	_, rollback, ok := strings.Cut(forward, "while ($journal.Count) {")
	if !ok || strings.Contains(rollback, "Move-Item") || strings.Contains(rollback, "$journal.Push") {
		t.Fatal("rollback must retry moves without journaling them again")
	}
	for _, step := range []string{
		"$move = $journal.Pop()",
		"try { Move-WithRetry $move[0] $move[1] }",
		"catch { Write-Warning", "\n  }",
		"if (Test-Path -LiteralPath $exe -PathType Leaf) {",
		"Start-Process -FilePath $exe -WorkingDirectory $p.Target", "throw",
	} {
		_, rollback, ok = strings.Cut(rollback, step)
		if !ok {
			t.Fatalf("missing or out-of-order rollback step %q", step)
		}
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
