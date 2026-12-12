package builtintools

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"
	"sync"
	"time"

	"github.com/MoeForge/moego/ojson"
)

const StateTTL = 24 * time.Hour
const StateLimit = 256 << 20

// ErrStateUnavailable means the client must resend the full conversation.
var ErrStateUnavailable = errors.New("tool conversation state is unavailable or expired; resend the conversation and images")

type State struct {
	UpstreamPreviousResponseID string              `json:"upstream_previous_response_id,omitempty"`
	ServiceID                  string              `json:"service_id,omitempty"`
	RoutingModel               string              `json:"routing_model,omitempty"`
	History                    []any               `json:"history"`
	Replacements               map[string][]any    `json:"replacements"`
	Images                     map[string][]string `json:"images"`
	Sources                    []Object            `json:"sources"`
	Model                      string              `json:"model"`
}
type stateKey struct{ Principal, ID string }
type stateEntry struct {
	Data []byte
	At   time.Time
}

func isLocalItemID(id string) bool {
	return strings.HasPrefix(id, "ws_tool_") || strings.HasPrefix(id, "ig_tool_")
}

// HasReplayItems detects local tool history when the current request settings
// would otherwise skip the tool runner entirely.
func HasReplayItems(body []byte) bool {
	if !bytes.Contains(body, []byte(`"ws_tool_`)) && !bytes.Contains(body, []byte(`"ig_tool_`)) && !bytes.Contains(body, []byte(`\u`)) {
		return false
	}
	input := ojson.GetBytesNoCopy(body, "input")
	if !input.IsArray() {
		return false
	}
	for _, item := range input.Array() {
		if isLocalItemID(item.Get("id").Str) {
			return true
		}
	}
	return false
}

// Store retains only volatile state; never use the opt-in audit store as a
// conversation cache. Indexed item references share the response byte budget.
type Store struct {
	mu      sync.Mutex
	entries map[stateKey]stateEntry
	items   map[stateKey]stateKey
	size    int
	Now     func() time.Time
	Limit   int
}

func (store *Store) now() time.Time {
	if store.Now != nil {
		return store.Now()
	}
	return time.Now()
}
func (store *Store) remove(key stateKey) {
	store.size -= len(store.entries[key].Data)
	delete(store.entries, key)
	for item, owner := range store.items {
		if owner == key {
			delete(store.items, item)
		}
	}
}
func (store *Store) expire() {
	for key, entry := range store.entries {
		if store.now().Sub(entry.At) >= StateTTL {
			store.remove(key)
		}
	}
}
func (store *Store) Put(principal, id string, state State) error {
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	limit := store.Limit
	if limit == 0 {
		limit = StateLimit
	}
	if len(data) > limit {
		return fmt.Errorf("tool conversation exceeds memory limit")
	}
	if store.entries == nil {
		store.entries = map[stateKey]stateEntry{}
		store.items = map[stateKey]stateKey{}
	}
	store.expire()
	key := stateKey{principal, id}
	if _, exists := store.entries[key]; exists {
		store.remove(key)
	}
	for store.size+len(data) > limit || len(store.entries) >= 10000 {
		var oldest stateKey
		var at time.Time
		for candidate, entry := range store.entries {
			if at.IsZero() || entry.At.Before(at) {
				oldest = candidate
				at = entry.At
			}
		}
		store.remove(oldest)
	}
	store.entries[key] = stateEntry{data, store.now()}
	store.size += len(data)
	for item := range state.Replacements {
		store.items[stateKey{principal, item}] = key
	}
	return nil
}
func (store *Store) Get(principal, id string) (State, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.expire()
	key := stateKey{principal, id}
	if owner, ok := store.items[key]; ok {
		key = owner
	}
	entry, ok := store.entries[key]
	if !ok {
		return State{}, ErrStateUnavailable
	}
	var state State
	err := json.Unmarshal(entry.Data, &state)
	return state, err
}

func (store *Store) Prepare(principal string, body Object) (State, error) {
	state := State{UpstreamPreviousResponseID: String(body["previous_response_id"]), Replacements: map[string][]any{}, Images: map[string][]string{}, Model: String(body["model"])}
	if previous := String(body["previous_response_id"]); strings.HasPrefix(previous, "resp_tool_") {
		var err error
		state, err = store.Get(principal, previous)
		if err != nil {
			return state, err
		}
		if state.Model != String(body["model"]) {
			return state, fmt.Errorf("tool continuation must use its original model")
		}
		delete(body, "previous_response_id")
	}
	input := Array(body["input"])
	if text, ok := body["input"].(string); ok {
		input = []any{Object{"role": "user", "content": text}}
	}
	var publicSources []Object
	var replayName string
	var callIDs map[string]bool
	for _, raw := range input {
		item := Map(raw)
		id := String(item["id"])
		if isLocalItemID(id) {
			owner, err := store.Get(principal, id)
			if err != nil && !errors.Is(err, ErrStateUnavailable) {
				return state, err
			}
			if err != nil || owner.Model != state.Model || (state.ServiceID != "" && owner.ServiceID != state.ServiceID) {
				if callIDs == nil {
					replayName = toolFunctionName("web_search", Array(body["tools"]))
					callIDs = map[string]bool{}
					for _, items := range [][]any{state.History, input} {
						for _, raw := range items {
							callIDs[String(Map(raw)["call_id"])] = true
						}
					}
				}
				if sources, ok := state.replayPublicSearch(id, item, replayName, callIDs); ok {
					publicSources = append(publicSources, sources...)
					continue
				}
				if err == nil {
					err = errors.New("tool replay must use its original model and provider")
				}
				return state, err
			}
			state.ServiceID = owner.ServiceID
			state.RoutingModel = owner.RoutingModel
			state.Sources = owner.Sources
			replacement, ok := owner.Replacements[id]
			if !ok {
				return state, fmt.Errorf("unknown tool output item")
			}
			state.History = append(state.History, replacement...)
			if callIDs != nil {
				for _, raw := range replacement {
					callIDs[String(Map(raw)["call_id"])] = true
				}
			}
			for key, value := range owner.Replacements {
				state.Replacements[key] = value
			}
			for key, value := range owner.Images {
				state.Images[key] = value
			}
		} else {
			state.History = append(state.History, raw)
		}
	}
	state.Sources = append(state.Sources, publicSources...)
	if state.UpstreamPreviousResponseID != "" {
		body["previous_response_id"] = state.UpstreamPreviousResponseID
	} else {
		delete(body, "previous_response_id")
	}
	body["input"] = state.History
	return state, nil
}

// replayPublicSearch rebuilds the historical call from the completed search
// the client sent when private state is missing or belongs to another route.
func (state *State) replayPublicSearch(id string, item Object, name string, callIDs map[string]bool) ([]Object, bool) {
	if !strings.HasPrefix(id, "ws_tool_") || item["type"] != "web_search_call" || item["status"] != "completed" {
		return nil, false
	}
	action := Map(item["action"])
	verb := String(action["type"])
	switch verb {
	case "search":
		if String(action["query"]) == "" && len(Array(action["queries"])) == 0 && len(Array(action["sources"])) == 0 {
			return nil, false
		}
	case "open_page", "find_in_page":
		if String(action["url"]) == "" {
			return nil, false
		}
		if verb == "open_page" {
			verb = "open"
		} else {
			verb = "find"
		}
	default:
		return nil, false
	}
	args := maps.Clone(action)
	delete(args, "type")
	args["action"] = verb
	result := Object{"status": "completed"}
	if sources, ok := args["sources"]; ok {
		result["sources"] = sources
		delete(args, "sources")
	}
	digest := sha256.Sum256([]byte(id))
	callID := availableName(fmt.Sprintf("call_%x", digest[:16]), callIDs)
	callIDs[callID] = true
	// A subsequent previous_response_id retains this history. Keep the
	// caller-supplied ID out of the index of locally executed tools.
	state.History = append(state.History,
		Object{"type": "function_call", "name": name, "status": "completed", "call_id": callID, "arguments": Text(args)},
		Object{"type": "function_call_output", "call_id": callID, "output": Text(result)},
	)
	sources := appendSearchSources(nil, action)
	// The public open and find actions normally carry the page URL alone.
	if address := String(action["url"]); verb != "search" && publicURL(address) {
		sources = append(sources, Object{"type": "url", "url": address})
	}
	return sources, true
}
