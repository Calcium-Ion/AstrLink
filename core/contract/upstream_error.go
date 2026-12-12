package contract

import (
	"bufio"
	"encoding/json"
	"strings"
)

// Message returns the provider's diagnostic with its type or code when available.
func (response UpstreamErrorResponse) Message() string {
	label, message := response.messageParts()
	if label != "" {
		return label + ": " + message
	}
	return message
}

// RejectsGeminiValidated recognizes an unconditional rejection of this tool mode.
func (response UpstreamErrorResponse) RejectsGeminiValidated() bool {
	if response.Status != 400 || response.Truncated {
		return false
	}
	_, message := response.messageParts()
	const rejection = "toolConfig.functionCallingConfig.mode 'VALIDATED' is not supported"
	rest, ok := strings.CutPrefix(message, rejection)
	if !ok || rest == "" {
		return ok
	}
	for _, marker := range []string{" (ref: ", " (request id: "} {
		if ref, ok := strings.CutPrefix(rest, marker); ok {
			id, closed := strings.CutSuffix(ref, ")")
			return closed && id != "" && !strings.ContainsAny(id, "() \t\n\r")
		}
	}
	return false
}

func (response UpstreamErrorResponse) messageParts() (string, string) {
	body := strings.TrimSpace(response.Body)
	if body == "" {
		return "", ""
	}
	if label, message := jsonErrorMessage([]byte(body)); message != "" {
		return label, message
	}
	if strings.HasPrefix(body, "event:") || strings.HasPrefix(body, "data:") {
		scanner := bufio.NewScanner(strings.NewReader(body))
		scanner.Buffer(make([]byte, 0, 4096), MaxUpstreamErrorBodyBytes)
		for scanner.Scan() {
			data, ok := strings.CutPrefix(strings.TrimSpace(scanner.Text()), "data:")
			if !ok {
				continue
			}
			if label, message := jsonErrorMessage([]byte(strings.TrimSpace(data))); message != "" {
				return label, message
			}
		}
	}
	if strings.Contains(strings.ToLower(response.ContentType), "html") || strings.HasPrefix(body, "<") {
		// The page stays in Upstream.Body; its markup is no message.
		return "", ""
	}
	return "", strings.Join(strings.Fields(body), " ")
}

func jsonErrorMessage(raw []byte) (string, string) {
	var envelope map[string]any
	if json.Unmarshal(raw, &envelope) != nil {
		// Gemini can wrap the error object in an array.
		var list []map[string]any
		if json.Unmarshal(raw, &list) != nil || len(list) == 0 {
			return "", ""
		}
		envelope = list[0]
	}
	if text, ok := envelope["error"].(string); ok && strings.TrimSpace(text) != "" {
		return "", strings.TrimSpace(text)
	}
	object, _ := envelope["error"].(map[string]any)
	if object == nil {
		object = envelope
	}
	message := ""
	for _, key := range []string{"message", "detail", "msg", "error_description"} {
		if text, ok := object[key].(string); ok && strings.TrimSpace(text) != "" {
			message = strings.TrimSpace(text)
			break
		}
	}
	if message == "" {
		return "", ""
	}
	for _, key := range []string{"type", "code", "status"} {
		label, _ := object[key].(string)
		label = strings.TrimSpace(label)
		if label == "" || label == "<nil>" {
			continue
		}
		if !strings.Contains(message, label) {
			return label, message
		}
		break
	}
	return "", message
}
