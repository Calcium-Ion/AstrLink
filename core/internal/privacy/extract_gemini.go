package privacy

// Gemini generateContent content positions. REST uses camelCase; the
// protobuf JSON mapping also accepts the snake_case field names.

func geminiContentField(content map[string]any, key string) position {
	if key == "parts" {
		return listOf(object(geminiPartField(content["role"], false)))
	}
	return position{}
}

func geminiTurnContentField(content map[string]any, key string) position {
	if key == "parts" {
		return listOf(object(geminiPartField(content["role"], isSignedGeminiModelContent(content))))
	}
	return position{}
}

// isSignedGeminiModelContent reports whether a Gemini model turn carries a
// thoughtSignature / thought_signature on any part. That signature binds the
// turn's text Part layout, so thought parts keep their exact bytes and sibling
// text parts are sealed against new detections.
func isSignedGeminiModelContent(content map[string]any) bool {
	if content["role"] != "model" {
		return false
	}
	parts, ok := content["parts"].([]any)
	if !ok {
		return false
	}
	for _, item := range parts {
		part, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if hasGeminiThoughtSignature(part) {
			return true
		}
	}
	return false
}

func hasGeminiThoughtSignature(part map[string]any) bool {
	if signature, _ := part["thoughtSignature"].(string); signature != "" {
		return true
	}
	if signature, _ := part["thought_signature"].(string); signature != "" {
		return true
	}
	return false
}

// geminiPartField reads a part. Never read: function names and ids, thought
// signatures, inline and file data, video metadata.
func geminiPartField(role any, signedTurn bool) func(part map[string]any, key string) position {
	return func(part map[string]any, key string) position {
		switch key {
		case "text":
			if signedTurn {
				if thought, _ := part["thought"].(bool); thought {
					return position{}
				}
				return sealedTextPosition
			}
			return textPosition
		case "executableCode", "executable_code":
			return named("code")
		case "codeExecutionResult", "code_execution_result":
			return named("output")
		case "functionCall", "function_call":
			return field("args", toolPayload(role == "model" && key == "functionCall"))
		case "functionResponse", "function_response":
			return field("response", toolPayload(role == "user" && key == "functionResponse"))
		}
		return position{}
	}
}

// geminiToolField reads function declarations: descriptions and parameter and
// response schemas.
func geminiToolField(_ map[string]any, key string) position {
	switch key {
	case "functionDeclarations", "function_declarations":
		return listOf(object(func(_ map[string]any, key string) position {
			switch key {
			case "description":
				return textPosition
			case "parameters", "parametersJsonSchema", "parameters_json_schema",
				"response", "responseJsonSchema", "response_json_schema":
				return schema()
			}
			return position{}
		}))
	}
	return position{}
}
