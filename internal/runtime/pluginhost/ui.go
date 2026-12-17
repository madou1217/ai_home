package pluginhost

import (
	"context"
	"encoding/json"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/madou1217/ai_home/internal/adapters/pluginartifact"
	"github.com/madou1217/ai_home/internal/pluginerr"
)

type UIAction struct {
	Name  string `json:"name"`
	Label string `json:"label"`
	Mode  string `json:"mode"`
}

type UIView struct {
	ID             string     `json:"id"`
	Title          string     `json:"title"`
	PluginID       string     `json:"pluginId"`
	InstanceID     string     `json:"instanceId"`
	ContributionID string     `json:"contributionId"`
	Publisher      string     `json:"publisher"`
	Generation     int64      `json:"generation"`
	Digest         string     `json:"digest"`
	Actions        []UIAction `json:"actions"`
	RetireAction   string     `json:"retireAction,omitempty"`
	StatePath      string     `json:"statePath,omitempty"`
}

type viewBinding struct {
	view      UIView
	publisher pluginartifact.VerifiedViews
	modes     map[string]string
	slots     chan struct{}
}

var actionName = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_.-]{0,95}$`)

func validViewLabel(s string) bool {
	return strings.TrimSpace(s) != "" && len(s) <= 256 && strings.IndexFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) }) < 0
}

func collectViews(ctx context.Context, specs []PluginSpec, generation int64, host HostClient) (map[string]viewBinding, error) {
	var bindings map[string]viewBinding
	for _, spec := range specs {
		for id := range spec.views.Entries {
			raw, err := invokeView(ctx, host, generation, id, map[string]any{"schemaVersion": 1, "kind": "describe"}, 3*time.Second)
			if err != nil {
				return nil, err
			}
			var desc struct {
				Version      int        `json:"schemaVersion"`
				Title        string     `json:"title"`
				Actions      []UIAction `json:"actions"`
				RetireAction string     `json:"retireAction"`
			}
			if len(raw) > 64<<10 || json.Unmarshal(raw, &desc) != nil || desc.Version != 1 || !validViewLabel(desc.Title) || len(desc.Actions) > 128 || desc.Actions == nil {
				return nil, pluginerr.New("plugin_ui_descriptor_invalid", "插件界面描述无效："+id)
			}
			modes := make(map[string]string, len(desc.Actions))
			for _, a := range desc.Actions {
				if !actionName.MatchString(a.Name) || !validViewLabel(a.Label) || modes[a.Name] != "" || (a.Mode != "read" && a.Mode != "write" && a.Mode != "confirm") {
					return nil, pluginerr.New("plugin_ui_descriptor_invalid", "插件界面动作无效："+id)
				}
				modes[a.Name] = a.Mode
			}
			if desc.RetireAction != "" && modes[desc.RetireAction] != "read" {
				return nil, pluginerr.New("plugin_ui_descriptor_invalid", "退役摘要必须引用已声明的只读动作："+id)
			}
			if bindings == nil {
				bindings = make(map[string]viewBinding)
			}
			// IDs are unique per published snapshot. Never silently open another
			// generation for an old list item, even after an identical reinstall.
			view := UIView{ID: newTicketID(), Title: desc.Title, PluginID: spec.PluginID, InstanceID: spec.InstanceID, ContributionID: id, Publisher: spec.views.Publisher, Generation: generation, Digest: spec.Digest, Actions: desc.Actions}
			view.RetireAction = desc.RetireAction
			if spec.StateDir != "" {
				view.StatePath = "plugins/state/" + filepath.Base(spec.StateDir)
			}
			bindings[id] = viewBinding{view: view, publisher: spec.views, modes: modes, slots: make(chan struct{}, maxInFlight)}
		}
	}
	return bindings, nil
}

func (s *Service) listViews() []UIView {
	views := []UIView{}
	lease := s.runtime.Acquire()
	if lease == nil {
		return views
	}
	defer lease.Release()
	if !lease.Snapshot.ready || len(lease.Snapshot.views) == 0 {
		return views
	}
	for _, c := range lease.Snapshot.Projection.ByCapability("ui") {
		if b, ok := lease.Snapshot.views[c.ID]; ok && b.publisher.Trusted(s.aiHomeDir) {
			views = append(views, b.view)
		}
	}
	return views
}

func (s *Service) viewBinding(lease *Lease, id string) (viewBinding, bool) {
	if lease != nil && lease.Snapshot.ready {
		for _, b := range lease.Snapshot.views {
			if b.view.ID == id && b.publisher.Trusted(s.aiHomeDir) {
				return b, true
			}
		}
	}
	return viewBinding{}, false
}
