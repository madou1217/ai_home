package modelsapi

import (
	"context"

	"github.com/madou1217/ai_home/application/modelmetadata"
)

// Bundled catalogs can supply both sets of metadata without starting a
// second CLI subprocess. Other readers retain the individual lookup path.
type bundledMetadataReader interface {
	ReadBundledMetadata(context.Context) (map[string]modelmetadata.ContextWindow, map[string][]modelmetadata.ServiceTier, error)
}

// applyBundledMetadata only joins exact IDs. Provider-specific aliases and
// unknown models must not borrow another model's compaction policy.
func (handler *Handler) applyBundledMetadata(ctx context.Context, catalog *codexModelList) (map[string][]modelmetadata.ServiceTier, error) {
	if handler.contextWindows == nil {
		return nil, nil
	}
	var windows map[string]modelmetadata.ContextWindow
	var tiers map[string][]modelmetadata.ServiceTier
	var err error
	if bulk, ok := handler.contextWindows.(bundledMetadataReader); ok {
		windows, tiers, err = bulk.ReadBundledMetadata(ctx)
	} else {
		windows, err = handler.contextWindows.ReadContextWindows(ctx)
	}
	for index := range catalog.Models {
		model := &catalog.Models[index]
		if window, found := windows[model.Slug]; found && window.IsValid() {
			model.ContextWindow = window.Tokens
			model.MaxContextWindow = window.MaximumTokens
			model.AutoCompactTokenLimit = window.AutoCompactTokens
		}
	}
	return tiers, err
}
