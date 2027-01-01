// Package traypanel renders immutable tray snapshots. The controller owns
// collection, clipboard feedback, navigation and the lifetime of a presentation.
package traypanel

import (
	"time"

	"github.com/QuantumNous/astrlink/desktop/internal/nativeui"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
)

type Tone = nativeui.Tone

const (
	ToneNeutral  = nativeui.ToneNeutral
	TonePositive = nativeui.TonePositive
	ToneWarning  = nativeui.ToneWarning
	ToneDanger   = nativeui.ToneDanger
	TonePrimary  = nativeui.TonePrimary
)

type Phase string

const (
	PhaseReady       Phase = "ready"
	PhaseStarting    Phase = "starting"
	PhaseStopping    Phase = "stopping"
	PhaseStopped     Phase = "stopped"
	PhaseExited      Phase = "exited"
	PhaseError       Phase = "error"
	PhaseUnavailable Phase = "unavailable"
)

// ActionTarget is "raw_access" for pending requests or "open" for setup.
type Notice struct {
	ID, Text, ActionLabel, ActionTarget string
	Tone                                Tone
}

type ACPPending struct{ TurnCount, ConfigCount int }
type PendingCredential struct {
	RemoteDeviceName, RemoteDeviceRole string
	ID, Agent, Host, Kind, Scheme      string
	ExpiresAt                          *time.Time
}
type RawGrant struct {
	ID, ClientName, ScopeLabel, ExpiresLabel string
	ExpiresAt                                *time.Time
	Revoking                                 bool
}

type UsageSummary struct {
	TotalTokens, Requests, FailedCount, Cost string
	FailedClickable                          bool
	Details                                  []DetailRow
	Hours                                    []HourBucket
	HasHours                                 bool
}

type DetailRow struct {
	Key, Label, Value string
	Tone              Tone
}

type HourBucket struct {
	Hour     int
	Requests int
	Label    string
}

type PrivacySummary struct {
	ModeLabel                                  string
	ProtectedCount, BlockedCount, FlaggedCount int
	FailOpenCount                              int
	Kinds                                      []KindCount
	MoreKinds                                  int
	Clean                                      bool
}

type KindCount struct {
	Label string
	Count int
}

type PlanService struct {
	ID, Name, Provider string
	Windows            []PlanWindow
}

// Percent and UsedText are the displayed share and its formatted value.
// Tone always reflects consumption, even in remaining mode.
type PlanWindow struct {
	ID, Label                       string
	Percent                         float64
	UsedText, ResetShort, ResetFull string
	Tone                            Tone
	ResetAt                         *time.Time
}

type Model struct {
	Locale                                prefs.Locale
	ThemePref                             prefs.ThemePreference
	Phase                                 Phase
	StatusText                            string
	StatusTone                            Tone
	Busy, CanStart, CanStop, ShowControls bool
	Address, FullURL                      string
	ShowCopy                              bool
	CopyFeedback, CopyError               string
	Refreshing                            bool
	DigestAt                              *time.Time
	ErrorText                             string
	Notices                               []Notice
	PendingCredential                     *PendingCredential
	ACPPending                            ACPPending
	RawGrants                             []RawGrant
	RawGrantsError                        string
	ShowUsage                             bool
	Usage                                 *UsageSummary
	ShowPrivacy                           bool
	Privacy                               *PrivacySummary
	ShowPlans                             bool
	Plans                                 []PlanService
	QuotaRemainingMode                    bool
	MaxWidth, MaxHeight                   float64
	UseMaterial                           bool
}

// Actions run on the NSGo graph. Enqueue any blocking work in the controller.
type Actions struct {
	OpenMain, OpenSettings, ToggleQuotaPanel, Close, Quit                     func()
	CopyURL, Refresh                                                          func()
	StartCore, StopCore, RestartCore                                          func()
	OpenFailures, OpenPrivacy, OpenRawAccess, OpenACPActivity, OpenACPChanges func()
	OpenCredentialApproval, DenyCredentialApproval                            func(requestID string)
	RevokeRawGrant                                                            func(grantID string)
}
