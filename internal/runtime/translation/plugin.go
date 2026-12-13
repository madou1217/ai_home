package translation

import (
	"context"
	"sort"
	"strings"
)

// PluginProvider binds a descriptor to an execution function in a leased host generation.
// Streaming providers emit actual upstream deltas through the host.
type PluginProvider struct {
	Descriptor ProviderDescriptor
	Revision   string
	Execute    func(context.Context, ExecuteRouteInput, map[string]string, func(StreamEvent)) RunResult
}

type PluginSnapshot struct {
	Providers map[string]PluginProvider
	Revision  string
	Release   func()
	// BundlesOnDemand is a discovery hint, never an execution binding.
	BundlesOnDemand bool
}

type PluginSource interface {
	AcquireTranslationProviders(context.Context) PluginSnapshot
}

// ReadPluginCatalog must not activate a generation just to render settings.
// Sources without a read-only view still expose the built-in configuration schemas.
func ReadPluginCatalog(source PluginSource) PluginSnapshot {
	if catalog, ok := source.(interface{ TranslationProviderCatalog() PluginSnapshot }); ok {
		return catalog.TranslationProviderCatalog()
	}
	return PluginSnapshot{}
}

func (s PluginSnapshot) Find(id string) (ProviderDescriptor, bool) {
	if p, ok := s.Providers[NormalizeProviderID(id)]; ok {
		return p.Descriptor, true
	}
	return FindProviderDescriptor(id)
}

func (s PluginSnapshot) Close() {
	if s.Release != nil {
		s.Release()
	}
}

func (s PluginSnapshot) Statuses(ctx context.Context, path string) ([]ProviderStatusView, error) {
	descriptors := BuiltinProviderDescriptors()
	for i, d := range descriptors {
		if p, ok := s.Providers[d.ID]; ok {
			descriptors[i] = p.Descriptor
		}
	}
	ids := make([]string, 0, len(s.Providers))
	for id := range s.Providers {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if _, ok := FindProviderDescriptor(id); !ok {
			descriptors = append(descriptors, s.Providers[id].Descriptor)
		}
	}
	views, err := listProviderStatuses(ctx, path, descriptors)
	if err != nil {
		return nil, err
	}
	for i := range views {
		if views[i].ID != "aih-gateway" {
			_, views[i].Executable = s.Providers[views[i].ID]
			views[i].OnDemand = !views[i].Executable && s.BundlesOnDemand && views[i].Metadata["bundled"] == "true"
		}
	}
	return views, nil
}

// ValidatePluginDescriptor checks operation and streaming capabilities plus explicit configuration fields.
func ValidatePluginDescriptor(d ProviderDescriptor) bool {
	if d.ContractVersion != 1 || d.ID == "" || d.ID == "aih-gateway" || len(d.ID) > 128 || NormalizeProviderID(d.ID) != d.ID || strings.TrimSpace(d.Label) == "" || len(d.Label) > 128 {
		return false
	}
	if len(d.Capabilities.Operations) == 0 || d.Capabilities.Detection || (d.Capabilities.StreamOptional && !d.Capabilities.Streaming) {
		return false
	}
	seenOps := map[string]bool{}
	for _, op := range d.Capabilities.Operations {
		if seenOps[op] || (op != "batch" && op != "selection" && op != "page" && op != "replace") {
			return false
		}
		seenOps[op] = true
	}
	if len(d.Config.Fields) > 32 || len(d.Config.FieldDefinitions) != len(d.Config.Fields) {
		return false
	}
	seen := map[string]bool{}
	for _, name := range d.Config.Fields {
		f, ok := d.Config.FieldDefinitions[name]
		if !ok || seen[name] || name == "" || len(name) > 128 || strings.TrimSpace(f.Label) == "" || (f.Secret && f.DefaultValue != "") {
			return false
		}
		seen[name] = true
	}
	return true
}
