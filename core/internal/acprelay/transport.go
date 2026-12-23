package acprelay

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

var errCredential = errors.New("invalid or revoked ACP credential")

const RemotePath = "/console/v1/acp"
const (
	clientPath  = RemotePath + "/client"
	workerPath  = RemotePath + "/worker"
	channelPath = RemotePath + "/channel"
)

// socketStream carries the existing newline framed protocol over binary
// websocket messages. Frame boundaries need not coincide with JSON lines.
type socketStream struct {
	net.Conn
	tagged          bool // Set before delivering an accepted worker channel to the hub.
	ws              *websocket.Conn
	reader          io.Reader
	once            sync.Once
	closed          chan struct{}
	deadlines       sync.Mutex
	readBy, writeBy time.Time
}

func streamSocket(ws *websocket.Conn) *socketStream {
	ws.SetReadLimit(frameLimit + 1)
	socket := &socketStream{Conn: ws.UnderlyingConn(), ws: ws, closed: make(chan struct{})}
	ws.SetPongHandler(func(string) error { return socket.refreshReadDeadline() })
	_ = socket.refreshReadDeadline()
	// Keep idle approval and registration streams alive through reverse proxies.
	go func() {
		defer socket.Close()
		ticker := time.NewTicker(20 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-socket.closed:
				return
			case <-ticker.C:
				if ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second)) != nil {
					return
				}
			}
		}
	}()
	return socket
}

func (s *socketStream) Close() error {
	s.once.Do(func() { close(s.closed); _ = s.ws.Close() })
	return nil
}

func (s *socketStream) Read(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	for {
		first := s.reader == nil
		if s.reader == nil {
			kind, r, err := s.ws.NextReader()
			if websocket.IsCloseError(err, websocket.CloseNormalClosure) {
				return 0, io.EOF
			}
			if err != nil {
				return 0, err
			}
			if kind != websocket.BinaryMessage {
				return 0, errors.New("expected binary ACP stream")
			}
			s.reader = r
		}
		n, err := s.reader.Read(b)
		if err == io.EOF {
			s.reader = nil
			if n == 0 {
				if first {
					return 0, io.EOF
				}
				continue
			}
			err = nil
		}
		return n, err
	}
}

// An empty binary frame means EOF in this direction only. An editor may
// close stdin and still expect the agent's final messages on stdout.
func (s *socketStream) CloseWrite() error {
	_, err := s.writeMessage(nil)
	return err
}

func (s *socketStream) Write(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	return s.writeMessage(b)
}

func (s *socketStream) writeMessage(b []byte) (int, error) {
	s.deadlines.Lock()
	d := boundedDeadline(s.writeBy, 30*time.Second)
	s.deadlines.Unlock()
	_ = s.ws.SetWriteDeadline(d)
	if err := s.ws.WriteMessage(websocket.BinaryMessage, b); err != nil {
		return 0, err
	}
	return len(b), nil
}

func (s *socketStream) SetDeadline(t time.Time) error {
	if err := s.SetWriteDeadline(t); err != nil {
		return err
	}
	return s.SetReadDeadline(t)
}

func boundedDeadline(requested time.Time, limit time.Duration) time.Time {
	d := time.Now().Add(limit)
	if !requested.IsZero() && requested.Before(d) {
		return requested
	}
	return d
}

// A heartbeat may renew the idle timeout but never the caller's handshake
// or initialization deadline.
func (s *socketStream) refreshReadDeadline() error {
	s.deadlines.Lock()
	defer s.deadlines.Unlock()
	return s.Conn.SetReadDeadline(boundedDeadline(s.readBy, 70*time.Second))
}

func (s *socketStream) SetReadDeadline(t time.Time) error {
	s.deadlines.Lock()
	s.readBy = t
	s.deadlines.Unlock()
	return s.refreshReadDeadline()
}

func (s *socketStream) SetWriteDeadline(t time.Time) error {
	s.deadlines.Lock()
	defer s.deadlines.Unlock()
	s.writeBy = t
	return nil
}

// Only loopback is allowed to use plaintext (including containers sharing
// the server's network namespace). Never put bearer secrets in URLs.
func socketURL(server, path string) (string, error) {
	u, err := url.Parse(server)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery || (u.Path != "" && u.Path != "/") {
		return "", errors.New("use the server origin, without paths, credentials or query")
	}
	switch {
	case u.Scheme == "https":
		u.Scheme = "wss"
	case u.Scheme == "http" && (u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback()):
		u.Scheme = "ws"
	default:
		return "", errors.New("remote ACP requires HTTPS outside loopback")
	}
	u.Path = path
	return u.String(), nil
}

type profile struct {
	Server string `json:"server"`
	Token  string `json:"token"`
}

func (p profile) dial(ctx context.Context, path string) (*socketStream, error) {
	target, err := socketURL(p.Server, path)
	if err != nil {
		return nil, err
	}
	if len(p.Token) != 53 || strings.ContainsAny(p.Token, " \r\n\t") {
		return nil, errors.New("invalid ACP credential")
	}
	d := websocket.Dialer{HandshakeTimeout: 10 * time.Second}
	ws, resp, err := d.DialContext(ctx, target, http.Header{"Authorization": {"Bearer " + p.Token}})
	if err != nil {
		if resp != nil {
			resp.Body.Close()
			if resp.StatusCode == 401 {
				return nil, errCredential
			}
			return nil, fmt.Errorf("ACP connection refused (HTTP %d)", resp.StatusCode)
		}
		return nil, fmt.Errorf("connect to ACP server: %w", err)
	}
	return streamSocket(ws), nil
}

func (p profile) connect(ctx context.Context, h hello) (net.Conn, *bufio.Reader, reply, error) {
	var answer reply
	socket, err := p.dial(ctx, clientPath)
	if err != nil {
		return nil, nil, answer, err
	}
	stop := context.AfterFunc(ctx, func() { socket.Close() })
	defer stop()
	_ = socket.SetDeadline(time.Now().Add(35*time.Second + time.Duration(h.Timeout)*time.Second))
	reader := bufio.NewReader(socket)
	if err = json.NewEncoder(socket).Encode(h); err == nil {
		err = readJSON(reader, &answer, frameLimit)
	}
	if err == nil && answer.Error != "" {
		err = errors.New(answer.Error)
	}
	if err != nil {
		socket.Close()
		return nil, nil, answer, err
	}
	_ = socket.SetDeadline(time.Time{})
	return socket, reader, answer, nil
}
