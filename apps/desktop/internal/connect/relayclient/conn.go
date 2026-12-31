package relayclient

import (
	"bytes"
	"io"
	"net"
	"os"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// After the upgrade Gorilla uses a zero frame deadline for application
// messages and a bounded nonzero deadline for WriteControl. Only application
// writes inherit the net.Conn deadline. Serialize updates at the raw socket
// so a concurrent frame cannot undo an expired application deadline.
type deadlineConn struct {
	net.Conn
	mu          sync.Mutex
	user, frame time.Time
}

func (c *deadlineConn) apply() error {
	t := c.frame
	if t.IsZero() {
		t = c.user
	}
	return c.Conn.SetWriteDeadline(t)
}

func (c *deadlineConn) SetWriteDeadline(t time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.frame = t
	return c.apply()
}

func (c *deadlineConn) setUser(t time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.user = t
	return c.apply()
}

const bufferLimit = 128 << 10

// Keep reading control traffic past small, unread TLS records. Backpressure
// starts at 128 KiB and there is at most one additional frame in the pump.
type conn struct {
	s         *socket
	write, mu sync.Mutex
	buf       bytes.Buffer
	until     time.Time
	readErr   error
	wake      chan struct{}
	done      chan struct{}
	once      sync.Once
}

func (s *socket) bridge() net.Conn {
	c := &conn{s: s, wake: make(chan struct{}), done: make(chan struct{})}
	s.SetReadLimit(frameLimit)
	go c.pump()
	return c
}

func (c *conn) signal() { close(c.wake); c.wake = make(chan struct{}) }

func (c *conn) pump() {
	result := error(io.EOF)
	defer close(c.done)
	defer c.s.Close()
	defer func() {
		c.mu.Lock()
		if c.readErr == nil {
			c.readErr = result
		}
		c.signal()
		c.mu.Unlock()
	}()
	for {
		typ, data, err := c.s.ReadMessage()
		if err != nil {
			if !websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway) {
				result = networkError(c.s.ctx, err)
			}
			return
		}
		if typ != websocket.BinaryMessage {
			result = ErrProtocol
			return
		}
		for len(data) > 0 {
			c.mu.Lock()
			if c.readErr != nil {
				c.mu.Unlock()
				return
			}
			if space := bufferLimit - c.buf.Len(); space > 0 {
				size := min(space, len(data))
				c.buf.Write(data[:size])
				data = data[size:]
				c.signal()
				c.mu.Unlock()
				continue
			}
			wake := c.wake
			c.mu.Unlock()
			select {
			case <-wake:
			case <-c.s.ctx.Done():
				return
			}
		}
	}
}

func (c *conn) Read(p []byte) (int, error) {
	for {
		if err := c.s.ctx.Err(); err != nil {
			return 0, err
		}
		c.mu.Lock()
		until, wake := c.until, c.wake
		if !until.IsZero() && !time.Now().Before(until) {
			c.mu.Unlock()
			return 0, os.ErrDeadlineExceeded
		}
		if c.buf.Len() > 0 || len(p) == 0 {
			n, _ := c.buf.Read(p)
			c.signal()
			c.mu.Unlock()
			return n, nil
		}
		err := c.readErr
		c.mu.Unlock()
		if err != nil {
			return 0, err
		}
		var timer *time.Timer
		var deadline <-chan time.Time
		if !until.IsZero() {
			timer = time.NewTimer(time.Until(until))
			deadline = timer.C
		}
		select {
		case <-wake:
		case <-deadline:
		case <-c.s.ctx.Done():
		}
		if timer != nil {
			timer.Stop()
		}
	}
}

func (c *conn) Write(p []byte) (int, error) {
	c.write.Lock()
	defer c.write.Unlock()
	n := 0
	for len(p) > 0 {
		k := min(len(p), frameLimit)
		if err := c.s.WriteMessage(websocket.BinaryMessage, p[:k]); err != nil {
			return n, networkError(c.s.ctx, err)
		}
		p = p[k:]
		n += k
	}
	return n, nil
}

func (c *conn) Close() error {
	c.once.Do(func() {
		c.mu.Lock()
		c.readErr = net.ErrClosed
		c.buf.Reset()
		c.signal()
		c.mu.Unlock()
		c.s.Close()
		<-c.done
	})
	return nil
}

func (c *conn) LocalAddr() net.Addr  { return c.s.LocalAddr() }
func (c *conn) RemoteAddr() net.Addr { return c.s.RemoteAddr() }
func (c *conn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.until = t
	c.signal()
	return nil
}

func (c *conn) SetWriteDeadline(t time.Time) error { return c.s.raw.setUser(t) }
func (c *conn) SetDeadline(t time.Time) error {
	_ = c.SetReadDeadline(t)
	return c.SetWriteDeadline(t)
}
