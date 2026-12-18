package storage

import (
	"context"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
)

// ServiceRecord couples a validated Service document with the strong entity
// tag used for optimistic concurrency.
type ServiceRecord struct {
	Service contract.Service
	ETag    string
}

type ServiceListOptions struct {
	Limit   int
	Cursor  string
	Enabled *bool
	Kind    *contract.ServiceKind
}

type ServicePage struct {
	Items      []ServiceRecord
	NextCursor string
}

// ServiceStore is the only persistence owner for configured API-service
// identity and non-secret state.
type ServiceStore interface {
	CreateService(context.Context, contract.Service, CredentialMutation) (ServiceRecord, error)
	GetService(context.Context, contract.ServiceID) (ServiceRecord, error)
	ListServices(context.Context, ServiceListOptions) (ServicePage, error)
	UpdateService(context.Context, contract.Service, CredentialMutation, string) (ServiceRecord, error)
	DeleteService(context.Context, contract.ServiceID, string) error
}

// ServiceKeyRiskCondition guards ReportServiceKeyRisk against stale
// observations from requests that started before a key rotation or manual
// risk clear. Zero fields are ignored.
type ServiceKeyRiskCondition struct {
	UpstreamRevision string
	AttemptStartedAt time.Time
}

// ServiceKeyRiskStore records and clears persistent suspension risk on one key
// of a multi-key HTTP service without replacing unrelated service fields.
type ServiceKeyRiskStore interface {
	ReportServiceKeyRisk(context.Context, contract.ServiceID, string, contract.ServiceKeyRisk, ...ServiceKeyRiskCondition) (ServiceRecord, error)
	ClearServiceKeyRisk(context.Context, contract.ServiceID, string) (ServiceRecord, error)
}
