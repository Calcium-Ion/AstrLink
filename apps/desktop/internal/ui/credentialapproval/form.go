// Package credentialapproval renders one native, request-scoped broker review.
package credentialapproval

import (
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/QuantumNous/astrlink/desktop/internal/credentialbroker"
)

// All inputs belong to the window scope. Only a validated answer leaves
// the graph, and only through the callbacks bound by the broker.
type form struct {
	cx      *core.Scope
	request credentialbroker.BrokerApproval
	command *credentialbroker.RemoteCommandPreview
	review  credentialbroker.Review

	username, secret, source, choice, filter                         *core.Signal[string]
	values                                                           []*core.Signal[string]
	remember, trustProgram, filteredOutput, busy, loading, attempted *core.Signal[bool]
	errorKey, opened                                                 *core.Signal[string]
	choices                                                          *core.Signal[[]credentialbroker.BrokerChoice]
	now                                                              *core.Signal[time.Time]

	usernameRef *core.Ref
	secretRef   *core.Ref
	fieldRefs   []*core.Ref
}

func newForm(cx *core.Scope, request credentialbroker.BrokerApproval, review credentialbroker.Review) *form {
	f := &form{
		cx: cx, request: request, review: review, command: request.CommandPreview(),
		username: core.NewSignal(cx, ""), secret: core.NewSignal(cx, ""),
		source: core.NewSignal(cx, "manual"), choice: core.NewSignal(cx, ""), filter: core.NewSignal(cx, ""),
		remember:       core.NewSignal(cx, false),
		filteredOutput: core.NewSignal(cx, request.OffersFilteredOutput()),
		trustProgram:   core.NewSignal(cx, false),
		busy:           core.NewSignal(cx, false), loading: core.NewSignal(cx, false),
		attempted: core.NewSignal(cx, false),
		errorKey:  core.NewSignal(cx, ""), opened: core.NewSignal(cx, ""),
		choices:     core.NewSignalFunc[[]credentialbroker.BrokerChoice](cx, nil, nil),
		now:         core.NewSignal(cx, cx.WallTime()),
		usernameRef: &core.Ref{},
		secretRef:   &core.Ref{},
	}
	for range request.Fields {
		f.values = append(f.values, core.NewSignal(cx, ""))
		f.fieldRefs = append(f.fieldRefs, &core.Ref{})
	}
	f.startClock(cx)
	cx.Cleanup(f.clear)
	cx.OnBackPress(func() bool {
		f.dismiss()
		return true
	})
	return f
}

func (f *form) startClock(cx *core.Scope) {
	if f.request.Expires <= 0 {
		return
	}
	deadline := time.UnixMilli(f.request.Expires)
	cx.Effect(func() {
		now := f.now.Get()
		rem := deadline.Sub(now)
		if rem <= 0 {
			return
		}
		interval := min(time.Second, rem)
		cx.AfterFunc(interval, func() { f.now.Set(cx.WallTime()) })
	})
}

func (f *form) remaining() time.Duration {
	if f.request.Expires <= 0 {
		return 0
	}
	return max(0, time.UnixMilli(f.request.Expires).Sub(f.now.Get()))
}

func (f *form) clearInputs() {
	f.secret.Set("")
	f.username.Set("")
	for _, value := range f.values {
		value.Set("")
	}
}

func (f *form) dismiss() {
	f.clear()
	if f.review.Dismiss != nil {
		f.review.Dismiss()
	}
}

func (f *form) clear() {
	f.clearInputs()
	f.choice.Set("")
	f.choices.Set(nil)
	f.filter.Set("")
}

func (f *form) canRemember() bool {
	r := f.request
	return r.RemoteDeviceName == "" && r.AllowRemember && r.Session != "" && r.Method == ""
}

func (f *form) working() bool { return f.busy.Get() || f.loading.Get() }

func (f *form) cannotApprove() bool {
	return f.working() ||
		f.request.IsProcess() && !f.request.IsTerminal() && !f.trustProgram.Get() ||
		f.source.Get() == "onepassword" && f.choice.Get() == ""
}

func (f *form) usernameIssue() credentialbroker.InputIssue {
	if f.request.Scheme != "basic" {
		return credentialbroker.IssueNone
	}
	issue := credentialbroker.DiagnoseUsername(f.username.Get())
	if issue == credentialbroker.IssueEmpty && !f.attempted.Get() {
		return credentialbroker.IssueNone
	}
	return issue
}

func (f *form) secretIssue() credentialbroker.InputIssue {
	if f.request.Scheme == "fields" || f.source.Get() != "manual" {
		return credentialbroker.IssueNone
	}
	issue := credentialbroker.DiagnoseSecret(f.request.Scheme, f.secret.Get())
	if issue == credentialbroker.IssueEmpty && !f.attempted.Get() {
		return credentialbroker.IssueNone
	}
	return issue
}

func (f *form) fieldIssue(index int) credentialbroker.InputIssue {
	if index < 0 || index >= len(f.request.Fields) {
		return credentialbroker.IssueNone
	}
	issue := f.request.DiagnoseField(index, f.values[index].Get())
	if issue == credentialbroker.IssueEmpty && !f.attempted.Get() {
		return credentialbroker.IssueNone
	}
	return issue
}

func (f *form) cleanSecret() {
	if f.busy.Get() {
		return
	}
	f.secret.Set(credentialbroker.CleanSecret(f.request.Scheme, f.secret.Get()))
	if f.errorKey.Get() == "errors.invalid_input" {
		f.errorKey.Set("")
	}
}

func (f *form) cleanField(index int) {
	if f.busy.Get() || index < 0 || index >= len(f.values) {
		return
	}
	f.values[index].Set(f.request.CleanFieldValue(index, f.values[index].Get()))
	if f.errorKey.Get() == "errors.invalid_input" {
		f.errorKey.Set("")
	}
}

func (f *form) focusFirstInvalid() {
	if f.request.Scheme == "basic" && credentialbroker.DiagnoseUsername(f.username.Get()) != credentialbroker.IssueNone {
		f.usernameRef.Focus()
		return
	}
	if f.request.Scheme != "fields" && f.source.Get() == "manual" &&
		credentialbroker.DiagnoseSecret(f.request.Scheme, f.secret.Get()) != credentialbroker.IssueNone {
		f.secretRef.Focus()
		return
	}
	for i, field := range f.request.Fields {
		if f.request.IsProtected(i) || field.Type == "select" {
			continue
		}
		if f.request.DiagnoseField(i, f.values[i].Get()) != credentialbroker.IssueNone {
			f.fieldRefs[i].Focus()
			return
		}
	}
}

func (f *form) nextFieldRef(after int) *core.Ref {
	for i := after + 1; i < len(f.request.Fields); i++ {
		if !f.request.IsProtected(i) && f.request.Fields[i].Type != "select" {
			return f.fieldRefs[i]
		}
	}
	return nil
}

func (f *form) firstSecretFieldRef() *core.Ref {
	for i, field := range f.request.Fields {
		if !f.request.IsProtected(i) && field.Type == "secret" {
			return f.fieldRefs[i]
		}
	}
	return nil
}

func (f *form) selectedChoice() *credentialbroker.BrokerChoice {
	id := f.choice.Get()
	if id == "" {
		return nil
	}
	for _, c := range f.choices.Get() {
		if c.ID == id {
			choice := c
			return &choice
		}
	}
	return nil
}

func (f *form) selectChoice(id string) {
	if f.busy.Get() {
		return
	}
	f.choice.Set(id)
	if f.errorKey.Get() == "errors.invalid_input" {
		f.errorKey.Set("")
	}
}

func (f *form) filteredChoices() (matched, unlinked []credentialbroker.BrokerChoice) {
	query := strings.ToLower(strings.TrimSpace(f.filter.Get()))
	for _, c := range f.choices.Get() {
		if query != "" && !strings.Contains(strings.ToLower(c.Title+" "+c.Vault), query) {
			continue
		}
		if c.Matched {
			matched = append(matched, c)
		} else {
			unlinked = append(unlinked, c)
		}
	}
	return matched, unlinked
}

func (f *form) submit(allow bool) {
	if f.busy.Get() || allow && f.cannotApprove() {
		return
	}
	a := credentialbroker.BrokerAnswer{Source: "deny"}
	if allow {
		a.Source = f.source.Get()
		// The terminal action explicitly approves filling this one command.
		// Desktop-launched commands still need the separate execution consent.
		a.TrustProgram = f.request.IsTerminal() || f.request.IsProcess() && f.trustProgram.Get()
		a.FilteredOutput = f.filteredOutput.Get()
		a.Remember = f.canRemember() && f.remember.Get()
		if f.request.Scheme == "basic" {
			a.Username = f.username.Get()
		}
		switch a.Source {
		case "manual":
			a.Secret = f.secret.Get()
		case "onepassword":
			a.Choice = f.choice.Get()
		}
		for _, value := range f.values {
			a.Values = append(a.Values, value.Get())
		}
		if f.request.RemoteDeviceName != "" && !a.FitsRemoteInput() {
			f.errorKey.Set("remoteAnswerTooLarge")
			return
		}
		if !f.request.ValidInput(a) {
			f.attempted.Set(true)
			f.errorKey.Set("errors.invalid_input")
			f.focusFirstInvalid()
			return
		}
	}
	f.busy.Set(true)
	f.errorKey.Set("")
	if allow {
		// Clear typed inputs immediately; keep non-secret vault choices so a
		// failed decision stays recoverable until the window closes.
		f.clearInputs()
	} else {
		f.clear()
	}
	go func() {
		// Success ends the review context and closes this surface.
		if err := f.review.Decide(a); err != nil {
			f.cx.Post(func() {
				f.busy.Set(false)
				f.fail(err)
			})
		}
	}()
}

// Never render arbitrary provider errors or command output.
func (f *form) fail(err error) {
	switch err.Error() {
	case "invalid_input", "source_unavailable", "stale_approval":
		f.errorKey.Set("errors." + err.Error())
	default:
		f.errorKey.Set("errors.failed")
	}
}

// Listing is a user action. Keychain and the selected 1Password credential
// are read by the broker only after approval.
func (f *form) choose(source string) {
	if f.working() {
		return
	}
	f.secret.Set("")
	f.errorKey.Set("")
	f.opened.Set("")
	f.choice.Set("")
	f.choices.Set(nil)
	f.filter.Set("")
	f.attempted.Set(false)
	f.source.Set(source)
	if source != "onepassword" {
		return
	}
	f.loading.Set(true)
	go func() {
		items, err := f.review.Choices()
		// Keep vault order within each group. Preselect only a single
		// exact host match, never an unlinked item.
		slices.SortStableFunc(items, func(a, b credentialbroker.BrokerChoice) int {
			if a.Matched == b.Matched {
				return 0
			}
			if a.Matched {
				return -1
			}
			return 1
		})
		f.cx.Post(func() {
			f.loading.Set(false)
			switch {
			case f.busy.Get():
				return
			case err != nil:
				f.fail(err)
			case len(items) == 0:
				f.errorKey.Set("noItems")
			default:
				f.choices.Set(items)
				if items[0].Matched && (len(items) == 1 || !items[1].Matched) {
					f.choice.Set(items[0].ID)
				}
			}
		})
	}()
}

func (f *form) openManager(name string, target *core.Ref) {
	if f.working() || f.source.Get() != "manual" {
		return
	}
	if target != nil {
		target.Focus()
	}
	f.errorKey.Set("")
	f.opened.Set("")
	f.loading.Set(true)
	go func() {
		err := f.review.OpenManager(name)
		f.cx.Post(func() {
			f.loading.Set(false)
			if err != nil {
				f.fail(err)
			} else {
				f.opened.Set(name)
			}
		})
	}()
}
