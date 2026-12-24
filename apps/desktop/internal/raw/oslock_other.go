//go:build !linux && !windows && !darwin

package raw

import "context"

// watchSession has nothing to follow here.
func watchSession(context.Context, func(reason string)) {}
