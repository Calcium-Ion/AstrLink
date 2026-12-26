package updates

import (
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/QuantumNous/astrlink/desktop/internal/buildinfo"
	"github.com/QuantumNous/astrlink/desktop/internal/realpath"
	"github.com/QuantumNous/astrlink/desktop/internal/updatearchive"
)

// publicKey is set by the desktop linker only in update-enabled builds.
var publicKey string

// PublicKey is the key updates must be signed with, "" for a build without
// updates.
func PublicKey() string { return strings.TrimSpace(publicKey) }

// Target is this platform as update manifests name it, such as
// darwin-arm64.
func Target() string { return runtime.GOOS + "-" + runtime.GOARCH }

// Arch is the architecture as About names it: aarch64 or x86_64.
func Arch() string {
	switch runtime.GOARCH {
	case "arm64":
		return "aarch64"
	case "amd64":
		return "x86_64"
	}
	return runtime.GOARCH
}

// InstallSupported reports whether the app can replace itself where it is
// installed: an app bundle on macOS, a directory the user can write to
// elsewhere. An AppImage replaces its file, in a directory the user can
// write to. The Debian package installs the new package through apt, when
// pkexec can ask the user to authorize it; other packages a package
// manager installed cannot.
func InstallSupported() bool {
	if debInstalled() {
		return debInstallSupported()
	}
	if file, ok := appImageFile(); ok {
		return writable(filepath.Dir(file))
	}
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	if real, err := realpath.Resolve(exe); err == nil {
		exe = real
	}
	target := filepath.Dir(exe)
	if runtime.GOOS == "darwin" {
		target = filepath.Dir(filepath.Dir(target))
		if !strings.HasSuffix(target, ".app") {
			return false
		}
	}
	if os.Getenv("APPIMAGE") != "" {
		return false
	}
	return writable(filepath.Dir(target))
}

// writable reports whether the user can create files in dir.
func writable(dir string) bool {
	probe, err := os.MkdirTemp(dir, ".astrlink-update-")
	if err != nil {
		return false
	}
	os.Remove(probe)
	return true
}

// ArchiveUpdater verifies and installs signed AstrLink update archives.
// AppPath overrides the installed directory (the .app itself on macOS).
type ArchiveUpdater struct {
	CurrentVersion string
	PublicKey      string
	Target         string
	AppPath        string
}

var _ Updater = ArchiveUpdater{}

// A commitUpdate applies a validated, staged update after Core stops.
// A detached helper takes ownership of the staging directory on success.
type commitUpdate func() (detached bool, err error)

type archiveInstaller struct {
	current, target string
	offer           manifest
	key             ed25519.PublicKey
	open            Opener
	plan            func(work, dir, target, version string) (commitUpdate, error)
	work            string
	commit          commitUpdate
	detached        bool
}

// Check also validates the filenames. The archive format predates explicit
// target fields, so the release URL binds the target and version.
func (u ArchiveUpdater) Check(ctx context.Context, body []byte, open Opener) (Installer, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(body) > maxManifestBytes || open == nil {
		return nil, errors.New("invalid update source")
	}
	var header struct{ Version string }
	if err := json.Unmarshal(body, &header); err != nil {
		return nil, err
	}
	v, ok := parseVersion(header.Version)
	if !ok {
		return nil, errors.New("invalid update version")
	}
	current := strings.TrimPrefix(cmp.Or(u.CurrentVersion, buildinfo.Current().Version), "v")
	old, ok := parseVersion(current)
	if !ok {
		return nil, errors.New("invalid installed version")
	}
	if v.compare(old) <= 0 {
		return nil, nil
	}
	target := cmp.Or(u.Target, Target())
	tag := "v" + header.Version
	m, err := parseManifest(body, tag, v)
	if err != nil {
		tag = header.Version
		m, err = parseManifest(body, tag, v)
	}
	if err != nil {
		return nil, err
	}
	matches := func(raw, name string) bool {
		if _, valid := downloadCandidate(raw, tag, false); !valid {
			return false
		}
		parsed, _ := url.Parse(raw)
		return filepath.Base(parsed.Path) == name
	}
	if !matches(m.URL, updatearchive.ArchiveName(m.Version, target)) {
		return nil, errors.New("wrong update archive target or version")
	}
	for _, d := range m.Deltas {
		if _, ok := parseVersion(d.From); !ok || !matches(d.URL, updatearchive.DeltaName(d.From, m.Version, target)) {
			return nil, errors.New("wrong update delta target or version")
		}
	}
	key, err := parsePublicKey(cmp.Or(u.PublicKey, PublicKey()))
	if err != nil {
		return nil, err
	}
	return &archiveInstaller{current: current, target: u.AppPath, offer: m, key: key, open: open, plan: preparePlatform}, nil
}

func (i *archiveInstaller) download(ctx context.Context, f packageFile, work string, progress func(int64, int64)) (*os.File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	body, err := i.open(ctx, f.URL)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	file, err := os.CreateTemp(work, "download-")
	if err != nil {
		return nil, err
	}
	sum := sha256.New()
	w := io.MultiWriter(file, sum)
	if progress != nil {
		var total int64
		w = io.MultiWriter(w, progressWriter(func(n int) { total += int64(n); progress(total, f.Size) }))
	}
	n, err := io.Copy(w, io.LimitReader(body, f.Size+1))
	if err == nil && n != f.Size {
		err = fmt.Errorf("update has %d bytes, expected %d", n, f.Size)
	}
	if err == nil {
		err = verifyDigest(i.key, sum.Sum(nil), f.Signature)
	}
	if err == nil {
		_, err = file.Seek(0, io.SeekStart)
	}
	if err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

func (i *archiveInstaller) unpack(ctx context.Context, work, dir string, progress func(int64, int64)) error {
	m := i.offer
	if d := m.firstFile(i.current); d.URL != m.URL {
		file, err := i.download(ctx, d, work, progress)
		if err == nil {
			err = updatearchive.ApplyDelta(file, d.Size, i.current, m.Version, i.target, dir)
			file.Close()
		}
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		log.Printf("Delta failed, downloading full archive: %v", err)
		if err = os.RemoveAll(dir); err != nil {
			return err
		}
	}
	file, err := i.download(ctx, packageFile{m.URL, m.Size, m.Signature}, work, progress)
	if err != nil {
		return err
	}
	defer file.Close()
	if runtime.GOOS == "darwin" {
		// The full archive contains the bundle, deltas describe its contents.
		dir = filepath.Dir(dir)
	}
	return updatearchive.ExtractArchive(file, dir)
}

func (i *archiveInstaller) Prepare(ctx context.Context) error {
	return i.prepare(ctx, nil)
}

func (i *archiveInstaller) prepare(ctx context.Context, progress func(int64, int64)) (err error) {
	if err := ctx.Err(); err != nil || i.work != "" {
		return err
	}
	if i.target == "" {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		exe, err = realpath.Resolve(exe)
		if err != nil {
			return err
		}
		target := filepath.Dir(exe)
		if runtime.GOOS == "darwin" {
			target = filepath.Dir(filepath.Dir(target))
			if !strings.HasSuffix(target, ".app") {
				return errors.New("expected installed app bundle")
			}
		}
		i.target = target
	}
	work, err := os.MkdirTemp(filepath.Dir(i.target), ".astrlink-update-")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(work)
		}
	}()
	dir := filepath.Join(work, "payload")
	if runtime.GOOS == "darwin" {
		dir = filepath.Join(dir, "AstrLink.app")
		if err := os.Mkdir(filepath.Dir(dir), 0700); err != nil {
			return err
		}
	}
	if err = i.unpack(ctx, work, dir, progress); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	commit, err := i.plan(work, dir, i.target, i.offer.Version)
	if err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	i.work, i.commit = work, commit
	return nil
}

func (i *archiveInstaller) Discard() {
	if i.work != "" {
		_ = os.RemoveAll(i.work)
		i.work, i.commit = "", nil
	}
}

func (i *archiveInstaller) Install(ctx context.Context, progress func(int64, int64)) error {
	defer i.Discard()
	// Standalone callers can still install directly and receive progress.
	if err := i.prepare(ctx, progress); err != nil {
		return err
	}
	var err error
	i.detached, err = i.commit()
	if i.detached || hasBackup(i.work) {
		// The detached helper or manual rollback now owns these files.
		i.work, i.commit = "", nil
	}
	return err
}
