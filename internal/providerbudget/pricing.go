package providerbudget

import (
	"math"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/usage"
)

func finiteCost(v float64) bool { return v >= 0 && !math.IsNaN(v) && !math.IsInf(v, 0) }

func recordCost(b *config.CreditBudget, r usage.Record) (float64, bool) {
	d := r.Detail
	if c := d.CostDetails; c != nil {
		for _, v := range []*float64{c.Cost, c.UpstreamInferenceCost} {
			if v != nil {
				return *v, finiteCost(*v)
			}
		}
		if c.UpstreamInferencePromptCost != nil && c.UpstreamInferenceCompletionsCost != nil {
			v := *c.UpstreamInferencePromptCost + *c.UpstreamInferenceCompletionsCost
			return v, finiteCost(*c.UpstreamInferencePromptCost) && finiteCost(*c.UpstreamInferenceCompletionsCost) && finiteCost(v)
		}
	}
	model := r.ResponseModel
	if model == "" {
		model = r.Model
	}
	p, ok := b.Prices[model]
	if !ok || p.Input == nil || p.Output == nil {
		return 0, false
	}
	// Only the canonical non-overlapping complete buckets support reliable estimates.
	t := d.TokenBreakdown
	if !t.Valid() || t.Quality != usage.TokenAccountingQualityComplete || t.TotalTokens == 0 || d.ToolUsageDetails != nil || (d.ImageCount != nil && *d.ImageCount > 0) || d.MediaCounts != nil {
		return 0, false
	}
	if t.Input.CacheReadTokens > 0 && p.CacheRead == nil || t.Input.CacheWriteTokens > 0 && p.CacheWrite == nil {
		return 0, false
	}
	cost := float64(t.Input.UncachedTokens)**p.Input + float64(t.Output.TotalTokens)**p.Output
	if p.CacheRead != nil {
		cost += float64(t.Input.CacheReadTokens) * *p.CacheRead
	}
	if p.CacheWrite != nil {
		cost += float64(t.Input.CacheWriteTokens) * *p.CacheWrite
	}
	cost /= 1e6
	return cost, finiteCost(cost)
}
