// Package providerbudget keeps local estimates independent of configuration saves.
package providerbudget

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/usage"
	"gopkg.in/yaml.v3"
)

type Item struct {
	ID               string     `json:"id"`
	Provider         string     `json:"provider"`
	BudgetUSD        float64    `json:"budget_usd"`
	BalanceUSD       float64    `json:"balance_usd"`
	SpentUSD         float64    `json:"spent_usd"`
	NextResetAt      *time.Time `json:"next_reset_at"`
	UnpricedRequests int64      `json:"unpriced_requests"`
}

type state struct {
	AsOf     string
	Budget   float64
	Balance  float64
	Reset    string
	Period   time.Time
	Spent    float64
	Unpriced int64
	Seen     map[string]bool
}

type Ledger struct {
	mu     sync.Mutex
	path   string
	states map[string]*state
	err    error
}

func Open(path string) *Ledger {
	l := &Ledger{path: path, states: map[string]*state{}}
	if path == "" {
		return l
	}
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return l
	}
	if err != nil {
		l.err = err
		return l
	}
	if err = yaml.Unmarshal(b, &l.states); err != nil {
		l.err = fmt.Errorf("invalid budget ledger")
	}
	if l.states == nil {
		l.states = map[string]*state{}
	}
	for id, s := range l.states {
		_, errID := uuid.Parse(id)
		if s == nil || errID != nil {
			l.err = fmt.Errorf("invalid budget ledger")
			break
		}
		if _, errTime := time.Parse(time.RFC3339, s.AsOf); errTime != nil || s.Period.IsZero() || !finiteCost(s.Spent) || !finiteCost(s.Budget) || math.IsNaN(s.Balance) || math.IsInf(s.Balance, 0) || s.Unpriced < 0 {
			l.err = fmt.Errorf("invalid budget ledger")
			break
		}
		for requestID := range s.Seen {
			if _, errUUID := uuid.Parse(requestID); errUUID != nil {
				l.err = fmt.Errorf("invalid budget ledger")
				break
			}
		}
	}
	return l
}

// monthly keeps the original anchor even when February clamps the day.
func monthly(anchor time.Time, year int, month time.Month) time.Time {
	last := time.Date(year, month+1, 0, 0, 0, 0, 0, anchor.Location()).Day()
	day := anchor.Day()
	if day > last {
		day = last
	}
	return time.Date(year, month, day, anchor.Hour(), anchor.Minute(), 0, 0, anchor.Location())
}

func (l *Ledger) current(b *config.CreditBudget, now time.Time) (*state, *time.Time, bool) {
	s := l.states[b.ID]
	newBaseline := s == nil || s.AsOf != b.AsOf || s.Balance != b.BalanceUSD
	schedule := b.ResetDate
	if b.ResetTime != "" || b.ResetZone != "" {
		schedule += " " + b.ResetTime + " " + b.ResetZone
	}
	changed := newBaseline || s.Budget != b.BudgetUSD || s.Reset != schedule
	if newBaseline {
		asOf, _ := time.Parse(time.RFC3339, b.AsOf)
		s = &state{AsOf: b.AsOf, Budget: b.BudgetUSD, Balance: b.BalanceUSD, Reset: b.ResetDate, Period: asOf, Seen: map[string]bool{}}
		l.states[b.ID] = s
	}
	// Editing the allowance or schedule is not a fresh balance measurement.
	s.Budget = b.BudgetUSD
	s.Reset = schedule
	if s.Seen == nil {
		s.Seen = map[string]bool{}
	}
	if b.ResetDate == "" {
		return s, nil, changed
	}
	anchor, err := b.RenewalAnchor()
	if err != nil {
		return s, nil, changed
	}
	local := now.In(anchor.Location())
	due := monthly(anchor, local.Year(), local.Month())
	if due.After(now) {
		due = monthly(anchor, local.Year(), local.Month()-1)
	}
	if !due.Before(anchor) && due.After(s.Period) {
		changed = true
		s.Period = due
		s.Spent = 0
		s.Unpriced = 0
		s.Seen = map[string]bool{}
	}
	next := anchor
	if !next.After(now) {
		next = monthly(anchor, local.Year(), local.Month())
		if !next.After(now) {
			next = monthly(anchor, local.Year(), local.Month()+1)
		}
	}
	return s, &next, changed
}

func (l *Ledger) Snapshot(b *config.CreditBudget, provider string, now time.Time) (Item, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.err != nil {
		return Item{}, fmt.Errorf("budget ledger unavailable")
	}
	s, next, changed := l.current(b, now)
	balance := s.Balance
	asOf, _ := time.Parse(time.RFC3339, b.AsOf)
	if s.Period.After(asOf) {
		balance = b.BudgetUSD
	}
	if changed {
		if err := l.save(); err != nil {
			return Item{}, err
		}
	}
	return Item{b.ID, provider, b.BudgetUSD, balance - s.Spent, s.Spent, next, s.Unpriced}, nil
}

// Observe consumes completed executor records, including streaming completions.
// Stale in-flight requests cannot debit a newer manual snapshot or reset period.
func (l *Ledger) Observe(b *config.CreditBudget, r usage.Record, now time.Time) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.err != nil {
		return fmt.Errorf("budget ledger unavailable")
	}
	s, _, changed := l.current(b, now)
	if r.RequestedAt.IsZero() || r.RequestedAt.Before(s.Period) || r.RequestedAt.After(now) {
		if changed {
			return l.save()
		}
		return nil
	}
	requestID, errID := uuid.Parse(r.RequestID)
	if errID != nil {
		s.Unpriced++
		return l.save()
	}
	r.RequestID = requestID.String()
	if s.Seen[r.RequestID] {
		return nil
	}
	s.Seen[r.RequestID] = true
	if cost, ok := recordCost(b, r); ok {
		s.Spent += cost
	} else {
		s.Unpriced++
	}
	return l.save()
}

func (l *Ledger) save() error {
	if l.path == "" {
		return nil
	}
	b, err := yaml.Marshal(l.states)
	if err != nil {
		return l.fail()
	}
	f, err := os.CreateTemp(filepath.Dir(l.path), ".provider-budget-*")
	if err != nil {
		return l.fail()
	}
	name := f.Name()
	defer func() { _ = os.Remove(name) }()
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	errClose := f.Close()
	if err == nil {
		err = errClose
	}
	if err == nil {
		err = os.Rename(name, l.path)
	}
	if err == nil {
		d, errOpen := os.Open(filepath.Dir(l.path))
		if errOpen != nil {
			err = errOpen
		} else {
			err = d.Sync()
			_ = d.Close()
		}
	}
	if err != nil {
		return l.fail()
	}
	return nil
}

func (l *Ledger) fail() error { l.err = fmt.Errorf("budget ledger persistence failed"); return l.err }
