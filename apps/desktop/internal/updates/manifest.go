package updates

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/QuantumNous/astrlink/desktop/internal/updatearchive"
)

const (
	maxManifestBytes = updatearchive.MaxManifestSize
	maxPackageBytes  = updatearchive.MaxArchiveSize
)

type manifest updatearchive.Manifest
type delta = updatearchive.Delta

// packageFile is a file of an update, signed like the archive.
type packageFile struct {
	URL       string
	Size      int64
	Signature string
}

// parseManifest reads a manifest of the release tagged tag: its version
// must be version and the files it names must be the release's.
func parseManifest(body []byte, tag string, version semVersion) (manifest, error) {
	var m manifest
	if err := json.Unmarshal(body, &m); err != nil {
		return manifest{}, failure("manifest", "%v", err)
	}
	v, ok := parseVersion(m.Version)
	if !ok || v.compare(version) != 0 {
		return manifest{}, failure("manifest", "Update manifest does not match the selected release")
	}
	if !officialAsset(m.URL, tag) || m.Signature == "" || m.Size <= 0 || m.Size > maxPackageBytes {
		return manifest{}, failure("manifest", "Update manifest does not name a supported release asset")
	}
	for _, d := range m.Deltas {
		if !officialAsset(d.URL, tag) || d.Signature == "" || d.Size <= 0 || d.Size > maxPackageBytes {
			return manifest{}, failure("manifest", "Update manifest does not name a supported release asset")
		}
	}
	return m, nil
}

// firstFile is what installing the update downloads first: the delta of
// the running version when there is one, which the updater tries before
// the whole archive, else the archive.
func (m manifest) firstFile(current string) packageFile {
	for _, d := range m.Deltas {
		if d.From == current {
			return packageFile{URL: d.URL, Size: d.Size, Signature: d.Signature}
		}
	}
	return packageFile{URL: m.URL, Size: m.Size, Signature: m.Signature}
}

func parsePublicKey(text string) (ed25519.PublicKey, error) {
	return updatearchive.ParsePublicKey(text)
}
func verifyDigest(key ed25519.PublicKey, digest []byte, signature string) error {
	return updatearchive.Verify(key, digest, signature)
}

// cache keeps the verified download of one update. The directory belongs
// to the updater alone.
type cache struct{ dir string }

// path is the file of f: named after its URL, size and signature, so a
// republished file never reads as the earlier one.
func (c cache) path(f packageFile) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%s\x00%d\x00%s", f.URL, f.Size, f.Signature))
	return filepath.Join(c.dir, hex.EncodeToString(sum[:])+".update")
}

// verified checks the cached file of f against its size and signature.
func (c cache) verified(f packageFile, key ed25519.PublicKey) error {
	file, err := os.Open(c.path(f))
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if info.Size() != f.Size {
		return fmt.Errorf("the cached update has %d bytes, want %d", info.Size(), f.Size)
	}
	sum := sha256.New()
	if _, err := io.Copy(sum, file); err != nil {
		return err
	}
	return verifyDigest(key, sum.Sum(nil), f.Signature)
}

// clear removes cached and partial downloads.
func (c cache) clear() { c.clearExcept("") }

// clearExcept removes cached and partial downloads but keep.
func (c cache) clearExcept(keep string) {
	entries, err := os.ReadDir(c.dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		path := filepath.Join(c.dir, entry.Name())
		if ext := filepath.Ext(entry.Name()); (ext == ".update" || ext == ".part") && path != keep {
			_ = os.Remove(path)
		}
	}
}
