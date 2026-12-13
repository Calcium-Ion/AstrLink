package clientcatalog

import (
	"io/fs"
	"strings"
	"testing"

	"github.com/QuantumNous/astrlink/core/contract"
)

func TestCanonicalClientCapabilities(t *testing.T) {
	ids, skills, orders := map[string]bool{}, map[string]bool{}, map[int]bool{}
	for c := range All() {
		if c.ID == "" || c.Name == "" || ids[c.ID] {
			t.Fatalf("missing or duplicate client identity: %+v", c)
		}
		ids[c.ID] = true
		if c.Skill != nil {
			if c.Skill.ID == "" || skills[c.Skill.ID] || c.Skill.Order < 1 || orders[c.Skill.Order] {
				t.Fatalf("%s: invalid skill identity/order", c.ID)
			}
			if dir := c.Skill.Home; dir != "" && (c.Skill.Shared || !fs.ValidPath(dir) || dir == "." || strings.ContainsAny(dir, "\\:$`\"")) {
				t.Fatalf("%s: invalid private skill directory %q", c.ID, dir)
			}
			skills[c.Skill.ID] = true
			orders[c.Skill.Order] = true
		}
		if c.Token != nil {
			switch c.Token.Kind {
			case "file", "paste", "link", "guide", "unsupported":
			default:
				t.Fatalf("%s: unknown token setup kind %s", c.ID, c.Token.Kind)
			}
		}
		if c.ACP != nil && (c.Command == "" || (c.ACP.Command != "" && c.ACP.Package == "")) {
			t.Fatalf("%s: invalid ACP preset", c.ID)
		}
	}
}

func TestReportedID(t *testing.T) {
	for name, want := range map[string]string{
		"Zed/0.2": "zed", "JetBrains GoLand": "jetbrains", "IntelliJ IDEA": "jetbrains",
		"Claude Code": "claude", "pi": "pi", "PI-CODING-AGENT": "pi",
		"oi/0.1.22": "oi", "OI": "oi", "coin": "",
		"agy/1.5.30": "antigravity", "Antigravity CLI": "antigravity", "agyles": "",
		"unrecognized": "", "CLI": "", "Copilot plugin": "", "piñata": "",
	} {
		if got := ReportedID(name); got != want {
			t.Errorf("ReportedID(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestShellHost(t *testing.T) {
	for _, test := range []struct {
		env  map[string]string
		want string
	}{
		{nil, ""},
		{map[string]string{"AI_AGENT": "unrecognized", "PI_CODING_AGENT_DIR": "/tools/pi"}, ""},
		{map[string]string{"AI_AGENT": "pi", "CODEX_THREAD_ID": "inherited"}, "Pi"},
		{map[string]string{"PI_CODING_AGENT": "true"}, "Pi"},
		{map[string]string{"PI_SESSION_ID": "current"}, "Pi"},
		{map[string]string{"PI_CODING_AGENT": "false"}, ""},
		{map[string]string{"AI_AGENT": "pi-coding-agent"}, "Pi"},
		{map[string]string{"AI_AGENT": "dsh"}, "DeepSeek Harness"},
		{map[string]string{"AI_AGENT": "oi"}, "oi"},
		{map[string]string{"AI_AGENT": "agy"}, "Antigravity"},
		{map[string]string{"OI_SESSION_ID": "current"}, "oi"},
		{map[string]string{"OI_OFFLINE": "1", "OI_MODEL": "my-default"}, ""},
		{map[string]string{"CLAUDECODE": "1"}, "Claude Code"},
		{map[string]string{"CODEX_THREAD_ID": "current"}, "Codex"},
		{map[string]string{"CODEX_SANDBOX": "seatbelt"}, "Codex"},
		{map[string]string{"CURSOR_TRACE_ID": "current"}, "Cursor"},
	} {
		if got := ShellHost(func(key string) string { return test.env[key] }).Name; got != test.want {
			t.Errorf("ShellHost(%v) = %q, want %q", test.env, got, test.want)
		}
	}
	for id, want := range map[string]string{
		"pi": "Pi", "codex": "Codex", "claude": "Claude Code", "cursor": "Cursor",
		"dsh": "DeepSeek Harness", "grok": "Grok Build", "agy": "Antigravity",
	} {
		if got, ok := FindSkill(id); !ok || got.Name != want {
			t.Errorf("FindSkill(%q) = %q, want %q", id, got.Name, want)
		}
	}
}

func TestIdentityMappings(t *testing.T) {
	types := map[contract.ClientType]string{}
	orders := map[int]string{}
	for c := range All() {
		names := []string{c.ID, c.Name, c.Command}
		if c.Skill != nil {
			names = append(names, c.Skill.ID)
		}
		if u := c.Update; u != nil {
			if u.Order <= 0 || orders[u.Order] != "" || c.Command == "" || u.Guide == "" || (len(u.LegacyNpm) > 0 && c.Npm == "") {
				t.Errorf("%s: invalid update capability: %+v", c.ID, u)
			}
			orders[u.Order] = c.ID
		}
		if r := c.Request; r != nil {
			if !r.Type.Valid() || r.Type == contract.ClientUnknown || types[r.Type] != "" {
				t.Errorf("%s: invalid or duplicate request type %q", c.ID, r.Type)
			}
			types[r.Type] = c.ID
			names = append(names, string(r.Type), r.Name)
			names = append(names, r.Products...)
			for _, product := range r.Products {
				if product == "" || clientProduct(strings.ToLower(product)) != r.Type {
					t.Errorf("%s: missing or ambiguous product %q", c.ID, product)
				}
			}
			for _, prefix := range r.Prefixes {
				if prefix == "" || clientProduct(prefix+"test") != r.Type {
					t.Errorf("%s: invalid product prefix %q", c.ID, prefix)
				}
			}
		}
		for _, name := range names {
			if found, ok := Identify(name); name != "" && (!ok || found.ID != c.ID) {
				t.Errorf("%s: %q resolves to %q", c.ID, name, found.ID)
			}
		}
	}
}
