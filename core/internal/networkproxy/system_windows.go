//go:build windows

package networkproxy

import (
	"fmt"
	"net/url"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	winhttpAccessTypeNoProxy    = 1
	winhttpAccessTypeNamedProxy = 3

	winhttpAutoproxyAutoDetect = 0x1
	winhttpAutoproxyConfigURL  = 0x2
	winhttpAutoDetectTypeDHCP  = 0x1
	winhttpAutoDetectTypeDNSA  = 0x2

	winhttpPACTimeoutMS = 5000
)

type winHTTPClient struct {
	ieConfig    *windows.LazyProc
	open        *windows.LazyProc
	setTimeouts *windows.LazyProc
	proxyForURL *windows.LazyProc
	globalFree  *windows.LazyProc
	session     uintptr
	loadErr     error
	wpad        wpadState
}

var (
	winHTTPLoader sync.Once
	winHTTPInst   *winHTTPClient
)

// WINHTTP_CURRENT_USER_IE_PROXY_CONFIG. BOOL is 32 bits; Go supplies
// the native padding before the pointers on both 32-bit and 64-bit Windows.
type userProxyConfig struct {
	autoDetect         uint32
	pac, proxy, bypass *uint16
}

// WINHTTP_AUTOPROXY_OPTIONS.
type autoProxyOptions struct {
	flags                 uint32
	autoDetectFlags       uint32
	autoConfigURL         *uint16
	reserved1             uintptr
	reserved2             uint32
	autoLogonIfChallenged int32
}

// WINHTTP_PROXY_INFO.
type winProxyInfo struct {
	accessType  uint32
	proxy       *uint16
	proxyBypass *uint16
}

func getWinHTTP() (*winHTTPClient, error) {
	winHTTPLoader.Do(func() {
		client := &winHTTPClient{}
		sysDir, err := windows.GetSystemDirectory()
		if err != nil {
			client.loadErr = fmt.Errorf("Windows system directory lookup failed: %w", err)
			winHTTPInst = client
			return
		}
		winhttpDLL := windows.NewLazyDLL(sysDir + `\winhttp.dll`)
		kernel32 := windows.NewLazySystemDLL("kernel32.dll")
		client.ieConfig = winhttpDLL.NewProc("WinHttpGetIEProxyConfigForCurrentUser")
		client.open = winhttpDLL.NewProc("WinHttpOpen")
		client.setTimeouts = winhttpDLL.NewProc("WinHttpSetTimeouts")
		client.proxyForURL = winhttpDLL.NewProc("WinHttpGetProxyForUrl")
		client.globalFree = kernel32.NewProc("GlobalFree")
		for _, proc := range []*windows.LazyProc{
			client.ieConfig, client.open, client.setTimeouts, client.proxyForURL, client.globalFree,
		} {
			if err := proc.Find(); err != nil {
				client.loadErr = err
				winHTTPInst = client
				return
			}
		}
		// Leave User-Agent empty so PAC script fetches never send AstrLink branding.
		session, _, _ := client.open.Call(0, winhttpAccessTypeNoProxy, 0, 0, 0)
		if session != 0 {
			client.session = session
			client.setTimeouts.Call(session, winhttpPACTimeoutMS, winhttpPACTimeoutMS, winhttpPACTimeoutMS, winhttpPACTimeoutMS)
		}
		winHTTPInst = client
	})
	if winHTTPInst.loadErr != nil {
		return nil, winHTTPInst.loadErr
	}
	return winHTTPInst, nil
}

func resolveSystemProxy(target *url.URL) (*url.URL, error) {
	client, err := getWinHTTP()
	if err != nil {
		return nil, err
	}
	var native userProxyConfig
	ok, _, callErr := client.ieConfig.Call(uintptr(unsafe.Pointer(&native)))
	if ok == 0 {
		return nil, fmt.Errorf("Windows proxy query failed: %w", callErr)
	}
	// Windows allocates each string using GlobalAlloc. Copy before freeing.
	pac := client.take(native.pac)
	proxy := client.take(native.proxy)
	bypass := client.take(native.bypass)
	cfg := windowsIEConfig{
		autoDetect: native.autoDetect != 0,
		pac:        pac,
		proxy:      proxy,
		bypass:     bypass,
	}
	return resolveWindowsProxy(target, cfg, client.evalAuto, &client.wpad, time.Now)
}

func (c *winHTTPClient) evalAuto(target *url.URL, detect bool, pac string) windowsAutoResult {
	if c.session == 0 {
		return windowsAutoResult{}
	}
	opts := autoProxyOptions{autoLogonIfChallenged: 1}
	var pacPtr *uint16
	if detect {
		opts.flags |= winhttpAutoproxyAutoDetect
		opts.autoDetectFlags = winhttpAutoDetectTypeDHCP | winhttpAutoDetectTypeDNSA
	}
	if pac != "" {
		var err error
		pacPtr, err = syscall.UTF16PtrFromString(pac)
		if err != nil {
			return windowsAutoResult{}
		}
		opts.flags |= winhttpAutoproxyConfigURL
		opts.autoConfigURL = pacPtr
	}
	targetPtr, err := syscall.UTF16PtrFromString(target.String())
	if err != nil {
		return windowsAutoResult{}
	}
	var info winProxyInfo
	ok, _, _ := c.proxyForURL.Call(
		c.session,
		uintptr(unsafe.Pointer(targetPtr)),
		uintptr(unsafe.Pointer(&opts)),
		uintptr(unsafe.Pointer(&info)),
	)
	runtime.KeepAlive(pacPtr)
	runtime.KeepAlive(targetPtr)
	runtime.KeepAlive(&opts)
	if ok == 0 {
		return windowsAutoResult{}
	}
	proxy := c.take(info.proxy)
	bypass := c.take(info.proxyBypass)
	if info.accessType != winhttpAccessTypeNamedProxy {
		return windowsAutoResult{ok: true, direct: true}
	}
	return windowsAutoResult{ok: true, proxy: proxy, bypass: bypass}
}

func (c *winHTTPClient) take(value *uint16) string {
	if value == nil {
		return ""
	}
	s := windows.UTF16PtrToString(value)
	c.globalFree.Call(uintptr(unsafe.Pointer(value)))
	return s
}
