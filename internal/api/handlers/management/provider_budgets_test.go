package management

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/providerbudget"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/usage"
)

func TestProviderBudgetSelectedCredentialAndSanitization(t *testing.T) {
	b := &config.CreditBudget{ID: uuid.NewString(), BudgetUSD: 200, BalanceUSD: 155.25, AsOf: "2026-12-01T00:00:00Z"}
	cfg := &config.Config{CodexKey: []config.CodexKey{{APIKey: "upstream-secret", Prefix: "secret-prefix", CreditBudget: b}}}
	manager := coreauth.NewManager(nil, nil, nil)
	_, err := manager.Register(context.Background(), &coreauth.Auth{ID: "selected", Provider: "codex", Prefix: "secret-prefix", Attributes: map[string]string{"api_key": "upstream-secret", "config_index": "0"}})
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{cfg: cfg, authManager: manager}
	h.providerBudgets = &budgetObserver{h, providerbudget.Open("")}
	cost := 1.03
	r := usage.Record{RequestID: uuid.NewString(), AuthID: "selected", APIKey: "client-secret", RequestedAt: time.Now(), Detail: usage.Detail{CostDetails: &usage.CostDetails{Cost: &cost}}}
	h.providerBudgets.HandleUsage(context.Background(), r)
	h.providerBudgets.HandleUsage(context.Background(), r)
	router := gin.New()
	router.GET("/provider-budgets", h.GetProviderBudgets)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest("GET", "/provider-budgets", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"balance_usd":154.22`) {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	for _, s := range []string{"upstream-secret", "secret-prefix", "client-secret", "selected", "api_key"} {
		if strings.Contains(w.Body.String(), s) {
			t.Fatalf("exposed %s", s)
		}
	}
	r.AuthID = "missing"
	r.RequestID = uuid.NewString()
	h.providerBudgets.HandleUsage(context.Background(), r)
	s, err := h.providerBudgets.ledger.Snapshot(b, "codex", time.Now())
	if err != nil || s.SpentUSD != 1.03 {
		t.Fatal("client key used as upstream identity")
	}
	// The real route is installed inside the authenticated management group.
	protected := gin.New()
	protected.GET("/provider-budgets", h.Middleware(), h.GetProviderBudgets)
	w = httptest.NewRecorder()
	protected.ServeHTTP(w, httptest.NewRequest("GET", "/provider-budgets", nil))
	if w.Code == 200 {
		t.Fatal("unauthenticated management access allowed")
	}
}

func TestSharedBudgetSelectedAccountActualModelTokens(t *testing.T) {
	for _, provider := range []string{"claude", "codex"} {
		t.Run(provider, func(t *testing.T) {
			in, out := 3.0, 15.0
			b := &config.CreditBudget{ID: uuid.NewString(), SharedPool: true, BudgetUSD: 200, BalanceUSD: 18, AsOf: "2020-01-01T00:00:00Z", Prices: map[string]config.BudgetPrice{"actual": {Input: &in, Output: &out}}}
			other := *b
			other.ID = uuid.NewString()
			cfg := &config.Config{}
			if provider == "claude" {
				cfg.ClaudeKey = []config.ClaudeKey{{APIKey: "synthetic-chosen", BaseURL: "https://example.invalid", CreditBudget: b}, {APIKey: "synthetic-other", CreditBudget: &other}}
			} else {
				cfg.CodexKey = []config.CodexKey{{APIKey: "synthetic-chosen", BaseURL: "https://example.invalid", CreditBudget: b}, {APIKey: "synthetic-other", CreditBudget: &other}}
			}
			manager := coreauth.NewManager(nil, nil, nil)
			manager.SetConfig(cfg)
			_, err := manager.Register(context.Background(), &coreauth.Auth{ID: "chosen", Provider: provider, Attributes: map[string]string{"api_key": "synthetic-chosen", "base_url": "https://example.invalid", "config_index": "0", "source": "config:" + provider + "[synthetic]"}})
			if err != nil {
				t.Fatal(err)
			}
			h := &Handler{cfg: cfg, authManager: manager}
			h.initProviderBudgets()
			r := usage.Record{RequestID: uuid.NewString(), AuthID: "chosen", APIKey: "unknown-client", Model: "alias", ResponseModel: "actual", RequestedAt: time.Now(), Detail: usage.Detail{TokenBreakdown: usage.NewSubsetTokenBreakdown(1000000, 0, 0, 1000000, 0, 2000000)}}
			h.providerBudgets.HandleUsage(context.Background(), r)
			got, err := h.providerBudgets.ledger.Snapshot(b, provider, time.Now())
			if err != nil || got.BalanceUSD != 0 || got.SpentUSD != 18 || got.UnpricedRequests != 0 {
				t.Fatalf("chosen usage: %+v %v", got, err)
			}
			if _, eligible := h.providerBudgets.ledger.Eligibility(b, provider, "actual", time.Now()); eligible {
				t.Fatal("usage ledger did not exhaust eligibility")
			}
			r.AuthID = ""
			r.APIKey = "synthetic-other"
			r.RequestID = uuid.NewString()
			h.providerBudgets.HandleUsage(context.Background(), r)
			untouched, err := h.providerBudgets.ledger.Snapshot(&other, provider, time.Now())
			if err != nil || untouched.SpentUSD != 0 {
				t.Fatal("client key charged another upstream")
			}
		})
	}
}

func TestProviderBudgetManagementPatchRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	raw := `config-version: 8
api-keys:
  claude:
    - name: preserved
      keys:
        - api-key: test
          credit-budget: {id: f1560878-0d1f-4524-b103-dac768e74af0, budget-usd: 200, balance-usd: 0, as-of: "2026-12-15T00:00:00Z"}
`
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{cfg: cfg, configFilePath: path}
	router := gin.New()
	router.PATCH("/v8/management/config/*path", h.ConfigV8)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodPatch, "/v8/management/config/observability/logs", strings.NewReader(`{"debug":true}`)))
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	loaded, err := config.LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	b := loaded.ClaudeKey[0].CreditBudget
	if b == nil || b.ID != cfg.ClaudeKey[0].CreditBudget.ID || b.AsOf != "2026-12-15T00:00:00Z" || b.BalanceUSD != 0 || b.BudgetUSD != 200 {
		t.Fatal("unrelated PATCH changed budget")
	}
}
