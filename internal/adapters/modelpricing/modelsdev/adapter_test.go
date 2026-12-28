package modelsdev

import (
	"context"
	"testing"

	"github.com/madou1217/ai_home/contracts/modelpricing"
)

func TestQuoteDerivesFamilyPriceForNewModelWithoutProviderPrice(t *testing.T) {
	adapter, err := New()
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	for _, model := range []string{"deepseek-v4.1-flash-1017", "deepseek-v4.1-flash-1214"} {
		quote, err := adapter.Quote(context.Background(), modelpricing.QuoteRequest{
			SchemaVersion: modelpricing.WireSchemaVersion,
			Kind:          "quote",
			ModelRef:      modelpricing.ModelRef{Provider: "claude", Model: model},
		})
		if err != nil {
			t.Fatalf("Quote(%s) error = %v", model, err)
		}
		if quote.Status != modelpricing.StatusPriced {
			t.Fatalf("Quote(%s) status = %q, want priced", model, quote.Status)
		}
		if !quote.Derived || quote.DerivedFrom != "deepseek/deepseek-flash" {
			t.Fatalf("Quote(%s) derived = (%v, %q), want (true, deepseek/deepseek-flash)", model, quote.Derived, quote.DerivedFrom)
		}
		if quote.Input == nil || quote.Output == nil || quote.CacheRead == nil {
			t.Fatalf("Quote(%s) missing price dimensions: %+v", model, quote)
		}
		if *quote.Input != 0.15 || *quote.Output != 0.6 || *quote.CacheRead != 0.003 {
			t.Fatalf("Quote(%s) prices = (%v,%v,%v), want (0.15,0.6,0.003)", model, *quote.Input, *quote.Output, *quote.CacheRead)
		}
	}
}

func TestQuoteKeepsDirectProviderPriceWithoutDerivation(t *testing.T) {
	adapter, err := New()
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	quote, err := adapter.Quote(context.Background(), modelpricing.QuoteRequest{
		SchemaVersion: modelpricing.WireSchemaVersion,
		Kind:          "quote",
		ModelRef:      modelpricing.ModelRef{Provider: "codex", Model: "gpt-6.1-sol"},
	})
	if err != nil {
		t.Fatalf("Quote() error = %v", err)
	}
	if quote.Status != modelpricing.StatusPriced || quote.Derived || quote.Input == nil || *quote.Input != 2 {
		t.Fatalf("Quote() = %+v, want direct priced input 2", quote)
	}
	unknown, err := adapter.Quote(context.Background(), modelpricing.QuoteRequest{
		SchemaVersion: modelpricing.WireSchemaVersion,
		Kind:          "quote",
		ModelRef:      modelpricing.ModelRef{Provider: "claude", Model: "definitely-not-a-model-xyz"},
	})
	if err != nil {
		t.Fatalf("Quote(unknown) error = %v", err)
	}
	if unknown.Status != modelpricing.StatusUnknown {
		t.Fatalf("Quote(unknown) status = %q, want unknown", unknown.Status)
	}
}
