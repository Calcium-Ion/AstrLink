package storage

import (
	"context"
	"errors"

	"github.com/QuantumNous/astrlink/core/contract"
)

var (
	ErrNotFound        = errors.New("resource not found")
	ErrConflict        = errors.New("resource already exists")
	ErrPrecondition    = errors.New("resource precondition failed")
	ErrInvalidArgument = errors.New("storage argument is invalid")
	ErrInvalidCursor   = errors.New("storage cursor is invalid")
	ErrInvalidRecord   = errors.New("persisted resource is invalid")
	ErrUnsupportedRef  = errors.New("credential reference backend is unsupported")
	ErrLimitReached    = errors.New("storage resource limit reached")
	ErrAuditDecrypt    = errors.New("audit content cannot be decrypted")
)

// EndpointRecord couples a validated Endpoint document with the strong entity
// tag used by the authenticated control API for optimistic concurrency.
type EndpointRecord struct {
	Endpoint contract.Endpoint
	ETag     string
}

type EndpointListOptions struct {
	Limit   int
	Cursor  string
	Enabled *bool
	Kind    *contract.EndpointKind
}

type EndpointPage struct {
	Items      []EndpointRecord
	NextCursor string
}

// ServiceKeyCredentialMutation describes a credential write for one slot in a
// multi-key HTTP service pool. Either Secret is supplied, or PromoteSingleKey
// moves the service's existing single-key credential into KeyID atomically.
type ServiceKeyCredentialMutation struct {
	KeyID            string
	Secret           []byte
	PromoteSingleKey bool
}

// CredentialMutation distinguishes an omitted credential update from explicit
// deletion. Secret bytes never enter the Endpoint JSON document.
type CredentialMutation struct {
	ProxyPresent bool
	Proxy        *contract.ProxyCredential
	Present      bool
	Secret       []byte
	KeysPresent  bool
	KeyUpserts   []ServiceKeyCredentialMutation
}

type EndpointStore interface {
	CreateEndpoint(context.Context, contract.Endpoint, CredentialMutation) (EndpointRecord, error)
	GetEndpoint(context.Context, contract.ServiceID) (EndpointRecord, error)
	ListEndpoints(context.Context, EndpointListOptions) (EndpointPage, error)
	UpdateEndpoint(context.Context, contract.Endpoint, CredentialMutation, string) (EndpointRecord, error)
	DeleteEndpoint(context.Context, contract.ServiceID, string) error
}
