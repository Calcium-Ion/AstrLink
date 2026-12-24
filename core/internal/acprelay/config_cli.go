package acprelay

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"
)

type configRequest struct {
	Resource  string                     `json:"resource"`
	Operation string                     `json:"operation"`
	ID        string                     `json:"id,omitempty"`
	Revision  string                     `json:"revision,omitempty"`
	Plan      bool                       `json:"plan,omitempty"`
	Patch     map[string]json.RawMessage `json:"patch,omitempty"`
}

func parseConfig(args []string, input io.Reader, log io.Writer) (*configRequest, error) {
	if len(args) < 2 {
		return nil, errors.New(usage)
	}
	q := &configRequest{Resource: args[0], Operation: args[1], Patch: map[string]json.RawMessage{}}
	rest := args[2:]
	if q.Operation != "list" {
		if len(rest) == 0 || !routeID.MatchString(rest[0]) {
			return nil, errors.New("expected a stable ID")
		}
		q.ID, rest = rest[0], rest[1:]
	}
	f := flag.NewFlagSet(q.Resource+" "+q.Operation, flag.ContinueOnError)
	f.SetOutput(log)
	f.Usage = func() { fmt.Fprintln(log, usage) }
	f.Bool("json", true, "structured output")
	f.BoolVar(&q.Plan, "plan", false, "prepare a change without writing")
	f.StringVar(&q.Revision, "if-revision", "", "expected revision")
	from := f.Bool("from-stdin", false, "JSON patch on stdin")
	for _, key := range []string{"model", "effort", "name", "mode", "when", "instructions", "approval", "caller", "executor", "as", "routes", "members"} {
		f.Func(key, "", func(value string) error {
			field := key
			if key == "when" {
				field = "whenToUse"
			}
			if _, ok := q.Patch[field]; ok {
				return fmt.Errorf("duplicate option %s", key)
			}
			var v any = value
			if key == "routes" || key == "members" {
				v = []string{}
				if value != "" {
					v = strings.Split(value, ",")
				}
			}
			q.Patch[field], _ = json.Marshal(v)
			return nil
		})
	}
	if err := f.Parse(rest); err != nil {
		return nil, err
	}
	if f.NArg() != 0 {
		return nil, errors.New("unexpected positional arguments")
	}
	if *from {
		if len(q.Patch) > 0 || input == nil {
			return nil, errors.New("use either --from-stdin or individual fields")
		}
		raw, err := io.ReadAll(io.LimitReader(input, 128<<10+1))
		if err != nil || len(raw) > 128<<10 || json.Unmarshal(raw, &q.Patch) != nil || q.Patch == nil {
			return nil, errors.New("expected one JSON object up to 128 KiB")
		}
	}
	return q, q.validate()
}

func (q *configRequest) validate() error {
	if q == nil || q.Operation != "list" && !routeID.MatchString(q.ID) || q.Operation == "list" && q.ID != "" {
		return errors.New("invalid configuration request")
	}
	var fields string
	write := false
	switch q.Resource + "/" + q.Operation {
	case "role/list", "role/show", "access/list", "access/show":
	case "change/apply", "change/status":
		if !validHandle(q.ID) {
			return errors.New("invalid change ID")
		}
	case "role/create", "role/update":
		write = true
		fields = "name whenToUse instructions executor model effort mode approval members"
		if len(q.Patch) == 0 {
			return errors.New("missing role fields")
		}
	case "role/enable", "role/disable", "role/delete":
		write = true
	case "access/probe":
		fields = "as model"
	case "access/set":
		write = true
		fields = "caller executor name command args projects approval"
		if len(q.Patch) == 0 {
			return errors.New("missing access fields")
		}
	case "access/editor":
		write = true
		fields = "routes"
	default:
		return errors.New("unknown configuration command")
	}
	if write != q.Plan {
		return errors.New("writes require --plan; apply a reviewed change with change apply ID")
	}
	if (!write || q.Operation == "create") && q.Revision != "" {
		return errors.New("unexpected revision")
	}
	for key, raw := range q.Patch {
		if !slices.Contains(strings.Fields(fields), key) || len(raw) == 0 {
			return fmt.Errorf("unsupported field %q", key)
		}
		if key == "routes" || key == "args" || key == "projects" || key == "members" {
			var vals []string
			if raw[0] != '[' || json.Unmarshal(raw, &vals) != nil {
				return fmt.Errorf("%s must be an array of strings", key)
			}
			if key == "members" && (len(vals) < 2 || len(vals) > 8 || !validIDs(vals)) {
				return errors.New("members must contain 2 to 8 distinct role IDs")
			}
		} else if raw[0] != '"' {
			return fmt.Errorf("%s must be a string", key)
		}
	}
	if q.Resource == "role" && q.Patch["approval"] != nil && q.field("approval") != "" {
		return validateRoleApproval(q.field("approval"))
	}
	return nil
}

func (q *configRequest) field(name string) string {
	var s string
	_ = json.Unmarshal(q.Patch[name], &s)
	return s
}
