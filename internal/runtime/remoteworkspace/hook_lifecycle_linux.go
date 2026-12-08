//go:build linux

package remoteworkspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"github.com/google/uuid"
	"github.com/madou1217/ai_home/internal/adapters/providerstorage/providerroot"
	"github.com/madou1217/ai_home/internal/adapters/remotefsmount"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
	"golang.org/x/sys/unix"
)

const managedHookPath = ".agents/hooks.json"
const hookReceiptName = "native-hook-receipt.json"
const hookLockName = "native-hook.lock"

// HookDescriptor parameterizes a workspace hook managed through the authority
// journal. DefaultAGYHookDescriptor preserves the legacy .agents/hooks.json
// layout and receipt filenames.
type HookDescriptor struct {
	Harness           string
	DirPath           string
	FileName          string
	StagePrefix       string
	ReceiptName       string
	LockName          string
	RequireJSON       bool
	RemoveEmptyParent bool
}

func DefaultAGYHookDescriptor() HookDescriptor {
	return HookDescriptor{
		Harness:           "agy",
		DirPath:           ".agents",
		FileName:          "hooks.json",
		StagePrefix:       "aih-hook-",
		ReceiptName:       hookReceiptName,
		LockName:          hookLockName,
		RequireJSON:       true,
		RemoveEmptyParent: true,
	}
}

func HookDescriptorForHarness(harness string) (HookDescriptor, error) {
	switch strings.ToLower(strings.TrimSpace(harness)) {
	case "", "agy":
		return DefaultAGYHookDescriptor(), nil
	case "claude":
		return HookDescriptor{
			Harness:           "claude",
			DirPath:           providerroot.ConfigDir("claude"),
			FileName:          "settings.local.json",
			StagePrefix:       "aih-claude-hook-",
			ReceiptName:       "native-hook-claude-receipt.json",
			LockName:          "native-hook-claude.lock",
			RequireJSON:       true,
			RemoveEmptyParent: true,
		}, nil
	case "codex":
		return HookDescriptor{
			Harness:           "codex",
			DirPath:           providerroot.ConfigDir("codex"),
			FileName:          "hooks.json",
			StagePrefix:       "aih-codex-hook-",
			ReceiptName:       "native-hook-codex-receipt.json",
			LockName:          "native-hook-codex.lock",
			RequireJSON:       true,
			RemoveEmptyParent: true,
		}, nil
	case "pi":
		return HookDescriptor{
			Harness:           "pi",
			DirPath:           ".pi",
			FileName:          "hooks.json",
			StagePrefix:       "aih-pi-hook-",
			ReceiptName:       "native-hook-pi-receipt.json",
			LockName:          "native-hook-pi.lock",
			RequireJSON:       true,
			RemoveEmptyParent: true,
		}, nil
	case "dsh":
		return HookDescriptor{
			Harness:           "dsh",
			DirPath:           ".dsh",
			FileName:          "hooks.json",
			StagePrefix:       "aih-dsh-hook-",
			ReceiptName:       "native-hook-dsh-receipt.json",
			LockName:          "native-hook-dsh.lock",
			RequireJSON:       true,
			RemoveEmptyParent: true,
		}, nil
	case "opencode":
		return HookDescriptor{
			Harness:           "opencode",
			DirPath:           providerroot.InstallDir("opencode"),
			FileName:          "hooks.json",
			StagePrefix:       "aih-opencode-hook-",
			ReceiptName:       "native-hook-opencode-receipt.json",
			LockName:          "native-hook-opencode.lock",
			RequireJSON:       true,
			RemoveEmptyParent: true,
		}, nil
	default:
		return HookDescriptor{}, fmt.Errorf("unsupported managed hook harness: %q", harness)
	}
}

func (d HookDescriptor) TargetPath() string {
	return path.Join(d.DirPath, d.FileName)
}

func normalizeHookDescriptor(d HookDescriptor) (HookDescriptor, error) {
	if d.DirPath == "" && d.FileName == "" {
		return DefaultAGYHookDescriptor(), nil
	}
	d.Harness = strings.ToLower(strings.TrimSpace(d.Harness))
	if d.Harness == "" {
		d.Harness = "custom"
	}
	d.DirPath = strings.TrimSpace(d.DirPath)
	d.FileName = strings.TrimSpace(d.FileName)
	if d.DirPath == "" || d.DirPath == "." || d.DirPath == ".." || strings.ContainsAny(d.DirPath, "/\\\x00") || !fs.ValidPath(d.DirPath) {
		return HookDescriptor{}, errors.New("managed hook parent must be a single safe top-level directory")
	}
	if d.FileName == "" || d.FileName == "." || d.FileName == ".." || strings.ContainsAny(d.FileName, "/\\\x00") || path.Base(d.FileName) != d.FileName {
		return HookDescriptor{}, errors.New("managed hook filename must be a safe basename")
	}
	if d.StagePrefix == "" {
		d.StagePrefix = "aih-hook-"
	}
	if strings.ContainsAny(d.StagePrefix, "/\\\x00") || d.StagePrefix == "." || d.StagePrefix == ".." {
		return HookDescriptor{}, errors.New("invalid managed hook stage prefix")
	}
	if d.ReceiptName == "" {
		d.ReceiptName = hookReceiptName
	}
	if d.LockName == "" {
		d.LockName = hookLockName
	}
	for _, name := range []string{d.ReceiptName, d.LockName} {
		if name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") || path.Base(name) != name {
			return HookDescriptor{}, errors.New("invalid managed hook state filename")
		}
	}
	return d, nil
}

// ManagedHook owns one workspace hook without overwriting user configuration.
// All project changes go through the authority journal, including cleanup.
// A durable private receipt allows explicit offline recovery after a crash.
type ManagedHook struct {
	mu         sync.Mutex
	client     NativeClient
	operations *remotefsmount.ManagedOperations
	workspace  string
	desc       HookDescriptor
	state      *os.Root
	lock       *os.File
	receipt    *hookReceipt
	closed     bool
}
type hookReceipt struct {
	Workspace       string `json:"workspace"`
	Harness         string `json:"harness,omitempty"`
	ParentPath      string `json:"parentPath,omitempty"`
	TargetPath      string `json:"targetPath,omitempty"`
	CreatedParent   bool   `json:"createdParent,omitempty"`
	ParentCleanupID string `json:"parentCleanupId,omitempty"`
	RootIdentity    string `json:"rootIdentity"`
	ConnectorID     string `json:"connectorId,omitempty"`
	ParentIdentity  string `json:"parentIdentity"`
	Stage           string `json:"stage"`
	CreateID        string `json:"createId"`
	WriteID         string `json:"writeId"`
	RenameID        string `json:"renameId"`
	CleanupID       string `json:"cleanupId"`
}

func OpenManagedHook(client NativeClient, workspace, stateDir string) (*ManagedHook, error) {
	return OpenManagedHookWithDescriptor(client, workspace, stateDir, DefaultAGYHookDescriptor())
}

func OpenManagedHookWithDescriptor(client NativeClient, workspace, stateDir string, desc HookDescriptor) (*ManagedHook, error) {
	if client == nil || workspace == "" || !filepath.IsAbs(stateDir) {
		return nil, errors.New("explicit native hook state required")
	}
	desc, err := normalizeHookDescriptor(desc)
	if err != nil {
		return nil, err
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
	f, err := root.OpenFile(desc.LockName, os.O_CREATE|os.O_RDWR|unix.O_NOFOLLOW, 0600)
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
	h := &ManagedHook{client: client, workspace: workspace, desc: desc, state: root, lock: f}
	raw, err := root.OpenFile(desc.ReceiptName, os.O_RDONLY|unix.O_NOFOLLOW, 0)
	if err == nil {
		info, e := raw.Stat()
		if e != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
			raw.Close()
			return fail(errors.New("invalid native hook receipt"))
		}
		data, e := io.ReadAll(io.LimitReader(raw, 16385))
		raw.Close()
		var r hookReceipt
		if e != nil || len(data) > 16384 || json.Unmarshal(data, &r) != nil || !r.valid(workspace, desc) {
			return fail(errors.New("invalid native hook receipt; preserve for operator"))
		}
		h.receipt = &r
	} else if !errors.Is(err, os.ErrNotExist) {
		return fail(err)
	}
	return h, nil
}
func (r hookReceipt) resolvedParent(desc HookDescriptor) string {
	if r.ParentPath != "" {
		return r.ParentPath
	}
	if desc.DirPath != "" {
		return desc.DirPath
	}
	return ".agents"
}
func (r hookReceipt) resolvedTarget(desc HookDescriptor) string {
	if r.TargetPath != "" {
		return r.TargetPath
	}
	if desc.DirPath != "" && desc.FileName != "" {
		return desc.TargetPath()
	}
	return managedHookPath
}
func (r hookReceipt) valid(workspace string, desc HookDescriptor) bool {
	parentPath := r.resolvedParent(desc)
	targetPath := r.resolvedTarget(desc)
	expectedStage := path.Join(parentPath, desc.StagePrefix+r.CreateID+".tmp")
	if r.Workspace != workspace || r.RootIdentity == "" || r.ParentIdentity == "" ||
		parentPath != desc.DirPath || targetPath != desc.TargetPath() || r.Stage != expectedStage {
		return false
	}
	ids := map[string]bool{}
	uuids := []string{r.CreateID, r.WriteID, r.RenameID, r.CleanupID}
	if r.ParentCleanupID != "" {
		uuids = append(uuids, r.ParentCleanupID)
	}
	for _, v := range uuids {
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
	f, err := h.state.OpenFile(h.desc.ReceiptName, os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, 0600)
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
	return h.installLocked(ctx, raw, connectorID, rootIdentity)
}

// Upgrade cleanly retires an existing AIH-managed hook (verifying unchanged
// journal ownership so user edits are never overwritten) and installs the new
// configuration atomically.
func (h *ManagedHook) Upgrade(ctx context.Context, raw []byte, connectorID, rootIdentity string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return errors.New("managed hook closed")
	}
	if h.receipt != nil {
		closeOld, err := h.openOperations(ctx, "", "")
		if err != nil {
			return err
		}
		cleanErr := h.cleanupLocked(ctx)
		if closeErr := closeOld(); closeErr != nil {
			cleanErr = errors.Join(cleanErr, closeErr)
		}
		if cleanErr != nil {
			return cleanErr
		}
	}
	return h.installLocked(ctx, raw, connectorID, rootIdentity)
}

func (h *ManagedHook) installLocked(ctx context.Context, raw []byte, connectorID, rootIdentity string) (retErr error) {
	if connectorID == "" || rootIdentity == "" || len(raw) == 0 || len(raw) > p.MaxMutationData || (h.desc.RequireJSON && !json.Valid(raw)) {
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
	parentPath := h.desc.DirPath
	targetPath := h.desc.TargetPath()
	createdParent := false
	parent, err := h.lookup(ctx, parentPath, root.Identity)
	if p.ErrorCode(err) == p.CodePathNotFound {
		out, e := h.mutate(ctx, p.MutationRequest{ID: uuid.NewString(), Operation: p.MutationMkdir, Path: parentPath, ParentIdentity: root.Identity, Mode: 0700})
		if e != nil {
			return e
		}
		if out.Metadata == nil {
			return errors.New("missing hook parent metadata")
		}
		parent = *out.Metadata
		createdParent = true
	} else if err != nil {
		return err
	}
	if parent.Kind != "directory" || parent.Identity == "" {
		return errors.New("hook parent must be a real directory")
	}
	if _, err = h.lookup(ctx, targetPath, parent.Identity); err == nil {
		return fmt.Errorf("existing %s; refusing overwrite", targetPath)
	} else if p.ErrorCode(err) != p.CodePathNotFound {
		return err
	}
	r := hookReceipt{
		Workspace:      h.workspace,
		Harness:        h.desc.Harness,
		ParentPath:     parentPath,
		TargetPath:     targetPath,
		CreatedParent:  createdParent,
		RootIdentity:   root.Identity,
		ConnectorID:    h.operations.ConnectorID(),
		ParentIdentity: parent.Identity,
		CreateID:       uuid.NewString(),
		WriteID:        uuid.NewString(),
		RenameID:       uuid.NewString(),
		CleanupID:      uuid.NewString(),
	}
	if createdParent {
		r.ParentCleanupID = uuid.NewString()
	}
	r.Stage = path.Join(parentPath, h.desc.StagePrefix+r.CreateID+".tmp")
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
	moved, err := h.mutate(ctx, p.MutationRequest{ID: r.RenameID, Operation: p.MutationRename, Path: r.Stage, ParentIdentity: r.ParentIdentity, Expected: write.Metadata, Destination: targetPath, DestinationParentIdentity: r.ParentIdentity})
	if err != nil {
		return err
	}
	if moved.Metadata == nil {
		return errors.New("hook publication metadata missing")
	}
	current, err := h.lookup(ctx, targetPath, r.ParentIdentity)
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
func (h *ManagedHook) tryRemoveEmptyParentLocked(ctx context.Context, r *hookReceipt, parentPath string) {
	if r == nil || !r.CreatedParent || !h.desc.RemoveEmptyParent || r.ParentCleanupID == "" {
		return
	}
	if prev, err := h.outcome(ctx, r.ParentCleanupID); err == nil && prev.State == "committed" {
		return
	}
	var list p.MountListResult
	if err := h.operations.MountRead(ctx, h.workspace, p.OperationMountList, p.MountListRequest{
		MountPathRequest: p.MountPathRequest{Path: parentPath, Identity: r.ParentIdentity},
	}, &list); err != nil {
		return
	}
	if !list.EOF || len(list.Entries) != 0 {
		// Preserve non-empty directories containing user-added files.
		return
	}
	// Refresh parent directory metadata after unlinking the managed hook file,
	// since removing a child updates the directory's mtime on APFS/ext4/NTFS
	// and reusing pre-unlink metadata causes a spurious version_conflict.
	freshParent, err := h.lookup(ctx, parentPath, r.RootIdentity)
	if err != nil || freshParent.Kind != "directory" || freshParent.Identity != r.ParentIdentity {
		return
	}
	expectedParent := freshParent.Version()
	_, _ = h.mutate(ctx, p.MutationRequest{
		ID:             r.ParentCleanupID,
		Operation:      p.MutationRmdir,
		Path:           parentPath,
		ParentIdentity: r.RootIdentity,
		Expected:       &expectedParent,
	})
}

func (h *ManagedHook) cleanupLocked(ctx context.Context) error {
	r := h.receipt
	if r == nil {
		return nil
	}
	if !r.valid(h.workspace, h.desc) {
		return errors.New("invalid hook receipt")
	}
	parentPath := r.resolvedParent(h.desc)
	targetPath := r.resolvedTarget(h.desc)
	root, err := h.lookup(ctx, ".", "")
	if err != nil {
		return err
	}
	if root.Identity != r.RootIdentity {
		return errors.New("authority root changed; receipt retained")
	}
	parent, err := h.lookup(ctx, parentPath, r.RootIdentity)
	if err != nil {
		if p.ErrorCode(err) == p.CodePathNotFound {
			if clean, cleanErr := h.outcome(ctx, r.CleanupID); cleanErr == nil && clean.State == "committed" {
				return h.removeReceipt()
			}
		}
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
		h.tryRemoveEmptyParentLocked(ctx, r, parentPath)
		return h.removeReceipt()
	}
	if clean.State == "rejected" {
		return errors.New("cleanup previously rejected; inspect retained receipt")
	}
	var name string
	var expected *p.MountMetadata
	for _, step := range []struct{ id, name string }{{r.RenameID, targetPath}, {r.WriteID, r.Stage}, {r.CreateID, r.Stage}} {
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
		h.tryRemoveEmptyParentLocked(ctx, r, parentPath)
		return h.removeReceipt()
	}
	if path.Dir(name) != parentPath || !strings.HasPrefix(name, parentPath+"/") {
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
	h.tryRemoveEmptyParentLocked(ctx, r, parentPath)
	return h.removeReceipt()
}
func (h *ManagedHook) removeReceipt() error {
	if err := h.state.Remove(h.desc.ReceiptName); err != nil {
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

// Retire cleanly removes a managed hook and any empty parent directory created
// by AIH during Install.
func (h *ManagedHook) Retire(ctx context.Context) error { return h.Recover(ctx) }
func (h *ManagedHook) Descriptor() HookDescriptor       { return h.desc }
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
