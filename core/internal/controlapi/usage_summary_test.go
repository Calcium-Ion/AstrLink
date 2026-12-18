package controlapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/storage"
)

func TestUsageSummaryAPI(t *testing.T) {
	store, err := openControlTestStore(t, context.Background(), filepath.Join(t.TempDir(), "usage.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	handler, err := NewWithDependencies(contract.DefaultVersionResponse("0.1.0-test", "abc1234"), Dependencies{ServiceStore: store, RequestRecords: store, ControlToken: testControlToken})
	if err != nil {
		t.Fatal(err)
	}
	query := "?from=2026-09-18T15:00:00Z&to=2026-09-19T15:00:00Z&time_zone=Asia%2FTokyo&bucket=hour"
	response := accessTokenRequest(t, handler, http.MethodGet, UsageSummaryPath+query, "", "")
	var summary storage.UsageSummary
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &summary) != nil || summary.ByDay == nil || summary.ByModel == nil ||
		summary.ByHourModel == nil || summary.ByClient == nil || summary.ByRoute == nil {
		t.Fatalf("empty status=%d body=%s", response.Code, response.Body.String())
	}
	for _, valid := range []string{
		"?from=2025-09-20T00:00:00Z&to=2026-09-20T00:00:00Z&time_zone=UTC&bucket=day",
		"?from=2026-06-22T00:00:00Z&to=2026-09-20T00:00:00Z&time_zone=Asia%2FShanghai&bucket=day",
	} {
		response := accessTokenRequest(t, handler, http.MethodGet, UsageSummaryPath+valid, "", "")
		if response.Code != http.StatusOK {
			t.Fatalf("long range=%s status=%d body=%s", valid, response.Code, response.Body.String())
		}
	}
	unauthorized := httptest.NewRecorder()
	handler.ServeHTTP(unauthorized, httptest.NewRequest(http.MethodGet, UsageSummaryPath+query, nil))
	if unauthorized.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized=%d", unauthorized.Code)
	}
	for _, bad := range []string{"", query + "&limit=1", query + "&bucket=day", "?from=%ZZ", "?from=2026-09-19T00:00:00.001Z&to=2026-09-20T00:00:00Z&time_zone=UTC&bucket=day", "?from=2026-09-19T00:00:00Z&to=2026-09-18T00:00:00Z&time_zone=UTC&bucket=day", "?from=2025-01-01T00:00:00Z&to=2026-09-20T00:00:00Z&time_zone=UTC&bucket=day", "?from=2026-09-19T00:00:00Z&to=2026-09-20T00:00:00Z&time_zone=Missing&bucket=day"} {
		response := accessTokenRequest(t, handler, http.MethodGet, UsageSummaryPath+bad, "", "")
		if response.Code != http.StatusBadRequest {
			t.Fatalf("query=%s status=%d", bad, response.Code)
		}
	}
	response = accessTokenRequest(t, handler, http.MethodPost, UsageSummaryPath+query, "", "")
	if response.Code != http.StatusMethodNotAllowed {
		t.Fatalf("method=%d", response.Code)
	}

	// Populated records expose by_model[].performance including TTFT and latency.
	svc := contract.ServiceID("service_one")
	model := "claude-sonnet-4"
	ttft, latency, cacheRead := 250, 2000, 60
	if err := store.InsertRequestRecord(context.Background(), contract.RequestRecord{
		ID: "request_usage_model_perf", StartedAt: time.Date(2026, 9, 19, 1, 0, 0, 0, time.UTC),
		Status: contract.RequestStatusSucceeded, InputProtocol: contract.ProtocolOpenAIResponses,
		ServiceID: &svc, RequestedModel: &model,
		Streaming: true, FirstTokenMs: &ttft, LatencyMs: &latency,
		Usage: &contract.Usage{InputTokens: 100, OutputTokens: 80, TotalTokens: 180, CacheReadTokens: &cacheRead},
	}); err != nil {
		t.Fatal(err)
	}
	response = accessTokenRequest(t, handler, http.MethodGet, UsageSummaryPath+query, "", "")
	var populated storage.UsageSummary
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &populated) != nil ||
		len(populated.ByModel) != 1 || populated.ByModel[0].Performance == nil {
		t.Fatalf("populated usage summary status=%d body=%s", response.Code, response.Body.String())
	}
	perf := populated.ByModel[0].Performance
	if perf.CacheHitRate == nil || *perf.CacheHitRate != 0.6 ||
		perf.OutputTokensPerSecond == nil || *perf.OutputTokensPerSecond != 40 ||
		perf.AverageTTFTMs == nil || *perf.AverageTTFTMs != 250 ||
		perf.AverageLatencyMs == nil || *perf.AverageLatencyMs != 2000 ||
		perf.CacheSamples != 1 || perf.SpeedSamples != 1 || perf.TTFTSamples != 1 || perf.LatencySamples != 1 {
		t.Fatalf("unexpected by_model[0].performance=%+v", perf)
	}
}
