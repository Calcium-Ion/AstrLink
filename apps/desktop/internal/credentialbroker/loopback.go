package credentialbroker

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"time"
)

// Windows curl connects to a per-run HTTPS endpoint. Only public discovery
// data is published. No CA installation, private key or reusable token on disk.
type discovery struct {
	Port uint16 `json:"port"`
	Pin  string `json:"pin"`
}

type loopbackListener struct {
	net.Listener
	path     string
	metadata []byte
}

func (l *loopbackListener) Close() error {
	err := l.Listener.Close()
	if data, readErr := os.ReadFile(l.path); readErr == nil && bytes.Equal(data, l.metadata) {
		_ = os.Remove(l.path)
	}
	return err
}

func loopbackCertificate() (tls.Certificate, string, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	pub, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	now := time.Now()
	leaf := &x509.Certificate{
		SerialNumber: big.NewInt(1), NotBefore: now.Add(-time.Minute), NotAfter: now.AddDate(1, 0, 0),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)},
	}
	der, err := x509.CreateCertificate(rand.Reader, leaf, leaf, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	hash := sha256.Sum256(pub)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, "sha256//" + base64.StdEncoding.EncodeToString(hash[:]), nil
}

type localPeer func(client, server netip.AddrPort) (processIdentity, bool)

func listenLoopback(dir string, server *http.Server, identify localPeer) (net.Listener, error) {
	if !filepath.IsAbs(dir) || os.MkdirAll(dir, 0700) != nil {
		return nil, errors.New("socket_failed")
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return nil, errors.New("socket_failed")
	}
	cert, pin, err := loopbackCertificate()
	if err != nil {
		return nil, err
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	addr := listener.Addr().(*net.TCPAddr).AddrPort()
	meta, _ := json.Marshal(discovery{Port: addr.Port(), Pin: pin})
	path := filepath.Join(dir, "api.json")
	if err := publishEndpoint(path, meta); err != nil {
		listener.Close()
		return nil, err
	}
	server.Handler = loopbackHandler(addr, identify, server.Handler)
	config := &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}}
	return &loopbackListener{tls.NewListener(listener, config), path, meta}, nil
}

// Publish atomically. An interrupted write must never leave a partial pin.
func publishEndpoint(path string, data []byte) error {
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() || info.Size() > 256 {
			return errors.New("socket_failed")
		}
		raw, err := os.ReadFile(path)
		var prev discovery
		if err != nil || json.Unmarshal(raw, &prev) != nil || prev.Port == 0 || len(prev.Pin) != 52 {
			return errors.New("socket_failed")
		}
		if conn, err := net.DialTimeout("tcp4", (&net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: int(prev.Port)}).String(), time.Second); err == nil {
			conn.Close()
			return errors.New("socket_failed")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".endpoint-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if closeErr := f.Close(); closeErr != nil {
		return closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func loopbackHandler(addr netip.AddrPort, identify localPeer, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		client, err := netip.ParseAddrPort(r.RemoteAddr)
		if err != nil || client.Addr() != addr.Addr() || r.TLS == nil || r.Host != addr.String() ||
			len(r.Header.Values("Origin")) != 0 || len(r.Header.Values("Referer")) != 0 || len(r.Header.Values("Sec-Fetch-Site")) != 0 ||
			len(r.Header.Values("X-AstrLink-Client")) != 1 || r.Header.Get("X-AstrLink-Client") != "local-skill" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		// Authenticate the Windows user even on one-shot requests. Reuse
		// additionally requires a recognized process and its session hint.
		owner, ok := identify(client, addr)
		if !ok {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if owner.pid > 1 {
			r = r.WithContext(context.WithValue(r.Context(), peerKey{}, owner))
		}
		r.Host = "localhost"
		next.ServeHTTP(w, r)
	})
}
