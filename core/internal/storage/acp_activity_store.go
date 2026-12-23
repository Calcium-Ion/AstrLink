package storage

import (
	"context"
	"time"
)

// ACPCall contains the public activity ID and display details. Private task
// handles, session IDs and pending approvals stay in the relay.
type ACPCall struct {
	ID, State       string
	Started         time.Time
	Ended           *time.Time
	Summary, Detail []byte
}

type ACPActivityStore interface {
	RecoverACPCalls(ctx context.Context, instance string) (total, failed int, err error)
	SaveACPCall(ctx context.Context, instance string, call ACPCall) error
	GetACPCall(ctx context.Context, instance, id string) (ACPCall, error)
	ClearACPCalls(ctx context.Context, instance string) error
	ListACPCalls(ctx context.Context, instance, before string, failed bool, limit int) ([]ACPCall, error)
}
