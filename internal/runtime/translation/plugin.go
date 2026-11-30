package translation

import (
	"context"
	"strings"
)

// PluginProvider binds a descriptor to an execution function in a leased host generation.
// V1 supports complete-result batch operations only; it does not simulate streaming.
type PluginProvider struct {
	Descriptor ProviderDescriptor
	Execute    func(context.Context, ExecuteRouteInput, map[string]string) RunResult
}

type PluginSnapshot struct {
	Providers map[string]PluginProvider
	Revision  string
	Release   func()
}

type PluginSource interface {
	AcquireTranslationProviders(context.Context) PluginSnapshot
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
	for id, p := range s.Providers {
		if _, ok := FindProviderDescriptor(id); !ok {
			descriptors = append(descriptors, p.Descriptor)
		}
	}
	return listProviderStatuses(ctx, path, descriptors)
}

// ValidatePluginDescriptor restricts V1 to batch execution and explicit configuration fields.
func ValidatePluginDescriptor(d ProviderDescriptor) bool {
	if d.ContractVersion != 1 || d.ID == "" || d.ID == "aih-gateway" || len(d.ID) > 128 || NormalizeProviderID(d.ID) != d.ID || strings.TrimSpace(d.Label) == "" || len(d.Label) > 128 {
		return false
	}
	if d.Capabilities.Streaming || len(d.Capabilities.Operations) != 1 || d.Capabilities.Operations[0] != "batch" || d.Capabilities.Detection {
		return false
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
