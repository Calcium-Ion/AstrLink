// Package acprelay connects local ACP clients to the user's installed agents.
package acprelay

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

const frameLimit = 16 << 20
const helloLimit = 512 << 10

type descriptor struct {
	Address string `json:"address"`
	Token   string `json:"token"`
}

func descriptorPath(instance string) (string, error) {
	name := "acp-relay.json"
	switch instance {
	case "default", "":
	case "dev":
		name = "acp-relay-dev.json"
	default:
		return "", errors.New("instance must be default or dev")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".astrlink", name), nil
}

func writePrivate(path string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".acp-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}

func newID() string {
	var b [24]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// readFrame bounds both the initial hello and individual newline-delimited ACP messages.
func readFrame(reader *bufio.Reader, limit int) ([]byte, error) {
	var line []byte
	for {
		part, err := reader.ReadSlice('\n')
		if len(part) > limit-len(line) {
			return nil, errors.New("frame too large")
		}
		line = append(line, part...)
		if err == bufio.ErrBufferFull {
			continue
		}
		if err != nil {
			return nil, err
		}
		return line, nil
	}
}

func readJSON(reader *bufio.Reader, value any, limit int) error {
	line, err := readFrame(reader, limit)
	if err != nil {
		return err
	}
	return json.Unmarshal(line, value)
}

func short(value string, limit int) string {
	value = strings.TrimSpace(value)
	if utf8.RuneCountInString(value) <= limit {
		return value
	}
	return string([]rune(value)[:limit])
}

type hello struct {
	Role         *RoleRequest   `json:"role,omitempty"`
	Config       *configRequest `json:"config,omitempty"`
	bound        *RoleRun
	boundRoute   string
	instructions string
	Foreground   bool   `json:"foreground,omitempty"`
	Task         string `json:"task,omitempty"`
	Session      string `json:"session,omitempty"`
	TaskID       string `json:"taskId,omitempty"`
	RequestID    string `json:"requestId,omitempty"`
	After        string `json:"after,omitempty"`
	Timeout      int    `json:"timeout,omitempty"`
	Token        string `json:"token"`
	Mode         string `json:"mode"`
	Agent        string `json:"agent,omitempty"`
	Client       string `json:"client,omitempty"`
	Directory    string `json:"directory,omitempty"`
	Project      string `json:"project,omitempty"`
	Approval     string `json:"approval,omitempty"`
	Ticket       string `json:"ticket,omitempty"`
	Decision     string `json:"decision,omitempty"`
}

type reply struct {
	Config json.RawMessage `json:"config,omitempty"`
	Task   *taskView       `json:"task,omitempty"`
	Error  string          `json:"error,omitempty"`
	Agents []Destination   `json:"agents,omitempty"`
}

type message struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func rpcResult(id json.RawMessage, result any) message {
	raw, _ := json.Marshal(result)
	return message{Version: "2.0", ID: id, Result: raw}
}

func validAddress(address string) bool {
	host, port, err := net.SplitHostPort(address)
	return err == nil && host == "127.0.0.1" && port != ""
}

func dial(path string, request hello) (net.Conn, *bufio.Reader, reply, error) {
	return dialContext(context.Background(), path, request)
}

func dialContext(ctx context.Context, path string, request hello) (net.Conn, *bufio.Reader, reply, error) {
	var answer reply
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, answer, fmt.Errorf("ACP Link unavailable: enable an agent in AstrLink: %w", err)
	}
	var d descriptor
	if json.Unmarshal(data, &d) != nil || !validAddress(d.Address) || len(d.Token) != 48 {
		return nil, nil, answer, errors.New("invalid ACP Link descriptor")
	}
	conn, err := net.DialTimeout("tcp4", d.Address, 3*time.Second)
	if err != nil {
		return nil, nil, answer, err
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	reader := bufio.NewReader(conn)
	request.Token = d.Token
	timeout := 8*time.Second + time.Duration(request.Timeout)*time.Second
	if request.Mode == "stdio" || request.Mode == "run" || request.Mode == "config" && request.Config != nil && request.Config.Operation == "probe" {
		timeout += adapterStartupTimeout
	}
	_ = conn.SetDeadline(time.Now().Add(timeout))
	err = json.NewEncoder(conn).Encode(request)
	if err == nil {
		err = readJSON(reader, &answer, frameLimit)
	}
	if err == nil && answer.Error != "" {
		err = errors.New(answer.Error)
	}
	if err != nil {
		conn.Close()
		return nil, nil, answer, err
	}
	_ = conn.SetDeadline(time.Time{})
	return conn, reader, answer, nil
}

func pump(reader *bufio.Reader, handle func([]byte, message) error) error {
	for {
		line, err := readFrame(reader, frameLimit)
		if err != nil {
			return err
		}
		var m message
		if err := json.Unmarshal(line, &m); err != nil {
			return err
		}
		if m.Version != "2.0" {
			return errors.New("invalid ACP message")
		}
		if err := handle(line, m); err != nil {
			return err
		}
	}
}

func relayStdio(input io.Reader, output io.Writer, conn net.Conn, reader *bufio.Reader) error {
	done := make(chan error, 1)
	go func() {
		_, err := io.Copy(conn, input)
		if socket, ok := conn.(interface{ CloseWrite() error }); ok {
			if closeErr := socket.CloseWrite(); err == nil {
				err = closeErr
			}
		}
		done <- err
	}()
	_, err := io.Copy(output, reader)
	if err == nil {
		select {
		case err = <-done:
		default:
		}
	}
	return err
}
