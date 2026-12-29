package credentialbroker

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/QuantumNous/astrlink/desktop/internal/agentinput"
)

// Local JSON declarations deliberately use a separate endpoint. Legacy GET
// selectors never authorize a write or a placeholder, even at the same URL.
const apiPath = "/v2/api"

type apiRequest struct {
	Method string         `json:"method"`
	Path   string         `json:"path"`
	Reason string         `json:"reason"`
	Fields []InputField   `json:"fields,omitempty"`
	Body   jsontext.Value `json:"body,omitempty"`

	scheme   string
	dest     *url.URL
	paths    []string
	template any
}

func parseAPI(raw []byte) (*apiRequest, error) {
	var a apiRequest
	if len(raw) > agentinput.MaxRequest || jsonv2.Unmarshal(raw, &a, jsonv2.RejectUnknownMembers(true)) != nil ||
		!visibleText(a.Reason, 180) || !visibleText(a.Path, 4096) || len(a.Fields) > agentinput.MaxFields ||
		strings.ContainsAny(a.Path, "#\\") || strings.HasPrefix(a.Path, "/v2/") {
		return nil, agentinput.ErrInvalid
	}
	u, err := url.ParseRequestURI(a.Path)
	if err != nil || u.IsAbs() || u.Host != "" || u.RawPath != "" || strings.Contains(a.Path, " ") {
		return nil, agentinput.ErrInvalid
	}
	query, err := url.QueryUnescape(u.RawQuery)
	if err != nil || strings.Contains(query, "<PRIVATE_") {
		return nil, agentinput.ErrInvalid
	}
	a.scheme, a.dest = target(&http.Request{URL: u})
	if a.dest == nil || a.scheme == "fields" && len(a.Fields) == 0 {
		return nil, agentinput.ErrInvalid
	}
	switch a.Method {
	case http.MethodGet:
		if a.Body != nil {
			return nil, agentinput.ErrInvalid
		}
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
	default:
		return nil, agentinput.ErrInvalid
	}
	ids := map[string]int{}
	labels, headers := map[string]bool{}, map[string]bool{}
	a.paths = make([]string, len(a.Fields))
	for i := range a.Fields {
		f := &a.Fields[i]
		f.Header = http.CanonicalHeaderKey(f.Header)
		label := strings.ToLower(f.Label)
		builtIn := a.scheme == "basic" && (f.ID == "username" || f.ID == "password") || (a.scheme == "bearer" || a.scheme == "api-key") && f.ID == "api_key"
		if !f.Valid() || !agentinput.ValidID(f.ID) || builtIn || ids[f.ID] != 0 || labels[label] ||
			f.Placeholder != "" && (f.Type == "secret" || !visibleText(f.Placeholder, 64)) ||
			f.Header != "" && (!serviceHeader(f.Header) || headers[f.Header]) {
			return nil, agentinput.ErrInvalid
		}
		ids[f.ID], labels[label], headers[f.Header] = i+1, true, true
	}
	if a.Body != nil {
		if (a.Body.Kind() != '{' && a.Body.Kind() != '[') || !a.Body.IsValid() {
			return nil, agentinput.ErrInvalid
		}
		decoder := json.NewDecoder(bytes.NewReader(a.Body))
		decoder.UseNumber()
		if decoder.Decode(&a.template) != nil || !a.bindBody(&a.template, ids, "$", 0) || a.Body.Format() != nil {
			return nil, agentinput.ErrInvalid
		}
	}
	for i, f := range a.Fields {
		if f.Header == "" && a.paths[i] == "" {
			return nil, agentinput.ErrInvalid
		}
	}
	return &a, nil
}

// Only a whole {"field":"id"} node is a binding. Never substitute within
// strings or keys. The review paths and the serializer use this same tree.
type bodyField int

func (a *apiRequest) bindBody(node *any, ids map[string]int, path string, depth int) bool {
	if depth > 12 || len(path) > 512 {
		return false
	}
	switch v := (*node).(type) {
	case map[string]any:
		if ref, found := v["field"]; found && len(v) == 1 {
			name, ok := ref.(string)
			i := ids[name] - 1
			if !ok || i < 0 || a.paths[i] != "" || a.Fields[i].Header != "" || depth == 0 {
				return false
			}
			a.paths[i] = path
			*node = bodyField(i)
			return true
		}
		for k, value := range v {
			if !visibleText(k, 128) || strings.Contains(k, "<PRIVATE_") {
				return false
			}
			switch strings.ToLower(k) {
			case "_method", "x-http-method-override", "x-method-override":
				return false
			}
			if !a.bindBody(&value, ids, path+"["+strconv.Quote(k)+"]", depth+1) {
				return false
			}
			v[k] = value
		}
	case []any:
		for i := range v {
			if !a.bindBody(&v[i], ids, path+"["+strconv.Itoa(i)+"]", depth+1) {
				return false
			}
		}
	case string:
		if strings.Contains(v, "<PRIVATE_") || v != "" && !visibleText(v, 4096) {
			return false
		}
	}
	return true
}

func (a *apiRequest) render(values [][]byte) ([]byte, error) {
	var fill func(any) any
	fill = func(node any) any {
		switch v := node.(type) {
		case bodyField:
			if a.Fields[v].Type == "number" {
				return json.Number(values[v])
			}
			return string(values[v])
		case []any:
			items := make([]any, len(v))
			for i := range v {
				items[i] = fill(v[i])
			}
			return items
		case map[string]any:
			obj := make(map[string]any, len(v))
			for k, value := range v {
				obj[k] = fill(value)
			}
			return obj
		}
		return node
	}
	return json.Marshal(fill(a.template))
}

func (b *Broker) serveAPI(ctx context.Context, w http.ResponseWriter, raw []byte, scope cacheScope, reject func(int, string)) {
	a, err := parseAPI(raw)
	if err != nil {
		reject(400, "invalid_input_request")
		return
	}
	for _, f := range a.Fields {
		if f.Placeholder != "" && scope.label() == "" {
			reject(403, "session_required")
			return
		}
	}
	if !b.availableInputs(scope, a.Fields) {
		reject(403, "placeholder_unavailable")
		return
	}
	view := BrokerApproval{
		Method: a.Method, Host: a.dest.Host, Resource: a.dest.RequestURI(),
		BodyPreview: string(a.Body), BodyPaths: a.paths, Reason: a.Reason,
		Fields: a.Fields, Scheme: a.scheme, Sources: b.sources.names(a.scheme),
	}
	agent := agentName(ctx)
	d, ok := b.review(ctx, cacheScope{}, view)
	defer d.clearInputs()
	if !ok || ctx.Err() != nil {
		b.record(agent, a.dest.Host, a.dest.Path, 403, "denied", false)
		reject(403, "denied")
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	release, ok := b.takeInputs(scope, a.Fields, d.values, cancel)
	defer release()
	if !ok {
		reject(403, "placeholder_unavailable")
		return
	}
	d.api = a
	for i, f := range a.Fields {
		if !f.Accepts(string(d.values[i])) {
			reject(400, "invalid_input")
			return
		}
		d.fields = append(d.fields, fieldBinding{Header: f.Header, Type: f.Type, input: i})
	}
	status, body, result := b.forward(ctx, a.dest, a.scheme, d, w.Header())
	b.record(agent, a.dest.Host, a.dest.Path, status, result, false)
	if body == nil {
		reject(status, result)
		return
	}
	defer clear(body)
	if ctx.Err() == nil {
		// The agent replays this JSON as tool text. Keep the angle brackets
		// literal so Core can recognize markers on the next inspection.
		enc := json.NewEncoder(w)
		enc.SetEscapeHTML(false)
		// Always include an upstream status, including 204 with no JSON.
		_ = enc.Encode(struct {
			Status int             `json:"status"`
			Body   json.RawMessage `json:"body"`
		}{status, body})
	}
}
