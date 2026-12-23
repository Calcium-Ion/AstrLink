package updatearchive

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestCompare(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{
		{"1.2.3", "1.2.3", 0},
		{"1.2.3", "1.2.10", -1},
		{"1.10.0", "1.9.9", 1},
		{"v2.0.0", "1.99.0", 1},
		{"1.2", "1.2.0", -1},
		{"1.0.0-beta.1", "1.0.0", -1},
		{"1.0.0-beta.2", "1.0.0-beta.10", -1},
		{"1.0.0-alpha", "1.0.0-beta", -1},
		{"1.0.0+build.5", "1.0.0", 0},
	} {
		if got := Compare(c.a, c.b); got != c.want {
			t.Errorf("Compare(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
		if got := Compare(c.b, c.a); got != -c.want {
			t.Errorf("Compare(%q, %q) = %d, want %d", c.b, c.a, got, -c.want)
		}
	}
}

func TestSignatures(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	pk, err := ParsePublicKey(base64.StdEncoding.EncodeToString(pub))
	if err != nil {
		t.Fatal(err)
	}
	sk, err := ParsePrivateKey(base64.StdEncoding.EncodeToString(priv))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("archive"))
	sig := Sign(sk, sum[:])
	if err := Verify(pk, sum[:], sig); err != nil {
		t.Fatal(err)
	}
	other := sha256.Sum256([]byte("tampered"))
	if Verify(pk, other[:], sig) == nil {
		t.Error("a tampered archive verified")
	}
	otherPub, _, _ := ed25519.GenerateKey(nil)
	if Verify(otherPub, sum[:], sig) == nil {
		t.Error("another key verified the signature")
	}
	if _, err := ParsePublicKey("not a key"); err == nil {
		t.Error("ParsePublicKey accepted garbage")
	}
}

func TestArchive(t *testing.T) {
	src := t.TempDir()
	write := func(name, content string, mode os.FileMode) {
		p := filepath.Join(src, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
	}
	write("App.app/Contents/MacOS/App", "binary", 0o755)
	write("App.app/Contents/Resources/data/a.txt", "a", 0o644)
	if runtime.GOOS != "windows" {
		if err := os.Symlink("data/a.txt", filepath.Join(src, "App.app/Contents/Resources/link")); err != nil {
			t.Fatal(err)
		}
	}
	var buf bytes.Buffer
	if err := WriteArchive(&buf, src, []string{"App.app"}); err != nil {
		t.Fatal(err)
	}
	dst := t.TempDir()
	if err := ExtractArchive(bytes.NewReader(buf.Bytes()), dst); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dst, "App.app/Contents/Resources/data/a.txt")); err != nil || string(b) != "a" {
		t.Errorf("a.txt = %q, %v", b, err)
	}
	if runtime.GOOS != "windows" {
		if info, err := os.Stat(filepath.Join(dst, "App.app/Contents/MacOS/App")); err != nil || info.Mode().Perm()&0o100 == 0 {
			t.Errorf("the executable lost its mode: %v", err)
		}
		if link, err := os.Readlink(filepath.Join(dst, "App.app/Contents/Resources/link")); err != nil || link != "data/a.txt" {
			t.Errorf("link = %q, %v", link, err)
		}
	}
}

func TestUpdateFilePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix permission bits")
	}
	modes := map[string]os.FileMode{"readonly": 0444, "executable": 0555, "shared": 0660}
	old := writeTree(t, map[string]string{"readonly": "old", "executable": "same", "shared": "old"})
	src := writeTree(t, map[string]string{"readonly": "new", "executable": "same", "shared": "new"})
	var entries []string
	for name, mode := range modes {
		entries = append(entries, name)
		if err := os.Chmod(filepath.Join(src, name), mode); err != nil {
			t.Fatal(err)
		}
	}
	for _, kind := range []string{"archive", "delta"} {
		t.Run(kind, func(t *testing.T) {
			var buf bytes.Buffer
			dst := filepath.Join(t.TempDir(), "app")
			var err error
			if kind == "archive" {
				err = WriteArchive(&buf, src, entries)
				if err == nil {
					err = ExtractArchive(bytes.NewReader(buf.Bytes()), dst)
				}
			} else {
				err = WriteDelta(&buf, "1.0.0", "1.1.0", old, src, nil)
				if err == nil {
					err = ApplyDelta(bytes.NewReader(buf.Bytes()), int64(buf.Len()), "1.0.0", "1.1.0", old, dst)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			for name, mode := range modes {
				info, err := os.Stat(filepath.Join(dst, name))
				if err != nil {
					t.Fatal(err)
				}
				if got := info.Mode().Perm(); got != mode {
					t.Errorf("%s mode = %o, want %o", name, got, mode)
				}
			}
		})
	}
}

func TestRejectUnsafeEntries(t *testing.T) {
	for _, h := range []tar.Header{
		{Name: "../outside"}, {Name: "sub/../outside"}, {Name: "/outside"}, {Name: "C:/outside"}, {Name: `..\outside`},
		{Name: "dir/link", Typeflag: tar.TypeSymlink, Linkname: "../../outside"},
		{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "/outside"},
		{Name: "hard", Typeflag: tar.TypeLink, Linkname: "outside"},
	} {
		var b bytes.Buffer
		gz := gzip.NewWriter(&b)
		tw := tar.NewWriter(gz)
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		tw.Close()
		gz.Close()
		if err := ExtractArchive(&b, t.TempDir()); err == nil {
			t.Errorf("accepted %+v", h)
		}
	}
}

func TestRejectLinkChainAcrossBoundary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink privileges")
	}
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	tw := tar.NewWriter(gz)
	for _, h := range []tar.Header{
		{Typeflag: tar.TypeSymlink, Name: "sub/up", Linkname: ".."},
		{Typeflag: tar.TypeSymlink, Name: "sub/escape", Linkname: "up/.."},
	} {
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
	}
	tw.Close()
	gz.Close()
	if err := ExtractArchive(&b, t.TempDir()); err == nil {
		t.Fatal("accepted indirect escape")
	}
}
