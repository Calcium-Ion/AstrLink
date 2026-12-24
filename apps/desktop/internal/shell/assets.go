package shell

import (
	"io/fs"
	"net/url"
	"path"
	"strings"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/QuantumNous/astrlink/desktop/internal/buildinfo"
)

// Keep the synchronous scheme callback entirely in memory. In particular,
// mime.TypeByExtension may consult platform files or the registry.
var contentTypes = map[string]string{
	".html": "text/html; charset=utf-8", ".js": "text/javascript; charset=utf-8", ".mjs": "text/javascript; charset=utf-8",
	".css": "text/css; charset=utf-8", ".json": "application/json", ".map": "application/json", ".wasm": "application/wasm",
	".woff": "font/woff", ".woff2": "font/woff2", ".ttf": "font/ttf", ".otf": "font/otf",
	".svg": "image/svg+xml", ".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif",
	".ico": "image/x-icon", ".webp": "image/webp", ".avif": "image/avif", ".txt": "text/plain; charset=utf-8",
	".webmanifest": "application/manifest+json", ".mp3": "audio/mpeg", ".wav": "audio/wav", ".mp4": "video/mp4",
}

func (a *App) asset(r *core.WebSchemeRequest) *core.WebSchemeResponse {
	u, err := url.Parse(r.URL)
	if err != nil || u.Scheme != buildinfo.AppScheme || u.Host != "localhost" || u.User != nil || u.Opaque != "" || a.assets == nil {
		return nil
	}
	switch r.Method {
	case "GET", "HEAD", "":
	default:
		return &core.WebSchemeResponse{Status: 405, Headers: map[string]string{"Allow": "GET, HEAD"}}
	}
	name := strings.TrimPrefix(u.Path, "/")
	escaped := strings.ToLower(u.EscapedPath())
	if strings.Contains(u.Path, "//") || strings.Contains(escaped, "%2f") || strings.ContainsAny(name, "\\\x00:") {
		return nil
	}
	name = strings.TrimSuffix(name, "/")
	if name == "" {
		name = "index.html"
	}
	if !fs.ValidPath(name) || name == "." {
		return nil
	}
	body, err := fs.ReadFile(a.assets, name)
	if err != nil && path.Ext(name) == "" && !strings.HasPrefix(name, "static/") && !strings.HasPrefix(name, "assets/") {
		name = "index.html"
		body, err = fs.ReadFile(a.assets, name)
	}
	if err != nil {
		return nil
	}
	mime := contentTypes[strings.ToLower(path.Ext(name))]
	if mime == "" {
		mime = "application/octet-stream"
	}
	if r.Method == "HEAD" {
		body = nil
	}
	return &core.WebSchemeResponse{Status: 200, Headers: map[string]string{
		"Content-Type": mime, "Cache-Control": "no-store", "X-Content-Type-Options": "nosniff", "Referrer-Policy": "no-referrer",
		"Access-Control-Allow-Origin": buildinfo.AppOrigin,
	}, Body: body}
}

type pageAccess struct{ origin string }

func (p pageAccess) Allows(r core.AccessRequest) bool {
	if r.Permission != core.AccessWebView {
		return true
	}
	u, err := url.Parse(r.Resource)
	return err == nil && u.User == nil && u.Scheme+"://"+u.Host == p.origin
}

func (p pageAccess) WebHosts() []string {
	if p.origin == buildinfo.AppOrigin {
		return nil
	}
	u, _ := url.Parse(p.origin)
	return []string{u.Hostname()}
}

func (pageAccess) WebSchemes() []string { return nil }
