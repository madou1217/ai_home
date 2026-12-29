package usagepricing

import "testing"

func TestCatalogMatchHandlesAihNamespacePrefixForPricing(t *testing.T) {
	catalog := NewCatalog(map[string]Record{
		"openai/gpt-6.1-sol": {Model: "openai/gpt-6.1-sol", InputCostPerToken: 2e-6, OutputCostPerToken: 10e-6},
	})
	idx := NewAttributionIndex([]string{"opencode", "openai"})
	identity := idx.Resolve("aih/gpt-6.1-sol", "opencode")
	rec := catalog.Match(identity)
	if rec == nil {
		t.Fatal("Catalog.Match() did not match bare model for aih/gpt-6.1-sol")
	}
	cost := CalculateCostUSD(Usage{InputTokens: 1_000_000, OutputTokens: 1_000_000}, rec)
	if cost < 12 || cost > 12 {
		t.Fatalf("CalculateCostUSD() = %v, want 12", cost)
	}
}
