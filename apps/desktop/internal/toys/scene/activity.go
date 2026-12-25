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

type lane struct {
	id, act, tool      string
	since, completedAt int64
	synthetic          bool
}
type conversation struct {
	lane
	client, model string
	rate          float64
	failed        bool
	clones        []lane
	failovers     []string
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

// A side call may itself be live, but it cannot end a tool wait.
func active(calls []*call, now int64) bool {
	var latestStart int64
	hasNext := false
	for _, c := range slices.Backward(calls) {
		start := c.StartedAt.UnixMilli()
		if start > now {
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
		if !c.Side && !hasNext {
			latestStart, hasNext = start, true
		}
	}
	return false
}

// Prefer the newest running main call for action, and the newest named
// main call for model. Only fall back to side calls if there are no others.
func ownLane(id string, calls []*call) (lane, string, bool) {
	l := lane{id: id, act: "wait"}
	if len(calls) == 0 {
		l.synthetic = true
		return l, "", false
	}
	l.since = calls[0].StartedAt.UnixMilli()
	onlySide := !slices.ContainsFunc(calls, func(c *call) bool { return !c.Side })
	var latest, running *call
	model := ""
	for _, c := range calls {
		if c.Side && !onlySide {
			continue
		}
		latest = c
		if c.CompletedAt == nil {
			running = c
		}
		if c.Model != "" {
			model = c.Model
		}
	}
	failed := running == nil && latest.Status != "succeeded" && latest.Status != "pending"
	pending := running != nil || latest.Status == "pending"
	if !pending && !failed {
		l.completedAt = latest.CompletedAt.UnixMilli()
	}
	output := cmp.Or(running, latest).Output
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
	return l, model, failed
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
		if id == "" || c.StartedAt.IsZero() || !c.Status.Valid() || c.OutputTokens < 0 {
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
	byStart := func(x, y *call) int { return cmp.Compare(x.StartedAt.UnixMilli(), y.StartedAt.UnixMilli()) }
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
		m.lane, m.model, m.failed = ownLane(root, sessions[root])
		m.since = calls[0].StartedAt.UnixMilli()
		m.client = cmp.Or(string(calls[len(calls)-1].ClientType), "unknown")
		for _, id := range group {
			if id == root {
				continue
			}
			clone, _, _ := ownLane(id, sessions[id])
			m.clones = append(m.clones, clone)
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
	slices.SortFunc(a.members, func(x, y conversation) int { return oldest(x.lane, y.lane) })
	return a, true
}
