package ingress

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/claudeofficial"
	"github.com/QuantumNous/astrlink/core/internal/endpoint"
	"github.com/QuantumNous/astrlink/core/internal/networkproxy"
	"github.com/QuantumNous/astrlink/core/internal/planner"
	"github.com/QuantumNous/astrlink/core/internal/providerapi"
	"github.com/QuantumNous/astrlink/core/internal/subscription"
	"github.com/QuantumNous/astrlink/core/internal/transport"
)

// maxConcurrentDiscoveryFetches bounds the model discovery fan-out. The limit
// is deliberately small and fixed; additional capable endpoints wait for a
// free worker instead of opening unbounded concurrent upstream connections.
const maxConcurrentDiscoveryFetches = 4

// defaultDiscoveryTimeout bounds one upstream model-list fetch. Discovery
// listings are small documents and must not reuse the inference response-start
// timeout, which defaults to unlimited so slow non-stream generations can wait
// for headers.
const defaultDiscoveryTimeout = 60 * time.Second

var errDiscoveryResponseInvalid = errors.New("upstream model discovery response cannot be aggregated")

type discoveryOutcome uint8

const (
	// discoveryOutcomeExcluded covers candidates rejected before upstream I/O:
	// plan/capability, credential, configuration, privacy, or an upstream
	// rate-limit cooldown.
	discoveryOutcomeExcluded discoveryOutcome = iota
	// discoveryOutcomeAborted marks client cancellation.
	discoveryOutcomeAborted
	// discoveryOutcomeFailed marks a fetch that did not produce a usable
	// model list.
	discoveryOutcomeFailed
	// discoveryOutcomeFetched marks a fetch that produced a usable model list.
	discoveryOutcomeFetched
)

type discoveryResult struct {
	outcome    discoveryOutcome
	entries    []discoveryEntry
	warning    string
	failure    executionFailure
	privacyErr error
	rateLimit  *endpoint.RateLimitedCandidate
	statusCode int
}

// discoveryEntry keeps the upstream's original entry bytes together with the
// public model ID used for conflict handling.
type discoveryEntry struct {
	id            string
	raw           json.RawMessage
	codexCatalog  json.RawMessage
	metadataInput []string
}

// aggregateModelDiscovery serves a model listing from every capable enabled
// candidate instead of relaying to a single one. Candidates arrive in the
// resolver's deterministic routing order — configured service order, then
// service ID — and the first candidate returning a public model ID wins any
// conflict, so discovery names the same upstream that routing would select
// for that ID. Each request fans out fresh; there is no discovery cache in
// Alpha. Enabled model redirects add their source names next to listed
// targets.
func (handler *Handler) aggregateModelDiscovery(
	writer http.ResponseWriter,
	request *http.Request,
	classified Request,
	candidates []endpoint.Resolved,
	settings contract.RoutingSettings,
) {
	if request.Context().Err() != nil {
		return
	}
	groups := groupDiscoveryCandidatesByService(candidates)
	groupCandidates := make([]endpoint.Resolved, len(groups))
	for index, group := range groups {
		groupCandidates[index] = group[0]
	}
	results := make([]discoveryResult, len(groups))
	indexes := make(chan int)
	var group sync.WaitGroup
	for range min(maxConcurrentDiscoveryFetches, len(groups)) {
		group.Add(1)
		go func() {
			defer group.Done()
			for index := range indexes {
				results[index] = handler.fetchModelDiscoveryGroup(request, classified, groups[index])
			}
		}()
	}
	for index := range groups {
		indexes <- index
	}
	close(indexes)
	group.Wait()

	if request.Context().Err() != nil {
		return
	}
	// Privacy stays fail closed for the whole request, matching the execution
	// path: an unavailable or blocking policy must not be silently narrowed
	// into skipping one endpoint's contribution.
	for _, result := range results {
		if result.privacyErr != nil {
			handler.writePrivacyError(writer, request, result.privacyErr)
			return
		}
	}
	if session := recordSessionFromContext(request.Context()); session != nil {
		decision := "allow"
		outcome := contract.PrivacyDecisionAllow
		for _, result := range results {
			if result.warning != "" {
				decision = "warn"
				outcome = contract.PrivacyDecisionWarn
			}
		}
		session.notePrivacyDecision(decision, contract.RequestStatusSucceeded)
		session.notePrivacyOutcome(outcome, nil, nil, nil)
	}
	merged, succeeded := mergeDiscoveryEntries(results)
	if succeeded == 0 {
		handler.writeDiscoveryFailure(writer, request, classified, results)
		return
	}
	visible := merged[:0]
	for _, entry := range merged {
		if entry.id != contract.AstrLinkAutoModelID && entry.id != "models/"+contract.AstrLinkAutoModelID {
			visible = append(visible, entry)
		}
	}
	var body []byte
	var err error
	merged, err = appendRedirectDiscoveryEntries(classified.Protocol, visible, settings.ModelRedirects)
	if err == nil {
		upstreamOnly := classified.Protocol == contract.ProtocolOpenAIModels && request.Header.Get(contract.CodexUpstreamCatalogHeader) == "1"
		if upstreamOnly || wantsCodexModelCatalog(request, classified.Protocol) {
			body, err = handler.routedCodexCatalog(request, merged, results, groupCandidates, settings, upstreamOnly)
		} else {
			body, err = encodeDiscoveryList(classified.Protocol, merged)
		}
	}

	if err != nil {
		writeInferenceError(
			writer,
			http.StatusInternalServerError,
			"discovery_aggregation_failed",
			"aggregated model list could not be encoded",
			true,
			nil,
		)
		return
	}
	header := writer.Header()
	for _, result := range results {
		if result.outcome == discoveryOutcomeFetched && result.warning != "" {
			header.Set(PolicyWarningHeader, result.warning)
		}
	}
	header.Set("Cache-Control", "no-store")
	header.Set("Content-Type", "application/json")
	header.Set("X-Content-Type-Options", "nosniff")
	writer.WriteHeader(http.StatusOK)
	_, _ = writer.Write(body)
	if session := recordSessionFromContext(request.Context()); session != nil {
		session.noteSucceeded()
	}
}

// groupDiscoveryCandidatesByService keeps service order intact while grouping
// consecutive key-pool candidates for the same service so discovery queries
// each service once and falls back across its keys on auth/rate-limit failure.
func groupDiscoveryCandidatesByService(candidates []endpoint.Resolved) [][]endpoint.Resolved {
	groups := make([][]endpoint.Resolved, 0, len(candidates))
	indexByService := make(map[contract.ServiceID]int, len(candidates))
	for _, candidate := range candidates {
		serviceID := candidate.CanonicalService().ID
		if existingIdx, exists := indexByService[serviceID]; exists && serviceID != "" {
			groups[existingIdx] = append(groups[existingIdx], candidate)
			continue
		}
		if serviceID != "" {
			indexByService[serviceID] = len(groups)
		}
		groups = append(groups, []endpoint.Resolved{candidate})
	}
	return groups
}

func discoveryKeyFallbackEligible(result discoveryResult) bool {
	if result.outcome == discoveryOutcomeFetched || result.outcome == discoveryOutcomeAborted || result.privacyErr != nil {
		return false
	}
	if result.rateLimit != nil {
		return true
	}
	if result.outcome == discoveryOutcomeExcluded && result.failure.kind == executionFailureCredential {
		return true
	}
	switch result.statusCode {
	case http.StatusUnauthorized, http.StatusPaymentRequired, http.StatusForbidden, http.StatusTooManyRequests, 529:
		return true
	default:
		return false
	}
}

func (handler *Handler) fetchModelDiscoveryGroup(
	request *http.Request,
	classified Request,
	candidates []endpoint.Resolved,
) discoveryResult {
	var last discoveryResult
	for index, candidate := range candidates {
		last = handler.fetchModelDiscovery(request, classified, candidate)
		if last.outcome == discoveryOutcomeFetched || last.outcome == discoveryOutcomeAborted || last.privacyErr != nil {
			return last
		}
		if index+1 >= len(candidates) || !discoveryKeyFallbackEligible(last) {
			return last
		}
	}
	return last
}

func (handler *Handler) fetchModelDiscovery(
	request *http.Request,
	classified Request,
	candidate endpoint.Resolved,
) discoveryResult {
	candidate.Service = candidate.CanonicalService()
	candidate.BaseURL = candidate.EffectiveBaseURL()
	if request.Context().Err() != nil {
		return discoveryResult{outcome: discoveryOutcomeAborted}
	}
	mode := candidate.Mode
	if !mode.Valid() {
		// Preserve the original M1 seam: an omitted mode is native.
		mode = contract.CapabilityModeNative
	}
	if _, planErr := planner.BuildAlpha(planner.AlphaInput{
		Service:   candidate.Service,
		Protocol:  classified.Protocol,
		Mode:      mode,
		Streaming: classified.Streaming,
	}); planErr != nil {
		var capabilityErr *planner.CapabilityUnavailableError
		if errors.As(planErr, &capabilityErr) ||
			errors.Is(planErr, planner.ErrEndpointDisabled) {
			if capabilityErr == nil {
				capabilityErr = &planner.CapabilityUnavailableError{
					Protocol:  classified.Protocol,
					Mode:      mode,
					Streaming: classified.Streaming,
				}
			}
			return discoveryResult{outcome: discoveryOutcomeExcluded, failure: executionFailure{
				kind:       executionFailureCapability,
				err:        planErr,
				endpointID: candidate.Service.ID,
				capability: capabilityErr,
			}}
		}
		return discoveryResult{outcome: discoveryOutcomeExcluded, failure: executionFailure{
			kind:       executionFailureConfiguration,
			err:        planErr,
			endpointID: candidate.Service.ID,
		}}
	}

	// An official Claude account keeps no token to list models with; its
	// claude CLI names them when the account's models are refreshed. Without
	// the CLI runtime it cannot serve, so it lists nothing, as inference
	// refuses it.
	official := claudeofficial.Official(candidate.Service)
	if official && handler.claudeOfficial == nil {
		return discoveryResult{outcome: discoveryOutcomeExcluded, failure: executionFailure{
			kind:       executionFailureCredential,
			err:        errClaudeOfficialUnavailable,
			endpointID: candidate.Service.ID,
		}}
	}
	if official || candidate.Service.Kind == contract.ServiceKindDroidSubscription || candidate.Service.Kind == contract.ServiceKindVertex {
		// These providers expose configured models; Vertex catalog discovery belongs in the editor.
		entries, synthesizeErr := synthesizeDiscoveryEntries(classified.Protocol, candidate.Service.Models)
		if synthesizeErr != nil {
			return discoveryResult{outcome: discoveryOutcomeFailed, failure: executionFailure{
				kind:       executionFailureUpstream,
				err:        synthesizeErr,
				endpointID: candidate.Service.ID,
			}}
		}
		return discoveryResult{outcome: discoveryOutcomeFetched, entries: entries}
	}

	fetchContext, cancelFetch := context.WithTimeout(request.Context(), defaultDiscoveryTimeout)
	defer cancelFetch()
	// Discovery fans out concurrently; only the aggregator may mutate the
	// client request record. Policy evaluation still runs for each service.
	fetchRequest := request.Clone(withRecordSession(fetchContext, nil))
	fetchRequest.Body = http.NoBody
	fetchRequest.GetBody = nil
	fetchRequest.ContentLength = 0
	// The aggregate reply is synthesized locally from one bounded page per
	// endpoint; conditional or partial upstream responses cannot be merged.
	fetchRequest.Header.Del(contract.CodexUpstreamCatalogHeader)
	fetchRequest.Header.Del("If-None-Match")
	fetchRequest.Header.Del("If-Modified-Since")
	fetchRequest.Header.Del("Range")
	fetchRequest.Header.Set("Accept-Encoding", transport.SupportedResponseEncodings)

	recorder := newDiscoveryResponseRecorder(maxResponseInspectionBytes)
	finishPrivacy, _, privacyErr := handler.applyPrivacy(
		recorder,
		fetchRequest,
		classified,
		candidate.Service,
	)
	finishPrivacy()
	if request.Context().Err() != nil {
		return discoveryResult{outcome: discoveryOutcomeAborted}
	}
	if privacyErr != nil {
		return discoveryResult{outcome: discoveryOutcomeExcluded, privacyErr: privacyErr}
	}

	authorizationEndpoint, authorizeErr := candidate.AuthorizationEndpoint()
	proxyContext := request.Context()
	if authorizeErr == nil {
		proxyContext, authorizeErr = networkproxy.Bind(proxyContext, candidate.Service, handler.proxyCredentials)
		fetchRequest = fetchRequest.WithContext(proxyContext)
	}
	var headers http.Header
	if authorizeErr == nil {
		authorizationEndpoint.Auth = providerapi.Auth(candidate.Service.Kind, classified.Protocol, authorizationEndpoint.Auth)
		headers, authorizeErr = handler.authorizer.Headers(proxyContext, authorizationEndpoint, fetchRequest.Header)
	}
	if authorizeErr != nil {
		if request.Context().Err() != nil {
			return discoveryResult{outcome: discoveryOutcomeAborted}
		}
		return discoveryResult{outcome: discoveryOutcomeExcluded, failure: executionFailure{
			kind:       executionFailureCredential,
			err:        authorizeErr,
			endpointID: candidate.Service.ID,
		}}
	}
	baseURL, parseErr := url.Parse(candidate.BaseURL)
	if parseErr != nil {
		return discoveryResult{outcome: discoveryOutcomeExcluded, failure: executionFailure{
			kind:       executionFailureConfiguration,
			err:        parseErr,
			endpointID: candidate.Service.ID,
		}}
	}
	baseURL = providerapi.BaseURL(candidate.Service.Kind, classified.Protocol, baseURL)
	fetchRequest.URL = providerapi.RequestURL(candidate.Service.Kind, classified.Protocol, fetchRequest.URL)
	if candidate.Service.Kind == contract.ServiceKindCodexSubscription {
		fetchRequest.URL.Path = strings.TrimPrefix(fetchRequest.URL.Path, "/v1")
		if fetchRequest.URL.RawPath != "" {
			fetchRequest.URL.RawPath = strings.TrimPrefix(fetchRequest.URL.RawPath, "/v1")
		}
		query := fetchRequest.URL.Query()
		if version := headers.Get("version"); version != "" {
			// Keep the catalog version aligned with the resolved identity, even
			// when the client supplied a conflicting query parameter.
			query.Set("client_version", version)
		}
		subscription.ApplyCodexModelsQuery(query, headers.Get("version"))
		fetchRequest.URL.RawQuery = query.Encode()
	}

	if limiter, ok := handler.resolver.(endpoint.RateLimitController); ok {
		if until := limiter.RateLimitedUntil(candidate); !until.IsZero() {
			return discoveryResult{outcome: discoveryOutcomeExcluded, rateLimit: &endpoint.RateLimitedCandidate{
				Service: candidate.Service.ID, ServiceName: candidate.Service.Name, Model: candidate.UpstreamModel, Until: until,
			}}
		}
	}

	forwardErr := handler.forwarder.Forward(recorder, fetchRequest, transport.Target{
		Service: candidate.Service, ProxyCredentials: handler.proxyCredentials,
		BaseURL:        baseURL,
		RequestHeaders: headers,
	})
	if request.Context().Err() != nil {
		return discoveryResult{outcome: discoveryOutcomeAborted}
	}
	var targetErr *transport.TargetError
	if errors.As(forwardErr, &targetErr) {
		// The target was rejected before upstream I/O: configuration.
		return discoveryResult{outcome: discoveryOutcomeExcluded, failure: executionFailure{
			kind:       executionFailureConfiguration,
			err:        forwardErr,
			endpointID: candidate.Service.ID,
		}}
	}
	if forwardErr != nil {
		failureErr := forwardErr
		if errors.Is(fetchContext.Err(), context.DeadlineExceeded) &&
			!errors.Is(forwardErr, context.DeadlineExceeded) {
			failureErr = fmt.Errorf("%w: upstream model discovery", context.DeadlineExceeded)
		}
		return discoveryResult{outcome: discoveryOutcomeFailed, failure: executionFailure{
			kind:       executionFailureUpstream,
			err:        failureErr,
			endpointID: candidate.Service.ID,
		}}
	}
	if recorder.status < http.StatusOK || recorder.status >= http.StatusMultipleChoices {
		return discoveryResult{
			outcome:    discoveryOutcomeFailed,
			statusCode: recorder.status,
			failure: executionFailure{
				kind:       executionFailureUpstream,
				err:        discoveryStatusError(recorder),
				endpointID: candidate.Service.ID,
			},
		}
	}
	discoveryBody, bodyErr := transport.DecodeBody(
		recorder.body.Bytes(), strings.Join(recorder.Header().Values("Content-Encoding"), ","), maxResponseInspectionBytes,
	)
	if bodyErr != nil {
		return discoveryResult{outcome: discoveryOutcomeFailed, failure: executionFailure{
			kind:       executionFailureUpstream,
			err:        bodyErr,
			endpointID: candidate.Service.ID,
		}}
	}
	var entries []discoveryEntry
	var entriesErr error
	if candidate.Service.Kind == contract.ServiceKindCodexSubscription {
		list, decodeErr := subscription.DecodeCodexModels(discoveryBody)
		entriesErr = decodeErr
		if entriesErr == nil {
			entries, entriesErr = codexCatalogDiscoveryEntries(list)
		}
	} else {
		entries, entriesErr = parseDiscoveryEntries(classified.Protocol, discoveryBody)
	}
	// Only a Codex catalog declares reasoning levels. A data[].id listing
	// can advertise input types without updating the learned reasoning choices.
	if entriesErr == nil && ojson.GetBytes(discoveryBody, "models").IsArray() {
		handler.codexModels.remember(entries)
	}
	if entriesErr != nil {
		return discoveryResult{outcome: discoveryOutcomeFailed, failure: executionFailure{
			kind:       executionFailureUpstream,
			err:        entriesErr,
			endpointID: candidate.Service.ID,
		}}
	}
	entries, entriesErr = filterAndCompleteDiscoveryEntries(
		classified.Protocol,
		entries,
		candidate.Service.Models,
	)
	if entriesErr != nil {
		return discoveryResult{outcome: discoveryOutcomeFailed, failure: executionFailure{
			kind:       executionFailureUpstream,
			err:        entriesErr,
			endpointID: candidate.Service.ID,
		}}
	}
	return discoveryResult{
		outcome: discoveryOutcomeFetched,
		entries: entries,
		warning: recorder.Header().Get(PolicyWarningHeader),
	}
}

func filterAndCompleteDiscoveryEntries(
	protocol contract.ProtocolID,
	entries []discoveryEntry,
	models []string,
) ([]discoveryEntry, error) {
	if models == nil {
		return entries, nil
	}
	allowed := make(map[string]struct{}, len(models))
	for _, model := range models {
		allowed[model] = struct{}{}
	}
	filtered := make([]discoveryEntry, 0, len(models))
	seen := make(map[string]struct{}, len(models))
	for _, entry := range entries {
		model := entry.id
		if protocol == contract.ProtocolGoogleModels {
			model = strings.TrimPrefix(model, "models/")
		}
		if _, ok := allowed[model]; !ok {
			continue
		}
		if _, duplicate := seen[model]; duplicate {
			continue
		}
		seen[model] = struct{}{}
		filtered = append(filtered, entry)
	}
	missing := make([]string, 0, len(models)-len(seen))
	for _, model := range models {
		if _, exists := seen[model]; !exists {
			missing = append(missing, model)
		}
	}
	if len(missing) == 0 {
		return filtered, nil
	}
	synthesized, err := synthesizeDiscoveryEntries(protocol, missing)
	if err != nil {
		return nil, err
	}
	return append(filtered, synthesized...), nil
}

// mergeDiscoveryEntries deduplicates public model IDs by first appearance in
// candidate order and returns the union sorted by ID, so repeated requests
// against unchanged upstreams produce identical bytes.
func mergeDiscoveryEntries(results []discoveryResult) ([]discoveryEntry, int) {
	succeeded := 0
	merged := make([]discoveryEntry, 0)
	seen := make(map[string]struct{})
	for _, result := range results {
		if result.outcome != discoveryOutcomeFetched {
			continue
		}
		succeeded++
		for _, entry := range result.entries {
			if _, duplicate := seen[entry.id]; duplicate {
				continue
			}
			seen[entry.id] = struct{}{}
			merged = append(merged, entry)
		}
	}
	sort.Slice(merged, func(left, right int) bool {
		return merged[left].id < merged[right].id
	})
	return merged, succeeded
}

// parseDiscoveryEntries reads one upstream listing. /v1/models accepts both
// the OpenAI list envelope and the Anthropic list shape — both carry a "data"
// array of objects with a string "id" — while /v1beta/models reads the Gemini
// "models" array keyed by "name". A missing or null array is an empty list;
// a malformed envelope or entry fails that endpoint instead of being dropped
// silently.
func parseDiscoveryEntries(protocol contract.ProtocolID, body []byte) ([]discoveryEntry, error) {
	listKey, identityKey := "data", "id"
	if protocol == contract.ProtocolGoogleModels {
		listKey, identityKey = "models", "name"
	}
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(body, &envelope); err != nil || envelope == nil {
		return nil, errDiscoveryResponseInvalid
	}
	if protocol == contract.ProtocolOpenAIModels {
		if _, ok := envelope["models"]; ok {
			list, err := subscription.DecodeCodexCatalog(body)
			if err != nil {
				return nil, err
			}
			return codexCatalogDiscoveryEntries(list)
		}
	}
	var elements []json.RawMessage
	if rawList, exists := envelope[listKey]; exists {
		if err := json.Unmarshal(rawList, &elements); err != nil {
			return nil, errDiscoveryResponseInvalid
		}
	}
	entries := make([]discoveryEntry, 0, len(elements))
	for _, element := range elements {
		var identity map[string]json.RawMessage
		if err := json.Unmarshal(element, &identity); err != nil || identity == nil {
			return nil, errDiscoveryResponseInvalid
		}
		var id string
		if err := json.Unmarshal(identity[identityKey], &id); err != nil || id == "" {
			return nil, errDiscoveryResponseInvalid
		}
		entry := discoveryEntry{id: id, raw: element}
		if protocol == contract.ProtocolOpenAIModels {
			entry.codexCatalog = subscription.CodexInputDeclaration(id, identity["input_modalities"])
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

// openAIModelList is the aggregate /v1/models envelope. The single path
// serves OpenAI-style and Anthropic-style clients, so it carries the OpenAI
// list marker together with the Anthropic pagination terminator. Every field
// belongs to one of those wire protocols; none identifies AstrLink or the
// endpoint that supplied an entry.
type openAIModelList struct {
	Object  string            `json:"object"`
	Data    []json.RawMessage `json:"data"`
	FirstID *string           `json:"first_id"`
	HasMore bool              `json:"has_more"`
	LastID  *string           `json:"last_id"`
}

type googleModelList struct {
	Models []json.RawMessage `json:"models"`
}

func encodeDiscoveryList(protocol contract.ProtocolID, entries []discoveryEntry) ([]byte, error) {
	list := make([]json.RawMessage, 0, len(entries))
	for _, entry := range entries {
		list = append(list, entry.raw)
	}
	if protocol == contract.ProtocolGoogleModels {
		return json.Marshal(googleModelList{Models: list})
	}
	envelope := openAIModelList{Object: "list", Data: list}
	if len(entries) > 0 {
		envelope.FirstID = &entries[0].id
		envelope.LastID = &entries[len(entries)-1].id
	}
	return json.Marshal(envelope)
}

// appendRedirectDiscoveryEntries lists each enabled redirect source whose
// target is already listed, so clients can select the source name. A source
// that is already listed keeps its entry, and targets are never hidden. The
// retired astrlink/auto stays unlisted, and Gemini skips sources containing
// "/" because they cannot form a models/<id> path segment.
func appendRedirectDiscoveryEntries(
	protocol contract.ProtocolID,
	entries []discoveryEntry,
	redirects []contract.ModelRedirect,
) ([]discoveryEntry, error) {
	if len(redirects) == 0 {
		return entries, nil
	}
	listed := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		listed[discoveryModelID(protocol, entry.id)] = struct{}{}
	}
	sources := make([]string, 0)
	for _, redirect := range redirects {
		if !redirect.Enabled || redirect.From == "" || redirect.From == contract.AstrLinkAutoModelID {
			continue
		}
		if protocol == contract.ProtocolGoogleModels && strings.Contains(redirect.From, "/") {
			continue
		}
		if _, targetListed := listed[redirect.To]; !targetListed {
			continue
		}
		if _, sourceListed := listed[redirect.From]; sourceListed {
			continue
		}
		listed[redirect.From] = struct{}{}
		sources = append(sources, redirect.From)
	}
	if len(sources) == 0 {
		return entries, nil
	}
	synthesized, err := synthesizeDiscoveryEntries(protocol, sources)
	if err != nil {
		return nil, err
	}
	entries = append(entries, synthesized...)
	sort.Slice(entries, func(left, right int) bool {
		return entries[left].id < entries[right].id
	})
	return entries, nil
}

// discoveryModelID converts a listed entry id to the model id clients send.
func discoveryModelID(protocol contract.ProtocolID, id string) string {
	if protocol == contract.ProtocolGoogleModels {
		return strings.TrimPrefix(id, "models/")
	}
	return id
}

type openAISynthesizedModel struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	Created int    `json:"created"`
	OwnedBy string `json:"owned_by"`
}

type googleSynthesizedModel struct {
	Name        string `json:"name"`
	DisplayName string `json:"displayName"`
}

// synthesizeDiscoveryEntries lists models that no upstream listing returned:
// configured service models and redirect sources.
func synthesizeDiscoveryEntries(
	protocol contract.ProtocolID,
	models []string,
) ([]discoveryEntry, error) {
	entries := make([]discoveryEntry, 0, len(models))
	for _, model := range models {
		if protocol == contract.ProtocolGoogleModels {
			raw, err := json.Marshal(googleSynthesizedModel{
				Name:        "models/" + model,
				DisplayName: model,
			})
			if err != nil {
				return nil, err
			}
			entries = append(entries, discoveryEntry{id: "models/" + model, raw: raw})
			continue
		}
		raw, err := json.Marshal(openAISynthesizedModel{
			ID:      model,
			Object:  "model",
			Created: 0,
			OwnedBy: "system",
		})
		if err != nil {
			return nil, err
		}
		entries = append(entries, discoveryEntry{id: model, raw: raw})
	}
	return entries, nil
}

// writeDiscoveryFailure reports an aggregate in which no capable endpoint
// produced a usable listing. Admitted upstream fetch failures dominate;
// otherwise the first excluded candidate in deterministic candidate order
// names the reason.
func (handler *Handler) writeDiscoveryFailure(
	writer http.ResponseWriter,
	request *http.Request,
	classified Request,
	results []discoveryResult,
) {
	failed, timedOut := 0, 0
	for _, result := range results {
		if result.outcome != discoveryOutcomeFailed {
			continue
		}
		failed++
		if errors.Is(result.failure.err, context.DeadlineExceeded) {
			timedOut++
		}
	}
	if failed > 0 {
		status, code := http.StatusBadGateway, "upstream_unavailable"
		if timedOut == failed {
			status, code = http.StatusGatewayTimeout, "upstream_timeout"
		}
		message := discoveryAggregateMessage(results, timedOut == failed)
		writeInferenceError(writer, status, code, message, true, []errorDetail{{
			Protocol: string(classified.Protocol),
			Reason:   "no capable endpoint returned a model list",
		}})
		if session := recordSessionFromContext(request.Context()); session != nil {
			session.noteFailed(errorSummaryFromInference(code, message, true))
		}
		return
	}
	for _, kind := range []executionFailureKind{
		executionFailureCredential,
		executionFailureConfiguration,
		executionFailureCapability,
	} {
		for _, result := range results {
			if result.outcome == discoveryOutcomeExcluded && result.failure.kind == kind {
				handler.writeExecutionFailure(writer, request, classified, result.failure)
				return
			}
		}
	}
	limited := &endpoint.RateLimitedCandidatesError{}
	for _, result := range results {
		if result.rateLimit != nil {
			limited.Limits = append(limited.Limits, *result.rateLimit)
		}
	}
	handler.writeResolveError(writer, request, classified, limited)
}

// discoveryStatusError carries the provider's own message for a failed
// listing, so the aggregate error says why and not only the status.
func discoveryStatusError(recorder *discoveryResponseRecorder) error {
	err := fmt.Errorf("upstream model discovery returned status %d", recorder.status)
	if recorder.status < http.StatusBadRequest {
		return err
	}
	capture := newUpstreamErrorCapture(
		recorder.status,
		recorder.Header().Get("Content-Type"),
		strings.Join(recorder.Header().Values("Content-Encoding"), ","),
	)
	capture.observe(recorder.body.Bytes())
	if message := capture.response().Message(); message != "" {
		return fmt.Errorf("%w: %s", err, message)
	}
	return err
}

// discoveryResponseRecorder buffers one upstream discovery response in
// memory. Writes fail once the shared metadata byte bound is exceeded, which
// fails that endpoint cleanly instead of buffering an unbounded reply.
type discoveryResponseRecorder struct {
	header http.Header
	status int
	body   bytes.Buffer
	limit  int
}

func newDiscoveryResponseRecorder(limit int) *discoveryResponseRecorder {
	return &discoveryResponseRecorder{header: make(http.Header), limit: limit}
}

func (recorder *discoveryResponseRecorder) Header() http.Header {
	return recorder.header
}

func (recorder *discoveryResponseRecorder) WriteHeader(status int) {
	if recorder.status == 0 {
		recorder.status = status
	}
}

func (recorder *discoveryResponseRecorder) Write(chunk []byte) (int, error) {
	if recorder.status == 0 {
		recorder.status = http.StatusOK
	}
	if recorder.body.Len()+len(chunk) > recorder.limit {
		return 0, errMetadataTooLarge
	}
	return recorder.body.Write(chunk)
}
