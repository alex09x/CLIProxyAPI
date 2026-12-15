package auth

import (
	"strconv"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/providerbudget"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/thinking"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

// SetProviderBudgetLedger connects selection to the host's usage ledger.
// This is host wiring, not a plugin ABI method.
func (m *Manager) SetProviderBudgetLedger(l *providerbudget.Ledger) {
	m.providerBudgetLedger.Store(l)
}

func configuredPoolBudget(cfg *config.Config, a *Auth) *config.CreditBudget {
	if a == nil || a.FileName != "" || a.AuthKind() != AuthKindAPIKey {
		return nil
	}
	return providerbudget.ConfiguredBudget(cfg, a.Provider, a.Prefix, a.Attributes)
}

func (m *Manager) hasSharedBudgetPools() bool {
	for _, a := range m.List() {
		if a.Attributes["provider_budget_pool"] == "true" {
			return true
		}
	}
	cfg := m.runtimeConfigSnapshot()
	if cfg == nil {
		return false
	}
	for _, k := range cfg.ClaudeKey {
		if k.CreditBudget != nil && k.CreditBudget.SharedPool {
			return true
		}
	}
	for _, k := range cfg.CodexKey {
		if k.CreditBudget != nil && k.CreditBudget.SharedPool {
			return true
		}
	}
	return false
}

func (m *Manager) sharedBudgetState(a *Auth, model string) (*config.CreditBudget, providerbudget.Item, bool) {
	b := configuredPoolBudget(m.runtimeConfigSnapshot(), a)
	if b == nil || !b.SharedPool {
		return b, providerbudget.Item{}, true
	}
	actual := m.applyAPIKeyModelAlias(a, rewriteModelForAuth(model, a))
	actual = thinking.ParseSuffix(actual).ModelName
	item, eligible := m.providerBudgetLedger.Load().Eligibility(b, a.Provider, actual, time.Now())
	return b, item, eligible
}

func (m *Manager) sharedBudgetAllows(a *Auth, model string) bool {
	if a == nil {
		return false
	}
	if a.Provider != "claude" && a.Provider != "codex" || a.AuthKind() != AuthKindAPIKey {
		return true
	}
	if a.Attributes["provider_budget_pool"] == "true" && configuredPoolBudget(m.runtimeConfigSnapshot(), a) == nil {
		return false
	}
	b, _, eligible := m.sharedBudgetState(a, model)
	if b != nil && b.SharedPool {
		return eligible
	}
	// Reject an old native credential while its config index is being replaced.
	cfg := m.runtimeConfigSnapshot()
	if b == nil && cfg != nil && strings.HasPrefix(a.Attributes["source"], "config:"+a.Provider+"[") {
		i, err := strconv.Atoi(a.Attributes["config_index"])
		if err == nil && i >= 0 {
			if a.Provider == "claude" && i < len(cfg.ClaudeKey) && cfg.ClaudeKey[i].CreditBudget != nil && cfg.ClaudeKey[i].CreditBudget.SharedPool {
				return false
			}
			if a.Provider == "codex" && i < len(cfg.CodexKey) && cfg.CodexKey[i].CreditBudget != nil && cfg.CodexKey[i].CreditBudget.SharedPool {
				return false
			}
		}
	}
	// A stale publication must not keep exposing a former pooled prefix route.
	return cfg == nil || !cfg.ForceModelPrefix || a.Prefix == "" || strings.HasPrefix(model, a.Prefix+"/")
}

// schedulerBudgetCandidates adds only host-computed values, only at pick time.
func (m *Manager) schedulerBudgetCandidates(auths []*Auth, model string) []pluginapi.SchedulerAuthCandidate {
	out := schedulerAuthCandidates(auths)
	i := -1
	for _, a := range auths {
		if a == nil {
			continue
		}
		i++
		b, item, eligible := m.sharedBudgetState(a, model)
		if b == nil || !b.SharedPool {
			continue
		}
		attrs := out[i].Attributes
		if attrs == nil {
			attrs = map[string]string{}
			out[i].Attributes = attrs
		}
		attrs["qp_budget_kind"] = "api"
		attrs["qp_budget_usd"] = strconv.FormatFloat(b.BudgetUSD, 'f', -1, 64)
		attrs["qp_balance_usd"] = strconv.FormatFloat(item.BalanceUSD, 'f', -1, 64)
		attrs["qp_reset_at"] = ""
		if item.NextResetAt != nil {
			attrs["qp_reset_at"] = item.NextResetAt.Format(time.RFC3339)
		}
		attrs["qp_eligible"] = strconv.FormatBool(eligible)
	}
	return out
}
