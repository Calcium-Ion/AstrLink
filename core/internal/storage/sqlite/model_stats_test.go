package sqlite

import (
	"context"
	"errors"
	"math"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/storage"
)

func TestGetModelStatsBucketsBreakdownsAndOutcomes(t *testing.T) {
	store := openTestStore(t, filepath.Join(t.TempDir(), "model-stats.db"))
	defer store.Close()
	ctx := context.Background()
	zone, err := time.LoadLocation("Asia/Tokyo")
	if err != nil {
		t.Fatal(err)
	}
	from := time.Date(2026, 9, 19, 0, 0, 0, 0, zone)
	to := from.AddDate(0, 0, 2)
	svcA, svcB := contract.ServiceID("service_alpha"), contract.ServiceID("service_beta")
	codex := contract.ClientCodex
	claudeCode := contract.ClientClaudeCode
	unknownClient := contract.ClientUnknown
	delegated := &contract.RequestRoutingDecision{ResultRequestID: "request_d1_h9_a", Skipped: []contract.RoutingSkip{}}
	publicID := ptrString("resp_tool_wrapper")
	parentID := contract.RequestID("request_d1_h9_a")

	records := []contract.RequestRecord{
		// Day 1, 09:00 JST, service_alpha, codex — direct requested_model with whitespace.
		{
			ID: "request_d1_h9_a", StartedAt: from.Add(9 * time.Hour),
			Status: contract.RequestStatusSucceeded, InputProtocol: contract.ProtocolOpenAIResponses,
			ServiceID: &svcA, RequestedModel: ptrString("  claude-sonnet-4  "),
			ClientType: codex, Streaming: true, FirstTokenMs: ptrInt(200), LatencyMs: ptrInt(2000),
			Usage: &contract.Usage{
				InputTokens: 100, OutputTokens: 100, TotalTokens: 200,
				CacheReadTokens: ptrInt(80), CacheWriteTokens: ptrInt(10),
			},
		},
		// Day 1, 09:30 JST, service_beta, unknown client (grouped under id: null) — via model_redirect.
		{
			ID: "request_d1_h9_b", StartedAt: from.Add(9*time.Hour + 30*time.Minute),
			Status: contract.RequestStatusSucceeded, InputProtocol: contract.ProtocolOpenAIResponses,
			ServiceID: &svcB, RequestedModel: ptrString("alias-sonnet"),
			ModelRedirect: &contract.RequestModelRedirect{From: "alias-sonnet", To: "claude-sonnet-4"},
			ClientType:    unknownClient, Streaming: false, LatencyMs: ptrInt(4000),
			Usage: &contract.Usage{
				InputTokens: 400, OutputTokens: 200, TotalTokens: 600,
				CacheReadTokens: ptrInt(100),
			},
		},
		// Day 2, 01:00 JST, service_alpha, claude_code — via recovery.upstream_model overriding redirect.
		{
			ID: "request_d2_h1", StartedAt: from.Add(25 * time.Hour),
			Status: contract.RequestStatusSucceeded, InputProtocol: contract.ProtocolAnthropicMessages,
			ServiceID: &svcA, RequestedModel: ptrString("alias-other"),
			ModelRedirect: &contract.RequestModelRedirect{From: "alias-other", To: "other-model"},
			Recovery:      &contract.RequestRecovery{UpstreamModel: "claude-sonnet-4"},
			ClientType:    claudeCode, Streaming: true, FirstTokenMs: ptrInt(600), LatencyMs: ptrInt(1000),
			Usage: &contract.Usage{
				InputTokens: 50, OutputTokens: 50, TotalTokens: 100, BillingIncomplete: true,
			},
		},
		// Day 1, 10:00 JST — explicit failed call (creates failed-only hour bucket).
		{
			ID: "request_failed", StartedAt: from.Add(10 * time.Hour),
			Status: contract.RequestStatusFailed, InputProtocol: contract.ProtocolOpenAIResponses,
			ServiceID: &svcB, RequestedModel: ptrString("claude-sonnet-4"),
			ClientType: codex, Streaming: true, FirstTokenMs: ptrInt(50), LatencyMs: ptrInt(500),
		},
		// Day 1, 10:15 JST — legacy succeeded with HTTP 500 counts as failed.
		{
			ID: "request_http_500", StartedAt: from.Add(10*time.Hour + 15*time.Minute),
			Status: contract.RequestStatusSucceeded, HTTPStatus: ptrInt(500),
			InputProtocol: contract.ProtocolOpenAIResponses,
			ServiceID:     &svcB, RequestedModel: ptrString("claude-sonnet-4"),
			Usage: &contract.Usage{InputTokens: 999, OutputTokens: 999, TotalTokens: 1998},
		},
		// Blocked, cancelled, pending count ONLY in StatusCounts.
		{
			ID: "request_blocked", StartedAt: from.Add(11 * time.Hour),
			Status: contract.RequestStatusBlocked, InputProtocol: contract.ProtocolOpenAIResponses,
			RequestedModel: ptrString("claude-sonnet-4"),
		},
		{
			ID: "request_cancelled", StartedAt: from.Add(11*time.Hour + time.Minute),
			Status: contract.RequestStatusCancelled, InputProtocol: contract.ProtocolOpenAIResponses,
			RequestedModel: ptrString("claude-sonnet-4"),
		},
		{
			ID: "request_pending", StartedAt: from.Add(11*time.Hour + 2*time.Minute),
			Status: contract.RequestStatusPending, InputProtocol: contract.ProtocolOpenAIResponses,
			RequestedModel: ptrString("claude-sonnet-4"),
		},
		// Excluded: retry child, model discovery, builtin wrapper, other model, out-of-window.
		{
			ID: "request_child", ParentRequestID: &parentID, AttemptIndex: 1,
			StartedAt: from.Add(9 * time.Hour), Status: contract.RequestStatusSucceeded,
			InputProtocol: contract.ProtocolOpenAIResponses, ServiceID: &svcA,
			RequestedModel: ptrString("claude-sonnet-4"), Streaming: true, FirstTokenMs: ptrInt(10), LatencyMs: ptrInt(100),
			Usage: &contract.Usage{InputTokens: 1000, OutputTokens: 1000, TotalTokens: 2000},
		},
		{
			ID: "request_discovery", StartedAt: from.Add(9 * time.Hour),
			Status: contract.RequestStatusSucceeded, InputProtocol: contract.ProtocolOpenAIModels,
			ServiceID: &svcA, RequestedModel: ptrString("claude-sonnet-4"),
			Usage: &contract.Usage{TotalTokens: 500},
		},
		{
			ID: "request_builtin_wrapper", StartedAt: from.Add(9 * time.Hour),
			Status: contract.RequestStatusSucceeded, InputProtocol: contract.ProtocolOpenAIResponses,
			RequestedModel: ptrString("claude-sonnet-4"), RoutingDecision: delegated,
			Usage: &contract.Usage{InputTokens: 500, OutputTokens: 500, TotalTokens: 1000},
		},
		{
			ID: "request_builtin_legacy_wrapper", StartedAt: from.Add(9 * time.Hour),
			Status: contract.RequestStatusSucceeded, InputProtocol: contract.ProtocolOpenAIResponses,
			RequestedModel: ptrString("claude-sonnet-4"), OutputResponseID: publicID,
			Usage: &contract.Usage{InputTokens: 500, OutputTokens: 500, TotalTokens: 1000},
		},
		{
			ID: "request_other_model", StartedAt: from.Add(9 * time.Hour),
			Status: contract.RequestStatusSucceeded, InputProtocol: contract.ProtocolOpenAIResponses,
			ServiceID: &svcA, RequestedModel: ptrString("gpt-5.2"),
			Usage: &contract.Usage{InputTokens: 777, OutputTokens: 777, TotalTokens: 1554},
		},
		{
			ID: "request_redirected_away", StartedAt: from.Add(9 * time.Hour),
			Status: contract.RequestStatusSucceeded, InputProtocol: contract.ProtocolOpenAIResponses,
			ServiceID: &svcA, RequestedModel: ptrString("claude-sonnet-4"),
			ModelRedirect: &contract.RequestModelRedirect{From: "claude-sonnet-4", To: "gpt-5.2"},
			Usage:         &contract.Usage{InputTokens: 333, OutputTokens: 333, TotalTokens: 666},
		},
		{
			ID: "request_before", StartedAt: from.Add(-time.Nanosecond),
			Status: contract.RequestStatusSucceeded, InputProtocol: contract.ProtocolOpenAIResponses,
			ServiceID: &svcA, RequestedModel: ptrString("claude-sonnet-4"),
			Usage: &contract.Usage{TotalTokens: 999},
		},
		{
			ID: "request_after", StartedAt: to,
			Status: contract.RequestStatusSucceeded, InputProtocol: contract.ProtocolOpenAIResponses,
			ServiceID: &svcA, RequestedModel: ptrString("claude-sonnet-4"),
			Usage: &contract.Usage{TotalTokens: 999},
		},
	}
	for _, record := range records {
		if err := store.InsertRequestRecord(ctx, record); err != nil {
			t.Fatal(err)
		}
	}

	hourStats, err := store.GetModelStats(ctx, storage.ModelStatsOptions{
		Model: "claude-sonnet-4", From: from, To: to, TimeZone: "Asia/Tokyo", Bucket: "hour",
	})
	if err != nil {
		t.Fatal(err)
	}
	if hourStats.Model != "claude-sonnet-4" {
		t.Fatalf("model = %q", hourStats.Model)
	}
	if hourStats.Totals.Requests != 3 || hourStats.Totals.FailedRequests != 2 ||
		hourStats.Totals.InputTokens != 550 || hourStats.Totals.OutputTokens != 350 ||
		hourStats.Totals.TotalTokens != 900 || hourStats.Totals.CacheReadTokens != 180 ||
		hourStats.Totals.CacheWriteTokens != 10 || hourStats.Totals.CacheSampleInputTokens != 500 ||
		hourStats.Totals.CacheSampleReadTokens != 180 || hourStats.ScannedRecords != 5 {
		t.Fatalf("totals = %+v scanned=%d", hourStats.Totals, hourStats.ScannedRecords)
	}
	if want := (storage.UsageStatusCounts{Succeeded: 3, Failed: 2, Blocked: 1, Cancelled: 1, Pending: 1}); hourStats.StatusCounts != want {
		t.Fatalf("status_counts = %+v want %+v", hourStats.StatusCounts, want)
	}
	// Overall performance:
	// Cache: (80+100)/(100+400) = 180/500 = 0.36 (2 samples; d2_h1 incomplete excluded)
	// TPS: (100+200)*1000/(2000+4000) = 50 (2 samples; d2_h1 incomplete excluded)
	// TTFT: (200+600)/2 = 400 (2 samples; d1_h9_b non-streaming excluded)
	// Latency: (2000+4000+1000)/3 = 7000/3 (3 samples)
	p := hourStats.Performance
	if p.CacheSamples != 2 || p.SpeedSamples != 2 || p.TTFTSamples != 2 || p.LatencySamples != 3 ||
		p.CacheHitRate == nil || math.Abs(*p.CacheHitRate-0.36) > 1e-9 ||
		p.OutputTokensPerSecond == nil || math.Abs(*p.OutputTokensPerSecond-50.0) > 1e-9 ||
		p.AverageTTFTMs == nil || math.Abs(*p.AverageTTFTMs-400.0) > 1e-9 ||
		p.AverageLatencyMs == nil || math.Abs(*p.AverageLatencyMs-7000.0/3) > 1e-9 {
		t.Fatalf("overall performance = %+v", p)
	}

	// ByDay: 2 days sorted ascending, each with Performance populated and Hour == nil.
	if len(hourStats.ByDay) != 2 || hourStats.ByDay[0].Date != "2026-09-19" || hourStats.ByDay[1].Date != "2026-09-20" ||
		hourStats.ByDay[0].Hour != nil || hourStats.ByDay[1].Hour != nil {
		t.Fatalf("by_day = %+v", hourStats.ByDay)
	}
	day1 := hourStats.ByDay[0]
	if day1.Requests != 2 || day1.FailedRequests != 2 || day1.TotalTokens != 800 ||
		day1.Performance == nil || day1.Performance.TTFTSamples != 1 || *day1.Performance.AverageTTFTMs != 200 ||
		day1.Performance.LatencySamples != 2 || *day1.Performance.AverageLatencyMs != 3000 {
		t.Fatalf("day1 = %+v perf=%+v", day1, day1.Performance)
	}
	day2 := hourStats.ByDay[1]
	if day2.Requests != 1 || day2.FailedRequests != 0 || day2.TotalTokens != 100 ||
		day2.Performance == nil || day2.Performance.CacheHitRate != nil || day2.Performance.OutputTokensPerSecond != nil ||
		day2.Performance.TTFTSamples != 1 || *day2.Performance.AverageTTFTMs != 600 ||
		day2.Performance.LatencySamples != 1 || *day2.Performance.AverageLatencyMs != 1000 {
		t.Fatalf("day2 = %+v perf=%+v", day2, day2.Performance)
	}

	// ByHour: 3 sparse hours sorted ascending (09-19 H9, 09-19 H10 failed-only, 09-20 H1).
	if len(hourStats.ByHour) != 3 ||
		hourStats.ByHour[0].Date != "2026-09-19" || *hourStats.ByHour[0].Hour != 9 ||
		hourStats.ByHour[1].Date != "2026-09-19" || *hourStats.ByHour[1].Hour != 10 ||
		hourStats.ByHour[2].Date != "2026-09-20" || *hourStats.ByHour[2].Hour != 1 {
		t.Fatalf("by_hour = %+v", hourStats.ByHour)
	}
	failedHour := hourStats.ByHour[1]
	if failedHour.Requests != 0 || failedHour.FailedRequests != 2 || failedHour.Performance == nil ||
		failedHour.Performance.CacheHitRate != nil || failedHour.Performance.OutputTokensPerSecond != nil ||
		failedHour.Performance.AverageTTFTMs != nil || failedHour.Performance.AverageLatencyMs != nil {
		t.Fatalf("failed hour = %+v perf=%+v", failedHour, failedHour.Performance)
	}

	// ByService sorted by TotalTokens DESC: service_beta (600) then service_alpha (300).
	if len(hourStats.ByService) != 2 ||
		*hourStats.ByService[0].ID != "service_beta" || hourStats.ByService[0].TotalTokens != 600 || hourStats.ByService[0].FailedRequests != 2 ||
		*hourStats.ByService[1].ID != "service_alpha" || hourStats.ByService[1].TotalTokens != 300 || hourStats.ByService[1].Requests != 2 {
		t.Fatalf("by_service = %+v", hourStats.ByService)
	}
	betaPerf := hourStats.ByService[0].Performance
	if betaPerf == nil || betaPerf.CacheSamples != 1 || math.Abs(*betaPerf.CacheHitRate-0.25) > 1e-9 ||
		betaPerf.SpeedSamples != 1 || math.Abs(*betaPerf.OutputTokensPerSecond-50.0) > 1e-9 ||
		betaPerf.AverageTTFTMs != nil || betaPerf.TTFTSamples != 0 ||
		betaPerf.LatencySamples != 1 || *betaPerf.AverageLatencyMs != 4000 {
		t.Fatalf("service_beta performance = %+v", betaPerf)
	}
	alphaPerf := hourStats.ByService[1].Performance
	if alphaPerf == nil || alphaPerf.CacheSamples != 1 || math.Abs(*alphaPerf.CacheHitRate-0.8) > 1e-9 ||
		alphaPerf.SpeedSamples != 1 || math.Abs(*alphaPerf.OutputTokensPerSecond-50.0) > 1e-9 ||
		alphaPerf.TTFTSamples != 2 || math.Abs(*alphaPerf.AverageTTFTMs-400.0) > 1e-9 ||
		alphaPerf.LatencySamples != 2 || math.Abs(*alphaPerf.AverageLatencyMs-1500.0) > 1e-9 {
		t.Fatalf("service_alpha performance = %+v", alphaPerf)
	}

	// ByClient sorted by TotalTokens DESC: null (600), codex (200), claude_code (100).
	if len(hourStats.ByClient) != 3 ||
		hourStats.ByClient[0].ID != nil || hourStats.ByClient[0].TotalTokens != 600 ||
		*hourStats.ByClient[1].ID != string(codex) || hourStats.ByClient[1].TotalTokens != 200 || hourStats.ByClient[1].FailedRequests != 1 ||
		*hourStats.ByClient[2].ID != string(claudeCode) || hourStats.ByClient[2].TotalTokens != 100 {
		t.Fatalf("by_client = %+v", hourStats.ByClient)
	}
	// Null client group must still carry performance for unknown/historical calls.
	nullClientPerf := hourStats.ByClient[0].Performance
	if nullClientPerf == nil || nullClientPerf.CacheSamples != 1 || math.Abs(*nullClientPerf.CacheHitRate-0.25) > 1e-9 ||
		nullClientPerf.LatencySamples != 1 || *nullClientPerf.AverageLatencyMs != 4000 {
		t.Fatalf("null client performance = %+v", nullClientPerf)
	}

	// Day bucket mode leaves ByHour empty (non-nil slice).
	dayStats, err := store.GetModelStats(ctx, storage.ModelStatsOptions{
		Model: "claude-sonnet-4", From: from, To: to, TimeZone: "Asia/Tokyo", Bucket: "day",
	})
	if err != nil {
		t.Fatal(err)
	}
	if dayStats.ByHour == nil || len(dayStats.ByHour) != 0 || !reflect.DeepEqual(dayStats.ByDay, hourStats.ByDay) {
		t.Fatalf("day mode mismatch: by_hour=%#v by_day=%+v", dayStats.ByHour, dayStats.ByDay)
	}

	// Empty model returns zeroed totals, empty non-nil slices, and null performance.
	empty, err := store.GetModelStats(ctx, storage.ModelStatsOptions{
		Model: "nonexistent-model", From: from, To: to, TimeZone: "Asia/Tokyo", Bucket: "hour",
	})
	if err != nil {
		t.Fatal(err)
	}
	if empty.Model != "nonexistent-model" || empty.ScannedRecords != 0 || empty.Totals != (storage.UsageTotals{}) ||
		empty.StatusCounts != (storage.UsageStatusCounts{}) ||
		empty.Performance != (storage.ServicePerformance{}) ||
		empty.ByDay == nil || len(empty.ByDay) != 0 ||
		empty.ByHour == nil || len(empty.ByHour) != 0 ||
		empty.ByService == nil || len(empty.ByService) != 0 ||
		empty.ByClient == nil || len(empty.ByClient) != 0 {
		t.Fatalf("empty model stats = %+v", empty)
	}
}

func TestGetModelStatsDSTRepeatingHour(t *testing.T) {
	store := openTestStore(t, filepath.Join(t.TempDir(), "model-stats-dst.db"))
	defer store.Close()
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	from := time.Date(2026, 11, 1, 0, 0, 0, 0, zone)
	svc := contract.ServiceID("service_dst")
	for i, hours := range []int{1, 2, 24} {
		if err := store.InsertRequestRecord(context.Background(), contract.RequestRecord{
			ID: contract.RequestID(string(rune('a'+i)) + "_dst"), StartedAt: from.Add(time.Duration(hours) * time.Hour),
			Status: contract.RequestStatusSucceeded, InputProtocol: contract.ProtocolOpenAIResponses,
			ServiceID: &svc, RequestedModel: ptrString("gpt-5.2"),
			Streaming: true, FirstTokenMs: ptrInt(100 * (i + 1)), LatencyMs: ptrInt(1000),
			Audit: contract.NotCapturedAuditSummary(), Usage: &contract.Usage{OutputTokens: 10, TotalTokens: 10},
		}); err != nil {
			t.Fatal(err)
		}
	}
	stats, err := store.GetModelStats(context.Background(), storage.ModelStatsOptions{
		Model: "gpt-5.2", From: from, To: from.AddDate(0, 0, 1), TimeZone: zone.String(), Bucket: "hour",
	})
	if err != nil || len(stats.ByHour) != 2 || *stats.ByHour[0].Hour != 1 || stats.ByHour[0].Requests != 2 ||
		stats.ByHour[0].Performance == nil || stats.ByHour[0].Performance.TTFTSamples != 2 ||
		*stats.ByHour[0].Performance.AverageTTFTMs != 150 || *stats.ByHour[1].Hour != 23 {
		t.Fatalf("dst model stats = %+v err=%v", stats, err)
	}
}

func TestGetModelStatsCacheInvalidationAndIsolation(t *testing.T) {
	store := openTestStore(t, filepath.Join(t.TempDir(), "model-stats-cache.db"))
	defer store.Close()
	store.db.SetMaxOpenConns(1)
	ctx := t.Context()
	from := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	options := storage.ModelStatsOptions{
		Model: "gpt-5.2", From: from, To: from.AddDate(0, 0, 1), TimeZone: "UTC", Bucket: "hour",
	}
	svc := contract.ServiceID("service_cache")
	record := contract.RequestRecord{
		ID: "request_model_cache", StartedAt: from.Add(time.Hour),
		Status: contract.RequestStatusSucceeded, InputProtocol: contract.ProtocolOpenAIResponses,
		ServiceID: &svc, RequestedModel: ptrString("gpt-5.2"),
		Streaming: true, FirstTokenMs: ptrInt(150), LatencyMs: ptrInt(1000),
		Usage: &contract.Usage{InputTokens: 10, OutputTokens: 20, TotalTokens: 30},
	}
	if err := store.InsertRequestRecord(ctx, record); err != nil {
		t.Fatal(err)
	}
	first, err := store.GetModelStats(ctx, options)
	if err != nil || first.Totals.TotalTokens != 30 || len(first.ByService) != 1 {
		t.Fatalf("first = %+v err=%v", first, err)
	}
	// Mutating returned slices/pointers must not corrupt cached entries.
	first.ByService[0].TotalTokens = -1
	*first.Performance.AverageTTFTMs = -99
	second, err := store.GetModelStats(ctx, options)
	if err != nil || second.ByService[0].TotalTokens != 30 || *second.Performance.AverageTTFTMs != 150 {
		t.Fatalf("cached value aliased: %+v err=%v", second, err)
	}
	// Updating the record invalidates the cache.
	record.Usage.TotalTokens = 60
	if err := store.UpsertRequestRecord(ctx, record); err != nil {
		t.Fatal(err)
	}
	updated, err := store.GetModelStats(ctx, options)
	if err != nil || updated.Totals.TotalTokens != 60 {
		t.Fatalf("updated = %+v err=%v", updated, err)
	}
	// Deleting the record invalidates the cache.
	if err := store.DeleteRequestRecord(ctx, record.ID); err != nil {
		t.Fatal(err)
	}
	deleted, err := store.GetModelStats(ctx, options)
	if err != nil || deleted.ScannedRecords != 0 || len(deleted.ByDay) != 0 {
		t.Fatalf("deleted = %+v err=%v", deleted, err)
	}
}

func TestGetModelStatsValidation(t *testing.T) {
	store := openTestStore(t, filepath.Join(t.TempDir(), "model-stats-validate.db"))
	defer store.Close()
	from := time.Date(2026, 9, 19, 0, 0, 0, 0, time.UTC)
	to := from.AddDate(0, 0, 1)
	for name, opts := range map[string]storage.ModelStatsOptions{
		"empty model":       {Model: "", From: from, To: to, TimeZone: "UTC", Bucket: "day"},
		"whitespace model":  {Model: "   ", From: from, To: to, TimeZone: "UTC", Bucket: "day"},
		"untrimmed model":   {Model: " gpt-5 ", From: from, To: to, TimeZone: "UTC", Bucket: "day"},
		"control model":     {Model: "gpt-5\n", From: from, To: to, TimeZone: "UTC", Bucket: "day"},
		"too long model":    {Model: strings.Repeat("m", 1025), From: from, To: to, TimeZone: "UTC", Bucket: "day"},
		"sub-second from":   {Model: "gpt-5", From: from.Add(time.Millisecond), To: to, TimeZone: "UTC", Bucket: "day"},
		"reversed range":    {Model: "gpt-5", From: to, To: from, TimeZone: "UTC", Bucket: "day"},
		"over 366 days":     {Model: "gpt-5", From: from, To: from.Add(367 * 24 * time.Hour), TimeZone: "UTC", Bucket: "day"},
		"local time zone":   {Model: "gpt-5", From: from, To: to, TimeZone: "Local", Bucket: "day"},
		"unknown time zone": {Model: "gpt-5", From: from, To: to, TimeZone: "Mars/Olympus", Bucket: "day"},
		"bad bucket":        {Model: "gpt-5", From: from, To: to, TimeZone: "UTC", Bucket: "week"},
	} {
		if _, err := store.GetModelStats(t.Context(), opts); !errors.Is(err, storage.ErrInvalidArgument) {
			t.Errorf("%s: err = %v, want ErrInvalidArgument", name, err)
		}
	}
	if _, err := store.GetModelStats(t.Context(), storage.ModelStatsOptions{
		Model: strings.Repeat("模", 1024), From: from, To: to, TimeZone: "UTC", Bucket: "day",
	}); err != nil {
		t.Fatalf("1024-rune model rejected: %v", err)
	}
}
