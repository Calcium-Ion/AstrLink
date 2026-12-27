package scene

import (
	"cmp"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
)

type call = contract.RequestActivityCall

type reply struct {
	at     int64
	tokens int64
}

type lane struct {
	id, act, tool string
	since         int64 // milliseconds, for display order
	completedAt   int64 // nanoseconds, for reply accounting
	synthetic     bool
	status        contract.RequestStatus
}
type conversation struct {
	lane
	client, model string
	rate          float64
	failed        bool
	clones        []lane
	failovers     []string
	replies       []reply // successful main calls in this snapshot
}

func (r conversation) waiting() bool {
	return r.act == "wait" && !r.failed && !r.synthetic && len(r.clones) == 0 &&
		(r.completedAt != 0 || r.status == "") // scripted samples have no timestamps
}

type activity struct {
	members     []conversation
	failovers   map[string]bool
	rate        float64
	at, lastEnd time.Time
	running     bool
}

var camelCase = regexp.MustCompile(`([a-z0-9])([A-Z])`)
var toolWord = regexp.MustCompile(`[a-z0-9]+`)

func toolAct(name string) string {
	words := toolWord.FindAllString(strings.ToLower(camelCase.ReplaceAllString(name, "$1 $2")), -1)
	var shell, edit, read bool
	for _, word := range words {
		switch word {
		case "web", "fetch", "browse", "browser", "url", "http":
			return "search"
		case "bash", "shell", "sh", "exec", "stdin", "terminal", "command", "run", "powershell", "cmd":
			shell = true
		case "edit", "write", "patch", "replace", "create", "insert", "delete", "rename":
			edit = true
		case "read", "grep", "glob", "ls", "list", "view", "cat", "find", "search", "open":
			read = true
		}
	}
	if shell {
		return "bash"
	}
	if edit {
		return "edit"
	}
	if read {
		return "read"
	}
	return "bash"
}

// Compress each path in the snapshot-local parent map. A self-link marks
// a visiting node. If we hit a cycle, leave those links in place so that
// every affected session continues to resolve to itself.
func rootOf(parents map[string]string, id string) string {
	if parent := parents[id]; parent == "" {
		return id
	} else if parents[parent] == "" {
		return parent
	}
	root := id
	var path []string
	for {
		next := parents[root]
		if next == "" {
			break
		}
		if next == root {
			return id
		}
		path = append(path, root)
		parents[root] = root
		root = next
	}
	for _, node := range path {
		parents[node] = root
	}
	return root
}

// Overlap is measured on the gateway's millisecond clock. A zero-duration
// call contributes all its output at completion.
func outputShare(c *call, now int64) float64 {
	if c.CompletedAt == nil || c.OutputTokens <= 0 {
		return 0
	}
	start, end, from := c.StartedAt.UnixMilli(), c.CompletedAt.UnixMilli(), now-60000
	if end <= start {
		if from < end && end <= now {
			return float64(c.OutputTokens)
		}
		return 0
	}
	overlap := max(int64(0), min(end, now)-max(start, from))
	return float64(c.OutputTokens) * float64(overlap) / float64(end-start)
}

// Helper calls contribute to throughput but neither start a conversation
// nor extend or end its tool wait.
func active(calls []*call, now int64) bool {
	var latestStart int64
	hasNext := false
	for _, c := range slices.Backward(calls) {
		start := c.StartedAt.UnixMilli()
		if c.Side || start > now {
			continue
		}
		if c.CompletedAt == nil {
			return true
		}
		end := c.CompletedAt.UnixMilli()
		if c.Status == "succeeded" && c.Output != nil && c.Output.Kind == "tool" && len(c.Output.Tools) > 0 {
			if now-end < 1800000 && (!hasNext || latestStart < end) {
				return true
			}
		} else if now-end < 60000 {
			return true
		}
		if !hasNext {
			latestStart, hasNext = start, true
		}
	}
	return false
}

// Older records can lack output metadata. Explicit tool and reasoning
// outputs, helper calls and unsuccessful requests are never answers.
func answered(c *call) bool {
	return !c.Side && c.CompletedAt != nil && c.Status == contract.RequestStatusSucceeded &&
		(c.Output == nil || c.Output.Kind == contract.OutputKindText)
}

// Prefer the newest running main call for action and the newest named
// main call for model.
func ownLane(id string, calls []*call) (lane, string, bool) {
	l := lane{id: id, act: "wait"}
	var latest, running *call
	model := ""
	for _, c := range calls {
		if c.Side {
			continue
		}
		if latest == nil {
			l.since = c.StartedAt.UnixMilli()
		}
		latest = c
		if c.CompletedAt == nil {
			running = c
		}
		if c.Model != "" {
			model = c.Model
		}
	}
	if latest == nil {
		l.synthetic = true
		return l, "", false
	}
	current := cmp.Or(running, latest)
	l.status = current.Status
	pending := running != nil || current.Status == contract.RequestStatusPending
	if !pending && current.Status != contract.RequestStatusSucceeded {
		return l, model, true
	}
	if answered(current) {
		l.completedAt = current.CompletedAt.UnixNano()
	}
	output := current.Output
	if pending {
		l.act = "think"
		if output != nil && output.Kind == "text" {
			l.act = "write"
		}
	}
	if output != nil && output.Kind == "tool" && len(output.Tools) > 0 {
		// Completed calls list distinct tools in first-seen order.
		for i, tool := range output.Tools {
			if pending || !slices.Contains(output.Tools[:i], tool) {
				l.tool = tool
			}
		}
		l.act = "think"
		if l.tool != "" {
			l.act = toolAct(l.tool)
		}
	}
	return l, model, false
}

func oldest(a, b lane) int { return cmp.Or(cmp.Compare(a.since, b.since), cmp.Compare(a.id, b.id)) }

// PrepareActivity decodes and groups one immutable snapshot off the host
// graph. Even an invalid snapshot is non-nil so Apply never retries it.
func PrepareActivity(raw json.RawMessage) *PreparedActivity {
	a, ok := readActivity(raw)
	return &PreparedActivity{valid: ok, activity: a}
}

func readActivity(raw json.RawMessage) (activity, bool) {
	var data contract.RequestActivity
	if json.Unmarshal(raw, &data) != nil || data.Now.IsZero() || data.Calls == nil {
		return activity{}, false
	}
	a := activity{at: data.Now, failovers: make(map[string]bool)}
	now := data.Now.UnixMilli()
	sessions := make(map[string][]*call)
	parents := make(map[string]string)
	var ids []string
	for i := range data.Calls {
		c := &data.Calls[i]
		id := string(c.SessionID)
		if id == "" || c.StartedAt.IsZero() || !c.Status.Valid() || c.OutputTokens < 0 || c.TotalTokens < 0 {
			return activity{}, false
		}
		if c.Output != nil {
			c.Output.Tools = slices.DeleteFunc(c.Output.Tools, func(tool string) bool { return tool == "" })
		}
		if !c.ClientType.Valid() {
			c.ClientType = contract.ClientUnknown
		}
		if sessions[id] == nil {
			ids = append(ids, id)
		}
		sessions[id] = append(sessions[id], c)
		if c.ParentSessionID != nil && *c.ParentSessionID != "" {
			parents[id] = string(*c.ParentSessionID)
		}
		a.rate += outputShare(c, now)
		if c.CompletedAt == nil {
			a.running = true
		} else if c.CompletedAt.After(a.lastEnd) {
			a.lastEnd = *c.CompletedAt
		}
	}
	a.rate /= 60
	byStart := func(x, y *call) int { return x.StartedAt.Compare(y.StartedAt) }
	trees := make(map[string][]*call)
	live := make(map[string][]string)
	for _, id := range ids {
		calls := sessions[id]
		slices.SortStableFunc(calls, byStart)
		root := rootOf(parents, id)
		trees[root] = append(trees[root], calls...)
		if active(calls, now) {
			live[root] = append(live[root], id)
		}
	}
	for root, group := range live {
		calls := trees[root]
		slices.SortStableFunc(calls, byStart)
		var m conversation
		own := sessions[root]
		m.lane, m.model, m.failed = ownLane(root, own)
		// Several short turns can finish in one polling interval, even at
		// the same timestamp. Keep one entry for each completed main call.
		for _, c := range own {
			if answered(c) {
				m.replies = append(m.replies, reply{at: c.CompletedAt.UnixNano(), tokens: int64(c.TotalTokens)})
			}
		}
		m.since = calls[0].StartedAt.UnixMilli()
		m.client = cmp.Or(string(calls[len(calls)-1].ClientType), "unknown")
		var child lane
		var childModel string
		for _, id := range group {
			if id == root {
				continue
			}
			clone, model, _ := ownLane(id, sessions[id])
			if clone.act == "wait" {
				continue
			}
			if child.id == "" || priority[clone.act] < priority[child.act] {
				child, childModel = clone, model
			}
			m.clones = append(m.clones, clone)
		}
		// A completed child remains in the activity history for a minute,
		// but only working children should hold up a parent's reply.
		if m.act == "wait" && child.id != "" {
			m.act, m.tool, m.model = child.act, child.tool, cmp.Or(childModel, m.model)
			m.failed, m.status = false, child.status
		} else if m.synthetic {
			continue
		}
		slices.SortFunc(m.clones, oldest)
		for _, c := range calls {
			m.rate += outputShare(c, now)
			if c.FailedServiceID != nil && *c.FailedServiceID != "" {
				// Index the full history here for replay suppression. The graph
				// only needs the newest failover to trigger a member's slip.
				key := string(c.SessionID) + "@" + c.StartedAt.Format(time.RFC3339Nano)
				a.failovers[key] = true
				m.failovers = append(m.failovers[:0], key)
			}
		}
		m.rate /= 60
		a.members = append(a.members, m)
	}
	// Rank overflow before posting to the UI. Keep the leading action
	// visible even if more than six conversations are working at once.
	slices.SortFunc(a.members, func(x, y conversation) int {
		if len(a.members) > maxOrbs {
			if order := cmp.Compare(priority[x.act], priority[y.act]); order != 0 {
				return order
			}
		}
		return oldest(x.lane, y.lane)
	})
	return a, true
}
