package acprelay

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func saveTestRole(t *testing.T, r *Relay, v Role) Role {
	t.Helper()
	if err := r.Apply(Action{Action: "saveRole", Role: &v, Revision: v.Revision}); err != nil {
		t.Fatal(err)
	}
	return roleJSON[RoleView](t, r, "role", "show", v.ID).Role
}

func groupFixture(t *testing.T, first, second string) (taskCLI, Role, Role, Role) {
	t.Helper()
	cli := localJobs(t)
	enableAgent(t, cli.relay, "antigravity", true)
	a := saveTestRole(t, cli.relay, Role{ID: "left", Name: "Left", Executor: "oi", Approval: first, WhenToUse: "check logic", Instructions: "logic", Enabled: true})
	b := saveTestRole(t, cli.relay, Role{ID: "right", Name: "Right", Executor: "antigravity", Approval: second, WhenToUse: "check tests", Instructions: "tests", Enabled: true})
	g := saveTestRole(t, cli.relay, Role{ID: "panel", Name: "Panel", Members: []string{a.ID, b.ID}, WhenToUse: "review", Instructions: "group", Enabled: true})
	return cli, a, b, g
}

func TestGroupRoleValidationAndStorage(t *testing.T) {
	cli, a, b, g := groupFixture(t, "manual", "caller")
	r := cli.relay
	if !g.IsGroup() || g.Approval != "manual" {
		t.Fatal(g)
	}
	c := saveTestRole(t, r, Role{ID: "extra", Name: "Extra", Executor: "oi", Approval: "manual", Enabled: true, WhenToUse: "check"})
	reject := func(v Role) {
		t.Helper()
		if err := r.Apply(Action{Action: "saveRole", Role: &v, Revision: v.Revision}); err == nil {
			t.Fatalf("accepted invalid role: %+v", v)
		}
	}
	for _, members := range [][]string{
		{a.ID}, {a.ID, b.ID, "c", "d", "e", "f", "g", "h", "i"}, {a.ID, a.ID}, {a.ID, g.ID}, {a.ID, " bad"}, {a.ID, "missing"},
	} {
		v := g
		v.Members = members
		reject(v)
	}
	for _, bad := range []func(*Role){
		func(v *Role) { v.Executor = "oi" }, func(v *Role) { v.Model = "m" }, func(v *Role) { v.Effort = "high" }, func(v *Role) { v.Mode = "read" },
		func(v *Role) { v.AllowTuning = true }, func(v *Role) { v.Approval = "caller" }, func(v *Role) { v.Approval = "auto" },
	} {
		v := g
		bad(&v)
		reject(v)
	}
	nested := c
	nested.Executor, nested.Members = "", []string{a.ID, g.ID}
	reject(nested)
	converted := a
	converted.Executor, converted.Members = "", []string{b.ID, c.ID}
	reject(converted)
	if err := r.Apply(Action{Action: "deleteRole", Role: &a, Revision: a.Revision}); err == nil || !strings.Contains(err.Error(), "used by group role") {
		t.Fatal(err)
	}
	load := Relay{settings: r.settings, cipher: r.cipher}
	if err := load.loadRoles(); err != nil || !slices.Equal(load.roles[g.ID].Members, g.Members) {
		t.Fatal(err, load.roles)
	}
	for _, invalid := range []string{"missing", "nested"} {
		roles := maps.Clone(load.roles)
		if invalid == "missing" {
			delete(roles, a.ID)
		} else {
			roles[a.ID] = converted
		}
		raw, err := json.Marshal(roles)
		if err != nil {
			t.Fatal(err)
		}
		sealed, err := r.cipher.SealACPConfig(raw)
		if err != nil {
			t.Fatal(err)
		}
		check := Relay{settings: t.TempDir() + "/config", cipher: r.cipher}
		if err := writePrivate(check.settings+".roles", map[string]any{"version": 1, "sealed": sealed}); err != nil {
			t.Fatal(err)
		}
		if err := check.loadRoles(); err == nil {
			t.Fatalf("loaded %s members", invalid)
		}
	}
}

func TestGroupRoleCLIAndAutoPolicy(t *testing.T) {
	cli, a, b, g := groupFixture(t, "manual", "caller")
	r := cli.relay
	if err := r.Apply(Action{Action: "unlockRoleEdits"}); err != nil {
		t.Fatal(err)
	}
	applyRolePlan(t, r, "applied", "role", "delete", g.ID)
	create := applyRolePlan(t, r, "applied", "role", "create", g.ID, "--name", g.Name, "--when", "review", "--members", "left,right")
	if _, present := create.After["approval"]; create.AutoApproval || present {
		t.Fatal(create)
	}
	update, err := roleCLI(t, r, `{"members":["right","left"]}`, "role", "update", g.ID, "--from-stdin", "--plan")
	var change ChangeView
	if err != nil || json.Unmarshal([]byte(update), &change) != nil || change.NeedsApproval {
		t.Fatal(err, update)
	}
	if !slices.Equal(change.Before["members"].([]any), []any{"left", "right"}) || !slices.Equal(change.After["members"].([]any), []any{"right", "left"}) {
		t.Fatal(change)
	}
	show := func() RoleView { return roleJSON[RoleView](t, r, "role", "show", g.ID) }
	if !slices.Equal(show().Members, g.Members) {
		t.Fatal("plan mutated the live member list")
	}
	if got := roleJSON[ChangeView](t, r, "change", "apply", change.ID); got.Status != "applied" || !slices.Equal(show().Members, []string{"right", "left"}) {
		t.Fatal(got)
	}
	for _, bad := range []string{`{"members":"left,right"}`, `{"members":[]}`, `{"members":["left"]}`, `{"members":["left","left"]}`, `{"members":["left"," right"]}`, `{"members":["left","right"],"executor":"oi"}`} {
		if _, err := roleCLI(t, r, bad, "role", "update", g.ID, "--from-stdin", "--plan"); err == nil {
			t.Fatal("accepted", bad)
		}
	}
	pre := roleJSON[ChangeView](t, r, "role", "update", g.ID, "--instructions", "stale", "--plan")
	b.Approval = "auto"
	saveTestRole(t, r, b)
	if got := roleJSON[ChangeView](t, r, "change", "apply", pre.ID); got.Status != "conflict" {
		t.Fatalf("auto grant raced plan: %+v", got)
	}
	for _, args := range [][]string{
		{"role", "create", "other", "--name", "Other", "--when", "review", "--members", "left,right"},
		{"role", "update", g.ID, "--instructions", "new instructions"},
		{"role", "update", g.ID, "--members", "left,right"},
	} {
		if got := applyRolePlan(t, r, "pending_approval", args...); !got.AutoApproval || got.After["approval"] != nil || !slices.Equal(got.Affected, []string{b.ID}) {
			t.Fatal(got)
		}
	}
	applyRolePlan(t, r, "applied", "role", "disable", g.ID)
	if got := applyRolePlan(t, r, "pending_approval", "role", "enable", g.ID); !got.AutoApproval || !slices.Equal(got.Affected, []string{b.ID}) {
		t.Fatal(got)
	}
	applyRolePlan(t, r, "applied", "role", "delete", g.ID)
	applyRolePlan(t, r, "applied", "role", "delete", a.ID)
}

func TestGroupAvailabilityAndAtomicAdmission(t *testing.T) {
	cli, _, b, g := groupFixture(t, "auto", "auto")
	r := cli.relay
	show := func() RoleView { return roleJSON[RoleView](t, r, "role", "show", g.ID) }
	reject := func(extra ...string) {
		t.Helper()
		args := append([]string{"run", "--role", g.ID}, extra...)
		if _, err := cli.invoke(append(args, "--", "inspect")...); err == nil {
			t.Fatalf("accepted %v", args)
		}
		if len(r.turns()) != 0 {
			t.Fatal("partial launch")
		}
	}
	if !show().Available {
		t.Fatal("group should be available")
	}
	reject()
	for _, pair := range [][]string{{"--model", "m"}, {"--effort", "high"}, {"--session", "s"}, {"--if-revision", "stale"}, {"--selection", "auto"}, {"--selection", "bad"}} {
		reject("--async", pair[0], pair[1])
	}
	b.Enabled = false
	b = saveTestRole(t, r, b)
	if show().Available {
		t.Fatal("disabled member still available")
	}
	reject("--async")
	b.Enabled = true
	saveTestRole(t, r, b)
	enableAgent(t, r, b.Executor, false)
	if show().Available {
		t.Fatal("disabled executor still available")
	}
	reject("--async")
	enableAgent(t, r, b.Executor, true)
	root := t.TempDir()
	raw, _ := json.Marshal(map[string][]string{"projects": {root}})
	data, err := roleCLI(t, r, string(raw), "access", "set", b.Executor, "--from-stdin", "--plan")
	var c ChangeView
	if err != nil || json.Unmarshal([]byte(data), &c) != nil {
		t.Fatal(err, data)
	}
	approvePlan(t, r, c)
	if show().Available {
		t.Fatal("group selectable outside project")
	}
	for _, v := range roleJSON[[]RoleView](t, r, "role", "list") {
		if v.ID == g.ID && v.Available {
			t.Fatal("group listed outside project")
		}
	}
	reject("--async")
	task := cli.must("run", "--role", g.ID, "--cwd", root, "--async", "--", "inspect")
	if v := cli.must("wait", task.ID); v.Status != "completed" {
		t.Fatal(v)
	}
}

func TestGroupCapacity(t *testing.T) {
	cli, _, _, g := groupFixture(t, "auto", "auto")
	r := cli.relay
	r.mu.Lock()
	r.tasks = map[string]*asyncTask{}
	for range maxActiveTasks - 1 {
		r.tasks[newID()] = &asyncTask{state: "running"}
	}
	r.mu.Unlock()
	if _, err := cli.invoke("run", "--role", g.ID, "--async", "--", "inspect"); err == nil || !strings.Contains(err.Error(), "capacity") || len(r.turns()) != 0 {
		t.Fatal("incorrect admission", err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for id := range r.tasks {
		r.tasks[id].members = make([]*asyncTask, 2)
		break
	}
	if err := r.reserveTaskLocked(1); err == nil {
		t.Fatal("single run ignored active group members")
	}
}

// Both processes block on review. They may both arrive before the first
// wait returns, in which case there is only one permission-set event.
func groupBarrier(t *testing.T, cli taskCLI, id string) taskView {
	t.Helper()
	event := cli.must("wait", id, "--timeout", "5")
	for range 2 {
		if len(event.Members) != 2 || event.Cursor == "" || event.Timeout {
			t.Fatalf("members did not reach the barrier: %+v", event)
		}
		if !slices.ContainsFunc(event.Members, func(m MemberTaskView) bool {
			return m.Status != "approval_required" && m.Status != "awaiting_user"
		}) {
			return event
		}
		event = cli.must("wait", id, "--after", event.Cursor, "--timeout", "5")
	}
	t.Fatalf("unexpected group permission events: %+v", event)
	return taskView{}
}

func desktopRequest(t *testing.T, r *Relay, turnID string) string {
	t.Helper()
	for _, turn := range r.Snapshot().Turns {
		if turn.ID == turnID && turn.Permission != nil && !turn.Permission.Caller {
			return turn.Permission.ID
		}
	}
	t.Fatal("missing desktop request for", turnID)
	return ""
}

func TestGroupParallelReviews(t *testing.T) {
	cli, a, b, g := groupFixture(t, "caller", "caller")
	r := cli.relay
	start := cli.must("run", "--role", g.ID, "--approval", "caller", "--async", "--selection", "auto", "--reason", "parallel review", "--if-revision", g.Revision, "--", "inspect")
	if start.Role == nil || start.Role.State != "starting" || start.Role.Approval != "caller" || start.Role.ID != g.ID || !slices.Equal(start.Role.Members, []RoleCandidate{{a.ID, a.Name, a.Revision}, {b.ID, b.Name, b.Revision}}) || len(start.Members) != 2 || start.Status != "running" {
		t.Fatalf("invalid receipt: %+v", start)
	}
	review := groupBarrier(t, cli, start.ID)
	r.mu.Lock()
	stored := len(r.tasks)
	r.mu.Unlock()
	if stored != 1 {
		t.Fatalf("stored %d tasks", stored)
	}
	if review.Status != "approval_required" || review.Role.State != "verified" || review.Role.Approval != "caller" || review.Tool == nil || review.Expires == nil || review.Cursor == "" || !slices.Contains(review.Choices, "ask") {
		t.Fatal(review)
	}
	requests := []string{review.Members[0].RequestID, review.Members[1].RequestID}
	if requests[0] == requests[1] {
		t.Fatal("duplicate member request IDs")
	}
	for i, m := range review.Members {
		if m.Status != "approval_required" || !validHandle(m.RequestID) || m.Tool == nil || m.Expires == nil || !slices.Contains(m.Choices, "ask") || len(m.Progress) == 0 || m.RoleID != g.Members[i] || m.Role == nil || m.Role.GroupID != g.ID || m.Role.GroupName != g.Name || m.Role.GroupRunID == "" || m.Role.GroupRunID != start.Role.GroupRunID || m.Role.GroupRunID == start.ID || m.TurnID == start.ID || m.Output != nil {
			t.Fatalf("bad member view: %+v", m)
		}
	}
	priority := 0
	if review.Members[1].Expires.Before(*review.Members[0].Expires) {
		priority = 1
	}
	if review.RequestID != requests[priority] || review.MemberRole != g.Members[priority] {
		t.Fatal("wrong priority", review)
	}
	if n := roleJSON[ChangeView](t, r, "role", "disable", g.ID, "--plan").ActiveTasks; n != 1 {
		t.Fatal("group activity count", n)
	}
	if n := roleJSON[ChangeView](t, r, "role", "disable", a.ID, "--plan").ActiveTasks; n != 1 {
		t.Fatal("member activity count", n)
	}
	if n := roleJSON[ChangeView](t, r, "access", "set", b.Executor, "--executor", "off", "--plan").ActiveTasks; n != 1 {
		t.Fatal("executor activity count", n)
	}
	// Answer the lower-priority request first, using only public CLI data.
	actions := []string{"approve", "deny"}
	cli.must(actions[1-priority], start.ID, requests[1-priority])
	if _, err := cli.invoke("approve", start.ID, requests[1-priority]); err == nil {
		t.Fatal("stale request reused")
	}
	remaining := cli.must("wait", start.ID, "--after", review.Cursor, "--timeout", "2")
	if remaining.Timeout || remaining.Cursor == review.Cursor || remaining.RequestID != review.RequestID {
		t.Fatal("missed change to lower-priority request", remaining)
	}
	cli.must(actions[priority], start.ID, review.RequestID)
	if done := cli.must("wait", start.ID, "--after", review.Cursor); done.Status != "completed" || done.Output != nil {
		t.Fatal(done)
	}
	result := cli.must("result", start.ID)
	const combined = "## Left (oi · completed)\n\nallow-1\n\n---\n\n## Right (antigravity · completed)\n\ndeny-1"
	if result.Output == nil || *result.Output != combined {
		t.Fatalf("unexpected combined result: %+v", result)
	}
	for i, want := range []string{"allow-1", "deny-1"} {
		if m := result.Members[i]; m.Output == nil || *m.Output != want || m.Status != "completed" {
			t.Fatal(m)
		}
	}
	snapshot := r.Snapshot()
	if len(snapshot.Turns) != 2 {
		t.Fatal(snapshot.Turns)
	}
	for _, turn := range snapshot.Turns {
		if turn.Role == nil || turn.Role.GroupID != g.ID || turn.Role.GroupName != g.Name || turn.Role.GroupRunID != start.Role.GroupRunID || !slices.ContainsFunc(start.Members, func(m MemberTaskView) bool { return m.TurnID == turn.ID && m.RoleID == turn.Role.ID }) {
			t.Fatalf("missing group activity: %+v", turn)
		}
	}
	if raw, _ := json.Marshal(snapshot); strings.Contains(string(raw), start.ID) {
		t.Fatal("private handle leaked into activity")
	}
}

func TestGroupInstructionsInAgentPrompt(t *testing.T) {
	r, path := roleRelay(t)
	second := filepath.Join(t.TempDir(), "second")
	on := true
	draft := RouteDraft{ID: "antigravity", Name: "Second", Command: os.Args[0], Args: []string{"-test.run=^TestRoleFixtureProcess$"}, Env: map[string]*string{"ROLE_PROMPT": &second}}
	if err := r.Apply(Action{Action: "update", Route: &draft, Agent: draft.ID, Enabled: &on}); err != nil {
		t.Fatal(err)
	}
	saveTestRole(t, r, Role{ID: "second", Name: "Second", Executor: draft.ID, Approval: "manual", WhenToUse: "inspect", Enabled: true})
	g := saveTestRole(t, r, Role{ID: "both", Name: "Both", Members: []string{"review", "second"}, WhenToUse: "review", Instructions: "shared review", Enabled: true})
	cli := taskCLI{t: t, relay: r}
	task := cli.must("run", "--role", g.ID, "--async", "--", "inspect")
	if got := cli.must("wait", task.ID); got.Status != "completed" {
		t.Fatal(got)
	}
	for file, want := range map[string]string{path: "shared review\n\nprivate role instruction\n\n", second: "shared review\n\n"} {
		raw, err := os.ReadFile(file)
		var p struct{ Prompt []textBlock }
		if err != nil || json.Unmarshal(raw, &p) != nil || !slices.Equal(p.Prompt, []textBlock{{"text", want}, {"text", "inspect"}}) {
			t.Fatalf("member prompt: %s %v", raw, err)
		}
	}
}

func TestGroupPermissionPriorityAndHandoff(t *testing.T) {
	cli, a, b, g := groupFixture(t, "manual", "caller")
	id := cli.must("run", "--role", g.ID, "--async", "--approval", "caller", "--", "inspect").ID
	event := groupBarrier(t, cli, id)
	if event.Role.Approval != "" || event.MemberRole != b.ID || event.RequestID != event.Members[1].RequestID || event.Status != "approval_required" || event.Members[0].Status != "awaiting_user" || event.Members[0].Reviewer != "desktop" || event.Members[0].Tool != nil || event.Members[0].RequestID != "" {
		t.Fatal(event)
	}
	encoded, err := json.Marshal(event.Role)
	if err != nil || strings.Contains(string(encoded), `"approval":`) {
		t.Fatalf("mixed policy serialized: %s %v", encoded, err)
	}
	if _, err := cli.invoke("approve", id, desktopRequest(t, cli.relay, event.Members[0].TurnID)); err == nil {
		t.Fatal("caller approved manual member")
	}
	cli.must("ask", id, event.RequestID)
	if _, err := cli.invoke("deny", id, event.RequestID); err == nil {
		t.Fatal("caller answered after handoff")
	}
	for i, role := range []string{a.ID, b.ID} {
		event = cli.must("wait", id, "--after", event.Cursor)
		if event.Status != "awaiting_user" || event.MemberRole != role || event.Reviewer != "desktop" || event.Tool != nil || event.RequestID != "" {
			t.Fatal(event)
		}
		if err := cli.relay.Apply(Action{Action: "permission", Turn: event.Members[i].TurnID, Permission: desktopRequest(t, cli.relay, event.Members[i].TurnID), Option: "deny-1"}); err != nil {
			t.Fatal(err)
		}
	}
	if got := cli.must("wait", id); got.Status != "completed" {
		t.Fatal(got)
	}
}

func TestGroupCancelScopeAndManualOverride(t *testing.T) {
	for _, scope := range []string{"parent", "member", "both"} {
		t.Run(scope, func(t *testing.T) {
			cli, _, _, g := groupFixture(t, "auto", "auto")
			id := cli.must("run", "--role", g.ID, "--async", "--approval", "desktop", "--", "inspect").ID
			event := groupBarrier(t, cli, id)
			if event.Role.Approval != "manual" {
				t.Fatal("wrong manual override", event.Role)
			}
			for _, m := range event.Members {
				if m.Status != "awaiting_user" || m.Role.Approval != "manual" {
					t.Fatal(m)
				}
			}
			if scope == "parent" {
				cli.must("cancel", id)
			} else {
				if err := cli.relay.Apply(Action{Action: "cancel", Turn: event.Members[0].TurnID}); err != nil {
					t.Fatal(err)
				}
				next := cli.must("wait", id, "--after", event.Cursor)
				if next.MemberRole != g.Members[1] || next.Status != "awaiting_user" {
					t.Fatal(next)
				}
				action := Action{Action: "cancel", Turn: event.Members[1].TurnID}
				if scope == "member" {
					action.Action, action.Permission, action.Option = "permission", desktopRequest(t, cli.relay, event.Members[1].TurnID), "allow-1"
				}
				if err := cli.relay.Apply(action); err != nil {
					t.Fatal(err)
				}
			}
			v := cli.must("wait", id)
			if v.Members[0].Status != "cancelled" {
				t.Fatal(v)
			}
			if scope == "member" {
				if v.Status != "completed" || v.Members[1].Status != "completed" {
					t.Fatal(v)
				}
			} else if v.Status != "cancelled" || v.Members[1].Status != "cancelled" {
				t.Fatal(v)
			}
		})
	}
}

func TestGroupFailureAggregation(t *testing.T) {
	cli, a, b, g := groupFixture(t, "auto", "auto")
	b.Model = "unsupported"
	saveTestRole(t, cli.relay, b)
	run := func() taskView {
		t.Helper()
		id := cli.must("run", "--role", g.ID, "--async", "--", "inspect").ID
		cli.must("wait", id)
		return cli.must("result", id)
	}
	v := run()
	if v.Role.State != "verified" || v.Role.Approval != "auto" || v.Status != "completed" || v.Members[0].Status != "completed" || v.Members[1].Status != "failed" || v.Members[1].Failure == "" || v.Output == nil || !strings.Contains(*v.Output, "allow-1") || !strings.Contains(*v.Output, "## Right (antigravity · failed)\n\n"+v.Members[1].Failure) {
		t.Fatal(v)
	}
	a.Model = "unsupported"
	saveTestRole(t, cli.relay, a)
	v = run()
	if v.Role.State != "blocked" || v.Status != "failed" || !strings.Contains(v.Failure, a.Name) || !strings.Contains(v.Failure, b.Name) || v.Members[0].Status != "failed" || v.Members[1].Status != "failed" {
		t.Fatal(v)
	}
}

func TestGroupOutputLimits(t *testing.T) {
	t.Setenv("ACP_RELAY_LONG_ANSWER", "1")
	cli, _, _, g := groupFixture(t, "auto", "auto")
	id := cli.must("run", "--role", g.ID, "--async", "--", "inspect").ID
	if v := cli.must("wait", id); v.Status != "completed" {
		t.Fatal(v)
	}
	v := cli.must("result", id)
	for _, m := range v.Members {
		if !m.Oversized || m.Output != nil || v.Output == nil || !strings.Contains(*v.Output, m.TurnID) {
			t.Fatal(m)
		}
	}
	r := &Relay{}
	parent := &asyncTask{groupRole: &RoleRun{}, state: "running", cancel: func() {}, changed: make(chan struct{})}
	for range 2 {
		parent.members = append(parent.members, &asyncTask{state: "completed", finished: time.Now(), turn: &turn{Turn: Turn{Role: &RoleRun{}}}, output: strings.Repeat("x", 1<<19)})
	}
	r.finishGroupLocked(parent)
	if !parent.oversized || len(parent.output) > 1<<20 {
		t.Fatal("unbounded combined output")
	}
}

func TestGroupMemberRevisionAndApprovalImpact(t *testing.T) {
	cli, a, b, g := groupFixture(t, "manual", "auto")
	r := cli.relay
	another := saveTestRole(t, r, Role{ID: "other", Name: "Other", Members: []string{b.ID, a.ID}, WhenToUse: "inspect", Enabled: true})
	pending := applyRolePlan(t, r, "pending_approval", "role", "update", g.ID, "--instructions", "old plan")
	a.Instructions = "changed"
	a = saveTestRole(t, r, a)
	for _, old := range []Role{g, another} {
		current := roleJSON[RoleView](t, r, "role", "show", old.ID)
		if current.Revision == old.Revision {
			t.Fatal("group revision unchanged", old.ID)
		}
		if _, err := cli.invoke("run", "--role", old.ID, "--async", "--if-revision", old.Revision, "--", "inspect"); err == nil || !strings.Contains(err.Error(), "role changed") {
			t.Fatal("stale dispatch", err)
		}
		if err := r.Apply(Action{Action: "saveRole", Role: &old, Revision: old.Revision}); err == nil {
			t.Fatal("accepted stale desktop draft")
		}
	}
	if err := r.Apply(Action{Action: "approveChange", ChangeID: pending.ID}); err == nil {
		t.Fatal("approved stale plan")
	}
	grant := applyRolePlan(t, r, "pending_approval", "role", "update", a.ID, "--approval", "auto")
	if !grant.AutoApproval || !slices.Equal(grant.Affected, []string{another.ID, g.ID}) {
		t.Fatal(grant)
	}
	if err := r.Apply(Action{Action: "approveChange", ChangeID: grant.ID}); err != nil {
		t.Fatal(err)
	}
	both := applyRolePlan(t, r, "pending_approval", "role", "update", another.ID, "--approval", "manual", "--instructions", "check both")
	if _, ok := both.After["approval"]; ok || !slices.Equal(both.Affected, []string{b.ID, a.ID}) {
		t.Fatal(both)
	}
	a = roleJSON[RoleView](t, r, "role", "show", a.ID).Role
	a.Enabled = false
	saveTestRole(t, r, a)
	enable := applyRolePlan(t, r, "pending_approval", "role", "enable", a.ID)
	if !enable.AutoApproval || !slices.Equal(enable.Affected, grant.Affected) {
		t.Fatal(enable)
	}
}

func TestGroupPlanChecksMemberRoutes(t *testing.T) {
	cli, _, b, g := groupFixture(t, "manual", "manual")
	r := cli.relay
	create := applyRolePlan(t, r, "pending_approval", "role", "create", "new", "--name", "New", "--when", "inspect", "--members", "left,right")
	update := applyRolePlan(t, r, "pending_approval", "role", "update", g.ID, "--instructions", "update")
	enable := applyRolePlan(t, r, "pending_approval", "role", "enable", g.ID)
	enableAgent(t, r, b.Executor, false)
	for _, c := range []ChangeView{create, update, enable} {
		if err := r.Apply(Action{Action: "approveChange", ChangeID: c.ID}); err == nil {
			t.Fatal("approved stale route", c.Operation)
		}
		if got := roleJSON[ChangeView](t, r, "change", "status", c.ID); got.Status != "conflict" || !strings.Contains(got.Error, "executor") {
			t.Fatal(got)
		}
	}
}

func TestGroupStructuredResultBudget(t *testing.T) {
	cli := localJobs(t)
	r := cli.relay
	parent := &asyncTask{id: newID(), groupRole: &RoleRun{State: "starting"}, state: "running", cancel: func() {}, changed: make(chan struct{})}
	for _, size := range []int{700 << 10, 500 << 10, 100 << 10} {
		parent.members = append(parent.members, &asyncTask{state: "completed", finished: time.Now(), turn: &turn{Turn: Turn{ID: newID(), Role: &RoleRun{State: "verified", Approval: "auto"}}}, output: strings.Repeat("a", size)})
	}
	last := parent.members[2]
	last.state, last.turn.Role.State = "running", "starting"
	live := parent.view(true)
	if live.Role.State != "starting" || live.Output != nil || live.Members[0].Output != nil {
		t.Fatal("leaked incomplete result")
	}
	last.state, last.turn.Role.State = "completed", "verified"
	r.mu.Lock()
	r.tasks = map[string]*asyncTask{parent.id: parent}
	r.finishGroupLocked(parent)
	r.mu.Unlock()
	if live.Role.State != "starting" || parent.groupRole.State != "starting" {
		t.Fatal("mutated prior receipt")
	}
	result := cli.must("result", parent.id)
	if !parent.oversized || result.Output != nil || result.Status != "completed" || result.Role.State != "verified" || len(result.Members) != 3 {
		t.Fatal("missing structured result")
	}
	total := len(parent.output)
	for i, m := range result.Members {
		total += len(parent.members[i].output)
		if m.TurnID != parent.members[i].turn.ID || m.Oversized != (i == 1) || (m.Output == nil) != m.Oversized || m.Status != "completed" {
			t.Fatalf("incorrect result for member %d", i)
		}
	}
	if total > 1<<20 {
		t.Fatal("retained excess output", total)
	}
}

func TestGroupManualPermissionsStableWaitCursor(t *testing.T) {
	cli, _, _, g := groupFixture(t, "manual", "manual")
	id := cli.must("run", "--role", g.ID, "--async", "--", "inspect").ID
	both := groupBarrier(t, cli, id)
	if both.Status != "awaiting_user" || !validHandle(strings.TrimPrefix(both.Cursor, "awaiting_user-")) {
		t.Fatal(both)
	}
	notice := roleJSON[watchEvent](t, cli.relay, "watch", id, "--once")
	if notice.Cursor != both.Cursor {
		t.Fatal("watch and wait disagree", notice)
	}
	quiet := cli.must("wait", id, "--after", notice.Cursor, "--timeout", "1")
	if !quiet.Timeout || quiet.Status != "awaiting_user" || quiet.Cursor != notice.Cursor {
		t.Fatalf("unchanged requests triggered another event: %+v", quiet)
	}
	second := both.Members[1].TurnID
	if err := cli.relay.Apply(Action{Action: "permission", Turn: second, Permission: desktopRequest(t, cli.relay, second), Option: "deny-1"}); err != nil {
		t.Fatal(err)
	}
	remaining := cli.must("wait", id, "--after", quiet.Cursor, "--timeout", "2")
	if remaining.Timeout || remaining.Cursor == quiet.Cursor || remaining.MemberRole != both.MemberRole {
		t.Fatal(remaining)
	}
	cli.must("cancel", id)
}

func TestGroupDispatchInvalidatedByExecutorUpdate(t *testing.T) {
	cli, a, b, g := groupFixture(t, "manual", "manual")
	r := cli.relay
	draft := RouteDraft{ID: b.Executor, Name: "Replacement", Command: os.Args[0], Args: []string{"-test.run=^TestACPBackendHelper$"}}
	if err := r.Apply(Action{Action: "update", Agent: b.Executor, Route: &draft}); err != nil {
		t.Fatal(err)
	}
	routes, err := loadCatalog(r.settings, r.cipher)
	if err != nil {
		t.Fatal(err)
	}
	load := Relay{settings: r.settings, cipher: r.cipher, routes: routes}
	if err := load.loadRoles(); err != nil {
		t.Fatal(err)
	}
	if load.roleRevision(load.roles[a.ID]) != a.Revision || load.roleRevision(load.roles[b.ID]) == b.Revision || load.roleRevision(load.roles[g.ID]) == g.Revision {
		t.Fatal("wrong effective role revisions after reload", load.roles)
	}
	for _, old := range []Role{g, b} {
		if _, err := cli.invoke("run", "--role", old.ID, "--async", "--if-revision", old.Revision, "--", "inspect"); err == nil || !strings.Contains(err.Error(), "role changed") {
			t.Fatal("accepted stale executor", old.ID, err)
		}
	}
	if len(r.turns()) != 0 {
		t.Fatal("stale revision launched a task")
	}
	afterUpdate := roleJSON[RoleView](t, r, "role", "show", g.ID).Revision
	enableAgent(t, r, b.Executor, false)
	if got := roleJSON[RoleView](t, r, "role", "show", g.ID); got.Revision == afterUpdate {
		t.Fatal("disable kept stale group revision")
	}
}

func TestMemberAutoApprovalRequiresCurrentGroupList(t *testing.T) {
	cli, a, b, g := groupFixture(t, "manual", "manual")
	r := cli.relay
	grant := applyRolePlan(t, r, "pending_approval", "role", "update", a.ID, "--approval", "auto")
	if !slices.Equal(grant.Affected, []string{g.ID}) {
		t.Fatal(grant)
	}
	// Editing an existing referencing group (same ID, different instructions) must also invalidate the grant.
	edited := g
	edited.Instructions = "broadened group instructions"
	saveTestRole(t, r, edited)
	if err := r.Apply(Action{Action: "approveChange", ChangeID: grant.ID}); err == nil || err.Error() != "referencing group roles changed; create a new plan" {
		t.Fatal(err)
	}
	if got := roleJSON[ChangeView](t, r, "change", "status", grant.ID); got.Status != "conflict" {
		t.Fatal(got)
	}

	grant2 := applyRolePlan(t, r, "pending_approval", "role", "update", a.ID, "--approval", "auto")
	saveTestRole(t, r, Role{ID: "another", Name: "Another", Members: []string{a.ID, b.ID}, WhenToUse: "review", Enabled: true})
	if err := r.Apply(Action{Action: "approveChange", ChangeID: grant2.ID}); err == nil || err.Error() != "referencing group roles changed; create a new plan" {
		t.Fatal(err)
	}
	if got := roleJSON[ChangeView](t, r, "change", "status", grant2.ID); got.Status != "conflict" {
		t.Fatal(got)
	}
	if got := roleJSON[RoleView](t, r, "role", "show", a.ID); got.Approval != "manual" {
		t.Fatal("auto grant applied despite conflict")
	}
}
