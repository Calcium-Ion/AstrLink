package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	archive "github.com/QuantumNous/astrlink/desktop/internal/updatearchive"
)

func TestSignedReleases(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(nil)
	encode := base64.StdEncoding.EncodeToString
	if _, err := signingKey(encode(key), encode(pub)); err != nil {
		t.Fatal(err)
	}
	wrong, _, _ := ed25519.GenerateKey(nil)
	if _, err := signingKey(encode(key), encode(wrong)); err == nil {
		t.Fatal("wrong key accepted")
	}
	target := "linux-amd64"
	feed := releases + "latest/download/" + archive.ManifestName(target)
	files := map[string][]byte{}
	get := func(raw string) (io.ReadCloser, error) {
		data, ok := files[raw]
		if !ok {
			return nil, os.ErrNotExist
		}
		return io.NopCloser(bytes.NewReader(data)), nil
	}
	payload := make([]byte, 64<<10)
	rand.Read(payload)
	for i := 1; i <= 5; i++ {
		dir := t.TempDir()
		version := fmt.Sprintf("1.0.%d", i)
		p := packer{dir, target, version, "v" + version, key, get}
		if err := archive.WriteFileList(dir, []string{"astrlink"}); err != nil {
			t.Fatal(err)
		}
		payload[0] = byte(i)
		if err := os.WriteFile(filepath.Join(dir, "astrlink"), payload, 0755); err != nil {
			t.Fatal(err)
		}
		if err := p.pack(); err != nil {
			t.Fatal(err)
		}
		read := func(name string) []byte {
			t.Helper()
			b, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			return b
		}
		files[feed] = read(archive.ManifestName(target))
		var m archive.Manifest
		if err := json.Unmarshal(files[feed], &m); err != nil {
			t.Fatal(err)
		}
		files[m.URL] = read(archive.ArchiveName(version, target))
		sum := sha256.Sum256(files[m.URL])
		if err := archive.Verify(pub, sum[:], m.Signature); err != nil {
			t.Fatal(err)
		}
		want := min(3, i-1)
		if i == 5 {
			want--
		}
		if len(m.Deltas) != want || len(m.Previous) != min(2, want) {
			t.Fatalf("version %d: %+v", i, m)
		}
		for _, d := range m.Deltas {
			sum := sha256.Sum256(read(archive.DeltaName(d.From, version, target)))
			if d.Size >= m.Size || archive.Verify(pub, sum[:], d.Signature) != nil {
				t.Fatal(d)
			}
		}
		if i == 4 {
			files[m.URL][0] ^= 1
		}
	}
}
