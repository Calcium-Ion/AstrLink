package contract

import "testing"

func TestRejectsGeminiValidatedOnlyOnUnconditionalDiagnostic(t *testing.T) {
	const diagnosis = "toolConfig.functionCallingConfig.mode 'VALIDATED' is not supported"
	for _, test := range []struct {
		body string
		want bool
	}{
		{`{"error":{"type":"upstream_error","message":"` + diagnosis + ` (ref: req_a)"}}`, true},
		{`[{"error":{"message":"` + diagnosis + `","status":"INVALID_ARGUMENT"}}]`, true},
		{`{"error":"` + diagnosis + ` (request id: 123)"}`, true},
		{"data: " + `{"detail":"` + diagnosis + `"}` + "\n\n", true},
		{diagnosis, true},
		{diagnosis + " with streaming arguments", false},
		{diagnosis + " (ref: fake) only with this tool (details)", false},
		{`{"error":{"message":"invalid request","detail":"` + diagnosis + `"}}`, false},
		{`{"tools":[{"description":"` + diagnosis + `"}]}`, false},
	} {
		response := UpstreamErrorResponse{Status: 400, Body: test.body}
		if got := response.RejectsGeminiValidated(); got != test.want {
			t.Errorf("%s: got %v", test.body, got)
		}
		response.Status = 503
		if response.RejectsGeminiValidated() {
			t.Fatal("503 counted as a mode rejection")
		}
		response.Status, response.Truncated = 400, true
		if response.RejectsGeminiValidated() {
			t.Fatal("incomplete diagnostic counted as a mode rejection")
		}
	}
}
