package ingress

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/endpoint"
	"github.com/QuantumNous/astrlink/core/internal/transport"
	"github.com/gorilla/websocket"
)

const responsesWSCloseGrace = 500 * time.Millisecond

type responsesWSTurnKey struct{}
type responsesWSTurn struct {
	session  *responsesWSSession
	eventID  string
	streamID string
	controls chan []byte
	// routingModel is this turn's model after redirects; forward pins it on
	// the socket together with the client model.
	routingModel string
	// dispatched is set immediately before writing response.create upstream so
	// an ambiguous write or post-send failure never replays the generation.
	dispatched atomic.Bool
	// upstreamAttempted records whether this turn reached upstream forwarding.
	upstreamAttempted atomic.Bool
}

func (turn *responsesWSTurn) cannotReplay() bool {
	return turn.dispatched.Load() || turn.session.serviceID != ""
}

func responsesWSTurnFromContext(ctx context.Context) *responsesWSTurn {
	turn, _ := ctx.Value(responsesWSTurnKey{}).(*responsesWSTurn)
	return turn
}
func isResponsesWebSocket(request *http.Request) bool {
	return request.Method == http.MethodGet && request.URL.Path == "/v1/responses" && websocket.IsWebSocketUpgrade(request)
}

type responsesWSSession struct {
	client   *websocket.Conn
	upstream transport.ResponsesSocket
	cancel   context.CancelFunc
	// mu serializes admission, closing state, and client writes, including
	// terminal publication.
	mu            sync.Mutex
	active        *responsesWSTurn
	closing       bool
	serviceID     contract.ServiceID
	model         string
	upstreamModel string
	keyID         string
	// routingModel is the redirect result pinned when the socket bound.
	routingModel string
}

func (handler *Handler) allowResponsesWebSocketHandshake(writer http.ResponseWriter, request *http.Request) bool {
	pinned, ok := requestedService(request)
	if !ok {
		handler.writeRecordedInferenceError(
			writer,
			request,
			http.StatusBadRequest,
			"invalid_request",
			ServiceHeader+" must hold one API provider ID",
			false,
			nil,
		)
		return false
	}
	checker, ok := handler.resolver.(endpoint.ResponsesWebSocketChecker)
	if !ok {
		return true
	}
	available, err := checker.HasResponsesWebSocketCandidate(request.Context(), pinned)
	if request.Context().Err() != nil {
		return false
	}
	if err != nil {
		classified, _ := classifyFromPath(request)
		var scopeErr *endpoint.AccessTokenScopeError
		var pinnedErr *endpoint.PinnedServiceError
		switch {
		case errors.As(err, &scopeErr):
			handler.writeRecordedInferenceError(
				writer,
				request,
				http.StatusForbidden,
				"access_token_scope",
				accessTokenScopeMessage(scopeErr, classified),
				false,
				nil,
			)
		case errors.As(err, &pinnedErr):
			handler.writeRecordedInferenceError(
				writer,
				request,
				http.StatusUnprocessableEntity,
				"api_provider_unavailable",
				pinnedServiceMessage(pinnedErr, classified),
				false,
				nil,
			)
		default:
			handler.writeRecordedInferenceError(
				writer,
				request,
				http.StatusServiceUnavailable,
				"endpoint_resolver_unavailable",
				"upstream endpoint resolution failed",
				true,
				nil,
			)
		}
		return false
	}
	if !available {
		// 426 Upgrade Required lets Responses WebSocket clients fall back
		// immediately to HTTP POST /v1/responses without retrying upgrades.
		writer.Header().Set("Upgrade", "HTTP/1.1")
		handler.writeRecordedInferenceError(
			writer,
			request,
			http.StatusUpgradeRequired,
			"responses_websocket_unavailable",
			"no enabled API provider supports native Responses WebSocket",
			false,
			nil,
		)
		return false
	}
	return true
}

func (handler *Handler) serveResponsesWebSocket(writer http.ResponseWriter, request *http.Request) {
	// The normal boundary has already checked Host and the API token.
	if !handler.allowResponsesWebSocketHandshake(writer, request) {
		return
	}
	upgrader := websocket.Upgrader{HandshakeTimeout: 10 * time.Second, CheckOrigin: func(*http.Request) bool { return true }}
	client, err := upgrader.Upgrade(writer, request, nil)
	if err != nil {
		return
	}
	ctx, cancel := context.WithCancel(request.Context())
	session := &responsesWSSession{client: client, cancel: cancel}
	session.upstream.OnClose = session.onUpstreamDead
	limit := handler.maxRequestBodyBytes
	if limit == 0 {
		limit = 128 << 20
	}
	client.SetReadLimit(limit)
	var workers sync.WaitGroup
	defer func() { cancel(); session.upstream.Close(); _ = client.Close(); workers.Wait() }()
	for {
		kind, data, err := client.ReadMessage()
		if err != nil {
			return
		}
		session.mu.Lock()
		if session.closing {
			session.mu.Unlock()
			return
		}
		session.mu.Unlock()
		var envelope struct {
			Type       string `json:"type"`
			EventID    string `json:"event_id"`
			StreamID   string `json:"stream_id"`
			ResponseID string `json:"response_id"`
		}
		if kind != websocket.TextMessage || json.Unmarshal(data, &envelope) != nil {
			session.sendError("", http.StatusBadRequest, "invalid_request", "expected a JSON text event")
			continue
		}
		session.mu.Lock()
		if session.closing {
			session.mu.Unlock()
			return
		}
		if envelope.Type == "response.cancel" && session.active != nil {
			// Only forward the cancellation envelope, never arbitrary body fields.
			select {
			case session.active.controls <- responsesWSCancel(envelope.StreamID, envelope.ResponseID):
			default:
			}
			session.mu.Unlock()
			continue
		}
		if envelope.Type != "response.create" {
			session.mu.Unlock()
			session.sendError(envelope.EventID, http.StatusBadRequest, "invalid_request", "unsupported Responses WebSocket event")
			continue
		}
		if session.active != nil {
			session.mu.Unlock()
			session.sendError(envelope.EventID, http.StatusConflict, "response_in_progress", "another response.create is already in progress")
			continue
		}
		turn := &responsesWSTurn{session: session, eventID: envelope.EventID, streamID: envelope.StreamID, controls: make(chan []byte, 1)}
		session.active = turn
		session.mu.Unlock()
		workers.Add(1)
		go func() {
			defer workers.Done()
			output := &responsesWSWriter{turn: turn, header: make(http.Header)}
			defer output.finish()
			body, err := normalizeResponsesWSCreate(data)
			if err != nil {
				writeInferenceError(output, 400, "invalid_request", err.Error(), false, nil)
				return
			}
			call := request.Clone(context.WithValue(ctx, responsesWSTurnKey{}, turn))
			call.Method = http.MethodPost
			call.Body = io.NopCloser(bytes.NewReader(body))
			call.ContentLength = int64(len(body))
			call.Header.Set("Content-Type", "application/json")
			for name := range call.Header {
				if strings.HasPrefix(strings.ToLower(name), "sec-websocket-") {
					call.Header.Del(name)
				}
			}
			for _, name := range []string{"Connection", "Upgrade", "Content-Encoding", "Content-Length"} {
				call.Header.Del(name)
			}
			// Re-authenticate each turn, then use the usual routing/privacy/audit path.
			handler.ServeHTTP(output, call)
		}()
	}
}

func normalizeResponsesWSCreate(data []byte) ([]byte, error) {
	var body map[string]json.RawMessage
	if err := json.Unmarshal(data, &body); err != nil || body == nil {
		return nil, fmt.Errorf("invalid response.create")
	}
	// Accept the legacy wrapped form as well as the current flat Responses API.
	if wrapped, ok := body["response"]; ok {
		generate, streamID := body["generate"], body["stream_id"]
		body = nil
		if err := json.Unmarshal(wrapped, &body); err != nil || body == nil {
			return nil, fmt.Errorf("response must be an object")
		}
		if generate != nil {
			body["generate"] = generate
		}
		if streamID != nil {
			body["stream_id"] = streamID
		}
	}
	for _, name := range []string{"type", "event_id", "response", "stream_options", "background"} {
		delete(body, name)
	}
	if generate, ok := body["generate"]; ok && string(generate) != "true" && string(generate) != "false" {
		return nil, fmt.Errorf("generate must be a boolean")
	}
	if value, ok := body["stream_id"]; ok {
		var id string
		if json.Unmarshal(value, &id) != nil || len(id) == 0 || len(id) > 256 {
			return nil, fmt.Errorf("stream_id must contain 1-256 ASCII letters, digits, underscores, hyphens or periods")
		}
		for _, char := range id {
			if !(char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || char == '_' || char == '-' || char == '.') {
				return nil, fmt.Errorf("invalid stream_id")
			}
		}
	}
	var model string
	if json.Unmarshal(body["model"], &model) != nil || strings.TrimSpace(model) == "" {
		return nil, fmt.Errorf("model is required")
	}
	body["stream"] = json.RawMessage("true")
	return json.Marshal(body)
}

// filterCandidates keeps native Responses WebSocket candidates. model is the
// client's model, which the bound socket must match; routingModel stands in
// for a candidate without an explicit upstream model.
func (session *responsesWSSession) filterCandidates(model, routingModel string, candidates []endpoint.Resolved) []endpoint.Resolved {
	result := make([]endpoint.Resolved, 0, len(candidates))
	for _, candidate := range candidates {
		if websocketSkip(candidate, routingModel) != "" {
			continue
		}
		upstreamModel := candidate.UpstreamModel
		if upstreamModel == "" {
			upstreamModel = routingModel
		}
		if session.serviceID != "" && (session.serviceID != candidate.CanonicalService().ID ||
			session.model != model ||
			session.upstreamModel != upstreamModel ||
			(session.keyID != "" && session.keyID != candidate.KeyID)) {
			continue
		}
		result = append(result, candidate)
	}
	return result
}

// websocketSkip says why candidate cannot serve a native Responses WebSocket
// turn, or is empty when it can.
func websocketSkip(candidate endpoint.Resolved, routingModel string) contract.RoutingSkipReason {
	service := candidate.CanonicalService()
	if !service.Enabled {
		return contract.RoutingSkipDisabled
	}
	if !service.ResponsesWebSocket() {
		return contract.RoutingSkipWebSocketDisabled
	}
	if candidate.PlanType == contract.PlanTypeRelayKit {
		return contract.RoutingSkipWebSocketUnsupported
	}
	if candidate.UpstreamProtocol != "" && candidate.UpstreamProtocol != contract.ProtocolOpenAIResponses {
		return contract.RoutingSkipWebSocketUnsupported
	}
	upstreamModel := candidate.UpstreamModel
	if upstreamModel == "" {
		upstreamModel = routingModel
	}
	if format := service.ModelProtocol(upstreamModel); format != "" && format != contract.ProtocolOpenAIResponses {
		return contract.RoutingSkipWebSocketUnsupported
	}
	for _, capability := range service.Capabilities {
		if capability.Protocol == contract.ProtocolOpenAIResponses && capability.Streaming && capability.ConvertTo == "" {
			return ""
		}
	}
	return contract.RoutingSkipWebSocketUnsupported
}
func (turn *responsesWSTurn) forward(writer http.ResponseWriter, request *http.Request, target transport.Target, candidate endpoint.Resolved, upstreamModel string) error {
	turn.upstreamAttempted.Store(true)
	turn.session.upstream.OnDispatch = func() { turn.dispatched.Store(true) }
	// Hash credentials instead of retaining their plaintext as connection identity.
	headers, _ := json.Marshal(target.RequestHeaders)
	binding := fmt.Sprintf("%s/%s/%s/%x", candidate.CanonicalService().ID, upstreamModel, target.BaseURL, sha256.Sum256(headers))
	err := turn.session.upstream.Forward(writer, request, target, binding, turn.controls)
	if turn.session.upstream.Connected() {
		turn.session.serviceID = candidate.CanonicalService().ID
		turn.session.model = candidate.RequestedModel
		turn.session.upstreamModel = upstreamModel
		turn.session.keyID = candidate.KeyID
		turn.session.routingModel = turn.routingModel
		if turn.session.routingModel == "" {
			turn.session.routingModel = candidate.RequestedModel
		}
	}
	return err
}
func (session *responsesWSSession) writeLocked(data []byte) error {
	if session.closing {
		return io.ErrClosedPipe
	}
	_ = session.client.SetWriteDeadline(time.Now().Add(30 * time.Second))
	return session.client.WriteMessage(websocket.TextMessage, data)
}
func (session *responsesWSSession) closeWithFrameLocked(code int, reason string) {
	if session.closing {
		return
	}
	session.closing = true
	if session.cancel != nil {
		session.cancel()
	}
	session.upstream.Close()
	if len(reason) > 123 {
		reason = reason[:123]
	}
	_ = session.client.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_ = session.client.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(code, reason))
	// Give the client a short window to read the Close frame and echo it;
	// if it does not, the read loop wakes and closes the socket anyway.
	_ = session.client.SetReadDeadline(time.Now().Add(responsesWSCloseGrace))
}
func (session *responsesWSSession) onUpstreamDead() {
	session.mu.Lock()
	defer session.mu.Unlock()
	if session.active != nil || session.closing {
		return
	}
	session.closeWithFrameLocked(websocket.CloseGoingAway, "upstream WebSocket closed")
}
func (session *responsesWSSession) sendError(eventID string, status int, code, message string) {
	payload, _ := json.Marshal(map[string]any{"type": "error", "status": status, "event_id": eventID, "error": map[string]any{"type": "invalid_request_error", "code": code, "message": message}})
	session.mu.Lock()
	defer session.mu.Unlock()
	_ = session.writeLocked(payload)
}

// responsesWSWriter unwraps the internal SSE envelope after all response
// transformations. It holds the terminal event until recording is finished and
// admission is released, so a client can immediately start the next turn.
type responsesWSWriter struct {
	turn     *responsesWSTurn
	header   http.Header
	status   int
	buffer   []byte
	terminal []byte
}

func (writer *responsesWSWriter) Header() http.Header { return writer.header }
func (writer *responsesWSWriter) WriteHeader(status int) {
	if writer.status == 0 {
		writer.status = status
	}
}
func (writer *responsesWSWriter) Flush() {}
func (writer *responsesWSWriter) Write(data []byte) (int, error) {
	if writer.status == 0 {
		writer.status = 200
	}
	writer.buffer = append(writer.buffer, data...)
	if len(writer.buffer) > 128<<20 {
		return 0, fmt.Errorf("Responses WebSocket event exceeds size limit")
	}
	if !strings.Contains(writer.header.Get("Content-Type"), "text/event-stream") {
		return len(data), nil
	}
	for {
		end := bytes.Index(writer.buffer, []byte("\n\n"))
		if end < 0 {
			break
		}
		frame := writer.buffer[:end]
		writer.buffer = writer.buffer[end+2:]
		var payload []byte
		for _, line := range bytes.Split(frame, []byte("\n")) {
			if bytes.HasPrefix(line, []byte("data:")) {
				payload = append(payload, bytes.TrimSpace(line[5:])...)
				payload = append(payload, '\n')
			}
		}
		payload = bytes.TrimSpace(payload)
		if len(payload) == 0 || bytes.Equal(payload, []byte("[DONE]")) {
			continue
		}
		var event struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(payload, &event) != nil {
			return 0, fmt.Errorf("invalid Responses event")
		}
		if transport.ResponsesTerminalEvent(event.Type) {
			writer.terminal = bytes.Clone(payload)
			continue
		}
		writer.turn.session.mu.Lock()
		err := writer.turn.session.writeLocked(payload)
		writer.turn.session.mu.Unlock()
		if err != nil {
			return 0, err
		}
	}
	return len(data), nil
}
func (writer *responsesWSWriter) finish() {
	session := writer.turn.session
	session.mu.Lock()
	defer session.mu.Unlock()
	defer func() { session.active = nil }()
	if writer.terminal != nil {
		_ = session.writeLocked(writer.terminal)
		if session.upstream.Closed() {
			session.closeWithFrameLocked(websocket.CloseGoingAway, "upstream WebSocket closed")
		}
		return
	}
	// Preserve local and handshake errors as Responses error events.
	status := writer.status
	problem, code := extractResponsesWSError(writer.buffer)
	if status < http.StatusBadRequest {
		status = http.StatusBadGateway
	}
	if len(problem) == 0 {
		if writer.status >= http.StatusBadRequest {
			errType := "invalid_request_error"
			if status >= http.StatusInternalServerError {
				errType = "server_error"
			}
			code = "upstream_handshake_failed"
			problem, _ = json.Marshal(map[string]any{
				"type":    errType,
				"code":    code,
				"message": fmt.Sprintf("upstream rejected WebSocket handshake with HTTP %d", status),
			})
		} else {
			code = "upstream_interrupted"
			problem = json.RawMessage(`{"type":"server_error","code":"upstream_interrupted","message":"upstream WebSocket response ended before a terminal event"}`)
		}
	}
	payload, _ := json.Marshal(map[string]any{"type": "error", "status": status, "event_id": writer.turn.eventID, "stream_id": writer.turn.streamID, "error": problem})
	_ = session.writeLocked(payload)
	if closeCode, reason, shouldClose := fatalResponsesWSError(status, code, session.upstream.Closed(), writer.turn.upstreamAttempted.Load()); shouldClose {
		session.closeWithFrameLocked(closeCode, reason)
	}
}

func extractResponsesWSError(body []byte) (json.RawMessage, string) {
	var object map[string]json.RawMessage
	if json.Unmarshal(body, &object) != nil || object == nil {
		return nil, ""
	}
	raw := bytes.TrimSpace(object["error"])
	if len(raw) == 0 || raw[0] != '{' {
		return nil, ""
	}
	var fields struct {
		Code string `json:"code"`
	}
	if json.Unmarshal(raw, &fields) != nil {
		return nil, ""
	}
	return raw, fields.Code
}

func fatalResponsesWSError(status int, code string, upstreamClosed, upstreamAttempted bool) (int, string, bool) {
	if upstreamClosed {
		if code == "" {
			code = "upstream_interrupted"
		}
		return websocket.CloseInternalServerErr, code, true
	}
	switch code {
	case "responses_websocket_unavailable",
		"invalid_access_token",
		"access_token_scope",
		"token_query_forbidden",
		"host_forbidden",
		"api_provider_unavailable",
		"response_affinity_unavailable":
		return websocket.ClosePolicyViolation, code, true
	case "upstream_interrupted",
		"upstream_websocket_closed",
		"upstream_binding_changed",
		"upstream_timeout",
		"upstream_unavailable",
		"upstream_handshake_failed":
		return websocket.CloseInternalServerErr, code, true
	}
	if upstreamAttempted && status >= http.StatusBadRequest {
		if status == http.StatusUnauthorized || status == http.StatusForbidden {
			if code == "" {
				code = "upstream_unauthorized"
			}
			return websocket.ClosePolicyViolation, code, true
		}
		if code == "" {
			code = "upstream_handshake_failed"
		}
		return websocket.CloseInternalServerErr, code, true
	}
	return 0, "", false
}

func responsesWSCancel(streamID, responseID string) []byte {
	event := map[string]string{"type": "response.cancel"}
	if streamID != "" {
		event["stream_id"] = streamID
	}
	if responseID != "" {
		event["response_id"] = responseID
	}
	body, _ := json.Marshal(event)
	return body
}
