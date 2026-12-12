package controlapi

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/astrlink/core/contract"
)

func TestDesktopACPRelayRequiresOperator(t *testing.T) {
	h, err := newHandler(contract.DefaultVersionResponse("test", "test"), Dependencies{
		ControlToken: testControlToken, ObserverToken: testObserverToken,
		ACPRelay: func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) },
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		for _, tc := range []struct {
			token string
			want  int
		}{{"", 401}, {testObserverToken, 403}, {testControlToken, 204}} {
			req := httptest.NewRequest(method, "/control/v1/acp-relay", nil)
			if tc.token != "" {
				req.Header.Set("Authorization", "Bearer "+tc.token)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("%s: got %d, want %d", method, rec.Code, tc.want)
			}
		}
	}
}
