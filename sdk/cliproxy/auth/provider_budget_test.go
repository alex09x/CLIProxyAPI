package auth

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/providerbudget"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/usage"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func poolFixture(t *testing.T, provider string) (*Manager, *config.CreditBudget, *Auth, *Auth, *providerbudget.Ledger) {
	t.Helper()
	rate := 1.0
	b := &config.CreditBudget{ID: uuid.NewString(), SharedPool: true, BudgetUSD: 200, BalanceUSD: 199.91, AsOf: "2020-01-01T00:00:00Z", Prices: map[string]config.BudgetPrice{"actual": {Input: &rate, Output: &rate}}}
	cfg := &config.Config{SDKConfig: config.SDKConfig{ForceModelPrefix: true}}
	if provider == "claude" {
		cfg.ClaudeKey = []config.ClaudeKey{{APIKey: "synthetic-upstream", BaseURL: "https://example.invalid", Prefix: "paid", CreditBudget: b, Models: []config.ClaudeModel{{Name: "actual", Alias: "model"}}}}
	} else {
		cfg.CodexKey = []config.CodexKey{{APIKey: "synthetic-upstream", BaseURL: "https://example.invalid", Prefix: "paid", CreditBudget: b, Models: []config.CodexModel{{Name: "actual", Alias: "model"}}}}
	}
	m := NewManager(nil, &FillFirstSelector{}, nil)
	m.SetConfig(cfg)
	m.RegisterExecutor(schedulerTestExecutor{provider: provider})
	l := providerbudget.Open("")
	m.SetProviderBudgetLedger(l)
	a := &Auth{ID: uuid.NewString(), Provider: provider, Prefix: "paid", Status: StatusActive, Attributes: map[string]string{"api_key": "synthetic-upstream", "base_url": "https://example.invalid", "source": "config:" + provider + "[synthetic]", "config_index": "0", "priority": "100", "provider_budget_pool": "true", "qp_balance_usd": "spoofed"}}
	sub := &Auth{ID: uuid.NewString(), Provider: provider, Status: StatusActive, Attributes: map[string]string{"auth_kind": "oauth", "qp_budget_kind": "spoofed"}}
	for _, auth := range []*Auth{a, sub} {
		if _, err := m.Register(context.Background(), auth); err != nil {
			t.Fatal(err)
		}
		registry.GetGlobalRegistry().RegisterClient(auth.ID, provider, []*registry.ModelInfo{{ID: "model"}, {ID: "paid/model"}, {ID: "unpriced"}})
		id := auth.ID
		t.Cleanup(func() { registry.GetGlobalRegistry().UnregisterClient(id) })
	}
	return m, b, a, sub, l
}

func TestSharedBudgetSelectionAndBuiltinGuards(t *testing.T) {
	for _, provider := range []string{"claude", "codex"} {
		t.Run(provider, func(t *testing.T) {
			m, b, a, sub, l := poolFixture(t, provider)
			ctx := context.Background()
			pick := func(model string, opts cliproxyexecutor.Options, tried map[string]struct{}) *Auth {
				t.Helper()
				got, _, err := m.pickNext(ctx, provider, model, opts, tried)
				if err != nil {
					t.Fatal(err)
				}
				return got
			}
			if got := pick("model", cliproxyexecutor.Options{}, nil); got.ID != a.ID {
				t.Fatal("funded pool was not selected")
			}
			if got := pick("paid/model", cliproxyexecutor.Options{}, nil); got.ID != a.ID {
				t.Fatal("explicit priced route lost")
			}
			if got := pick("unpriced", cliproxyexecutor.Options{}, nil); got.ID != sub.ID {
				t.Fatal("unpriced API credential selected")
			}
			if got := pick("model", cliproxyexecutor.Options{}, map[string]struct{}{a.ID: {}}); got.ID != sub.ID {
				t.Fatal("retry exclusion ignored")
			}
			cost := 200.0
			if err := l.Observe(b, usage.Record{RequestID: uuid.NewString(), RequestedAt: time.Now(), Detail: usage.Detail{CostDetails: &usage.CostDetails{Cost: &cost}}}, time.Now()); err != nil {
				t.Fatal(err)
			}
			if got := pick("model", cliproxyexecutor.Options{}, nil); got.ID != sub.ID {
				t.Fatal("exhausted pool selected")
			}
			for _, strategy := range []string{"round-robin", "fill-first", "weighted-round-robin"} {
				m.SetPluginScheduler(&fakePluginScheduler{handled: true, resp: pluginapi.SchedulerPickResponse{Handled: true, DelegateBuiltin: strategy}})
				if got := pick("model", cliproxyexecutor.Options{}, nil); got.ID != sub.ID {
					t.Fatal("builtin delegation bypassed balance")
				}
			}
			m.SetPluginScheduler(&fakePluginScheduler{handled: false})
			if got := pick("model", cliproxyexecutor.Options{}, nil); got.ID != sub.ID {
				t.Fatal("plugin fallback bypassed balance")
			}
			m.SetPluginScheduler(&fakePluginScheduler{handled: true, err: errors.New("synthetic failure")})
			if got, _, err := m.pickNext(ctx, provider, "model", cliproxyexecutor.Options{}, nil); err == nil || got != nil {
				t.Fatal("plugin failure dispatched unsafe credential")
			}
			m.SetPluginScheduler(nil)
			if got, err := m.SelectAuthExcluding(ctx, provider, "model", cliproxyexecutor.Options{}, map[string]struct{}{sub.ID: {}}); err == nil || got != nil {
				t.Fatal("explicit exclusions bypassed balance")
			}
		})
	}
}

func TestSharedBudgetHintsAndIdentity(t *testing.T) {
	for _, provider := range []string{"claude", "codex"} {
		t.Run(provider, func(t *testing.T) {
			m, _, a, sub, _ := poolFixture(t, provider)
			items := m.schedulerBudgetCandidates([]*Auth{nil, a, sub}, "model")
			attrs := items[0].Attributes
			for key, want := range map[string]string{"qp_budget_kind": "api", "qp_budget_usd": "200", "qp_balance_usd": "199.91", "qp_reset_at": "", "qp_eligible": "true"} {
				if attrs[key] != want {
					t.Fatalf("%s=%q", key, attrs[key])
				}
			}
			if _, ok := attrs["api_key"]; ok {
				t.Fatal("credential leaked")
			}
			for key := range items[1].Attributes {
				if len(key) >= 3 && key[:3] == "qp_" {
					t.Fatal("subscription received budget hints")
				}
			}
			for _, field := range []string{"api_key", "base_url", "config_index", "source"} {
				stale := a.Clone()
				stale.Attributes[field] = "stale"
				if m.sharedBudgetAllows(stale, "paid/model") {
					t.Fatalf("stale %s accepted", field)
				}
			}
			file := a.Clone()
			file.FileName = "synthetic.json"
			if got := m.schedulerBudgetCandidates([]*Auth{file}, "model")[0].Attributes["qp_budget_kind"]; got != "" {
				t.Fatal("auth file opted into budget hints")
			}
			m.SetProviderBudgetLedger(nil)
			if m.sharedBudgetAllows(a, "model") || !m.sharedBudgetAllows(sub, "model") {
				t.Fatal("ledger failure did not isolate pool")
			}
		})
	}
}
