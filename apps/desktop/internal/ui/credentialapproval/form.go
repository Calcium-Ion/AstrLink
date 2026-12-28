// Package credentialapproval renders one native, request-scoped broker review.
package credentialapproval

import (
	"slices"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/QuantumNous/astrlink/desktop/internal/credentialbroker"
)

// All inputs belong to the window scope. Only a validated answer leaves
// the graph, and only through the callbacks bound by the broker.
type form struct {
	cx      *core.Scope
	request credentialbroker.BrokerApproval
	review  credentialbroker.Review

	username, secret, source, choice                      *core.Signal[string]
	values                                                []*core.Signal[string]
	remember, trustProgram, filteredOutput, busy, loading *core.Signal[bool]
	errorKey, opened                                      *core.Signal[string]
	choices                                               *core.Signal[[]credentialbroker.BrokerChoice]
}

func newForm(cx *core.Scope, request credentialbroker.BrokerApproval, review credentialbroker.Review) *form {
	f := &form{
		cx: cx, request: request, review: review,
		username: core.NewSignal(cx, ""), secret: core.NewSignal(cx, ""),
		source: core.NewSignal(cx, "manual"), choice: core.NewSignal(cx, ""),
		remember: core.NewSignal(cx, false), filteredOutput: core.NewSignal(cx, request.IsProcess() && request.Input.FilteredOutput), trustProgram: core.NewSignal(cx, false), busy: core.NewSignal(cx, false), loading: core.NewSignal(cx, false),
		errorKey: core.NewSignal(cx, ""), opened: core.NewSignal(cx, ""),
		choices: core.NewSignalFunc[[]credentialbroker.BrokerChoice](cx, nil, nil),
	}
	for range request.Fields {
		f.values = append(f.values, core.NewSignal(cx, ""))
	}
	cx.Cleanup(f.clear)
	cx.OnBackPress(func() bool {
		f.clear()
		review.Dismiss()
		return true
	})
	return f
}

func (f *form) clearInputs() {
	f.secret.Set("")
	f.username.Set("")
	for _, value := range f.values {
		value.Set("")
	}
}

func (f *form) clear() {
	f.clearInputs()
	f.choice.Set("")
	f.choices.Set(nil)
}

func (f *form) working() bool { return f.busy.Get() || f.loading.Get() }

func (f *form) cannotApprove() bool {
	return f.working() || f.request.IsProcess() && !f.request.IsTerminal() && !f.trustProgram.Get() || f.source.Get() == "onepassword" && f.choice.Get() == ""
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
		a.Remember = f.request.Session != "" && f.remember.Get()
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
		if !f.request.ValidInput(a) {
			f.errorKey.Set("errors.invalid_input")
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
	target.Focus()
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
