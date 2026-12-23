package shell

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestServiceCompletionAndCancellation(t *testing.T) {
	m, _, _ := testApp(t)
	if err := worker(m, func() error { return WriteClipboard("clipboard ✓") }); err != nil || m.Clipboard != "clipboard ✓" {
		t.Fatal("clipboard", err)
	}
	m.OpenURL = func(string) bool { return false }
	if err := worker(m, func() error { return OpenURL("https://example.org") }); err == nil {
		t.Fatal("system refusal lost")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := await(ctx, func(*core.Scope, func(bool, error)) { t.Error("started canceled service") }); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := worker(m, func() error {
		return Notify(t.Context(), NotificationOptions{Title: "Usage", Body: "Ready", Silent: true})
	}); err != nil || len(m.Notifications) != 1 || m.Notifications[0].ID == "" {
		t.Fatal("notification", err)
	}
}

func TestPickAndSaveInTestHost(t *testing.T) {
	m, _, _ := testApp(t)
	dir := t.TempDir()
	file := filepath.Join(dir, "source.txt")
	if err := os.WriteFile(file, []byte("from disk"), 0600); err != nil {
		t.Fatal(err)
	}
	var path *string
	pick := func(folder bool) error {
		return worker(m, func() error { var err error; path, err = PickPath(folder, dir); return err })
	}
	if err := pick(false); err != nil || path != nil {
		t.Fatal("cancel", err)
	}
	m.PickFiles = func(nsgotest.FilePick) []core.File { return []core.File{{Path: file}} }
	m.PickDirectories = func(nsgotest.DirectoryPick) []core.Directory { return []core.Directory{{Path: dir}} }
	if err := pick(false); err != nil || path == nil || *path != file {
		t.Fatal("file", err)
	}
	if err := pick(true); err != nil || path == nil || *path != dir {
		t.Fatal("folder", err)
	}
	save := func(data []byte, src string) error {
		return worker(m, func() error { var err error; path, err = Save(t.Context(), "test.txt", data, src); return err })
	}
	if err := save([]byte("ignored"), ""); err != nil || path != nil {
		t.Fatal("save cancel", err)
	}
	target := filepath.Join(dir, "target.txt")
	m.SaveFile = func(nsgotest.FileSave) string { return target }
	for _, c := range []struct {
		data      []byte
		src, want string
	}{{[]byte("text"), "", "text"}, {nil, file, "from disk"}} {
		if err := save(c.data, c.src); err != nil || path == nil || *path != target {
			t.Fatal("save", err)
		}
		if got, err := os.ReadFile(target); err != nil || string(got) != c.want {
			t.Fatalf("saved %q: %v", got, err)
		}
	}
}
