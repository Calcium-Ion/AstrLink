package acprelay

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha512"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
)

// The desktop's supported platforms can prepare JS adapters even when a
// standalone agent is the only tool installed. These are npm's published
// SHA-512 integrity values for the pinned official Bun distributions.
const bunVersion = "1.3.14"

var bunDistributions = map[string]struct{ pkg, digest string }{
	"darwin/arm64":  {"bun-darwin-aarch64", "Omj20SuiHBOUjUBIyqtkNjSUIjOtEOJwmbix/ZyFH4BaQ6OZTaaRWIR4TjHVz0yadHgli6lLTiAh1uarnvD49A=="},
	"darwin/amd64":  {"bun-darwin-x64-baseline", "OSfsTZstc898HHElhU4NccaBGOSSDn5VfahiVTnidZ9B/+wb7WTyfZJaBeJcfjwJ9H2W9uTh2TGtl3UfcXgV9g=="},
	"linux/arm64":   {"bun-linux-aarch64", "X5SsPZHs+iYO8R/efIcRtc7gT2Q2DgPfliCxEkx4cXBumwkw0c/EsHMNwH3EgGpCDaZ7IYVPhpCG/xBOQHEwZw=="},
	"linux/amd64":   {"bun-linux-x64-baseline", "q/8EdOC0yUE8FPeoOVq8/Pw5I9/tJaYmUfO/uDUAREx8IUnOJH1RJ5A3BjFqre8pvJoiZA9AovPJq5FnNNjSxA=="},
	"windows/arm64": {"bun-windows-aarch64", "T7s3x/BsVKQObGU6QDkZeI6wKynzqGbBH1yI77jrrj5siElclxr3DQrDIk8CV4G5/SJq2HHq4kpLyYY2DKCSmA=="},
	"windows/amd64": {"bun-windows-x64-baseline", "uIjLUC1S9DWgICzuoMba7vurBJnBruE4S5CxnvmZkdqWVXRzx1Rgu636HoH+k0qeaQCFh3jeG3JQ1y6fRHv0sw=="},
}

func managedRuntimeSupported() bool {
	_, ok := bunDistributions[runtime.GOOS+"/"+runtime.GOARCH]
	return ok
}

func (s *adapterStore) bunPath() string {
	name := "bun"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(s.root, "runtime", bunVersion, runtime.GOOS+"-"+runtime.GOARCH, name)
}

func (s *adapterStore) ensureBun(ctx context.Context) (string, error) {
	release, err := s.lock(ctx, "bun-runtime")
	if err != nil {
		return "", err
	}
	defer release()
	path := s.bunPath()
	if found := resolveExecutable(path); found != "" {
		return found, nil
	}
	dist, ok := bunDistributions[runtime.GOOS+"/"+runtime.GOARCH]
	if !ok {
		return "", errors.New("automatic setup needs a local Node.js/npm or Bun runtime on this platform")
	}
	parent := filepath.Dir(path)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return "", err
	}
	stage, err := os.MkdirTemp(parent, ".runtime-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(stage)
	url := "https://registry.npmjs.org/@oven/" + dist.pkg + "/-/" + dist.pkg + "-" + bunVersion + ".tgz"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("connection runtime download: HTTP %d", resp.StatusCode)
	}
	archive, err := os.CreateTemp(parent, ".download-")
	if err != nil {
		return "", err
	}
	defer os.Remove(archive.Name())
	defer archive.Close()
	exe := filepath.Join(stage, filepath.Base(path))
	if err := extractRuntime(resp.Body, archive, dist.digest, exe); err != nil {
		return "", err
	}
	if err := os.Rename(exe, path); err != nil && resolveExecutable(path) == "" {
		return "", err
	}
	return path, nil
}

func extractRuntime(src io.Reader, archive *os.File, digest, target string) error {
	const limit = 128 << 20
	hash := sha512.New()
	n, err := io.Copy(io.MultiWriter(archive, hash), io.LimitReader(src, limit+1))
	if err != nil {
		return err
	}
	if n > limit || base64.StdEncoding.EncodeToString(hash.Sum(nil)) != digest {
		return errors.New("connection runtime failed its integrity check")
	}
	if _, err := archive.Seek(0, io.SeekStart); err != nil {
		return err
	}
	gz, err := gzip.NewReader(archive)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		entry, err := tr.Next()
		if err != nil {
			return fmt.Errorf("reading connection runtime: %w", err)
		}
		if entry.Name != "package/bin/"+filepath.Base(target) {
			continue
		}
		if entry.Typeflag != tar.TypeReg || entry.Size <= 0 || entry.Size > limit {
			return errors.New("invalid connection runtime executable")
		}
		dst, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
		if err != nil {
			return err
		}
		_, err = io.CopyN(dst, tr, entry.Size)
		return errors.Join(err, dst.Close())
	}
}
