// Package pricing values gateway calls at first-party API list prices. These
// reference amounts are independent of a subscription provider's quota debit.
package pricing

import (
	"crypto/sha256"
	"fmt"
	"math/big"
	"regexp"
	"strings"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/modelmeta"
)

// Plan/region catalogs are deliberately not fallback price sources. A service
// selects one canonical first-party supplier; explicit model bindings can name
// other canonical suppliers for multi-vendor services such as OpenCode.
var Providers = map[string]string{
	"openai": "OpenAI", "anthropic": "Anthropic", "moonshotai": "Moonshot AI",
	"zai": "Z.AI", "minimax": "MiniMax", "google": "Google", "deepseek": "DeepSeek",
	"alibaba": "Alibaba", "xai": "xAI", "mistral": "Mistral", "cohere": "Cohere",
	"meta": "Meta", "perplexity": "Perplexity", "stepfun": "StepFun", "inception": "Inception",
	"longcat": "LongCat", "bailing": "Bailing", "morph": "Morph", "nvidia": "NVIDIA",
}

type Price struct {
	Provider   string `json:"provider"`
	Model      string `json:"model"`
	Name       string `json:"name"`
	Expression string `json:"expression"`
}
type Catalog struct {
	Version     string    `json:"version"`
	GeneratedAt time.Time `json:"generated_at"`
	ActivatedAt time.Time `json:"activated_at"`
	ETag        string    `json:"etag"`
	Prices      []Price   `json:"prices"`
	// Models is what LLM Metadata says about each canonical supplier's
	// models; nil in a catalog saved before they were kept.
	Models   []modelmeta.Model `json:"models"`
	Warnings []string          `json:"warnings"`
}
type Status struct {
	Source    string     `json:"source"`
	Version   string     `json:"version"`
	UpdatedAt *time.Time `json:"updated_at"`
	CheckedAt *time.Time `json:"checked_at"`
	Error     string     `json:"error"`
	Models    int        `json:"models"`
	Warnings  []string   `json:"warnings"`
}
type Binding struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
}
type Config struct {
	Provider         string             `json:"provider"`
	Bindings         map[string]Binding `json:"bindings"`
	MonthlyBudgetUSD string             `json:"monthly_budget_usd"`
	BillingDay       int                `json:"billing_day"`
	TimeZone         string             `json:"time_zone"`
}

func DefaultConfig(kind contract.ServiceKind) Config {
	provider := map[contract.ServiceKind]string{"openai": "openai", "anthropic": "anthropic", "gemini": "google",
		"codex_subscription": "openai", "claude_subscription": "anthropic", "grok_subscription": "xai", "antigravity_subscription": "google", "kimi_coding": "moonshotai", "glm_coding": "zai", "minimax_coding": "minimax",
		"deepseek": "deepseek", "qwen": "alibaba", "moonshot": "moonshotai", "glm": "zai", "minimax": "minimax", "xai": "xai"}[kind]
	return Config{Provider: provider, Bindings: map[string]Binding{}, BillingDay: 1, TimeZone: "UTC"}
}

var decimalPattern = regexp.MustCompile(`^(0|[1-9][0-9]{0,9})(\.[0-9]{1,9})?$`)

func ParseUSD(s string) (*big.Rat, error) {
	if !decimalPattern.MatchString(s) {
		return nil, fmt.Errorf("invalid USD amount")
	}
	v, ok := new(big.Rat).SetString(s)
	if !ok {
		return nil, fmt.Errorf("invalid USD amount")
	}
	return v, nil
}
func (c Config) Validate() error {
	if c.Provider != "" && Providers[c.Provider] == "" {
		return fmt.Errorf("select a canonical official provider")
	}
	if c.BillingDay < 1 || c.BillingDay > 31 {
		return fmt.Errorf("billing_day must be 1–31")
	}
	if c.TimeZone == "" || c.TimeZone == "Local" {
		return fmt.Errorf("an IANA time zone is required")
	}
	if _, e := time.LoadLocation(c.TimeZone); e != nil {
		return fmt.Errorf("invalid time zone")
	}
	if c.MonthlyBudgetUSD != "" {
		if _, e := ParseUSD(c.MonthlyBudgetUSD); e != nil {
			return e
		}
	}
	if len(c.Bindings) > 1000 {
		return fmt.Errorf("too many bindings")
	}
	for model, b := range c.Bindings {
		if len(model) == 0 || len(model) > 256 || len(b.Model) == 0 || len(b.Model) > 256 || Providers[b.Provider] == "" {
			return fmt.Errorf("invalid official model binding")
		}
	}
	return nil
}

// Add built-in price aliases here; explicit service bindings take precedence.
var defaultBindings = map[string]Binding{
	"codex-auto-review": {Provider: "openai", Model: "gpt-5.6-luna"},
}

func (c Config) ResolveBinding(model string) Binding {
	if b, ok := c.Bindings[model]; ok {
		return b
	}
	if b, ok := defaultBindings[model]; ok && (c.Provider == b.Provider || c.Provider == "") {
		return b
	}
	return Binding{Provider: c.Provider, Model: model}
}

func (c Config) Resolve(model string, prices []Price) (Price, bool) {
	b := c.ResolveBinding(model)
	var match Price
	count := 0
	for _, p := range prices {
		if p.Model == b.Model && (b.Provider == p.Provider || b.Provider == "") {
			match = p
			count++
		}
	}
	return match, count == 1
}

// ResolveModel looks up a model's official metadata using its price binding.
// A grouped ID such as "auto/gpt-5.6" can also match its bare catalog name.
func (c Config) ResolveModel(model string, models []modelmeta.Model) (modelmeta.Model, bool) {
	if match, ok := c.resolveModelBinding(c.ResolveBinding(model), models); ok {
		return match, true
	}
	if fallback, ok := c.groupedModelBinding(model); ok {
		if match, ok := c.resolveModelBinding(fallback, models); ok {
			return match, true
		}
	}
	return modelmeta.Model{}, false
}

// resolveModelBinding matches one binding against the catalog. It returns a
// result only on a single, unambiguous match, mirroring Resolve.
func (c Config) resolveModelBinding(b Binding, models []modelmeta.Model) (modelmeta.Model, bool) {
	var match modelmeta.Model
	count := 0
	for _, r := range models {
		if r.Model == b.Model && (b.Provider == r.Provider || b.Provider == "") {
			match = r
			count++
		}
	}
	return match, count == 1
}

// groupedModelBinding supplies a fallback for an unbound, group-prefixed ID.
// A prefix can name the vendor a gateway route reaches (anthropic/<model>, or
// auto/anthropic/<model>) or a routing group that reaches several vendors
// (auto/<model>). The vendor prefix is more specific than the service's default
// provider; a routing group can reach any vendor, so its bare name matches
// only when the catalog lists it once.
func (c Config) groupedModelBinding(model string) (Binding, bool) {
	if _, bound := c.Bindings[model]; bound || model == contract.AstrLinkAutoModelID {
		return Binding{}, false
	}
	prefixes, bare, ok := splitModelPrefix(model)
	if !ok {
		return Binding{}, false
	}
	if bare == "auto" {
		// Each provider's "auto" names its own router.
		if c.Provider != "" && c.Provider != prefixes {
			return Binding{}, false
		}
		return Binding{Provider: prefixes, Model: bare}, true
	}
	// An explicit binding for the bare name is the operator's choice.
	if binding, bound := c.Bindings[bare]; bound {
		return binding, true
	}
	if provider := prefixedProvider(prefixes); provider != "" {
		return Binding{Provider: provider, Model: bare}, true
	}
	// A built-in alias still applies to a grouped id.
	if binding, ok := defaultBindings[bare]; ok && (c.Provider == "" || c.Provider == binding.Provider) {
		return binding, true
	}
	return Binding{Model: bare}, true
}

// splitModelPrefix separates every prefix of a grouped model id from the bare
// name a first-party catalog such as LLM Metadata lists: auto/anthropic/
// claude-sonnet-4.5 becomes auto/anthropic and claude-sonnet-4.5.
func splitModelPrefix(model string) (prefixes, bare string, ok bool) {
	slash := strings.LastIndexByte(model, '/')
	if slash <= 0 || slash == len(model)-1 {
		return "", "", false
	}
	return model[:slash], model[slash+1:], true
}

// prefixedProvider names the canonical provider a route prefix reaches. The
// segment nearest the model wins, so both anthropic/claude-sonnet-4.5 and
// auto/anthropic/claude-sonnet-4.5 reach Anthropic. An unknown group names no
// provider.
func prefixedProvider(prefixes string) string {
	for {
		segment := prefixes
		if slash := strings.LastIndexByte(prefixes, '/'); slash >= 0 {
			segment = prefixes[slash+1:]
		}
		if provider := canonicalProvider(segment); provider != "" {
			return provider
		}
		slash := strings.LastIndexByte(prefixes, '/')
		if slash < 0 {
			return ""
		}
		prefixes = prefixes[:slash]
	}
}

// canonicalProvider folds a vendor segment to the catalog provider it names.
func canonicalProvider(segment string) string {
	segment = strings.ToLower(strings.TrimSpace(segment))
	if Providers[segment] != "" {
		return segment
	}
	return ""
}

func AccountKey(service contract.Service) string {
	id := string(service.ID)
	if service.Subscription != nil {
		id += "/" + string(service.Subscription.Provider) + "/" + service.Subscription.ProviderAccountID
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(id)))
}

type BillingSummaryOptions struct {
	IncludeTokenBreakdown bool
}

type Amounts struct {
	AmountUSD string `json:"amount_usd"`
	Priced    int64  `json:"priced"`
	Unpriced  int64  `json:"unpriced"`
	Pending   int64  `json:"pending"`
	Revalued  int64  `json:"revalued"`
	Requests  int64  `json:"requests"`
}
type Group struct {
	Model    string `json:"model"`
	Provider string `json:"provider"`
	Amounts
}
type TokenGroup struct {
	TokenID string `json:"token_id"`
	Amounts
}
type ServiceGroup struct {
	ServiceID string `json:"service_id"`
	Amounts
}
type Summary struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
	Amounts
	ByModel   []Group        `json:"by_model"`
	ByToken   []TokenGroup   `json:"by_token"`
	ByService []ServiceGroup `json:"by_service"`
}
type Period struct {
	ID           string     `json:"id"`
	Kind         string     `json:"kind"`
	Start        time.Time  `json:"start"`
	End          time.Time  `json:"end"`
	ObservedAt   *time.Time `json:"observed_at"`
	UsedPercent  *float64   `json:"used_percent"`
	BudgetUSD    string     `json:"budget_usd"`
	RemainingUSD string     `json:"remaining_usd"`
	Coverage     string     `json:"coverage"`
	Summary      Summary    `json:"summary"`
}
type ServiceReport struct {
	Config  Config   `json:"config"`
	Periods []Period `json:"periods"`
}

func MonthBounds(now time.Time, day int, zone string) (time.Time, time.Time) {
	loc, _ := time.LoadLocation(zone)
	if loc == nil {
		loc = time.UTC
	}
	now = now.In(loc)
	boundary := func(y int, m time.Month) time.Time {
		last := time.Date(y, m+1, 0, 0, 0, 0, 0, loc).Day()
		return time.Date(y, m, min(day, last), 0, 0, 0, 0, loc)
	}
	start := boundary(now.Year(), now.Month())
	if start.After(now) {
		prev := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, loc).AddDate(0, -1, 0)
		start = boundary(prev.Year(), prev.Month())
	}
	next := time.Date(start.Year(), start.Month(), 1, 0, 0, 0, 0, loc).AddDate(0, 1, 0)
	return start.UTC(), boundary(next.Year(), next.Month()).UTC()
}
func Digest(parts ...string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(parts, "\n"))))
}
