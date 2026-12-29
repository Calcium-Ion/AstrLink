package credentialbroker

import (
	"bufio"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/desktop/internal/agentinput"
	"github.com/QuantumNous/astrlink/desktop/internal/agentinput/terminalwire"
)

type terminalTestConn struct {
	*httptest.ResponseRecorder
	server net.Conn
}

func (c terminalTestConn) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return c.server, bufio.NewReadWriter(bufio.NewReader(c.server), bufio.NewWriter(c.server)), nil
}

func TestTerminalStepBindings(t *testing.T) {
	for _, mode := range []string{"complete", "partial", "withheld", "denied"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			ctx = context.WithValue(ctx, terminalPIDKey{}, os.Getpid())
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(exe)
			if err != nil {
				t.Fatal(err)
			}
			digest, err := agentinput.Fingerprint(exe)
			if err != nil {
				t.Fatal(err)
			}
			prompts := make(chan BrokerApproval, 1)
			b := &Broker{terminal: &terminalIdentity{file: info, digest: digest, path: exe}, present: func(_ context.Context, p BrokerApproval, _ Review) { prompts <- p }}
			scope, _ := apiFixture(t, b)
			marker, ok := b.protectInputs(scope, []InputField{{ID: "project", Label: "Project", Type: "text"}}, [][]byte{[]byte("private-project")})
			if !ok {
				t.Fatal("placeholder unavailable")
			}
			req, err := agentinput.Parse([]byte(`{"reason":"Run a sample","fields":[{"id":"project","label":"Project","type":"text","placeholder":"` + marker["project"] + `"},{"id":"team","label":"Team","type":"text"}],"target":{"type":"terminal","program":"example","prompts":[{"field":"team","via":"stdin","match":"Team:"},{"field":"project","via":"stdin","match":"Project:"}]}}`))
			if err != nil {
				t.Fatal(err)
			}
			view := BrokerApproval{Input: req, Fields: req.Fields, Host: exe, Scheme: "fields", Sources: []string{"manual"}}
			client, server := net.Pipe()
			deadline, _ := ctx.Deadline()
			_ = client.SetDeadline(deadline)
			done := make(chan struct{})
			go func() {
				defer close(done)
				b.serveTerminal(ctx, terminalTestConn{httptest.NewRecorder(), server}, view, &agentinput.Program{Path: exe}, agentinput.Runtime{}, scope)
			}()
			defer func() { cancel(); client.Close(); <-done }()
			in := bufio.NewReader(client)
			resp, err := http.ReadResponse(in, nil)
			if err != nil || resp.StatusCode != 101 {
				t.Fatal("upgrade", err)
			}
			defer resp.Body.Close()
			var ready terminalwire.Ready
			if terminalwire.Receive(in, &ready) != nil {
				t.Fatal("missing ready")
			}
			for step, id := range []string{"team", "project"} {
				if step == 1 && mode == "partial" {
					break
				}
				if terminalwire.Send(client, terminalwire.Event{Review: true, Step: step}) != nil {
					t.Fatal("review unavailable")
				}
				select {
				case p := <-prompts:
					if len(p.Fields) != 1 || p.Fields[0].ID != id || p.Input.Prompt.Field != id || p.Input.Destinations[0].Position != step+1 || p.Input.FilteredOutput != (step == 0 || mode != "withheld") {
						t.Fatal("incorrect review step")
					}
					a := BrokerAnswer{Source: "manual", TrustProgram: true, FilteredOutput: mode != "withheld", Values: []string{"private-team"}}
					if step == 1 {
						a.Values[0] = ""
						if mode == "denied" {
							a = BrokerAnswer{Source: "deny"}
						}
					}
					if err := b.Decide(p.ID, a); err != nil {
						t.Fatal(err)
					}
				case <-done:
					t.Fatal("terminal closed")
				case <-ctx.Done():
					t.Fatal("review stalled")
				}
				values, output, err := terminalwire.Take(in, req.ReviewStep(step))
				if step == 1 && mode == "denied" {
					if err == nil || err.Error() != "denied" || len(values) != 0 {
						t.Fatal("denial ignored")
					}
					<-done
					if len(b.State().Grants) != 1 {
						t.Fatal("denial consumed marker")
					}
					return
				}
				if err != nil || len(values) != 1 || string(values[0]) != "private-"+id || output != (mode != "withheld") {
					t.Fatal("wrong input", err)
				}
				agentinput.ClearValues(values)
			}
			event := terminalwire.Event{Delivered: true, Stdout: []byte("private-team")}
			if mode != "partial" {
				event.Stderr = []byte("private-project")
			}
			if terminalwire.Send(client, event) != nil {
				t.Fatal("failed to finish")
			}
			var reply terminalwire.Reply
			if terminalwire.Receive(in, &reply) != nil {
				t.Fatal("missing result")
			}
			<-done
			if strings.Contains(reply.Stdout+reply.Stderr, "private-") {
				t.Fatal("echo escaped")
			}
			if mode == "partial" {
				if reply.Input != "partial" || reply.Filled != 1 || len(b.State().Grants) != 1 {
					t.Fatal("partial status or unused marker lost")
				}
			} else if reply.Input != "filled" || reply.Filled != 2 || len(b.State().Grants) != 0 {
				t.Fatal("completed marker retained")
			}
			if mode == "complete" && strings.Count(reply.Stdout+reply.Stderr, "<PRIVATE_CUSTOM_INPUT_") != 2 || mode == "withheld" && reply.Output != "withheld" {
				t.Fatal("output decision changed")
			}
		})
	}
}
