package ingress

import (
	"bytes"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/transport"
)

// upstreamErrorWireLimit bounds the encoded bytes kept for one upstream error.
// It leaves room to decode a compressed body into the record's own limit.
const upstreamErrorWireLimit = 64 * 1024

// upstreamErrorCapture keeps the body of an upstream HTTP error whatever the
// audit capture settings, so a failed record shows the provider's own words.
type upstreamErrorCapture struct {
	status          int
	contentType     string
	contentEncoding string
	wire            []byte
	truncated       bool
}

func newUpstreamErrorCapture(status int, contentType, contentEncoding string) *upstreamErrorCapture {
	return &upstreamErrorCapture{
		status:          status,
		contentType:     strings.TrimSpace(contentType),
		contentEncoding: strings.TrimSpace(contentEncoding),
	}
}

func (capture *upstreamErrorCapture) observe(chunk []byte) {
	if capture == nil || capture.truncated {
		return
	}
	room := upstreamErrorWireLimit - len(capture.wire)
	if len(chunk) > room {
		chunk = chunk[:room]
		capture.truncated = true
	}
	capture.wire = append(capture.wire, chunk...)
}

// response decodes the captured body into the verbatim text a record keeps.
func (capture *upstreamErrorCapture) response() contract.UpstreamErrorResponse {
	response := contract.UpstreamErrorResponse{
		Status:      capture.status,
		ContentType: contract.ClampRunes(capture.contentType, 256),
		Truncated:   capture.truncated,
	}
	body := capture.wire
	if capture.contentEncoding != "" && !strings.EqualFold(capture.contentEncoding, "identity") {
		decoded, err := transport.DecodeBody(body, capture.contentEncoding, upstreamErrorWireLimit*16)
		if err != nil {
			response.Body = fmt.Sprintf(
				"(%d bytes with Content-Encoding %q could not be decoded: %v)",
				len(body), capture.contentEncoding, err,
			)
			return response
		}
		body = decoded
	}
	if len(body) > contract.MaxUpstreamErrorBodyBytes {
		body = body[:contract.MaxUpstreamErrorBodyBytes]
		response.Truncated = true
	}
	// A cut can split a multi-byte character; bytes.ToValidUTF8 keeps the rest.
	response.Body = string(bytes.ToValidUTF8(body, []byte("�")))
	for len(response.Body) > contract.MaxUpstreamErrorBodyBytes {
		_, size := utf8.DecodeLastRuneInString(response.Body)
		response.Body = response.Body[:len(response.Body)-size]
	}
	return response
}

// upstreamHTTPErrorSummary describes an upstream HTTP error in the provider's
// own words: the message it gave and its response body, both unredacted.
func (session *recordSession) upstreamHTTPErrorSummary(status int) contract.ErrorSummary {
	summary := errorSummaryFromHTTPStatus(status)
	if session == nil || session.upstreamError == nil {
		return summary
	}
	upstream := session.upstreamError.response()
	summary.Upstream = &upstream
	if message := upstream.Message(); message != "" {
		summary.Message = contract.ClampRunes(message, 1024)
	}
	return summary
}
