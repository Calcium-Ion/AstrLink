package buildinfo

import "testing"

// Exercise the same strings the linker sets, even when the test binary
// itself was built with overrides.
func unstamped(t *testing.T) {
	t.Helper()
	t.Setenv("ASTRLINK_DEV_URL", "")
	for _, flag := range []*string{&productName, &nativeID, &dataDirID, &urlScheme, &appGroup,
		&version, &development, &devURL, &embeddedAssets, &updatesEnabled} {
		old := *flag
		t.Cleanup(func() { *flag = old })
		*flag = ""
	}
}

func TestProductionProfile(t *testing.T) {
	unstamped(t)
	want := Profile{
		ProductName:          "AstrLink",
		NativeID:             "com.astrlink.desktop",
		DataDirID:            "com.astrlink.desktop",
		DefaultInferencePort: 18317,
		URLScheme:            "astrlink",
		AppGroup:             "7XWQYGN832.com.astrlink.desktop",
		Version:              "0.1.0-dev.1",
		EmbeddedAssets:       true,
		UpdatesEnabled:       true,
		AppScheme:            "astrlink-app",
		AppOrigin:            "astrlink-app://localhost",
	}
	if got := Current(); got != want || got.IsIsolated() {
		t.Fatalf("production profile = %+v, want %+v", got, want)
	}

	t.Setenv("MYGO_ENV", "development")
	t.Setenv("MYGO_DEV_URL", "http://localhost:9000")
	t.Setenv("ASTRLINK_DEV_URL", "http://localhost:9001")
	devURL = "http://localhost:9002"
	if got := Current(); got != want {
		t.Fatalf("development overrides changed production profile: %+v", got)
	}
	embeddedAssets = "false"
	if got := Current(); got.DevURL != "" || got.FrontendOrigin() != want.AppOrigin {
		t.Fatalf("non-embedded production used a development URL: %+v", got)
	}
}

func TestDevelopmentProfile(t *testing.T) {
	unstamped(t)
	development = "true"
	want := Profile{
		ProductName:          "AstrLink Dev",
		NativeID:             "com.astrlink.desktop.dev",
		DataDirID:            "com.astrlink.desktop.isolated",
		DefaultInferencePort: 18318,
		URLScheme:            "astrlink-isolated",
		AppGroup:             "7XWQYGN832.com.astrlink.desktop.isolated",
		Version:              "0.1.0-dev.1",
		Development:          true,
		DevURL:               "http://127.0.0.1:1420",
		AppScheme:            "astrlink-app",
		AppOrigin:            "astrlink-app://localhost",
	}
	if got := Current(); got != want || !got.IsIsolated() {
		t.Fatalf("development profile = %+v, want %+v", got, want)
	}

	devURL = "http://localhost:1421"
	if got := Current().DevURL; got != devURL {
		t.Fatalf("linked DevURL = %q", got)
	}
	t.Setenv("ASTRLINK_DEV_URL", "  http://[::1]:1422/  ")
	if got := Current().DevURL; got != "http://[::1]:1422/" {
		t.Fatalf("DevURL from environment = %q", got)
	}

	embeddedAssets, updatesEnabled = "true", "true"
	got := Current()
	if !got.EmbeddedAssets || got.UpdatesEnabled || got.DevURL != "" || got.FrontendOrigin() != want.AppOrigin {
		t.Fatalf("embedded development profile = %+v", got)
	}
}

func TestLinkedProfile(t *testing.T) {
	unstamped(t)
	productName = "AstrLink Preview"
	nativeID = "example.preview"
	dataDirID = "example.data"
	urlScheme = "preview"
	appGroup = "TEAM.example.data"
	version = "1.2.3"
	updatesEnabled, embeddedAssets = "false", "false"
	got := Current()
	if got.ProductName != productName || got.NativeID != nativeID || got.DataDirID != dataDirID ||
		got.URLScheme != urlScheme || got.AppGroup != appGroup || got.Version != version ||
		got.UpdatesEnabled || got.EmbeddedAssets {
		t.Fatalf("linked profile = %+v", got)
	}
}

func TestFrontendURL(t *testing.T) {
	unstamped(t)
	for _, tc := range []struct {
		development, origin string
	}{
		{"false", "astrlink-app://localhost"},
		{"true", "http://127.0.0.1:1420"},
	} {
		development = tc.development
		p := Current()
		if got := p.FrontendOrigin(); got != tc.origin {
			t.Errorf("FrontendOrigin() = %q, want %q", got, tc.origin)
		}
		for route, path := range map[string]string{
			"":                                "/",
			"/":                               "/",
			"?window=tray-popover":            "/?window=tray-popover",
			"/?window=trajectory-inspector-1": "/?window=trajectory-inspector-1",
			"#settings":                       "/#settings",
			"view?key=a%2Fb#details":          "/view?key=a%2Fb#details",
		} {
			if got, want := p.FrontendURL(route), tc.origin+path; got != want {
				t.Errorf("FrontendURL(%q) = %q, want %q", route, got, want)
			}
		}
		for _, route := range []string{"//other.test/", "https://other.test", "bad%xx"} {
			if got := p.FrontendURL(route); got != "" {
				t.Errorf("unexpected page for %q: %q", route, got)
			}
		}
	}
}

func TestDevelopmentOrigin(t *testing.T) {
	unstamped(t)
	development = "true"
	for raw, want := range map[string]string{
		"http://LOCALHOST:80/":                   "http://localhost",
		"HTTPS://LOCALHOST:443/app/?debug=1#dev": "https://localhost",
		"https://localhost:8443/base/":           "https://localhost:8443",
		"http://[::1]:1421/":                     "http://[::1]:1421",
		"file:///tmp/index.html":                 "http://127.0.0.1:1420",
		"http://user@localhost/":                 "http://127.0.0.1:1420",
		"http://localhost:bad":                   "http://127.0.0.1:1420",
		"/relative":                              "http://127.0.0.1:1420",
	} {
		t.Setenv("ASTRLINK_DEV_URL", raw)
		p := Current()
		if got := p.FrontendOrigin(); got != want {
			t.Errorf("origin for %q = %q, want %q", raw, got, want)
		}
		if got := p.FrontendURL("/"); got != want+"/" {
			t.Errorf("root for %q = %q, want %q", raw, got, want+"/")
		}
	}
}
