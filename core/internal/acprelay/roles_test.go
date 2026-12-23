package acprelay

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// This child has no account, credentials, project files or network access.
// The requested effort only becomes available after a model switch.
func TestRoleFixtureProcess(t *testing.T) {
	if os.Getenv("ROLE_FIXTURE") != "yes" {
		return
	}
	rd, out := bufio.NewReader(os.Stdin), json.NewEncoder(os.Stdout)
	model, effort, mode := "small", "low", "plan"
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
	if !slices.Contains(info.Efforts, "xhigh") {
		t.Fatal(info)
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
