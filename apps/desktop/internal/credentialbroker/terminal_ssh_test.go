package credentialbroker

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// Exercise the platform OpenSSH binary against a single-use in-memory
// fixture. No user config, agent, keys, external host or real shell.
func localSSHCheck(t *testing.T, home string) string {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	config := &ssh.ServerConfig{MaxAuthTries: 1, PasswordCallback: func(c ssh.ConnMetadata, v []byte) (*ssh.Permissions, error) {
		if c.User() != "fixture" || string(v) != "fixture-private-ssh" {
			return nil, errors.New("unexpected test input")
		}
		return nil, nil
	}}
	config.AddHostKey(signer)
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(listener.Addr().String())
	hosts := filepath.Join(home, "known_hosts")
	if err = os.WriteFile(hosts, append([]byte("[127.0.0.1]:"+port+" "), ssh.MarshalAuthorizedKey(signer.PublicKey())...), 0600); err != nil {
		listener.Close()
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- serveSSHFixture(ctx, listener, config) }()
	t.Cleanup(func() {
		cancel()
		listener.Close()
		if err := <-done; err != nil && !t.Failed() {
			t.Error(err)
		}
	})
	args := []string{"-F", os.DevNull, "-p", port, "-o", "IdentityAgent=none", "-o", "PreferredAuthentications=password", "-o", "NumberOfPasswordPrompts=1", "-o", "UserKnownHostsFile=" + hosts, "-o", "GlobalKnownHostsFile=" + os.DevNull, "-o", "StrictHostKeyChecking=yes", "fixture@127.0.0.1", "fixture-status"}
	data, err := json.Marshal(map[string]any{
		"reason": "Check the local test status",
		"fields": []any{map[string]string{"id": "password", "label": "Test input", "type": "secret"}},
		"target": map[string]any{"type": "terminal", "program": "ssh", "args": args, "prompt": map[string]string{"via": "askpass", "field": "password", "match": "fixture@127.0.0.1's password:"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func serveSSHFixture(ctx context.Context, l net.Listener, config *ssh.ServerConfig) error {
	c, err := l.Accept()
	if err != nil {
		return err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(20 * time.Second))
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	server, channels, requests, err := ssh.NewServerConn(c, config)
	if err != nil {
		return err
	}
	defer server.Close()
	go ssh.DiscardRequests(requests)
	ch, ok := <-channels
	if !ok || ch.ChannelType() != "session" {
		return errors.New("no fixture session")
	}
	session, reqs, err := ch.Accept()
	if err != nil {
		return err
	}
	for req := range reqs {
		var payload struct{ Command string }
		if req.Type != "exec" || ssh.Unmarshal(req.Payload, &payload) != nil || payload.Command != "fixture-status" {
			_ = req.Reply(false, nil)
			continue
		}
		if err := req.Reply(true, nil); err != nil {
			return err
		}
		if _, err := session.Write([]byte("fixture result\n")); err != nil {
			return err
		}
		if _, err := session.Stderr().Write([]byte("fixture-private-ssh\n")); err != nil {
			return err
		}
		if _, err := session.SendRequest("exit-status", false, ssh.Marshal(struct{ Exit uint32 }{0})); err != nil {
			return err
		}
		if err := session.Close(); err != nil {
			return err
		}
		// OpenSSH still needs the transport to acknowledge the channel close
		// and send its disconnect. Closing TCP here can turn exit 0 into 255.
		// Wait returns the peer's disconnect reason even on a clean exit.
		if err := server.Wait(); errors.Is(err, os.ErrDeadlineExceeded) {
			return err
		}
		return nil
	}
	return errors.New("missing fixture operation")
}
