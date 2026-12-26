package terminaltitle

import (
	"strings"
	"sync"

	"github.com/madou1217/ai_home/core/providers"
)

var (
	labelCatalogOnce sync.Once
	labelCatalog     *providers.Catalog
)

// ProviderLabel is the human-readable provider segment. Presentation facts come
// from the provider catalog, never a provider-name switch in callers.
func ProviderLabel(providerID string) string {
	id := strings.ToLower(strings.TrimSpace(providerID))
	if id == "" {
		return ""
	}
	labelCatalogOnce.Do(func() {
		catalog, err := providers.NewCatalog(providers.BuiltinManifest())
		if err == nil {
			labelCatalog = catalog
		}
	})
	if labelCatalog != nil {
		if definition, ok := labelCatalog.Get(id); ok {
			if label := strings.TrimSpace(definition.Presentation.Label); label != "" {
				return label
			}
			if short := strings.TrimSpace(definition.Presentation.Short); short != "" {
				return short
			}
		}
	}
	return strings.ToUpper(id[:1]) + id[1:]
}
