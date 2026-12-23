// Package webstore reads the localStorage kept by the previous shells
// for the desktop pages. The pages now load from another origin (and on
// Windows from another WebView2 profile), so they start with an empty
// localStorage; the desktop hands them the old items once.
package webstore

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/QuantumNous/astrlink/desktop/internal/instance"
)

// Prefix namespaces the desktop pages' items. The web console's items
// ("astrlink:") are not the desktop's.
const Prefix = "astrlink."

const (
	// maxValue and maxTotal bound what is handed to the page, in bytes
	// of UTF-8: localStorage holds about 5 MB, the pages' items far less.
	maxValue = 512 << 10
	maxTotal = 2 << 20
)

// source is one store the previous shells may have written.
type source struct {
	path string
	read func() (map[string]string, error)
}

// Legacy returns the desktop pages' items the previous shells stored for the
// app named identifier, under home with the environment getenv, as the
// webview of goos laid them out. Stores that are missing are skipped; a
// store that cannot be read is reported in errs and skipped.
func Legacy(goos, home string, getenv func(string) string, identifier string) (items map[string]string, errs []error) {
	items = map[string]string{}
	for _, s := range sources(goos, home, getenv, identifier) {
		found, err := s.read()
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		// Later sources are newer layouts: they win.
		for k, v := range found {
			items[k] = v
		}
	}
	return Select(items), errs
}

// Select keeps the desktop pages' items, within the size bounds, the
// smaller ones first when they do not all fit.
func Select(items map[string]string) map[string]string {
	keys := make([]string, 0, len(items))
	for k, v := range items {
		if strings.HasPrefix(k, Prefix) && len(k)+len(v) <= maxValue {
			keys = append(keys, k)
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := len(keys[i])+len(items[keys[i]]), len(keys[j])+len(items[keys[j]])
		if a != b {
			return a < b
		}
		return keys[i] < keys[j]
	})
	selected := map[string]string{}
	total := 0
	for _, k := range keys {
		size := len(k) + len(items[k])
		if total+size > maxTotal {
			break
		}
		total += size
		selected[k] = items[k]
	}
	return selected
}

func sources(goos, home string, getenv func(string) string, identifier string) []source {
	isolated := identifier == instance.IsolatedIdentifier
	previous := instance.Current(isolated)
	nativeID := identifier
	slug := "astrlink"
	if isolated {
		nativeID = "com.astrlink.desktop.dev"
		slug = "astrlink-dev"
	}
	var list []source
	switch goos {
	case "windows":
		base := getenv("LOCALAPPDATA")
		if base == "" {
			base = filepath.Join(home, "AppData", "Local")
		}
		add := func(profile string, origins ...string) {
			dir := filepath.Join(profile, "EBWebView", "Default", "Local Storage", "leveldb")
			for _, origin := range origins {
				list = append(list, source{dir, func() (map[string]string, error) { return ReadChromiumStorage(dir, origin) }})
			}
		}
		add(filepath.Join(base, identifier), "http://tauri.localhost", "https://tauri.localhost")
		// MyGo used the product name for the WebView2 user data folder.
		add(filepath.Join(base, previous.Name(), "WebView2"), "mygo://localhost", "http://mygo.localhost")
	case "darwin":
		store := func(id string) string { return filepath.Join(home, "Library", "WebKit", id, "WebsiteData") }
		add := func(id, scheme, host string) {
			base := store(id)
			list = append(list, webKitSources(filepath.Join(base, "LocalStorage"), filepath.Join(base, "Default"), scheme, host)...)
		}
		add(identifier, "tauri", "localhost")
		add(identifier, "mygo", "localhost")
		if nativeID != identifier {
			add(nativeID, "mygo", "localhost")
		}
	case "linux":
		data := getenv("XDG_DATA_HOME")
		if !filepath.IsAbs(data) {
			data = filepath.Join(home, ".local", "share")
		}
		add := func(id, scheme, host string) {
			base := filepath.Join(data, id)
			list = append(list, webKitSources(filepath.Join(base, "localstorage"), filepath.Join(base, "storage"), scheme, host)...)
		}
		add(identifier, "tauri", "localhost")
		// WebKitGTK names its default data directory after g_get_prgname().
		for _, dir := range []string{identifier, slug} {
			add(dir, "mygo", "localhost")
			add(dir, "http", "mygo.localhost")
		}
	}
	return list
}

// WebKit uses a per-origin file in its old layout, a salted hash and a
// serialized pair of origins in its newer layout. Read only the exact
// application top-level and frame pair, never a third-party frame.
func webKitSources(legacy, general, scheme, host string) []source {
	file := filepath.Join(legacy, scheme+"_"+host+"_0.localstorage")
	list := []source{{file, func() (map[string]string, error) { return ReadWebKitStorage(file) }}}
	matches, _ := filepath.Glob(filepath.Join(general, "*", "*", "origin"))
	for _, origin := range matches {
		data, err := os.ReadFile(origin)
		if err != nil || !matchesOrigin(data, scheme, host) {
			continue
		}
		db := filepath.Join(filepath.Dir(origin), "LocalStorage", "localstorage.sqlite3")
		list = append(list, source{db, func() (map[string]string, error) { return ReadWebKitStorage(db) }})
	}
	return list
}

func matchesOrigin(data []byte, scheme, host string) bool {
	var pair []byte
	for range 2 {
		for _, s := range []string{scheme, host} {
			pair = binary.LittleEndian.AppendUint32(pair, uint32(len(s)))
			pair = append(pair, 1)
			pair = append(pair, s...)
		}
		pair = append(pair, 0)
	}
	// WebKit can append a checksum after the encoded origins.
	return bytes.HasPrefix(data, pair)
}
