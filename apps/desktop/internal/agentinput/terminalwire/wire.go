// Package terminalwire connects the bundled terminal host to its native
// reviewer. This protocol must only start AFTER kernel peer verification.
// A normal HTTP client can never upgrade this connection.
package terminalwire

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"

	"github.com/QuantumNous/astrlink/desktop/internal/agentinput"
)

const Protocol = "astrlink-terminal/1"
const Path = "/v2/terminal"

type Ready struct {
	Path     string
	Identity string
	BootID   string
}
type Event struct {
	Review         bool
	Step           int
	Delivered      bool
	ExitCode       int
	Overflow       bool
	Stdout, Stderr []byte
	Error          string
}

// Only Reply may reach the agent. Raw events and user answers stay on the
// dedicated local channel. Neither client nor broker logs protocol errors.
type Reply struct {
	Filled   int    `json:"filled,omitempty"`
	Input    string `json:"input,omitempty"`
	Error    string `json:"error,omitempty"`
	ExitCode int    `json:"exit_code"`
	Output   string `json:"output,omitempty"`
	Stdout   string `json:"stdout,omitempty"`
	Stderr   string `json:"stderr,omitempty"`
}

// Status deliberately accepts no output buffers. Only the desktop can add
// filtered output to this result while its private channel is still live.
func Status(exitCode int, delivered bool, step, prompts int) Reply {
	reply := Reply{ExitCode: exitCode, Input: "not_requested"}
	if delivered && step > 0 {
		reply.Input = "filled"
		if prompts > 1 {
			reply.Filled = step
			if step < prompts {
				reply.Input = "partial"
			}
		}
	}
	return reply
}

var ErrLink = errors.New("terminal_unavailable")

func write(w io.Writer, data []byte) error {
	if len(data) > 256<<10 || binary.Write(w, binary.BigEndian, uint32(len(data))) != nil {
		return ErrLink
	}
	if _, err := w.Write(data); err != nil {
		return ErrLink
	}
	return nil
}

func read(r io.Reader, max uint32) ([]byte, error) {
	var n uint32
	if binary.Read(r, binary.BigEndian, &n) != nil || n > max {
		return nil, ErrLink
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		clear(b)
		return nil, ErrLink
	}
	return b, nil
}

func Send(w io.Writer, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return ErrLink
	}
	defer clear(data)
	return write(w, data)
}
func Receive(r io.Reader, v any) error {
	b, err := read(r, 256<<10)
	if err != nil {
		return err
	}
	defer clear(b)
	if json.Unmarshal(b, v) != nil {
		return ErrLink
	}
	return nil
}

// Bindings have no JSON representation. Read exactly one length-bounded
// frame per reviewed field. Zero fields denotes denial.
func Bind(w io.Writer, values [][]byte, output bool) error {
	flags := byte(0)
	if output {
		flags = 1
	}
	if _, err := w.Write([]byte{byte(len(values)), flags}); err != nil {
		return ErrLink
	}
	for _, v := range values {
		if err := write(w, v); err != nil {
			return err
		}
	}
	return nil
}
func Take(r io.Reader, req *agentinput.Request) ([][]byte, bool, error) {
	var header [2]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return nil, false, ErrLink
	}
	if header[0] == 0 {
		return nil, false, errors.New("denied")
	}
	if int(header[0]) != len(req.Fields) || header[1] > 1 {
		return nil, false, ErrLink
	}
	values := make([][]byte, len(req.Fields))
	for i := range values {
		value, err := read(r, 8192)
		if err != nil || !req.Accepts(i, string(value)) {
			clear(value)
			agentinput.ClearValues(values)
			return nil, false, ErrLink
		}
		values[i] = value
	}
	return values, header[1] == 1, nil
}
