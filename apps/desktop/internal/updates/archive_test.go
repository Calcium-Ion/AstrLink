package updates

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/QuantumNous/astrlink/desktop/internal/updatearchive"
)

func TestArchiveVerificationAndFallback(t *testing.T) {
	k := newTestKey(t)
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "app"), []byte("new"), 0755); err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := updatearchive.WriteArchive(&b, src, []string{"app"}); err != nil {
		t.Fatal(err)
	}
	raw := b.Bytes()
	base := repository + "/releases/download/v2.0.0/"
	bad := []byte("not a delta")
	offer := manifest{Version: "2.0.0", URL: base + "astrlink-2.0.0-linux-amd64.tar.gz", Size: int64(len(raw)), Signature: k.sign(raw), Deltas: []delta{{From: "1.0.0", URL: base + "astrlink-1.0.0-to-2.0.0-linux-amd64.delta", Size: int64(len(bad)), Signature: k.sign(bad)}}}
	for _, tc := range []string{"invalid delta", "wrong key", "bad signature", "truncated", "version", "target", "url", "not newer"} {
		t.Run(tc, func(t *testing.T) {
			u := ArchiveUpdater{CurrentVersion: "1.0.0", PublicKey: k.public, Target: testTarget, AppPath: t.TempDir()}
			m := offer
			payload := raw
			switch tc {
			case "wrong key":
				u.PublicKey = newTestKey(t).public
			case "bad signature":
				m.Signature = k.sign(bad)
			case "truncated":
				payload = raw[:len(raw)-1]
			case "version":
				m.Version = "3.0.0"
			case "target":
				u.Target = "windows-amd64"
			case "url":
				m.URL = "https://example.org/archive"
			case "not newer":
				u.CurrentVersion = m.Version
			}
			body, _ := json.Marshal(m)
			var requests []string
			installer, err := u.Check(t.Context(), body, func(_ context.Context, name string) (io.ReadCloser, error) {
				requests = append(requests, name)
				if name == m.URL {
					return io.NopCloser(bytes.NewReader(payload)), nil
				}
				return io.NopCloser(bytes.NewReader(bad)), nil
			})
			switch tc {
			case "version", "target", "url":
				if err == nil {
					t.Fatal("accepted mismatched update")
				}
				return
			case "not newer":
				if installer != nil || err != nil {
					t.Fatalf("not newer: %v %v", installer, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			work := t.TempDir()
			dir := filepath.Join(work, "payload")
			if runtime.GOOS == "darwin" {
				dir = filepath.Join(dir, "AstrLink.app")
			}
			err = installer.(*archiveInstaller).unpack(t.Context(), work, dir, nil)
			if len(requests) != 2 || requests[1] != m.URL {
				t.Fatal(requests)
			}
			if tc == "invalid delta" {
				if err != nil {
					t.Fatal(err)
				}
				if b, err := os.ReadFile(filepath.Join(work, "payload", "app")); err != nil || string(b) != "new" {
					t.Fatal(err)
				}
			} else if err == nil {
				t.Fatal("accepted corrupt fallback")
			}
		})
	}
}
