package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/storage"
)

// GetModelStats aggregates deep usage and performance statistics for one served
// model over a calendar window, reusing the same outcome and model-resolution
// semantics as GetUsageSummary.
func (store *Store) GetModelStats(ctx context.Context, options storage.ModelStatsOptions) (storage.ModelStats, error) {
	return cachedHistoryRead(ctx, store.db, &store.modelStats, options, func(conn *sql.Conn) (storage.ModelStats, error) {
		return getModelStats(ctx, conn, options)
	})
}

func getModelStats(ctx context.Context, reader historyReader, options storage.ModelStatsOptions) (storage.ModelStats, error) {
	result := storage.ModelStats{
		Model:     options.Model,
		ByDay:     []storage.ModelStatsBucket{},
		ByHour:    []storage.ModelStatsBucket{},
		ByService: []storage.UsageGroup{},
		ByClient:  []storage.UsageGroup{},
	}
	zone, err := options.Validate()
	if err != nil {
		return result, err
	}
	rows, err := reader.QueryContext(ctx, `SELECT started_at, status, http_status,
    service_id, `+servedModelExpr+`, `+requestUsageColumn("request_records")+`, streaming, first_token_ms, latency_ms, client_type,
    `+builtinResultRecord("request_records")+`
FROM request_records
WHERE parent_request_id IS NULL AND started_at >= ? AND started_at < ?
  AND input_protocol NOT IN (?, ?)`,
		options.From.UTC().Format("2006-01-02T15:04:05"), options.To.UTC().Format("2006-01-02T15:04:05"),
		string(contract.ProtocolOpenAIModels), string(contract.ProtocolGoogleModels))
	if err != nil {
		return result, fmt.Errorf("query model stats: %w", err)
	}
	defer rows.Close()

	days := map[string]*storage.ModelStatsBucket{}
	hours := map[string]*storage.ModelStatsBucket{}
	services := map[string]*storage.UsageGroup{}
	clients := map[string]*storage.UsageGroup{}
	var overallPerf servicePerformance
	dayPerf := map[string]*servicePerformance{}
	hourPerf := map[string]*servicePerformance{}
	servicePerf := map[string]*servicePerformance{}
	clientPerf := map[string]*servicePerformance{}

	observePerf := func(m map[string]*servicePerformance, key string, usage contract.Usage, streaming bool, firstToken, latency sql.NullInt64) {
		if m[key] == nil {
			m[key] = &servicePerformance{}
		}
		m[key].observe(usage, streaming, firstToken, latency)
	}

	var startedAt, status string
	var streaming, wrapper bool
	var httpStatus, firstToken, latency sql.NullInt64
	var service, model, usageJSON, clientType sql.NullString
	for rows.Next() {
		if err := rows.Scan(&startedAt, &status, &httpStatus, &service, &model, &usageJSON, &streaming, &firstToken, &latency, &clientType, &wrapper); err != nil {
			return result, fmt.Errorf("scan model stats: %w", err)
		}
		if wrapper || !model.Valid || strings.TrimSpace(model.String) != options.Model {
			continue
		}
		switch contract.RequestStatus(status) {
		case contract.RequestStatusSucceeded, contract.RequestStatusFailed:
		case contract.RequestStatusBlocked:
			result.StatusCounts.Blocked++
			continue
		case contract.RequestStatusCancelled:
			result.StatusCounts.Cancelled++
			continue
		case contract.RequestStatusPending:
			result.StatusCounts.Pending++
			continue
		default:
			return result, fmt.Errorf("%w: model stats status", storage.ErrInvalidRecord)
		}
		started, err := time.Parse(time.RFC3339Nano, startedAt)
		if err != nil {
			return result, fmt.Errorf("%w: model stats timestamp", storage.ErrInvalidRecord)
		}
		if service.Valid && contract.ServiceID(service.String).Validate() != nil {
			return result, fmt.Errorf("%w: model stats service", storage.ErrInvalidRecord)
		}
		local := started.In(zone)
		date := local.Format("2006-01-02")
		if days[date] == nil {
			days[date] = &storage.ModelStatsBucket{Date: date}
		}
		targets := []*storage.UsageTotals{&result.Totals, &days[date].UsageTotals}
		var hourKey string
		if options.Bucket == "hour" {
			hourKey = local.Format("2006-01-02T15")
			if hours[hourKey] == nil {
				hour := local.Hour()
				hours[hourKey] = &storage.ModelStatsBucket{Date: date, Hour: &hour}
			}
			targets = append(targets, &hours[hourKey].UsageTotals)
		}
		serviceKey := strings.TrimSpace(service.String)
		clientKey := usageClientID(clientType)
		targets = append(targets,
			usageGroupTotals(services, serviceKey),
			usageGroupTotals(clients, clientKey),
		)

		result.ScannedRecords++
		failed := status == "failed" || (httpStatus.Valid && httpStatus.Int64 >= 400)
		if failed {
			result.StatusCounts.Failed++
			for _, target := range targets {
				target.FailedRequests++
			}
			continue
		}
		result.StatusCounts.Succeeded++
		var usage contract.Usage
		if usageJSON.Valid {
			if err := json.Unmarshal([]byte(usageJSON.String), &usage); err != nil || usage.Validate() != nil {
				return result, fmt.Errorf("%w: model stats token counts", storage.ErrInvalidRecord)
			}
		}
		overallPerf.observe(usage, streaming, firstToken, latency)
		observePerf(dayPerf, date, usage, streaming, firstToken, latency)
		if options.Bucket == "hour" {
			observePerf(hourPerf, hourKey, usage, streaming, firstToken, latency)
		}
		observePerf(servicePerf, serviceKey, usage, streaming, firstToken, latency)
		observePerf(clientPerf, clientKey, usage, streaming, firstToken, latency)

		sampleInput, sampleRead := cacheSample(usage)
		for _, target := range targets {
			target.Requests++
			target.CacheSampleInputTokens += sampleInput
			target.CacheSampleReadTokens += sampleRead
			target.InputTokens += int64(usage.InputTokens)
			target.OutputTokens += int64(usage.OutputTokens)
			target.TotalTokens += int64(usage.TotalTokens)
			if usage.CacheReadTokens != nil {
				target.CacheReadTokens += int64(*usage.CacheReadTokens)
			}
			if usage.CacheWriteTokens != nil {
				target.CacheWriteTokens += int64(*usage.CacheWriteTokens)
			}
		}
	}
	if err := rows.Err(); err != nil {
		return result, fmt.Errorf("read model stats: %w", err)
	}

	result.Performance = *overallPerf.summary()
	for date, day := range days {
		day.Performance = dayPerf[date].summary()
		result.ByDay = append(result.ByDay, *day)
	}
	for key, hour := range hours {
		hour.Performance = hourPerf[key].summary()
		result.ByHour = append(result.ByHour, *hour)
	}
	sort.Slice(result.ByDay, func(i, j int) bool { return result.ByDay[i].Date < result.ByDay[j].Date })
	sort.Slice(result.ByHour, func(i, j int) bool {
		a, b := result.ByHour[i], result.ByHour[j]
		return a.Date < b.Date || (a.Date == b.Date && *a.Hour < *b.Hour)
	})
	for id, group := range services {
		group.Performance = servicePerf[id].summary()
	}
	for id, group := range clients {
		group.Performance = clientPerf[id].summary()
	}
	result.ByService = sortedUsageGroups(services)
	result.ByClient = sortedUsageGroups(clients)
	return result, nil
}
