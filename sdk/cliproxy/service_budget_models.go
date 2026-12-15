package cliproxy

import (
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/providerbudget"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

// Prefix enforcement stays intact. Only priced entries already in this key's
// native catalog receive an additional public route; plugin models cannot join.
func applyBudgetModelPrefixes(cfg *config.Config, a *coreauth.Auth, models, native []*ModelInfo) []*ModelInfo {
	force := cfg != nil && cfg.ForceModelPrefix
	out := applyModelPrefixes(models, a.Prefix, force)
	if !force || a.FileName != "" || a.AuthKind() != coreauth.AuthKindAPIKey {
		return out
	}
	b := providerbudget.ConfiguredBudget(cfg, a.Provider, a.Prefix, a.Attributes)
	if b == nil || !b.SharedPool {
		return out
	}
	seen := map[string]bool{}
	for _, model := range out {
		if model != nil {
			seen[model.ID] = true
		}
	}
	for _, model := range native {
		if model == nil || seen[model.ID] {
			continue
		}
		actual := model.ID
		if model.MetadataModelID != "" {
			actual = model.MetadataModelID
		}
		if model.SourceModelID != "" {
			actual = model.SourceModelID
		}
		if !providerbudget.Priced(b, actual) {
			continue
		}
		seen[model.ID] = true
		out = append(out, model)
	}
	return out
}
