package managementops

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/madou1217/ai_home/contracts/modelpricing"
)

type fixedUsagePricingResolver struct {
	quote modelpricing.Quote
	calls int
}

func (resolver *fixedUsagePricingResolver) ResolveQuote(
	_ context.Context,
	request modelpricing.QuoteRequest,
) (modelpricing.Quote, error) {
	resolver.calls++
	quote := resolver.quote
	quote.Provider = request.Provider
	quote.Model = request.Model
	return quote.Normalize(), nil
}

func (resolver *fixedUsagePricingResolver) ResolveMetadata(
	context.Context,
	modelpricing.MetadataRequest,
) (modelpricing.Metadata, error) {
	return modelpricing.Metadata{}, nil
}

func TestUsageStoreFallsBackToResolverForUnlistedModel(t *testing.T) {
	ctx := context.Background()
	nowMS := int64(1700000100000)
	store, err := NewUsageStore(ctx, filepath.Join(t.TempDir(), "aih.db"), []string{"claude"}, func() time.Time {
		return time.UnixMilli(nowMS)
	})
	if err != nil {
		t.Fatalf("NewUsageStore() error = %v", err)
	}
	defer func() { _ = store.Close() }()
	input, output, cacheRead := 2.0, 10.0, 0.1
	resolver := &fixedUsagePricingResolver{quote: modelpricing.Quote{
		Provider:  "claude",
		Model:     "deepseek-v4.1-flash-1214",
		Currency:  modelpricing.CurrencyUSD,
		Unit:      modelpricing.UnitPerMillionTokens,
		Input:     &input,
		Output:    &output,
		CacheRead: &cacheRead,
		Source: modelpricing.Source{
			ID:        "test:family",
			Kind:      modelpricing.SourceAggregator,
			Authority: modelpricing.AuthorityFor(modelpricing.SourceAggregator),
		},
		Derived:     true,
		DerivedFrom: "deepseek/deepseek-flash",
	}}
	store.SetPricingResolver(resolver)
	const model = "deepseek-v4.1-flash-1214"
	inserted, err := store.InsertUsageBatch(ctx, []UsageRecordInput{
		{
			EventKey:             "gateway:req-1",
			Provider:             "claude",
			SourceKind:           "server_go_gateway",
			Model:                model,
			InputTokens:          1_000_000,
			OutputTokens:         1_000_000,
			CacheReadInputTokens: 2_000_000,
			TotalTokens:          4_000_000,
			TimestampMS:          nowMS,
		},
		{
			EventKey:             "gateway:req-2",
			Provider:             "claude",
			SourceKind:           "server_go_gateway",
			Model:                model,
			InputTokens:          1_000_000,
			OutputTokens:         1_000_000,
			CacheReadInputTokens: 2_000_000,
			TotalTokens:          4_000_000,
			TimestampMS:          nowMS + 1,
		},
	})
	if err != nil || inserted != 2 {
		t.Fatalf("InsertUsageBatch() = (%d, %v), want (2, nil)", inserted, err)
	}
	var totalCost float64
	if err := store.DB().QueryRowContext(ctx, `SELECT SUM(cost_usd) FROM model_usage_records WHERE model = ?`, model).Scan(&totalCost); err != nil {
		t.Fatalf("query cost error = %v", err)
	}
	const want = 12.2 * 2
	if totalCost < want-1e-6 || totalCost > want+1e-6 {
		t.Fatalf("total cost = %v, want %v", totalCost, want)
	}
	if resolver.calls != 1 {
		t.Fatalf("ResolveQuote calls = %d, want 1 (cache within snapshot)", resolver.calls)
	}
}
