package routing

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// Billing says how a candidate is paid for. It informs the preview and the
// Routing window; it never refuses a candidate (only an exclude switch in
// routing.toml, or an empty balance, skips one).
//
// The billing provider is the harness for Claude and Codex (a plan
// subscription) and, for opencode, the provider part of the model id
// ("7api/ds-4" → 7api). Its kind comes, first match wins, from:
// routing.toml (providers.<id>.billing), a short built-in list of per-token
// services, a local or private base URL in the opencode config
// (self-hosted), else unknown. Nothing is guessed beyond that.

// BillingKinds are the kinds, in the order the window lists them.
var BillingKinds = []string{"self-hosted", "subscription", "metered", "unknown"}

// meteredNames are opencode provider ids known to bill per token.
var meteredNames = []string{"openrouter", "refuseless", "7api"}

// Balance is money or credits left on a provider account.
type Balance struct {
	Remaining float64  `json:"remaining"`
	Total     *float64 `json:"total,omitempty"`
	Unit      string   `json:"unit"` // USD or credits
}

// OpencodeProvider is one provider in the opencode config as usage read it.
// Local and OpenRouter come from its base URL, which stays on the server.
type OpencodeProvider struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Local       bool       `json:"local,omitempty"`      // loopback, private or tailnet address
	OpenRouter  bool       `json:"openrouter,omitempty"` // an OpenRouter endpoint
	Balance     *Balance   `json:"balance,omitempty"`    // when the provider has a balance API
	BalanceAsOf *time.Time `json:"balance_as_of,omitempty"`
	Note        string     `json:"note,omitempty"` // why there is no balance
}

// ProviderSettings is routing.toml's providers.<id> table.
type ProviderSettings struct {
	Exclude bool   `json:"exclude,omitempty"` // skip in auto-routing
	Billing string `json:"billing,omitempty"` // overrides the detected kind
}

// Billing is what the preview and the window show for one billing provider.
type Billing struct {
	Provider    string     `json:"provider"` // claude, codex or the opencode provider id; "" unknown
	Name        string     `json:"name"`
	Harness     string     `json:"harness"`
	Kind        string     `json:"kind"`   // see BillingKinds
	Source      string     `json:"source"` // routing.toml, built-in, address, harness, none
	Balance     *Balance   `json:"balance,omitempty"`
	BalanceAsOf *time.Time `json:"balance_as_of,omitempty"`
	Note        string     `json:"note,omitempty"`
	Exclude     bool       `json:"exclude,omitempty"`
}

// ClassifyBilling is the billing of provider id on harness; info is the
// opencode config's entry for it, when there is one.
func ClassifyBilling(harness, id string, info *OpencodeProvider, set ProviderSettings) Billing {
	b := Billing{Provider: id, Name: id, Harness: harness, Kind: "unknown", Source: "none", Exclude: set.Exclude}
	if p, ok := provider(harness); ok && harness != "opencode" {
		b.Name = p.Label
	}
	if info != nil {
		if info.Name != "" {
			b.Name = info.Name
		}
		b.Balance, b.BalanceAsOf, b.Note = info.Balance, info.BalanceAsOf, info.Note
	}
	switch {
	case set.Billing != "":
		b.Kind, b.Source = set.Billing, "routing.toml"
	case harness == "claude" || harness == "codex":
		b.Kind, b.Source = "subscription", "harness"
	case slices.Contains(meteredNames, strings.ToLower(id)) || (info != nil && info.OpenRouter):
		b.Kind, b.Source = "metered", "built-in"
	case info != nil && info.Local:
		b.Kind, b.Source = "self-hosted", "address"
	}
	return b
}

// BillingProvider is the billing provider id of a candidate running model on
// harness: the harness itself, or opencode's provider part ("" if unknown).
func BillingProvider(harness, model string) string {
	if harness != "opencode" {
		return harness
	}
	id, _, ok := strings.Cut(model, "/")
	if !ok {
		return ""
	}
	return id
}

func (in Input) billing(harness, model string, s Signal) Billing {
	if harness == "opencode" && model == "" {
		model = s.Model
	}
	id := BillingProvider(harness, model)
	if id == "" {
		b := ClassifyBilling(harness, "", nil, ProviderSettings{})
		b.Name = "opencode's default model"
		return b
	}
	var info *OpencodeProvider
	for i := range s.Providers {
		if s.Providers[i].ID == id {
			info = &s.Providers[i]
		}
	}
	var set ProviderSettings
	if in.Policy != nil {
		set = in.Policy.Providers[id]
	}
	return ClassifyBilling(harness, id, info, set)
}

// Money is "$4.50" or "12.00 credits".
func (b Balance) Money(v float64) string {
	if b.Unit == "USD" {
		return fmt.Sprintf("$%.2f", v)
	}
	return fmt.Sprintf("%.2f %s", v, b.Unit)
}

func (b Balance) text() string {
	s := b.Money(b.Remaining)
	if b.Total != nil {
		s += " of " + b.Money(*b.Total)
	}
	return s + " left"
}

// label is the billing part of a reason: "paid: metered provider 7API".
func (b Billing) label() string {
	switch b.Kind {
	case "metered":
		return "paid: metered provider " + b.Name
	case "self-hosted":
		return "self-hosted provider " + b.Name + ", no per-token cost"
	case "subscription":
		return "subscription provider " + b.Name
	}
	return "billing unknown for " + b.Name
}

// BillingList is every billing provider the Routing window lists: Claude,
// Codex, then each opencode provider its config, a profile's model or
// routing.toml names, sorted by id.
func BillingList(p *Policy, signals map[string]Signal, profiles map[string]Profile) []Billing {
	in := Input{Policy: p}
	out := []Billing{}
	for _, h := range []string{"claude", "codex"} {
		out = append(out, in.billing(h, "", signals[h]))
	}
	oc := signals["opencode"]
	ids := map[string]bool{}
	for _, pr := range oc.Providers {
		ids[pr.ID] = true
	}
	if id := BillingProvider("opencode", oc.Model); id != "" {
		ids[id] = true
	}
	for _, pr := range profiles {
		if pr.Agent == "opencode" {
			if id := BillingProvider("opencode", pr.Model); id != "" {
				ids[id] = true
			}
		}
	}
	if p != nil {
		for id := range p.Providers {
			if id != "claude" && id != "codex" {
				ids[id] = true
			}
		}
	}
	sorted := make([]string, 0, len(ids))
	for id := range ids {
		sorted = append(sorted, id)
	}
	slices.Sort(sorted)
	for _, id := range sorted {
		out = append(out, in.billing("opencode", id+"/", oc))
	}
	return out
}
