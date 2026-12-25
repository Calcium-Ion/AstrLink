// Package rawapproval renders the native review surface. Models are immutable
// once published. Passwords only travel from the local input to Decide.
package rawapproval

import (
	"time"

	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
	"github.com/QuantumNous/astrlink/desktop/internal/raw"
)

type Model struct {
	Locale                                prefs.Locale
	ThemePref                             prefs.ThemePreference
	Loaded, LoadFailed                    bool
	Grant                                 raw.Grant
	ItemGen                               uint64
	Pending                               int
	RequestedModel                        string
	StartedAt                             time.Time
	SealingLoading, PasswordUnset         bool
	BiometricAvailable, BiometricEnrolled bool
	Busy                                  bool
	// Completion advances even on refusal, releasing the view's press latch.
	Completion                  uint64
	Refusal, ErrorKey           string
	RetryAt                     time.Time
	FeedbackKey, FeedbackClient string
	Active                      []Active
}

type Active struct {
	ID, ClientName, Scope string
	ExpiresAt             time.Time
	Revoking              bool
}

type Actions struct {
	Close, Refresh func()
	Decide         func(itemGen uint64, grantID, decision string, proof *raw.ProofArg)
	Revoke         func(grantID string)
}
