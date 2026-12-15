package cliproxy

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/providerbudget"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/watcher/synthesizer"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

func TestSharedBudgetNativeCatalogAndReload(t *testing.T) {
	for _, provider := range []string{"claude", "codex"} {
		t.Run(provider, func(t *testing.T) {
			rate := 1.0
			b := &config.CreditBudget{ID: uuid.NewString(), SharedPool: true, BudgetUSD: 200, BalanceUSD: 199.91, AsOf: "2020-01-01T00:00:00Z", Prices: map[string]config.BudgetPrice{"actual": {Input: &rate, Output: &rate}, "excluded": {Input: &rate, Output: &rate}, "guessed": {Input: &rate, Output: &rate}}}
			cfg := &config.Config{SDKConfig: config.SDKConfig{ForceModelPrefix: true}}
			if provider == "claude" {
				cfg.ClaudeKey = []config.ClaudeKey{{APIKey: "synthetic", BaseURL: "https://example.invalid", Prefix: "paid", CreditBudget: b, Models: []config.ClaudeModel{{Name: "actual", Alias: "model"}, {Name: "unpriced"}, {Name: "excluded"}}, ExcludedModels: []string{"excluded"}}}
			} else {
				cfg.CodexKey = []config.CodexKey{{APIKey: "synthetic", BaseURL: "https://example.invalid", Prefix: "paid", CreditBudget: b, Models: []config.CodexModel{{Name: "actual", Alias: "model"}, {Name: "unpriced"}, {Name: "excluded"}}, ExcludedModels: []string{"excluded"}}}
			}
			m := coreauth.NewManager(nil, nil, nil)
			m.SetConfig(cfg)
			m.SetProviderBudgetLedger(providerbudget.Open(""))
			svc := &Service{cfg: cfg, coreManager: m}
			// Use the real synthesizer so config identity and the host-only opt-in
			// marker are exercised, rather than fabricated by model registration.
			synth := synthesizer.NewConfigSynthesizer()
			auths, err := synth.Synthesize(&synthesizer.SynthesisContext{Config: cfg, IDGenerator: synthesizer.NewStableIDGenerator()})
			if err != nil || len(auths) != 1 {
				t.Fatalf("synthesis: %v (%d)", err, len(auths))
			}
			a := auths[0]
			t.Cleanup(func() { GlobalModelRegistry().UnregisterClient(a.ID) })
			if _, err := m.Register(context.Background(), a); err != nil {
				t.Fatal(err)
			}
			svc.registerModelsForAuth(context.Background(), a)
			models := GlobalModelRegistry().GetModelsForClient(a.ID)
			seen := map[string]bool{}
			for _, model := range models {
				seen[model.ID] = true
			}
			for _, id := range []string{"paid/model", "paid/unpriced", "model"} {
				if !seen[id] {
					t.Fatalf("missing %s: %v", id, seen)
				}
			}
			for _, id := range []string{"unpriced", "excluded", "paid/excluded", "guessed"} {
				if seen[id] {
					t.Fatalf("unsafe model published: %s", id)
				}
			}
			updated := a.Clone()
			updated.Attributes["config_index"] = "1"
			if provider == "claude" {
				cfg.ClaudeKey = append([]config.ClaudeKey{{APIKey: "other"}}, cfg.ClaudeKey...)
			} else {
				cfg.CodexKey = append([]config.CodexKey{{APIKey: "other"}}, cfg.CodexKey...)
			}
			m.SetConfig(cfg)
			got := svc.updateCoreAuthForModelRegistration(context.Background(), a, updated)
			if got == nil || got.Attributes["config_index"] != "1" || got.Attributes["api_key"] != "synthetic" || got.Attributes["base_url"] != "https://example.invalid" {
				t.Fatal("reload lost config identity")
			}
			if providerbudget.ConfiguredBudget(cfg, provider, got.Prefix, got.Attributes) == nil {
				t.Fatal("reloaded budget no longer resolves")
			}
			// Pool publication cannot borrow priced models from another catalog.
			out := applyBudgetModelPrefixes(cfg, got, []*ModelInfo{{ID: "guessed"}}, nil)
			for _, model := range out {
				if model.ID == "guessed" {
					t.Fatal("plugin-only model pooled")
				}
			}
		})
	}
}
