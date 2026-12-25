package raw

import (
	"context"
	"errors"
	"unicode/utf8"

	"github.com/QuantumNous/astrlink/desktop/internal/bridge"
)

// Approver is an unbound capability for one native approval surface.
type Approver struct {
	raw  Raw
	live func(uint64, string) bool
}

func NewApprover(r Raw, live func(surfaceGen uint64, grantID string) bool) *Approver {
	return &Approver{raw: r, live: live}
}

func validDecision(decision string) bool {
	switch decision {
	case "once", "until_lock", "window_1h", "deny":
		return true
	}
	return false
}

func validProof(arg *ProofArg) bool {
	if arg == nil {
		return false
	}
	switch arg.Kind {
	case "password":
		if arg.Password == nil || !utf8.ValidString(*arg.Password) {
			return false
		}
		_, err := checkedPassword(*arg.Password)
		return err == nil
	case "biometric":
		return arg.Password == nil
	}
	return false
}

// Decide never accepts a renderer identity, even one named for this window.
// The second check fences off a prompt that outlived its displayed request.
func (a *Approver) Decide(ctx context.Context, surfaceGen uint64, grantID, decision string, arg *ProofArg) (ProofOutcome, error) {
	if a == nil || !nativeCaller(ctx) || a.live == nil || !a.live(surfaceGen, grantID) || ctx.Err() != nil {
		return ProofOutcome{}, bridge.ErrUnauthorized
	}
	if err := ValidateGrantID(grantID); err != nil {
		return ProofOutcome{}, err
	}
	if !validDecision(decision) || (decision == "deny" && arg != nil) || (decision != "deny" && !validProof(arg)) {
		return ProofOutcome{}, errors.New("invalid raw access decision or proof")
	}
	var proof *Proof
	if decision != "deny" {
		var refusal *ProofOutcome
		proof, refusal = a.raw.proof(*arg, approveReason)
		if !a.live(surfaceGen, grantID) || ctx.Err() != nil {
			if proof != nil {
				clear(proof.Biometric)
			}
			return ProofOutcome{}, bridge.ErrUnauthorized
		}
		if refusal != nil {
			return *refusal, nil
		}
		if arg.Kind == "biometric" && len(proof.Biometric) != BiometricKeyBytes {
			clear(proof.Biometric)
			return ProofOutcome{Outcome: OutcomeBiometricUnavailable}, nil
		}
	}
	outcome, err := a.raw.decide(ctx, grantID, decision, proof)
	if proof != nil {
		clear(proof.Biometric)
	}
	_ = a.raw.Core.PollObservers(ctx)
	if outcome.Outcome == OutcomeDecided && (outcome.decidedID != grantID || outcome.decidedMode != decision) {
		return ProofOutcome{}, errors.New("raw access decision response does not match request")
	}
	return outcome, err
}
