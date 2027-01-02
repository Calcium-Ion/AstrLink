package crypto

import (
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"math/big"
	"net"
	"runtime"
	"syscall"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
)

const ExporterLabel = "EXPORTER-astrlink-connect-v1"

var (
	// ErrWrongPeer is a routing hint only. The response authenticates no device.
	ErrWrongPeer = errors.New("connect peer identity mismatch")
	// ErrPeerAborted means a current group key holder disconnected before hello.
	ErrPeerAborted = errors.New("connect peer aborted after group knock")
)

func transportConfig() *tls.Config {
	return &tls.Config{MinVersion: tls.VersionTLS13, MaxVersion: tls.VersionTLS13,
		CurvePreferences: []tls.CurveID{tls.X25519MLKEM768}, SessionTicketsDisabled: true}
}

func serverTLSConfig() (*tls.Config, error) {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	cert := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, pub, key)
	if err != nil {
		return nil, err
	}
	cfg := transportConfig()
	cfg.Certificates = []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}
	return cfg, nil
}

// clientTLSConfig only provides transport encryption. Dial authenticates
// the pinned hybrid key over the exporter before disclosing client identity.
func clientTLSConfig() *tls.Config {
	cfg := transportConfig()
	cfg.InsecureSkipVerify = true // The disposable TLS certificate is not a device identity.
	return cfg
}

type Session struct {
	*tls.Conn
	Peer          PublicDevice
	MigrationOnly bool
	// MigrationDepth is local to the accepting side. A second verifier
	// permits replay of one interrupted fork response only.
	MigrationDepth int `json:"-"`
	// KeyGen is set on the accepting store for per-RPC freshness checks.
	KeyGen  uint64
	Binding [32]byte `json:"-"`
}

type hello struct {
	Device    PublicDevice `json:"device"`
	Signature Signature    `json:"signature"`
}

type admission struct {
	Accepted      bool `json:"accepted"`
	MigrationOnly bool `json:"migration_only,omitempty"`
}

func (s *Session) sendHello(d Device, side string) error {
	h := hello{Device: d.Public()}
	if err := h.Device.Validate(); err != nil {
		return err
	}
	body, err := connect.CanonicalJSON(h.Device)
	if err != nil {
		return connect.InvalidFrame
	}
	h.Signature, err = d.Identity.Sign(side, append(s.Binding[:], body...))
	if err != nil {
		return err
	}
	return connect.WriteJSON(s, connect.MaxControlFrame, h)
}

// ReadFrame reads the length and payload separately. An EOF at the start
// of the payload is still a truncated hello, so count across both reads.
type helloReader struct {
	io.Reader
	n int
}

func (r *helloReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	r.n += n
	return n, err
}

func (s *Session) readHello(side string) (int, error) {
	r := helloReader{Reader: s}
	var h hello
	if err := connect.ReadJSON(&r, connect.MaxControlFrame, &h); err != nil {
		return r.n, err
	}
	if err := h.Device.Validate(); err != nil {
		return r.n, err
	}
	body, err := connect.CanonicalJSON(h.Device)
	if err != nil {
		return r.n, connect.InvalidFrame
	}
	if err := h.Device.Identity.Verify(side, append(s.Binding[:], body...), h.Signature); err != nil {
		return r.n, err
	}
	s.Peer = h.Device
	return r.n, nil
}

// Accept is only for ephemeral pairing streams. Established listeners use
// AcceptGroup, which requires a channel-bound group proof first.
func Accept(ctx context.Context, raw net.Conn, local Device, admit func(PublicDevice) error) (*Session, error) {
	return accept(ctx, raw, local, admit, nil, nil)
}

// MigrationKnock is a short-lived verifier for a retired key.
// It cannot open a sync package or derive mailbox tokens.
type MigrationKnock struct {
	Key     [32]byte
	Expires time.Time
}

func NewMigrationKnock(key GroupSyncKey, expires time.Time) MigrationKnock {
	defer clear(key[:])
	if key == (GroupSyncKey{}) {
		return MigrationKnock{}
	}
	h := hmac.New(sha256.New, key[:])
	h.Write([]byte("astrlink/connect-group-knock-key/v1"))
	out := MigrationKnock{Expires: expires}
	derived := h.Sum(nil)
	copy(out.Key[:], derived)
	clear(derived)
	return out
}

func AcceptGroup(ctx context.Context, raw net.Conn, local Device, key GroupSyncKey, admit func(PublicDevice) error, previous ...MigrationKnock) (*Session, error) {
	defer clear(key[:])
	if len(previous) > 2 {
		raw.Close()
		return nil, connect.NotAllowed
	}
	return accept(ctx, raw, local, admit, &key, previous)
}

func (k *MigrationKnock) proof(binding [32]byte, side string) []byte {
	h := hmac.New(sha256.New, k.Key[:])
	h.Write([]byte("astrlink/connect-group-knock/v1/" + side))
	h.Write(binding[:])
	return h.Sum(nil)
}

func peerClosed(err error) bool {
	// Winsock reports syscall.WSAECONNRESET, distinct from ECONNRESET.
	const wsaConnReset syscall.Errno = 10054
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, net.ErrClosed) || errors.Is(err, syscall.ECONNRESET) ||
		runtime.GOOS == "windows" && errors.Is(err, wsaConnReset)
}

func accept(ctx context.Context, raw net.Conn, local Device, admit func(PublicDevice) error, key *GroupSyncKey, previous []MigrationKnock) (*Session, error) {
	cfg, err := serverTLSConfig()
	if err != nil || admit == nil || local.Public().Validate() != nil {
		raw.Close()
		return nil, connect.NotAllowed
	}
	return authenticate(ctx, tls.Server(raw, cfg), func(s *Session) error {
		if key != nil {
			if *key == (GroupSyncKey{}) {
				return connect.NotAllowed
			}
			proof, err := connect.ReadFrame(s, connect.MaxControlFrame)
			defer clear(proof)
			if err != nil {
				return connect.NotAllowed
			}
			current := NewMigrationKnock(*key, time.Time{})
			defer clear(current.Key[:])
			expected := current.proof(s.Binding, "client")
			defer clear(expected)
			matched := &current
			if !hmac.Equal(proof, expected) {
				for i := range previous {
					prior := &previous[i]
					if prior.Key == ([32]byte{}) || !time.Now().Before(prior.Expires) {
						continue
					}
					old := prior.proof(s.Binding, "client")
					ok := hmac.Equal(proof, old)
					clear(old)
					if ok {
						matched = prior
						s.MigrationOnly = true
						s.MigrationDepth = i + 1
						break
					}
				}
				if !s.MigrationOnly {
					return connect.NotAllowed
				}
			}
			// Only send the local identity after the peer has proved possession
			// of a currently admitted device key, even for a valid old knock.
			response := matched.proof(s.Binding, "server/"+local.Identity.DeviceID())
			defer clear(response)
			if err := connect.WriteFrame(s, connect.MaxControlFrame, response); err != nil {
				return err
			}
		} else if err := s.sendHello(local, "tls-server"); err != nil {
			return err
		}
		if n, err := s.readHello("tls-client/" + local.Identity.DeviceID()); err != nil {
			// A wrong destination or a losing probe may close after our reply.
			// Only a current-key knock qualifies, never a retired key or a bad hello.
			if key != nil && !s.MigrationOnly && ctx.Err() == nil && n == 0 && peerClosed(err) {
				return ErrPeerAborted
			}
			return err
		}
		if err := admit(s.Peer); err != nil {
			return err
		}
		if key != nil {
			if s.MigrationOnly && !time.Now().Before(previous[s.MigrationDepth-1].Expires) {
				return connect.Expired
			}
			if err := s.sendHello(local, "tls-server"); err != nil {
				return err
			}
		}
		return connect.WriteJSON(s, connect.MaxControlFrame, admission{Accepted: true, MigrationOnly: s.MigrationOnly})
	})
}

func Dial(ctx context.Context, raw net.Conn, local Device, pin string) (*Session, error) {
	return dial(ctx, raw, local, pin, nil, nil)
}

func DialGroup(ctx context.Context, raw net.Conn, local Device, pin string, key GroupSyncKey, admit func(PublicDevice) error) (*Session, error) {
	defer clear(key[:])
	if admit == nil || key == (GroupSyncKey{}) {
		raw.Close()
		return nil, connect.NotAllowed
	}
	return dial(ctx, raw, local, pin, &key, admit)
}

func dial(ctx context.Context, raw net.Conn, local Device, pin string, key *GroupSyncKey, admit func(PublicDevice) error) (*Session, error) {
	if local.Public().Validate() != nil || pin == "" {
		raw.Close()
		return nil, connect.NotAllowed
	}
	return authenticate(ctx, tls.Client(raw, clientTLSConfig()), func(s *Session) error {
		if key != nil {
			current := NewMigrationKnock(*key, time.Time{})
			defer clear(current.Key[:])
			proof := current.proof(s.Binding, "client")
			defer clear(proof)
			if err := connect.WriteFrame(s, connect.MaxControlFrame, proof); err != nil {
				return err
			}
			response, err := connect.ReadFrame(s, connect.MaxControlFrame)
			defer clear(response)
			if err != nil || len(response) != sha256.Size {
				return connect.NotAllowed
			}
			expected := current.proof(s.Binding, "server/"+pin)
			defer clear(expected)
			if !hmac.Equal(response, expected) {
				return ErrWrongPeer
			}
			if err := s.sendHello(local, "tls-client/"+pin); err != nil {
				return err
			}
		}
		if _, err := s.readHello("tls-server"); err != nil {
			return err
		}
		if s.Peer.DeviceID != pin {
			return connect.IdentityChanged
		}
		if admit != nil {
			if err := admit(s.Peer); err != nil {
				return err
			}
		}
		if key == nil {
			if err := s.sendHello(local, "tls-client/"+pin); err != nil {
				return err
			}
		}
		var reply admission
		if err := connect.ReadJSON(s, connect.MaxControlFrame, &reply); err != nil || !reply.Accepted || reply.MigrationOnly && key == nil {
			return connect.NotAllowed
		}
		s.MigrationOnly = reply.MigrationOnly
		return nil
	})
}

func authenticate(ctx context.Context, c *tls.Conn, exchange func(*Session) error) (*Session, error) {
	raw := c.NetConn()
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	defer stop()
	if err := c.HandshakeContext(ctx); err != nil {
		raw.Close()
		return nil, connect.VerifyFailed
	}
	state := c.ConnectionState()
	binding, err := state.ExportKeyingMaterial(ExporterLabel, nil, 32)
	defer clear(binding)
	if err != nil || state.CurveID != tls.X25519MLKEM768 || state.Version != tls.VersionTLS13 || state.DidResume {
		raw.Close()
		return nil, connect.VerifyFailed
	}
	s := &Session{Conn: c, Binding: [32]byte(binding)}
	if err := exchange(s); err != nil {
		raw.Close()
		return nil, err
	}
	if !stop() {
		raw.Close()
		return nil, ctx.Err()
	}
	return s, nil
}
