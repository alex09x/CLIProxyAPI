package config

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/google/uuid"
	"gopkg.in/yaml.v3"
)

// CreditBudget is an operator's estimate, never a confirmed vendor balance.
// A pointer on the key distinguishes an unset budget from a zero balance.
type CreditBudget struct {
	ID         string                 `yaml:"id" json:"id"`
	BudgetUSD  float64                `yaml:"budget-usd" json:"budget-usd"`
	BalanceUSD float64                `yaml:"balance-usd" json:"balance-usd"`
	AsOf       string                 `yaml:"as-of" json:"as-of"`
	ResetDate  string                 `yaml:"reset-date,omitempty" json:"reset-date,omitempty"`
	Prices     map[string]BudgetPrice `yaml:"prices,omitempty" json:"prices,omitempty"`
}

type BudgetPrice struct {
	Input      *float64 `yaml:"input" json:"input"`
	Output     *float64 `yaml:"output" json:"output"`
	CacheRead  *float64 `yaml:"cache-read,omitempty" json:"cache-read,omitempty"`
	CacheWrite *float64 `yaml:"cache-write,omitempty" json:"cache-write,omitempty"`
}

func (b *CreditBudget) UnmarshalYAML(n *yaml.Node) error {
	type plain CreditBudget
	var v plain
	if err := n.Decode(&v); err != nil {
		return err
	}
	*b = CreditBudget(v)
	return b.Validate()
}

func (b *CreditBudget) Validate() error {
	if b == nil {
		return nil
	}
	if _, err := uuid.Parse(b.ID); err != nil || len(b.ID) != 36 {
		return fmt.Errorf("credit-budget: id must be a UUID")
	}
	valid := func(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 }
	if !valid(b.BudgetUSD) || math.IsNaN(b.BalanceUSD) || math.IsInf(b.BalanceUSD, 0) {
		return fmt.Errorf("credit-budget: invalid dollar amount")
	}
	if _, err := time.Parse(time.RFC3339, b.AsOf); err != nil || !strings.HasSuffix(b.AsOf, "Z") {
		return fmt.Errorf("credit-budget: as-of must be RFC3339 UTC")
	}
	if b.ResetDate != "" {
		if _, err := time.Parse("2006-01-02", b.ResetDate); err != nil {
			return fmt.Errorf("credit-budget: reset-date must be YYYY-MM-DD")
		}
	}
	for _, p := range b.Prices {
		if p.Input == nil || p.Output == nil {
			return fmt.Errorf("credit-budget: input and output prices are required")
		}
		for _, v := range []*float64{p.Input, p.Output, p.CacheRead, p.CacheWrite} {
			if v != nil && !valid(*v) {
				return fmt.Errorf("credit-budget: invalid price")
			}
		}
	}
	return nil
}

func validateCreditBudgets(claude []ClaudeKey, codex []CodexKey) error {
	seen := map[string]bool{}
	check := func(b *CreditBudget) error {
		if b == nil {
			return nil
		}
		if err := b.Validate(); err != nil {
			return err
		}
		id := strings.ToLower(b.ID)
		if seen[id] {
			return fmt.Errorf("credit-budget: duplicate id")
		}
		seen[id] = true
		return nil
	}
	for _, k := range claude {
		if err := check(k.CreditBudget); err != nil {
			return err
		}
	}
	for _, k := range codex {
		if err := check(k.CreditBudget); err != nil {
			return err
		}
	}
	return nil
}
