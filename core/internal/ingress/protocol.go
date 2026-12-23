package ingress

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/astrlink/convo"
	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/accountauth"
	"github.com/QuantumNous/astrlink/core/internal/autotext"
)

var errProtocolPathNotFound = errors.New("protocol path not found")
var errInvalidMetadata = errors.New("invalid JSON request metadata")
var errMetadataTooLarge = errors.New("request body exceeds the configured size limit")
var errUnsupportedContentEncoding = errors.New("encoded JSON request metadata cannot be inspected safely")

// Response inspection buffers keep a separate bound from configurable request sizes.
const maxResponseInspectionBytes = 8 << 20
const maxModelRunes = 256

type methodNotAllowedError struct {
	allow string
}

func (err methodNotAllowedError) Error() string {
	return "method is not allowed for protocol path"
}

// Request describes the protocol facts needed before routing. It deliberately
// contains no converted DTO: Alpha forwards the original HTTP request body.
type Request struct {
	ThinkingEnabled *bool
	Protocol        contract.ProtocolID
	Model           string
	ReasoningEffort *string
	// ReasoningUpdate is the level the latest configuration_update input
	// item set; nil when the call carries none.
	ReasoningUpdate    *string
	Streaming          bool
	PreviousResponseID string
	ConversationID     string
	InputPreview       string
	// Conversation is the convo view of the replayed history used to link
	// this request to an earlier session. It is derived, never persisted or
	// logged; LastUserText/FirstUserText inside it are raw client text.
	Conversation convo.RequestSummary
	// lastUserText is classifier input only. Never persist, log, or cache it.
	lastUserText string
	// midTurn are the messages the user sent while the turn ran that this
	// call delivers, raw; records carry them only as visibleMidTurnMessages.
	midTurn []string
	// body is the client's body as classify read it, for the plugins to read
	// the turn from. Never persist, log, or forward it.
	body []byte
	// RedirectedModel is the routing model chosen by an enabled model
	// redirect rule. Model keeps the client's original id so records still
	// report what the client asked for.
	RedirectedModel string
	// codexTurn names the Codex turn a Responses request belongs to. Codex's
	// own image and search requests for that turn go to the provider that
	// served it.
	codexTurn codexTurnRef
	// thread is the agent thread the client says sent the request; it
	// links a subagent's conversation to the one that started it.
	thread agentThread
	// clientHost names the orchestrator (T3 Code or Paseo) that launched the
	// inbound client, when headers, instructions, or MCP tools reveal it.
	clientHost contract.ClientHost
	// sentBodyHeaders are the Content-Encoding and Content-Length the client
	// sent with a body ingress decoded on arrival; the record keeps them.
	sentBodyHeaders http.Header
	// context is what the body carried to the model, for the request
	// records; nil for protocols without history. It holds raw client text.
	context *contextObservation
	// claudeCodeUserID reports a Messages body whose metadata.user_id is a
	// Claude Code identifier, the body half of an official Claude Code
	// request. It is read before any rewrite, for identity learning.
	claudeCodeUserID bool
}

// routingModel is the model id used to select services and sent upstream.
func (request Request) routingModel() string {
	if request.RedirectedModel != "" {
		return request.RedirectedModel
	}
	return request.Model
}

type protocolRoute struct {
	method          string
	protocol        contract.ProtocolID
	streaming       bool
	inspectMetadata bool
}

// TODO(instance-proxy): Cover Claude Code direct telemetry through client launch
// configuration or a dedicated proxy ingress. Those requests currently bypass
// this gateway and cannot inherit the selected service proxy here.
var exactProtocolRoutes = map[string]protocolRoute{
	"/v1/responses": {
		method: http.MethodPost, protocol: contract.ProtocolOpenAIResponses, inspectMetadata: true,
	},
	"/v1/responses/compact": {
		method: http.MethodPost, protocol: contract.ProtocolOpenAIResponsesCompact, inspectMetadata: true,
	},
	"/v1/messages": {
		method: http.MethodPost, protocol: contract.ProtocolAnthropicMessages, inspectMetadata: true,
	},
	"/v1/chat/completions": {
		method: http.MethodPost, protocol: contract.ProtocolOpenAIChat, inspectMetadata: true,
	},
	"/v1/completions": {
		method: http.MethodPost, protocol: contract.ProtocolOpenAICompletions, inspectMetadata: true,
	},
	"/v1/models": {
		method: http.MethodGet, protocol: contract.ProtocolOpenAIModels,
	},
	"/v1/embeddings": {
		method: http.MethodPost, protocol: contract.ProtocolOpenAIEmbeddings, inspectMetadata: true,
	},
	"/v1/rerank": {
		method: http.MethodPost, protocol: contract.ProtocolRerank, inspectMetadata: true,
	},
	// Codex calls these itself for its image and web search tools. The
	// built-in tools answer them, or the provider that served the turn.
	"/v1/images/generations": {
		method: http.MethodPost, protocol: contract.ProtocolOpenAIImages, inspectMetadata: true,
	},
	"/v1/images/edits": {
		method: http.MethodPost, protocol: contract.ProtocolOpenAIImages, inspectMetadata: true,
	},
	"/v1/alpha/search": {
		method: http.MethodPost, protocol: contract.ProtocolOpenAISearch, inspectMetadata: true,
	},
	"/v1beta/models": {
		method: http.MethodGet, protocol: contract.ProtocolGoogleModels,
	},
}

// classifyFromPath identifies the protocol from the URL alone. It is used to
// record local boundary failures (auth, media type) without reading the body.
func classifyFromPath(request *http.Request) (Request, bool) {
	if request == nil || request.URL == nil {
		return Request{}, false
	}
	route, model, ok := matchProtocolRoute(request.URL.Path)
	if !ok {
		return Request{}, false
	}
	return Request{
		Protocol:  route.protocol,
		Model:     model,
		Streaming: route.streaming,
	}, true
}

func classify(request *http.Request, maxBodyBytes int64) (Request, error) {
	route, model, ok := matchProtocolRoute(request.URL.Path)
	if !ok {
		return Request{}, errProtocolPathNotFound
	}
	if request.Method != route.method {
		return Request{}, methodNotAllowedError{allow: route.method}
	}

	result := Request{
		Protocol:  route.protocol,
		Model:     model,
		Streaming: route.streaming,
	}
	if !route.inspectMetadata {
		raw, err := inspectConversationBestEffort(&result, request, maxBodyBytes)
		if err != nil {
			return Request{}, err
		}
		if result.Conversation.Protocol != "" {
			result.body = raw
		}
		attachAutoClassifyText(&result, request, raw, maxBodyBytes)
		return validateClassifiedRequest(result)
	}

	metadata, err := inspectJSONMetadata(request, route.protocol, maxBodyBytes)
	if err != nil {
		return Request{}, err
	}
	switch result.Protocol {
	case contract.ProtocolOpenAIResponsesCompact, contract.ProtocolOpenAIEmbeddings,
		contract.ProtocolGoogleEmbeddings, contract.ProtocolRerank:
	default:
		result.Streaming = metadata.Stream
	}
	if result.Model == "" {
		result.Model = metadata.Model
	}
	result.ReasoningEffort = metadata.ReasoningEffort
	result.ReasoningUpdate = metadata.ReasoningUpdate
	result.ThinkingEnabled = metadata.ThinkingEnabled
	result.PreviousResponseID = metadata.PreviousResponseID
	result.ConversationID = metadata.ConversationID
	result.InputPreview = metadata.InputPreview
	result.Conversation = metadata.Conversation
	result.body = metadata.raw
	if result.Protocol == contract.ProtocolAnthropicMessages {
		result.midTurn = claudeMidTurnMessages(metadata.fields)
	}
	if result.Protocol == contract.ProtocolOpenAIResponses {
		result.codexTurn = metadata.codexTurn.or(codexTurnFromHeader(request.Header))
	}
	// Read the caller's identity before subscription forwarding scopes it
	// to an upstream account.
	result.clientHost = detectClientHost(request.Header, result.Protocol, metadata.fields)
	attachAgentThread(&result, request.Header, metadata.fields)
	if result.Protocol == contract.ProtocolAnthropicMessages {
		userID := ojson.GetBytes(metadata.fields["metadata"], "user_id")
		result.claudeCodeUserID = userID.Type == ojson.String && accountauth.ClaudeUserIDRecognized(userID.Str)
	}
	attachAutoClassifyText(&result, request, metadata.raw, maxBodyBytes)
	result.context = observeRequestContext(result.Protocol, metadata.raw)
	return validateClassifiedRequest(result)
}

// attachAgentThread reads the client's thread identity. A thread id names
// the conversation with authority: a fork or subagent can retain its
// parent's cache key and history, so it outranks the cursors in the body.
func attachAgentThread(result *Request, header http.Header, fields map[string]json.RawMessage) {
	if _, ok := convoProtocol(result.Protocol); !ok || fields == nil {
		return
	}
	result.thread = readAgentThread(header, result.Protocol, detectClientType(header), result.clientHost, fields, result.Conversation)
	if result.thread.cursor != "" {
		result.Conversation.SessionCursor = result.thread.cursor
		result.ConversationID = result.thread.cursor
	}
	result.Conversation.SideCall = result.thread.helper
}

func validateClassifiedRequest(request Request) (Request, error) {
	if utf8.RuneCountInString(request.Model) > maxModelRunes {
		return Request{}, errInvalidMetadata
	}
	return request, nil
}

func matchProtocolRoute(path string) (protocolRoute, string, bool) {
	if route, ok := exactProtocolRoutes[path]; ok {
		return route, "", true
	}

	call, ok := contract.ParseGeminiCall(path)
	if !ok {
		return protocolRoute{}, "", false
	}
	return protocolRoute{
		method:          http.MethodPost,
		protocol:        call.Protocol,
		streaming:       call.Streaming,
		inspectMetadata: call.Protocol == contract.ProtocolGoogleEmbeddings,
	}, call.Model, true
}

type requestMetadata struct {
	ThinkingEnabled    *bool
	Model              string
	ReasoningEffort    *string
	ReasoningUpdate    *string
	Stream             bool
	PreviousResponseID string
	ConversationID     string
	InputPreview       string
	Conversation       convo.RequestSummary
	codexTurn          codexTurnRef
	raw                []byte
	// fields is the decoded top level of raw.
	fields map[string]json.RawMessage
}

// inspectConversationBestEffort summarises the replayed history of protocols
// whose bodies AstrLink otherwise treats as opaque (Gemini: model and
// streaming come from the path). Malformed bodies, and bodies in a coding
// decodeRequestBody does not know, are forwarded untouched and simply do not
// link; the configured size limit still applies.
// The buffered bytes are returned so the auto classifier can reuse them.
func inspectConversationBestEffort(result *Request, request *http.Request, maxBodyBytes int64) ([]byte, error) {
	convoProto, ok := convoProtocol(result.Protocol)
	if !ok {
		return nil, nil
	}
	raw, err := readAndReplayRequestBody(request, maxBodyBytes)
	if errors.Is(err, errMetadataTooLarge) {
		return nil, err
	}
	encoding := strings.ToLower(strings.TrimSpace(request.Header.Get("Content-Encoding")))
	if err != nil || len(raw) == 0 || (encoding != "" && encoding != "identity") {
		return nil, nil
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return raw, nil
	}
	if result.Protocol == contract.ProtocolGoogleGenerateContent && result.Streaming {
		// This body can be forwarded once, without a GetBody factory.
		if replay, ok := request.Body.(*replayReadCloser); ok {
			replay.geminiValidated = geminiToolConfigValidated(ojson.ParseBytes(fields["toolConfig"])) || geminiToolConfigValidated(ojson.ParseBytes(fields["tool_config"]))
		}
	}
	result.ReasoningEffort = extractReasoningEffort(result.Protocol, fields)
	result.ReasoningUpdate = extractReasoningUpdate(result.Protocol, fields)
	summary, err := conversationPolicyFor(detectClientType(request.Header)).InspectFields(convoProto, fields)
	if err != nil {
		return raw, nil
	}
	result.Conversation = summary
	result.ConversationID = conversationCursor(summary, "")
	result.InputPreview = sanitizePreview(summary.LastUserText)
	attachAgentThread(result, request.Header, fields)
	return raw, nil
}

func attachAutoClassifyText(result *Request, request *http.Request, raw []byte, maxBodyBytes int64) {
	if result.Model != contract.AstrLinkAutoModelID {
		return
	}
	if len(raw) == 0 {
		buffered, err := bufferRequestBody(request, maxBodyBytes)
		if err != nil {
			return
		}
		raw = buffered
	}
	result.lastUserText = autotext.ExtractLastUserText(result.Protocol, raw)
}

func bufferRequestBody(request *http.Request, maxBodyBytes int64) ([]byte, error) {
	if request.Body == nil || request.Body == http.NoBody {
		return nil, nil
	}
	encoding := strings.ToLower(strings.TrimSpace(request.Header.Get("Content-Encoding")))
	if encoding != "" && encoding != "identity" {
		return nil, errUnsupportedContentEncoding
	}
	return readAndReplayRequestBody(request, maxBodyBytes)
}

func readRequestBody(reader io.Reader, maxBodyBytes int64) ([]byte, error) {
	if maxBodyBytes > 0 {
		reader = io.LimitReader(reader, maxBodyBytes+1)
	}
	body, err := io.ReadAll(reader)
	if maxBodyBytes > 0 && int64(len(body)) > maxBodyBytes {
		return body, errMetadataTooLarge
	}
	return body, err
}

func readAndReplayRequestBody(request *http.Request, maxBodyBytes int64) ([]byte, error) {
	if request.Body == nil || request.Body == http.NoBody {
		return nil, nil
	}
	original := request.Body
	body, err := readRequestBody(original, maxBodyBytes)
	request.Body = &replayReadCloser{
		reader: io.MultiReader(bytes.NewReader(body), original),
		closer: original,
	}
	return body, err
}

// inspectJSONMetadata observes routing fields without changing bytes that are
// forwarded. Malformed JSON is rejected locally because planning cannot safely
// infer its streaming/model requirements; JSON in a coding decodeRequestBody
// does not know is likewise rejected, and identity is a no-op.
func inspectJSONMetadata(request *http.Request, protocol contract.ProtocolID, maxBodyBytes int64) (requestMetadata, error) {
	raw, err := bufferRequestBody(request, maxBodyBytes)
	if err != nil {
		return requestMetadata{}, err
	}
	if len(raw) == 0 {
		return requestMetadata{}, nil
	}
	var fields map[string]json.RawMessage
	// The full body is already buffered. Unmarshal validates exactly one
	// document without a Decoder allocating another full-size input buffer.
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return requestMetadata{}, errInvalidMetadata
	}
	if raw, err = consumeACPBody(request, raw, fields); err != nil {
		return requestMetadata{}, err
	}
	var metadata requestMetadata
	if rawModel, ok := fields["model"]; ok {
		trimmed := bytes.TrimSpace(rawModel)
		if len(trimmed) == 0 || trimmed[0] != '"' || json.Unmarshal(trimmed, &metadata.Model) != nil {
			return requestMetadata{}, errInvalidMetadata
		}
	}
	if rawStream, ok := fields["stream"]; ok {
		switch string(bytes.TrimSpace(rawStream)) {
		case "true":
			metadata.Stream = true
		case "false":
		default:
			return requestMetadata{}, errInvalidMetadata
		}
	}
	metadata.ReasoningEffort = extractReasoningEffort(protocol, fields)
	metadata.ReasoningUpdate = extractReasoningUpdate(protocol, fields)
	if raw, ok := fields["enable_thinking"]; ok {
		var enabled bool
		if json.Unmarshal(raw, &enabled) == nil {
			metadata.ThinkingEnabled = &enabled
		}
	}
	metadata.PreviousResponseID = extractProtocolCursor(fields, "previous_response_id")
	if protocol == contract.ProtocolOpenAIResponses {
		metadata.codexTurn = codexTurnFromClientMetadata(fields["client_metadata"])
	}
	if convoProto, ok := convoProtocol(protocol); ok {
		// The summary walks the history once; conversation cursors and the
		// preview both come from it so the two never disagree.
		summary, err := conversationPolicyFor(detectClientType(request.Header)).InspectFields(convoProto, fields)
		if err == nil {
			metadata.Conversation = summary
			metadata.ConversationID = conversationCursor(summary, metadata.PreviousResponseID)
			metadata.InputPreview = sanitizePreview(summary.LastUserText)
		}
	}
	if text := builtinToolPreview(protocol, fields); text != "" {
		metadata.InputPreview = sanitizePreview(text)
	}
	// This validated JSON body is replayable already. Reuse classification's
	// bytes instead of buffering them again when preparing retry attempts.
	// Best-effort inspection of opaque protocols keeps its original semantics.
	request.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(raw)), nil
	}
	metadata.raw = raw
	metadata.fields = fields
	return metadata, nil
}

// conversationCursor picks the first explicit cursor that is not the official
// previous_response_id chain. It feeds the legacy previous_response_id record
// column, which stores whichever inbound cursor named the conversation.
func conversationCursor(summary convo.RequestSummary, previousResponseID string) string {
	for _, cursor := range summary.ExplicitCursors {
		if cursor == previousResponseID {
			continue
		}
		return clampCursor(cursor)
	}
	return ""
}

type replayReadCloser struct {
	geminiValidated bool
	mu              sync.Mutex
	reader          io.Reader
	closer          io.Closer
	closeOnce       sync.Once
	closeErr        error
}

func (body *replayReadCloser) Read(buffer []byte) (int, error) {
	body.mu.Lock()
	reader := body.reader
	body.mu.Unlock()
	if reader == nil {
		return 0, http.ErrBodyReadAfterClose
	}
	return reader.Read(buffer)
}

func (body *replayReadCloser) Close() error {
	body.closeOnce.Do(func() {
		body.mu.Lock()
		body.reader = nil
		closer := body.closer
		body.mu.Unlock()
		body.closeErr = closer.Close()
	})
	return body.closeErr
}
