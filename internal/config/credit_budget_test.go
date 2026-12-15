package config

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestCreditBudgetRoundTrip(t *testing.T) {
	for _, provider := range []string{"claude", "codex"} {
		t.Run(provider, func(t *testing.T) {
			raw := fmt.Sprintf(`config-version: 8
api-keys:
  %s:
    - name: connection
      base-url: https://example.invalid
      headers: {X-Test: preserved}
      keys:
        - api-key: test-key
          credit-budget:
            shared-pool: true
            id: f1560878-0d1f-4524-b103-dac768e74af0
            budget-usd: 200
            balance-usd: 0
            as-of: "2026-12-15T00:00:00Z"
            prices:
              exact-model: {input: 3, output: 15, cache-read: 0.3}
        - api-key: no-budget
`, provider)
			cfg, err := ParseConfigBytes([]byte(raw))
			if err != nil {
				t.Fatal(err)
			}
			get := func(c *Config) *CreditBudget {
				if provider == "claude" {
					return c.ClaudeKey[0].CreditBudget
				}
				return c.CodexKey[0].CreditBudget
			}
			b := get(cfg)
			if b == nil || b.BalanceUSD != 0 || !b.SharedPool {
				t.Fatal("zero budget lost")
			}
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
				t.Fatal(err)
			}
			cfg.Debug = true
			if err := SaveConfigPreserveComments(path, cfg); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(data), "reset-date:") {
				t.Fatal("blank reset-date persisted")
			}
			if err := ValidateV8Config(data); err != nil {
				t.Fatal(err)
			}
			again, err := ParseConfigBytes(data)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(b, get(again)) {
				t.Fatalf("budget changed: %+v", get(again))
			}
			if !strings.Contains(string(data), "connection") || !strings.Contains(string(data), "preserved") {
				t.Fatal("group fields lost")
			}
		})
	}
}

func TestCreditBudgetResetTime(t *testing.T) {
	b := CreditBudget{ID: "f1560878-0d1f-4524-b103-dac768e74af0", AsOf: "2026-12-15T00:00:00Z"}
	b.ResetTime = "09:06"
	if b.Validate() == nil {
		t.Fatal("time requires a date")
	}
	b.ResetDate = "2026-12-23"
	for _, clock := range []string{"9:6", "24:00", "09:60", "16:04:00"} {
		b.ResetTime = clock
		if b.Validate() == nil {
			t.Fatalf("invalid clock accepted: %s", clock)
		}
	}
	b.ResetTime = "09:06"
	b.ResetZone = "Not/A-zone"
	if b.Validate() == nil {
		t.Fatal("invalid zone accepted")
	}
	b.ResetZone = "America/Los_Angeles"
	if err := b.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestCreditBudgetValidation(t *testing.T) {
	for _, value := range []string{
		`{id: secret, budget-usd: 200, balance-usd: 0, as-of: "2026-12-15T00:00:00Z"}`,
		`{id: f1560878-0d1f-4524-b103-dac768e74af0, budget-usd: -1, balance-usd: 0, as-of: "2026-12-15T00:00:00Z"}`,
		`{id: f1560878-0d1f-4524-b103-dac768e74af0, budget-usd: 1, balance-usd: 0, as-of: "2026-12-15T01:00:00+01:00"}`,
	} {
		raw := "api-keys:\n  claude:\n    - keys:\n        - api-key: test\n          credit-budget: " + value + "\n"
		if _, err := ParseConfigBytes([]byte(raw)); err == nil {
			t.Fatal("invalid budget accepted")
		}
	}
}
