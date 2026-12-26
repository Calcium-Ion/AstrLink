package acprelay

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"time"

	"github.com/QuantumNous/astrlink/core/clientcatalog"
)

const usage = `usage: astrlink-acp [--instance default|dev] role list | show ID | create|update|enable|disable|delete ID --plan [--from-stdin] [--if-revision REV] [--json]
       astrlink-acp run --role ID [--selection auto|named] [--reason TEXT] [--if-revision REV] [--model ID] [--effort ID] [--caller TOOL] [--approval desktop|caller] [--async] -- TASK
       astrlink-acp access list | show ID | probe ID [--as caller|executor] [--model ID] | set ID --caller on|off | set ID --executor on|off | set ID --from-stdin | editor zed|jetbrains --routes ID,... (changes require --plan)
       astrlink-acp change apply|status ID [--json]
       astrlink-acp role create ID --name NAME --executor ROUTE --when TEXT [--instructions TEXT] [--model ID] [--effort ID] [--mode ID] [--approval manual|caller|auto] --plan
       astrlink-acp role create ID --name NAME --members ROLE,ROLE --when TEXT [--instructions TEXT] --plan
       astrlink-acp role update ID [--members ROLE,ROLE] [--name NAME] [--executor ROUTE] [--when TEXT] [--instructions TEXT] [--model ID] [--effort ID] [--mode ID] [--approval manual|caller|auto] [--if-revision REV] --plan
       astrlink-acp [--instance default|dev | --remote profile] list
       astrlink-acp [--instance default|dev] stdio <route-id> [--cwd directory]
       astrlink-acp [--instance default|dev] stdio --role ID [--cwd directory]
       astrlink-acp [--instance default|dev] mcp [--role ID ...] [--cwd directory]
       astrlink-acp [--instance default|dev] run <route-id> [--cwd directory] [--session id] [--caller tool] [--approval desktop|caller] [--async] -- <task>
       astrlink-acp [--instance default|dev | --remote profile] permit allow|deny|ask <ticket>
       astrlink-acp login <https://server> [--name profile] [--token-file file]
       astrlink-acp --remote profile run <worker/agent> --project alias [--approval web|caller] [--async] -- <task>
       astrlink-acp --remote profile stdio <worker/agent> --project alias
       astrlink-acp worker --server <https://server> --project alias=/absolute/path --agent id [--token-file file]
       astrlink-acp [--remote profile] install-skill <redaction-placeholders|acp-delegate> --client tool-id [--approval manual|caller|ask] [--pi-extension]
       astrlink-acp install-extension pi
       astrlink-acp [--instance default|dev | --remote profile] status|result|cancel <task-id>
       astrlink-acp [--instance default|dev | --remote profile] wait <task-id> [--timeout seconds] [--after cursor]
       astrlink-acp [--instance default|dev | --remote profile] watch <task-id> [--once] [--after cursor]
       astrlink-acp [--instance default|dev | --remote profile] approve|deny|ask <task-id> <request-id>
stdio --role uses a local single role. The ACP client handles tool approvals.
mcp serves local roles and groups over stdio. Repeat --role to limit the available roles.
Group roles require --async and run 2 to 8 single roles in parallel.
With --async the relay keeps the task alive. Use wait for approvals and completion, and result for the final output.
Use watch for a stream of notification lines. Use watch --once for one event without periodic progress replies.
Use a dedicated ACP token via --token-file or ASTRLINK_ACP_TOKEN, never an inference key.
Use --caller to label the calling tool in call history when auto-detection is unavailable.
For synchronous --approval caller, read JSON events on stderr while run stays active.
Use permit with the same profile or instance to answer once or hand off to the operator.`

// RunCLI is the entry point of the separately installed relay launcher. Its
// pathname is deliberately outside the debugging CLI's host allow rules.
func RunCLI(ctx context.Context, args []string, input io.Reader, output, log io.Writer) error {
	return runCLI(ctx, args, input, output, log, descriptorPath)
}

func runCLI(ctx context.Context, args []string, input io.Reader, output, log io.Writer, find func(string) (string, error)) error {
	return runWithPaths(ctx, args, input, output, log, find, profilePath)
}

func runWithPaths(ctx context.Context, args []string, input io.Reader, output, log io.Writer, find, findProfile func(string) (string, error)) error {
	flags := flag.NewFlagSet("astrlink-acp", flag.ContinueOnError)
	flags.SetOutput(log)
	remote := flags.String("remote", "", "stored ACP server profile")
	instance := flags.String("instance", "", "desktop instance")
	flags.Usage = func() { fmt.Fprintln(log, usage) }
	if err := flags.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		return err
	}
	args = flags.Args()
	if len(args) == 0 {
		return errors.New(usage)
	}
	var requestedRemote bool
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "remote" {
			requestedRemote = true
		}
	})
	if requestedRemote && (*instance != "" || !routeID.MatchString(*remote)) {
		return errors.New("choose a valid remote profile or a desktop instance")
	}
	switch args[0] {
	case "mcp":
		if *remote != "" {
			return errors.New("MCP requires a local ACP Link instance")
		}
		return runMCP(ctx, args[1:], *instance, input, output, log, find)
	case "worker", "login":
		if *instance != "" || *remote != "" {
			return errors.New("worker and login take a server address directly")
		}
		if args[0] == "worker" {
			return runWorker(ctx, args[1:], log)
		}
		return login(ctx, args[1:], output, log, findProfile)
	case "install-extension":
		if len(args) != 2 || args[1] != "pi" {
			return errors.New(usage)
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		return installWatcher(home, output)
	case "install-skill":
		return installSkill(args[1:], *remote, output, log)
	}
	h := hello{Mode: args[0], Client: clientcatalog.ShellHost(os.Getenv).Name}
	if h.Client == "" {
		h.Client = "CLI"
	}
	if h.Mode == "watch" {
		return watchTask(ctx, args, output, log, func(q hello) (*taskView, error) {
			conn, _, answer, err := connectCLI(ctx, *remote, *instance, q, find, findProfile)
			if err != nil {
				return nil, err
			}
			conn.Close()
			return answer.Task, nil
		})
	}
	if h.Mode == "role" || h.Mode == "access" || h.Mode == "change" {
		if *remote != "" {
			return errors.New("configuration commands are local only")
		}
		q, err := parseConfig(args, input, log)
		if err != nil {
			return err
		}
		h.Mode, h.Config = "config", q
		if q.Resource == "role" && (q.Operation == "list" || q.Operation == "show") {
			h.Directory, err = os.Getwd()
			if err != nil {
				return err
			}
		}
	}
	var task, session string
	var async bool
	switch h.Mode {
	case "config":
	case "status", "result", "cancel", "wait", "approve", "deny", "ask":
		if err := parseTaskCommand(&h, args, log); err != nil {
			return err
		}
	case "list":
		if len(args) != 1 {
			return errors.New(usage)
		}
	case "permit":
		if len(args) != 3 || (args[1] != "allow" && args[1] != "deny" && args[1] != "ask") || len(args[2]) != 48 {
			return errors.New(usage)
		}
		h.Decision, h.Ticket = args[1], args[2]
	case "stdio", "run":
		if len(args) < 2 {
			return errors.New(usage)
		}
		h.Agent = args[1]
		if h.Agent == "--role" {
			if *remote != "" || len(args) < 3 || !routeID.MatchString(args[2]) {
				return errors.New("expected a local role ID after --role")
			}
			h.Role = &RoleRequest{ID: args[2]}
			h.Agent = ""
			args = args[1:]
		}
		var cwd string
		if *remote == "" {
			var err error
			cwd, err = os.Getwd()
			if err != nil {
				return err
			}
		}
		opts := flag.NewFlagSet(h.Mode, flag.ContinueOnError)
		opts.SetOutput(log)
		if *remote != "" {
			opts.StringVar(&h.Project, "project", "", "remote project alias")
		} else {
			opts.StringVar(&h.Directory, "cwd", cwd, "absolute project directory")
		}
		opts.StringVar(&session, "session", "", "resume an existing ACP session")
		reviewer := "desktop"
		if *remote != "" {
			reviewer = "web"
		}
		if h.Mode == "run" {
			if q := h.Role; q != nil {
				opts.StringVar(&q.Selection, "selection", "named", "auto or named")
				opts.StringVar(&q.Reason, "reason", "", "short role fit summary")
				opts.StringVar(&q.Revision, "if-revision", "", "expected role revision")
				opts.StringVar(&q.Model, "model", "", "one-off model ID")
				opts.StringVar(&q.Effort, "effort", "", "one-off thinking level ID")
			}
			opts.BoolVar(&async, "async", false, "run in the relay and return a task ID")
			opts.Func("caller", "calling tool name or ID for local activity", func(name string) error {
				client, ok := clientcatalog.Identify(name)
				if !ok {
					return errors.New("unknown calling tool")
				}
				h.Client = client.Name
				return nil
			})
			opts.StringVar(&h.Approval, "approval", reviewer, "who reviews tool requests: "+reviewer+" or caller")
		}
		if err := opts.Parse(args[2:]); err != nil {
			return err
		}
		if *remote != "" && !routeID.MatchString(h.Project) {
			return errors.New("a valid --project alias is required for remote calls")
		}
		if h.Mode == "run" {
			switch h.Approval {
			case reviewer:
				// An omitted flag inherits the role policy. An explicit operator
				// choice overrides it, including for saved auto roles.
				h.Approval = ""
				opts.Visit(func(f *flag.Flag) {
					if f.Name == "approval" {
						h.Approval = "manual"
					}
				})
			case "caller":
			default:
				return fmt.Errorf("approval must be %s or caller", reviewer)
			}
			task = strings.Join(opts.Args(), " ")
			if strings.TrimSpace(task) == "" {
				return errors.New(usage)
			}
			if h.Role != nil && !async && h.Approval == "caller" {
				return errors.New("use --async for caller-reviewed role tasks")
			}
			if async || h.Role != nil {
				h.Foreground = !async
				h.Mode, h.Task, h.Session = "start", task, session
				if data, err := json.Marshal(h); err != nil || len(data)+64 > helloLimit {
					return errors.New("async task exceeds the request limit")
				}
			}
		} else if opts.NArg() != 0 || session != "" {
			return errors.New(usage)
		}
	default:
		return errors.New(usage)
	}
	conn, reader, answer, err := connectCLI(ctx, *remote, *instance, h, find, findProfile)
	if err != nil {
		return err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if h.Mode == "start" || taskCommand(h.Mode) {
		if answer.Task == nil {
			return errors.New("relay does not support asynchronous tasks")
		}
		if h.Role != nil && !async {
			conn.Close()
			return followRole(ctx, h, answer.Task.ID, output, log, *instance, find, findProfile)
		}
		return json.NewEncoder(output).Encode(answer.Task)
	}
	switch h.Mode {
	case "config":
		if len(answer.Config) == 0 {
			return errors.New("configuration response missing")
		}
		return json.NewEncoder(output).Encode(answer.Config)
	case "permit":
		return nil
	case "list":
		if answer.Agents == nil {
			answer.Agents = []Destination{}
		}
		return json.NewEncoder(output).Encode(answer.Agents)
	case "stdio":
		return relayStdio(input, output, conn, reader)
	}
	return runDelegate(conn, reader, h, session, task, output, log, *remote != "", nil)
}

func runDelegate(conn net.Conn, reader *bufio.Reader, h hello, session, task string, output, log io.Writer, remote bool, report func(SessionSettings, error)) error {
	agent := delegate{in: reader, out: json.NewEncoder(conn), text: output, log: log, caller: h.Approval == "caller", remote: remote}
	_ = conn.SetDeadline(time.Now().Add(adapterStartupTimeout))
	if err := agent.initialize(); err != nil {
		return err
	}
	_ = conn.SetDeadline(time.Now().Add(time.Minute))
	setup := map[string]any{"cwd": h.Directory, "mcpServers": []any{}}
	method := "session/new"
	if session != "" {
		method = "session/load"
		setup["sessionId"] = session
	}
	result, err := agent.call(method, setup)
	if err != nil {
		return err
	}
	if session == "" {
		var s struct{ SessionID string }
		if json.Unmarshal(result, &s) != nil || s.SessionID == "" {
			return errors.New("agent did not return a session ID")
		}
		session = s.SessionID
	}
	prompt := []textBlock{{"text", task}}
	if h.bound != nil {
		options, err := agent.configure(session, result, h.bound.Requested)
		report(options.Current, err)
		if err != nil {
			return err
		}
		if h.instructions != "" {
			prompt = []textBlock{{"text", h.instructions + "\n\n"}, {"text", task}}
		}
	}
	_ = conn.SetDeadline(time.Time{})
	if agent.caller {
		if err := json.NewEncoder(log).Encode(map[string]string{"event": "session", "sessionId": session}); err != nil {
			return err
		}
	} else {
		fmt.Fprintln(log, "ACP session:", session)
	}
	result, err = agent.call("session/prompt", map[string]any{"sessionId": session, "prompt": prompt})
	if err != nil {
		return err
	}
	var completed struct{ StopReason string }
	if json.Unmarshal(result, &completed) != nil || completed.StopReason == "" {
		return errors.New("invalid prompt response")
	}
	if completed.StopReason != "end_turn" {
		return fmt.Errorf("agent stopped: %s", completed.StopReason)
	}
	_, err = fmt.Fprintln(output)
	return err
}

type delegate struct {
	in        *bufio.Reader
	out       *json.Encoder
	text, log io.Writer
	next      int
	caller    bool
	remote    bool
}

func (d *delegate) call(method string, params any) (json.RawMessage, error) {
	return d.callWithUpdates(method, params, nil)
}

func (d *delegate) callWithUpdates(method string, params any, update func(json.RawMessage)) (json.RawMessage, error) {
	d.next++
	id := fmt.Sprint(d.next)
	if err := d.out.Encode(map[string]any{"jsonrpc": "2.0", "id": d.next, "method": method, "params": params}); err != nil {
		return nil, err
	}
	for {
		var m message
		if err := readJSON(d.in, &m, frameLimit); err != nil {
			return nil, err
		}
		switch {
		case m.Method == "" && string(m.ID) == id:
			if m.Error != nil {
				return nil, agentError(m.Error.Message)
			}
			return m.Result, nil
		case m.Method != "" && len(m.ID) > 0:
			reply := message{Version: "2.0", ID: m.ID, Error: &rpcError{-32601, "unsupported client capability"}}
			if m.Method == "session/request_permission" {
				reply = rpcResult(m.ID, map[string]any{"outcome": map[string]string{"outcome": "cancelled"}})
			}
			if err := d.out.Encode(reply); err != nil {
				return nil, err
			}
		case m.Method == "_relay/permission":
			if d.caller {
				event := "permission"
				if len(m.Params) == 0 {
					event = "desktop"
					if d.remote {
						event = "web"
					}
				}
				if err := json.NewEncoder(d.log).Encode(map[string]any{"event": event, "request": m.Params}); err != nil {
					return nil, err
				}
			} else {
				if d.remote {
					fmt.Fprintln(d.log, "Answer the permission request in the server web console → ACP Link → Calls.")
				} else {
					fmt.Fprintln(d.log, "Answer the permission request in AstrLink → ACP Link → Tasks.")
				}
			}
		case m.Method == "session/update" && update != nil:
			update(m.Params)
		case m.Method == "session/update" && method == "session/prompt":
			var p struct {
				Update struct {
					SessionUpdate, Title string
					Content              textBlock
				}
			}
			if json.Unmarshal(m.Params, &p) != nil {
				continue
			}
			switch p.Update.SessionUpdate {
			case "agent_message_chunk":
				if p.Update.Content.Type == "text" {
					if _, err := io.WriteString(d.text, p.Update.Content.Text); err != nil {
						return nil, err
					}
				}
			case "tool_call":
				title := short(p.Update.Title, 300)
				if d.caller {
					if err := json.NewEncoder(d.log).Encode(map[string]string{"event": "tool", "title": title}); err != nil {
						return nil, err
					}
				} else {
					fmt.Fprintln(d.log, title)
				}
			}
		}
	}
}
func (d *delegate) initialize() error {
	initialized, err := d.call("initialize", map[string]any{"protocolVersion": 1, "clientCapabilities": map[string]any{}})
	if err != nil {
		return err
	}
	var negotiated struct{ ProtocolVersion int }
	if json.Unmarshal(initialized, &negotiated) != nil || negotiated.ProtocolVersion != 1 {
		return errors.New("the route did not negotiate ACP v1")
	}
	return nil
}

func followRole(ctx context.Context, h hello, id string, out, log io.Writer, instance string, find, profile func(string) (string, error)) error {
	q := hello{Mode: "wait", Client: h.Client, TaskID: id, Timeout: 30}
	for {
		conn, _, answer, err := connectCLI(ctx, "", instance, q, find, profile)
		if err != nil {
			return err
		}
		conn.Close()
		t := answer.Task
		if t == nil || t.ID != id {
			return errors.New("unexpected role task receipt")
		}
		switch t.Status {
		case "running":
		case "awaiting_user":
			if q.After != t.Cursor {
				fmt.Fprintln(log, "Review the permission request in ACP Link.")
			}
			q.After = t.Cursor
		case "completed":
			if t.Output == nil {
				if q.Mode == "result" {
					return errors.New("missing role task output")
				}
				q.Mode = "result"
				continue
			}
			fmt.Fprintln(log, "ACP session:", t.Session)
			_, err = fmt.Fprintln(out, *t.Output)
			return err
		default:
			return fmt.Errorf("delegation %s: %s", t.Status, t.Failure)
		}
	}
}
