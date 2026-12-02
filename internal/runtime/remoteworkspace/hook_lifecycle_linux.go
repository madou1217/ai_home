//go:build linux

package remoteworkspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"github.com/google/uuid"
	"github.com/madou1217/ai_home/internal/adapters/remotefsmount"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
	"golang.org/x/sys/unix"
)

const managedHookPath = ".agents/hooks.json"
const hookReceiptName = "native-hook-receipt.json"

// ManagedHook owns one workspace hook without overwriting user configuration.
// All project changes go through the authority journal, including cleanup.
// A durable private receipt allows explicit offline recovery after a crash.
type ManagedHook struct {
	mu         sync.Mutex
	client     NativeClient
	operations *remotefsmount.ManagedOperations
	workspace  string
	state      *os.Root
	lock       *os.File
	receipt    *hookReceipt
	closed     bool
}
type hookReceipt struct {
	Workspace      string `json:"workspace"`
	RootIdentity   string `json:"rootIdentity"`
	ConnectorID    string `json:"connectorId,omitempty"`
	ParentIdentity string `json:"parentIdentity"`
	Stage          string `json:"stage"`
	CreateID       string `json:"createId"`
	WriteID        string `json:"writeId"`
	RenameID       string `json:"renameId"`
	CleanupID      string `json:"cleanupId"`
}

func OpenManagedHook(client NativeClient, workspace, stateDir string) (*ManagedHook, error) {
	if client == nil || workspace == "" || !filepath.IsAbs(stateDir) {
		return nil, errors.New("explicit native hook state required")
	}
	info, err := os.Lstat(stateDir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("hook state directory must be existing and private")
	}
	// Go's FileInfo.Sys is platform-specific; validate ownership on the opened fd.
	root, err := os.OpenRoot(stateDir)
	if err != nil {
		return nil, err
	}
	dir, err := root.Open(".")
	if err != nil {
		root.Close()
		return nil, err
	}
	var ds unix.Stat_t
	e := unix.Fstat(int(dir.Fd()), &ds)
	dir.Close()
	if e != nil || ds.Uid != uint32(os.Getuid()) || ds.Mode&0077 != 0 {
		root.Close()
		return nil, errors.New("hook state is not owned by current user")
	}
	f, err := root.OpenFile("native-hook.lock", os.O_CREATE|os.O_RDWR|unix.O_NOFOLLOW, 0600)
	if err != nil {
		root.Close()
		return nil, err
	}
	fail := func(e error) (*ManagedHook, error) { f.Close(); root.Close(); return nil, e }
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0077 != 0 {
		return fail(errors.New("invalid hook lock file"))
	}
	if err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return fail(errors.New("another native session owns this hook state"))
	}
	h := &ManagedHook{client: client, workspace: workspace, state: root, lock: f}
	raw, err := root.OpenFile(hookReceiptName, os.O_RDONLY|unix.O_NOFOLLOW, 0)
	if err == nil {
		info, e := raw.Stat()
		if e != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
			raw.Close()
			return fail(errors.New("invalid native hook receipt"))
		}
		data, e := io.ReadAll(io.LimitReader(raw, 16385))
		raw.Close()
		var r hookReceipt
		if e != nil || len(data) > 16384 || json.Unmarshal(data, &r) != nil || !r.valid(workspace) {
			return fail(errors.New("invalid native hook receipt; preserve for operator"))
		}
		h.receipt = &r
	} else if !errors.Is(err, os.ErrNotExist) {
		return fail(err)
	}
	return h, nil
}
func (r hookReceipt) valid(workspace string) bool {
	if r.Workspace != workspace || r.RootIdentity == "" || r.ParentIdentity == "" || r.Stage != ".agents/aih-hook-"+r.CreateID+".tmp" {
		return false
	}
	ids := map[string]bool{}
	for _, v := range []string{r.CreateID, r.WriteID, r.RenameID, r.CleanupID} {
		u, e := uuid.Parse(v)
		if e != nil || u == uuid.Nil || u.String() != v || ids[v] {
			return false
		}
		ids[v] = true
	}
	return true
}
func (h *ManagedHook) lookup(ctx context.Context, name, parent string) (p.MountMetadata, error) {
	var md p.MountMetadata
	err := h.operations.MountRead(ctx, h.workspace, p.OperationMountLookup, p.MountPathRequest{Path: name, ParentIdentity: parent}, &md)
	return md.Version(), err
}
func (h *ManagedHook) mutate(ctx context.Context, r p.MutationRequest) (p.MutationResult, error) {
	var out p.MutationResult
	if err := h.operations.MountWrite(ctx, h.workspace, p.OperationMountMutate, r, &out); err != nil {
		return out, err
	}
	if out.ID != r.ID || out.State != "committed" {
		return out, fmt.Errorf("hook mutation %s did not commit: %s", r.Operation, out.State)
	}
	return out, nil
}
func (h *ManagedHook) syncState() error {
	d, err := h.state.Open(".")
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}
func (h *ManagedHook) persist(r hookReceipt) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	f, err := h.state.OpenFile(hookReceiptName, os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	// Keep even a partially persisted receipt on failure: never guess ownership.
	h.receipt = &r
	n, err := f.Write(b)
	if err == nil && n != len(b) {
		err = io.ErrShortWrite
	}
	return errors.Join(err, f.Sync(), f.Close(), h.syncState())
}

// openOperations runs under h.mu. It pins the exact durable connector and
// root while retaining the existing mutation journal and recovery checks.
func (h *ManagedHook) openOperations(ctx context.Context, connector, root string) (func() error, error) {
	if h.receipt != nil {
		connector, root = h.receipt.ConnectorID, h.receipt.RootIdentity
	}
	operations, err := remotefsmount.OpenManagedOperations(ctx, h.client, h.workspace, connector, root)
	if err != nil {
		return nil, err
	}
	h.operations = operations
	return func() error { err := operations.Close(); h.operations = nil; return err }, nil
}

func (h *ManagedHook) Install(ctx context.Context, raw []byte, connectorID, rootIdentity string) (retErr error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || h.receipt != nil {
		return errors.New("native hook recovery required before another install")
	}
	if connectorID == "" || rootIdentity == "" || len(raw) == 0 || len(raw) > p.MaxMutationData || !json.Valid(raw) {
		return errors.New("invalid managed hook configuration")
	}
	closeOperations, err := h.openOperations(ctx, connectorID, rootIdentity)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, closeOperations()) }()
	root, err := h.lookup(ctx, ".", "")
	if err != nil {
		return err
	}
	if root.Kind != "directory" || root.Identity == "" {
		return errors.New("invalid authority root")
	}
	parent, err := h.lookup(ctx, ".agents", root.Identity)
	if p.ErrorCode(err) == p.CodePathNotFound {
		out, e := h.mutate(ctx, p.MutationRequest{ID: uuid.NewString(), Operation: p.MutationMkdir, Path: ".agents", ParentIdentity: root.Identity, Mode: 0700})
		if e != nil {
			return e
		}
		if out.Metadata == nil {
			return errors.New("missing hook parent metadata")
		}
		parent = *out.Metadata
	} else if err != nil {
		return err
	}
	if parent.Kind != "directory" || parent.Identity == "" {
		return errors.New("hook parent must be a real directory")
	}
	if _, err = h.lookup(ctx, managedHookPath, parent.Identity); err == nil {
		return errors.New("existing .agents/hooks.json; refusing overwrite")
	} else if p.ErrorCode(err) != p.CodePathNotFound {
		return err
	}
	r := hookReceipt{Workspace: h.workspace, RootIdentity: root.Identity, ConnectorID: h.operations.ConnectorID(), ParentIdentity: parent.Identity, CreateID: uuid.NewString(), WriteID: uuid.NewString(), RenameID: uuid.NewString(), CleanupID: uuid.NewString()}
	r.Stage = ".agents/aih-hook-" + r.CreateID + ".tmp"
	if err = h.persist(r); err != nil {
		return err
	}
	create, err := h.mutate(ctx, p.MutationRequest{ID: r.CreateID, Operation: p.MutationCreate, Path: r.Stage, ParentIdentity: r.ParentIdentity, Mode: 0600})
	if err != nil {
		return err
	}
	if create.Metadata == nil {
		return errors.New("hook stage metadata missing")
	}
	write, err := h.mutate(ctx, p.MutationRequest{ID: r.WriteID, Operation: p.MutationWrite, Path: r.Stage, ParentIdentity: r.ParentIdentity, Expected: create.Metadata, Data: raw})
	if err != nil {
		return err
	}
	if write.Metadata == nil || write.Written != len(raw) {
		return errors.New("hook write verification incomplete")
	}
	moved, err := h.mutate(ctx, p.MutationRequest{ID: r.RenameID, Operation: p.MutationRename, Path: r.Stage, ParentIdentity: r.ParentIdentity, Expected: write.Metadata, Destination: managedHookPath, DestinationParentIdentity: r.ParentIdentity})
	if err != nil {
		return err
	}
	if moved.Metadata == nil {
		return errors.New("hook publication metadata missing")
	}
	current, err := h.lookup(ctx, managedHookPath, r.ParentIdentity)
	if err != nil || current != *moved.Metadata {
		return errors.New("published hook changed")
	}
	return nil
}
func (h *ManagedHook) outcome(ctx context.Context, id string) (p.MutationResult, error) {
	var out p.MutationResult
	if err := h.operations.MountWrite(ctx, h.workspace, p.OperationMountMutationOutcome, p.MountMutationOutcomeRequest{ID: id}, &out); err != nil {
		return out, err
	}
	if out.ID != id {
		return out, errors.New("unexpected hook operation identity")
	}
	switch out.State {
	case "unknown", "rejected", "committed":
		return out, nil
	default:
		return out, errors.New("uncertain hook mutation; inspect authority journal before cleanup")
	}
}
func (h *ManagedHook) cleanupLocked(ctx context.Context) error {
	r := h.receipt
	if r == nil {
		return nil
	}
	if !r.valid(h.workspace) {
		return errors.New("invalid hook receipt")
	}
	root, err := h.lookup(ctx, ".", "")
	if err != nil {
		return err
	}
	if root.Identity != r.RootIdentity {
		return errors.New("authority root changed; receipt retained")
	}
	parent, err := h.lookup(ctx, ".agents", r.RootIdentity)
	if err != nil {
		return err
	}
	if parent.Identity != r.ParentIdentity || parent.Kind != "directory" {
		return errors.New("hook parent changed; receipt retained")
	}
	clean, err := h.outcome(ctx, r.CleanupID)
	if err != nil {
		return err
	}
	if clean.State == "committed" {
		return h.removeReceipt()
	}
	if clean.State == "rejected" {
		return errors.New("cleanup previously rejected; inspect retained receipt")
	}
	var name string
	var expected *p.MountMetadata
	for _, step := range []struct{ id, name string }{{r.RenameID, managedHookPath}, {r.WriteID, r.Stage}, {r.CreateID, r.Stage}} {
		out, e := h.outcome(ctx, step.id)
		if e != nil {
			return e
		}
		if out.State == "committed" {
			if out.Metadata == nil || out.Metadata.Kind != "file" || out.Metadata.Identity == "" {
				return errors.New("hook outcome metadata missing")
			}
			name, expected = step.name, out.Metadata
			break
		}
	}
	if expected == nil {
		// No committed mutation owns a file. Never remove a pre-existing user hook.
		return h.removeReceipt()
	}
	if path.Dir(name) != ".agents" || !strings.HasPrefix(name, ".agents/") {
		return errors.New("invalid hook path")
	}
	actual, err := h.lookup(ctx, name, r.ParentIdentity)
	if err != nil || actual.Version() != expected.Version() {
		return errors.New("managed hook modified or moved; refusing cleanup; receipt retained")
	}
	_, err = h.mutate(ctx, p.MutationRequest{ID: r.CleanupID, Operation: p.MutationUnlink, Path: name, ParentIdentity: r.ParentIdentity, Expected: expected})
	if err != nil {
		return err
	}
	return h.removeReceipt()
}
func (h *ManagedHook) removeReceipt() error {
	if err := h.state.Remove(hookReceiptName); err != nil {
		return err
	}
	if err := h.syncState(); err != nil {
		return err
	}
	h.receipt = nil
	return nil
}

// Recover is explicit and only touches a journal-proven, unchanged object.
func (h *ManagedHook) Recover(ctx context.Context) (retErr error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return errors.New("managed hook closed")
	}
	if h.receipt == nil {
		return nil
	}
	closeOperations, err := h.openOperations(ctx, "", "")
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, closeOperations()) }()
	return h.cleanupLocked(ctx)
}
func (h *ManagedHook) Pending() bool { h.mu.Lock(); defer h.mu.Unlock(); return h.receipt != nil }
func (h *ManagedHook) Close() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil
	}
	h.closed = true
	return errors.Join(h.lock.Close(), h.state.Close())
}
