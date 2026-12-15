package management

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/providerbudget"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/usage"
	log "github.com/sirupsen/logrus"
)

type budgetObserver struct {
	h      *Handler
	ledger *providerbudget.Ledger
}

func (h *Handler) initProviderBudgets() {
	path := ""
	if h.configFilePath != "" {
		path = filepath.Join(filepath.Dir(h.configFilePath), ".provider-budgets.yaml")
	}
	h.providerBudgets = &budgetObserver{h, providerbudget.Open(path)}
	usage.RegisterNamedPlugin("provider-budgets", h.providerBudgets)
	if h.authManager != nil {
		h.authManager.SetProviderBudgetLedger(h.providerBudgets.ledger)
	}
}

// HandleUsage resolves the selected upstream credential, never the client APIKey.
func (o *budgetObserver) HandleUsage(_ context.Context, r usage.Record) {
	h := o.h
	h.mu.Lock()
	manager := h.authManager
	h.mu.Unlock()
	if manager == nil || r.AuthID == "" {
		return
	}
	a, ok := manager.GetByID(r.AuthID)
	if !ok || (a.Provider != "claude" && a.Provider != "codex") {
		return
	}
	index, err := strconv.Atoi(a.Attributes["config_index"])
	if err != nil || index < 0 {
		return
	}
	// Keep configuration replacement and ledger baseline changes in one order.
	h.mu.Lock()
	defer h.mu.Unlock()
	cfg := h.cfg
	if cfg == nil {
		return
	}
	var b *config.CreditBudget
	var key, base, prefix string
	switch a.Provider {
	case "claude":
		if index >= len(cfg.ClaudeKey) {
			return
		}
		k := cfg.ClaudeKey[index]
		b, key, base, prefix = k.CreditBudget, k.APIKey, k.BaseURL, k.Prefix
	case "codex":
		if index >= len(cfg.CodexKey) {
			return
		}
		k := cfg.CodexKey[index]
		b, key, base, prefix = k.CreditBudget, k.APIKey, k.BaseURL, k.Prefix
	}
	// Reject stale auth-manager entries while a configuration reload is in flight.
	if b == nil || strings.TrimSpace(key) != a.Attributes["api_key"] || strings.TrimSpace(base) != a.Attributes["base_url"] || strings.TrimSpace(prefix) != a.Prefix {
		return
	}
	if err := o.ledger.Observe(b, r, time.Now()); err != nil {
		log.Error("provider budget ledger unavailable")
	}
}

func (h *Handler) GetProviderBudgets(c *gin.Context) {
	h.mu.Lock()
	defer h.mu.Unlock()
	items := make([]providerbudget.Item, 0)
	cfg := h.cfg
	if cfg == nil || h.providerBudgets == nil {
		c.JSON(503, gin.H{"error": "provider budgets unavailable"})
		return
	}
	now := time.Now()
	add := func(b *config.CreditBudget, provider string) bool {
		if b == nil {
			return true
		}
		item, err := h.providerBudgets.ledger.Snapshot(b, provider, now)
		if err != nil {
			return false
		}
		items = append(items, item)
		return true
	}
	for _, k := range cfg.ClaudeKey {
		if !add(k.CreditBudget, "claude") {
			c.JSON(503, gin.H{"error": "provider budgets unavailable"})
			return
		}
	}
	for _, k := range cfg.CodexKey {
		if !add(k.CreditBudget, "codex") {
			c.JSON(503, gin.H{"error": "provider budgets unavailable"})
			return
		}
	}
	c.JSON(200, gin.H{"items": items})
}
