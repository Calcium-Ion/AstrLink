package clients

import (
	"bufio"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"time"
)

var (
	errDimAgentDaemon     = errors.New("cannot verify the local DimAgent daemon or its response")
	errDimAgentLiveChange = errors.New("DimAgent rejected the provider change; refresh the settings and try again")
	errDimAgentPartial    = errors.New("could not verify or restore all DimAgent changes; check its provider settings before retrying")
)

type dimAgentStream interface {
	io.ReadWriteCloser
	SetDeadline(time.Time) error
}

// A socket may be absent while Dim is starting, migrating or shutting down.
// In offline mode hold the same database lease as Rust for the whole write.
func dimAgentOffline(path string) (*os.File, error) {
	lock := path + ".lock"
	if info, err := os.Lstat(lock); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil || !info.Mode().IsRegular() {
		return nil, errDimAgentAccess
	}
	file, err := os.OpenFile(lock, os.O_RDWR, 0)
	if err != nil {
		return nil, errDimAgentAccess
	}
	if dimAgentLock(file) != nil {
		file.Close()
		return nil, errDimAgentDaemon
	}
	return file, nil
}

type dimAgentDaemon struct {
	conn   dimAgentStream
	reader *bufio.Scanner
	id     int
	db     *sql.DB
}

// One outstanding RPC at a time. Never forward server errors, parameters,
// model metadata or credentials to setup diagnostics.
func (d *dimAgentDaemon) call(method string, params any, result any) error {
	d.id++
	if d.conn.SetDeadline(time.Now().Add(4*time.Second)) != nil {
		return errDimAgentDaemon
	}
	if json.NewEncoder(d.conn).Encode(map[string]any{"jsonrpc": "2.0", "id": d.id, "method": method, "params": params}) != nil {
		return errDimAgentDaemon
	}
	for d.reader.Scan() {
		var response struct {
			JSONRPC       string
			ID            int
			Method        string
			Result, Error json.RawMessage
		}
		if json.Unmarshal(d.reader.Bytes(), &response) != nil || response.JSONRPC != "2.0" {
			return errDimAgentDaemon
		}
		if response.Method != "" && response.ID == 0 {
			continue
		}
		if response.ID != d.id || response.Method != "" {
			return errDimAgentDaemon
		}
		if response.Error != nil {
			return errDimAgentLiveChange
		}
		if len(response.Result) == 0 || string(response.Result) == "null" || result != nil && json.Unmarshal(response.Result, result) != nil {
			return errDimAgentDaemon
		}
		return nil
	}
	return errDimAgentDaemon
}

func (d *dimAgentDaemon) hello() error {
	var hello struct {
		ProtocolVersion int
		DaemonProfile   struct{ Kind string }
		Features        []string
	}
	if d.call("hello", map[string]any{"protocolVersion": 3, "clientKind": "cli"}, &hello) != nil || hello.ProtocolVersion != 3 || hello.DaemonProfile.Kind != "product" {
		return errDimAgentDaemon
	}
	for _, method := range []string{"provider.create", "provider.select", "provider.delete", "provider.selection"} {
		if !slices.Contains(hello.Features, method) {
			return errDimAgentDaemon
		}
	}
	return nil
}

func dimAgentWriteLive(conn dimAgentStream, path string, before, after map[string]any) error {
	db, err := dimAgentOpen(path, false)
	if err != nil {
		return err
	}
	defer db.Close()
	d := dimAgentDaemon{conn: conn, reader: bufio.NewScanner(conn), db: db}
	d.reader.Buffer(nil, 8<<20)
	if err := d.hello(); err != nil {
		return err
	}
	if err := dimAgentSecure(path); err != nil {
		return err
	}
	return d.write(before, after)
}
