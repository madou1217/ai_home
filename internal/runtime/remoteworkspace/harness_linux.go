//go:build linux

package remoteworkspace

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"

	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

// HarnessFeature describes an actually implemented integration path, not
// a model feature. Interactive PTY requests must use the isolated open RPC;
// advertised RemotePTY alone is not proof of a functioning OS sandbox.
type HarnessFeature string

const (
	FeatureFilesystem HarnessFeature = "native-filesystem"
	FeatureWatch      HarnessFeature = "authority-watch"
	FeatureExec       HarnessFeature = "structured-authority-exec"
	FeaturePTY        HarnessFeature = "isolated-authority-pty"
)

type HarnessManifest struct {
	ID       string
	Protocol string
	Required []HarnessFeature
}
type HarnessHandle interface{ Close() error }

// HarnessAdapter is a trusted host-side adapter. Start receives the
// workspace, not management credentials. Provider-specific configuration
// is owned by the concrete adapter. Stop all started processes on error.
type HarnessAdapter interface {
	Manifest() HarnessManifest
	// Preflight is a read-only check before mounting or starting a provider.
	Preflight(context.Context, string) error
	Start(context.Context, *NativeWorkspace) (HarnessHandle, error)
}
type registeredHarness struct {
	manifest HarnessManifest
	adapter  HarnessAdapter
}
type HarnessRegistry struct {
	entries map[string]registeredHarness
}

// Interfaces containing a nil concrete pointer are not equal to nil.
// A failed adapter may return such a pointer through HarnessHandle; never
// call Close on it or obscure the original startup failure.
func nilHarnessValue(v any) bool {
	if v == nil {
		return true
	}
	switch value := reflect.ValueOf(v); value.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return value.IsNil()
	default:
		return false
	}
}

func validHarnessName(s string) bool {
	if len(s) == 0 || len(s) > 64 {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '.') {
			return false
		}
	}
	return true
}
func NewHarnessRegistry(adapters ...HarnessAdapter) (*HarnessRegistry, error) {
	registry := &HarnessRegistry{entries: make(map[string]registeredHarness)}
	for _, a := range adapters {
		if nilHarnessValue(a) {
			return nil, errors.New("nil harness adapter")
		}
		m := a.Manifest()
		if !validHarnessName(m.ID) || !validHarnessName(m.Protocol) {
			return nil, errors.New("invalid harness identity or protocol")
		}
		if _, ok := registry.entries[m.ID]; ok {
			return nil, errors.New("duplicate harness adapter: " + m.ID)
		}
		m.Required = slices.Clone(m.Required)
		seen := map[HarnessFeature]bool{}
		for _, f := range m.Required {
			switch f {
			case FeatureFilesystem, FeatureWatch, FeatureExec, FeaturePTY:
			default:
				return nil, errors.New("unknown harness feature")
			}
			if seen[f] {
				return nil, errors.New("duplicate harness feature")
			}
			seen[f] = true
		}
		// A writable recovering mount requires both FS and watch. PTY
		// requires structured approval and command lifetime capabilities.
		if !seen[FeatureFilesystem] || !seen[FeatureWatch] || (seen[FeaturePTY] && !seen[FeatureExec]) {
			return nil, errors.New("incomplete native harness manifest")
		}
		registry.entries[m.ID] = registeredHarness{manifest: m, adapter: a}
	}
	return registry, nil
}
func (r *HarnessRegistry) Manifests() []HarnessManifest {
	out := make([]HarnessManifest, 0, len(r.entries))
	for _, entry := range r.entries {
		m := entry.manifest
		m.Required = slices.Clone(m.Required)
		out = append(out, m)
	}
	slices.SortFunc(out, func(a, b HarnessManifest) int { return strings.Compare(a.ID, b.ID) })
	return out
}

type AuthorityInspector interface {
	InspectAuthority(context.Context, string) (p.AuthorityView, error)
}

func featureOperations(f HarnessFeature) []string {
	switch f {
	case FeatureFilesystem:
		return []string{p.OperationMountLookup, p.OperationMountList, p.OperationMountReadlink, p.OperationMountOpen, p.OperationMountRead, p.OperationMountFstat, p.OperationMountRelease, p.OperationMountLeaseOpen, p.OperationMountLeaseRenew, p.OperationMountLeaseClose, p.OperationMountWriteStatus, p.OperationMountMutate, p.OperationMountWriteOpen, p.OperationMountWriteHandle, p.OperationMountWriteRead, p.OperationMountWriteStat, p.OperationMountWriteRelease, p.OperationMountMutationOutcome}
	case FeatureWatch:
		return []string{p.OperationMountWatch}
	case FeatureExec:
		// Harness preflight requires durable, authority-scoped operations.
		// The adapter API exposes no raw RPC or legacy unowned launch path.
		return []string{p.OperationRemoteExecStartOwned, p.OperationRemoteExecInspect, p.OperationRemoteExecCancelOwned, p.OperationListApprovals, p.OperationDecideApproval, p.OperationWatchJob, p.OperationInterruptJob}
	case FeaturePTY:
		// PTY adapters use journal-owned admission and generation-bound I/O;
		// the raw legacy PTY routes are not exposed through NativeWorkspace.
		return []string{p.OperationPTYInspectOwned, p.OperationPTYOpenOwned, p.OperationPTYCancelOwned, p.OperationPTYStatus, p.OperationPTYLeaseAcquire, p.OperationPTYLeaseStatus, p.OperationPTYLeaseRead, p.OperationPTYLeaseInput, p.OperationPTYLeaseResize}
	default:
		return nil
	}
}
func inspectHarness(ctx context.Context, client NativeClient, workspace string, m HarnessManifest) (p.AuthorityView, error) {
	inspector, ok := client.(AuthorityInspector)
	if !ok {
		return p.AuthorityView{}, errors.New("live authority inspection required for native harness launch")
	}
	v, err := inspector.InspectAuthority(ctx, workspace)
	if err != nil {
		return v, err
	}
	if v.WorkspaceID != workspace || v.ConnectorID == "" || v.SessionID == "" {
		return p.AuthorityView{}, errors.New("invalid live authority identity")
	}
	for _, f := range m.Required {
		ops := featureOperations(f)
		if len(ops) == 0 {
			return p.AuthorityView{}, errors.New("unknown required feature")
		}
		for _, op := range ops {
			if !p.SupportsOperation(v.Capabilities, op) {
				return p.AuthorityView{}, p.NewProtocolError(p.CodeCapabilityNotAllowed, fmt.Sprintf("harness %s requires %s (%s)", m.ID, f, op))
			}
		}
		if f == FeaturePTY {
			if _, ok := client.(PTYRPC); !ok {
				return p.AuthorityView{}, errors.New("isolated PTY transport not available")
			}
		}
	}
	return v, nil
}

// ManagedHarness owns one adapter and its infrastructure. Its lifecycle
// is independent from other harness instances. Cancellation is signaled
// before adapter shutdown and workspace closure, in that order.
type ManagedHarness struct {
	manifest  HarnessManifest
	workspace *NativeWorkspace
	handle    HarnessHandle
	cancel    context.CancelFunc
	once      sync.Once
	closeErr  error
}

func (r *HarnessRegistry) Start(ctx context.Context, client NativeClient, id string, cfg NativeWorkspaceConfig) (*ManagedHarness, error) {
	if ctx == nil || client == nil || cfg.Workspace == "" {
		return nil, errors.New("explicit harness workspace required")
	}
	entry, ok := r.entries[id]
	if !ok {
		return nil, p.NewProtocolError(p.CodeUnsupportedOperation, "native workspace harness is not registered: "+id)
	}
	// No implicit fallbacks, and no permission expansion based on a
	// manifest. Reject before touching the mount or provider process.
	initialAuthority, err := inspectHarness(ctx, client, cfg.Workspace, entry.manifest)
	if err != nil {
		return nil, err
	}
	if slices.Contains(entry.manifest.Required, FeatureExec) && cfg.ExecStateDir == "" {
		return nil, errors.New("native authority execution requires private persistent execution state")
	}
	if !filepath.IsAbs(cfg.Mountpoint) {
		return nil, errors.New("absolute native mountpoint required")
	}
	root, err := filepath.EvalSymlinks(cfg.Mountpoint)
	if err != nil {
		return nil, err
	}
	cfg.Mountpoint = filepath.Clean(root)
	if err = entry.adapter.Preflight(ctx, cfg.Mountpoint); err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	cfg.EnablePTY = slices.Contains(entry.manifest.Required, FeaturePTY)
	cfg.FilesOnly = !slices.Contains(entry.manifest.Required, FeatureExec)
	workspace, err := OpenNativeWorkspace(ctx, client, cfg)
	if err != nil {
		return nil, err
	}
	currentAuthority, err := inspectHarness(ctx, client, cfg.Workspace, entry.manifest)
	if err != nil {
		return nil, errors.Join(err, workspace.Close())
	}
	if currentAuthority.ConnectorID != initialAuthority.ConnectorID ||
		currentAuthority.ConnectorID != workspace.watchEndpoint.ConnectorID {
		return nil, errors.Join(p.NewProtocolError(p.CodeStaleHandle, "connector identity changed during harness admission"), workspace.Close())
	}
	lifetime, cancel := context.WithCancel(workspace.Context())
	handle, err := entry.adapter.Start(lifetime, workspace)
	if err != nil || nilHarnessValue(handle) {
		cancel()
		if err == nil {
			err = errors.New("harness adapter returned no session")
		}
		if !nilHarnessValue(handle) {
			err = errors.Join(err, handle.Close())
		}
		return nil, errors.Join(err, workspace.Close())
	}
	s := &ManagedHarness{manifest: entry.manifest, workspace: workspace, handle: handle, cancel: cancel}
	if err = lifetime.Err(); err != nil {
		return nil, errors.Join(err, s.Close())
	}
	go func() { <-lifetime.Done(); _ = s.Close() }()
	return s, nil
}
func (s *ManagedHarness) Handle() HarnessHandle       { return s.handle }
func (s *ManagedHarness) Workspace() *NativeWorkspace { return s.workspace }
func (s *ManagedHarness) Close() error {
	s.once.Do(func() {
		s.cancel()
		s.closeErr = errors.Join(s.handle.Close(), s.workspace.Close())
	})
	return s.closeErr
}
