package bridge

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
)

// Match the original desktop wire types, including integer nanoseconds,
// explicit nulls in RawMessage, and JS line/paragraph separator escaping.
var jsonOptions = jsonv2.JoinOptions(json.FormatDurationAsNano(true), jsontext.EscapeForJS(true))

func encode(v any) ([]byte, error) {
	return jsonv2.Marshal(v, jsonOptions)
}

func decode(raw []byte) (Envelope, error) {
	var msg Envelope
	err := jsonv2.Unmarshal(raw, &msg, jsonOptions, jsonv2.RejectUnknownMembers(true))
	if err != nil || msg.Version != ProtocolVersion || msg.Kind == "" || msg.Document == "" || len(msg.Document) > 128 || len(msg.ID) > 128 {
		return msg, errInvalidEnvelope
	}
	return msg, nil
}

// A frame cannot combine a handshake, method invocation and transfer control.
// Caller identity is never a field of a renderer message.
func validInbound(msg Envelope) bool {
	if msg.Value != nil || msg.Payload != nil || msg.Name != "" || msg.Code != "" || msg.Message != "" {
		return false
	}
	if msg.Kind != KindChunk && (msg.Count != 0 || msg.Size != 0 || msg.Data != "") {
		return false
	}
	if msg.Kind != KindChunk && msg.Kind != KindChunkAck && msg.Index != nil {
		return false
	}
	if msg.Kind == KindCancel {
		if msg.ID == "" && len(msg.IDs) == 0 || len(msg.IDs) > maxActiveCalls {
			return false
		}
		for _, id := range msg.IDs {
			if id == "" || len(id) > 128 {
				return false
			}
		}
	} else if msg.IDs != nil {
		return false
	}
	if msg.Kind == KindCall {
		return msg.Method != "" && msg.Args != nil
	}
	return msg.Method == "" && msg.Args == nil
}

var (
	// ErrUnauthorized lets a service reject a caller without exposing details.
	ErrUnauthorized    = errors.New("unauthorized")
	errInvalidEnvelope = errors.New("invalid desktop message")
	errInvalidArgs     = errors.New("invalid arguments")
	errTooLarge        = errors.New("desktop message too large")
	errBusy            = errors.New("too many outstanding desktop messages")
	errInternal        = errors.New("desktop command failed")
	errUnknownMethod   = errors.New("unknown desktop method")
)

func failure(id string, err error) Envelope {
	code := ErrCodeCommandFailed
	switch {
	case errors.Is(err, ErrUnauthorized):
		code = ErrCodeUnauthorized
	case errors.Is(err, errInvalidEnvelope):
		code = ErrCodeInvalidEnvelope
	case errors.Is(err, errInvalidArgs):
		code = ErrCodeInvalidArgs
	case errors.Is(err, errUnknownMethod):
		code = ErrCodeUnknownMethod
	case errors.Is(err, errTooLarge):
		code = ErrCodeTooLarge
	case errors.Is(err, errInternal):
		code = ErrCodeInternal
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		code = ErrCodeCanceled
	}
	return Envelope{Kind: KindError, ID: id, Code: code, Message: err.Error()}
}
