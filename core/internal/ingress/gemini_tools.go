package ingress

import (
	"io"
	"net/http"
	"strings"

	"github.com/MoeForge/moego/ojson"
)

func geminiToolConfigValidated(config ojson.Result) bool {
	return config.Get("functionCallingConfig.mode").Str == "VALIDATED" || config.Get("function_calling_config.mode").Str == "VALIDATED"
}

// outboundGeminiValidated inspects the body after upstream adapters and plugins.
// Single-use bodies carry the result of parsing those same bytes at ingress.
func outboundGeminiValidated(request *http.Request, enveloped bool) bool {
	if encoding := request.Header.Get("Content-Encoding"); encoding != "" && !strings.EqualFold(encoding, "identity") {
		return false
	}
	for body := request.Body; body != nil && !enveloped; {
		switch wrapped := body.(type) {
		case *captureTee:
			body = wrapped.ReadCloser
		case *metadataPermitBody:
			body = wrapped.ReadCloser
		case *replayReadCloser:
			return wrapped.geminiValidated
		default:
			body = nil
		}
	}
	if request.GetBody == nil {
		return false
	}
	replay, err := request.GetBody()
	if err != nil {
		return false
	}
	defer replay.Close()
	raw, err := io.ReadAll(replay)
	if err != nil || !ojson.ValidBytes(raw) {
		return false
	}
	body := ojson.ParseBytes(raw)
	if enveloped {
		body = body.Get("request")
	}
	return geminiToolConfigValidated(body.Get("toolConfig")) || geminiToolConfigValidated(body.Get("tool_config"))
}
