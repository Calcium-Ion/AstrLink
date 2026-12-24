package acprelay

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net"
	"slices"
	"strings"
	"time"
)

// The private task ID is never the public activity ID. Remote callers must
// also authenticate with the grant that started the task.
type asyncTask struct {
	parent                 *asyncTask
	members                []*asyncTask
	groupRole              *RoleRun
	memberRoleID           string
	id, owner              string
	turn                   *turn
	changed                chan struct{}
	cancel                 context.CancelFunc
	finished               time.Time
	state, failure, output string
	oversized              bool
}

type MemberTaskView struct {
	RequestID string      `json:"requestId,omitempty"`
	Tool      *reviewTool `json:"tool,omitempty"`
	Choices   []string    `json:"choices,omitempty"`
	Expires   *time.Time  `json:"expires,omitempty"`
	Reviewer  string      `json:"reviewer,omitempty"`
	RoleID    string      `json:"roleId"`
	RoleName  string      `json:"roleName"`
	Executor  string      `json:"executor"`
	TurnID    string      `json:"turnId,omitempty"`
	Status    string      `json:"status"`
	Role      *RoleRun    `json:"role,omitempty"`
	Progress  []Step      `json:"steps,omitempty"`
	Output    *string     `json:"output,omitempty"`
	Failure   string      `json:"error,omitempty"`
	Oversized bool        `json:"oversized,omitempty"`
}

type taskView struct {
	Members    []MemberTaskView `json:"members,omitempty"`
	MemberRole string           `json:"memberRole,omitempty"`
	Role       *RoleRun         `json:"role,omitempty"`
	ID         string           `json:"taskId"`
	Status     string           `json:"status"`
	Session    string           `json:"sessionId,omitempty"`
	Progress   []Step           `json:"steps,omitempty"`
	RequestID  string           `json:"requestId,omitempty"`
	Tool       *reviewTool      `json:"tool,omitempty"`
	Choices    []string         `json:"choices,omitempty"`
	Expires    *time.Time       `json:"expires,omitempty"`
	Reviewer   string           `json:"reviewer,omitempty"`
	Cursor     string           `json:"cursor,omitempty"`
	Timeout    bool             `json:"timedOut,omitempty"`
	Output     *string          `json:"output,omitempty"`
	Failure    string           `json:"error,omitempty"`
}

func taskCommand(mode string) bool {
	switch mode {
	case "status", "wait", "result", "cancel", "approve", "deny", "ask":
		return true
	}
	return false
}

func validHandle(id string) bool {
	if len(id) != 48 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

func parseTaskCommand(h *hello, args []string, log io.Writer) error {
	if len(args) < 2 || !validHandle(args[1]) {
		return errors.New("expected a private task ID from run --async")
	}
	h.TaskID = args[1]
	switch h.Mode {
	case "wait":
		f := flag.NewFlagSet("wait", flag.ContinueOnError)
		f.SetOutput(log)
		f.IntVar(&h.Timeout, "timeout", 30, "wait for up to 1–30 seconds")
		f.StringVar(&h.After, "after", "", "ignore the last returned event cursor")
		if err := f.Parse(args[2:]); err != nil {
			return err
		}
		if f.NArg() != 0 || h.Timeout < 1 || h.Timeout > 30 || len(h.After) > 96 {
			return errors.New("use wait <task-id> [--timeout 1..30] [--after cursor]")
		}
	case "approve", "deny", "ask":
		if len(args) != 3 || !validHandle(args[2]) {
			return errors.New("expected a matching request ID")
		}
		h.RequestID = args[2]
	default:
		if len(args) != 2 {
			return errors.New(usage)
		}
	}
	return nil
}

// All task state and signal changes are protected by Relay.mu. Do not wake
// an LLM for every tool step; status and timeout replies still show progress.
func (j *asyncTask) notify() {
	if j != nil {
		close(j.changed)
		j.changed = make(chan struct{})
		j.parent.notify()
	}
}

// watch is a CLI adapter over the same authenticated wait command. Output
// is safe for a line-oriented notification tool. No agent-supplied content,
// private task handles, tool arguments or result text are sent to monitors.
type watchEvent struct {
	Status   string `json:"status"`
	Cursor   string `json:"cursor,omitempty"`
	Reviewer string `json:"reviewer,omitempty"`
}

func watchTask(ctx context.Context, args []string, out, log io.Writer, wait func(hello) (*taskView, error)) error {
	if len(args) < 2 || !validHandle(args[1]) {
		return errors.New("expected a private task ID from run --async")
	}
	f := flag.NewFlagSet("watch", flag.ContinueOnError)
	f.SetOutput(log)
	once := f.Bool("once", false, "stop after the next approval, handoff or final outcome")
	after := f.String("after", "", "skip the last notification cursor")
	if err := f.Parse(args[2:]); err != nil {
		return err
	}
	if f.NArg() != 0 || len(*after) > 96 {
		return errors.New("use watch <task-id> [--once] [--after cursor]")
	}
	q := hello{Mode: "wait", TaskID: args[1], After: *after, Timeout: 30}
	seen := make(map[string]bool)
	var history []string
	if *after != "" {
		seen[*after] = true
		history = append(history, *after)
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		v, err := wait(q)
		if err != nil {
			return err
		}
		if v == nil || v.ID != q.TaskID {
			return errors.New("unexpected task receipt")
		}
		switch v.Status {
		case "running":
			if !v.Timeout {
				return errors.New("unexpected wait response")
			}
			continue
		case "approval_required", "awaiting_user":
			if !validHandle(strings.TrimPrefix(v.Cursor, v.Status+"-")) || !strings.HasPrefix(v.Cursor, v.Status+"-") {
				return errors.New("invalid task cursor")
			}
			q.After = v.Cursor
			if seen[v.Cursor] {
				continue
			}
			if len(history) == maxWatchCursors {
				delete(seen, history[0])
				history = history[1:]
			}
			seen[v.Cursor] = true
			history = append(history, v.Cursor)
		case "completed", "failed", "cancelled":
		default:
			return errors.New("invalid task status")
		}
		event := watchEvent{Status: v.Status}
		if v.Status == "approval_required" || v.Status == "awaiting_user" {
			event.Cursor = q.After
		}
		if v.Reviewer == "web" || v.Reviewer == "desktop" {
			event.Reviewer = v.Reviewer
		}
		if err := json.NewEncoder(out).Encode(event); err != nil {
			return err
		}
		if *once || event.Cursor == "" {
			return nil
		}
	}
}

const (
	maxWatchCursors = 256
	taskOutputLimit = 1 << 20
	taskRetention   = 30 * time.Minute
	maxActiveTasks  = 32
	maxStoredTasks  = 64
)

// Expire private results even on an idle relay. At most one timer is needed
// because results all have the same retention period.
func (r *Relay) expireTasks() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.taskExpiry = nil
	var next time.Time
	for id, j := range r.tasks {
		if j.finished.IsZero() {
			continue
		}
		expiry := j.finished.Add(taskRetention)
		if !time.Now().Before(expiry) {
			delete(r.tasks, id)
		} else if next.IsZero() || expiry.Before(next) {
			next = expiry
		}
	}
	if !next.IsZero() {
		r.taskExpiry = time.AfterFunc(time.Until(next), r.expireTasks)
	}
}

func (r *Relay) revokeTasks(owner string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for id, j := range r.tasks {
		if j.owner == owner {
			delete(r.tasks, id)
			j.cancel()
			j.notify()
		}
	}
}

type taskRunner func(context.Context, net.Conn, *asyncTask)

// Called under Relay.mu immediately before registering a new private handle.
func (r *Relay) reserveTaskLocked(slots int) error {
	if r.tasks == nil {
		r.tasks = make(map[string]*asyncTask)
	}
	active := 0
	var oldest *asyncTask
	for _, j := range r.tasks {
		if j.finished.IsZero() {
			active += max(1, len(j.members))
			continue
		}
		if oldest == nil || j.finished.Before(oldest.finished) {
			oldest = j
		}
	}
	if active+slots > maxActiveTasks || r.ctx.Err() != nil {
		return errors.New("relay is stopping or at capacity")
	}
	if len(r.tasks) >= maxStoredTasks && oldest != nil {
		delete(r.tasks, oldest.id)
	}
	return nil
}

func (r *Relay) startTask(socket net.Conn, h hello, owner string, activity *turn, run taskRunner) {
	out := json.NewEncoder(socket)
	if strings.TrimSpace(h.Task) == "" || len(h.Session) > 512 {
		_ = out.Encode(reply{Error: "invalid task or session"})
		return
	}
	r.mu.Lock()
	if err := r.reserveTaskLocked(1); err != nil {
		r.mu.Unlock()
		_ = out.Encode(reply{Error: err.Error()})
		return
	}
	ctx, cancel := context.WithCancel(r.ctx)
	j := &asyncTask{id: newID(), owner: owner, turn: activity, cancel: cancel, changed: make(chan struct{}), state: "running"}
	activity.async = j
	r.recordLocked(activity)
	r.tasks[j.id] = j
	r.wg.Go(func() { r.executeTask(ctx, j, h, run) })
	r.mu.Unlock()
	if out.Encode(reply{Task: &taskView{ID: j.id, Status: "running", Role: h.bound}}) != nil {
		cancel()
	}
}

// The same ACP driver, process lifecycle, authorization checks and activity
// tracking as a foreground run. Only this in-process client outlives the CLI.
func (r *Relay) executeTask(ctx context.Context, j *asyncTask, h hello, run taskRunner) {
	server, client := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer server.Close()
		run(ctx, server, j)
	}()
	stop := context.AfterFunc(ctx, func() { client.Close(); server.Close() })
	in := bufio.NewReader(client)
	var ack reply
	var text taskOutput
	err := readJSON(in, &ack, 128<<10)
	if err == nil && ack.Error != "" {
		err = errors.New(ack.Error)
	}
	if err == nil {
		err = runDelegate(client, in, h, h.Session, h.Task, &text, io.Discard, j.owner != "", func(s SessionSettings, err error) { r.reportRole(j, s, err) })
	}
	client.Close()
	<-done
	stop()
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case ctx.Err() != nil || j.turn.State == "cancelled":
		j.state = "cancelled"
	case err != nil:
		j.state = "failed"
		j.failure = short(err.Error(), 1024)
		if v := j.turn.Role; v != nil && v.State == "starting" {
			failed := *v
			failed.State = "blocked"
			failed.Error = j.failure
			j.turn.Role = &failed
		}
	default:
		j.state = "completed"
		j.oversized = text.overflow
		if !j.oversized {
			j.output = strings.TrimSuffix(text.String(), "\n")
		}
	}
	j.finished = time.Now()
	if j.turn.Ended == nil {
		// Launch or session setup ended before session/prompt.
		r.finishLocked(j.turn, j.state)
	}
	j.cancel()
	j.notify()
	if j.parent != nil {
		r.finishGroupLocked(j.parent)
	} else {
		r.scheduleExpiryLocked(j)
	}
}

func (r *Relay) scheduleExpiryLocked(j *asyncTask) {
	if r.taskExpiry == nil && r.tasks[j.id] == j {
		r.taskExpiry = time.AfterFunc(taskRetention, r.expireTasks)
	}
}

// Bound the private CLI result, but drain the stream through end_turn so
// the operator's transcript still receives the complete answer.
type taskOutput struct {
	bytes.Buffer
	overflow bool
}

func (b *taskOutput) Write(data []byte) (int, error) {
	if b.overflow || b.Len()+len(data) > taskOutputLimit {
		b.overflow = true
		return len(data), nil
	}
	return b.Buffer.Write(data)
}
func (b *taskOutput) WriteString(data string) (int, error) { return b.Write([]byte(data)) }

func (j *asyncTask) pending() (*pendingPermission, string) {
	if j.state != "running" {
		return nil, ""
	}
	if j.groupRole != nil {
		var best *pendingPermission
		var role string
		for _, m := range j.members {
			p, _ := m.pending()
			if p == nil {
				continue
			}
			if best == nil || p.callerReview() && (!best.callerReview() || p.until.Before(best.until)) {
				best, role = p, m.memberRoleID
			}
		}
		return best, role
	}
	if j.turn.conn == nil || j.turn.State == "cancelled" {
		return nil, ""
	}
	// Prioritize actionable requests even when another one was handed off.
	for _, p := range j.turn.pending {
		if !p.answered && p.reviewing() {
			return p, ""
		}
	}
	return j.turn.currentPermission(), ""
}

func (p *pendingPermission) callerReview() bool {
	return p.tool != nil && p.reviewing()
}

// A group cursor identifies the whole pending set, independent of which
// member has priority. Separate watch --once calls need only the last cursor.
func (j *asyncTask) groupPermissionHandle() string {
	var entries []string
	for _, m := range j.members {
		if m.state != "running" || m.turn.conn == nil || m.turn.State == "cancelled" {
			continue
		}
		for _, p := range m.turn.pending {
			if p.answered {
				continue
			}
			status := "awaiting_user"
			if p.callerReview() {
				status = "approval_required"
			}
			// Role IDs, statuses and relay-generated permission IDs never contain NUL.
			entries = append(entries, m.memberRoleID+"\x00"+status+"\x00"+p.display.ID)
		}
	}
	slices.Sort(entries)
	sum := sha256.Sum256([]byte(strings.Join(entries, "\x00")))
	return hex.EncodeToString(sum[:24])
}

func (j *asyncTask) view(result bool) *taskView {
	v := &taskView{ID: j.id, Status: j.state, Failure: j.failure}
	if j.groupRole != nil {
		v.Role = j.groupRun()
		for _, m := range j.members {
			member := m.view(result && !j.finished.IsZero())
			v.Members = append(v.Members, MemberTaskView{
				RoleID: m.memberRoleID, RoleName: member.Role.Name, Executor: member.Role.Executor,
				TurnID: m.turn.ID, Status: member.Status, Role: member.Role, Progress: member.Progress,
				Output: member.Output, Failure: member.Failure, Oversized: m.oversized,
				RequestID: member.RequestID, Tool: member.Tool, Choices: member.Choices,
				Expires: member.Expires, Reviewer: member.Reviewer,
			})
		}
	} else {
		v.Role = j.turn.Role
		v.Session = j.turn.session
		v.Progress = append([]Step(nil), j.turn.Steps...)
	}
	if result && j.state == "completed" && !j.oversized {
		v.Output = &j.output
	}
	if j.state != "running" {
		return v
	}
	p, role := j.pending()
	v.MemberRole = role
	if p == nil {
		return v
	}
	if p.callerReview() {
		v.Status = "approval_required"
		v.Tool = p.tool
		v.RequestID = p.display.ID
		expires := p.until
		v.Expires = &expires
		for _, choice := range []string{"allow", "deny"} {
			if p.option(choice) != "" {
				v.Choices = append(v.Choices, choice)
			}
		}
		v.Choices = append(v.Choices, "ask")
	} else {
		v.Status = "awaiting_user"
		v.Reviewer = "desktop"
		if j.owner != "" {
			v.Reviewer = "web"
			expires := p.expires
			v.Expires = &expires
		}
	}
	handle := p.display.ID
	if j.groupRole != nil {
		handle = j.groupPermissionHandle()
	}
	v.Cursor = v.Status + "-" + handle
	return v
}

func (j *asyncTask) cancelTask() error {
	if j.state != "running" || j.turn != nil && j.turn.Ended != nil {
		return errors.New("task is no longer active")
	}
	j.state = "cancelled"
	if j.groupRole != nil {
		for _, m := range j.members {
			if m.state == "running" {
				_ = m.cancelTask()
			}
		}
	} else {
		j.turn.State = "cancelled"
		if c := j.turn.conn; c != nil {
			c.relay.activeCalls.Delete(j.turn.ID)
		}
	}
	j.cancel()
	j.notify()
	return nil
}

func (j *asyncTask) apply(q hello) error {
	switch q.Mode {
	case "cancel":
		return j.cancelTask()
	case "approve", "deny", "ask":
		p, _ := j.pending()
		// A newly pending member may take priority after the caller saw
		// another member's request. Match the original request ID.
		if j.groupRole != nil {
			for _, m := range j.members {
				if candidate, _ := m.pending(); candidate != nil && candidate.display.ID == q.RequestID {
					p = candidate
					break
				}
			}
		}
		if j.state != "running" || p == nil || p.display.ID != q.RequestID || !p.reviewing() || p.tool == nil {
			return errors.New("stale or mismatched approval request")
		}
		choice := q.Mode
		if choice == "approve" {
			choice = "allow"
		}
		return p.decide(choice)
	}
	return nil
}

func (r *Relay) handleTask(socket net.Conn, q hello, owner string) {
	_ = socket.SetDeadline(time.Time{})
	ctx, cancel := context.WithCancel(r.ctx)
	defer cancel()
	if q.Mode == "wait" {
		// An abandoned long poll must not occupy a connection slot or cancel the job.
		go func() {
			var b [1]byte
			_, _ = socket.Read(b[:])
			cancel()
		}()
	}
	v, err := r.queryTask(ctx, q, owner)
	answer := reply{Task: v}
	if err != nil {
		answer.Error = err.Error()
	}
	_ = socket.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_ = json.NewEncoder(socket).Encode(answer)
}

func (r *Relay) queryTask(ctx context.Context, q hello, owner string) (*taskView, error) {
	if q.Mode == "wait" && (q.Timeout < 1 || q.Timeout > 30 || len(q.After) > 96) {
		return nil, errors.New("invalid wait parameters")
	}
	end := time.Now().Add(time.Duration(q.Timeout) * time.Second)
	for {
		r.mu.Lock()
		j := r.tasks[q.TaskID]
		if j == nil || j.owner != owner || !j.finished.IsZero() && time.Since(j.finished) >= taskRetention {
			r.mu.Unlock()
			return nil, errors.New("unknown or expired task")
		}
		if err := j.apply(q); err != nil {
			r.mu.Unlock()
			return nil, err
		}
		if q.Mode == "result" && j.groupRole == nil && j.oversized {
			r.mu.Unlock()
			return nil, errors.New("output exceeds the 1 MiB CLI limit. See the full response in ACP Link call details")
		}
		v := j.view(q.Mode == "result")
		changed := j.changed
		r.mu.Unlock()
		if q.Mode != "wait" || (v.Status != "running" && (v.Cursor == "" || q.After != v.Cursor)) {
			return v, nil
		}
		if !time.Now().Before(end) {
			v.Timeout = true
			return v, nil
		}
		until := end
		if v.Status == "approval_required" && v.Expires.Before(until) {
			until = *v.Expires
		}
		timer := time.NewTimer(time.Until(until))
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-changed:
			timer.Stop()
		case <-timer.C:
		}
	}
}
