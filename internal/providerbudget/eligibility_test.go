package providerbudget

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/usage"
)

func TestSharedBudgetSafetyAndPassiveReads(t *testing.T) {
	now := instant("2026-01-10T00:00:00Z")
	for _, tc := range []string{"funded", "zero", "negative", "no-price", "unpriced", "projected", "manual-renewal", "missing-ledger", "missing-budget", "disabled"} {
		t.Run(tc, func(t *testing.T) {
			b := budget()
			b.SharedPool = true
			rate := 1.0
			b.Prices = map[string]config.BudgetPrice{"model": {Input: &rate, Output: &rate}}
			l := Open("")
			want := tc == "funded" || tc == "manual-renewal"
			switch tc {
			case "zero":
				b.BalanceUSD = 0
			case "negative":
				b.BalanceUSD = -1
			case "no-price":
				b.Prices = nil
			case "unpriced":
				observe(t, l, b, usage.Record{}, now)
				l.states[b.ID].Unpriced = 1
			case "projected", "manual-renewal":
				b.ResetDate = "2026-01-09"
				b.ResetZone = "UTC"
				if tc == "manual-renewal" {
					b.AsOf = "2026-01-09T01:00:00Z"
				}
			case "missing-ledger":
				l = nil
			case "missing-budget":
				b = nil
			case "disabled":
				b.SharedPool = false
			}
			if _, ok := l.Eligibility(b, "claude", "model", now); ok != want {
				t.Fatalf("eligible=%v want %v", ok, want)
			}
		})
	}
	path := filepath.Join(t.TempDir(), "ledger.yaml")
	l := Open(path)
	b := budget()
	b.SharedPool = true
	rate := 1.0
	b.Prices = map[string]config.BudgetPrice{"model": {Input: &rate, Output: &rate}}
	if _, ok := l.Eligibility(b, "codex", "model", now); !ok {
		t.Fatal("funded ledger rejected")
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if _, ok := l.Eligibility(b, "codex", "model", now); !ok {
			t.Fatal("unchanged read rejected")
		}
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) {
		t.Fatal("passive eligibility wrote ledger")
	}
}
