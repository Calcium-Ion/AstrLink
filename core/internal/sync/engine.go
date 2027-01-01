// This file is the engine: the part that reads this device's configuration,
// brings it together with what the remote holds, and writes back.
//
// One run is one compare-and-swap cycle. The engine takes the remote's single
// write lock, reads the stored package, merges it with what this device has,
// writes the result, and only then records that the run succeeded. A run that
// loses the lock or fails to write changes nothing about the last success, so
// the next run retries from the same state.
//
// The package is sealed under the sync passphrase, and the passphrase's derived
// key is cached sealed under the local key hierarchy, so automatic sync works
// without the passphrase while a copy of the database alone decrypts nothing.

package sync

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/MoeForge/moego/base64"
	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/drain"
	"github.com/QuantumNous/astrlink/core/internal/secretstore"
	"github.com/QuantumNous/astrlink/core/internal/storage"
	"github.com/QuantumNous/astrlink/core/internal/storage/rawseal"
	"github.com/QuantumNous/astrlink/core/internal/storage/syncseal"
	"github.com/QuantumNous/astrlink/core/internal/sync/remote"
	"github.com/QuantumNous/astrlink/core/internal/sync/schedule"
)

var (
	// ErrNotConfigured means sync is off, has no remote, or the remote settings
	// are incomplete, so there is nothing to run.
	ErrNotConfigured = errors.New("sync is not configured")
	// ErrPassphraseRequired means no sync passphrase has been set on this
	// device, or the cached key was cleared, so the engine cannot open or
	// write a package.
	ErrPassphraseRequired = errors.New("sync passphrase is required")
	// ErrPassphraseMismatch means the stored package was sealed with a
	// different passphrase than the one this device holds. It is never
	// overwritten automatically: that would destroy the other device's
	// configuration.
	ErrPassphraseMismatch = errors.New("the stored package was sealed with a different sync passphrase")
	// ErrBusy means another device holds the remote lock. It is a normal
	// outcome of a run, not a failure.
	ErrBusy = remote.ErrLocked
	// ErrRemoteChanged means the remote at the configured location is not the
	// one this device last confirmed. A package is never exchanged with it.
	ErrRemoteChanged = errors.New("the remote is not the one this device last synced with")
)

// Debounce bounds and the poll interval the scheduler wakes on.
const (
	defaultDebounceSeconds = 30
	// pollInterval is how often the scheduler looks for work. It is no longer
	// than the shortest debounce and far shorter than the shortest interval, so
	// a due run starts within one poll of the moment it became due.
	pollInterval = 5 * time.Second
	// runTimeout bounds one sync, including the remote round trips.
	runTimeout = 5 * time.Minute
	// maxWriteAttempts bounds the read-merge-write retries when another writer
	// changes the package between the read and the write.
	maxWriteAttempts = 3
	// noticeLimit is how many merge decisions are kept for the status surface.
	noticeLimit = 20
)

// Dependencies are what the engine needs from the process around it.
type Dependencies struct {
	Admission *drain.Gate
	Store     storage.SyncStore
	Client    *http.Client
	// Logf reports a failed run. It is never called for a cancelled context.
	Logf func(string, ...any)
	// Now is the clock, injectable for tests.
	Now func() time.Time
	// LeaseTTL is how long the remote lock is held. Zero uses the default.
	LeaseTTL time.Duration
	// Hostname is how a device with no configured name names itself, defaulting
	// to the machine's own host name.
	Hostname func() (string, error)
	// OnServiceKeyChanged is optional. It runs after sync imports a changed or
	// removed pooled API key credential so live resolver cooldowns and in-memory
	// suspensions are cleared.
	OnServiceKeyChanged func(contract.ServiceID, string)
}

// Engine runs the configuration sync for one device.
type Engine struct {
	admission           *drain.Gate
	store               storage.SyncStore
	client              *http.Client
	logf                func(string, ...any)
	now                 func() time.Time
	leaseTTL            time.Duration
	hostname            func() (string, error)
	onServiceKeyChanged func(contract.ServiceID, string)

	// runMu serializes runs in this process, so a scheduled run and a
	// user-initiated one never overlap. The remote lock covers other devices;
	// this covers this one.
	runMu   sync.Mutex
	running bool

	// wake carries a request from another goroutine to consider a run now. A
	// settings save uses it, so a device that has just been pointed at a remote
	// syncs without waiting for the next poll.
	wake chan struct{}

	noticeMu sync.Mutex
	notices  []contract.SyncConflictNotice
	// lastAttempt is when a run was last started, which is how a failed run
	// backs off to the next interval rather than retrying in a tight loop.
	lastAttempt time.Time
}

// New builds an engine.
func New(dependencies Dependencies) (*Engine, error) {
	if dependencies.Store == nil {
		return nil, fmt.Errorf("sync store is required")
	}
	now := dependencies.Now
	if now == nil {
		now = time.Now
	}
	logf := dependencies.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	client := dependencies.Client
	if client == nil {
		client = &http.Client{Timeout: 60 * time.Second}
	}
	hostname := dependencies.Hostname
	if hostname == nil {
		hostname = os.Hostname
	}
	return &Engine{
		admission:           dependencies.Admission,
		store:               dependencies.Store,
		client:              client,
		logf:                logf,
		now:                 now,
		leaseTTL:            dependencies.LeaseTTL,
		hostname:            hostname,
		onServiceKeyChanged: dependencies.OnServiceKeyChanged,
		wake:                make(chan struct{}, 1),
	}, nil
}

// SetOnServiceKeyChanged installs a callback fired when sync rotates or removes
// a pooled HTTP API key credential.
func (engine *Engine) SetOnServiceKeyChanged(fn func(contract.ServiceID, string)) {
	engine.runMu.Lock()
	engine.onServiceKeyChanged = fn
	engine.runMu.Unlock()
}

// RequestRun asks the scheduler to consider a run now rather than at the next
// poll. It never blocks, and a request that arrives while one is pending is the
// same request. Whether the run actually starts is the readiness check's
// decision, so a request on a device with no passphrase is a no-op rather than a
// failure.
func (engine *Engine) RequestRun() {
	select {
	case engine.wake <- struct{}{}:
	default:
	}
}

// deviceName is what this device calls itself: the configured name when there is
// one, otherwise the host's. The identity the remote lock uses stays separate,
// so renaming a device never disturbs a held lock.
func (engine *Engine) deviceName(config contract.SyncConfig) string {
	if name := strings.TrimSpace(config.DeviceName); name != "" {
		return name
	}
	return engine.hostName()
}

// hostName is the machine's own name, which is what a blank device name falls
// back to and what the settings show as its placeholder.
func (engine *Engine) hostName() string {
	host, err := engine.hostname()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(host)
}

// Configure validates and stores the user's sync settings.
//
// A configuration that points somewhere else is a different package, so the
// merge base and the pinned remote are dropped: without that, every entity on
// the new remote would look like a remote edit and the two configurations would
// be merged into one.
//
// A save that changes where the package goes or what travels also brings a run
// forward, so a device that has just been pointed at a remote meets it at once
// instead of waiting out its interval: that is the run which pulls an existing
// configuration onto a device that holds none.
func (engine *Engine) Configure(ctx context.Context, config contract.SyncConfig) error {
	if config.Remote.Kind == contract.SyncRemoteConnect && config.Trigger.Mode == "" {
		config.Trigger.Mode = contract.SyncTriggerManual
	}
	if err := contract.ValidateSyncConfig(config); err != nil {
		return fmt.Errorf("%w: %v", storage.ErrInvalidArgument, err)
	}
	if config.Trigger.Mode == contract.SyncTriggerCron {
		if _, err := schedule.Parse(config.Trigger.Cron); err != nil {
			return fmt.Errorf("%w: %v", storage.ErrInvalidArgument, err)
		}
	}
	// An empty addressing and the path style are the same remote. Storing the
	// canonical spelling keeps the comparison below from reading a client that
	// leaves the field out as a configuration pointing somewhere else, which
	// would drop the merge base on every save.
	if config.Remote.Addressing == "" {
		config.Remote.Addressing = contract.SyncS3AddressingPath
	}
	// An armed force push means nothing on a device that does not sync, and
	// keeping the flag would leave the overwrite waiting for whichever run the
	// settings allow next.
	if !config.Enabled || config.Remote.Kind == "" || config.Remote.Kind == contract.SyncRemoteConnect {
		config.ForcePush = false
	}
	before, err := engine.store.SyncState(ctx)
	if err != nil {
		return err
	}
	if err := engine.store.UpdateSyncConfig(ctx, config); err != nil {
		return err
	}
	// Connect has independent ancestors. When returning from Connect the
	// legacy engine checks the pinned destination identity before merging.
	if before.Config.Remote != config.Remote && config.Remote.Kind != contract.SyncRemoteConnect && before.Config.Remote.Kind != contract.SyncRemoteConnect {
		if err := engine.store.ResetBaseline(ctx); err != nil {
			return err
		}
	}
	if schedulesRun(before.Config, config) {
		engine.RequestRun()
	}
	return nil
}

// schedulesRun reports whether saving a configuration should bring a run
// forward. Only a save that changes where the package goes, what it carries, or
// whether sync is on at all does: renaming the device or changing the interval
// leaves the schedule to the scheduler.
func schedulesRun(before, after contract.SyncConfig) bool {
	if !after.Enabled || after.Remote.Kind == "" || after.Remote.Kind == contract.SyncRemoteConnect {
		return false
	}
	return !before.Enabled || before.Remote != after.Remote || before.Scope != after.Scope
}

// SetPassphrase derives the package key from the user's passphrase, caches it
// sealed under the local key hierarchy, and verifies it against the stored
// package when one exists. A passphrase that does not open the stored package
// is reported rather than accepted, because accepting it would seal the next
// package with a key the other device cannot open.
//
// The salt is a function of the passphrase, so every device that knows the same
// passphrase derives the same key and no device needs anything else to join an
// existing remote.
func (engine *Engine) SetPassphrase(ctx context.Context, passphrase []byte) error {
	if err := syncseal.ValidatePassphrase(passphrase); err != nil {
		return fmt.Errorf("%w: %v", storage.ErrInvalidArgument, err)
	}
	if err := engine.verifyPassphrase(ctx, passphrase); err != nil {
		return err
	}
	salt := syncseal.PassphraseSalt(passphrase)
	params := syncseal.DefaultKDF
	key, err := syncseal.DeriveKey(passphrase, salt, params)
	if err != nil {
		return err
	}
	defer clear(key)
	encoded, err := marshalKDF(params)
	if err != nil {
		return err
	}
	if err := engine.store.PutSyncKey(ctx, key, salt, encoded); err != nil {
		return err
	}
	// The passphrase is what a device is waiting on before it can sync at all,
	// so entering it starts a run rather than leaving the first sync to the
	// schedule.
	engine.RequestRun()
	return nil
}

// verifyPassphrase checks a candidate passphrase against the stored package. A
// remote that does not answer leaves the check to the next run: refusing a
// passphrase because a server is down would lock the user out of their own
// settings.
func (engine *Engine) verifyPassphrase(ctx context.Context, passphrase []byte) error {
	state, err := engine.store.SyncState(ctx)
	if err != nil {
		return err
	}
	if !state.Configured {
		return nil
	}
	target, err := engine.remote(state)
	if err != nil {
		return nil
	}
	payload, _, exists, err := target.Read(ctx)
	if err != nil || !exists {
		return nil
	}
	pkg, err := syncseal.Parse(payload)
	if err != nil {
		return fmt.Errorf("%w: %v", syncseal.ErrPackage, err)
	}
	key, err := syncseal.DeriveKey(passphrase, pkg.Salt, pkg.KDF)
	if err != nil {
		return nil
	}
	defer clear(key)
	if !syncseal.KeyMatches(pkg, key) {
		return ErrPassphraseMismatch
	}
	return nil
}

// Config returns the settings as stored, so the settings surface shows what
// the engine will actually use rather than what a page last held.
func (engine *Engine) Config(ctx context.Context) (contract.SyncConfig, error) {
	state, err := engine.store.SyncState(ctx)
	if err != nil {
		return contract.SyncConfig{}, err
	}
	return state.Config, nil
}

// ClearPassphrase forgets the cached key. The remote settings stay, so entering
// the passphrase again resumes sync.
func (engine *Engine) ClearPassphrase(ctx context.Context) error {
	return engine.store.ClearSyncKey(ctx)
}

// Status reports what the settings surface shows.
func (engine *Engine) Status(ctx context.Context) (contract.SyncStatus, error) {
	state, err := engine.store.SyncState(ctx)
	if err != nil {
		return contract.SyncStatus{}, err
	}
	pending, err := engine.store.PendingChanges(ctx)
	if err != nil {
		return contract.SyncStatus{}, err
	}
	firstSync, err := engine.firstSyncPending(ctx, state)
	if err != nil {
		return contract.SyncStatus{}, err
	}
	oldest, err := engine.oldestPendingChange(ctx)
	if err != nil {
		return contract.SyncStatus{}, err
	}
	now := engine.now()
	status := contract.SyncStatus{
		Enabled:          state.Config.Enabled,
		PassphraseSet:    state.PassphraseState == "set",
		RemoteConfigured: state.Configured,
		Configured:       state.Configured && (state.Config.Remote.Kind == contract.SyncRemoteConnect || state.PassphraseState == "set"),
		DeviceID:         state.DeviceID,
		DeviceName:       engine.deviceName(state.Config),
		HostName:         engine.hostName(),
		PendingChanges:   pending,
		FirstSyncPending: firstSync,
		ForcePushArmed:   state.Config.ForcePush,
		LastSyncedAt:     state.LastSyncedAt,
		LastError:        state.LastError,
		Conflicts:        engine.recentNotices(),
	}
	engine.runMu.Lock()
	status.Running = engine.running
	lastAttempt := engine.lastAttempt
	engine.runMu.Unlock()
	status.NextRunAt = nextRunAt(state, lastAttempt, now, oldest)
	return status, nil
}

// ready reports whether the settings allow a run at all: sync on, a remote to
// talk to, and the key that opens a package.
func ready(state storage.SyncStateRecord) bool {
	return state.Config.Remote.Kind != contract.SyncRemoteConnect && state.Config.Enabled && state.Configured && state.PassphraseState == "set"
}

// firstSyncPending reports whether this device still has to meet the configured
// remote for the first time, which is the case its next run adopts the remote's
// configuration instead of publishing what the installation started from. A
// device with sync turned off has no next run to describe.
func (engine *Engine) firstSyncPending(ctx context.Context, state storage.SyncStateRecord) (bool, error) {
	if !state.Configured || !state.Config.Enabled || state.Config.Remote.Kind == contract.SyncRemoteConnect {
		return false, nil
	}
	stored, err := engine.store.HasBaseline(ctx)
	if err != nil {
		return false, err
	}
	return !stored, nil
}

// oldestPendingChange is when this device's oldest un-synced configuration write
// landed, which is the moment a debounce counts from. It is nil when nothing is
// waiting to be packaged.
func (engine *Engine) oldestPendingChange(ctx context.Context) (*time.Time, error) {
	changes, err := engine.store.ChangesSince(ctx, time.Time{})
	if err != nil {
		return nil, err
	}
	if len(changes) == 0 {
		return nil, nil
	}
	oldest := changes[0].ChangedAt
	return &oldest, nil
}

// planAnchor is the moment the interval or cron plan counts from: the last
// successful sync, or a later attempt, so a failed run does not become due
// again on every poll while its remote is down; pending changes still retry on
// their own debounce. A device that has never synced has the zero time, which
// puts the first plan moment in the past so the first run is due at once. The
// result is in the location of the wall clock a cron expression is written in.
func planAnchor(state storage.SyncStateRecord, lastAttempt time.Time, location *time.Location) time.Time {
	anchor := time.Time{}
	if state.LastSyncedAt != nil {
		anchor = *state.LastSyncedAt
	}
	if lastAttempt.After(anchor) {
		anchor = lastAttempt
	}
	return anchor.In(location)
}

// plannedRunAt is the first moment of the configured plan strictly after the
// anchor. It is nil when the trigger is manual or the expression is unusable,
// so the caller has no plan moment to compare with.
func plannedRunAt(state storage.SyncStateRecord, anchor time.Time) *time.Time {
	switch state.Config.Trigger.Mode {
	case contract.SyncTriggerInterval:
		minutes := max(state.Config.Trigger.IntervalMinutes, contract.MinSyncIntervalMinutes)
		next := anchor.Add(time.Duration(minutes) * time.Minute)
		return &next
	case contract.SyncTriggerCron:
		expression, err := schedule.Parse(state.Config.Trigger.Cron)
		if err != nil {
			return nil
		}
		next, err := expression.Next(anchor)
		if err != nil {
			return nil
		}
		return &next
	default:
		return nil
	}
}

// nextRunAt is when the scheduler will next start a run. A manual trigger has
// no next run, and a device that is not fully configured reports none either,
// so the settings surface never promises a run that cannot happen.
//
// The plan is counted from the last sync or attempt, not from now: a moment
// that has already passed starts a run at the next poll, so it is reported as
// now rather than as a time in the past.
//
// A pending change brings that moment forward: a save is followed by a run once
// the configuration has been left alone for the debounce, and the status says so
// rather than showing an interval the device will not wait out. The wait is
// counted from the last attempt as well, so a run that failed against a remote
// that is down retries on the debounce rather than on the next poll.
func nextRunAt(state storage.SyncStateRecord, lastAttempt time.Time, now time.Time, oldestChange *time.Time) *time.Time {
	if !ready(state) {
		return nil
	}
	planned := plannedRunAt(state, planAnchor(state, lastAttempt, now.Location()))
	if planned == nil {
		return nil
	}
	next := *planned
	if next.Before(now) {
		next = now
	}
	if oldestChange == nil {
		return &next
	}
	debounce := time.Duration(debounceSeconds(state.Config)) * time.Second
	// A change whose stamp this build cannot read is treated as one that has
	// waited its debounce out, so a damaged row cannot hold a sync back.
	due := now
	if !oldestChange.IsZero() {
		due = oldestChange.Add(debounce)
	}
	if retry := lastAttempt.Add(debounce); retry.After(due) {
		due = retry
	}
	if due.Before(now) {
		due = now
	}
	if due.Before(next) {
		return &due
	}
	return &next
}

// Run serves until the context is cancelled, starting a sync whenever the
// settings say one is due. It reports failures through the log and the status
// row, never by stopping: a remote that is down must not end the loop.
func (engine *Engine) Run(ctx context.Context, logf func(string, ...any)) {
	if logf != nil {
		engine.logf = logf
	}
	for {
		timer := time.NewTimer(pollInterval)
		requested := false
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-engine.wake:
			timer.Stop()
			requested = true
		case <-timer.C:
		}
		if ctx.Err() != nil {
			return
		}
		due, err := engine.due(ctx, requested)
		if err != nil {
			if ctx.Err() == nil {
				engine.logf("sync schedule: %v", err)
			}
			continue
		}
		if !due {
			continue
		}
		runCtx, cancel := context.WithTimeout(ctx, runTimeout)
		_, err = engine.Sync(runCtx)
		cancel()
		if err != nil && ctx.Err() == nil && !errors.Is(err, ErrBusy) {
			engine.logf("sync: %v", err)
		}
	}
}

// due reports whether the settings now call for a run.
//
// An interval or cron trigger runs when the moment counted from the last sync
// arrives, and also when configuration was saved and has been left alone for
// the debounce, so a save brings the next sync forward instead of waiting out
// the schedule. A moment that passed while the process was stopped is due as
// soon as the process is back, because the plan is anchored at the last sync
// rather than at the current time. A manual trigger never runs on its own.
// requested is the one exception: a save that just pointed this device at a
// remote, or a passphrase that just arrived, asks for a run whatever the trigger
// says, because the user is waiting for the device to meet the remote it was
// told about.
func (engine *Engine) due(ctx context.Context, requested bool) (bool, error) {
	state, err := engine.store.SyncState(ctx)
	if err != nil {
		return false, err
	}
	if !ready(state) {
		return false, nil
	}
	if requested {
		return true, nil
	}
	engine.runMu.Lock()
	lastAttempt := engine.lastAttempt
	engine.runMu.Unlock()
	now := engine.now()
	planned := plannedRunAt(state, planAnchor(state, lastAttempt, now.Location()))
	// A manual trigger, and an expression whose plan cannot be computed, never
	// run on their own; only requested runs do.
	if planned == nil {
		return false, nil
	}
	if !now.Before(*planned) {
		return true, nil
	}
	oldest, err := engine.oldestPendingChange(ctx)
	if err != nil {
		return false, err
	}
	if oldest == nil {
		return false, nil
	}
	// A save is packaged once it has been left alone for the debounce, and a
	// failed run waits a debounce before trying again.
	debounce := time.Duration(debounceSeconds(state.Config)) * time.Second
	due := now
	if !oldest.IsZero() {
		due = oldest.Add(debounce)
	}
	if retry := lastAttempt.Add(debounce); retry.After(due) {
		due = retry
	}
	return !now.Before(due), nil
}

func debounceSeconds(config contract.SyncConfig) int {
	if config.Trigger.DebounceSeconds >= contract.MinSyncDebounceSeconds {
		return config.Trigger.DebounceSeconds
	}
	return defaultDebounceSeconds
}

// Sync runs one sync now, whatever the schedule says. It is what the control
// API's manual run and the desktop's "sync now" call.
func (engine *Engine) Sync(ctx context.Context) (contract.SyncStatus, error) {
	if !engine.admission.Begin() {
		return contract.SyncStatus{}, ErrBusy
	}
	defer engine.admission.End()
	engine.runMu.Lock()
	if engine.running {
		engine.runMu.Unlock()
		return contract.SyncStatus{}, fmt.Errorf("%w: a sync is already running", storage.ErrConflict)
	}
	engine.running = true
	engine.lastAttempt = engine.now()
	engine.runMu.Unlock()
	defer func() {
		engine.runMu.Lock()
		engine.running = false
		engine.runMu.Unlock()
	}()

	err := engine.syncOnce(ctx)
	// A failed run must still leave the status readable, so the error is
	// recorded and also returned.
	if err != nil {
		engine.recordFailure(ctx, err)
	}
	status, statusErr := engine.Status(ctx)
	if statusErr != nil {
		return contract.SyncStatus{}, statusErr
	}
	return status, err
}

func (engine *Engine) recordFailure(ctx context.Context, err error) {
	if errors.Is(err, ErrBusy) {
		// Another device is syncing. That is not this device's failure.
		return
	}
	if ctx.Err() != nil {
		return
	}
	_ = engine.store.RecordSyncResult(ctx, contract.RemoteIdentity{}, nil, err.Error())
}

// syncOnce is one compare-and-swap cycle against the remote.
//
// The whole cycle repeats when the conditional write is refused, because that
// means another device wrote the package between this device's read and write.
// The merge is idempotent, so repeating it with the newer package is safe.
func (engine *Engine) syncOnce(ctx context.Context) error {
	state, err := engine.store.SyncState(ctx)
	if err != nil {
		return err
	}
	if state.Config.Remote.Kind == contract.SyncRemoteConnect {
		return fmt.Errorf("%w: Connect is driven by the desktop host", ErrNotConfigured)
	}
	if !state.Config.Enabled {
		return ErrNotConfigured
	}
	if !state.Configured {
		return fmt.Errorf("%w: no remote is set", ErrNotConfigured)
	}
	if err := contract.ValidateSyncConfig(state.Config); err != nil {
		return fmt.Errorf("%w: %v", ErrNotConfigured, err)
	}
	key, salt, err := engine.store.SyncKey(ctx)
	if err != nil {
		if errors.Is(err, secretstore.ErrNotFound) {
			return ErrPassphraseRequired
		}
		return err
	}
	defer clear(key)
	params, err := rawseal.ParseKDFJSON(string(state.KeyParams))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrPassphraseRequired, err)
	}
	target, err := engine.remote(state)
	if err != nil {
		return err
	}
	identity, err := target.Identity(ctx)
	if err != nil {
		return err
	}
	if state.RemoteIdentity != "" && state.RemoteIdentity != identity {
		// The configuration points somewhere else than the package this device
		// last agreed with. Merging the two would import unrelated settings, so
		// the merge base is dropped, the new remote is pinned, and the change is
		// reported once.
		if err := engine.store.ResetBaseline(ctx); err != nil {
			return err
		}
		if err := engine.store.RecordSyncResult(ctx, contract.RemoteIdentity{Identity: identity}, nil,
			ErrRemoteChanged.Error()); err != nil {
			return err
		}
		return ErrRemoteChanged
	}

	lease, err := remote.Acquire(ctx, target, state.DeviceID, engine.leaseTTL, engine.now)
	if err != nil {
		return err
	}
	defer func() {
		releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if err := lease.Release(releaseCtx); err != nil {
			engine.logf("sync lock release: %v", err)
		}
	}()

	base, hasBase, err := engine.baseline(ctx, state)
	if err != nil {
		return err
	}
	if state.Config.ForcePush {
		return engine.forcePush(ctx, state, target, identity, key, salt, params, base, hasBase)
	}
	scope := state.Config.Scope
	kinds := inScope(scope)
	// snapshotAt is the moment this device's rows are read. The change log is
	// cleared only through it, so a save that lands during the run stays in the
	// log and is packaged by the next one instead of being marked as synced.
	snapshotAt := engine.now().UTC()
	// options starts from whether this device has ever exchanged a package with
	// this remote: without a base there is no ancestor, and the merge falls back
	// to adopting the remote for what this device never changed itself.
	options := MergeOptions{FirstContact: !hasBase}
	for attempt := 0; attempt < maxWriteAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		remoteDoc, etag, exists, err := engine.readRemote(ctx, target, key)
		if err != nil {
			return err
		}
		local, err := engine.local().localDocument(ctx, state, base, snapshotAt)
		if err != nil {
			return err
		}
		changed, err := engine.changedEntities(ctx)
		if err != nil {
			return err
		}
		options.LocallyChanged = changed
		// Only the kinds this device's settings select take part in the merge.
		// The rest travel through unchanged, so a setting turned off here never
		// reads as a deletion of the other device's data.
		merged, notices, err := Merge(restrict(base, kinds), local, restrict(remoteDoc, kinds), options)
		if err != nil {
			return err
		}
		// Base first, remote last: a kind this device does not write has to
		// carry the remote's copy, not the one this device last synced.
		carryThrough(merged, kinds, base, remoteDoc)
		pruneOrphans(&merged)
		merged.Version = syncDocumentVersion(scope.Tokens, merged, base, hasBase, remoteDoc, exists)
		if err := engine.local().apply(ctx, local, merged, scope); err != nil {
			return err
		}
		encoded, err := merged.Encode()
		if err != nil {
			return fmt.Errorf("encode sync package: %w", err)
		}
		pkg, err := syncseal.SealWithKey(key, encoded, salt, params)
		if err != nil {
			return err
		}
		payload, err := syncseal.Marshal(pkg)
		if err != nil {
			return err
		}
		expected := etag
		if !exists {
			expected = ""
		}
		storedTag, err := target.Write(ctx, payload, expected)
		if errors.Is(err, remote.ErrPrecondition) {
			// Another device wrote the package first. Read it again and redo the
			// merge against it rather than overwriting its change.
			continue
		}
		if err != nil {
			return err
		}
		if err := engine.finish(ctx, state, encoded, merged.Revision, identity, storedTag, snapshotAt); err != nil {
			return err
		}
		engine.rememberNotices(notices)
		return nil
	}
	return fmt.Errorf("%w: the remote package kept changing", storage.ErrConflict)
}

// forcePush replaces the package at the remote with this device's own
// configuration instead of merging with what is stored there.
//
// It answers the case the flag exists for: the remote holds a package this
// device cannot open, because the passphrase changed or the package was written
// somewhere else, and waiting for a merge would mean never publishing from here.
// The stored package is still read first, so the kinds this device does not
// carry travel through unchanged whenever it opens, and the write stays
// conditional on the entity tag that was read: a device that wrote in between is
// read again rather than silently overwritten. This device's own rows are left
// alone — they are what is being published — and are only compared afterwards,
// when the next merge resolves the package against them.
func (engine *Engine) forcePush(
	ctx context.Context,
	state storage.SyncStateRecord,
	target remote.Remote,
	identity string,
	key, salt []byte,
	params syncseal.KDFParams,
	base Document,
	hasBase bool,
) error {
	kinds := inScope(state.Config.Scope)
	snapshotAt := engine.now().UTC()
	local, err := engine.local().localDocument(ctx, state, base, snapshotAt)
	if err != nil {
		return err
	}
	for attempt := 0; attempt < maxWriteAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		payload, etag, exists, err := target.Read(ctx)
		if err != nil {
			return err
		}
		sources := []Document{base}
		var remoteDoc Document
		if exists {
			if remoteDoc, err = openRemotePackage(payload, key); err != nil {
				// A force push can replace a package this device cannot open.
				engine.logf("sync force push: the stored package did not open: %v", err)
			} else {
				sources = append(sources, remoteDoc)
			}
		}
		// Rebuild the carried groups and format version after every failed
		// conditional write. Reusing the first payload could overwrite newer
		// out-of-scope tokens or downgrade a remote that has just become v2.
		published := restrict(local, kinds)
		carryThrough(published, kinds, sources...)
		pruneOrphans(&published)
		published.Version = syncDocumentVersion(state.Config.Scope.Tokens, published, base, hasBase, remoteDoc, exists)
		published.Revision = base.Revision + 1
		encoded, err := published.Encode()
		if err != nil {
			return fmt.Errorf("encode sync package: %w", err)
		}
		pkg, err := syncseal.SealWithKey(key, encoded, salt, params)
		if err != nil {
			return err
		}
		marshalled, err := syncseal.Marshal(pkg)
		if err != nil {
			return err
		}
		expected := etag
		if !exists {
			expected = ""
		}
		storedTag, err := target.Write(ctx, marshalled, expected)
		if errors.Is(err, remote.ErrPrecondition) {
			continue
		}
		if err != nil {
			return err
		}
		if err := engine.finish(ctx, state, encoded, published.Revision, identity, storedTag, snapshotAt); err != nil {
			return err
		}
		engine.rememberNotices([]Notice{{
			Kind:       "remote",
			Name:       engine.deviceName(state.Config),
			Resolution: ResolutionForcePushed,
			At:         snapshotAt,
		}})
		return nil
	}
	return fmt.Errorf("%w: the remote package kept changing", storage.ErrConflict)
}

// finish records a run that stored its package: the base this device now shares
// with the remote, the remote it pinned, and how far the change log and the
// tombstones have been accounted for. A one-shot force push is disarmed here, so
// the run after this one merges again rather than overwriting the remote twice.
func (engine *Engine) finish(
	ctx context.Context,
	state storage.SyncStateRecord,
	payload []byte,
	revision int64,
	identity, etag string,
	through time.Time,
) error {
	if err := engine.store.PutBaseline(ctx, payload, revision); err != nil {
		return err
	}
	syncedAt := engine.now().UTC()
	if err := engine.store.RecordSyncResult(ctx, contract.RemoteIdentity{
		Identity: identity, ETag: etag, Revision: revision,
	}, &syncedAt, ""); err != nil {
		return err
	}
	if err := engine.store.ClearChangesThrough(ctx, through); err != nil {
		return err
	}
	if err := engine.store.RetainTombstonesThrough(ctx, through); err != nil {
		return err
	}
	if err := engine.store.DeleteTombstonesBefore(ctx, through.Add(-tombstoneRetention)); err != nil {
		return err
	}
	if !state.Config.ForcePush {
		return nil
	}
	return engine.store.ConsumeForcePush(ctx, state.ForcePushGeneration)
}

// A scope without tokens or pooled key credentials can still exchange v1
// packages with older devices. Once tokens participate, v2 persists so a v1
// writer cannot silently drop them. Once pooled key credentials participate,
// v3 persists so a v2 writer cannot silently drop them.
func syncDocumentVersion(tokens bool, outgoing Document, base Document, hasBase bool, remoteDoc Document, exists bool) int {
	requiresV3 := func(document Document) bool {
		return document.Version >= PackageVersion || len(document.Entities[KindServiceKeyCredential]) > 0
	}
	if len(outgoing.Entities[KindServiceKeyCredential]) > 0 ||
		(hasBase && requiresV3(base)) ||
		(exists && requiresV3(remoteDoc)) {
		return PackageVersion
	}
	requiresV2 := func(document Document) bool {
		return document.Version >= v2PackageVersion || len(document.Entities[KindAccessToken]) > 0
	}
	if tokens || len(outgoing.Entities[KindAccessToken]) > 0 ||
		(hasBase && requiresV2(base)) ||
		(exists && requiresV2(remoteDoc)) {
		return v2PackageVersion
	}
	return legacyPackageVersion
}

// tombstoneRetention is how long a deletion is remembered. It bounds how long
// a device that was offline can come back and still learn about it.
const tombstoneRetention = 90 * 24 * time.Hour

// baseline returns the package this device last synced with, and whether one
// was stored at all. A base this build cannot read is dropped rather than
// blocking sync, and counts as no base: the run that follows then meets the
// remote as a first contact instead of publishing over it.
func (engine *Engine) baseline(ctx context.Context, state storage.SyncStateRecord) (Document, bool, error) {
	encoded, _, err := engine.store.Baseline(ctx)
	if err != nil {
		if errors.Is(err, secretstore.ErrNotFound) {
			return NewDocument(state.DeviceID, 0, time.Time{}), false, nil
		}
		return Document{}, false, err
	}
	decoded, err := Decode(encoded)
	if err != nil {
		engine.logf("sync baseline reset: %v", err)
		if err := engine.store.ResetBaseline(ctx); err != nil {
			return Document{}, false, err
		}
		return NewDocument(state.DeviceID, 0, time.Time{}), false, nil
	}
	return decoded, true, nil
}

// changedEntities names the entities this device changed itself, read from the
// change log. After a successful run the log is cleared, so what it holds is
// what has happened since the last sync with this remote; a device that has
// never synced has never cleared it, and the set is then everything the user has
// changed since the installation.
func (engine *Engine) changedEntities(ctx context.Context) (LocallyChanged, error) {
	changes, err := engine.store.ChangesSince(ctx, time.Time{})
	if err != nil {
		return nil, err
	}
	changed := NewLocallyChanged()
	for _, change := range changes {
		changed.Add(change.Kind, change.EntityID)
	}
	return changed, nil
}

// readRemote returns the package stored at the remote, opened with this
// device's cached key. A package that does not open is reported as a passphrase
// mismatch rather than replaced: overwriting it would destroy the other
// device's configuration.
func (engine *Engine) readRemote(ctx context.Context, target remote.Remote, key []byte) (Document, string, bool, error) {
	payload, etag, exists, err := target.Read(ctx)
	if err != nil {
		return Document{}, "", false, err
	}
	if !exists {
		return NewDocument("", 0, time.Time{}), etag, false, nil
	}
	decoded, err := openRemotePackage(payload, key)
	if err != nil {
		return Document{}, "", false, err
	}
	return decoded, etag, true, nil
}

// openRemotePackage parses one stored package and opens it with this device's
// key. A package sealed under another passphrase reports a mismatch, which is a
// fact about the remote rather than a fault of this run.
func openRemotePackage(payload, key []byte) (Document, error) {
	pkg, err := syncseal.Parse(payload)
	if err != nil {
		return Document{}, fmt.Errorf("%w: %v", syncseal.ErrPackage, err)
	}
	plaintext, err := syncseal.OpenWithKey(pkg, key)
	if err != nil {
		return Document{}, ErrPassphraseMismatch
	}
	defer clear(plaintext)
	return Decode(plaintext)
}

func (engine *Engine) remote(state storage.SyncStateRecord) (remote.Remote, error) {
	return remote.New(remote.Config{
		Kind:       state.Config.Remote.Kind,
		Endpoint:   state.Config.Remote.Endpoint,
		Path:       state.Config.Remote.Path,
		Region:     state.Config.Remote.Region,
		Username:   state.Config.Remote.Username,
		Password:   state.Config.Remote.Password,
		AccessKey:  state.Config.Remote.AccessKey,
		SecretKey:  state.Config.Remote.SecretKey,
		Addressing: state.Config.Remote.Addressing,
	}, engine.client, engine.now)
}

// rememberNotices keeps the most recent merge decisions for the status surface.
func (engine *Engine) rememberNotices(notices []Notice) {
	if len(notices) == 0 {
		return
	}
	engine.noticeMu.Lock()
	defer engine.noticeMu.Unlock()
	for _, notice := range notices {
		engine.notices = append(engine.notices, contract.SyncConflictNotice{
			Kind:       notice.Kind,
			Name:       notice.Name,
			Resolution: notice.Resolution,
			At:         notice.At,
		})
	}
	if len(engine.notices) > noticeLimit {
		engine.notices = engine.notices[len(engine.notices)-noticeLimit:]
	}
}

// recentNotices returns the kept merge decisions, newest last.
func (engine *Engine) recentNotices() []contract.SyncConflictNotice {
	engine.noticeMu.Lock()
	defer engine.noticeMu.Unlock()
	if len(engine.notices) == 0 {
		return nil
	}
	return append([]contract.SyncConflictNotice(nil), engine.notices...)
}

// encodeSecret is how a credential travels inside a package: base64 of the
// plaintext, which the sealing layer then protects.
func encodeSecret(plaintext []byte) string {
	return base64.StdEncoding.EncodeToString(plaintext)
}

func decodeSecret(encoded string) ([]byte, error) {
	plaintext, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, fmt.Errorf("%w: credential is not base64", syncseal.ErrPackage)
	}
	return plaintext, nil
}
