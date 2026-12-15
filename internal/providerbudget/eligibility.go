package providerbudget

import (
	"strconv"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
)

// ConfiguredBudget accepts only a native configuration credential with its exact
// index, key, endpoint and prefix. File credentials cannot opt into this pool.
func ConfiguredBudget(cfg *config.Config, provider, prefix string, attrs map[string]string) *config.CreditBudget {
	if cfg == nil || !strings.HasPrefix(attrs["source"], "config:"+provider+"[") {
		return nil
	}
	i, err := strconv.Atoi(attrs["config_index"])
	if err != nil || i < 0 {
		return nil
	}
	var b *config.CreditBudget
	var key, base, configuredPrefix string
	switch provider {
	case "claude":
		if i >= len(cfg.ClaudeKey) {
			return nil
		}
		k := cfg.ClaudeKey[i]
		b, key, base, configuredPrefix = k.CreditBudget, k.APIKey, k.BaseURL, k.Prefix
	case "codex":
		if i >= len(cfg.CodexKey) {
			return nil
		}
		k := cfg.CodexKey[i]
		b, key, base, configuredPrefix = k.CreditBudget, k.APIKey, k.BaseURL, k.Prefix
	default:
		return nil
	}
	if strings.TrimSpace(key) == "" || strings.TrimSpace(key) != attrs["api_key"] || strings.TrimSpace(base) != attrs["base_url"] || strings.TrimSpace(configuredPrefix) != prefix {
		return nil
	}
	return b
}

// Priced requires an exact actual-model price; aliases and guesses are unsafe.
func Priced(b *config.CreditBudget, model string) bool {
	if b == nil || b.Validate() != nil {
		return false
	}
	p, ok := b.Prices[model]
	return ok && p.Input != nil && p.Output != nil
}

// Eligibility uses the same persisted state as usage and snapshots. A projected
// monthly grant is informational until the operator supplies a manual balance.
func (l *Ledger) Eligibility(b *config.CreditBudget, provider, model string, now time.Time) (Item, bool) {
	if l == nil || b == nil || !b.SharedPool || !Priced(b, model) {
		return Item{}, false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.err != nil {
		return Item{}, false
	}
	s, next, changed := l.current(b, now)
	if changed {
		if l.save() != nil {
			return Item{}, false
		}
	}
	asOf, _ := time.Parse(time.RFC3339, b.AsOf)
	item := Item{b.ID, provider, b.BudgetUSD, s.Balance - s.Spent, s.Spent, next, s.Unpriced}
	return item, !s.Period.After(asOf) && !asOf.After(now) && item.BalanceUSD > 0 && b.BudgetUSD > 0 && s.Unpriced == 0
}
