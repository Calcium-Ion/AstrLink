package controlapi

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/storage"
)

func TestModelStatsAPI(t *testing.T) {
	store, err := openControlTestStore(t, context.Background(), filepath.Join(t.TempDir(), "model-stats.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	handler, err := NewWithDependencies(contract.DefaultVersionResponse("0.1.0-test", "abc1234"), Dependencies{
		ServiceStore:   store,
		RequestRecords: store,
		ControlToken:   testControlToken,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Empty window returns 200 with zeroed totals, empty arrays, and null performance.
	query := "?model=claude-sonnet-4&from=2026-09-18T15:00:00Z&to=2026-09-19T15:00:00Z&time_zone=Asia%2FTokyo&bucket=hour"
	response := accessTokenRequest(t, handler, http.MethodGet, ModelStatsPath+query, "", "")
	var empty storage.ModelStats
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &empty) != nil ||
		empty.Model != "claude-sonnet-4" || empty.ScannedRecords != 0 ||
		empty.ByDay == nil || empty.ByHour == nil || empty.ByService == nil || empty.ByClient == nil ||
		empty.Performance.AverageTTFTMs != nil || empty.Performance.AverageLatencyMs != nil {
		t.Fatalf("empty status=%d body=%s", response.Code, response.Body.String())
	}

	// Insert a record and verify populated response + observer role access.
	svc := contract.ServiceID("service_one")
	model := "openai/gpt-5.2"
	client := contract.ClientCodex
	latency, ttft, cacheRead := 2000, 300, 40
	if err := store.InsertRequestRecord(context.Background(), contract.RequestRecord{
		ID: "request_model_api", StartedAt: time.Date(2026, 9, 19, 1, 0, 0, 0, time.UTC),
		Status: contract.RequestStatusSucceeded, InputProtocol: contract.ProtocolOpenAIResponses,
		ServiceID: &svc, RequestedModel: &model, ClientType: client,
		Streaming: true, FirstTokenMs: &ttft, LatencyMs: &latency,
		Usage: &contract.Usage{InputTokens: 100, OutputTokens: 120, TotalTokens: 220, CacheReadTokens: &cacheRead},
	}); err != nil {
		t.Fatal(err)
	}
	populatedQuery := "?model=" + url.QueryEscape(model) + "&from=2026-09-18T15:00:00Z&to=2026-09-19T15:00:00Z&time_zone=Asia%2FTokyo&bucket=hour"
	response = accessTokenRequest(t, handler, http.MethodGet, ModelStatsPath+populatedQuery, "", "")
	var got storage.ModelStats
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &got) != nil {
		t.Fatalf("populated status=%d body=%s", response.Code, response.Body.String())
	}
	if got.Model != model || got.Totals.Requests != 1 || got.Totals.TotalTokens != 220 ||
		got.Performance.AverageTTFTMs == nil || *got.Performance.AverageTTFTMs != 300 ||
		got.Performance.AverageLatencyMs == nil || *got.Performance.AverageLatencyMs != 2000 ||
		got.Performance.CacheHitRate == nil || math.Abs(*got.Performance.CacheHitRate-0.4) > 1e-9 ||
		got.Performance.OutputTokensPerSecond == nil || math.Abs(*got.Performance.OutputTokensPerSecond-60.0) > 1e-9 ||
		len(got.ByDay) != 1 || len(got.ByHour) != 1 || len(got.ByService) != 1 || len(got.ByClient) != 1 {
		t.Fatalf("unexpected populated stats=%+v body=%s", got, response.Body.String())
	}

	// Observer socket access is allowed.
	viaSocket := httptest.NewRequest(http.MethodGet, ModelStatsPath+populatedQuery, nil)
	viaSocket = viaSocket.WithContext(ContextWithLocalSocketAuth(viaSocket.Context()))
	observerResp := httptest.NewRecorder()
	handler.ServeHTTP(observerResp, viaSocket)
	if observerResp.Code != http.StatusOK {
		t.Fatalf("observer socket status=%d body=%s", observerResp.Code, observerResp.Body.String())
	}

	// Unauthorized returns 401.
	unauthorized := httptest.NewRecorder()
	handler.ServeHTTP(unauthorized, httptest.NewRequest(http.MethodGet, ModelStatsPath+query, nil))
	if unauthorized.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized=%d", unauthorized.Code)
	}

	// Invalid queries return 400.
	baseRange := "&from=2026-09-19T00:00:00Z&to=2026-09-20T00:00:00Z&time_zone=UTC&bucket=day"
	for _, bad := range []string{
		"",
		"?from=2026-09-19T00:00:00Z&to=2026-09-20T00:00:00Z&time_zone=UTC&bucket=day",
		query + "&limit=1",
		query + "&model=other",
		query + "&bucket=day",
		"?model=%ZZ" + baseRange,
		"?model=" + baseRange,
		"?model=%20%20" + baseRange,
		"?model=%20gpt-5%20" + baseRange,
		"?model=gpt-5%0A" + baseRange,
		"?model=" + strings.Repeat("m", 1025) + baseRange,
		"?model=gpt-5&from=2026-09-19T00:00:00.001Z&to=2026-09-20T00:00:00Z&time_zone=UTC&bucket=day",
		"?model=gpt-5&from=2026-09-19T00:00:00Z&to=2026-09-18T00:00:00Z&time_zone=UTC&bucket=day",
		"?model=gpt-5&from=2025-01-01T00:00:00Z&to=2026-09-20T00:00:00Z&time_zone=UTC&bucket=day",
		"?model=gpt-5&from=2026-09-19T00:00:00Z&to=2026-09-20T00:00:00Z&time_zone=Local&bucket=day",
		"?model=gpt-5&from=2026-09-19T00:00:00Z&to=2026-09-20T00:00:00Z&time_zone=Missing&bucket=day",
		"?model=gpt-5&from=2026-09-19T00:00:00Z&to=2026-09-20T00:00:00Z&time_zone=UTC&bucket=week",
	} {
		response := accessTokenRequest(t, handler, http.MethodGet, ModelStatsPath+bad, "", "")
		if response.Code != http.StatusBadRequest {
			t.Fatalf("query=%s status=%d body=%s", bad, response.Code, response.Body.String())
		}
	}

	// Non-GET returns 405.
	response = accessTokenRequest(t, handler, http.MethodPost, ModelStatsPath+query, "", "")
	if response.Code != http.StatusMethodNotAllowed {
		t.Fatalf("method=%d", response.Code)
	}
}
