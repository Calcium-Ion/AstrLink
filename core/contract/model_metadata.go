package contract

// ModelMetadataQuery describes one batch of public model IDs for a single
// entry protocol. A missing protocol retains the original Codex lookup.
type ModelMetadataQuery struct {
	TokenID   AccessTokenID `json:"token_id"`
	Models    []string      `json:"models"`
	Protocol  ProtocolID    `json:"protocol,omitempty"`
	Streaming bool          `json:"streaming,omitempty"`
}

// ModelEffortLevels are the shared catalog levels in ascending order.
func ModelEffortLevels() []string {
	return []string{"none", "minimal", "low", "medium", "high", "xhigh", "max"}
}

// ModelCost holds the published base USD rates per million tokens used
// for client-side estimates. Gateway settlement uses its own expressions.
type ModelCost struct {
	ModelRates
	ContextOver200K *ModelRates `json:"context_over_200k,omitempty"`
}

// ModelRates are per-million-token rates for one price tier. Zero is a
// valid published rate; missing input or output means no usable estimate.
type ModelRates struct {
	Input      *float64 `json:"input"`
	Output     *float64 `json:"output"`
	CacheRead  *float64 `json:"cache_read,omitempty"`
	CacheWrite *float64 `json:"cache_write,omitempty"`
}

func (c ModelRates) Valid() bool {
	return c.Input != nil && *c.Input >= 0 && c.Output != nil && *c.Output >= 0 &&
		(c.CacheRead == nil || *c.CacheRead >= 0) && (c.CacheWrite == nil || *c.CacheWrite >= 0)
}
