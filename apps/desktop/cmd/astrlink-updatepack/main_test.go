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
	"slices"
	"strings"
	"testing"
	"testing/synctest"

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
		for j, d := range m.Deltas {
			from := i - j - 1
			if i == 5 {
				from-- // The newest archive was corrupted below.
			}
			if d.From != fmt.Sprintf("1.0.%d", from) || j < len(m.Previous) && m.Previous[j].Version != d.From {
				t.Fatalf("unexpected archive order: %+v", m)
			}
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

func TestRCOnlyUpdatesPreviousPublishedRC(t *testing.T) {
	const target = "linux-amd64"
	const stable = "1.1.9"
	const previous = "1.2.0-rc.10"
	const current = "1.2.0-rc.12"
	_, key, _ := ed25519.GenerateKey(nil)
	payload := make([]byte, 64<<10)
	rand.Read(payload)
	files := map[string][]byte{releaseList + "1": []byte(`[
		{"tag_name":"v1.1.9","assets":[{"name":"update-linux-amd64.json"}]},
		{"tag_name":"v1.1.9-rc.7","prerelease":true,"assets":[{"name":"update-linux-amd64.json"}]},
		{"tag_name":"v1.2.0-beta.1","prerelease":true,"assets":[{"name":"update-linux-amd64.json"}]}
	]`)}
	pack := func(version string) archive.Manifest {
		t.Helper()
		dir := t.TempDir()
		p := packer{dir: dir, target: target, version: version, tag: "v" + version, key: key}
		p.get = func(raw string) (io.ReadCloser, error) {
			if raw == asset("v1.2.0-rc.9", archive.ManifestName(target)) || raw == asset("v1.2.0-rc.11", archive.ManifestName(target)) {
				return nil, os.ErrNotExist
			}
			b, ok := files[raw]
			if !ok {
				t.Errorf("unexpected download: %s", raw)
				return nil, os.ErrNotExist
			}
			return io.NopCloser(bytes.NewReader(b)), nil
		}
		if err := archive.WriteFileList(dir, []string{"astrlink"}); err != nil {
			t.Fatal(err)
		}
		payload[0]++
		if err := os.WriteFile(filepath.Join(dir, "astrlink"), payload, 0755); err != nil {
			t.Fatal(err)
		}
		if err := p.pack(); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(filepath.Join(dir, archive.ManifestName(target)))
		if err != nil {
			t.Fatal(err)
		}
		var m archive.Manifest
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		files[asset(p.tag, archive.ManifestName(target))] = b
		files[m.URL], err = os.ReadFile(filepath.Join(dir, archive.ArchiveName(version, target)))
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	prev := pack(previous)
	if prev.Size == 0 || len(prev.Deltas) != 0 || len(prev.Previous) != 0 {
		t.Fatalf("expected only the full archive: %+v", prev)
	}
	// Earlier releases published RC manifests with stable ancestry.
	prev.Previous = []archive.Archive{{Version: stable, Size: 1, URL: asset("v"+stable, archive.ArchiveName(stable, target))}}
	b, err := json.Marshal(prev)
	if err != nil {
		t.Fatal(err)
	}
	files[asset("v"+previous, archive.ManifestName(target))] = b
	files[releaseList+"1"] = []byte("[" + strings.Repeat("{},", 99) + "{}]")
	files[releaseList+"2"] = []byte(`[
		{"tag_name":"v1.2.0-rc.11","prerelease":true,"draft":true,"assets":[{"name":"update-linux-amd64.json"}]},
		{"tag_name":"v1.2.0-rc.9","prerelease":true,"assets":[{"name":"update-linux-amd64.json"}]},
		{"tag_name":"v1.2.0-rc.10","prerelease":true,"assets":[{"name":"update-linux-amd64.json"}]},
		{"tag_name":"v1.2.0-rc.12","prerelease":true,"assets":[{"name":"update-linux-amd64.json"}]},
		{"tag_name":"v1.2.0-rc.13","prerelease":true,"assets":[{"name":"update-linux-amd64.json"}]}
	]`)
	m := pack(current)
	if len(m.Deltas) != 1 || m.Deltas[0].From != previous || len(m.Previous) != 0 {
		t.Fatalf("unexpected RC history: %+v", m)
	}
	// Consecutive RCs work without the releases API.
	delete(files, releaseList+"1")
	if m := pack("1.2.0-rc.13"); len(m.Deltas) != 1 || m.Deltas[0].From != current {
		t.Fatalf("expected a delta from %s: %+v", current, m)
	}
}

func TestPreviousTagForLateIntelPackage(t *testing.T) {
	p := packer{target: "darwin-amd64", version: "2.0.0"}
	p.get = func(raw string) (io.ReadCloser, error) {
		switch raw {
		case releases + "latest/download/update-darwin-amd64.json":
			return nil, os.ErrNotExist
		case releaseList + "1":
			return io.NopCloser(strings.NewReader(`[
				{"tag_name":"v2.0.0-rc.1","prerelease":true,"assets":[{"name":"update-darwin-amd64.json"}]},
				{"tag_name":"v1.9.1","assets":[{"name":"update-darwin-arm64.json"}]},
				{"tag_name":"1.9.0","assets":[{"name":"update-darwin-amd64.json"}]}
			]`)), nil
		case asset("1.9.0", archive.ManifestName(p.target)):
			return io.NopCloser(strings.NewReader(`{"version":"1.9.0"}`)), nil
		}
		t.Fatalf("unexpected download: %s", raw)
		return nil, os.ErrNotExist
	}
	if m, err := p.published(); err != nil || m.Version != "1.9.0" {
		t.Fatalf("intel fallback: %+v, %v", m, err)
	}
}

func TestStableDeltasStartTogether(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started := make(chan string, 6)
		release := make(chan struct{})
		p := packer{target: "linux-amd64", version: "1.0.5", get: func(raw string) (io.ReadCloser, error) {
			started <- raw
			<-release
			return nil, os.ErrNotExist
		}}
		base := func(v string) archive.Archive {
			return archive.Archive{Version: v, Size: 1, URL: asset("v"+v, archive.ArchiveName(v, p.target))}
		}
		last := base("1.0.4")
		prev := archive.Manifest{Version: last.Version, Size: last.Size, URL: last.URL,
			Previous: []archive.Archive{last, base("1.0.5-rc.1"), base("1.0.3"), base("1.0.2"), base("1.0.1")}}
		m := archive.Manifest{Version: p.version}
		go p.deltas(&m, prev, nil)
		synctest.Wait()
		count := len(started)
		close(release)
		synctest.Wait()
		close(started)
		var got []string
		for raw := range started {
			got = append(got, raw)
		}
		slices.Sort(got)
		if count != 3 || !slices.Equal(got, []string{base("1.0.2").URL, base("1.0.3").URL, last.URL}) {
			t.Fatalf("%d concurrent downloads, got %v", count, got)
		}
	})
}
