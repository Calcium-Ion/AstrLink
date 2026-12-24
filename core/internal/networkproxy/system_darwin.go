//go:build darwin

package networkproxy

import (
	"fmt"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
)

// macOS resolves system proxies through CFNetwork without cgo:
// CFNetworkCopyProxiesForURL applies manual proxies, exceptions, scoped
// interfaces, and WPAD/PAC references; PAC scripts run on a thread-locked
// CFRunLoop with a bounded timeout.

var pacTimeout = 5 * time.Second

const (
	cfStringEncodingUTF8 = 0x08000100
	cfNumberSInt32Type   = 3
	cfRunLoopRunFinished = 1
)

// CFStreamClientContext.
type cfStreamClientContext struct {
	version                          int
	info                             uintptr
	retain, release, copyDescription uintptr
}

type cfAPI struct {
	release        func(cf uintptr)
	typeID         func(cf uintptr) uint
	equal          func(a, b uintptr) bool
	stringTypeID   func() uint
	numberTypeID   func() uint
	dictTypeID     func() uint
	stringCreate   func(alloc uintptr, s string, encoding uint32) uintptr
	stringLength   func(s uintptr) int
	stringMaxSize  func(length int, encoding uint32) int
	stringGet      func(s uintptr, buf *byte, size int, encoding uint32) bool
	numberGet      func(n uintptr, typ int, value *int32) bool
	urlCreate      func(alloc, s, base uintptr) uintptr
	arrayCount     func(a uintptr) int
	arrayAt        func(a uintptr, i int) uintptr
	dictGet        func(d, key uintptr) uintptr
	runLoopCurrent func() uintptr
	addSource      func(rl, source, mode uintptr)
	removeSource   func(rl, source, mode uintptr)
	invalidate     func(source uintptr)
	runInMode      func(mode uintptr, seconds float64, returnAfterSourceHandled bool) int32
	stop           func(rl uintptr)

	copySettings func() uintptr
	copyProxies  func(url, settings uintptr) uintptr
	runPACURL    func(script, url, callback uintptr, ctx *cfStreamClientContext) uintptr
	runPACScript func(script, url, callback uintptr, ctx *cfStreamClientContext) uintptr

	poolPush, poolPop uintptr

	keyType, keyHost, keyPort, keyPACURL, keyPACScript                  uintptr
	typeNone, typeHTTP, typeHTTPS, typeSOCKS, typePACURL, typePACScript uintptr

	mode, callback uintptr
}

var (
	cfOnce sync.Once
	cfInst *cfAPI
)

func cf() *cfAPI {
	cfOnce.Do(func() { cfInst = loadCF() })
	return cfInst
}

func loadCF() *cfAPI {
	open := func(path string) uintptr {
		h, _ := purego.Dlopen(path, purego.RTLD_LAZY|purego.RTLD_GLOBAL)
		return h
	}
	core := open("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation")
	network := open("/System/Library/Frameworks/CFNetwork.framework/CFNetwork")
	objc := open("/usr/lib/libobjc.A.dylib")
	if core == 0 || network == 0 || objc == 0 {
		return nil
	}
	a := &cfAPI{}
	for _, f := range []struct {
		lib  uintptr
		fn   any
		name string
	}{
		{core, &a.release, "CFRelease"},
		{core, &a.typeID, "CFGetTypeID"},
		{core, &a.equal, "CFEqual"},
		{core, &a.stringTypeID, "CFStringGetTypeID"},
		{core, &a.numberTypeID, "CFNumberGetTypeID"},
		{core, &a.dictTypeID, "CFDictionaryGetTypeID"},
		{core, &a.stringCreate, "CFStringCreateWithCString"},
		{core, &a.stringLength, "CFStringGetLength"},
		{core, &a.stringMaxSize, "CFStringGetMaximumSizeForEncoding"},
		{core, &a.stringGet, "CFStringGetCString"},
		{core, &a.numberGet, "CFNumberGetValue"},
		{core, &a.urlCreate, "CFURLCreateWithString"},
		{core, &a.arrayCount, "CFArrayGetCount"},
		{core, &a.arrayAt, "CFArrayGetValueAtIndex"},
		{core, &a.dictGet, "CFDictionaryGetValue"},
		{core, &a.runLoopCurrent, "CFRunLoopGetCurrent"},
		{core, &a.addSource, "CFRunLoopAddSource"},
		{core, &a.removeSource, "CFRunLoopRemoveSource"},
		{core, &a.invalidate, "CFRunLoopSourceInvalidate"},
		{core, &a.runInMode, "CFRunLoopRunInMode"},
		{core, &a.stop, "CFRunLoopStop"},
		{network, &a.copySettings, "CFNetworkCopySystemProxySettings"},
		{network, &a.copyProxies, "CFNetworkCopyProxiesForURL"},
		{network, &a.runPACURL, "CFNetworkExecuteProxyAutoConfigurationURL"},
		{network, &a.runPACScript, "CFNetworkExecuteProxyAutoConfigurationScript"},
	} {
		p, err := purego.Dlsym(f.lib, f.name)
		if err != nil || p == 0 {
			return nil
		}
		purego.RegisterFunc(f.fn, p)
	}
	var err error
	if a.poolPush, err = purego.Dlsym(objc, "objc_autoreleasePoolPush"); err != nil {
		return nil
	}
	if a.poolPop, err = purego.Dlsym(objc, "objc_autoreleasePoolPop"); err != nil {
		return nil
	}
	for _, c := range []struct {
		v    *uintptr
		name string
	}{
		{&a.keyType, "kCFProxyTypeKey"},
		{&a.keyHost, "kCFProxyHostNameKey"},
		{&a.keyPort, "kCFProxyPortNumberKey"},
		{&a.keyPACURL, "kCFProxyAutoConfigurationURLKey"},
		{&a.keyPACScript, "kCFProxyAutoConfigurationJavaScriptKey"},
		{&a.typeNone, "kCFProxyTypeNone"},
		{&a.typeHTTP, "kCFProxyTypeHTTP"},
		{&a.typeHTTPS, "kCFProxyTypeHTTPS"},
		{&a.typeSOCKS, "kCFProxyTypeSOCKS"},
		{&a.typePACURL, "kCFProxyTypeAutoConfigurationURL"},
		{&a.typePACScript, "kCFProxyTypeAutoConfigurationJavaScript"},
	} {
		p, err := purego.Dlsym(network, c.name)
		if err != nil || p == 0 {
			return nil
		}
		*c.v = **(**uintptr)(unsafe.Pointer(&p)) // CFStringRef constant
	}
	if a.mode = a.stringCreate(0, "netproxy.pac.runloop", cfStringEncodingUTF8); a.mode == 0 {
		return nil
	}
	a.callback = purego.NewCallback(macPACDone)
	return a
}

func resolveSystemProxy(target *url.URL) (*url.URL, error) {
	a := cf()
	if a == nil {
		return nil, fmt.Errorf("macOS CFNetwork unavailable")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool, _, _ := purego.SyscallN(a.poolPush)
	defer purego.SyscallN(a.poolPop, pool)

	u := a.cfURL(target.String())
	if u == 0 {
		return nil, fmt.Errorf("invalid target URL for macOS proxy lookup")
	}
	defer a.release(u)

	settings := a.copySettings()
	if settings == 0 {
		return nil, fmt.Errorf("macOS proxy query failed")
	}
	defer a.release(settings)

	list := a.copyProxies(u, settings)
	if list == 0 {
		return nil, fmt.Errorf("macOS proxy resolution failed")
	}
	defer a.release(list)

	return firstSupported(a.proxies(list, u)), nil
}

func evalMacPACURL(scriptURL, target *url.URL) (*url.URL, error) {
	a := cf()
	if a == nil {
		return nil, fmt.Errorf("macOS CFNetwork unavailable")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool, _, _ := purego.SyscallN(a.poolPush)
	defer purego.SyscallN(a.poolPop, pool)

	su := a.cfURL(scriptURL.String())
	if su == 0 {
		return nil, fmt.Errorf("invalid PAC URL")
	}
	defer a.release(su)
	tu := a.cfURL(target.String())
	if tu == 0 {
		return nil, fmt.Errorf("invalid target URL")
	}
	defer a.release(tu)

	return firstSupported(a.runPAC(su, tu, false)), nil
}

func evalMacPACScript(script string, target *url.URL) (*url.URL, error) {
	a := cf()
	if a == nil {
		return nil, fmt.Errorf("macOS CFNetwork unavailable")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool, _, _ := purego.SyscallN(a.poolPush)
	defer purego.SyscallN(a.poolPop, pool)

	cs := a.stringCreate(0, script, cfStringEncodingUTF8)
	if cs == 0 {
		return nil, fmt.Errorf("invalid PAC script")
	}
	defer a.release(cs)
	tu := a.cfURL(target.String())
	if tu == 0 {
		return nil, fmt.Errorf("invalid target URL")
	}
	defer a.release(tu)

	return firstSupported(a.runPAC(cs, tu, true)), nil
}

func (a *cfAPI) cfURL(raw string) uintptr {
	s := a.stringCreate(0, raw, cfStringEncodingUTF8)
	if s == 0 {
		return 0
	}
	u := a.urlCreate(0, s, 0)
	a.release(s)
	return u
}

func (a *cfAPI) proxies(list, target uintptr) []string {
	var out []string
	for i := range a.arrayCount(list) {
		d := a.arrayAt(list, i)
		if d == 0 || a.typeID(d) != a.dictTypeID() {
			continue
		}
		typ := a.dictGet(d, a.keyType)
		switch {
		case typ == 0:
		case a.equal(typ, a.typeNone):
			out = append(out, "direct://")
		case a.equal(typ, a.typeHTTP), a.equal(typ, a.typeHTTPS):
			// HTTPS proxies on macOS are spoken to via HTTP CONNECT.
			out = append(out, a.server("http", d))
		case a.equal(typ, a.typeSOCKS):
			out = append(out, a.server("socks5", d))
		case target != 0 && a.equal(typ, a.typePACURL):
			out = append(out, a.runPAC(a.dictGet(d, a.keyPACURL), target, false)...)
		case target != 0 && a.equal(typ, a.typePACScript):
			out = append(out, a.runPAC(a.dictGet(d, a.keyPACScript), target, true)...)
		}
	}
	return out
}

func (a *cfAPI) server(scheme string, d uintptr) string {
	host := strings.TrimSpace(a.goString(a.dictGet(d, a.keyHost)))
	if host == "" {
		return ""
	}
	var port int32
	if n := a.dictGet(d, a.keyPort); n != 0 && a.typeID(n) == a.numberTypeID() {
		a.numberGet(n, cfNumberSInt32Type, &port)
	}
	portStr := defaultProxyPort(scheme)
	if port > 0 {
		portStr = strconv.Itoa(int(port))
	}
	addr, err := proxyAddress(scheme, host, portStr)
	if err != nil {
		return ""
	}
	return addr
}

func (a *cfAPI) goString(s uintptr) string {
	if s == 0 || a.typeID(s) != a.stringTypeID() {
		return ""
	}
	n := a.stringMaxSize(a.stringLength(s), cfStringEncodingUTF8) + 1
	buf := make([]byte, n)
	if !a.stringGet(s, &buf[0], n, cfStringEncodingUTF8) {
		return ""
	}
	for i, c := range buf {
		if c == 0 {
			return string(buf[:i])
		}
	}
	return string(buf)
}

var macPACs struct {
	sync.Mutex
	next    uintptr
	results map[uintptr]*macPACResult
}

type macPACResult struct {
	done    bool
	proxies []string
}

func (a *cfAPI) runPAC(script, target uintptr, isScript bool) []string {
	if script == 0 {
		return nil
	}
	res := &macPACResult{}
	macPACs.Lock()
	if macPACs.results == nil {
		macPACs.results = map[uintptr]*macPACResult{}
	}
	macPACs.next++
	id := macPACs.next
	macPACs.results[id] = res
	macPACs.Unlock()
	defer func() {
		macPACs.Lock()
		delete(macPACs.results, id)
		macPACs.Unlock()
	}()

	ctx := &cfStreamClientContext{info: id}
	var source uintptr
	if isScript {
		source = a.runPACScript(script, target, a.callback, ctx)
	} else {
		source = a.runPACURL(script, target, a.callback, ctx)
	}
	if source == 0 {
		return nil
	}
	rl := a.runLoopCurrent()
	a.addSource(rl, source, a.mode)
	deadline := time.Now().Add(pacTimeout)
	for {
		macPACs.Lock()
		done := res.done
		macPACs.Unlock()
		left := time.Until(deadline)
		if done || left <= 0 {
			break
		}
		if a.runInMode(a.mode, left.Seconds(), false) == cfRunLoopRunFinished {
			break
		}
	}
	a.invalidate(source)
	a.removeSource(rl, source, a.mode)
	a.release(source)
	runtime.KeepAlive(ctx)
	macPACs.Lock()
	defer macPACs.Unlock()
	return res.proxies
}

func macPACDone(info, list, cfErr uintptr) {
	a := cf()
	var proxies []string
	if cfErr == 0 && list != 0 {
		proxies = a.proxies(list, 0)
	}
	macPACs.Lock()
	if res := macPACs.results[info]; res != nil {
		res.done, res.proxies = true, proxies
	}
	macPACs.Unlock()
	a.stop(a.runLoopCurrent())
}
