package ingress

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestGeminiValidatedReadsFinalReplayableBody(t *testing.T) {
	const strict = `{"toolConfig":{"functionCallingConfig":{"mode":"VALIDATED"}}}`
	const snake = `{"tool_config":{"function_calling_config":{"mode":"VALIDATED"}}}`
	for _, test := range []struct {
		body            string
		enveloped, want bool
	}{
		{strict, false, true}, {snake, false, true},
		{`{"toolconfig":{"functioncallingconfig":{"MODE":"VALIDATED"}}}`, false, false},
		{`{"request":` + strict + `}`, true, true},
		{`{"request":` + strict + `}`, false, false},
		{`{"toolConfig":{"functionCallingConfig":{"mode":"VALIDATED"}},"request":{}}`, true, false},
		{`{"toolConfig":{"functionCallingConfig":{"mode":"AUTO"}},"contents":[{"text":"VALIDATED"}]}`, false, false},
	} {
		req, err := http.NewRequest(http.MethodPost, "https://upstream.example", strings.NewReader(test.body))
		if err != nil {
			t.Fatal(err)
		}
		if got := outboundGeminiValidated(req, test.enveloped); got != test.want {
			t.Errorf("enveloped=%v, %s: got %v", test.enveloped, test.body, got)
		}
		sent, err := io.ReadAll(req.Body)
		req.Body.Close()
		if err != nil || string(sent) != test.body {
			t.Fatalf("inspection consumed the outbound body, err %v", err)
		}
	}
}
