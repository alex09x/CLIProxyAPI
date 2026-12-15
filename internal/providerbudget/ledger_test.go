package providerbudget

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/usage"
)

func instant(s string) time.Time { t, _ := time.Parse(time.RFC3339, s); return t }
func budget() *config.CreditBudget {
	return &config.CreditBudget{ID: "f1560878-0d1f-4524-b103-dac768e74af0", BudgetUSD: 200, BalanceUSD: 155.25, AsOf: "2026-01-01T00:00:00Z"}
}
func snapshot(t *testing.T, l *Ledger, b *config.CreditBudget, now time.Time) Item {
	t.Helper()
	s, err := l.Snapshot(b, "claude", now)
	if err != nil {
		t.Fatal(err)
	}
	return s
}
func record(cost float64, at time.Time) usage.Record {
	return usage.Record{RequestID: uuid.NewString(), RequestedAt: at, APIKey: "client-secret", AuthID: "credential-secret", Detail: usage.Detail{CostDetails: &usage.CostDetails{Cost: &cost}}}
}
func observe(t *testing.T, l *Ledger, b *config.CreditBudget, r usage.Record, now time.Time) {
	t.Helper()
	if err := l.Observe(b, r, now); err != nil {
		t.Fatal(err)
	}
}

func TestBudgetDurableDuplicatesManualAndNoDate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ledger.yaml")
	l := Open(path)
	b := budget()
	now := instant("2026-01-10T00:00:00Z")
	r := record(1.03, now)
	r.Stream = true
	observe(t, l, b, r, now)
	observe(t, l, b, r, now)
	l = Open(path)
	observe(t, l, b, r, now)
	s := snapshot(t, l, b, now)
	if s.BalanceUSD != 154.22 || s.SpentUSD != 1.03 || s.NextResetAt != nil {
		t.Fatalf("snapshot: %+v", s)
	}
	b.BudgetUSD = 300
	s = snapshot(t, l, b, now)
	if s.BalanceUSD != 154.22 {
		t.Fatal("allowance edit restored balance")
	}
	b.AsOf = "2026-01-11T00:00:00Z"
	b.BalanceUSD = 50
	now = instant("2026-01-12T00:00:00Z")
	observe(t, l, b, r, now)
	s = snapshot(t, l, b, now)
	if s.BalanceUSD != 50 {
		t.Fatal("stale request debited correction")
	}
	r = record(2, now)
	observe(t, l, b, r, now)
	s = snapshot(t, Open(path), b, instant("2027-01-12T00:00:00Z"))
	if s.BalanceUSD != 48 {
		t.Fatal("no-date budget reset")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"client-secret", "credential-secret"} {
		if strings.Contains(string(data), secret) {
			t.Fatal("secret persisted")
		}
	}
}

func TestBudgetRenewalAtLocalMinute(t *testing.T) {
	for _, tc := range []struct{ date, clock, instant string }{
		{"2026-12-23", "09:06", "2026-12-23T17:06:00Z"},
		{"2027-01-09", "16:04", "2027-01-10T00:04:00Z"},
	} {
		b := budget()
		b.AsOf = "2026-12-15T00:00:00Z"
		b.ResetDate, b.ResetTime, b.ResetZone = tc.date, tc.clock, "America/Los_Angeles"
		l := Open("")
		at := instant(tc.instant)
		before := at.Add(-time.Second)
		observe(t, l, b, record(1, before), before)
		s := snapshot(t, l, b, before)
		if s.BalanceUSD != 154.25 || s.NextResetAt == nil || !s.NextResetAt.Equal(at) {
			t.Fatalf("early reset or incorrect zone: %+v", s)
		}
		if snapshot(t, l, b, at).BalanceUSD != 200 {
			t.Fatal("minute boundary missed")
		}
		observe(t, l, b, record(2, at), at)
		s = snapshot(t, l, b, at.Add(time.Minute))
		if s.BalanceUSD != 198 || s.NextResetAt.Format("15:04") != tc.clock {
			t.Fatal("reset twice or lost the local time")
		}
	}
}

func TestBudgetMonthEndAndStaleRequests(t *testing.T) {
	b := budget()
	b.ResetDate = "2026-01-31"
	l := Open("")
	local := func(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.Local) }
	before := local(2026, 1, 30)
	observe(t, l, b, record(10, before), before)
	s := snapshot(t, l, b, local(2026, 1, 31))
	if s.BalanceUSD != 200 || s.NextResetAt.Day() != 28 {
		t.Fatalf("first reset: %+v", s)
	}
	now := local(2026, 2, 28)
	observe(t, l, b, record(3, now), now)
	s = snapshot(t, l, b, now)
	if s.BalanceUSD != 197 || s.NextResetAt.Day() != 31 || s.NextResetAt.Month() != time.March {
		t.Fatalf("February anchor: %+v", s)
	}
	observe(t, l, b, record(90, before), now)
	if snapshot(t, l, b, now).BalanceUSD != 197 {
		t.Fatal("stale debit crossed reset")
	}
	s = snapshot(t, l, b, local(2026, 4, 30))
	if s.BalanceUSD != 200 || s.NextResetAt.Day() != 31 || s.NextResetAt.Month() != time.May {
		t.Fatalf("missed months: %+v", s)
	}
}

func TestBudgetPricingAndUnpriced(t *testing.T) {
	b := budget()
	l := Open("")
	now := instant("2026-01-10T00:00:00Z")
	in, out, read, write := 3.0, 15.0, 0.3, 3.75
	b.Prices = map[string]config.BudgetPrice{"model": {Input: &in, Output: &out, CacheRead: &read, CacheWrite: &write}}
	r := usage.Record{RequestID: uuid.NewString(), Model: "model", RequestedAt: now, Detail: usage.Detail{TokenBreakdown: usage.NewSubsetTokenBreakdown(1000000, 100000, 100000, 1000000, 0, 2000000)}}
	observe(t, l, b, r, now)
	if got := snapshot(t, l, b, now).SpentUSD; got != 17.805 {
		t.Fatalf("cost %v", got)
	}
	r.RequestID = uuid.NewString()
	r.ResponseModel = "unknown"
	observe(t, l, b, r, now)
	observe(t, l, b, r, now)
	s := snapshot(t, l, b, now)
	if s.UnpricedRequests != 1 {
		t.Fatalf("unpriced %+v", s)
	}
	// Explicit reported zero is reliable and overrides configured prices.
	r.RequestID = uuid.NewString()
	zero := 0.0
	r.Detail.CostDetails = &usage.CostDetails{Cost: &zero}
	observe(t, l, b, r, now)
	if snapshot(t, l, b, now).UnpricedRequests != 1 {
		t.Fatal("reported zero treated as unpriced")
	}
}

func TestBudgetUnchangedSnapshotIsReadOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ledger.yaml")
	l := Open(path)
	b := budget()
	now := instant("2026-01-10T00:00:00Z")
	observe(t, l, b, record(1, now), now)
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	snapshot(t, l, b, now.Add(time.Minute))
	after, err := os.Stat(path)
	if err != nil || !os.SameFile(before, after) {
		t.Fatal("refreshing the dashboard rewrote a ledger with no changes")
	}
}

func TestBudgetCorruptAndPersistenceFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ledger")
	if err := os.WriteFile(path, []byte("[invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path).Snapshot(budget(), "claude", time.Now()); err == nil {
		t.Fatal("corruption ignored")
	}
	path = filepath.Join(t.TempDir(), "missing", "ledger")
	if _, err := Open(path).Snapshot(budget(), "claude", time.Now()); err == nil {
		t.Fatal("write failure ignored")
	}
}
