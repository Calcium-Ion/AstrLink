package shell

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/QuantumNous/astrlink/desktop/internal/buildinfo"
)

func TestEmbeddedRoutesAndMIMETypes(t *testing.T) {
	files := fstest.MapFS{"index.html": {Data: []byte("app")}}
	a := App{assets: files}
	get := func(path, method string) *core.WebSchemeResponse {
		return a.asset(&core.WebSchemeRequest{URL: buildinfo.AppOrigin + path, Method: method})
	}
	for ext, want := range map[string]string{"js": "text/javascript", "mjs": "text/javascript", "css": "text/css", "woff2": "font/woff2", "wasm": "application/wasm", "json": "application/json", "svg": "image/svg+xml"} {
		name := "assets/worker." + ext
		files[name] = &fstest.MapFile{Data: []byte("file")}
		for _, method := range []string{"GET", "HEAD", ""} {
			r := get("/"+name+"?v=1", method)
			if r == nil || r.Status != 200 || !strings.HasPrefix(r.Headers["Content-Type"], want) || r.Headers["X-Content-Type-Options"] != "nosniff" || (len(r.Body) == 0) != (method == "HEAD") {
				t.Fatalf("%s %s: %+v", method, name, r)
			}
		}
	}
	for _, path := range []string{"/", "/services/edit", "/route/?welcome"} {
		if r := get(path, "GET"); r == nil || string(r.Body) != "app" {
			t.Fatalf("missing app route %q", path)
		}
	}
	if r := get("/", "POST"); r.Status != 405 {
		t.Fatal(r)
	}
}

func TestAssetBoundary(t *testing.T) {
	a := App{assets: fstest.MapFS{"index.html": {Data: []byte("app")}}}
	for _, u := range []string{"https://localhost/", "astrlink-app://localhost.evil/", "astrlink-app://localhost:42/", "astrlink-app://a@localhost/", "astrlink-app://localhost/../index.html", "astrlink-app://localhost/%2e%2e/secret", "astrlink-app://localhost/%5croute", "astrlink-app://localhost/%2froot", "astrlink-app://localhost/%00", "astrlink-app://localhost/not-found.js", "astrlink-app://localhost/assets/missing", "astrlink-app://localhost/a//b"} {
		if r := a.asset(&core.WebSchemeRequest{URL: u}); r != nil {
			t.Fatalf("served %q", u)
		}
	}
	dev := pageAccess{"http://127.0.0.1:1420"}
	for _, u := range []string{"http://127.0.0.1:1420/", "http://127.0.0.1:1421/", "http://127.0.0.1:1420@elsewhere/", "https://127.0.0.1:1420/"} {
		if dev.Allows(core.AccessRequest{Permission: core.AccessWebView, Resource: u}) != (u == dev.origin+"/") {
			t.Fatal(u)
		}
	}
}
