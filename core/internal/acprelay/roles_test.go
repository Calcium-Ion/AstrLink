package acprelay

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// This child uses no account, credentials, project files or external services.
// The requested effort only becomes available after a model switch.
func TestRoleFixtureProcess(t *testing.T) {
	if os.Getenv("ROLE_FIXTURE") != "yes" {
		return
	}
	if path := os.Getenv("ROLE_PROBE_STARTS"); path != "" {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			os.Exit(10)
		}
		if _, err := f.WriteString("+"); err != nil || f.Close() != nil {
			os.Exit(11)
		}
	}
	rd, out := bufio.NewReader(os.Stdin), json.NewEncoder(os.Stdout)
	model, effort, mode := "small", "low", "plan"
	if os.Getenv("ROLE_READ_ONLY") != "" {
		mode = "read-only"
	}
	for {
		var msg message
		if readJSON(rd, &msg, frameLimit) != nil {
			os.Exit(0)
		}
		var result any
		switch msg.Method {
		case "initialize":
			result = map[string]int{"protocolVersion": 1}
		case "session/new", "session/load", "session/set_config_option":
			if msg.Method == "session/set_config_option" {
				var q struct{ ConfigID, Value string }
				_ = json.Unmarshal(msg.Params, &q)
				switch q.ConfigID {
				case "pick":
					model = q.Value
					if addr := os.Getenv("ROLE_PROBE_BARRIER"); addr != "" {
						conn, err := net.Dial("tcp", addr)
						if err != nil {
							os.Exit(12)
						}
						_, err = io.ReadFull(conn, make([]byte, 1))
						conn.Close()
						if err != nil {
							os.Exit(13)
						}
					}
				case "level":
					if os.Getenv("ROLE_MISMATCH") == "" {
						effort = q.Value
					}
				case "sandbox":
					mode = q.Value
				default:
					os.Exit(8)
				}
			}
			opts := []any{}
			add := func(id, category, actual string, ids ...string) {
				choices := []any{}
				for _, id := range ids {
					choices = append(choices, map[string]string{"value": id, "name": id})
				}
				opts = append(opts, map[string]any{"category": category, "id": id, "type": "select", "currentValue": actual, "options": choices})
			}
			add("pick", "model", model, "small", "large")
			add("sandbox", "mode", mode, "plan", "read-only")
			if model == "large" {
				add("level", "thought_level", effort, "low", "high", "xhigh")
			} else {
				add("level", "thought_level", effort, "low")
			}
			result = map[string]any{"sessionId": "role-session", "configOptions": opts}
		case "session/prompt":
			if os.WriteFile(os.Getenv("ROLE_PROMPT"), msg.Params, 0600) != nil {
				os.Exit(9)
			}
			_ = out.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": "role-session", "update": map[string]any{"sessionUpdate": "agent_message_chunk", "content": textBlock{"text", "review complete"}}}})
			result = map[string]string{"stopReason": "end_turn"}
		default:
			os.Exit(5)
		}
		_ = out.Encode(rpcResult(msg.ID, result))
	}
}

func roleRelay(t *testing.T) (*Relay, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	marker := filepath.Join(home, "prompt")
	t.Setenv("ROLE_FIXTURE", "yes")
	t.Setenv("ROLE_PROMPT", marker)
	r := setupRelay(t, os.Args[0], "-test.run=^TestRoleFixtureProcess$")
	enableAgent(t, r, "oi", true)
	v := Role{ID: "review", Name: "Review", Enabled: true, WhenToUse: "look for regressions", Instructions: "private role instruction", Executor: "oi", Approval: "manual", SessionSettings: SessionSettings{Model: "large", Effort: "high", Mode: "read-only"}}
	if err := r.Apply(Action{Action: "saveRole", Role: &v}); err != nil {
		t.Fatal(err)
	}
	return r, marker
}
func roleCLI(t *testing.T, r *Relay, input string, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	err := runCLI(ctx, args, strings.NewReader(input), &out, io.Discard, func(string) (string, error) { return r.path, nil })
	return out.String(), err
}
func roleJSON[T any](t *testing.T, r *Relay, args ...string) T {
	t.Helper()
	data, err := roleCLI(t, r, "", args...)
	if err != nil {
		t.Fatal(args, err)
	}
	var got T
	if err = json.Unmarshal([]byte(data), &got); err != nil {
		t.Fatal(err, data)
	}
	return got
}
func TestRoleSelectionOverridesAndReceipt(t *testing.T) {
	r, path := roleRelay(t)
	catalog := roleJSON[[]RoleView](t, r, "role", "list", "--json")
	if len(catalog) != 1 || !catalog[0].Available || catalog[0].Instructions != "" || catalog[0].WhenToUse == "" {
		t.Fatalf("role catalog: %+v", catalog)
	}
	info := roleJSON[Capabilities](t, r, "access", "probe", "oi", "--model", "large", "--json")
	if !slices.Contains(info.Efforts, "xhigh") || info.RequestedModel != "large" || r.Snapshot().Options["oi"].RequestedModel != "large" {
		t.Fatal(info)
	}
	inherited := roleJSON[Capabilities](t, r, "access", "probe", "oi")
	if inherited.RequestedModel != "" || inherited.Current.Model != "small" || r.Snapshot().Options["oi"].RequestedModel != "" {
		t.Fatal("default probe retained an explicit model", inherited)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("probe delivered task")
	}
	v := roleJSON[taskView](t, r, "run", "--role", "review", "--selection", "auto", "--reason", "Read-only review", "--if-revision", catalog[0].Revision, "--effort", "xhigh", "--caller", "claude", "--async", "--", "check this")
	if v.ID == "" || v.Role == nil || v.Role.Name != "Review" || len(v.Role.Candidates) != 1 || v.Role.Candidates[0].ID != "review" || v.Role.Approval != "manual" {
		t.Fatal(v)
	}
	done := roleJSON[taskView](t, r, "wait", v.ID, "--timeout", "8")
	if done.Status != "completed" || done.Role == nil || done.Role.State != "verified" || done.Role.Reported.Effort != "xhigh" || done.Role.Configured.Effort != "high" || done.Role.Reported.Mode != "read-only" {
		t.Fatalf("status %+v role %+v", done, done.Role)
	}
	result := roleJSON[taskView](t, r, "result", v.ID)
	if result.Output == nil || *result.Output != "review complete" {
		t.Fatal(result)
	}
	prompt, err := os.ReadFile(path)
	if err != nil || !bytes.Contains(prompt, []byte("private role instruction")) || !bytes.Contains(prompt, []byte("check this")) {
		t.Fatal(string(prompt), err)
	}
	snapshot := r.Snapshot()
	if snapshot.Turns[0].Task != "check this" || snapshot.Turns[0].Role.Selection != "auto" || snapshot.Roles[0].Effort != "high" {
		t.Fatal(snapshot)
	}
	data, err := os.ReadFile(r.settings + ".roles")
	if err != nil || bytes.Contains(data, []byte("private role instruction")) {
		t.Fatal("unsealed role file", err)
	}
	load := Relay{settings: r.settings, cipher: r.cipher}
	if err = load.loadRoles(); err != nil || load.roles["review"].Instructions != "private role instruction" {
		t.Fatal(err, load.roles)
	}
}
func TestRoleBlocksBeforeDelivery(t *testing.T) {
	r, path := roleRelay(t)
	t.Setenv("ROLE_MISMATCH", "yes")
	for _, extra := range [][]string{nil, {"--effort", "unsupported"}, {"--mode", "unverified"}, {"--if-revision", "stale"}, {"--selection", "auto"}} {
		args := append([]string{"run", "--role", "review"}, extra...)
		if _, err := roleCLI(t, r, "", append(args, "--", "secret body")...); err == nil {
			t.Fatal("unexpected execution", args)
		}
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("prompt sent")
	}
	turns := r.Snapshot().Turns
	if len(turns) != 2 || turns[0].Role.State != "blocked" || turns[1].Role.Reported.Effort != "low" {
		t.Fatal(turns)
	}
}
func TestRoleChangeApprovalAndConflict(t *testing.T) {
	r, _ := roleRelay(t)
	first := roleJSON[RoleView](t, r, "role", "show", "review")
	plan := roleJSON[ChangeView](t, r, "role", "update", "review", "--model", "small", "--if-revision", first.Revision, "--plan")
	if !plan.NeedsApproval || plan.Status != "planned" {
		t.Fatal(plan)
	}
	apply := func(c ChangeView) ChangeView { return roleJSON[ChangeView](t, r, "change", "apply", c.ID) }
	if apply(plan).Status != "pending_approval" || r.Snapshot().Roles[0].Model != "large" {
		t.Fatal("self approved")
	}
	if err := r.Apply(Action{Action: "rejectChange", ChangeID: plan.ID}); err != nil || apply(plan).Status != "rejected" {
		t.Fatal(err)
	}
	v := first.Role
	v.AllowTuning = true
	if err := r.Apply(Action{Action: "saveRole", Role: &v, Revision: first.Revision}); err != nil {
		t.Fatal(err)
	}
	a := roleJSON[ChangeView](t, r, "role", "update", "review", "--effort", "xhigh", "--plan")
	b := roleJSON[ChangeView](t, r, "role", "update", "review", "--effort", "low", "--plan")
	if got := apply(a); got.Status != "applied" || got.NeedsApproval || apply(a).Revision != got.Revision {
		t.Fatal(got)
	}
	if apply(b).Status != "conflict" {
		t.Fatal("stale plan applied")
	}
	unsafe := roleJSON[ChangeView](t, r, "role", "update", "review", "--mode", "workspace-write", "--plan")
	if apply(unsafe).Status != "pending_approval" {
		t.Fatal("privilege widening auto-approved")
	}
	if err := r.Apply(Action{Action: "approveChange", ChangeID: unsafe.ID}); err != nil {
		t.Fatal(err)
	}
	if roleJSON[ChangeView](t, r, "change", "status", unsafe.ID).Status != "applied" || r.Snapshot().Roles[0].Mode != "workspace-write" {
		t.Fatal("operator decision missing")
	}
	if _, err := roleCLI(t, r, `{"allowTuning":true}`, "role", "update", "review", "--from-stdin", "--plan"); err == nil {
		t.Fatal("CLI may not grant itself tuning permission")
	}
}
func TestExecutorAccessAndCallerAreIndependent(t *testing.T) {
	r, _ := roleRelay(t)
	c := roleJSON[ChangeView](t, r, "access", "set", "oi", "--executor", "off", "--plan")
	if !slices.Contains(c.Affected, "review") {
		t.Fatal(c)
	}
	if roleJSON[ChangeView](t, r, "change", "apply", c.ID).Status != "pending_approval" {
		t.Fatal("must wait for operator")
	}
	if err := r.Apply(Action{Action: "approveChange", ChangeID: c.ID}); err != nil {
		t.Fatal(err)
	}
	if r.Snapshot().Roles[0].Available {
		t.Fatal("disabled route selectable")
	}
	if _, err := roleCLI(t, r, "", "run", "--role", "review", "--async", "--", "no"); err == nil {
		t.Fatal("role ran via another route")
	}
	c = roleJSON[ChangeView](t, r, "access", "set", "gemini", "--caller", "on", "--plan")
	if c.After["skillId"] != "gemini" || c.After["executor"] != nil {
		t.Fatal(c)
	}
	roleJSON[ChangeView](t, r, "change", "apply", c.ID)
	if err := r.Apply(Action{Action: "approveChange", ChangeID: c.ID}); err != nil {
		t.Fatal(err)
	}
	if roleJSON[ChangeView](t, r, "change", "status", c.ID).Status != "applying" {
		t.Fatal("premature acknowledgement")
	}
	if err := r.Apply(Action{Action: "completeChange", ChangeID: c.ID, Failure: "failed"}); err != nil {
		t.Fatal(err)
	}
	if roleJSON[ChangeView](t, r, "change", "status", c.ID).Status != "failed" {
		t.Fatal("host failure lost")
	}
}

func approvePlan(t *testing.T, r *Relay, c ChangeView) {
	t.Helper()
	if got := roleJSON[ChangeView](t, r, "change", "apply", c.ID); got.Status != "pending_approval" {
		t.Fatal(got)
	}
	if err := r.Apply(Action{Action: "approveChange", ChangeID: c.ID}); err != nil {
		t.Fatal(err)
	}
	if got := roleJSON[ChangeView](t, r, "change", "status", c.ID); got.Status != "applied" {
		t.Fatal(got)
	}
}

func TestRoleCLILifecycle(t *testing.T) {
	r, _ := roleRelay(t)
	data, err := roleCLI(t, r, `{"name":"翻译","executor":"oi","whenToUse":"日语邮件","instructions":"保留订单号"}`, "role", "create", "translate", "--from-stdin", "--plan")
	var c ChangeView
	if err != nil || json.Unmarshal([]byte(data), &c) != nil {
		t.Fatal(err, data)
	}
	approvePlan(t, r, c)
	for _, op := range []string{"disable", "enable", "delete"} {
		v := roleJSON[RoleView](t, r, "role", "show", "translate")
		if v.Instructions != "保留订单号" || v.Approval != "manual" || v.Available != (op != "enable") {
			t.Fatal(v)
		}
		approvePlan(t, r, roleJSON[ChangeView](t, r, "role", op, "translate", "--plan", "--if-revision", v.Revision))
	}
	if got := roleJSON[[]RoleView](t, r, "role", "list"); len(got) != 1 || got[0].ID != "review" {
		t.Fatal(got)
	}
	for _, args := range [][]string{{"role", "update", "review", "--effort", "low"}, {"role", "update", "review", "--caller", "on", "--plan"}, {"change", "approve", newID()}, {"access", "set", "oi", "--caller", "on", "--executor", "off", "--plan"}, {"--remote", "work", "role", "list"}} {
		if _, err = roleCLI(t, r, "", args...); err == nil {
			t.Fatal("unexpected success", args)
		}
	}
}

func TestAccessPlanCannotMutateLiveLauncherOrReuseSecrets(t *testing.T) {
	r, _ := roleRelay(t)
	root := t.TempDir()
	plan := func(patch map[string]any) ChangeView {
		t.Helper()
		body, err := json.Marshal(patch)
		if err != nil {
			t.Fatal(err)
		}
		data, err := roleCLI(t, r, string(body), "access", "set", "local-check", "--from-stdin", "--plan")
		var c ChangeView
		if err != nil || json.Unmarshal([]byte(data), &c) != nil {
			t.Fatal(err, data)
		}
		return c
	}
	approvePlan(t, r, plan(map[string]any{"name": "Check", "command": os.Args[0], "args": []string{"-test.run=^TestRoleFixtureProcess$"}, "projects": []string{root}, "executor": "on"}))
	other := t.TempDir()
	c := plan(map[string]any{"args": []string{"new"}, "projects": []string{other}})
	read := func() Route {
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.routes["local-check"]
	}
	prev := read()
	if !prev.allowsDirectory(root) || prev.allowsDirectory(other) || prev.Args[0] == "new" {
		t.Fatal("plan changed the live route", prev)
	}
	if _, err := roleCLI(t, r, "", "access", "editor", "zed", "--routes", "local-check", "--plan"); err == nil {
		t.Fatal("editor bypassed project restriction")
	}
	approvePlan(t, r, c)
	if !read().allowsDirectory(other) || read().Args[0] != "new" {
		t.Fatal("changes missing")
	}
	secret := "private-value"
	if err := r.Apply(Action{Action: "update", Agent: prev.ID, Route: &RouteDraft{ID: prev.ID, Name: prev.Name, Command: prev.Command, Args: prev.Args, Env: map[string]*string{"EXAMPLE": &secret}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := roleCLI(t, r, `{"args":["different"]}`, "access", "set", prev.ID, "--from-stdin", "--plan"); err == nil {
		t.Fatal("existing credentials would be passed to a modified launcher")
	}
	if out, err := roleCLI(t, r, "", "access", "show", prev.ID); err != nil || strings.Contains(out, secret) || strings.Contains(out, "-test.run") {
		t.Fatal("unexpected launcher details", out, err)
	}
}

func TestAccessDiscoveryBeforeActivation(t *testing.T) {
	r, path := roleRelay(t)
	enableAgent(t, r, "oi", false)
	v := roleJSON[accessInfo](t, r, "access", "probe", "oi", "--as", "executor")
	if !v.Available || v.Executor || v.Options != nil {
		t.Fatalf("discovery should not start disabled executors: %+v", v)
	}
	caller := roleJSON[accessInfo](t, r, "access", "probe", "gemini", "--as", "caller")
	if caller.SkillID != "gemini" {
		t.Fatal(caller)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("probe sent a task")
	}
}

func TestCallerOverridesAndStaleSkillPlan(t *testing.T) {
	r, _ := roleRelay(t)
	home, _ := os.UserHomeDir()
	dir := filepath.Join(home, ".cc-switch")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"geminiConfigDir":"~/moved"}`), 0600); err != nil {
		t.Fatal(err)
	}
	before := roleJSON[accessInfo](t, r, "access", "show", "gemini")
	if before.Caller {
		t.Fatal(before)
	}
	c := roleJSON[ChangeView](t, r, "access", "set", "gemini", "--caller", "on", "--if-revision", before.Revision, "--plan")
	dest := filepath.Join(home, "moved", "skills", "acp-delegate")
	if err := os.MkdirAll(dest, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dest, "SKILL.md"), []byte("local"), 0600); err != nil {
		t.Fatal(err)
	}
	after := roleJSON[accessInfo](t, r, "access", "show", "gemini")
	if !after.Caller || after.Revision == before.Revision {
		t.Fatal(after)
	}
	if got := roleJSON[ChangeView](t, r, "change", "apply", c.ID); got.Status != "conflict" {
		t.Fatal(got)
	}
}

func TestRoleSelectionRespectsProjectScope(t *testing.T) {
	r, marker := roleRelay(t)
	root := t.TempDir()
	data, _ := json.Marshal(map[string][]string{"projects": {root}})
	out, err := roleCLI(t, r, string(data), "access", "set", "oi", "--from-stdin", "--plan")
	var c ChangeView
	if err != nil || json.Unmarshal([]byte(out), &c) != nil {
		t.Fatal(err, out)
	}
	approvePlan(t, r, c)
	if roleJSON[[]RoleView](t, r, "role", "list")[0].Available {
		t.Fatal("listed role outside its project")
	}
	if _, err = roleCLI(t, r, "", "run", "--role", "review", "--async", "--", "outside"); err == nil {
		t.Fatal("accepted task outside project")
	}
	if _, err = os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("sent task outside project")
	}
	if out, err = roleCLI(t, r, "", "run", "--role", "review", "--cwd", root, "--", "inside"); err != nil || strings.TrimSpace(out) != "review complete" {
		t.Fatal(out, err)
	}
}

func TestSelectOptionMetadata(t *testing.T) {
	raw := `{
		"configOptions":[
			{"id":"model","type":"select","currentValue":"m","options":[
				{"group":"group","name":"Group","options":[{"value":"m","name":"  Mod\u202eel\tOne ","description":" fir\u2066st\nline\u0000 "},{"value":" bad"}]},
				{"value":"m","name":"Ignored"},
				{"value":"n","name":"` + strings.Repeat("界", 54) + `","description":"` + strings.Repeat("界", 171) + `"}
			]},
			{"id":"effort","type":"select","currentValue":"low","options":[{"value":"low","name":"Low","description":"Fast"}]},
			{"id":"sandbox","category":"mode","type":"select","currentValue":"read","options":[
				{"value":"read","name":"Read only"},{"value":"write","description":"Can edit"}
			]}
		],
		"modes":{"currentModeId":"write","availableModes":[
			{"id":"write","name":" Edit ","description":"Ignored"},
			{"id":"read","name":"Ignored","description":" View files "},
			{"id":"read","description":"Duplicate"},
			{"id":"extra","name":"Ignore me"}
		]}
	}`
	var cfg sessionConfig
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatal(err)
	}
	got := cfg.capabilities()
	if got.Current != (SessionSettings{Model: "m", Effort: "low", Mode: "read"}) || !slices.Equal(got.Models, []string{"m", "n"}) || !slices.Equal(got.Efforts, []string{"low"}) || !slices.Equal(got.Modes, []string{"read", "write"}) {
		t.Fatalf("changed select values: %+v", got)
	}
	if !slices.Equal(got.ModelOptions, []SelectOption{{"m", "Model One", "first line"}, {"n", strings.Repeat("界", 26), strings.Repeat("界", 66)}}) ||
		!slices.Equal(got.EffortOptions, []SelectOption{{"low", "Low", "Fast"}}) ||
		!slices.Equal(got.ModeOptions, []SelectOption{{"read", "Read only", "View files"}, {"write", "Edit", "Can edit"}}) {
		t.Fatalf("unexpected metadata: %+v", got)
	}
	empty, err := json.Marshal(sessionConfig{}.capabilities())
	if err != nil || !strings.Contains(string(empty), `"models":[],"efforts":[],"modes":[]`) || bytes.Contains(empty, []byte("Options")) {
		t.Fatalf("empty capability fields: %s %v", empty, err)
	}
}

// pi-acp publishes its thinking selector twice for old and new ACP clients.
const piSession = `{
	"sessionId":"s",
	"configOptions":[
		{"type":"select","id":"model","category":"model","currentValue":"a","options":[{"value":"a"},{"value":"b"}]},
		{"type":"select","id":"thought_level","category":"thought_level","currentValue":"low","options":[
			{"value":"low","name":"Thinking: low"},{"value":"xhigh","name":"Thinking: xhigh"}]}
	],
	"modes":{"currentModeId":"low","availableModes":[
		{"id":"low","name":"Thinking: low"},{"id":"xhigh","name":"Thinking: xhigh"}]}
}`

func TestThinkingLevelsMirroredAsLegacyModes(t *testing.T) {
	var sent bytes.Buffer
	d := delegate{in: bufio.NewReader(strings.NewReader("")), out: json.NewEncoder(&sent)}
	opts, err := d.configure("s", json.RawMessage(piSession), SessionSettings{})
	if err != nil || opts.Current != (SessionSettings{Model: "a", Effort: "low"}) || len(opts.Modes) != 0 || len(opts.ModeOptions) != 0 ||
		!slices.Equal(opts.Efforts, []string{"low", "xhigh"}) || opts.EffortOptions[1].Name != "Thinking: xhigh" {
		t.Fatalf("unexpected Pi options: %+v %v", opts, err)
	}
	for _, mode := range []string{"low", "xhigh"} {
		if _, err := d.configure("s", json.RawMessage(piSession), SessionSettings{Mode: mode}); err == nil || sent.Len() != 0 {
			t.Fatalf("accepted thinking level as mode %q: %s", mode, sent.String())
		}
	}
	// Model changes can replace the entire set of thinking levels without
	// re-sending the legacy list. The old list must not resurface as modes.
	const options = `[{"type":"select","id":"model","currentValue":"b"},{"type":"select","id":"thought_level","currentValue":"medium","options":[{"value":"medium"},{"value":"high"}]}]`
	replies := `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"current_mode_update","currentModeId":"medium"}}}
{"jsonrpc":"2.0","id":1,"result":{"configOptions":` + options + `}}
{"jsonrpc":"2.0","id":2,"result":{"configOptions":` + strings.Replace(options, `"medium"`, `"high"`, 1) + `}}
`
	d.in.Reset(strings.NewReader(replies))
	want := SessionSettings{Model: "b", Effort: "high"}
	got, err := d.configure("s", json.RawMessage(piSession), want)
	if err != nil || got.Current != want || len(got.Modes) != 0 || len(got.ModeOptions) != 0 ||
		!strings.Contains(sent.String(), `"configId":"thought_level"`) || strings.Contains(sent.String(), "session/set_mode") {
		t.Fatalf("thinking change: %+v %v, sent %s", got, err, sent.String())
	}
}

func TestIndependentSessionModesAlongsideThinking(t *testing.T) {
	for name, raw := range map[string]string{
		"distinct labels": strings.Replace(piSession, `"id":"low","name":"Thinking: low"`, `"id":"low","name":"Limited access"`, 1),
		"partial overlap": strings.Replace(piSession, `"id":"xhigh"`, `"id":"write"`, 1),
		"explicit mode":   strings.Replace(piSession, `"configOptions":[`, `"configOptions":[{"id":"sandbox","category":"mode","type":"select","currentValue":"low","options":[{"value":"low"},{"value":"xhigh"}]},`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			cfg, err := newConfiguration("s", json.RawMessage(raw), SessionSettings{})
			if err != nil {
				t.Fatal(err)
			}
			got := cfg.cfg.capabilities()
			if got.Current.Mode != "low" || len(got.Modes) != 2 || got.Current.Effort != "low" {
				t.Fatalf("lost independent mode: %+v", got)
			}
			if name == "explicit mode" && got.ModeOptions[0].Name != "" {
				t.Fatalf("used thinking metadata for a separate mode: %+v", got.ModeOptions)
			}
		})
	}
}

func TestLegacyModeConfiguration(t *testing.T) {
	const modes = `{"currentModeId":"plan","availableModes":[{"id":"plan","name":"Plan"},{"id":"read","name":" Read ","description":"Review\nfiles"}]}`
	initial := json.RawMessage(`{"modes":` + modes + `}`)
	want := SessionSettings{Mode: "read"}
	const update = `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"current_mode_update","currentModeId":"read"}}}` + "\n"
	const empty = `{"jsonrpc":"2.0","id":1,"result":{}}` + "\n"
	for _, tc := range []struct {
		name, replies string
		ok            bool
	}{
		{"result", `{"jsonrpc":"2.0","id":1,"result":{"modes":` + strings.Replace(modes, "plan", "read", 1) + `}}` + "\n", true},
		{"notification", update + empty, true},
		{"other-session", strings.Replace(update, `"s"`, `"other"`, 1) + empty, false},
		{"missing", empty, false},
		{"mismatch", `{"jsonrpc":"2.0","id":1,"result":{"modes":` + modes + `}}` + "\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var sent bytes.Buffer
			d := delegate{in: bufio.NewReader(strings.NewReader(tc.replies)), out: json.NewEncoder(&sent)}
			before, err := d.configure("s", initial, SessionSettings{})
			if err != nil || before.Current.Mode != "plan" || !slices.Equal(before.Modes, []string{"plan", "read"}) || !slices.Equal(before.ModeOptions, []SelectOption{{"plan", "Plan", ""}, {"read", "Read", "Review files"}}) {
				t.Fatalf("legacy capabilities: %+v %v", before, err)
			}
			if _, err := d.configure("s", initial, SessionSettings{Mode: "unknown"}); err == nil || sent.Len() != 0 {
				t.Fatal("sent unsupported mode")
			}
			got, err := d.configure("s", initial, want)
			if (err == nil) != tc.ok || (got.Current == want) != tc.ok {
				t.Fatalf("mode verification: %+v %v", got, err)
			}
			var req message
			var params map[string]string
			if json.Unmarshal(sent.Bytes(), &req) != nil || req.Method != "session/set_mode" || json.Unmarshal(req.Params, &params) != nil || len(params) != 2 || params["sessionId"] != "s" || params["modeId"] != "read" {
				t.Fatalf("unexpected RPC: %s", sent.String())
			}
		})
	}
}

func TestLegacyModesAcrossConfigChanges(t *testing.T) {
	start := json.RawMessage(`{"configOptions":[{"id":"model","type":"select","currentValue":"a","options":[{"value":"b"}]}]}`)
	replies := `{"jsonrpc":"2.0","id":1,"result":{"configOptions":[{"id":"model","type":"select","currentValue":"b"},{"id":"effort","type":"select","currentValue":"low","options":[{"value":"high"}]}],"modes":{"currentModeId":"plan","availableModes":[{"id":"read","name":"Read"}]}}}
{"jsonrpc":"2.0","id":2,"result":{"currentModeId":"read"}}
{"jsonrpc":"2.0","id":3,"result":{"configOptions":[{"id":"model","type":"select","currentValue":"b"},{"id":"effort","type":"select","currentValue":"high"}]}}
`
	want := SessionSettings{Model: "b", Mode: "read", Effort: "high"}
	d := delegate{in: bufio.NewReader(strings.NewReader(replies)), out: json.NewEncoder(io.Discard)}
	got, err := d.configure("s", start, want)
	if err != nil || got.Current != want || !slices.Equal(got.ModeOptions, []SelectOption{{"read", "Read", ""}}) {
		t.Fatalf("legacy mode lost: %+v %v", got, err)
	}
	changed := strings.Replace(replies, `{"jsonrpc":"2.0","id":3`, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"current_mode_update","currentModeId":"plan"}}}
{"jsonrpc":"2.0","id":3`, 1)
	d.in.Reset(strings.NewReader(changed))
	d.next = 0
	if got, err := d.configure("s", start, want); err == nil || got.Current.Mode != "plan" {
		t.Fatalf("missed mode change during effort selection: %+v %v", got, err)
	}
}

func applyRolePlan(t *testing.T, r *Relay, status string, args ...string) ChangeView {
	t.Helper()
	plan := roleJSON[ChangeView](t, r, append(args, "--plan")...)
	pending := status == "pending_approval"
	if plan.Status != "planned" || plan.NeedsApproval != pending {
		t.Fatalf("unexpected plan for %v: %+v", args, plan)
	}
	got := roleJSON[ChangeView](t, r, "change", "apply", plan.ID)
	if got.Status != status || got.NeedsApproval != pending {
		t.Fatalf("unexpected application for %v: %+v", args, got)
	}
	return got
}

func TestUnlockedRoleLifecycle(t *testing.T) {
	r, _ := roleRelay(t)
	if r.Snapshot().RoleEditUnlockedUntil != nil {
		t.Fatal("unlocked on startup")
	}
	for _, seconds := range []int{-1, 901} {
		if err := r.Apply(Action{Action: "unlockRoleEdits", DurationSeconds: seconds}); err == nil || r.Snapshot().RoleEditUnlockedUntil != nil {
			t.Fatalf("accepted invalid duration %d", seconds)
		}
	}
	before := time.Now()
	if err := r.Apply(Action{Action: "unlockRoleEdits"}); err != nil {
		t.Fatal(err)
	}
	until := r.Snapshot().RoleEditUnlockedUntil
	if until == nil || until.Location() != time.UTC || until.Before(before.Add(15*time.Minute)) || until.After(time.Now().Add(15*time.Minute)) {
		t.Fatalf("unexpected default unlock: %v", until)
	}
	*until = time.Time{}
	for _, args := range [][]string{
		{"role", "create", "inspect", "--name", "Inspect", "--when", "inspect", "--executor", "oi"},
		{"role", "update", "inspect", "--approval", "caller"},
		{"role", "disable", "inspect"},
		{"role", "enable", "inspect"},
		{"role", "delete", "inspect"},
	} {
		got := applyRolePlan(t, r, "applied", args...)
		if !slices.ContainsFunc(r.Snapshot().Changes, func(c ChangeView) bool { return c.ID == got.ID && c.Status == "applied" }) {
			t.Fatalf("missing applied change: %+v", got)
		}
	}
	if len(r.Snapshot().Roles) != 1 {
		t.Fatal("role not deleted")
	}
	applyRolePlan(t, r, "pending_approval", "access", "set", "oi", "--executor", "off")
	applyRolePlan(t, r, "pending_approval", "access", "set", "gemini", "--caller", "on")
	applyRolePlan(t, r, "pending_approval", "access", "editor", "zed", "--routes", "oi")
	if err := r.Apply(Action{Action: "lockRoleEdits"}); err != nil || r.Snapshot().RoleEditUnlockedUntil != nil {
		t.Fatal("failed to lock", err)
	}
}

func TestUnlockDoesNotGrantAutoApproval(t *testing.T) {
	r, _ := roleRelay(t)
	if err := r.Apply(Action{Action: "unlockRoleEdits"}); err != nil {
		t.Fatal(err)
	}
	create := applyRolePlan(t, r, "pending_approval", "role", "create", "inspect", "--name", "Inspect", "--when", "inspect", "--executor", "oi", "--approval", "auto")
	update := applyRolePlan(t, r, "pending_approval", "role", "update", "review", "--approval", "auto")
	if !create.AutoApproval || !update.AutoApproval {
		t.Fatal("unmarked auto grant", create, update)
	}
	if err := r.Apply(Action{Action: "approveChange", ChangeID: update.ID}); err != nil {
		t.Fatal(err)
	}
	for _, patch := range [][]string{{"--instructions", "new task"}, {"--mode", "write"}, {"--executor", "antigravity"}, {"--when", "always"}, {"--model", "small"}} {
		change := applyRolePlan(t, r, "pending_approval", "role", "update", "review", patch[0], patch[1])
		if !change.AutoApproval {
			t.Fatalf("unmarked auto edit: %+v", change)
		}
	}
	v := r.Snapshot().Roles[0].Role
	v.AllowTuning = true
	if err := r.Apply(Action{Action: "saveRole", Role: &v, Revision: v.Revision}); err != nil {
		t.Fatal(err)
	}
	tune := applyRolePlan(t, r, "applied", "role", "update", "review", "--model", "small", "--effort", "low")
	disable := applyRolePlan(t, r, "applied", "role", "disable", "review")
	enable := applyRolePlan(t, r, "pending_approval", "role", "enable", "review")
	if tune.AutoApproval || disable.AutoApproval || !enable.AutoApproval {
		t.Fatal("incorrect auto flags", tune, disable, enable)
	}
	if v := r.Snapshot().Roles[0]; v.Approval != "auto" || v.Enabled {
		t.Fatalf("unexpected role state: %+v", v)
	}
	if downgrade := applyRolePlan(t, r, "applied", "role", "update", "review", "--approval", "manual"); downgrade.AutoApproval {
		t.Fatal("downgrade marked as an auto grant", downgrade)
	}
	if err := r.Apply(Action{Action: "approveChange", ChangeID: create.ID}); err != nil {
		t.Fatal(err)
	}
	if deleted := applyRolePlan(t, r, "applied", "role", "delete", "inspect"); deleted.AutoApproval {
		t.Fatal("deletion marked as an auto grant", deleted)
	}
}

func TestRoleUnlockRequiredAtPlanAndApply(t *testing.T) {
	r, _ := roleRelay(t)
	plan := func(unlocked bool) ChangeView {
		t.Helper()
		c := roleJSON[ChangeView](t, r, "role", "disable", "review", "--plan")
		if c.NeedsApproval == unlocked {
			t.Fatalf("unexpected approval requirement: %+v", c)
		}
		return c
	}
	pending := func(c ChangeView) {
		t.Helper()
		got := roleJSON[ChangeView](t, r, "change", "apply", c.ID)
		if !got.NeedsApproval || got.Status != "pending_approval" || !r.Snapshot().Roles[0].Enabled {
			t.Fatalf("unexpected application: %+v", got)
		}
	}
	pre := plan(false)
	before := time.Now()
	if err := r.Apply(Action{Action: "unlockRoleEdits", DurationSeconds: 60}); err != nil {
		t.Fatal(err)
	}
	if until := r.Snapshot().RoleEditUnlockedUntil; until == nil || until.Before(before.Add(time.Minute)) || until.After(time.Now().Add(time.Minute)) {
		t.Fatalf("unexpected custom unlock: %v", until)
	}
	pending(pre)
	locked := plan(true)
	old := plan(true)
	if err := r.Apply(Action{Action: "lockRoleEdits"}); err != nil {
		t.Fatal(err)
	}
	pending(locked)
	if err := r.Apply(Action{Action: "unlockRoleEdits"}); err != nil {
		t.Fatal(err)
	}
	pending(old)
	renewed := plan(true)
	if err := r.Apply(Action{Action: "unlockRoleEdits"}); err != nil {
		t.Fatal(err)
	}
	pending(renewed)
	expired := plan(true)
	r.mu.Lock()
	r.roleEditUnlockedUntil = time.Now().Add(-time.Second)
	r.mu.Unlock()
	if r.Snapshot().RoleEditUnlockedUntil != nil {
		t.Fatal("expired unlock still visible")
	}
	pending(expired)
}

func TestApproveAllChanges(t *testing.T) {
	r, _ := roleRelay(t)
	queue := func(args ...string) string {
		t.Helper()
		return applyRolePlan(t, r, "pending_approval", args...).ID
	}
	late := queue("role", "update", "review", "--name", "Late")
	first := queue("role", "update", "review", "--name", "First")
	a := queue("role", "create", "one", "--name", "Same", "--when", "inspect", "--executor", "oi")
	b := queue("role", "create", "two", "--name", "Same", "--when", "inspect", "--executor", "oi")
	editor := queue("access", "editor", "zed", "--routes", "oi")
	caller := queue("access", "set", "gemini", "--caller", "on")
	executor := queue("access", "set", "antigravity", "--executor", "on")
	stale := queue("role", "delete", "review")
	planned := roleJSON[ChangeView](t, r, "role", "disable", "review", "--plan")
	// Force an order different from submission order and a tie where
	// the first commit wins the unique name and the second one fails.
	now := time.Now().UTC()
	r.mu.Lock()
	for i, id := range []string{first, late, a, b, editor, caller, executor} {
		r.changes[id].Created = now.Add(time.Duration(i-7) * time.Second)
	}
	r.changes[b].Created = r.changes[a].Created
	r.changes[stale].expires = now.Add(-time.Second)
	r.mu.Unlock()
	for _, ids := range [][]string{nil, {first, stale}, {first, newID()}, {first, first}, {first, planned.ID}, {first, editor}} {
		err := r.Apply(Action{Action: "approveAllChanges", ChangeIDs: ids})
		if err == nil || (slices.Contains(ids, editor) && err.Error() != "editor changes must be reviewed and approved individually") {
			t.Fatalf("invalid batch %v: %v", ids, err)
		}
		if got := roleJSON[ChangeView](t, r, "change", "status", first); got.Status != "pending_approval" || r.Snapshot().Roles[0].Name != "Review" {
			t.Fatalf("partial batch commit: %+v", got)
		}
	}
	if err := r.Apply(Action{Action: "approveAllChanges", ChangeIDs: []string{executor, caller, b, a, late, first}}); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{first: "applied", late: "conflict", min(a, b): "applied", max(a, b): "failed", editor: "pending_approval", caller: "applying", executor: "applied"}
	view := r.Snapshot()
	for _, c := range view.Changes {
		if c.Status != want[c.ID] || (c.Error != "") != (c.Status == "conflict" || c.Status == "failed") {
			t.Fatalf("unexpected batch result: %+v, want %q", c, want[c.ID])
		}
		delete(want, c.ID)
	}
	if len(want) != 0 || roleJSON[RoleView](t, r, "role", "show", "review").Name != "First" || roleJSON[ChangeView](t, r, "change", "status", planned.ID).Status != "planned" {
		t.Fatalf("incomplete or out-of-order batch: %+v, missing %v", view.Changes, want)
	}
	if err := r.Apply(Action{Action: "approveAllChanges"}); err == nil || err.Error() != "no pending changes to approve" {
		t.Fatalf("unexpected empty batch error: %v", err)
	}
}

func TestLocalAccessResourceConflicts(t *testing.T) {
	r, _ := roleRelay(t)
	caller := func(id string) string {
		t.Helper()
		return applyRolePlan(t, r, "pending_approval", "access", "set", id, "--caller", "on").ID
	}
	approve := func(id string) {
		t.Helper()
		if err := r.Apply(Action{Action: "approveChange", ChangeID: id}); err != nil {
			t.Fatal(err)
		}
	}
	status := func(id, want string) {
		t.Helper()
		got := roleJSON[ChangeView](t, r, "change", "status", id)
		if got.Status != want || want == "conflict" && got.Error != "another change to this tool or shared skill directory is already applying" {
			t.Fatalf("want %s, got %+v", want, got)
		}
	}
	previous := caller("gemini")
	approve(previous)
	same := caller("gemini")
	first, second := caller("codex"), caller("pi")
	next := applyRolePlan(t, r, "pending_approval", "role", "disable", "review")
	r.mu.Lock()
	r.changes[first].Created = r.changes[second].Created.Add(-time.Second)
	r.mu.Unlock()
	if err := r.Apply(Action{Action: "approveAllChanges", ChangeIDs: []string{second, same, first, next.ID}}); err != nil {
		t.Fatal(err)
	}
	status(previous, "applying")
	status(same, "conflict")
	status(first, "applying")
	status(second, "conflict")
	status(next.ID, "applied")
	later := caller("pi")
	if err := r.Apply(Action{Action: "approveAllChanges", ChangeIDs: []string{later}}); err != nil {
		t.Fatal(err)
	}
	status(later, "conflict")
	if err := r.Apply(Action{Action: "completeChange", ChangeID: first}); err != nil {
		t.Fatal(err)
	}
	approve(caller("pi"))
	editor := func() string {
		return applyRolePlan(t, r, "pending_approval", "access", "editor", "zed", "--routes", "oi").ID
	}
	approve(editor())
	duplicate := editor()
	if err := r.Apply(Action{Action: "approveChange", ChangeID: duplicate}); err == nil {
		t.Fatal("approved concurrent editor changes")
	}
	status(duplicate, "conflict")
}

func optionProbeRelay(t *testing.T) *Relay {
	t.Helper()
	t.Setenv("ROLE_FIXTURE", "yes")
	t.Setenv("ROLE_PROBE_STARTS", filepath.Join(t.TempDir(), "starts"))
	r := setupRelay(t, os.Args[0], "-test.run=^TestRoleFixtureProcess$")
	enableAgent(t, r, "oi", true)
	// These tests call Apply directly. Stop the accept loop so wg.Wait
	// joins just the probes, including any superseded ones.
	if err := r.listener.Close(); err != nil {
		t.Fatal(err)
	}
	r.wg.Wait()
	return r
}

func checkOptionProbe(t *testing.T, r *Relay, requested, current, mode string, starts int) {
	t.Helper()
	r.wg.Wait()
	got := r.sessionOptions()["oi"]
	if p := r.optionProbes["oi"]; p == nil || p.State != "ok" || r.probing["oi"] != nil ||
		got.RequestedModel != requested || got.Current.Model != current || got.Current.Mode != mode {
		t.Fatalf("probe %+v, options %+v", p, got)
	}
	data, err := os.ReadFile(os.Getenv("ROLE_PROBE_STARTS"))
	if err != nil || len(data) != starts {
		t.Fatalf("got %d process starts, want %d: %v", len(data), starts, err)
	}
}

func TestProbeOptionsModelCache(t *testing.T) {
	r := optionProbeRelay(t)
	probe := func(model string, force bool, requested, current, mode string, starts int) {
		t.Helper()
		if err := r.Apply(Action{Action: "probeOptions", Agent: "oi", Model: model, Force: force}); err != nil {
			t.Fatal(err)
		}
		checkOptionProbe(t, r, requested, current, mode, starts)
		if got := r.optionProbes["oi"].Model; got != model {
			t.Fatalf("option status model %q, want %q", got, model)
		}
	}
	probe("", false, "", "small", "plan", 1)
	probe("large", false, "large", "large", "plan", 2)
	probe("small", false, "", "small", "plan", 2) // reported default, provenance intact
	probe("small", true, "small", "small", "plan", 3)
	probe("", false, "", "small", "plan", 3)
	probe("large", false, "large", "large", "plan", 3)
	probe("small", false, "small", "small", "plan", 3)
	t.Setenv("ROLE_READ_ONLY", "yes")
	probe("large", true, "large", "large", "read-only", 4)
	probe("small", false, "small", "small", "plan", 4)
	probe("large", false, "large", "large", "read-only", 4)
}

func TestOptionProbePreservesHandshake(t *testing.T) {
	r := optionProbeRelay(t)
	r.probes["oi"] = &Probe{State: "ok", Detail: "ready"}
	check := func(handshake, state, model string) {
		t.Helper()
		for _, a := range r.Snapshot().Agents {
			if a.ID == "oi" {
				if a.Probe == nil || a.Probe.State != handshake || a.Probe.Model != "" ||
					a.OptionProbe == nil || a.OptionProbe.State != state || a.OptionProbe.Model != model {
					t.Fatalf("handshake %+v, option probe %+v", a.Probe, a.OptionProbe)
				}
				return
			}
		}
		t.Fatal("executor missing from snapshot")
	}

	conn := blockOptionProbe(t, r)
	check("ok", "checking", "large")
	if _, err := conn.Write([]byte{1}); err != nil {
		t.Fatal(err)
	}
	r.wg.Wait()
	check("ok", "ok", "large")
	if err := r.Apply(Action{Action: "probeOptions", Agent: "oi", Model: "unsupported"}); err != nil {
		t.Fatal(err)
	}
	r.wg.Wait()
	check("ok", "failed", "unsupported")

	r.probes["oi"] = &Probe{State: "failed", Detail: "unavailable"}
	if err := r.Apply(Action{Action: "probeOptions", Agent: "oi", Model: "large"}); err != nil {
		t.Fatal(err)
	}
	check("failed", "ok", "large")
	checkOptionProbe(t, r, "large", "large", "plan", 2)
}

func TestOptionProbeWorkerLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Hold each worker inside sessionProbe even after cancellation. Route
		// reservations alone would allow all eight to enter concurrently.
		entered := make(chan struct{}, 8)
		release := make(chan struct{})
		defer close(release)
		r := &Relay{
			ctx:    t.Context(),
			routes: map[string]Route{"oi": {ID: "oi", Command: "fixture", Enabled: true}},
			locate: func(string) string {
				entered <- struct{}{}
				<-release
				return ""
			},
		}
		for i := range 8 {
			if err := r.Apply(Action{Action: "probeOptions", Agent: "oi", Model: fmt.Sprint(i)}); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
			if got, want := len(entered), min(i+1, 4); got != want {
				t.Fatalf("after request %d, %d workers entered, want %d", i, got, want)
			}
		}
		// Only the latest request should still be waiting. Release a second
		// slot to catch any superseded waiter that starts after cancellation.
		for range 2 {
			release <- struct{}{}
			synctest.Wait()
			if got := len(entered); got != 5 {
				t.Fatalf("got %d worker starts, want four originals and one replacement", got)
			}
		}
	})
}

func TestOptionCacheEvictionAndRevision(t *testing.T) {
	r := &Relay{}
	route := Route{ID: "oi", Revision: "v1"}
	for i := range 8 {
		r.cacheOptions(route, Capabilities{RequestedModel: fmt.Sprint(i)})
	}
	r.cacheOptions(route, Capabilities{RequestedModel: "0"})
	r.cacheOptions(route, Capabilities{RequestedModel: "8"})
	c := r.optionCache["oi"]
	if len(c.entries) != 8 {
		t.Fatalf("cached %d models", len(c.entries))
	}
	for i := range 9 {
		if _, ok := c.lookup("v1", fmt.Sprint(i)); ok != (i != 1) {
			t.Fatalf("unexpected cache presence for model %d: %v", i, ok)
		}
	}
	if _, ok := c.lookup("v2", "8"); ok {
		t.Fatal("reused options from a different route revision")
	}
}

// The fixture connects only after receiving the change to "large". It
// cannot reply until released, and killing it closes its end of the socket.
func blockOptionProbe(t *testing.T, r *Relay) net.Conn {
	t.Helper()
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	t.Setenv("ROLE_PROBE_BARRIER", ln.Addr().String())
	if err := r.Apply(Action{Action: "probeOptions", Agent: "oi", Model: "large"}); err != nil {
		t.Fatal(err)
	}
	if err := ln.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	conn, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	t.Setenv("ROLE_PROBE_BARRIER", "")
	return conn
}

func checkProbeCancelled(t *testing.T, conn net.Conn) {
	t.Helper()
	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	// On Windows, terminating a process closes its open TCP sockets with a
	// connection reset rather than a graceful EOF.
	n, err := conn.Read(make([]byte, 1))
	var netErr net.Error
	if n != 0 || err == nil || (errors.As(err, &netErr) && netErr.Timeout()) {
		t.Fatalf("blocked probe did not exit on cancellation: n=%d err=%v", n, err)
	}
}

func TestProbeOptionsInFlight(t *testing.T) {
	r := optionProbeRelay(t)
	conn := blockOptionProbe(t, r)
	if _, err := r.inspectOptions(&configRequest{ID: "oi"}); err == nil {
		t.Fatal("CLI inspection preempted an operator probe")
	}
	if err := r.Apply(Action{Action: "probeOptions", Agent: "oi", Model: "large"}); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Write([]byte{1}); err != nil {
		t.Fatal(err)
	}
	checkOptionProbe(t, r, "large", "large", "plan", 1)
}

func TestProbeOptionsPreemption(t *testing.T) {
	for _, tc := range []struct {
		name, model   string
		cached, force bool
	}{
		{"switch", "small", false, false},
		{"cache hit", "small", true, false},
		{"force same model", "large", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := optionProbeRelay(t)
			if tc.cached {
				if err := r.Apply(Action{Action: "probeOptions", Agent: "oi", Model: tc.model}); err != nil {
					t.Fatal(err)
				}
				checkOptionProbe(t, r, tc.model, tc.model, "plan", 1)
			}
			conn := blockOptionProbe(t, r)
			if err := r.Apply(Action{Action: "probeOptions", Agent: "oi", Model: tc.model, Force: tc.force}); err != nil {
				t.Fatal(err)
			}
			checkProbeCancelled(t, conn)
			checkOptionProbe(t, r, tc.model, tc.model, "plan", 2)
		})
	}
}

func TestOptionProbeReservations(t *testing.T) {
	r := optionProbeRelay(t)
	for _, state := range []string{"preparing", "checking"} {
		r.probes["oi"] = &Probe{State: state}
		if err := r.Apply(Action{Action: "probeOptions", Agent: "oi", Force: true}); err == nil || err.Error() != "a handshake is already in progress" {
			t.Fatalf("handshake %s: %v", state, err)
		}
	}
	delete(r.probes, "oi")
	_, cli, err := r.reserveProbe("oi", "", false, false)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.cancel()
	if err := r.Apply(Action{Action: "probeOptions", Agent: "oi", Force: true}); err == nil || cli.ctx.Err() != nil {
		t.Fatal("operator preempted a CLI probe")
	}
	delete(r.probing, "oi")
	// Three other routes occupy slots while the operator switches models.
	for i := range 3 {
		r.probing[fmt.Sprint(i)] = &activeProbe{}
	}
	enableAgent(t, r, "antigravity", true)
	conn := blockOptionProbe(t, r)
	if err := r.Apply(Action{Action: "probeOptions", Agent: "antigravity"}); err == nil {
		t.Fatal("admitted a fifth route")
	}
	if err := r.Apply(Action{Action: "probeOptions", Agent: "oi", Model: "small"}); err != nil {
		t.Fatal(err)
	}
	checkProbeCancelled(t, conn)
	checkOptionProbe(t, r, "small", "small", "plan", 2)
}

func TestRouteChangeCancelsOptionProbe(t *testing.T) {
	disabled := false
	for _, change := range []Action{
		{Action: "update", Agent: "oi", Route: &RouteDraft{ID: "oi", Name: "Changed", Command: os.Args[0], Args: []string{"-test.run=^TestRoleFixtureProcess$"}}},
		{Action: "enable", Agent: "oi", Enabled: &disabled},
		{Action: "remove", Agent: "oi"},
	} {
		t.Run(change.Action, func(t *testing.T) {
			r := optionProbeRelay(t)
			if err := r.Apply(Action{Action: "probeOptions", Agent: "oi"}); err != nil {
				t.Fatal(err)
			}
			checkOptionProbe(t, r, "", "small", "plan", 1)
			conn := blockOptionProbe(t, r)
			if err := r.Apply(change); err != nil {
				t.Fatal(err)
			}
			checkProbeCancelled(t, conn)
			r.wg.Wait()
			if _, ok := r.options["oi"]; ok || r.optionCache["oi"] != nil || r.probing["oi"] != nil || r.optionProbes["oi"] != nil || r.probes["oi"] != nil {
				t.Fatal("route change retained session options or probe state")
			}
		})
	}
}

func TestSessionOptionsBudget(t *testing.T) {
	var choices []configChoice
	for i := range 520 {
		choices = append(choices, configChoice{SelectOption: SelectOption{Value: fmt.Sprintf("v%d", i), Name: strings.Repeat("n", 81), Description: strings.Repeat("<", 201)}})
	}
	var cfg sessionConfig
	for _, category := range []string{"model", "thought_level", "mode"} {
		cfg.ConfigOptions = append(cfg.ConfigOptions, sessionOption{ID: category, Type: "select", CurrentValue: json.RawMessage(`"v0"`), Options: choices})
	}
	full := cfg.capabilities()
	full.RequestedModel = "v0"
	for _, options := range [][]SelectOption{full.ModelOptions, full.EffortOptions, full.ModeOptions} {
		if len(options) != 512 || options[511].Value != "v511" || len(options[0].Name) != 80 || len(options[0].Description) != 200 {
			t.Fatal("incorrect per-category limits")
		}
	}
	r := &Relay{options: map[string]Capabilities{}}
	check := func() map[string]Capabilities {
		t.Helper()
		out := r.sessionOptions()
		data, err := json.Marshal(out)
		if err != nil || len(data) > 512<<10 {
			t.Fatalf("snapshot options size %d: %v", len(data), err)
		}
		return out
	}
	for _, count := range []int{2, 5, 20} {
		for i := range count {
			r.options[fmt.Sprintf("r%03d", i)] = full
		}
		out := check()
		if len(out) != count {
			t.Fatalf("lost routes at %d: %d", count, len(out))
		}
		for _, v := range out {
			if !slices.Equal(v.Models, full.Models) || !slices.Equal(v.Modes, full.Modes) || !slices.Equal(v.Efforts, full.Efforts) || v.Current != full.Current || v.RequestedModel != "v0" {
				t.Fatal("lost option IDs")
			}
			for _, options := range [][]SelectOption{v.ModelOptions, v.EffortOptions, v.ModeOptions} {
				if count == 20 {
					if len(options) != 0 {
						t.Fatal("expected plain IDs only")
					}
				} else if len(options) != 512 || options[0].Description != "" || (options[0].Name != "") != (count == 2) || options[0].Value != "v0" {
					t.Fatalf("unexpected metadata at %d routes", count)
				}
			}
		}
	}
	if full.ModelOptions[0].Description == "" || full.ModeOptions[0].Name == "" {
		t.Fatal("mutated cached probe")
	}
	for i := range 128 {
		r.options[fmt.Sprintf("r%03d", i)] = Capabilities{Models: []string{strings.Repeat("<", 256)}, Modes: []string{strings.Repeat("&", 256)}, Efforts: []string{strings.Repeat(">", 256)}}
	}
	if got := check(); len(got) == 0 || len(got) == 128 {
		t.Fatal("unbounded plain IDs or all routes lost")
	}
}

func TestRemoveRoutePrunesCachedOptions(t *testing.T) {
	r, _ := roleRelay(t)
	r.mu.Lock()
	r.options = map[string]Capabilities{"oi": {}, "antigravity": {}}
	r.mu.Unlock()
	if err := r.Apply(Action{Action: "remove", Agent: "antigravity"}); err != nil {
		t.Fatal(err)
	}
	opts := r.Snapshot().Options
	if _, ok := opts["oi"]; !ok || len(opts) != 1 {
		t.Fatal("removed wrong cached options", opts)
	}
}

func TestModernModeRemovalBlocksLegacyFallback(t *testing.T) {
	initial := json.RawMessage(`{
		"configOptions":[
			{"id":"sandbox","category":"mode","type":"select","currentValue":"plan","options":[{"value":"read"}]},
			{"id":"effort","type":"select","currentValue":"low","options":[{"value":"high"}]}
		],
		"modes":{"currentModeId":"plan","availableModes":[{"id":"plan"}]}
	}`)
	const updated = `{"id":"effort","type":"select","currentValue":"high"}`
	for _, replies := range []string{
		`{"jsonrpc":"2.0","id":1,"result":{"configOptions":[` + updated + `]}}` + "\n",
		`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"config_option_update","configOptions":[` + updated + `]}}}
{"jsonrpc":"2.0","id":1,"result":{}}
`,
	} {
		d := delegate{in: bufio.NewReader(strings.NewReader(replies)), out: json.NewEncoder(io.Discard)}
		got, err := d.configure("s", initial, SessionSettings{Mode: "plan", Effort: "high"})
		if err == nil || got.Current.Mode != "" || len(got.Modes) != 0 || got.Current.Effort != "high" {
			t.Fatalf("stale mode after config replacement: %+v %v", got, err)
		}
	}
}

func TestLegacySetModeConsumesConfigOptionUpdates(t *testing.T) {
	initial := json.RawMessage(`{
		"configOptions":[{"id":"model","type":"select","currentValue":"large"},{"id":"effort","type":"select","currentValue":"low"}],
		"modes":{"currentModeId":"plan","availableModes":[{"id":"read"}]}
	}`)
	const changed = `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"config_option_update","configOptions":[{"id":"model","type":"select","currentValue":"small"},{"id":"effort","type":"select","currentValue":"high"}]}}}` + "\n"
	const result = `{"jsonrpc":"2.0","id":1,"result":{"currentModeId":"read"}}` + "\n"
	want := SessionSettings{Mode: "read", Model: "large", Effort: "low"}
	for _, tc := range []struct {
		name, update string
		ok           bool
	}{
		{"same session", changed, false},
		{"other session", strings.Replace(changed, `"s"`, `"other"`, 1), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := delegate{in: bufio.NewReader(strings.NewReader(tc.update + result)), out: json.NewEncoder(io.Discard)}
			got, err := d.configure("s", initial, want)
			if tc.ok {
				if err != nil || got.Current != want {
					t.Fatalf("foreign update accepted: %+v %v", got, err)
				}
			} else if err == nil || got.Current.Model != "small" || got.Current.Effort != "high" || got.Current.Mode != "read" {
				t.Fatalf("configuration drift not detected: %+v %v", got, err)
			}
		})
	}
	// A modern mode introduced by a notification stays authoritative even
	// if another notification drops it before the RPC returns.
	modern := strings.Replace(changed, `"configOptions":[`, `"configOptions":[{"id":"mode","type":"select","currentValue":"read"},`, 1)
	d := delegate{in: bufio.NewReader(strings.NewReader(modern + changed + result)), out: json.NewEncoder(io.Discard)}
	got, err := d.configure("s", initial, SessionSettings{Mode: "read"})
	if err == nil || got.Current.Mode != "" {
		t.Fatalf("stale legacy mode after modern update: %+v %v", got, err)
	}
}

func TestDeepSeekHarnessSharedSkillConflict(t *testing.T) {
	for _, ids := range [][]string{{"deepseek_harness", "codex"}, {"codex", "deepseek_harness"}} {
		t.Run(ids[0]+" first", func(t *testing.T) {
			r, _ := roleRelay(t)
			queue := func(id string) ChangeView {
				return applyRolePlan(t, r, "pending_approval", "access", "set", id, "--caller", "on")
			}
			first, second := queue(ids[0]), queue(ids[1])
			if err := r.Apply(Action{Action: "approveChange", ChangeID: first.ID}); err != nil {
				t.Fatal(err)
			}
			if err := r.Apply(Action{Action: "approveAllChanges", ChangeIDs: []string{second.ID}}); err != nil {
				t.Fatal(err)
			}
			if got := roleJSON[ChangeView](t, r, "change", "status", second.ID); got.Status != "conflict" || !strings.Contains(got.Error, "shared skill") {
				t.Fatal(got)
			}
			if got := roleJSON[ChangeView](t, r, "change", "status", first.ID); got.Status != "applying" {
				t.Fatal(got)
			}
		})
	}
}

func TestLocalApprovalHasOwnExpiry(t *testing.T) {
	r, _ := roleRelay(t)
	c := applyRolePlan(t, r, "pending_approval", "access", "set", "gemini", "--caller", "on")
	r.mu.Lock()
	r.changes[c.ID].expires = time.Now().Add(time.Second)
	r.mu.Unlock()
	start := time.Now()
	if err := r.Apply(Action{Action: "approveChange", ChangeID: c.ID}); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	until := r.changes[c.ID].expires
	if until.Before(start.Add(2*time.Minute)) || until.After(time.Now().Add(2*time.Minute)) {
		t.Fatal("wrong applying deadline", until)
	}
	r.changes[c.ID].expires = time.Now().Add(-time.Second)
	r.expireChanges()
	if r.changes[c.ID] != nil {
		t.Fatal("orphaned write retained")
	}
}

func TestFullSelectRangeAndAccessBudget(t *testing.T) {
	r, _ := roleRelay(t)
	var choices []configChoice
	for i := range 513 {
		choices = append(choices, configChoice{SelectOption: SelectOption{Value: fmt.Sprintf("m%d", i), Name: strings.Repeat("<", 80), Description: strings.Repeat("&", 200)}})
	}
	config := sessionConfig{ConfigOptions: []sessionOption{{ID: "model", Type: "select", CurrentValue: json.RawMessage(`"m0"`), Options: choices}}}
	initial, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	var sent bytes.Buffer
	d := delegate{out: json.NewEncoder(&sent), in: bufio.NewReader(strings.NewReader(`{"jsonrpc":"2.0","id":1,"result":{"configOptions":[{"id":"model","type":"select","currentValue":"m511"}]}}` + "\n"))}
	if _, err := d.configure("s", initial, SessionSettings{Model: "m511"}); err != nil || !strings.Contains(sent.String(), `"value":"m511"`) {
		t.Fatal("option 512 rejected", err)
	}
	sent.Reset()
	if _, err := d.configure("s", initial, SessionSettings{Model: "m512"}); err == nil || sent.Len() != 0 {
		t.Fatal("option 513 accepted")
	}
	full := config.capabilities()
	r.mu.Lock()
	r.options = map[string]Capabilities{"oi": full, "antigravity": full}
	r.mu.Unlock()
	list := roleJSON[[]accessInfo](t, r, "access", "list")
	opts := map[string]Capabilities{}
	for _, item := range list {
		if item.Options != nil {
			opts[item.ID] = *item.Options
		}
	}
	data, err := json.Marshal(opts)
	if err != nil || len(data) > 512<<10 || len(opts) != 2 || len(opts["oi"].Models) != 512 || len(opts["antigravity"].Models) != 512 {
		t.Fatal("access list option budget", len(data), err)
	}
	show := roleJSON[accessInfo](t, r, "access", "show", "oi")
	data, err = json.Marshal(show.Options)
	if err != nil || len(data) > 512<<10 || show.Options == nil || len(show.Options.Models) != 512 {
		t.Fatal("access show option budget", len(data), err)
	}
}

func TestSettingsRejectUnicodeFormatCharacters(t *testing.T) {
	for _, value := range []string{"m\u202e1", "m\u20661", "m\u200b1"} {
		if validSetting(value) {
			t.Fatalf("accepted invisible format in %q", value)
		}
	}
	_, err := parseConfig([]string{"role", "update", "panel", "--members", "one", "--plan"}, nil, io.Discard)
	if err == nil || err.Error() != "members must contain 2 to 8 distinct role IDs" {
		t.Fatal(err)
	}
}

func TestStoredFormatCharacterSettingLoadsButCannotBeSaved(t *testing.T) {
	r, _ := roleRelay(t)
	v := roleJSON[RoleView](t, r, "role", "show", "review").Role
	v.Model = "legacy\u200bmodel"
	old := Relay{settings: t.TempDir() + "/settings", cipher: r.cipher}
	raw, err := json.Marshal(map[string]Role{v.ID: v})
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := old.cipher.SealACPConfig(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := writePrivate(old.settings+".roles", map[string]any{"version": 1, "sealed": sealed}); err != nil {
		t.Fatal(err)
	}
	if err := old.loadRoles(); err != nil || old.roles[v.ID].Model != v.Model {
		t.Fatal("failed to load legacy role", err)
	}
	old.routes = map[string]Route{v.Executor: {ID: v.Executor}}
	if err := old.saveRole(v, v.Revision, false); err == nil || err.Error() != "invalid role session settings" {
		t.Fatal("saved legacy format character", err)
	}
	v.Model = "clean"
	if err := old.saveRole(v, v.Revision, false); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{" leading", "trailing ", "control\x01", strings.Repeat("x", 257)} {
		if validStoredSetting(bad) {
			t.Fatalf("weakened existing storage rule: %q", bad)
		}
	}
}
