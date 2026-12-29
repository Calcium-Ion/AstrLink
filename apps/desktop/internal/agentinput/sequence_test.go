package agentinput

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

const sequenceSpec = `{"reason":"Test an ordered form","fields":[{"id":"code","label":"Code","type":"secret"},{"id":"name","label":"Name","type":"text"},{"id":"pin","label":"PIN","type":"secret"}],"target":{"type":"terminal","program":"example","prompts":[{"field":"name","via":"stdin","match":"Name:"},{"field":"pin","via":"stdin","match":"PIN:"},{"field":"code","via":"stdin","match":"Code:"}]}}`

func sequenceClient(mode string, reader *bufio.Reader) int {
	for i, label := range []string{"Name:", "PIN:", "Code:"} {
		if mode == "short" && i == 1 {
			return 0
		}
		if mode == "wrong" && i == 1 {
			label = "Code:"
		}
		var line string
		var err error
		if mode == "mixed" && i > 0 {
			response, askErr := exec.Command(os.Getenv("SSH_ASKPASS"), label).Output()
			line, err = string(response), askErr
		} else {
			// Deliberately omit a newline between successive prompts.
			fmt.Fprint(os.Stderr, label, " ")
			line, err = reader.ReadString('\n')
		}
		if err != nil || line != fmt.Sprintf("fixture-%d\n", i) {
			return 1
		}
	}
	fmt.Fprint(os.Stdout, "matched")
	return 0
}

func TestPromptSequence(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"stdin", "mixed", "short", "denied", "wrong"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
			defer cancel()
			raw := sequenceSpec
			if mode == "mixed" {
				raw = strings.ReplaceAll(raw, `"via":"stdin"`, `"via":"askpass"`)
				raw = strings.Replace(raw, `"via":"askpass"`, `"via":"stdin"`, 1)
			}
			req, err := Parse([]byte(raw))
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(ctx, exe, "client")
			cmd.Env = append(os.Environ(), "ASTRLINK_FIXTURE_CLIENT=sequence-"+mode)
			var answers [][]byte
			denied := errors.New("denied")
			result, delivered, err := runPrompt(ctx, cmd, req, func(live context.Context) ([][]byte, bool, error) {
				step := len(answers)
				view := req.ReviewStep(step)
				if live.Err() != nil || view == nil || len(view.Fields) != 1 || view.Fields[0].ID != []string{"name", "pin", "code"}[step] || view.Destinations[0].Position != step+1 {
					t.Fatal("wrong field or order")
				}
				if mode == "denied" && step == 1 {
					return nil, false, denied
				}
				value := fmt.Appendf(nil, "fixture-%d", step)
				answers = append(answers, value)
				return [][]byte{value}, true, nil
			}, false)
			if ctx.Err() != nil {
				t.Fatal(ctx.Err())
			}
			for _, answer := range answers {
				if !bytes.Equal(answer, make([]byte, len(answer))) {
					t.Fatal("answer retained")
				}
			}
			switch mode {
			case "wrong":
				if !errors.Is(err, ErrTargetChanged) || len(answers) != 1 {
					t.Fatal("unexpected input accepted", err)
				}
			case "denied":
				if !errors.Is(err, denied) || len(answers) != 1 {
					t.Fatal("denial ignored", err)
				}
			case "short":
				if err != nil || !delivered || len(answers) != 1 || result.ExitCode != 0 {
					t.Fatal("unexpected extra review", err)
				}
			default:
				if err != nil || !delivered || len(answers) != 3 || result.ExitCode != 0 || string(result.Stdout) != "matched" {
					t.Fatal("sequence failed", len(answers), err, result.ExitCode)
				}
			}
		})
	}
}

func TestPromptGrammar(t *testing.T) {
	for _, change := range [][2]string{
		{`"prompts":`, `"prompt":{"field":"code","via":"stdin","match":"Code:"},"prompts":`},
		{`"field":"code"`, `"field":"pin"`}, {`"name","via":"stdin"`, `"name","via":"askpass"`},
		{`"Code:"`, `"PIN:"`}, {`"prompts":`, `"stdin":{"field":"name"},"prompts":`},
		{`"terminal"`, `"process"`}, {`"prompts":`, `"args":[{"field":"name"}],"prompts":`},
	} {
		if _, err := Parse([]byte(strings.Replace(sequenceSpec, change[0], change[1], 1))); err == nil {
			t.Error("invalid prompt plan", change[1])
		}
	}
}
