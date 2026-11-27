package providerapi

import (
	"container/list"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/MoeForge/moego/ojson"
)

type agentSessionKey struct{ account, session string }

type agentSession struct {
	key                 agentSessionKey
	cascade, trajectory string
	millis              int64
}

type agentSessionCache struct {
	mu       sync.Mutex
	recent   list.List
	sessions map[agentSessionKey]*list.Element
}

const maxAgentSessions = 4096

var agentSessions = agentSessionCache{sessions: make(map[agentSessionKey]*list.Element)}

func (cache *agentSessionCache) next(key agentSessionKey, now int64) agentSession {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	entry := cache.sessions[key]
	if entry == nil {
		if cache.recent.Len() == maxAgentSessions {
			oldest := cache.recent.Remove(cache.recent.Back()).(*agentSession)
			delete(cache.sessions, oldest.key)
		}
		entry = cache.recent.PushFront(&agentSession{key: key, cascade: randomUUID(), trajectory: randomUUID()})
		cache.sessions[key] = entry
	} else {
		cache.recent.MoveToFront(entry)
	}
	session := entry.Value.(*agentSession)
	session.millis = max(now, session.millis+1)
	return *session
}

// The Hub uses a negative decimal session ID. Scope caller IDs and derived
// conversation IDs to the Google account so reconnects and token refreshes
// for the same account can continue an active session.
func hubSessionID(account, incoming string, contents ojson.Result) string {
	seed := incoming
	if seed == "" {
		contents.ForEach(func(_, content ojson.Result) bool {
			if role := content.Get("role").String(); role != "" && role != "user" {
				return true
			}
			content.Get("parts").ForEach(func(_, part ojson.Result) bool {
				seed = part.Get("text").String()
				return seed == ""
			})
			if seed == "" {
				seed = content.Raw
			}
			return false
		})
		if seed == "" {
			seed = randomUUID()
		}
		seed = "content\x00" + seed
	} else {
		seed = "session\x00" + seed
	}
	sum := sha256.Sum256([]byte(account + "\x00" + seed))
	return "-" + strconv.FormatUint(binary.BigEndian.Uint64(sum[:8])&0x7fffffffffffffff, 10)
}

func agentProgress(contents ojson.Result) (turns, results int) {
	contents.ForEach(func(_, content ojson.Result) bool {
		model := content.Get("role").String() == "model"
		generated := false
		content.Get("parts").ForEach(func(_, part ojson.Result) bool {
			if part.Get("functionResponse").Exists() || part.Get("function_response").Exists() {
				results++
			} else if model {
				generated = true
			}
			return true
		})
		if generated {
			turns++
		}
		return true
	})
	return turns, results
}

func antigravityEnvelope(body []byte, project, model, account string) ([]byte, error) {
	// Gemini fields, including toolConfig, belong inside request.
	request := ojson.NewDoc(body)
	for _, path := range []string{"model", "safetySettings"} {
		if err := request.Delete(path); err != nil {
			return nil, err
		}
	}
	modelName := strings.ToLower(model)
	claude := strings.Contains(modelName, "claude")
	if !claude {
		for _, path := range []string{"generationConfig.maxOutputTokens", "generationConfig.max_output_tokens", "generation_config.maxOutputTokens", "generation_config.max_output_tokens"} {
			if err := request.Delete(path); err != nil {
				return nil, err
			}
		}
	} else if request.Get("tools").Exists() {
		if err := setClaudeToolMode(request); err != nil {
			return nil, err
		}
	}

	contents := request.Get("contents")
	sessionID := strings.TrimSpace(request.Get("sessionId").String())
	image := strings.Contains(modelName, "image")
	if !image || sessionID != "" {
		sessionID = hubSessionID(account, sessionID, contents)
		if err := request.Set("sessionId", sessionID); err != nil {
			return nil, err
		}
	}
	var requestType, requestID string
	if image {
		requestType = "image_gen"
		requestID = fmt.Sprintf("image_gen/%d/%s/12", time.Now().UnixMilli(), randomUUID())
	} else {
		requestType = "agent"
		session := agentSessions.next(agentSessionKey{account, sessionID}, time.Now().UnixMilli())
		turns, results := agentProgress(contents)
		step := turns + results
		requestID = fmt.Sprintf("agent/%s/%d/%s/%d", session.cascade, session.millis, session.trajectory, step+1)
		labels := map[string]string{
			"cascade_id":               session.cascade,
			"root_cascade_id":          session.cascade,
			"trajectory_id":            session.trajectory,
			"request_id":               session.trajectory + "-" + strconv.Itoa(turns),
			"last_step_index":          strconv.Itoa(step),
			"used_claude":              strconv.FormatBool(claude),
			"used_claude_conservative": "false",
			"used_non_gemini_model":    strconv.FormatBool(!strings.Contains(modelName, "gemini")),
		}
		for key, value := range labels {
			// Caller-supplied labels win, matching the official client.
			if strings.TrimSpace(request.Get("labels."+key).String()) != "" {
				continue
			}
			if err := request.Set("labels."+key, value); err != nil {
				return nil, err
			}
		}
	}
	return json.Marshal(map[string]any{"project": project, "model": model, "userAgent": "antigravity", "requestType": requestType, "requestId": requestID, "request": json.RawMessage(request.Bytes())})
}

func setClaudeToolMode(request *ojson.Doc) error {
	// Respect an explicit opt-out, including protobuf field-name aliases.
	path := "toolConfig.functionCallingConfig.mode"
	for _, container := range []string{"toolConfig", "tool_config"} {
		if !request.Get(container).Exists() {
			continue
		}
		path = container + ".functionCallingConfig.mode"
		for _, field := range []string{"functionCallingConfig", "function_calling_config"} {
			candidate := container + "." + field
			if !request.Get(candidate).Exists() {
				continue
			}
			path = candidate + ".mode"
			if strings.EqualFold(strings.TrimSpace(request.Get(path).String()), "NONE") {
				return request.Set(path, "NONE")
			}
		}
	}
	return request.Set(path, "VALIDATED")
}
