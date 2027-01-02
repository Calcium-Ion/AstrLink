package ingress

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/astrlink/convo"
	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/transport"
)

// usageScanner is a passive observer of client-facing response bytes. It never
// modifies the stream and never fails the response; overflow disables capture.
type usageScanner struct {
	// firstOutputAt is when the first generated content of any kind arrived;
	// firstAnswerAt is when the first non-reasoning content did. Both are
	// zero until seen and only ever set once per attempt.
	firstOutputAt    time.Time
	firstAnswerAt    time.Time
	complete         bool
	protocol         contract.ProtocolID
	streaming        bool
	disabled         bool
	buffer           bytes.Buffer
	carry            []byte
	usage            *contract.Usage
	contentEncoding  string
	encodingCaptured bool
	// Anthropic accumulates across message_start / message_delta events.
	anthropicInput        *int
	anthropicOutput       int
	anthropicCacheRead    *int
	anthropicCacheWrite   *int
	anthropicCacheWrite1h *int
	anthropicSeen         bool
	outputID              string
	// failure is the data of the first error event of a stream that did not
	// finish with a response after it.
	failure []byte
	// events counts the stream events seen; finished is set once the
	// protocol's terminal event arrived. A stream with events that ends
	// without one was cut off, even when the connection closed cleanly.
	events    int
	finished  bool
	cancelled bool
	// observer collects session cursors from the same decoded events the
	// usage parser sees, so the response is parsed exactly once. nil for
	// protocols without conversation history.
	observer *convo.ResponseObserver
	// observerFed guards the non-streaming path: Usage re-parses the buffered
	// body on every call but the observer must see it only once.
	observerFed bool
	// markers reads the marker lines of the reply's visible text for the
	// plugins; nil when none binds sessions by marker.
	markers *replyMarkers
	// output is what the response produces; outputChanged is set when the
	// stream moved it on and cleared once it was stored.
	output        contract.OutputActivity
	outputChanged bool
	// spawns, when set, collects the subagent tool calls of the response;
	// see watchSpawns.
	spawns *spawnCalls
}

func newUsageScanner(protocol contract.ProtocolID, streaming bool) *usageScanner {
	scanner := &usageScanner{protocol: protocol, streaming: streaming}
	if convoProto, ok := convoProtocol(protocol); ok {
		scanner.observer = conversationPolicy.NewResponseObserver(convoProto, streaming)
	}
	return scanner
}

// reset clears attempt-local parsing state without changing the scanner's
// address. The client response writer is installed once per ingress request
// and retains this pointer across upstream retries.
func (scanner *usageScanner) reset(protocol contract.ProtocolID, streaming bool) {
	if scanner == nil {
		return
	}
	markers := scanner.markers
	watching, deepSeek := scanner.spawns != nil, scanner.spawns != nil && scanner.spawns.deepSeek
	*scanner = *newUsageScanner(protocol, streaming)
	if markers != nil {
		scanner.watchMarkers(markers.newScanner)
	}
	if watching {
		scanner.watchSpawns(deepSeek)
	}
}

// watchSpawns makes the scanner collect the subagent tool calls the response
// makes for Lody, Paseo, T3 Code and optionally DeepSeek Harness.
func (scanner *usageScanner) watchSpawns(deepSeek bool) {
	if scanner == nil {
		return
	}
	switch scanner.protocol {
	case contract.ProtocolOpenAIChat, contract.ProtocolOpenAIResponses, contract.ProtocolAnthropicMessages, contract.ProtocolGoogleGenerateContent:
		scanner.spawns = &spawnCalls{protocol: scanner.protocol, deepSeek: deepSeek}
	}
}

// spawnPrompts returns the prompts of the subagent tool calls seen so far.
func (scanner *usageScanner) spawnPrompts() []string {
	if scanner == nil || scanner.spawns == nil {
		return nil
	}
	scanner.Usage()
	return scanner.spawns.prompts()
}

// conversation returns what the response contributed to session identity.
// It flushes the parser first so a non-streaming body observed only through
// the buffer is accounted for.
func (scanner *usageScanner) conversation() convo.ResponseSummary {
	if scanner == nil || scanner.observer == nil {
		return convo.ResponseSummary{}
	}
	scanner.Usage()
	return scanner.observer.Summary()
}

func (scanner *usageScanner) setContentEncoding(encoding string) {
	if scanner == nil {
		return
	}
	scanner.encodingCaptured = true
	scanner.contentEncoding = strings.ToLower(strings.TrimSpace(encoding))
}

func (scanner *usageScanner) wrap(inner http.ResponseWriter) http.ResponseWriter {
	if scanner == nil {
		return inner
	}
	return &usageScanningWriter{ResponseWriter: inner, scanner: scanner}
}

func (scanner *usageScanner) OutputID() string {
	if scanner == nil {
		return ""
	}
	return scanner.outputID
}

func (scanner *usageScanner) noteOutputID(raw json.RawMessage) {
	if scanner == nil || scanner.outputID != "" || len(raw) == 0 || string(raw) == "null" {
		return
	}
	var id string
	if json.Unmarshal(raw, &id) != nil {
		return
	}
	scanner.outputID = clampCursor(id)
}

// cutOff reports a stream of a protocol with a terminal event that delivered
// events but ended without that event.
func (scanner *usageScanner) cutOff() bool {
	if scanner == nil || scanner.disabled || !scanner.streaming || scanner.events == 0 || scanner.finished {
		return false
	}
	switch scanner.protocol {
	case contract.ProtocolOpenAIResponses, contract.ProtocolAnthropicMessages:
		return true
	}
	return false
}

func (scanner *usageScanner) Usage() *contract.Usage {
	if scanner == nil || scanner.disabled {
		return nil
	}
	if !scanner.streaming {
		body, ok := scanner.decodeNonStreamingBody(scanner.buffer.Bytes())
		if !ok {
			return nil
		}
		scanner.parseNonStreaming(body)
	} else if len(scanner.carry) > 0 {
		scanner.observeSSELine(scanner.carry)
		scanner.carry = nil
	}
	if scanner.protocol == contract.ProtocolAnthropicMessages && scanner.anthropicSeen {
		scanner.usage = normalizeAnthropicUsage(
			scanner.anthropicInput,
			&scanner.anthropicOutput,
			scanner.anthropicCacheRead,
			scanner.anthropicCacheWrite,
		)
	}
	if scanner.usage != nil && scanner.protocol == contract.ProtocolAnthropicMessages {
		scanner.usage.CacheWrite1hTokens = scanner.anthropicCacheWrite1h
	}
	return scanner.usage
}

// liveUsage is a copy of the usage a stream has reported so far, read without
// flushing the unfinished line that Usage would parse; nil before any usage
// event and for a buffered body.
func (scanner *usageScanner) liveUsage() *contract.Usage {
	if scanner == nil || scanner.disabled || !scanner.streaming {
		return nil
	}
	var usage *contract.Usage
	if scanner.protocol == contract.ProtocolAnthropicMessages && scanner.anthropicSeen {
		output := scanner.anthropicOutput
		usage = normalizeAnthropicUsage(scanner.anthropicInput, &output, scanner.anthropicCacheRead, scanner.anthropicCacheWrite)
		if usage != nil {
			usage.CacheWrite1hTokens = scanner.anthropicCacheWrite1h
		}
	} else if scanner.usage != nil {
		copy := *scanner.usage
		usage = &copy
	}
	if usage != nil {
		usage.BillingIncomplete = !scanner.complete
	}
	return usage
}

func (scanner *usageScanner) decodeNonStreamingBody(body []byte) ([]byte, bool) {
	decoded, err := transport.DecodeBody(body, scanner.contentEncoding, maxResponseInspectionBytes)
	return decoded, err == nil
}

func (scanner *usageScanner) observe(chunk []byte) {
	if scanner == nil || scanner.disabled {
		return
	}
	if scanner.streaming {
		scanner.observeStreaming(chunk)
		return
	}
	if scanner.buffer.Len()+len(chunk) > maxResponseInspectionBytes {
		scanner.disabled = true
		scanner.buffer.Reset()
		return
	}
	_, _ = scanner.buffer.Write(chunk)
}

func (scanner *usageScanner) observeStreaming(chunk []byte) {
	scanner.carry = append(scanner.carry, chunk...)
	if len(scanner.carry) > maxResponseInspectionBytes {
		scanner.disabled = true
		scanner.carry = nil
		return
	}
	consumed := 0
	for {
		newline := bytes.IndexByte(scanner.carry[consumed:], '\n')
		if newline < 0 {
			// Compact an unfinished line once per chunk, rather than copying the
			// remaining batch after every SSE line.
			scanner.carry = scanner.carry[:copy(scanner.carry, scanner.carry[consumed:])]
			return
		}
		newline += consumed
		line := scanner.carry[consumed:newline]
		consumed = newline + 1
		scanner.observeSSELine(line)
		if scanner.disabled {
			scanner.carry = nil
			return
		}
	}
}

func (scanner *usageScanner) observeSSELine(line []byte) {
	if !bytes.HasPrefix(line, []byte("data:")) {
		return
	}
	payload := line[len("data:"):]
	if len(payload) > 0 && payload[0] == ' ' {
		payload = payload[1:]
	}
	if len(payload) == 0 || string(payload) == "[DONE]" {
		return
	}
	scanner.parseEventJSON(payload)
}

func (scanner *usageScanner) parseNonStreaming(body []byte) {
	if len(body) == 0 {
		return
	}
	if output := outputFromBody(scanner.protocol, body); output != nil {
		scanner.output = *output
	}
	scanner.parseEventJSON(body)
	scanner.complete = scanner.usage != nil
}

func (scanner *usageScanner) parseEventJSON(payload []byte) {
	var document map[string]json.RawMessage
	if err := json.Unmarshal(payload, &document); err != nil || document == nil {
		return
	}
	if scanner.streaming && scanner.firstAnswerAt.IsZero() {
		// One clock reading per event keeps the answer time at or after the
		// first-token time when the same event sets both.
		if kind := classifyStreamOutput(scanner.protocol, payload); kind != streamOutputNone {
			now := time.Now()
			if scanner.firstOutputAt.IsZero() {
				scanner.firstOutputAt = now
			}
			if kind == streamOutputAnswer {
				scanner.firstAnswerAt = now
			}
		}
	}
	if scanner.streaming {
		scanner.noteStreamPart(classifyStreamPart(scanner.protocol, payload))
		var eventType string
		_ = json.Unmarshal(document["type"], &eventType)
		scanner.events++
		switch streamEventOutcome(scanner.protocol, eventType) {
		case streamOutcomeError, streamOutcomeFailed:
			if scanner.failure == nil && len(payload) <= contract.MaxUpstreamErrorBodyBytes {
				scanner.failure = bytes.Clone(payload)
			}
		case streamOutcomeCancelled:
			scanner.failure = nil
			scanner.finished = true
			scanner.cancelled = true
		case streamOutcomeFinished:
			scanner.failure = nil
			scanner.finished = true
			scanner.cancelled = false
		}
	}
	if scanner.observer != nil && (scanner.streaming || !scanner.observerFed) {
		scanner.observer.ObserveEvent(document)
		if scanner.markers != nil {
			scanner.markers.observe(document)
		}
		scanner.observerFed = true
	}
	scanner.spawns.observe(payload, scanner.streaming)
	switch scanner.protocol {
	case contract.ProtocolOpenAIResponses, contract.ProtocolOpenAIResponsesCompact:
		scanner.parseOpenAIResponses(document)
	case contract.ProtocolOpenAIChat, contract.ProtocolOpenAICompletions:
		scanner.parseOpenAIChat(document)
	case contract.ProtocolAnthropicMessages:
		scanner.parseAnthropic(document)
	case contract.ProtocolGoogleGenerateContent:
		scanner.parseGemini(document)
	case contract.ProtocolOpenAIEmbeddings, contract.ProtocolRerank:
		scanner.parseInputOnlyUsage(document)
	}
}

// parseInputOnlyUsage reads embeddings and rerank usage. Neither generates
// output: OpenAI embeddings omit completion_tokens and Jina-style rerank
// reports only total_tokens.
func (scanner *usageScanner) parseInputOnlyUsage(document map[string]json.RawMessage) {
	var payload struct {
		PromptTokens     *int `json:"prompt_tokens"`
		CompletionTokens *int `json:"completion_tokens"`
		TotalTokens      *int `json:"total_tokens"`
	}
	if json.Unmarshal(document["usage"], &payload) != nil {
		return
	}
	output := 0
	if payload.CompletionTokens != nil && *payload.CompletionTokens > 0 {
		output = *payload.CompletionTokens
	}
	input := payload.PromptTokens
	if input == nil && payload.TotalTokens != nil {
		remaining := *payload.TotalTokens - output
		input = &remaining
	}
	if input == nil || *input < 0 {
		return
	}
	total := *input + output
	if payload.TotalTokens != nil {
		total = *payload.TotalTokens
	}
	scanner.usage = normalizeOpenAIStyleUsage(*input, output, total, nil)
	scanner.complete = true
}

func (scanner *usageScanner) parseOpenAIResponses(document map[string]json.RawMessage) {
	if scanner.streaming {
		var eventType string
		if raw, ok := document["type"]; ok {
			_ = json.Unmarshal(raw, &eventType)
		}
		// Every terminal response carries the usage the provider bills, an
		// incomplete one (max_output_tokens, content filter), a failed one,
		// and a cancelled one included.
		if eventType != "" && eventType != "response.completed" && eventType != "response.done" &&
			eventType != "response.incomplete" && eventType != "response.failed" && eventType != "response.cancelled" {
			return
		}
		if rawResponse, ok := document["response"]; ok {
			var response map[string]json.RawMessage
			if json.Unmarshal(rawResponse, &response) == nil {
				scanner.noteOutputID(response["id"])
				if usage := decodeOpenAIResponsesUsage(response["usage"]); usage != nil {
					scanner.complete = eventType != "response.failed" && eventType != "response.cancelled"
					scanner.usage = usage
				}
				return
			}
		}
	}
	scanner.noteOutputID(document["id"])
	if usage := decodeOpenAIResponsesUsage(document["usage"]); usage != nil {
		scanner.usage = usage
	}
}

func decodeOpenAIResponsesUsage(raw json.RawMessage) *contract.Usage {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var payload struct {
		InputTokens         *int            `json:"input_tokens"`
		OutputTokens        *int            `json:"output_tokens"`
		TotalTokens         *int            `json:"total_tokens"`
		CachedInputTokens   *int            `json:"cached_input_tokens"`
		InputTokensDetails  json.RawMessage `json:"input_tokens_details"`
		OutputTokensDetails json.RawMessage `json:"output_tokens_details"`
	}
	if json.Unmarshal(raw, &payload) != nil {
		return nil
	}
	if payload.InputTokens == nil || payload.OutputTokens == nil || payload.TotalTokens == nil {
		return nil
	}
	cacheRead := cachedTokensFromDetails(payload.InputTokensDetails)
	if cacheRead == nil {
		cacheRead = payload.CachedInputTokens
	}
	usage := normalizeOpenAIStyleUsage(
		*payload.InputTokens,
		*payload.OutputTokens,
		*payload.TotalTokens,
		cacheRead,
	)
	usage.CacheWriteTokens, usage.CacheWrite12hTokens = cacheWritesFromDetails(payload.InputTokensDetails)
	usage.InputAudioTokens = audioTokensFromDetails(payload.InputTokensDetails)
	usage.OutputAudioTokens = audioTokensFromDetails(payload.OutputTokensDetails)
	return usage
}

func (scanner *usageScanner) parseOpenAIChat(document map[string]json.RawMessage) {
	scanner.noteOutputID(document["id"])
	raw, ok := document["usage"]
	if !ok || len(raw) == 0 || string(raw) == "null" {
		return
	}
	var payload struct {
		PromptTokens            *int            `json:"prompt_tokens"`
		CompletionTokens        *int            `json:"completion_tokens"`
		TotalTokens             *int            `json:"total_tokens"`
		PromptTokensDetails     json.RawMessage `json:"prompt_tokens_details"`
		CompletionTokensDetails json.RawMessage `json:"completion_tokens_details"`
	}
	if json.Unmarshal(raw, &payload) != nil {
		return
	}
	if payload.PromptTokens == nil || payload.CompletionTokens == nil || payload.TotalTokens == nil {
		return
	}
	scanner.usage = normalizeOpenAIStyleUsage(
		*payload.PromptTokens,
		*payload.CompletionTokens,
		*payload.TotalTokens,
		cachedTokensFromDetails(payload.PromptTokensDetails),
	)
	scanner.usage.CacheWriteTokens, scanner.usage.CacheWrite12hTokens = cacheWritesFromDetails(payload.PromptTokensDetails)
	scanner.usage.InputAudioTokens = audioTokensFromDetails(payload.PromptTokensDetails)
	scanner.usage.OutputAudioTokens = audioTokensFromDetails(payload.CompletionTokensDetails)
	scanner.complete = true
}

func (scanner *usageScanner) parseAnthropic(document map[string]json.RawMessage) {
	var eventType string
	if raw, ok := document["type"]; ok {
		_ = json.Unmarshal(raw, &eventType)
	}
	switch eventType {
	case "message_stop":
		scanner.complete = true
	case "message_start":
		var message struct {
			ID    string                `json:"id"`
			Usage anthropicUsagePayload `json:"usage"`
		}
		if raw, ok := document["message"]; ok {
			if json.Unmarshal(raw, &message) == nil {
				if message.ID != "" {
					scanner.outputID = clampCursor(message.ID)
				}
				scanner.applyAnthropicUsage(message.Usage, false)
			}
		}
	case "message_delta":
		var delta struct {
			StopReason *string `json:"stop_reason"`
		}
		if json.Unmarshal(document["delta"], &delta) == nil && delta.StopReason != nil {
			scanner.complete = true
		}
		if raw, ok := document["usage"]; ok {
			var usage anthropicUsagePayload
			if json.Unmarshal(raw, &usage) == nil {
				scanner.applyAnthropicUsage(usage, true)
			}
		}
	default:
		if !scanner.streaming {
			var usage anthropicUsagePayload
			if raw, ok := document["usage"]; ok && json.Unmarshal(raw, &usage) == nil {
				if usage.InputTokens != nil && usage.OutputTokens != nil {
					if usage.CacheCreation != nil {
						scanner.anthropicCacheWrite1h = usage.CacheCreation.OneHour
					}
					scanner.usage = normalizeAnthropicUsage(
						usage.InputTokens,
						usage.OutputTokens,
						usage.CacheReadInputTokens,
						usage.CacheCreationInputTokens,
					)
				}
			}
		}
	}
}

type anthropicUsagePayload struct {
	InputTokens              *int `json:"input_tokens"`
	OutputTokens             *int `json:"output_tokens"`
	CacheReadInputTokens     *int `json:"cache_read_input_tokens"`
	CacheCreationInputTokens *int `json:"cache_creation_input_tokens"`
	CacheCreation            *struct {
		OneHour *int `json:"ephemeral_1h_input_tokens"`
	} `json:"cache_creation"`
}

func (scanner *usageScanner) applyAnthropicUsage(usage anthropicUsagePayload, accumulateOutput bool) {
	if usage.CacheCreation != nil {
		scanner.anthropicCacheWrite1h = usage.CacheCreation.OneHour
	}
	if usage.InputTokens != nil {
		scanner.anthropicInput = usage.InputTokens
		scanner.anthropicSeen = true
	}
	if usage.CacheReadInputTokens != nil {
		scanner.anthropicCacheRead = usage.CacheReadInputTokens
		scanner.anthropicSeen = true
	}
	if usage.CacheCreationInputTokens != nil {
		scanner.anthropicCacheWrite = usage.CacheCreationInputTokens
		scanner.anthropicSeen = true
	}
	if usage.OutputTokens != nil {
		if accumulateOutput {
			scanner.anthropicOutput = max(scanner.anthropicOutput, *usage.OutputTokens)
		} else {
			scanner.anthropicOutput = *usage.OutputTokens
		}
		scanner.anthropicSeen = true
	}
}

func (scanner *usageScanner) parseGemini(document map[string]json.RawMessage) {
	scanner.noteOutputID(document["responseId"])
	var candidates []struct {
		FinishReason string `json:"finishReason"`
	}
	if json.Unmarshal(document["candidates"], &candidates) == nil {
		for _, c := range candidates {
			if c.FinishReason != "" {
				scanner.complete = true
			}
		}
	}
	raw, ok := document["usageMetadata"]
	if !ok || len(raw) == 0 || string(raw) == "null" {
		return
	}
	var payload struct {
		PromptTokenCount        *int            `json:"promptTokenCount"`
		CandidatesTokenCount    *int            `json:"candidatesTokenCount"`
		TotalTokenCount         *int            `json:"totalTokenCount"`
		CachedContentTokenCount int             `json:"cachedContentTokenCount"`
		ThoughtsTokenCount      int             `json:"thoughtsTokenCount"`
		PromptTokensDetails     json.RawMessage `json:"promptTokensDetails"`
		CandidatesTokensDetails json.RawMessage `json:"candidatesTokensDetails"`
	}
	if json.Unmarshal(raw, &payload) != nil {
		return
	}
	if payload.PromptTokenCount == nil || payload.CandidatesTokenCount == nil || payload.TotalTokenCount == nil {
		return
	}
	// Gemini's ProtoJSON can omit a zero cachedContentTokenCount. Keep the
	// zero explicit so the prompt still counts toward the cache hit rate.
	scanner.usage = normalizeOpenAIStyleUsage(
		*payload.PromptTokenCount,
		*payload.CandidatesTokenCount+payload.ThoughtsTokenCount,
		*payload.TotalTokenCount,
		&payload.CachedContentTokenCount,
	)
	scanner.usage.InputAudioTokens = geminiAudioTokens(payload.PromptTokensDetails, *payload.PromptTokenCount)
	scanner.usage.OutputAudioTokens = geminiAudioTokens(payload.CandidatesTokensDetails, *payload.CandidatesTokenCount)
}

// An absent modality breakdown is unknown, not zero. Only a complete breakdown
// (or a zero total) lets us distinguish text-only usage from unreported audio.
func geminiAudioTokens(raw json.RawMessage, total int) *int {
	var details []struct {
		Modality   string `json:"modality"`
		TokenCount *int   `json:"tokenCount"`
	}
	if len(raw) != 0 && json.Unmarshal(raw, &details) != nil {
		return nil
	}
	remaining, audio := total, 0
	for _, detail := range details {
		if detail.TokenCount == nil || *detail.TokenCount < 0 || *detail.TokenCount > remaining {
			return nil
		}
		switch detail.Modality {
		case "AUDIO":
			audio += *detail.TokenCount
		case "TEXT", "IMAGE", "VIDEO":
		default:
			return nil
		}
		remaining -= *detail.TokenCount
	}
	if remaining != 0 {
		return nil
	}
	return &audio
}

// normalizeOpenAIStyleUsage keeps provider input as-is (already includes cache
// hits and multimodal tokens) and attaches optional cache_read.
func normalizeOpenAIStyleUsage(input, output, total int, cacheRead *int) *contract.Usage {
	usage := &contract.Usage{
		InputTokens:  input,
		OutputTokens: output,
		TotalTokens:  total,
	}
	if cacheRead != nil {
		value := *cacheRead
		usage.CacheReadTokens = &value
	}
	return usage
}

// normalizeAnthropicUsage converts Anthropic's disjoint input partition into
// OpenAI-style input_tokens that include cache read and cache creation.
func normalizeAnthropicUsage(rawInput, rawOutput, cacheRead, cacheWrite *int) *contract.Usage {
	if rawInput == nil || rawOutput == nil {
		return nil
	}
	input := *rawInput
	read := 0
	write := 0
	if cacheRead != nil {
		read = *cacheRead
		input += read
	}
	if cacheWrite != nil {
		write = *cacheWrite
		input += write
	}
	usage := &contract.Usage{
		InputTokens:  input,
		OutputTokens: *rawOutput,
		TotalTokens:  input + *rawOutput,
	}
	if cacheRead != nil {
		value := read
		usage.CacheReadTokens = &value
	}
	if cacheWrite != nil {
		value := write
		usage.CacheWriteTokens = &value
	}
	return usage
}

func cachedTokensFromDetails(raw json.RawMessage) *int {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var details struct {
		CachedTokens *int `json:"cached_tokens"`
	}
	if json.Unmarshal(raw, &details) != nil || details.CachedTokens == nil {
		return nil
	}
	value := *details.CachedTokens
	return &value
}

type usageScanningWriter struct {
	http.ResponseWriter
	scanner *usageScanner
}

func (writer *usageScanningWriter) WriteHeader(status int) {
	writer.captureEncoding()
	writer.ResponseWriter.WriteHeader(status)
}

func (writer *usageScanningWriter) Write(chunk []byte) (int, error) {
	writer.captureEncoding()
	writer.scanner.observe(chunk)
	return writer.ResponseWriter.Write(chunk)
}

func (writer *usageScanningWriter) captureEncoding() {
	if writer.scanner == nil || writer.scanner.encodingCaptured {
		return
	}
	writer.scanner.setContentEncoding(writer.Header().Get("Content-Encoding"))
}

func (writer *usageScanningWriter) Flush() {
	if flusher, ok := writer.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (writer *usageScanningWriter) FlushError() error {
	if controller, ok := writer.ResponseWriter.(interface{ FlushError() error }); ok {
		return controller.FlushError()
	}
	writer.Flush()
	return nil
}

func (writer *usageScanningWriter) Unwrap() http.ResponseWriter {
	return writer.ResponseWriter
}

// cacheWritesFromDetails reads OpenAI's cache_write_tokens and the 12-hour
// share of them; both are subsets of the reported input.
func cacheWritesFromDetails(raw json.RawMessage) (write, twelveHour *int) {
	var details struct {
		Write *int `json:"cache_write_tokens"`
		ByTTL *struct {
			TwelveHour *int `json:"ttl_12h_tokens"`
		} `json:"cache_write_tokens_details"`
	}
	if json.Unmarshal(raw, &details) != nil {
		return nil, nil
	}
	if details.ByTTL != nil {
		twelveHour = details.ByTTL.TwelveHour
	}
	return details.Write, twelveHour
}

func audioTokensFromDetails(raw json.RawMessage) *int {
	var details struct {
		Audio *int `json:"audio_tokens"`
	}
	if json.Unmarshal(raw, &details) != nil {
		return nil
	}
	return details.Audio
}
