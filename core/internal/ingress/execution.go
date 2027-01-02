package ingress

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/accountauth"
	"github.com/QuantumNous/astrlink/core/internal/claudeofficial"
	"github.com/QuantumNous/astrlink/core/internal/endpoint"
	"github.com/QuantumNous/astrlink/core/internal/networkproxy"
	"github.com/QuantumNous/astrlink/core/internal/planner"
	"github.com/QuantumNous/astrlink/core/internal/plugin"
	"github.com/QuantumNous/astrlink/core/internal/pluginhost"
	"github.com/QuantumNous/astrlink/core/internal/providerapi"
	"github.com/QuantumNous/astrlink/core/internal/relaykitbridge"
	"github.com/QuantumNous/astrlink/core/internal/transport"
)

const maxUpstreamAttempts = 6

type executionFailureKind uint8

const (
	executionFailureNone executionFailureKind = iota
	executionFailureCapability
	executionFailureCredential
	executionFailureConfiguration
	executionFailureUpstream
	executionFailureConversionUnsupported
	executionFailureConversionFailed
)

type executionFailure struct {
	kind       executionFailureKind
	err        error
	endpointID contract.ServiceID
	capability *planner.CapabilityUnavailableError
}

// code names a failure for the request record, matching writeExecutionFailure.
func (failure executionFailure) code() string {
	switch failure.kind {
	case executionFailureCapability:
		return "missing_protocol_capability"
	case executionFailureCredential:
		return "credential_unavailable"
	case executionFailureConfiguration:
		return "invalid_endpoint_configuration"
	case executionFailureConversionUnsupported:
		return "relaykit_conversion_unsupported"
	case executionFailureConversionFailed:
		return "relaykit_conversion_failed"
	default:
		if isUpstreamTimeout(failure.err) {
			return "upstream_timeout"
		}
		return "upstream_unavailable"
	}
}

func (handler *Handler) resolveCandidates(
	ctx context.Context,
	request endpoint.ResolveRequest,
) ([]endpoint.Resolved, error) {
	if resolver, ok := handler.resolver.(endpoint.CandidateResolver); ok {
		var candidates []endpoint.Resolved
		var err error
		if ranker, ranks := resolver.(endpoint.RankingResolver); ranks {
			var ranking []endpoint.RankedService
			candidates, ranking, err = ranker.ResolveRankedCandidates(ctx, request)
			// Discovery lists every provider's models instead of choosing one.
			if !request.Protocol.IsModelDiscovery() {
				recordSessionFromContext(ctx).noteRoutingRanking(ranking)
			}
		} else {
			candidates, err = resolver.ResolveCandidates(ctx, request)
		}
		if err != nil {
			return nil, err
		}
		if len(candidates) == 0 {
			return nil, endpoint.ErrNoEndpoint
		}
		return candidates, nil
	}
	resolved, err := handler.resolver.Resolve(ctx, request)
	if err != nil {
		return nil, err
	}
	return []endpoint.Resolved{resolved}, nil
}

func (handler *Handler) executeCandidates(
	writer http.ResponseWriter,
	request *http.Request,
	classified Request,
	candidates []endpoint.Resolved,
) {
	handler.executeCandidatesWithTest(writer, request, classified, candidates, nil)
}

func (handler *Handler) executeCandidatesWithTest(
	writer http.ResponseWriter,
	request *http.Request,
	classified Request,
	candidates []endpoint.Resolved,
	test *serviceTestExecution,
) {
	if request.Context().Err() != nil {
		return
	}
	records := recordSessionFromContext(request.Context())
	plugins := test == nil && records != nil && (records.plugins != nil ||
		records.extensions.Serves(plugin.HookBeforeForward) || records.extensions.Serves(plugin.HookBeforeUpstream))
	// Plugin blocks go into the body once, so it must be replayable: a
	// Gemini body is otherwise streamed through.
	body, err := captureRequestBody(
		request,
		requiresInspectedJSON(classified.Protocol) || plugins,
	)
	if err != nil {
		writeInferenceError(
			writer,
			http.StatusBadRequest,
			"invalid_request",
			"request body could not be prepared safely",
			false,
			nil,
		)
		if session := recordSessionFromContext(request.Context()); session != nil {
			session.noteFailed(errorSummaryFromInference(
				"invalid_request",
				"request body could not be prepared safely",
				false,
			))
		}
		return
	}
	defer body.Close()
	repairReplayedCitationTitles(classified, body)
	if plugins {
		records.injectPlugins(body)
		records.forwardExtensions(request.Context(), body)
	}
	if session := recordSessionFromContext(request.Context()); session != nil {
		session.noteInboundBodyReady(body.Replayable())
	}

	downstream := newCommitTrackingWriter(writer)
	initialHeaders := downstream.Header().Clone()
	limiter, _ := handler.resolver.(endpoint.RateLimitController)
	if test != nil {
		limiter = nil
	}
	var rateLimited []endpoint.RateLimitedCandidate
	schedule := newRecoverySchedule(candidates, body.Replayable())
	routingSettings := handler.requestRoutingSettings(request.Context())
	protection := subscriptionProtectionFrom(routingSettings)
	rewrite := gatewayRewriteFrom(routingSettings)
	compression := imageCompressionFrom(routingSettings)
	haiku := claudeCodeHaikuRequest(detectClientType(request.Header), classified.Model)
	repairedTargets := map[string][]byte{}
	var last executionFailure
	var lastNetworkFailure executionFailure
	var replayLastHTTP func()
	for {
		candidateIndex, hasNext := schedule.next(request.Context())
		if !hasNext {
			break
		}
		candidate := candidates[candidateIndex]
		records.noteRoutingTried(candidate.CanonicalService().ID)
		candidate.Service = candidate.CanonicalService()
		candidate.BaseURL = candidate.EffectiveBaseURL()
		// An official Claude account is served by its claude CLI, whose own
		// calls come back on the loopback path; risk signals and client
		// identity belong to those calls, not to this hop.
		official := claudeofficial.Official(candidate.Service)
		loopback := claudeLoopbackFrom(request.Context())
		protection := protection
		if official {
			protection.claudeIdentity = false
			protection.risk = protection.risk && loopback != nil
		}
		policy := failurePolicy(candidate)
		mode := candidate.Mode
		if !mode.Valid() {
			// Preserve the original M1 seam: an omitted mode is native.
			mode = contract.CapabilityModeNative
		}
		planType := candidate.PlanType
		if planType == "" {
			if mode == contract.CapabilityModeDelegated {
				planType = contract.PlanTypeDelegated
			} else {
				planType = contract.PlanTypeNative
			}
		}
		var plan contract.ExecutionPlan
		var planErr error
		upstreamModel := candidate.UpstreamModel
		if upstreamModel == "" {
			upstreamModel = classified.routingModel()
		}
		convertTo, routed := endpoint.ConversionTarget(candidate.Service, classified.Protocol, mode,
			upstreamModel, candidate.Service.ModelProtocol(upstreamModel), request.URL.Path, handler.plugins)
		if test != nil {
			// Control-plane tests validate the directly declared capability and
			// deliberately bypass enabled/model-list gates and conversion.
			plan = test.plan
		} else if planType == contract.PlanTypeRelayKit || convertTo != "" {
			if handler.conversionEngine == nil {
				if candidate.KeyID != "" {
					schedule.excludeService(candidate.Service.ID)
				}
				last = executionFailure{kind: executionFailureCapability, endpointID: candidate.Service.ID}
				records.noteCandidateRejected(last.endpointID, last.code())
				continue
			}
			upstreamProtocol := candidate.UpstreamProtocol
			if convertTo != "" {
				upstreamProtocol = convertTo
			}
			plan, planErr = planner.BuildRelayKit(planner.RelayKitInput{
				Service: candidate.Service, InputProtocol: classified.Protocol,
				UpstreamProtocol: upstreamProtocol, UpstreamModel: upstreamModel, Streaming: classified.Streaming,
				Edges: handler.conversionEngine.Edges(), Routed: routed,
			})
		} else {
			plan, planErr = planner.BuildAlpha(planner.AlphaInput{
				Service: candidate.Service, Protocol: classified.Protocol, Mode: mode, Streaming: classified.Streaming,
			})
		}
		if planErr != nil {
			if candidate.KeyID != "" {
				schedule.excludeService(candidate.Service.ID)
			}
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
				last = executionFailure{
					kind:       executionFailureCapability,
					err:        planErr,
					endpointID: candidate.Service.ID,
					capability: capabilityErr,
				}
				records.noteCandidateRejected(last.endpointID, last.code())
				continue
			}
			last = executionFailure{
				kind:       executionFailureConfiguration,
				err:        planErr,
				endpointID: candidate.Service.ID,
			}
			records.noteCandidateRejected(last.endpointID, last.code())
			continue
		}

		candidate.RequestedModel = classified.Model
		candidate.UpstreamProtocol = plan.UpstreamProtocol
		repairTarget := recoveryTargetKey(candidate)
		attemptRequest, ok, bodyErr := body.Next(request.Context())
		if bodyErr != nil || !ok {
			if bodyErr == nil && last.kind != executionFailureNone {
				break
			}
			writeInferenceError(
				downstream,
				http.StatusBadRequest,
				"invalid_request",
				"request body could not be replayed safely",
				false,
				nil,
			)
			return
		}

		if repaired := repairedTargets[repairTarget]; repaired != nil {
			replaceRecoveryRequestBody(attemptRequest, repaired)
		}

		// A redirect rewrites only the request's model, and only when it differs
		// from the client's; the response keeps the upstream's model name.
		if plan.Type != contract.PlanTypeRelayKit && upstreamModel != classified.Model {
			rewritten, rewriteErr := rewriteRequestModel(
				attemptRequest,
				classified,
				upstreamModel,
				body.Replayable(),
			)
			if rewriteErr != nil {
				last = executionFailure{
					kind:       executionFailureConfiguration,
					err:        rewriteErr,
					endpointID: candidate.Service.ID,
				}
				records.noteCandidateRejected(last.endpointID, last.code())
				_ = attemptRequest.Body.Close()
				continue
			}
			attemptRequest = rewritten
		}

		resetResponseHeaders(downstream.Header(), initialHeaders)
		finishPrivacy, privacyResult, privacyErr := func() {}, privacyOutcome{}, error(nil)
		if loopback == nil {
			// The privacy filter applies once, to the client's request; a CLI
			// call carries what that filter already let through.
			finishPrivacy, privacyResult, privacyErr = handler.applyPrivacy(
				downstream,
				attemptRequest,
				classified,
				candidate.Service,
			)
		}
		redactions := privacyResult.redactions
		if request.Context().Err() != nil {
			finishPrivacy()
			_ = attemptRequest.Body.Close()
			return
		}
		if privacyErr != nil {
			finishPrivacy()
			_ = attemptRequest.Body.Close()
			records.noteAttemptedService(candidate.Service.ID)
			handler.writePrivacyError(downstream, request, privacyErr)
			return
		}
		// conversion belongs to this attempt only: its state must reach this
		// attempt's response conversion and never a retry's.
		var conversion relaykitbridge.ConvertRequestOutput
		if plan.Type == contract.PlanTypeRelayKit {
			convertedInput, readErr := io.ReadAll(attemptRequest.Body)
			if readErr != nil {
				finishPrivacy()
				_ = attemptRequest.Body.Close()
				last = executionFailure{kind: executionFailureConversionUnsupported, err: readErr, endpointID: candidate.Service.ID}
				records.noteCandidateRejected(last.endpointID, last.code())
				continue
			}
			_ = attemptRequest.Body.Close()
			var convertErr error
			conversion, convertErr = handler.conversionEngine.ConvertRequest(request.Context(), relaykitbridge.ConvertRequestInput{
				From: plan.InputProtocol, To: plan.UpstreamProtocol, ContentType: attemptRequest.Header.Get("Content-Type"),
				Body: convertedInput, PublicModel: classified.Model, UpstreamModel: upstreamModel, Streaming: classified.Streaming,
			})
			if convertErr != nil || adaptRelayKitRequest(attemptRequest, plan.UpstreamProtocol, classified.Streaming, upstreamModel, conversion.Body) != nil {
				finishPrivacy()
				last = executionFailure{kind: executionFailureConversionUnsupported, err: convertErr, endpointID: candidate.Service.ID}
				records.noteCandidateRejected(last.endpointID, last.code())
				continue
			}
		}

		// The global system prompt, reasoning settings and image compression
		// edit the body in the upstream protocol, before the subscription
		// identity steps below, so an official identity they add or check stays
		// first. Connection tests send their own fixed request.
		var reasoning gatewayReasoning
		var images imageCompressionResult
		if test == nil && loopback == nil {
			var rewriteErr error
			reasoning, rewriteErr = handler.applyGatewayRewrite(attemptRequest, plan.UpstreamProtocol, rewrite, haiku)
			if rewriteErr == nil {
				images, rewriteErr = handler.applyImageCompression(attemptRequest, plan.UpstreamProtocol, compression)
			}
			if rewriteErr != nil {
				finishPrivacy()
				if request.Context().Err() != nil {
					return
				}
				last = executionFailure{kind: executionFailureConfiguration, err: rewriteErr, endpointID: candidate.Service.ID}
				records.noteCandidateRejected(last.endpointID, last.code())
				if !body.Replayable() {
					break
				}
				continue
			}
		}

		clientClass := accountauth.ClientClassUnknown
		codexForcedStream := false
		if candidate.Service.Kind == contract.ServiceKindCodexSubscription &&
			(plan.UpstreamProtocol == contract.ProtocolOpenAIResponses || plan.UpstreamProtocol == contract.ProtocolOpenAIResponsesCompact) {
			converted := plan.Type == contract.PlanTypeRelayKit
			// A converted request never keeps the client's identity.
			if !converted && protection.officialPassthrough && accountauth.RecognizedCodexOfficialClient(attemptRequest.Header) {
				// A genuine Codex CLI request is forwarded untouched, apart
				// from the web_search declaration below.
				clientClass = accountauth.ClientClassOfficial
			} else {
				clientClass = accountauth.ClientClassThirdParty
				if converted {
					clientClass = accountauth.ClientClassConverted
				}
				options := codexRequestOptions{normalize: protection.codexRequests, converted: converted}
				if options.normalize && options.converted {
					filterCodexRelayKitHeaders(attemptRequest.Header)
				}
				if protection.sessionIsolation {
					options.sessionScope = candidate.Service.ID
				}
				forced, err := prepareCodexSubscriptionRequest(attemptRequest, plan.UpstreamProtocol, options)
				if err != nil {
					finishPrivacy()
					kind := executionFailureConfiguration
					if converted {
						kind = executionFailureConversionUnsupported
					}
					last = executionFailure{kind: kind, err: err, endpointID: candidate.Service.ID}
					records.noteCandidateRejected(last.endpointID, last.code())
					continue
				}
				codexForcedStream = forced
			}
			// The backend rejects a replayed hosted web search without a declared
			// web_search tool, whichever client sent it; compaction has its own
			// wire shape.
			if protection.codexRequests && plan.UpstreamProtocol == contract.ProtocolOpenAIResponses {
				if err := declareCodexWebSearchHistory(attemptRequest); err != nil {
					finishPrivacy()
					last = executionFailure{kind: executionFailureConfiguration, err: err, endpointID: candidate.Service.ID}
					records.noteCandidateRejected(last.endpointID, last.code())
					continue
				}
			}
		}

		if candidate.Service.Kind == contract.ServiceKindClaudeSubscription && plan.UpstreamProtocol == contract.ProtocolAnthropicMessages &&
			!official {
			converted := plan.Type == contract.PlanTypeRelayKit
			official := false
			if !converted && protection.officialPassthrough && accountauth.RecognizedClaudeOfficialHeaders(attemptRequest.Header) {
				// The body signal (metadata.user_id) is peeked only after the
				// cheap header signals match.
				if raw, ok := peekClaudeRequestBody(attemptRequest); ok && accountauth.ClaudeMetadataUserIDRecognized(raw) {
					official = true
				}
			}
			if official {
				// A genuine Claude Code request is forwarded untouched.
				clientClass = accountauth.ClientClassOfficial
			} else {
				clientClass = accountauth.ClientClassThirdParty
				if converted {
					clientClass = accountauth.ClientClassConverted
				}
				options := claudeRequestOptions{normalize: protection.claudeRequests}
				if options.normalize && converted {
					filterClaudeRelayKitHeaders(attemptRequest.Header)
				}
				if protection.sessionIsolation {
					options.session = &claudeSessionScope{serviceID: candidate.Service.ID, identity: protection.claudeIdentity}
					if candidate.Service.Subscription != nil {
						options.session.accountUUID = candidate.Service.Subscription.ProviderAccountID
					}
				}
				if err := prepareClaudeSubscriptionRequest(attemptRequest, options); err != nil {
					finishPrivacy()
					last = executionFailure{kind: executionFailureConfiguration, endpointID: candidate.Service.ID, err: err}
					records.noteCandidateRejected(last.endpointID, last.code())
					continue
				}
			}
		}
		if candidate.Service.Kind == contract.ServiceKindGrokSubscription && plan.Type == contract.PlanTypeRelayKit {
			clientClass = accountauth.ClientClassConverted
		}
		records.noteCodexOfficial(clientClass == accountauth.ClientClassOfficial)
		// Plugins change what this attempt sends, in its provider's protocol;
		// an official client's request goes out untouched.
		if test == nil && clientClass != accountauth.ClientClassOfficial {
			records.upstreamExtensions(request.Context(), attemptRequest, candidate, plan.UpstreamProtocol, upstreamModel, candidateIndex)
		}
		// The request processing instances check and change what the
		// attempt sends; one that stops the request answers it here, and
		// no other provider is tried.
		if test == nil {
			refusal := handler.requestStagePlugins(request.Context(), records, attemptRequest, classified, plan.UpstreamProtocol, upstreamModel, candidateIndex)
			if refusal == nil {
				refusal = records.outboundRequestPlugins(request.Context(), attemptRequest, candidate, plan.UpstreamProtocol, upstreamModel, candidateIndex)
			}
			if refusal != nil {
				finishPrivacy()
				_ = attemptRequest.Body.Close()
				records.noteAttemptedService(candidate.Service.ID)
				writeInferenceError(downstream, refusal.Status, refusal.Code, refusal.Message, false, nil)
				records.noteFailed(errorSummaryFromInference(refusal.Code, refusal.Message, false))
				return
			}
		}
		identity := protection.sendsClientIdentity(candidate.Service.Kind, clientClass)
		var headers http.Header
		authorizationEndpoint, authorizeErr := candidate.AuthorizationEndpoint()
		// The recognized class rides the proxy context so the authorizer, which
		// receives only headers, keeps an official client's identity.
		proxyContext := accountauth.WithClientClass(request.Context(), clientClass)
		var officialDiagnostics []relaykitbridge.ConversionDiagnostic
		switch {
		case official && loopback == nil:
			attemptRequest, authorizeErr = handler.claudeOfficialRequest(attemptRequest, candidate, records)
			officialDiagnostics = claudeOfficialDiagnostics(attemptRequest)
		case authorizeErr == nil:
			proxyContext, authorizeErr = networkproxy.Bind(proxyContext, candidate.Service, handler.proxyCredentials)
			attemptRequest = attemptRequest.WithContext(proxyContext)
		}
		// Capture attempt start before reading the key secret so any subsequent
		// key rotation or manual risk clear supersedes this attempt's risk report.
		attemptStartedAt := time.Now().UTC()
		if loopback != nil && authorizeErr == nil {
			// The CLI's own credential goes upstream unchanged.
			headers = http.Header{"Authorization": loopback.authorization}
		} else if authorizeErr == nil && !official {
			authorizationEndpoint.Auth = providerapi.Auth(candidate.Service.Kind, plan.UpstreamProtocol, authorizationEndpoint.Auth)
			var headersErr error
			headers, headersErr = handler.authorizer.Headers(proxyContext, authorizationEndpoint, attemptRequest.Header)
			authorizeErr = headersErr
		}
		if authorizeErr != nil {
			finishPrivacy()
			_ = attemptRequest.Body.Close()
			if request.Context().Err() != nil {
				return
			}
			last = executionFailure{
				kind:       executionFailureCredential,
				err:        authorizeErr,
				endpointID: candidate.Service.ID,
			}
			records.noteCandidateRejected(last.endpointID, last.code())
			if !body.Replayable() {
				break
			}
			continue
		}
		if test != nil && test.observer.Authorization != nil {
			test.observer.Authorization(headers.Clone())
		}
		if candidate.KeyID != "" && candidate.KeyHint == "" && headers != nil {
			authSecret := extractAuthHeaderSecret(authorizationEndpoint.Auth, headers)
			candidate.KeyHint = contract.CredentialHint(authSecret)
			clear(authSecret)
		}
		baseURL, parseErr := url.Parse(candidate.BaseURL)
		if parseErr != nil {
			finishPrivacy()
			_ = attemptRequest.Body.Close()
			if candidate.KeyID != "" {
				schedule.excludeService(candidate.Service.ID)
			}
			last = executionFailure{
				kind:       executionFailureConfiguration,
				err:        parseErr,
				endpointID: candidate.Service.ID,
			}
			records.noteCandidateRejected(last.endpointID, last.code())
			if !body.Replayable() {
				break
			}
			continue
		}
		baseURL = providerapi.BaseURL(candidate.Service.Kind, plan.UpstreamProtocol, baseURL)
		attemptRequest.URL = providerapi.RequestURL(candidate.Service.Kind, plan.UpstreamProtocol, attemptRequest.URL)
		if candidate.Service.Kind == contract.ServiceKindCodexSubscription {
			attemptRequest.URL.Path = strings.TrimPrefix(attemptRequest.URL.Path, "/v1")
			if attemptRequest.URL.RawPath != "" {
				attemptRequest.URL.RawPath = strings.TrimPrefix(attemptRequest.URL.RawPath, "/v1")
			}
		}

		if limiter != nil {
			if until := limiter.RateLimitedUntil(candidate); !until.IsZero() {
				// The upstream asked to wait; this route alone sits out until then.
				records.noteCandidateRejected(candidate.Service.ID, string(contract.RoutingSkipRateLimited))
				records.noteRoutingSkip(candidate.Service.ID, contract.RoutingSkipRateLimited)
				rateLimited = append(rateLimited, endpoint.RateLimitedCandidate{
					Service: candidate.Service.ID, ServiceName: candidate.Service.Name, Model: upstreamModel, Until: until,
				})
				finishPrivacy()
				_ = attemptRequest.Body.Close()
				if !body.Replayable() {
					break
				}
				continue
			}
		}
		recordSession := recordSessionFromContext(request.Context())
		if candidate.Service.Kind == contract.ServiceKindOpenCodeGo || candidate.Service.Kind == contract.ServiceKindOpenCodeZen {
			if headers == nil {
				headers = make(http.Header)
			}
			if attemptRequest.Header.Get("X-Opencode-Session") == "" && recordSession != nil {
				sessionID := recordSession.sessionID
				if sessionID != "" {
					headers.Set("X-Opencode-Session", string(sessionID))
				}
			}
		}

		outWriter := http.ResponseWriter(downstream)
		var restoring *restoringResponseWriter
		var relayWriter *relayKitResponseWriter
		// A compressed reply hides its text from the capture and from the
		// plugins' marker lines.
		if recordSession != nil &&
			(recordSession.responseCaptureEnabled() ||
				recordSession.upstreamResponseCapture.enabled ||
				recordSession.plugins != nil) {
			attemptRequest.Header.Del("Accept-Encoding")
		}
		canRepairThinking := body.Replayable() && policy.AllowsThinkingSignatureRecovery() &&
			supportsThinkingSignatureRecovery(plan, upstreamModel)
		canRepairOpenAIReasoning := body.Replayable() && policy.AllowsOpenAIReasoningRecovery() &&
			supportsOpenAIReasoningRecovery(plan, upstreamModel)
		canRepairOpenAIFunction := body.Replayable() && policy.AllowsOpenAIFunctionOutputRecovery() &&
			supportsOpenAIReasoningRecovery(plan, upstreamModel)
		canRepairOpenAI := canRepairOpenAIReasoning || canRepairOpenAIFunction
		if canRepairThinking || canRepairOpenAI {
			// Inspect structured error messages without negotiating a compressed body.
			attemptRequest.Header.Del("Accept-Encoding")
		}
		// Writer onion (outermost receives upstream bytes first):
		// Native/Delegated: upstream -> privacy restore -> client
		// RelayKit: upstream -> convert -> privacy restore -> client
		// A forced Codex stream is first aggregated: upstream -> aggregate -> ...
		if len(redactions) > 0 {
			attemptRequest.Header.Del("Accept-Encoding")
			restoring = newRestoringResponseWriter(
				outWriter,
				redactions,
				classified.Streaming,
				classified.Protocol,
				privacyResult.toolArguments,
			)
			outWriter = restoring
		}
		// Plugins rewrite and read the response in the client's protocol,
		// before the privacy restore.
		var pluginWriter *pluginResponseWriter
		if test == nil && recordSession != nil && (recordSession.extensions.RewritesResponses(classified.Streaming) || recordSession.extensions.Observes()) {
			attemptRequest.Header.Del("Accept-Encoding")
			pluginWriter = newPluginResponseWriter(request.Context(), outWriter, recordSession.extensions, classified.Protocol, classified.Streaming)
			recordSession.replyPlugins = pluginWriter
			outWriter = pluginWriter
		}
		// The request processing instances check the answer's text in the
		// client's protocol, after any conversion.
		var replyCheck *replyWriter
		if test == nil && replyChecked(classified.Protocol) {
			attempt := pluginhost.RequestAttempt{Protocol: plan.UpstreamProtocol, UpstreamModel: upstreamModel, Index: candidateIndex}
			if check := recordSession.requestPluginRun().Reply(request.Context(), classified.Protocol, classified.Streaming, attempt); check != nil {
				attemptRequest.Header.Del("Accept-Encoding")
				replyCheck = newReplyWriter(outWriter, check, classified.Protocol, classified.Streaming)
				outWriter = replyCheck
			}
		}
		if plan.Type == contract.PlanTypeRelayKit {
			attemptRequest.Header.Del("Accept-Encoding")
			relayWriter, planErr = newRelayKitResponseWriter(
				outWriter, handler.conversionEngine, plan, classified.Model, upstreamModel, conversion.State,
			)
			if planErr != nil {
				finishPrivacy()
				_ = attemptRequest.Body.Close()
				last = executionFailure{kind: executionFailureConversionUnsupported, err: planErr, endpointID: candidate.Service.ID}
				continue
			}
			outWriter = relayWriter
		}
		var codexAggregate *codexAggregateWriter
		if codexForcedStream {
			// The Codex backend only streams; rebuild the JSON response locally.
			attemptRequest.Header.Del("Accept-Encoding")
			attemptRequest.Header.Set("Accept", "text/event-stream")
			codexAggregate = newCodexAggregateWriter(outWriter)
			outWriter = codexAggregate
		}
		responseTimeout := handler.responseStartTimeout
		if policy.ResponseStartTimeoutSeconds != nil {
			responseTimeout = time.Duration(*policy.ResponseStartTimeoutSeconds) * time.Second
		}
		if test != nil {
			// The test owns its total deadline, independently of routing policy.
			responseTimeout = 0
		}
		attemptContext := newResponseStartContext(attemptRequest.Context(), responseTimeout)
		attemptRequest = attemptRequest.WithContext(attemptContext.Context())
		startWriter := newResponseStartWriter(outWriter, func(int) {
			// The first response byte disarms the response-start deadline.
			_ = attemptContext.ResponseStarted()
		})
		forwardTarget := transport.Target{
			Service: candidate.Service, ProxyCredentials: handler.proxyCredentials,
			BaseURL:        baseURL,
			RequestHeaders: headers,
		}
		attemptStarted := false
		forwardTarget.ObserveOutbound = func(outbound *http.Request) {
			attemptStarted = true
			schedule.started(candidateIndex)
			replayLastHTTP = nil
			if recordSession != nil {
				recordSession.beginNetworkAttempt(
					request.Context(),
					candidate,
					plan,
					images,
					handler.requestRecords,
					handler.recordLogger,
				)
				if handler.requestRecords != nil && candidate.Service.UpstreamRevision != "" && plan.Streaming &&
					plan.InputProtocol == contract.ProtocolGoogleGenerateContent && plan.UpstreamProtocol == plan.InputProtocol &&
					outboundGeminiValidated(outbound, candidate.Service.Kind == contract.ServiceKindAntigravitySubscription) {
					recordSession.geminiToolRoute = candidate.Service.UpstreamRevision
				}
				// Rewrites go first so a long conversion report cannot crowd
				// them out of the diagnostics limit.
				recordSession.noteGatewayRewrites(reasoning, identity)
				recordSession.noteConversionDiagnostics(contract.ConversionDiagnosticPhaseRequest, conversion.Diagnostics)
				recordSession.noteConversionDiagnostics(contract.ConversionDiagnosticPhaseRequest, officialDiagnostics)
				recordSession.noteGatewayReasoning(reasoning)
				recordSession.observeOutboundCapture(outbound)
			}
			if test != nil && test.observer.Outbound != nil {
				test.observer.Outbound()
			}
		}
		// A replayable request can still move on if the stream refuses it
		// before the client has seen a byte. Tests and WebSocket turns
		// cannot. The hold reads the raw stream, below the record and risk
		// observers, which see the held bytes when they are passed on.
		// Antigravity wraps its stream in an envelope the transport removes
		// only after them.
		holdStart := test == nil && body.Replayable() && responsesWSTurnFromContext(request.Context()) == nil &&
			candidate.Service.Kind != contract.ServiceKindAntigravitySubscription && holdsStreamStart(plan.UpstreamProtocol)
		if holdStart && classified.Streaming {
			// The hold reads events as they arrive, which a compressed stream hides.
			attemptRequest.Header.Del("Accept-Encoding")
		}
		var startFailure *streamFailure
		var startErr error
		var responseRetryAfter time.Duration
		coolOverload := func(event []byte, retryAfter time.Duration) time.Duration {
			if limiter == nil || !streamFailureOverloaded(plan.UpstreamProtocol, event) {
				return retryAfter
			}
			duration := max(streamOverloadCooldown, retryAfter, time.Duration(policy.InitialDelayMS)*time.Millisecond)
			limiter.RecordRateLimit(candidate, duration)
			return duration
		}
		forwardTarget.WrapResponseBody = func(status int, header http.Header, body io.ReadCloser) io.ReadCloser {
			if holdStart && holdsStreamResponse(status, header) {
				// The response has started; only the client waits for the hold.
				startWriter.markStarted(status)
				body, startFailure, startErr = holdStreamStart(attemptRequest.Context(), body, plan.UpstreamProtocol)
			}
			if test != nil && test.observer.WrapResponseBody != nil {
				body = test.observer.WrapResponseBody(body)
			}
			if recordSession != nil {
				body = recordSession.wrapUpstreamResponseBody(status, header, body)
			}
			if !protection.risk {
				return body
			}
			return handler.watchSubscriptionStream(request.Context(), candidate, status, header, body)
		}
		forwardTarget.HandleResponse = func(response *http.Response) error {
			if test != nil && test.observer.Response != nil {
				test.observer.Response(response.StatusCode)
			}
			startWriter.markStarted(response.StatusCode)
			responseRetryAfter = parseRetryAfter(response.Header.Get("Retry-After"), time.Now())
			if loopback != nil && handler.claudeOfficial != nil {
				handler.claudeOfficial.ObserveUsage(context.WithoutCancel(request.Context()), candidate.Service.ID, response.Header)
			}
			if startErr != nil {
				// Nothing reached the client, so the stream failed like a
				// dropped connection.
				_ = response.Body.Close()
				return transport.NewResponseError(startErr)
			}
			// A refusal in the stream follows the rule for its HTTP status.
			status := response.StatusCode
			if startFailure != nil {
				status = startFailure.status
			}
			if status < 400 {
				handler.clearExpiredSubscriptionRisk(request.Context(), candidate, time.Now())
			}
			if status >= 400 {
				action := policy.ActionForStatus(status)
				reason := "http_" + fmt.Sprint(status)
				if startFailure != nil {
					reason = "stream_" + fmt.Sprint(status)
				}
				inspectedDone, inspectedComplete := false, false
				var inspected []byte
				inspect := func() ([]byte, bool) {
					if !inspectedDone {
						inspected, inspectedComplete = inspectRecoveryError(response)
						inspectedDone = true
					}
					return inspected, inspectedComplete
				}
				var risk subscriptionRiskSignal
				if protection.risk && handler.subscriptionRisk != nil && subscriptionRiskKind(candidate.Service.Kind) {
					if startFailure != nil {
						// The stream watcher reports the event for the account when
						// the held bytes pass it.
						risk = classifySubscriptionStreamError(candidate.Service.Kind, startFailure.event, time.Now())
					} else if subscriptionRiskStatus(response.StatusCode) {
						risk = inspectSubscriptionRisk(candidate.Service.Kind, response, inspect, time.Now())
						handler.applySubscriptionRisk(request.Context(), candidate, risk, headers)
					}
				}
				accountBlocked := risk.scope == subscriptionRiskAccount
				if accountBlocked {
					// The paused account cannot serve this request either; move on
					// without retrying any of its routes.
					action = contract.FailureFailover
					schedule.excludeService(candidate.CanonicalService().ID)
				}
				if response.StatusCode == http.StatusBadRequest && candidate.Service.Kind == contract.ServiceKindClaudeSubscription &&
					claudeExtraUsageRejection(response, inspect) {
					// Another Claude subscription would refuse it as well, or bill
					// it to extra usage.
					schedule.excludeKind(contract.ServiceKindClaudeSubscription)
				}
				var repaired []byte
				if response.StatusCode == http.StatusBadRequest && !downstream.Committed() && !accountBlocked &&
					(canRepairThinking || canRepairOpenAI) && repairedTargets[repairTarget] == nil &&
					schedule.total < schedule.policy.MaxAttempts {
					data, complete := inspect()
					if complete && canRepairThinking && isThinkingSignatureError(data) {
						repaired = prepareReasoningRecovery(body, rectifyThinkingSignature)
						if repaired != nil {
							reason = thinkingSignatureRecoveryReason
						}
					} else if complete && canRepairOpenAI {
						repairReason := ""
						repaired = prepareReasoningRecovery(body, func(original []byte) ([]byte, bool) {
							next, name, ok := rectifyOpenAIRequest(original, data, openAIRepairScope{
								reasoning:      canRepairOpenAIReasoning,
								functionOutput: canRepairOpenAIFunction,
							})
							if ok {
								repairReason = name
							}
							return next, ok
						})
						if repaired != nil {
							reason = repairReason
						}
					}
				}
				if (status == http.StatusInternalServerError || status == http.StatusBadGateway) &&
					action != contract.FailureStop && !downstream.Committed() &&
					schedule.total < schedule.policy.MaxAttempts {
					signedHistoryErr := false
					if startFailure != nil {
						signedHistoryErr = isNonRetryableSignedHistoryError(startFailure.event)
					} else {
						signedHistoryErr = inspectNonRetryableSignedHistoryError(response, inspect)
					}
					if signedHistoryErr {
						action = contract.FailureStop
					}
				}
				preferPoolSwitch := false
				var keyRisk *contract.ServiceKeyRisk
				var keyRetryDelay time.Duration
				if test == nil && candidate.KeyID != "" && candidate.Service.Kind.IsHTTP() {
					if serviceKeyRiskStatus(status) {
						authSecret := extractAuthHeaderSecret(authorizationEndpoint.Auth, headers)
						keyRisk, keyRetryDelay = inspectServiceKeyRisk(status, response, inspect, time.Now(), authSecret, responseRetryAfter)
						clear(authSecret)
					}
					if keyRisk != nil {
						handler.reportServiceKeyRisk(request.Context(), candidate, *keyRisk, attemptStartedAt)
						schedule.excludeCandidate(candidateIndex)
						action = contract.FailureFailover
						preferPoolSwitch = true
					} else if status == http.StatusTooManyRequests || status == 529 {
						preferPoolSwitch = true
					} else if status == http.StatusUnauthorized || status == http.StatusPaymentRequired {
						preferPoolSwitch = true
					} else if !isKeyScopedHTTPStatus(status) {
						// Service-level HTTP outages (e.g. 500/502/503/504/408) affect
						// the host, not just one key: skip sibling keys so failover
						// advances directly to backup providers.
						schedule.excludeSiblingKeys(candidateIndex)
					}
				}
				retryAfter := responseRetryAfter
				if keyRetryDelay > retryAfter {
					retryAfter = keyRetryDelay
				}
				if startFailure != nil {
					retryAfter = coolOverload(startFailure.event, retryAfter)
				}
				if risk.scope == subscriptionRiskModel {
					retryAfter = max(retryAfter, risk.cooldown)
				}
				if test == nil && keyRisk == nil && (status == http.StatusTooManyRequests || (candidate.KeyID != "" && status == 529)) {
					if cooldown, ok := handler.resolver.(endpoint.RateLimitController); ok {
						duration := max(retryAfter, time.Duration(policy.InitialDelayMS)*time.Millisecond)
						if status == 529 && duration == 0 {
							duration = streamOverloadCooldown
						}
						if until := risk.observation.PausedUntil; accountBlocked && until != nil {
							// Hold concurrent in-flight requests off this route until the
							// persisted pause is visible to their next resolution.
							duration = max(duration, time.Until(*until))
						}
						cooldown.RecordRateLimit(candidate, duration)
					}
				}
				recovering := false
				if repaired != nil && schedule.repair(candidateIndex) {
					repairedTargets[repairTarget] = repaired
					recovering = true
				} else {
					recovering = schedule.recoverPool(candidateIndex, action, retryAfter, preferPoolSwitch)
				}
				if recovering {
					// Keep only a small complete error for the rare case where every
					// remaining candidate fails local preparation or health admission.
					limit := 64 * 1024
					if startFailure != nil {
						// The held events come first.
						limit += startFailure.held
					}
					stopRead := time.AfterFunc(time.Second, func() { attemptContext.cancel(context.DeadlineExceeded) })
					data, readErr := io.ReadAll(io.LimitReader(response.Body, int64(limit)+1))
					stopRead.Stop()
					_ = response.Body.Close()
					complete := readErr == nil && len(data) <= limit
					failure := recordSession.upstreamHTTPErrorSummary(response.StatusCode)
					if startFailure != nil {
						// The held events already carry the error, so the stream
						// can be shown as far as it was read.
						complete = true
						failure = startFailure.summary()
					}
					savedHeaders := downstream.Header().Clone()
					replayLastHTTP = func() {
						resetResponseHeaders(downstream.Header(), savedHeaders)
						if complete {
							response.Body = io.NopCloser(bytes.NewReader(data))
							_ = transport.WriteResponse(outWriter, response)
							if codexAggregate != nil {
								_ = codexAggregate.Finish()
							}
							if relayWriter != nil {
								_ = relayWriter.Finish()
							}
							if restoring != nil {
								_ = restoring.Finish()
							}
						} else {
							writeInferenceError(downstream, response.StatusCode, "upstream_error", "upstream returned an error and no recovery target was available", false, nil)
						}
						if recordSession != nil {
							recordSession.noteServed(candidate, plan)
							recordSession.noteFailed(failure)
							recordSession.noteRecoveryStop("targets_exhausted")
						}
					}
					return &retryHTTPError{status: status, reason: reason, summary: failure}
				}
				if recordSession != nil {
					recordSession.noteRecoveryStop(schedule.stopReason)
				}
			}
			return transport.WriteResponse(startWriter, response)
		}
		var forwardErr error
		if candidate.Service.Kind == contract.ServiceKindPlugin {
			// A plugin adapts this provider: it builds the upstream request
			// and turns the answer into the attempt's protocol.
			forwardErr = handler.plugins.ForwardProvider(startWriter, attemptRequest, forwardTarget, pluginhost.ProviderAttempt{
				Protocol: plan.UpstreamProtocol, Model: upstreamModel, Stream: classified.Streaming, Index: candidateIndex,
				ClientPath: request.URL.Path,
			}, handler.providerTransport.RoundTrip)
		} else if turn := responsesWSTurnFromContext(request.Context()); turn != nil {
			forwardErr = turn.forward(startWriter, attemptRequest, forwardTarget, candidate, upstreamModel)
		} else if official && loopback == nil {
			forwardErr = handler.forwardClaudeOfficial(startWriter, attemptRequest, forwardTarget)
		} else {
			forwardErr = handler.forwarder.Forward(startWriter, attemptRequest, forwardTarget)
		}
		if startFailure == nil && recordSession != nil && recordSession.upstreamScanner != nil {
			// A late overload cannot be retried after commitment, but it must
			// still keep new requests off this route. A completed response
			// clears the scanner's error and establishes no cooldown.
			_ = recordSession.upstreamScanner.Usage()
			coolOverload(recordSession.upstreamScanner.failure, responseRetryAfter)
		}
		if test != nil {
			var responseErr *transport.ResponseError
			if errors.As(forwardErr, &responseErr) {
				test.responseError = forwardErr
			}
		}
		// Compatibility forwarders may not expose ObserveOutbound. The built-in
		// transport always calls it immediately before I/O.
		var preparationError *transport.TargetError
		if !attemptStarted && !errors.As(forwardErr, &preparationError) {
			schedule.started(candidateIndex)
			replayLastHTTP = nil
		}
		var retryHTTP *retryHTTPError
		_ = errors.As(forwardErr, &retryHTTP)
		attemptContext.Stop()
		timedOut := attemptContext.TimedOut()
		relayConversionFailed := false
		if codexAggregate != nil && retryHTTP == nil && forwardErr == nil {
			if finishErr := codexAggregate.Finish(); finishErr != nil {
				forwardErr = transport.NewResponseError(finishErr)
			}
		}
		if relayWriter != nil && forwardErr == nil {
			if finishErr := relayWriter.Finish(); finishErr != nil {
				forwardErr = transport.NewResponseError(finishErr)
				relayConversionFailed = !downstream.Committed()
			}
		}
		if relayWriter != nil && attemptStarted {
			recordSession.noteConversionDiagnostics(contract.ConversionDiagnosticPhaseResponse, relayWriter.responseDiagnostics())
		}
		if retryHTTP == nil && replyCheck != nil && (forwardErr == nil || classified.Streaming) {
			if finishErr := replyCheck.Finish(); finishErr != nil && forwardErr == nil {
				forwardErr = transport.NewResponseError(finishErr)
			}
		}
		if retryHTTP == nil && pluginWriter != nil && (forwardErr == nil || classified.Streaming) {
			if finishErr := pluginWriter.Finish(); finishErr != nil && forwardErr == nil {
				forwardErr = transport.NewResponseError(finishErr)
			}
		}
		if retryHTTP == nil && restoring != nil && (forwardErr == nil || classified.Streaming) {
			if finishErr := restoring.Finish(); finishErr != nil && forwardErr == nil {
				forwardErr = transport.NewResponseError(finishErr)
			}
		}
		if restoring != nil {
			if session := recordSessionFromContext(request.Context()); session != nil {
				session.notePrivacyRestore(restoring.privacyRestoreSummary())
			}
		}
		if retryHTTP == nil && relayWriter != nil && forwardErr != nil && !downstream.Committed() {
			_ = relayWriter.streamClose()
		}
		finishPrivacy()
		_ = attemptRequest.Body.Close()

		if retryHTTP != nil {
			last = executionFailure{kind: executionFailureUpstream, err: retryHTTP, endpointID: candidate.Service.ID}
			lastNetworkFailure = last
			if recordSession != nil {
				recordSession.noteRecoveryDecision(candidateIndex, schedule, retryHTTP.reason)
			}
			demoteFailedAttemptForRetry(request.Context(), recordSession, handler.requestRecords, handler.auditBlobs, retryHTTP.summary, handler.recordLogger)
			if relayWriter != nil {
				_ = relayWriter.streamClose()
			}
			continue
		}
		if timedOut {
			if forwardErr == nil {
				forwardErr = context.DeadlineExceeded
			} else if !isUpstreamTimeout(forwardErr) {
				forwardErr = fmt.Errorf("%w: upstream response start", context.DeadlineExceeded)
			}
		}
		if forwardErr != nil && !timedOut && request.Context().Err() != nil && recordSession.clientReceivedTerminal() {
			// Clients such as Codex hang up as soon as the terminal event arrives,
			// often before upstream EOF. The response was already delivered whole.
			forwardErr = nil
		}
		if forwardErr == nil {
			if session := recordSessionFromContext(request.Context()); session != nil {
				session.noteServed(candidate, plan)
				session.noteSucceeded()
				if session.status == contract.RequestStatusSucceeded {
					session.noteRecoveryStop("succeeded")
					if test == nil {
						// The client may already be gone after a delivered response.
						rememberContext := context.WithoutCancel(request.Context())
						handler.rememberResponseAffinity(rememberContext, session, candidate, plan)
						handler.rememberChannelBinding(rememberContext, session, candidate)
						if candidate.KeyID != "" && session.sessionID != "" {
							if controller, ok := handler.resolver.(endpoint.KeyPoolController); ok {
								controller.RecordKeySuccess(candidate.Service.ID, string(session.sessionID), candidate.KeyID)
							}
						}
					}
				} else if session.recovery == nil || session.recovery.StopReason == "" {
					// The upstream ended the stream with an error after it
					// reached the client.
					session.noteRecoveryStop("response_committed")
				}
			}
			return
		}
		if request.Context().Err() != nil {
			recordSession.noteRecoveryStop("cancelled")
			return
		}

		var upstreamErr *transport.UpstreamError
		preResponseFailure := timedOut || errors.As(forwardErr, &upstreamErr)
		var responseErr *transport.ResponseError
		bufferedResponseFailure := errors.As(forwardErr, &responseErr) &&
			!downstream.Committed()
		if turn := responsesWSTurnFromContext(request.Context()); turn != nil && turn.cannotReplay() {
			// A sent WebSocket turn or already-bound socket cannot be replayed,
			// even when restoration buffered all output, the response-start
			// deadline expired, or the upstream connection already closed.
			preResponseFailure = false
			bufferedResponseFailure = false
		}
		safeRetryFailure := preResponseFailure || bufferedResponseFailure

		// This check is deliberately independent of transport error typing.
		// Once headers, a flush, or body bytes reached the client, another
		// upstream attempt could only corrupt the response.
		if downstream.Committed() {
			recordSession.noteRecoveryStop("response_committed")
			if session := recordSessionFromContext(request.Context()); session != nil {
				session.noteServed(candidate, plan)
				session.noteFailed(errorSummaryFromInference(
					"upstream_stream_interrupted",
					interruptedStreamMessage(forwardErr),
					true,
				))
			}
			return
		}
		if responseErr != nil && !bufferedResponseFailure {
			status := http.StatusBadGateway
			code := "upstream_interrupted"
			message := "upstream WebSocket response ended before a terminal event"
			recordCode := "upstream_stream_interrupted"
			recordMessage := interruptedStreamMessage(forwardErr)
			retryable := true
			switch {
			case timedOut || isUpstreamTimeout(forwardErr):
				status = http.StatusGatewayTimeout
				code = "upstream_timeout"
				message = "upstream timed out before sending a WebSocket event"
				recordCode = code
				recordMessage = message
			case errors.Is(forwardErr, transport.ErrResponsesSocketClosed):
				status = http.StatusBadGateway
				code = "upstream_websocket_closed"
				message = "upstream WebSocket connection is already closed"
				recordCode = code
				recordMessage = message
			case errors.Is(forwardErr, transport.ErrResponsesBindingChanged):
				status = http.StatusConflict
				code = "upstream_binding_changed"
				message = "upstream WebSocket binding changed; reconnect to use a different provider or credential"
				recordCode = code
				recordMessage = message
				retryable = false
			}
			if responsesWSTurnFromContext(request.Context()) != nil {
				writeInferenceError(downstream, status, code, message, retryable, nil)
			}
			if session := recordSessionFromContext(request.Context()); session != nil {
				session.noteServed(candidate, plan)
				session.noteFailed(errorSummaryFromInference(
					recordCode,
					recordMessage,
					retryable,
				))
			}
			return
		}
		var targetErr *transport.TargetError
		if errors.As(forwardErr, &targetErr) {
			if candidate.KeyID != "" {
				schedule.excludeService(candidate.Service.ID)
			}
			last = executionFailure{
				kind:       executionFailureConfiguration,
				err:        forwardErr,
				endpointID: candidate.Service.ID,
			}
			continue
		}
		if relayConversionFailed {
			if candidate.KeyID != "" {
				schedule.excludeSiblingKeys(candidateIndex)
			}
			last = executionFailure{
				kind:       executionFailureConversionFailed,
				err:        forwardErr,
				endpointID: candidate.Service.ID,
			}
			if !body.Replayable() {
				break
			}
			if !schedule.recover(candidateIndex, contract.FailureFailover, 0) {
				recordSession.noteRecoveryStop(schedule.stopReason)
				break
			}
			recordSession.noteRecoveryDecision(candidateIndex, schedule, "conversion_failed")
			demoteFailedAttemptForRetry(
				request.Context(),
				recordSession,
				handler.requestRecords,
				handler.auditBlobs,
				errorSummaryFromInference(
					"relaykit_conversion_failed",
					"upstream response could not be converted",
					true,
				),
				handler.recordLogger,
			)
			continue
		}

		last = executionFailure{
			kind:       executionFailureUpstream,
			err:        forwardErr,
			endpointID: candidate.Service.ID,
		}
		lastNetworkFailure = last
		if !safeRetryFailure || !body.Replayable() {
			recordSession.noteRecoveryStop("body_not_replayable")
			break
		}
		code := "upstream_unavailable"
		fallback := upstreamUnavailableFallback
		if isUpstreamTimeout(forwardErr) {
			code = "upstream_timeout"
			fallback = upstreamTimeoutFallback
		}
		message := operatorTransportMessage(forwardErr, fallback)
		action := policy.NetworkError
		if isUpstreamTimeout(forwardErr) {
			action = policy.ResponseTimeout
		}
		if candidate.KeyID != "" {
			// Network errors and timeouts are service-level outages; do not
			// burn attempt budget across sibling keys of the unreachable host.
			schedule.excludeSiblingKeys(candidateIndex)
		}
		if !schedule.recover(candidateIndex, action, 0) {
			recordSession.noteRecoveryStop(schedule.stopReason)
			break
		}
		recordSession.noteRecoveryDecision(candidateIndex, schedule, code)
		demoteFailedAttemptForRetry(
			request.Context(),
			recordSession,
			handler.requestRecords,
			handler.auditBlobs,
			errorSummaryFromInference(code, message, true),
			handler.recordLogger,
		)
	}

	if session := recordSessionFromContext(request.Context()); session != nil && session.pendingAttempt != nil {
		reason := schedule.stopReason
		if reason == "" {
			reason = "targets_exhausted"
		}
		session.noteRecoveryStop(reason)
	}
	if downstream.Committed() || request.Context().Err() != nil {
		if request.Context().Err() != nil {
			recordSessionFromContext(request.Context()).noteRecoveryStop("cancelled")
		}
		return
	}
	if replayLastHTTP != nil {
		replayLastHTTP()
		return
	}
	resetResponseHeaders(downstream.Header(), initialHeaders)
	if last.kind == executionFailureNone {
		// Only upstream cooldowns leave every candidate unattempted.
		handler.writeResolveError(
			downstream,
			request,
			classified,
			&endpoint.RateLimitedCandidatesError{Limits: rateLimited},
		)
		return
	}
	if lastNetworkFailure.kind != executionFailureNone {
		last = lastNetworkFailure
	}
	records.noteAttemptedService(last.endpointID)
	handler.writeExecutionFailure(downstream, request, classified, last)
}

func demoteFailedAttemptForRetry(
	ctx context.Context,
	session *recordSession,
	store RequestRecordStore,
	blobs AuditBlobPersister,
	summary contract.ErrorSummary,
	logf func(string, ...any),
) {
	if session == nil {
		return
	}
	session.demoteCurrentAttemptToChild(ctx, store, blobs, summary, logf)
}

func (handler *Handler) writeExecutionFailure(
	writer http.ResponseWriter,
	request *http.Request,
	classified Request,
	failure executionFailure,
) {
	session := recordSessionFromContext(request.Context())
	switch failure.kind {
	case executionFailureCapability:
		writePlannerCapability(writer, failure.capability)
		session.noteFailed(errorSummaryFromInference(
			"missing_protocol_capability",
			"no endpoint provides the requested protocol capability",
			false,
		))
	case executionFailureCredential:
		writeInferenceError(
			writer,
			http.StatusServiceUnavailable,
			"credential_unavailable",
			"selected endpoint credential is unavailable",
			true,
			[]errorDetail{{
				Protocol:  string(classified.Protocol),
				ServiceID: string(failure.endpointID),
			}},
		)
		session.noteFailed(errorSummaryFromInference(
			"credential_unavailable",
			"selected endpoint credential is unavailable",
			true,
		))
	case executionFailureConfiguration:
		writeInferenceError(
			writer,
			http.StatusInternalServerError,
			"invalid_endpoint_configuration",
			"selected endpoint configuration is invalid",
			false,
			nil,
		)
		session.noteFailed(errorSummaryFromInference(
			"invalid_endpoint_configuration",
			"selected endpoint configuration is invalid",
			false,
		))
	case executionFailureConversionUnsupported:
		writeInferenceError(writer, http.StatusUnprocessableEntity, "relaykit_conversion_unsupported",
			"selected protocol conversion is unsupported", false, nil)
		session.noteFailed(errorSummaryFromInference("relaykit_conversion_unsupported", "selected protocol conversion is unsupported", false))
	case executionFailureConversionFailed:
		writeInferenceError(writer, http.StatusBadGateway, "relaykit_conversion_failed",
			"upstream response could not be converted", true, nil)
		session.noteFailed(errorSummaryFromInference("relaykit_conversion_failed", "upstream response could not be converted", true))
	default:
		status := http.StatusBadGateway
		code := "upstream_unavailable"
		fallback := upstreamUnavailableFallback
		if isUpstreamTimeout(failure.err) {
			status = http.StatusGatewayTimeout
			code = "upstream_timeout"
			fallback = upstreamTimeoutFallback
		}
		message := operatorTransportMessage(failure.err, fallback)
		writeInferenceError(writer, status, code, message, true, []errorDetail{{
			Protocol:  string(classified.Protocol),
			ServiceID: string(failure.endpointID),
		}})
		session.noteFailed(errorSummaryFromInference(code, message, true))
	}
}

func requiresInspectedJSON(protocol contract.ProtocolID) bool {
	switch protocol {
	case contract.ProtocolOpenAIResponses,
		contract.ProtocolOpenAIResponsesCompact,
		contract.ProtocolAnthropicMessages,
		contract.ProtocolOpenAIChat,
		contract.ProtocolOpenAICompletions,
		contract.ProtocolOpenAIEmbeddings,
		contract.ProtocolRerank,
		contract.ProtocolGoogleEmbeddings:
		return true
	default:
		return false
	}
}

type requestBodySource struct {
	request    *http.Request
	factory    func() (io.ReadCloser, error)
	first      io.ReadCloser
	replayable bool
	used       bool
	release    func()
	// contents is the whole body when the source holds it in memory.
	contents []byte
}

func captureRequestBody(request *http.Request, forceBuffer bool) (*requestBodySource, error) {
	source := &requestBodySource{request: request}
	if existing, ok := request.Body.(*metadataPermitBody); ok {
		source.release = existing.transferPermit()
	}
	if request.Body == nil || request.Body == http.NoBody {
		source.replayable = true
		source.factory = func() (io.ReadCloser, error) { return http.NoBody, nil }
		return source, nil
	}
	if request.GetBody != nil {
		if _, capturing := request.Body.(*captureTee); capturing {
			// The body factory reuses bytes classification already buffered,
			// but the inbound audit tee still needs to observe the original.
			if _, err := io.Copy(io.Discard, request.Body); err != nil {
				_ = request.Body.Close()
				source.Close()
				return nil, err
			}
		}
		source.replayable = true
		source.factory = request.GetBody
		if err := request.Body.Close(); err != nil {
			source.Close()
			return nil, err
		}
		source.releasePermit()
		return source, nil
	}

	if !forceBuffer {
		source.first = request.Body
		return source, nil
	}

	original := request.Body
	buffered, err := io.ReadAll(original)
	if err != nil {
		_ = original.Close()
		source.Close()
		return nil, err
	}
	if err := original.Close(); err != nil {
		source.Close()
		return nil, err
	}
	source.replayable = true
	source.replace(buffered)
	source.releasePermit()
	return source, nil
}

func (source *requestBodySource) Replayable() bool {
	return source != nil && source.replayable
}

// bytes returns the whole body of a replayable source.
func (source *requestBodySource) bytes() ([]byte, error) {
	if source.contents != nil {
		return source.contents, nil
	}
	body, err := source.factory()
	if err != nil {
		return nil, err
	}
	defer body.Close()
	return io.ReadAll(body)
}

// rewrite makes every attempt send contents in place of the client's body,
// with the length to match.
func (source *requestBodySource) rewrite(contents []byte) {
	source.replace(contents)
	source.request.ContentLength = int64(len(contents))
	source.request.Header.Set("Content-Length", strconv.Itoa(len(contents)))
	source.request.TransferEncoding = nil
}

// replace makes every attempt of a replayable source send contents.
func (source *requestBodySource) replace(contents []byte) {
	source.contents = contents
	source.factory = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(contents)), nil
	}
}

func (source *requestBodySource) Next(ctx context.Context) (*http.Request, bool, error) {
	if source == nil || source.request == nil {
		return nil, false, nil
	}
	cloned := source.request.Clone(ctx)
	if source.replayable {
		body, err := source.factory()
		if err != nil {
			return nil, false, err
		}
		if source.release != nil {
			// A leftover inspection permit is owned by the source, not by
			// each replayed attempt. Mark the attempt body as already
			// permitted so privacy inspection does not take a second slot.
			body = &metadataPermitBody{
				ReadCloser: body,
				release:    func() {},
			}
		}
		cloned.Body = body
		cloned.GetBody = source.factory
		return cloned, true, nil
	}
	if source.used || source.first == nil {
		return nil, false, nil
	}
	source.used = true
	cloned.Body = source.first
	cloned.GetBody = nil
	source.first = nil
	return cloned, true, nil
}

func (source *requestBodySource) releasePermit() {
	if source == nil || source.release == nil {
		return
	}
	source.release()
	source.release = nil
}

func (source *requestBodySource) Close() {
	if source == nil {
		return
	}
	if source.first != nil {
		_ = source.first.Close()
		source.first = nil
	}
	source.releasePermit()
}

type joinedReadCloser struct {
	io.Reader
	closer io.Closer
}

func (body *joinedReadCloser) Close() error {
	return body.closer.Close()
}

type commitTrackingWriter struct {
	http.ResponseWriter
	committed atomic.Bool
	status    atomic.Int32
}

func newCommitTrackingWriter(writer http.ResponseWriter) *commitTrackingWriter {
	return &commitTrackingWriter{ResponseWriter: writer}
}

func (writer *commitTrackingWriter) WriteHeader(status int) {
	if writer.status.CompareAndSwap(0, int32(status)) {
		writer.committed.Store(true)
		writer.ResponseWriter.WriteHeader(status)
	}
}

func (writer *commitTrackingWriter) Write(chunk []byte) (int, error) {
	if writer.status.Load() == 0 {
		writer.WriteHeader(http.StatusOK)
	}
	writer.committed.Store(true)
	return writer.ResponseWriter.Write(chunk)
}

func (writer *commitTrackingWriter) Flush() {
	_ = writer.FlushError()
}

func (writer *commitTrackingWriter) FlushError() error {
	if writer.status.Load() == 0 {
		writer.WriteHeader(http.StatusOK)
	} else {
		writer.committed.Store(true)
	}
	return http.NewResponseController(writer.ResponseWriter).Flush()
}

func (writer *commitTrackingWriter) Unwrap() http.ResponseWriter {
	return writer.ResponseWriter
}

func (writer *commitTrackingWriter) Committed() bool {
	return writer.committed.Load()
}

func (writer *commitTrackingWriter) Status() int {
	return int(writer.status.Load())
}

type responseStartWriter struct {
	http.ResponseWriter
	once    sync.Once
	started func(int)
}

func newResponseStartWriter(
	writer http.ResponseWriter,
	started func(int),
) *responseStartWriter {
	return &responseStartWriter{ResponseWriter: writer, started: started}
}

func (writer *responseStartWriter) markStarted(status int) {
	writer.once.Do(func() {
		writer.started(status)
	})
}

func (writer *responseStartWriter) WriteHeader(status int) {
	writer.markStarted(status)
	writer.ResponseWriter.WriteHeader(status)
}

func (writer *responseStartWriter) Write(chunk []byte) (int, error) {
	writer.markStarted(http.StatusOK)
	return writer.ResponseWriter.Write(chunk)
}

func (writer *responseStartWriter) Flush() {
	_ = writer.FlushError()
}

func (writer *responseStartWriter) FlushError() error {
	writer.markStarted(http.StatusOK)
	return http.NewResponseController(writer.ResponseWriter).Flush()
}

func (writer *responseStartWriter) Unwrap() http.ResponseWriter {
	return writer.ResponseWriter
}

type responseStartContext struct {
	ctx     context.Context
	cancel  context.CancelCauseFunc
	timer   *time.Timer
	outcome atomic.Uint32
}

const (
	responseStartPending uint32 = iota
	responseStartObserved
	responseStartTimedOut
)

func newResponseStartContext(parent context.Context, timeout time.Duration) *responseStartContext {
	ctx, cancel := context.WithCancelCause(parent)
	result := &responseStartContext{ctx: ctx, cancel: cancel}
	if timeout > 0 {
		result.timer = time.AfterFunc(timeout, func() {
			if result.outcome.CompareAndSwap(responseStartPending, responseStartTimedOut) {
				cancel(context.DeadlineExceeded)
			}
		})
	}
	return result
}

func (attempt *responseStartContext) Context() context.Context {
	return attempt.ctx
}

func (attempt *responseStartContext) ResponseStarted() bool {
	if attempt.outcome.CompareAndSwap(responseStartPending, responseStartObserved) {
		if attempt.timer != nil {
			attempt.timer.Stop()
		}
		return true
	}
	return attempt.outcome.Load() == responseStartObserved
}

func (attempt *responseStartContext) Stop() {
	_ = attempt.ResponseStarted()
	attempt.cancel(context.Canceled)
}

func (attempt *responseStartContext) TimedOut() bool {
	return attempt.outcome.Load() == responseStartTimedOut
}

func resetResponseHeaders(destination, source http.Header) {
	for name := range destination {
		delete(destination, name)
	}
	for name, values := range source {
		destination[name] = append([]string(nil), values...)
	}
}

func isUpstreamTimeout(err error) bool {
	var timeout net.Error
	return errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &timeout) && timeout.Timeout())
}
