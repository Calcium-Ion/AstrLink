// Package clientcatalog describes the local clients known to the desktop
// and Core. Token file formats and skill installation behavior stay with
// their handlers; the same catalog is imported by the desktop UI.
package clientcatalog

import (
	"cmp"
	_ "embed"
	"encoding/json"
	"iter"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/QuantumNous/astrlink/core/contract"
)

type Client struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Command string   `json:"command"`
	Npm     string   `json:"npm"`
	Request *Request `json:"request"`
	// Environment maps a shell marker to its accepted values. An empty list
	// accepts any non-empty value (e.g. a per-session ID).
	Environment   map[string][]string `json:"environment"`
	Update        *Update             `json:"update"`
	EditorAliases []string            `json:"editorAliases"`
	Skill         *Skill              `json:"skill"`
	Token         *Token              `json:"token"`
	ACP           *ACP                `json:"acp"`
}

type Token struct {
	Kind      string   `json:"kind"`
	Protocols []string `json:"protocols"`
}

// Request keeps the wire type stable even when the setup ID or label differs.
// Only explicit products and prefixes are eligible for HTTP matching.
type Request struct {
	Type     contract.ClientType `json:"type"`
	Name     string              `json:"name"`
	Products []string            `json:"products"`
	Prefixes []string            `json:"prefixes"`
}

type Update struct {
	Order     int      `json:"order"`
	Name      string   `json:"name"`
	Guide     string   `json:"guide"`
	LegacyNpm []string `json:"legacyNpm"`
	Brew      []string `json:"brew"`
}

type Skill struct {
	Order int `json:"order"`
	// ID preserves the identifiers in installed skill receipts.
	ID     string `json:"id"`
	Shared bool   `json:"shared"`
	// Home overrides the default .<id> directory relative to the user's home.
	Home string `json:"home"`
}

// BaseDir is the directory containing this client's global skills directory.
func (s Skill) BaseDir(home string) string {
	if s.Shared {
		return filepath.Join(home, ".agents")
	}
	if s.Home != "" {
		return filepath.Join(home, filepath.FromSlash(s.Home))
	}
	return filepath.Join(home, "."+s.ID)
}

type ACP struct {
	// An empty command means the client executable speaks ACP itself.
	Command string   `json:"command"`
	Args    []string `json:"args"`
	// Package pins the connector prepared for a local client.
	Package        string `json:"package"`
	ClientEnv      string `json:"clientEnv"`
	ClientShim     bool   `json:"clientShim"` // The adapter can launch a Windows .cmd client directly.
	RequiresClient bool   `json:"requiresClient"`
}

//go:embed clients.json
var manifest []byte

var entries = func() []Client {
	var clients []Client
	if err := json.Unmarshal(manifest, &clients); err != nil {
		panic(err)
	}
	return clients
}()

var (
	byID            = map[string]Client{}
	bySkill         = map[string]Client{}
	byName          = map[string]Client{}
	byProduct       = map[string]contract.ClientType{}
	productPrefixes = map[string]contract.ClientType{}
)

func init() {
	for _, c := range entries {
		byID[c.ID] = c
		aliases := []string{c.ID, c.Name, c.Command}
		if c.Skill != nil {
			bySkill[c.Skill.ID] = c
			aliases = append(aliases, c.Skill.ID)
		}
		if r := c.Request; r != nil {
			aliases = append(aliases, string(r.Type), r.Name)
			aliases = append(aliases, r.Products...)
			for _, product := range r.Products {
				byProduct[product] = r.Type
			}
			for _, prefix := range r.Prefixes {
				productPrefixes[prefix] = r.Type
			}
		}
		for _, alias := range aliases {
			if alias != "" {
				byName[strings.ToLower(alias)] = c
			}
		}
	}
}

// All iterates over the built-in, read-only definitions.
func All() iter.Seq[Client] { return slices.Values(entries) }

func Find(id string) (Client, bool) {
	c, ok := byID[id]
	return c, ok
}

func FindSkill(id string) (Client, bool) {
	c, ok := bySkill[id]
	return c, ok
}

// Identify resolves a reported name, alias or command for display. Use Find or
// FindSkill instead when a caller must supply an exact capability ID.
func Identify(name string) (Client, bool) {
	c, ok := byName[strings.ToLower(strings.TrimSpace(name))]
	return c, ok
}

// ReportedID accepts a client-supplied display name such as "JetBrains GoLand"
// or "Zed/0.2". Match whole words so "Pi" cannot match "Copilot".
func ReportedID(name string) string {
	if c, ok := Identify(name); ok {
		return c.ID
	}
	words := strings.FieldsFunc(strings.ToLower(name), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	label := " " + strings.Join(words, " ") + " "
	for _, c := range entries {
		for _, alias := range c.EditorAliases {
			if strings.Contains(label, " "+alias+" ") {
				return c.ID
			}
		}
	}
	return ""
}

// ShellHost identifies the tool running a local command. Environment values
// are never copied to activity or used to authorize an operation.
func ShellHost(getenv func(string) string) Client {
	if client, ok := Identify(getenv("AI_AGENT")); ok {
		return client
	}
	for _, c := range entries {
		for key, accepted := range c.Environment {
			if v := getenv(key); v != "" && (len(accepted) == 0 || slices.Contains(accepted, v)) {
				return c
			}
		}
	}
	return Client{}
}

func Name(id string) string {
	if c, ok := Find(id); ok {
		return c.Name
	}
	return id
}

// SkillClients preserves the installer order independently of token setup.
func SkillClients() []Client {
	var clients []Client
	for _, c := range entries {
		if c.Skill != nil {
			clients = append(clients, c)
		}
	}
	slices.SortFunc(clients, func(a, b Client) int { return cmp.Compare(a.Skill.Order, b.Skill.Order) })
	return clients
}

func UpdateClients() []Client {
	var clients []Client
	for _, c := range entries {
		if c.Update != nil {
			clients = append(clients, c)
		}
	}
	slices.SortFunc(clients, func(a, b Client) int { return cmp.Compare(a.Update.Order, b.Update.Order) })
	return clients
}
