package raw

import (
	"context"

	"github.com/QuantumNous/astrlink/desktop/internal/darwin"
)

func watchSession(ctx context.Context, lock func(string)) { darwin.WatchLocks(ctx, lock) }
