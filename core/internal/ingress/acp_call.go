package ingress

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/jsonedit"
)

type acpHeadersKey struct{}
type acpHeaders struct{ id, proof string }

// Codex sends the same credentials in the HTTP header and the JSON body.
// Conflicting or partial pairs must not authorize either call.
func withACPCall(req *http.Request, tag acpHeaders) *http.Request {
	ctx := req.Context()
	if previous, ok := ctx.Value(acpHeadersKey{}).(acpHeaders); ok && previous != tag ||
		len(tag.id) != 48 || len(tag.proof) != 48 {
		tag = acpHeaders{}
	}
	return req.WithContext(context.WithValue(ctx, acpHeadersKey{}, tag))
}

// Consume before plugins, HTTP capture and proxying, even for malformed
// values. A WebSocket inherits static headers, never Codex turn metadata.
func consumeACPHeaders(req *http.Request) *http.Request {
	var ids, proofs []string
	for name, values := range req.Header {
		switch {
		case strings.EqualFold(name, contract.ACPCallIDHeader):
			ids = append(ids, values...)
		case strings.EqualFold(name, contract.ACPCallProofHeader):
			proofs = append(proofs, values...)
		case strings.EqualFold(name, codexTurnMetadataHeader):
			for i, value := range values {
				if clean, tag, found := stripACPMetadata(value); found {
					values[i] = clean
					if !isResponsesWebSocket(req) {
						req = withACPCall(req, tag)
					}
				}
			}
			continue
		default:
			continue
		}
		delete(req.Header, name)
	}
	if len(ids) == 1 && len(proofs) == 1 {
		return withACPCall(req, acpHeaders{ids[0], proofs[0]})
	}
	if len(ids)+len(proofs) != 0 {
		return withACPCall(req, acpHeaders{})
	}
	return req
}

const acpMetadataPrefix = "X-AstrLink-ACP-Call-"

// responsesapiClientMetadata is flattened into a JSON-encoded string.
// Remove only the two reserved properties, keeping unrelated metadata.
func stripACPMetadata(value string) (string, acpHeaders, bool) {
	if !strings.Contains(value, acpMetadataPrefix) {
		return value, acpHeaders{}, false
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(value), &fields) != nil {
		return value, acpHeaders{}, false
	}
	id, proof := fields[contract.ACPCallIDHeader], fields[contract.ACPCallProofHeader]
	if id == nil && proof == nil {
		return value, acpHeaders{}, false
	}
	var tag acpHeaders
	_ = json.Unmarshal(id, &tag.id)
	_ = json.Unmarshal(proof, &tag.proof)
	delete(fields, contract.ACPCallIDHeader)
	delete(fields, contract.ACPCallProofHeader)
	clean, _ := json.Marshal(fields)
	return string(clean), tag, true
}

// Called once per decoded Responses request, including each response.create
// on a reused socket. Clean the replay source before inspection or retries.
func consumeACPBody(req *http.Request, raw []byte, fields map[string]json.RawMessage) ([]byte, error) {
	const key = "x-codex-turn-metadata"
	client := fields["client_metadata"]
	if !bytes.Contains(client, []byte(acpMetadataPrefix)) {
		return raw, nil
	}
	clean, tag, found := stripACPMetadata(ojson.GetBytes(client, key).Str)
	if !found {
		return raw, nil
	}
	client, err := jsonedit.Set(client, key, clean)
	if err != nil {
		return nil, errInvalidMetadata
	}
	raw, err = jsonedit.SetRaw(raw, "client_metadata", client)
	if err != nil {
		return nil, errInvalidMetadata
	}
	fields["client_metadata"] = client
	*req = *withACPCall(req, tag)
	replaceRecoveryRequestBody(req, raw)
	return raw, nil
}
