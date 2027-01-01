package pricing

import (
	"context"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/modelmeta"
)

// ModelMetadataStore supplies the official model catalog and service-specific bindings.
type ModelMetadataStore interface {
	PricingCatalog(context.Context) (Catalog, error)
	PricingConfig(context.Context, contract.ServiceID) (Config, error)
}

// ReadModelMetadata returns a lookup for one request. All models share one
// catalog snapshot and at most one binding read per service. An empty service
// ID looks up an unbound official name.
func ReadModelMetadata(ctx context.Context, store ModelMetadataStore) (func(contract.ServiceID, string) (modelmeta.Model, bool, error), error) {
	catalog, err := store.PricingCatalog(ctx)
	if err != nil {
		return nil, err
	}
	type binding struct {
		config Config
		err    error
	}
	bindings := map[contract.ServiceID]binding{"": {}}
	return func(service contract.ServiceID, model string) (modelmeta.Model, bool, error) {
		if len(catalog.Models) == 0 {
			return modelmeta.Model{}, false, nil
		}
		b, ok := bindings[service]
		if !ok {
			b.config, b.err = store.PricingConfig(ctx, service)
			bindings[service] = b
		}
		if b.err != nil {
			return modelmeta.Model{}, false, b.err
		}
		entry, found := b.config.ResolveModel(model, catalog.Models)
		if catalog.MetadataVersion < metadataVersion && entry.ToolCall != nil && !*entry.ToolCall {
			entry.ToolCall = nil
		}
		return entry, found, nil
	}, nil
}
