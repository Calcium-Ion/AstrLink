package connect

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
	"unicode/utf8"
)

const (
	MaxBoxBytes     = 2 << 20
	MaxControlFrame = 64 << 10
	MaxSyncFrame    = 256 << 10
	MaxJSONDepth    = 16
)

// ReadFrame bounds the uncompressed payload before allocating it. The caller
// selects the channel limit, never a length supplied by the peer.
func ReadFrame(r io.Reader, limit int) ([]byte, error) {
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(header[:])
	if (limit != MaxControlFrame && limit != MaxSyncFrame) || n == 0 || n > uint32(limit) {
		return nil, InvalidFrame
	}
	p := make([]byte, n)
	if _, err := io.ReadFull(r, p); err != nil {
		clear(p)
		return nil, err
	}
	return p, nil
}

func WriteFrame(w io.Writer, limit int, p []byte) error {
	if (limit != MaxControlFrame && limit != MaxSyncFrame) || len(p) == 0 || len(p) > limit {
		return InvalidFrame
	}
	frame := make([]byte, 4+len(p))
	defer clear(frame)
	binary.BigEndian.PutUint32(frame, uint32(len(p)))
	copy(frame[4:], p)
	n, err := w.Write(frame)
	if err == nil && n != len(frame) {
		return io.ErrShortWrite
	}
	return err
}

// CanonicalJSON uses declaration order for structs and sorted string keys
// for maps. Signed protocol objects contain no floating point values.
func CanonicalJSON(value any) ([]byte, error) {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if err := e.Encode(value); err != nil {
		clear(b.Bytes())
		return nil, InvalidFrame
	}
	return bytes.TrimSuffix(b.Bytes(), []byte{'\n'}), nil
}

func WriteJSON(w io.Writer, limit int, value any) error {
	data, err := CanonicalJSON(value)
	defer clear(data)
	if err != nil {
		return InvalidFrame
	}
	return WriteFrame(w, limit, data)
}

func ReadJSON(r io.Reader, limit int, dst any) error {
	data, err := ReadFrame(r, limit)
	defer clear(data)
	if err != nil {
		return err
	}
	return DecodeStrict(data, dst)
}

func ReadMessage(r io.Reader) (Message, error) {
	data, err := ReadFrame(r, MaxSyncFrame)
	defer clear(data)
	if err != nil {
		return Message{}, err
	}
	var msg Message
	if err := DecodeStrict(data, &msg); err != nil {
		return Message{}, err
	}
	if err := msg.Validate(len(data)); err != nil {
		clear(msg.Body)
		return Message{}, err
	}
	return msg, nil
}

func WriteMessage(w io.Writer, msg Message) error {
	data, err := CanonicalJSON(msg)
	defer clear(data)
	if err != nil {
		return InvalidFrame
	}
	if err := msg.Validate(len(data)); err != nil {
		return err
	}
	// RawMessage can itself contain duplicate keys or excessive nesting.
	var check Message
	if err := DecodeStrict(data, &check); err != nil {
		return err
	}
	clear(check.Body)
	return WriteFrame(w, MaxSyncFrame, data)
}

// DecodeStrict accepts exactly one object. A token pass also checks nested
// RawMessages, before encoding/json can merge duplicate members. Never send
// decoder diagnostics (which may quote peer data) to callers.
func DecodeStrict(data []byte, dst any) error {
	return decodeStrict(data, dst, MaxSyncFrame)
}

// DecodeBoxStrict applies the larger relay storage limit only to a mailbox
// object. It never changes the stream framing limit.
func DecodeBoxStrict(data []byte, dst any) error { return decodeStrict(data, dst, MaxBoxBytes) }

func decodeStrict(data []byte, dst any, limit int) error {
	if len(data) > limit || !utf8.Valid(data) {
		return InvalidFrame
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	start, err := d.Token()
	if err != nil || start != json.Delim('{') || !validContainer(d, '{', 1) {
		return InvalidFrame
	}
	if _, err := d.Token(); err != io.EOF {
		return InvalidFrame
	}
	d = json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(dst); err != nil {
		switch v := dst.(type) {
		case *Message:
			clear(v.Body)
		case *InputAnswerBody:
			v.Manual.Clear()
		case *InputManual:
			v.Clear()
		}
		return InvalidFrame
	}
	return nil
}

func validContainer(d *json.Decoder, start json.Delim, depth int) bool {
	if depth > MaxJSONDepth {
		return false
	}
	seen := make(map[string]struct{})
	for d.More() {
		if start == '{' {
			t, err := d.Token()
			key, ok := t.(string)
			if err != nil || !ok || key == "" {
				return false
			}
			// v1 uses lowercase ASCII field names. Reject case-folded aliases
			// that encoding/json would otherwise match to the same field.
			for _, c := range key {
				if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
					return false
				}
			}
			if _, dup := seen[key]; dup {
				return false
			}
			seen[key] = struct{}{}
		}
		t, err := d.Token()
		if err != nil {
			return false
		}
		if delim, ok := t.(json.Delim); ok && !validContainer(d, delim, depth+1) {
			return false
		}
	}
	_, err := d.Token()
	return err == nil
}
