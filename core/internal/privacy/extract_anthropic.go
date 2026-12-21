package privacy

import "github.com/QuantumNous/astrlink/core/internal/systemprompt"

// Anthropic Messages content positions.

func anthropicMessageField(message map[string]any, key string) position {
	if key == "content" {
		return anthropicContent(message["role"], isSignedAnthropicAssistantMessage(message))
	}
	return position{}
}

// isSignedAnthropicAssistantMessage reports whether an Anthropic assistant turn
// carries a signed thinking block or redacted_thinking block. Upstream bridges
// such as anthropic-genai-bridge bind the entire model turn's text Part layout
// to that signature, so sibling text blocks must not be detected or altered
// except to re-mask values redacted in an earlier turn.
func isSignedAnthropicAssistantMessage(message map[string]any) bool {
	if message["role"] != "assistant" {
		return false
	}
	content, ok := message["content"].([]any)
	if !ok {
		return false
	}
	for _, item := range content {
		block, ok := item.(map[string]any)
		if !ok {
			continue
		}
		switch block["type"] {
		case "thinking":
			if signed(block) {
				return true
			}
		case "redacted_thinking":
			if data, _ := block["data"].(string); data != "" {
				return true
			}
		}
	}
	return false
}

// anthropicContent is a message's or the system prompt's content: a string
// or content blocks.
func anthropicContent(role any, signedTurn bool) position {
	return textOrList(object(anthropicBlockField(role, signedTurn)))
}

// anthropicBlockField reads a content block by its type. Never read: image,
// redacted_thinking, tool_search_tool_result, container_upload, tool_reference
// and unknown blocks; tool_use name, id, server_name and caller; tool_use_id;
// signatures, citation indexes and encrypted content.
func anthropicBlockField(role any, signedTurn bool) func(block map[string]any, key string) position {
	return func(block map[string]any, key string) position {
		blockType, _ := block["type"].(string)
		switch blockType {
		case "text":
			if signedTurn && key == "text" {
				return sealedTextPosition
			}
			return anthropicTextBlock(role, block, key)
		case "document", "search_result":
			return anthropicTextBlock(role, block, key)
		case "thinking":
			// Anthropic and bridged thinking backends require signed assistant
			// reasoning to stay unmodified; response restoration never rewrites
			// thinking blocks either, so any thinking block inside a signed
			// assistant turn keeps its exact wire bytes. Unsigned turns and
			// blocks in other roles remain ordinary content.
			if key == "thinking" && (role != "assistant" || (!signedTurn && !signed(block))) {
				return textPosition
			}
		case "tool_use", "server_tool_use", "mcp_tool_use":
			if key == "input" {
				return toolPayload(role == "assistant" && blockType != "mcp_tool_use")
			}
		case "tool_result", "mcp_tool_result":
			if key == "content" {
				return toolOutput(role == "user" && blockType == "tool_result", anthropicTextBlockField(role))
			}
		case "web_search_tool_result":
			if key == "content" {
				return toolResultValue(listOf(named("title", "url")))
			}
		case "web_fetch_tool_result":
			if key == "content" {
				return toolResultValue(object(func(_ map[string]any, key string) position {
					switch key {
					case "url":
						return textPosition
					case "content":
						return object(anthropicTextBlockField(role))
					}
					return position{}
				}))
			}
		case "code_execution_tool_result", "bash_code_execution_tool_result":
			if key == "content" {
				return toolResultValue(named("stdout", "stderr"))
			}
		case "text_editor_code_execution_tool_result":
			if key == "content" {
				return toolResultValue(object(func(_ map[string]any, key string) position {
					switch key {
					case "content":
						return textPosition
					case "lines":
						return listOf(textPosition)
					}
					return position{}
				}))
			}
		}
		return position{}
	}
}

// anthropicTextBlockField reads the blocks that carry text and may also appear
// in tool results: text with its citations, documents and search results.
func anthropicTextBlockField(role any) func(block map[string]any, key string) position {
	return func(block map[string]any, key string) position {
		return anthropicTextBlock(role, block, key)
	}
}

func anthropicTextBlock(role any, block map[string]any, key string) position {
	switch block["type"] {
	case "text":
		switch key {
		case "text":
			// Claude Code's standalone billing attribution header carries
			// protocol metadata (e.g. cc_version=2.1.87.123), not user content;
			// inspecting it can mistake a numeric version+fp3 for an IPv4 address.
			if role == "system" {
				if text, ok := block["text"].(string); ok && systemprompt.IsStandaloneClaudeAttribution(text) {
					return position{}
				}
			}
			return textPosition
		case "citations":
			return listOf(named("cited_text", "document_title", "title", "url", "source"))
		}
	case "document":
		switch key {
		case "title", "context":
			return textPosition
		case "source":
			return object(anthropicDocumentSourceField(role))
		}
	case "search_result":
		switch key {
		case "source", "title":
			return textPosition
		case "content":
			return listOf(object(anthropicTextBlockField(role)))
		}
	}
	return position{}
}

// anthropicDocumentSourceField reads plain-text and content sources. Base64,
// URL and file sources are never read.
func anthropicDocumentSourceField(role any) func(source map[string]any, key string) position {
	return func(source map[string]any, key string) position {
		switch source["type"] {
		case "text":
			if key == "data" {
				return textPosition
			}
		case "content":
			if key == "content" {
				return textOrList(object(anthropicTextBlockField(role)))
			}
		}
		return position{}
	}
}

// anthropicToolField reads a custom tool declaration: its description, input
// schema and example inputs. Names, server tool settings and MCP toolsets are
// never read.
func anthropicToolField(_ map[string]any, key string) position {
	switch key {
	case "description":
		return textPosition
	case "input_schema":
		return schema()
	case "input_examples":
		return payload()
	}
	return position{}
}
