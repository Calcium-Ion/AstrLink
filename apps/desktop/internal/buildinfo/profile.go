// Package buildinfo describes the desktop build without opening any application data.
package buildinfo

import (
	"cmp"
	"net/url"
	"os"
	"strconv"
	"strings"
)

const (
	AppScheme = "astrlink-app"
	AppOrigin = AppScheme + "://localhost"

	isolatedDataDirID = "com.astrlink.desktop.isolated"
	defaultDevURL     = "http://127.0.0.1:1420"
)

// The desktop build sets these strings with -ldflags -X. An unstamped build
// uses the production identity, independently of the framework's debug mode.
var (
	productName            string
	nativeID               string
	dataDirID              string
	urlScheme              string
	appGroup               string
	version                string
	development            string
	devURL                 string
	embeddedAssets         string
	updatesEnabled         string
	DefaultConnectRelayURL = "wss://relay.astrlink.dev"
)

// Profile keeps the native bundle ID separate from the historical storage
// identifier and the public deep-link scheme separate from the WebView scheme.
type Profile struct {
	ProductName          string
	NativeID             string
	DataDirID            string
	DefaultInferencePort uint16
	URLScheme            string
	AppGroup             string
	Version              string
	Development          bool
	EmbeddedAssets       bool
	DevURL               string
	UpdatesEnabled       bool
	AppScheme            string
	AppOrigin            string
}

func Current() Profile {
	dev := buildBool(development, false)
	p := Profile{
		ProductName:          "AstrLink",
		NativeID:             "com.astrlink.desktop",
		DataDirID:            "com.astrlink.desktop",
		DefaultInferencePort: 18317,
		URLScheme:            "astrlink",
		AppGroup:             "7XWQYGN832.com.astrlink.desktop",
		Version:              cmp.Or(version, "0.1.0-dev.1"),
		Development:          dev,
		EmbeddedAssets:       buildBool(embeddedAssets, !dev),
		UpdatesEnabled:       !dev && buildBool(updatesEnabled, true),
		AppScheme:            AppScheme,
		AppOrigin:            AppOrigin,
	}
	if dev {
		p.ProductName = "AstrLink Dev"
		p.NativeID = "com.astrlink.desktop.dev"
		p.DataDirID = isolatedDataDirID
		p.DefaultInferencePort = 18318
		p.URLScheme = "astrlink-isolated"
		p.AppGroup = "7XWQYGN832.com.astrlink.desktop.isolated"
		if !p.EmbeddedAssets {
			override := strings.TrimSpace(os.Getenv("ASTRLINK_DEV_URL"))
			p.DevURL = devServer(cmp.Or(override, devURL, defaultDevURL)).String()
		}
	}
	p.ProductName = cmp.Or(productName, p.ProductName)
	p.NativeID = cmp.Or(nativeID, p.NativeID)
	p.DataDirID = cmp.Or(dataDirID, p.DataDirID)
	p.URLScheme = cmp.Or(urlScheme, p.URLScheme)
	p.AppGroup = cmp.Or(appGroup, p.AppGroup)
	return p
}

func buildBool(value string, fallback bool) bool {
	b, err := strconv.ParseBool(value)
	if err != nil {
		return fallback
	}
	return b
}

// IsIsolated reports whether the build uses the developer instance.
func (p Profile) IsIsolated() bool {
	return p.Development || p.DataDirID == isolatedDataDirID
}

func devServer(raw string) *url.URL {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
		u, _ = url.Parse(defaultDevURL)
	}
	// Match NSGo's WebMessage.Origin, including default ports and IPv6.
	u.Host = strings.ToLower(u.Host)
	if (u.Scheme == "http" && u.Port() == "80") || (u.Scheme == "https" && u.Port() == "443") {
		u.Host = strings.TrimSuffix(u.Host, ":"+u.Port())
	}
	return u
}

func (p Profile) frontendBase() *url.URL {
	if p.Development && !p.EmbeddedAssets {
		return devServer(p.DevURL)
	}
	u, _ := url.Parse(AppOrigin)
	return u
}

// FrontendOrigin is the exact origin allowed to send messages to the host.
func (p Profile) FrontendOrigin() string {
	u := p.frontendBase()
	return u.Scheme + "://" + u.Host
}

// FrontendURL resolves a page route against the frontend, keeping query and
// fragment references on the same origin as the window's initial page.
func (p Profile) FrontendURL(route string) string {
	base := p.frontendBase()
	if base.Path == "" {
		base.Path = "/"
	}
	ref, err := url.Parse(route)
	if err != nil || ref.IsAbs() || ref.Host != "" {
		return ""
	}
	return base.ResolveReference(ref).String()
}
