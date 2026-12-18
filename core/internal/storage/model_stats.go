package storage

import (
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const maxModelStatsNameRunes = 1024

// ModelStatsOptions selects one served model and calendar window for
// deep per-model usage and performance statistics.
type ModelStatsOptions struct {
	Model    string
	From, To time.Time
	TimeZone string
	Bucket   string
}

func (options ModelStatsOptions) Validate() (*time.Location, error) {
	if options.Model == "" ||
		utf8.RuneCountInString(options.Model) > maxModelStatsNameRunes ||
		strings.TrimSpace(options.Model) != options.Model ||
		strings.IndexFunc(options.Model, unicode.IsControl) >= 0 {
		return nil, fmt.Errorf("%w: model must be a trimmed non-empty string of at most %d characters without control characters", ErrInvalidArgument, maxModelStatsNameRunes)
	}
	return UsageSummaryOptions{
		From:     options.From,
		To:       options.To,
		TimeZone: options.TimeZone,
		Bucket:   options.Bucket,
	}.Validate()
}

// ModelStatsBucket holds sparse calendar totals and performance for one model.
type ModelStatsBucket struct {
	Date string `json:"date"`
	Hour *int   `json:"hour,omitempty"`
	UsageTotals
	Performance *ServicePerformance `json:"performance"`
}

// ModelStats summarizes usage and performance for one served model over a
// calendar window, with sparse day/hour buckets and provider/client breakdowns.
type ModelStats struct {
	Model          string             `json:"model"`
	Totals         UsageTotals        `json:"totals"`
	StatusCounts   UsageStatusCounts  `json:"status_counts"`
	Performance    ServicePerformance `json:"performance"`
	ByDay          []ModelStatsBucket `json:"by_day"`
	ByHour         []ModelStatsBucket `json:"by_hour"`
	ByService      []UsageGroup       `json:"by_service"`
	ByClient       []UsageGroup       `json:"by_client"`
	ScannedRecords int64              `json:"scanned_records"`
}
