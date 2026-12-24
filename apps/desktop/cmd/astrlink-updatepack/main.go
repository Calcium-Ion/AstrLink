// Command astrlink-updatepack packages finalized desktop trees. It shares
// archive formats with the runtime and never invokes a framework updater.
package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	archive "github.com/QuantumNous/astrlink/desktop/internal/updatearchive"
	"golang.org/x/mod/semver"
)

const releases = "https://github.com/Calcium-Ion/AstrLink/releases/"

type packer struct {
	dir, target, version, tag string
	key                       ed25519.PrivateKey
	get                       func(string) (io.ReadCloser, error)
}

func main() {
	var p packer
	flag.StringVar(&p.dir, "dir", "", "finalized platform directory")
	flag.StringVar(&p.target, "target", "", "goos-goarch")
	flag.StringVar(&p.version, "version", "", "package version")
	flag.StringVar(&p.tag, "tag", "", "release tag (requires signing keys)")
	flag.Parse()
	p.get = download
	if p.tag != "" {
		var err error
		p.key, err = signingKey(os.Getenv("MYGO_UPDATER_PRIVATE_KEY"), os.Getenv("MYGO_UPDATER_PUBLIC_KEY"))
		if err != nil {
			log.Fatal(err)
		}
	}
	if err := p.pack(); err != nil {
		log.Fatal(err)
	}
}

func signingKey(private, public string) (ed25519.PrivateKey, error) {
	key, err := archive.ParsePrivateKey(private)
	if err != nil {
		return nil, err
	}
	pub, err := archive.ParsePublicKey(public)
	if err != nil || !bytes.Equal(ed25519.NewKeyFromSeed(key.Seed()), key) || !pub.Equal(key.Public()) {
		return nil, errors.New("update signing keys do not match")
	}
	return key, nil
}

func download(raw string) (io.ReadCloser, error) {
	client := http.Client{Timeout: 10 * time.Minute, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > 6 || r.URL.Scheme != "https" || (r.URL.Host != "github.com" && !strings.HasSuffix(r.URL.Host, ".githubusercontent.com")) {
			return errors.New("unexpected release redirect")
		}
		return nil
	}}
	resp, err := client.Get(raw)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("%s: %s", raw, resp.Status)
	}
	return resp.Body, nil
}

func (p packer) entries() ([]string, error) {
	switch p.target {
	case "darwin-amd64", "darwin-arm64":
		return []string{"AstrLink.app"}, nil
	case "windows-amd64", "linux-amd64":
		b, err := os.ReadFile(filepath.Join(p.dir, archive.FileList))
		if err != nil {
			return nil, err
		}
		entries := archive.ParseFileList(b)
		exe := "astrlink"
		if p.target == "windows-amd64" {
			exe = "AstrLink.exe"
		}
		if !slices.Contains(entries, exe) {
			return nil, errors.New("ownership list missing executable")
		}
		return append(entries, archive.FileList), nil
	}
	return nil, errors.New("unsupported update platform")
}

func validVersion(s string) bool {
	return semver.IsValid("v"+s) && strings.Count(strings.SplitN(s, "-", 2)[0], ".") >= 2
}

func (p packer) pack() error {
	if !validVersion(p.version) || p.dir == "" || p.key != nil && strings.TrimPrefix(p.tag, "v") != p.version {
		return errors.New("invalid update version, tag or directory")
	}
	entries, err := p.entries()
	if err != nil {
		return err
	}
	name := archive.ArchiveName(p.version, p.target)
	size, sig, err := writeSigned(filepath.Join(p.dir, name), p.key, func(w io.Writer) error { return archive.WriteArchive(w, p.dir, entries) })
	if err != nil || p.key == nil {
		return err
	}
	if size > archive.MaxArchiveSize {
		return errors.New("archive exceeds download limit")
	}
	m := archive.Manifest{Version: p.version, Date: time.Now().UTC().Format(time.RFC3339), URL: asset(p.tag, name), Size: size, Signature: sig}
	published, err := p.published()
	if err != nil {
		log.Printf("No previous signed release for %s: %v", p.target, err)
	} else {
		p.deltas(&m, published, entries)
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(p.dir, archive.ManifestName(p.target)), append(data, '\n'), 0644)
}

func asset(tag, name string) string {
	return releases + "download/" + url.PathEscape(tag) + "/" + url.PathEscape(name)
}

func (p packer) published() (archive.Manifest, error) {
	name := archive.ManifestName(p.target)
	body, err := p.get(releases + "latest/download/" + name)
	// Intel builds can trail the latest release.
	if err != nil && p.target == "darwin-amd64" {
		list, e := p.get("https://api.github.com/repos/Calcium-Ion/AstrLink/releases?per_page=100")
		if e != nil {
			return archive.Manifest{}, e
		}
		defer list.Close()
		var items []struct {
			Tag               string `json:"tag_name"`
			Draft, Prerelease bool
			Assets            []struct{ Name string }
		}
		if e = json.NewDecoder(io.LimitReader(list, 32<<20)).Decode(&items); e != nil {
			return archive.Manifest{}, e
		}
		for _, r := range items {
			if r.Draft || r.Prerelease || !semver.IsValid(r.Tag) || semver.Compare(r.Tag, "v"+p.version) >= 0 {
				continue
			}
			if slices.ContainsFunc(r.Assets, func(a struct{ Name string }) bool { return a.Name == name }) {
				body, err = p.get(asset(r.Tag, name))
				break
			}
		}
	}
	if err != nil {
		return archive.Manifest{}, err
	}
	defer body.Close()
	data, err := io.ReadAll(io.LimitReader(body, archive.MaxManifestSize+1))
	if err != nil || len(data) > archive.MaxManifestSize {
		return archive.Manifest{}, errors.New("invalid previous manifest")
	}
	var m archive.Manifest
	err = json.Unmarshal(data, &m)
	return m, err
}

func (p packer) deltas(m *archive.Manifest, prev archive.Manifest, entries []string) {
	bases := append([]archive.Archive{{Version: prev.Version, URL: prev.URL, Size: prev.Size, Signature: prev.Signature}}, prev.Previous...)
	seen := map[string]bool{}
	for _, base := range bases {
		v := base.Version
		if len(seen) >= 3 {
			break
		}
		if !validVersion(v) || seen[v] || semver.Compare("v"+v, "v"+m.Version) >= 0 || base.Size <= 0 || base.Size > archive.MaxArchiveSize {
			continue
		}
		file := archive.ArchiveName(v, p.target)
		if base.URL != asset("v"+v, file) && base.URL != asset(v, file) {
			continue
		}
		seen[v] = true
		name := archive.DeltaName(v, m.Version, p.target)
		d, err := p.makeDelta(base, name, entries)
		if err != nil {
			log.Printf("Skipping delta from %s: %v", v, err)
			continue
		}
		// Carry two verified archives forward. This release is the third base.
		if len(m.Previous) < 2 {
			m.Previous = append(m.Previous, base)
		}
		if d.Size >= m.Size {
			if err := os.Remove(filepath.Join(p.dir, name)); err != nil {
				log.Print(err)
			}
			continue
		}
		m.Deltas = append(m.Deltas, d)
	}
}

func (p packer) makeDelta(base archive.Archive, name string, entries []string) (archive.Delta, error) {
	var d archive.Delta
	work, err := os.MkdirTemp("", "astrlink-delta-")
	if err != nil {
		return d, err
	}
	defer os.RemoveAll(work)
	body, err := p.get(base.URL)
	if err != nil {
		return d, err
	}
	defer body.Close()
	f, err := os.Create(filepath.Join(work, "archive"))
	if err != nil {
		return d, err
	}
	defer f.Close()
	sum := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, sum), io.LimitReader(body, base.Size+1))
	if err != nil || n != base.Size {
		return d, errors.New("previous archive size mismatch")
	}
	if err = archive.Verify(p.key.Public().(ed25519.PublicKey), sum.Sum(nil), base.Signature); err != nil {
		return d, err
	}
	old, current := filepath.Join(work, "old"), p.dir
	if err = archive.ExtractArchive(io.NewSectionReader(f, 0, n), old); err != nil {
		return d, err
	}
	if strings.HasPrefix(p.target, "darwin-") {
		old, current = filepath.Join(old, entries[0]), filepath.Join(current, entries[0])
		entries = nil
	}
	size, sig, err := writeSigned(filepath.Join(p.dir, name), p.key, func(w io.Writer) error { return archive.WriteDelta(w, base.Version, p.version, old, current, entries) })
	return archive.Delta{From: base.Version, URL: asset(p.tag, name), Size: size, Signature: sig}, err
}

func writeSigned(path string, key ed25519.PrivateKey, write func(io.Writer) error) (int64, string, error) {
	f, err := os.CreateTemp(filepath.Dir(path), ".archive-")
	if err != nil {
		return 0, "", err
	}
	defer os.Remove(f.Name())
	sum := sha256.New()
	err = write(io.MultiWriter(f, sum))
	info, statErr := f.Stat()
	if err = errors.Join(err, statErr, f.Close()); err != nil {
		return 0, "", err
	}
	var sig string
	if key != nil {
		sig = archive.Sign(key, sum.Sum(nil))
	}
	if err = os.Chmod(f.Name(), 0644); err != nil {
		return 0, "", err
	}
	return info.Size(), sig, os.Rename(f.Name(), path)
}
