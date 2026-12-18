package sqlite

import (
	"database/sql"
	"math"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/storage"
)

func TestServicePerformanceUsesEligibleWeightedSamples(t *testing.T) {
	store := openTestStore(t, filepath.Join(t.TempDir(), "performance.db"))
	defer store.Close()
	from := time.Date(2026, 9, 25, 0, 0, 0, 0, time.UTC)
	service := contract.ServiceID("service_one")
	tokens, err := store.ListAccessTokens(t.Context())
	if err != nil || len(tokens) == 0 {
		t.Fatalf("tokens=%v err=%v", tokens, err)
	}
	base := contract.RequestRecord{ID: "request_base", StartedAt: from, Status: contract.RequestStatusSucceeded,
		InputProtocol: contract.ProtocolOpenAIResponses, ServiceID: &service, Streaming: true, LocalAccessTokenID: &tokens[0].ID,
		LatencyMs: ptrInt(2000), FirstTokenMs: ptrInt(500),
		Usage: &contract.Usage{InputTokens: 100, CacheReadTokens: ptrInt(80), OutputTokens: 150, TotalTokens: 250}}
	insert := func(id string, mutate func(*contract.RequestRecord)) {
		t.Helper()
		record := base
		record.ID = contract.RequestID("request_" + id)
		usage := *base.Usage
		record.Usage = &usage
		if mutate != nil {
			mutate(&record)
		}
		if err := store.InsertRequestRecord(t.Context(), record); err != nil {
			t.Fatal(err)
		}
	}
	insert("first", nil)
	insert("second", func(r *contract.RequestRecord) {
		r.Usage = &contract.Usage{InputTokens: 900, CacheReadTokens: ptrInt(180), OutputTokens: 90, TotalTokens: 990}
		r.LatencyMs, r.FirstTokenMs = ptrInt(4000), ptrInt(1000)
	})
	insert("burst", func(r *contract.RequestRecord) {
		r.Usage = &contract.Usage{OutputTokens: 5, TotalTokens: 5}
		r.LatencyMs, r.FirstTokenMs = ptrInt(1000), ptrInt(999)
	})
	insert("failed", func(r *contract.RequestRecord) { r.Status = contract.RequestStatusFailed })
	insert("http_error", func(r *contract.RequestRecord) { r.HTTPStatus = ptrInt(500) })
	insert("pending", func(r *contract.RequestRecord) { r.Status = contract.RequestStatusPending })
	insert("child", func(r *contract.RequestRecord) {
		id := contract.RequestID("request_first")
		r.ParentRequestID, r.AttemptIndex = &id, 1
	})
	insert("discovery", func(r *contract.RequestRecord) { r.InputProtocol = contract.ProtocolOpenAIModels })
	insert("before", func(r *contract.RequestRecord) { r.StartedAt = from.Add(-time.Nanosecond) })
	insert("after", func(r *contract.RequestRecord) { r.StartedAt = from.AddDate(0, 0, 1) })
	insert("incomplete", func(r *contract.RequestRecord) { r.Usage.BillingIncomplete = true })
	insert("no_usage", func(r *contract.RequestRecord) { r.Usage = nil })
	// Missing cache reporting must not dilute the cache rate, and zero output must
	// not dilute TPS. Explicit zero cache reads are still a sample. TPS divides
	// by whole call duration, so calls without first-token timing still count.
	insert("no_timing", func(r *contract.RequestRecord) { r.FirstTokenMs = nil; r.Usage.CacheReadTokens = nil })
	insert("non_streaming", func(r *contract.RequestRecord) {
		r.Streaming = false
		r.FirstTokenMs = nil
		r.Usage.CacheReadTokens = nil
	})
	insert("no_output", func(r *contract.RequestRecord) { r.Usage.OutputTokens = 0; r.Usage.CacheReadTokens = nil })
	insert("zero_cache", func(r *contract.RequestRecord) {
		id := contract.ServiceID("service_two")
		r.ServiceID = &id
		r.Usage.CacheReadTokens, r.FirstTokenMs = ptrInt(0), nil
	})
	insert("unknown", func(r *contract.RequestRecord) {
		id := contract.ServiceID("service_unknown")
		r.ServiceID = &id
		r.Usage.CacheReadTokens, r.FirstTokenMs = nil, nil
	})
	insert("only_failure", func(r *contract.RequestRecord) {
		id := contract.ServiceID("service_failed")
		r.ServiceID = &id
		r.Status = contract.RequestStatusFailed
	})
	summary, err := store.GetUsageSummary(t.Context(), storage.UsageSummaryOptions{From: from, To: from.AddDate(0, 0, 1), TimeZone: "UTC", Bucket: "day"})
	if err != nil {
		t.Fatal(err)
	}
	if len(summary.ByToken) != 1 {
		t.Fatalf("token groups=%+v", summary.ByToken)
	}
	if summary.Totals.CacheSampleInputTokens != 1100 || summary.Totals.CacheSampleReadTokens != 260 || summary.Totals.CacheReadTokens <= 260 {
		t.Fatalf("overview cache samples and raw usage = %+v", summary.Totals)
	}
	tokenStats := summary.ByToken[0].Performance
	if tokenStats == nil || tokenStats.CacheSamples != 3 || tokenStats.SpeedSamples != 7 ||
		tokenStats.TTFTSamples != 6 || tokenStats.LatencySamples != 10 ||
		tokenStats.CacheHitRate == nil || math.Abs(*tokenStats.CacheHitRate-260.0/1100) > 1e-9 ||
		tokenStats.OutputTokensPerSecond == nil || math.Abs(*tokenStats.OutputTokensPerSecond-845.0/15) > 1e-9 ||
		tokenStats.AverageTTFTMs == nil || math.Abs(*tokenStats.AverageTTFTMs-3999.0/6) > 1e-9 ||
		tokenStats.AverageLatencyMs == nil || math.Abs(*tokenStats.AverageLatencyMs-2100.0) > 1e-9 {
		t.Fatalf("token performance across providers=%+v", tokenStats)
	}
	groups := map[string]*storage.ServicePerformance{}
	for _, group := range summary.ByService {
		groups[*group.ID] = group.Performance
	}
	stats := groups[string(service)]
	if stats == nil || stats.CacheSamples != 2 || stats.SpeedSamples != 5 ||
		stats.TTFTSamples != 6 || stats.LatencySamples != 8 ||
		stats.CacheHitRate == nil || math.Abs(*stats.CacheHitRate-0.26) > 1e-9 ||
		stats.OutputTokensPerSecond == nil || math.Abs(*stats.OutputTokensPerSecond-545.0/11) > 1e-9 ||
		stats.AverageTTFTMs == nil || math.Abs(*stats.AverageTTFTMs-3999.0/6) > 1e-9 ||
		stats.AverageLatencyMs == nil || math.Abs(*stats.AverageLatencyMs-2125.0) > 1e-9 {
		t.Fatalf("unexpected weighted performance: %+v", stats)
	}
	zero := groups["service_two"]
	if zero.CacheHitRate == nil || *zero.CacheHitRate != 0 || zero.CacheSamples != 1 ||
		zero.OutputTokensPerSecond == nil || *zero.OutputTokensPerSecond != 75 ||
		zero.AverageTTFTMs != nil || zero.TTFTSamples != 0 ||
		zero.AverageLatencyMs == nil || *zero.AverageLatencyMs != 2000 || zero.LatencySamples != 1 {
		t.Fatalf("explicit zero lost: %+v", zero)
	}
	if s := groups["service_unknown"]; s == nil || s.CacheHitRate != nil || s.CacheSamples != 0 || s.SpeedSamples != 1 ||
		s.AverageTTFTMs != nil || s.TTFTSamples != 0 || s.AverageLatencyMs == nil || *s.AverageLatencyMs != 2000 || s.LatencySamples != 1 {
		t.Fatalf("unknown cache sample invented: %+v", s)
	}
	if s := groups["service_failed"]; s == nil || s.CacheHitRate != nil || s.OutputTokensPerSecond != nil ||
		s.AverageTTFTMs != nil || s.AverageLatencyMs != nil ||
		s.CacheSamples != 0 || s.SpeedSamples != 0 || s.TTFTSamples != 0 || s.LatencySamples != 0 {
		t.Fatalf("failed sample invented: %+v", s)
	}
}

func TestUsageSummaryByModelPerformanceAndTimingMetrics(t *testing.T) {
	store := openTestStore(t, filepath.Join(t.TempDir(), "model-performance.db"))
	defer store.Close()
	from := time.Date(2026, 9, 26, 0, 0, 0, 0, time.UTC)
	svc := contract.ServiceID("service_model")
	records := []contract.RequestRecord{
		// Streaming with zero TTFT (valid sample) and padded model name.
		{
			ID: "request_zero_ttft", StartedAt: from, Status: contract.RequestStatusSucceeded,
			InputProtocol: contract.ProtocolOpenAIResponses, ServiceID: &svc,
			RequestedModel: ptrString("  claude-sonnet-4  "), Streaming: true,
			FirstTokenMs: ptrInt(0), LatencyMs: ptrInt(1000),
			Usage: &contract.Usage{InputTokens: 100, CacheReadTokens: ptrInt(50), OutputTokens: 100, TotalTokens: 200},
		},
		// Redirected to claude-sonnet-4, non-streaming (first_token_ms ignored for TTFT).
		{
			ID: "request_redirected_nonstream", StartedAt: from.Add(time.Minute), Status: contract.RequestStatusSucceeded,
			InputProtocol: contract.ProtocolOpenAIResponses, ServiceID: &svc,
			RequestedModel: ptrString("alias-model"),
			ModelRedirect:  &contract.RequestModelRedirect{From: "alias-model", To: "claude-sonnet-4"},
			Streaming:      false, LatencyMs: ptrInt(3000),
			Usage: &contract.Usage{InputTokens: 100, CacheReadTokens: ptrInt(100), OutputTokens: 300, TotalTokens: 400},
		},
		// Recovery upstream_model overrides redirect; BillingIncomplete counts TTFT & latency only.
		{
			ID: "request_recovery_incomplete", StartedAt: from.Add(2 * time.Minute), Status: contract.RequestStatusSucceeded,
			InputProtocol: contract.ProtocolOpenAIResponses, ServiceID: &svc,
			RequestedModel: ptrString("alias-model"),
			ModelRedirect:  &contract.RequestModelRedirect{From: "alias-model", To: "claude-sonnet-4"},
			Recovery:       &contract.RequestRecovery{UpstreamModel: "claude-opus-4"},
			Streaming:      true, FirstTokenMs: ptrInt(400), LatencyMs: ptrInt(2500),
			Usage: &contract.Usage{InputTokens: 100, CacheReadTokens: ptrInt(90), OutputTokens: 50, TotalTokens: 150, BillingIncomplete: true},
		},
		// Failed-only model gets zeroed performance.
		{
			ID: "request_failed_model", StartedAt: from.Add(3 * time.Minute), Status: contract.RequestStatusFailed,
			InputProtocol: contract.ProtocolOpenAIResponses, ServiceID: &svc,
			RequestedModel: ptrString("failed-only"), Streaming: true,
			FirstTokenMs: ptrInt(100), LatencyMs: ptrInt(500),
		},
		// Null model gets zeroed performance (matching null service bucket).
		{
			ID: "request_null_model", StartedAt: from.Add(4 * time.Minute), Status: contract.RequestStatusSucceeded,
			InputProtocol: contract.ProtocolOpenAIResponses, ServiceID: &svc,
			Streaming: true, FirstTokenMs: ptrInt(120), LatencyMs: ptrInt(800),
			Usage: &contract.Usage{InputTokens: 50, CacheReadTokens: ptrInt(25), OutputTokens: 40, TotalTokens: 90},
		},
	}
	for _, record := range records {
		if err := store.InsertRequestRecord(t.Context(), record); err != nil {
			t.Fatal(err)
		}
	}
	summary, err := store.GetUsageSummary(t.Context(), storage.UsageSummaryOptions{
		From: from, To: from.AddDate(0, 0, 1), TimeZone: "UTC", Bucket: "day",
	})
	if err != nil {
		t.Fatal(err)
	}
	byModel := map[string]*storage.ServicePerformance{}
	for _, group := range summary.ByModel {
		key := ""
		if group.ID != nil {
			key = *group.ID
		}
		byModel[key] = group.Performance
	}
	sonnet := byModel["claude-sonnet-4"]
	if sonnet == nil || sonnet.CacheSamples != 2 || sonnet.SpeedSamples != 2 ||
		sonnet.TTFTSamples != 1 || sonnet.LatencySamples != 2 ||
		sonnet.CacheHitRate == nil || math.Abs(*sonnet.CacheHitRate-0.75) > 1e-9 ||
		sonnet.OutputTokensPerSecond == nil || math.Abs(*sonnet.OutputTokensPerSecond-100.0) > 1e-9 ||
		sonnet.AverageTTFTMs == nil || *sonnet.AverageTTFTMs != 0 ||
		sonnet.AverageLatencyMs == nil || math.Abs(*sonnet.AverageLatencyMs-2000.0) > 1e-9 {
		t.Fatalf("claude-sonnet-4 performance = %+v", sonnet)
	}
	opus := byModel["claude-opus-4"]
	if opus == nil || opus.CacheSamples != 0 || opus.SpeedSamples != 0 ||
		opus.CacheHitRate != nil || opus.OutputTokensPerSecond != nil ||
		opus.TTFTSamples != 1 || opus.AverageTTFTMs == nil || *opus.AverageTTFTMs != 400 ||
		opus.LatencySamples != 1 || opus.AverageLatencyMs == nil || *opus.AverageLatencyMs != 2500 {
		t.Fatalf("claude-opus-4 performance = %+v", opus)
	}
	for _, key := range []string{"failed-only", ""} {
		got := byModel[key]
		if got == nil || got.CacheHitRate != nil || got.OutputTokensPerSecond != nil ||
			got.AverageTTFTMs != nil || got.AverageLatencyMs != nil ||
			got.CacheSamples != 0 || got.SpeedSamples != 0 || got.TTFTSamples != 0 || got.LatencySamples != 0 {
			t.Fatalf("model %q performance = %+v", key, got)
		}
	}

	// Defensive guard: observe ignores first_token_ms when streaming is false.
	var nonStreaming servicePerformance
	nonStreaming.observe(contract.Usage{OutputTokens: 10}, false, sql.NullInt64{Int64: 123, Valid: true}, sql.NullInt64{Int64: 1000, Valid: true})
	if got := nonStreaming.summary(); got.TTFTSamples != 0 || got.AverageTTFTMs != nil || got.LatencySamples != 1 || *got.AverageLatencyMs != 1000 {
		t.Fatalf("non-streaming observe = %+v", got)
	}
}
