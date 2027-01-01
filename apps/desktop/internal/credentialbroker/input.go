package credentialbroker

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"io"
	"net/http"
	"runtime"

	"github.com/QuantumNous/astrlink/desktop/internal/agentinput"
	"github.com/QuantumNous/astrlink/desktop/internal/wsl"
)

// localUserKey requires a same-user socket or authenticated loopback client
// even when we cannot attribute the caller to a known agent.
type localUserKey struct{}

// The Skill sends the declaration and session hints together on curl stdin.
// Session IDs must not appear in the command line or a temporary file.
const maxInputBody = agentinput.MaxRequest + 2048

func (b *Broker) beginRequest() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed || b.busy {
		return false
	}
	b.busy = true
	return true
}

func (b *Broker) endRequest() {
	b.mu.Lock()
	b.busy = false
	b.mu.Unlock()
}

// serveInput never uses an API grant and cannot return a secret to the caller.
// Only the native review can authorize this exact, single operation.
func (b *Broker) serveInput(w http.ResponseWriter, r *http.Request, reject func(int, string)) {
	ctx := r.Context()
	if ctx.Value(localUserKey{}) != true || r.ContentLength <= 0 || r.ContentLength > maxInputBody ||
		len(r.Header.Values("Content-Type")) != 1 || r.Header.Get("Content-Type") != "application/json" ||
		len(r.Header.Values("X-AstrLink-Client")) != 1 || r.Header.Get("X-AstrLink-Client") != "local-skill" {
		reject(403, "request_not_allowed")
		return
	}
	for _, header := range []string{"Origin", "Referer", "Sec-Fetch-Site", reuseHeader, switchHeader, reasonHeader, fieldsHeader, "X-HTTP-Method-Override"} {
		if len(r.Header.Values(header)) > 0 {
			reject(403, "request_not_allowed")
			return
		}
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxInputBody+1))
	var envelope agentinput.Envelope
	if err != nil || int64(len(raw)) != r.ContentLength || jsonv2.Unmarshal(raw, &envelope, jsonv2.RejectUnknownMembers(true)) != nil {
		reject(400, "invalid_input_request")
		return
	}
	var req *agentinput.Request
	if r.RequestURI != apiPath {
		req, err = agentinput.Parse(envelope.Request)
		if err != nil || (req.Kind == agentinput.Terminal) != (r.RequestURI == terminalPath) {
			reject(400, "invalid_input_request")
			return
		}
	}
	if r.RequestURI == terminalPath && !b.trustedTerminal(r) {
		reject(403, "terminal_unavailable")
		return
	}
	if !b.beginRequest() {
		reject(429, "request_busy")
		return
	}
	defer b.endRequest()
	var rt agentinput.Runtime
	platform := map[string]string{"darwin": "macOS", "windows": "Windows", "linux": "Linux"}[runtime.GOOS]
	if len(r.Header.Values(wslHeader)) > 0 || len(r.Header.Values(wslPeerHeader)) > 0 {
		var ok bool
		ctx, ok = b.wslContext(ctx, r)
		source, verified := ctx.Value(wslKey{}).(wslSource)
		if !ok || !verified {
			reject(403, "wsl_unverified")
			return
		}
		platform = "WSL · " + source.name
		if req != nil && (req.Kind == agentinput.Process || req.Kind == agentinput.Terminal) {
			launcher, err := wsl.Program()
			if err != nil {
				reject(403, "wsl_unverified")
				return
			}
			rt = agentinput.Runtime{WSL: launcher, Distribution: source.name, BootID: source.boot}
		}
	}
	scope := requestScopeWithHints(r.WithContext(ctx), "", agentinput.Placeholder, envelope.Sessions)
	if r.RequestURI == apiPath {
		b.serveAPI(ctx, w, envelope.Request, scope, reject)
		return
	}
	view := BrokerApproval{Scheme: "fields", Input: req, Fields: req.Fields, Reason: req.Reason, Resource: platform, RemoteResource: platform, Sources: b.sources.names("fields")}
	if req.Kind == agentinput.Placeholder || req.UsesPlaceholder() {
		if scope.label() == "" {
			reject(403, "session_required")
			return
		}
		if !b.availableInputs(scope, req.Fields) {
			reject(403, "placeholder_unavailable")
			return
		}
		view.Resource += " · " + scope.label()
	} else if req.Kind == agentinput.Terminal && scope.label() != "" {
		view.Resource += " · " + scope.label()
	}
	var program *agentinput.Program
	if view.IsProcess() {
		program, err = rt.ResolveRequest(ctx, req)
		if err != nil {
			reject(400, "program_unavailable")
			return
		}
		view.Host = program.ReviewPath()
	}
	if view.IsTerminal() {
		b.serveTerminal(ctx, w, view, program, rt, scope)
		return
	}
	agent := agentName(ctx)
	d, approved := b.review(ctx, cacheScope{}, view)
	defer d.clearInputs()
	if !approved || ctx.Err() != nil {
		b.record(agent, req.Kind, "", 403, "denied", false)
		reject(403, "denied")
		return
	}
	if req.Kind == agentinput.Placeholder {
		markers, ok := b.protectInputs(scope, req.Fields, d.values)
		if !ok {
			reject(403, "placeholder_unavailable")
			return
		}
		b.record(agent, req.Kind, "", 200, "protected", false)
		enc := json.NewEncoder(w)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(map[string]any{"placeholders": markers})
		return
	}
	if req.UsesPlaceholder() {
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(ctx)
		defer cancel()
		release, ok := b.takeInputs(scope, req.Fields, d.values, cancel)
		defer release()
		if !ok {
			reject(403, "placeholder_unavailable")
			return
		}
	}
	plan := *req
	plan.FilteredOutput = d.filteredOutput
	result, err := program.Run(ctx, &plan, d.values)
	if err != nil {
		b.record(agent, req.Kind, "", 422, "process_failed", false)
		reject(422, "process_failed")
		return
	}
	defer clear(result.Stdout)
	defer clear(result.Stderr)
	reply := processReply{ExitCode: result.ExitCode}
	if d.filteredOutput {
		reply = b.filterProcessOutput(ctx, result, d.values)
	} else if req.FilteredOutput {
		reply.Output = "withheld"
	}
	if result.ExitCode == 0 {
		b.record(agent, req.Kind, "", 200, "executed", false)
	} else {
		b.record(agent, req.Kind, "", 422, "process_failed", false)
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(reply)
}
