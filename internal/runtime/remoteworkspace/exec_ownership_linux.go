//go:build linux

package remoteworkspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
	"golang.org/x/sys/unix"
)

const execOwnerScopeFile = "native-exec-scope-v1.json"
const execOwnerPrefix = "native-exec-launch-"
const execOwnerLimit = 16
const execOwnerRecordLimit = 512 * 1024

type execOwnerScope struct {
	Version                                     int
	Workspace, Connector, RootIdentity, Journal string
}
type execOwnerRecord struct {
	Scope   execOwnerScope
	Request p.RemoteExecStartRequest
}
type diskExecOwnership struct {
	root  *os.Root
	lock  *os.File
	scope execOwnerScope
}

func execOwnerFile(id string) string { return execOwnerPrefix + id + ".json" }
func validLaunchID(id string) bool {
	u, e := uuid.Parse(id)
	return e == nil && u != uuid.Nil && u.String() == id
}
func validOwnedRequest(r p.RemoteExecStartRequest) bool {
	return validLaunchID(r.ID) && r.ApprovalID == "" && r.Executable != "" && r.Cwd != "" && len(r.Args) <= 256 &&
		len(r.ConnectorID) <= 256 && len(r.RootIdentity) <= 256 && ((r.ConnectorID == "") == (r.RootIdentity == ""))
}

// Older ownership receipts predate explicit request-level connector/root
// fields. Their enclosing scope remains authoritative; every new Record call
// below requires both fields to match exactly.
func ownedRequestScopeMatches(r p.RemoteExecStartRequest, scope execOwnerScope) bool {
	if r.ConnectorID == "" && r.RootIdentity == "" {
		return true
	}
	return r.ConnectorID == scope.Connector && r.RootIdentity == scope.RootIdentity
}
func checkPrivateOwnerFile(f *os.File) error {
	i, e := f.Stat()
	if e != nil {
		return e
	}
	var st unix.Stat_t
	if e = unix.Fstat(int(f.Fd()), &st); e != nil {
		return e
	}
	if !i.Mode().IsRegular() || i.Mode().Perm()&0077 != 0 || st.Uid != uint32(os.Geteuid()) || st.Nlink != 1 {
		return errors.New("invalid private execution ownership file")
	}
	return nil
}
func (s *diskExecOwnership) sync() error {
	d, e := s.root.Open(".")
	if e != nil {
		return e
	}
	return errors.Join(d.Sync(), d.Close())
}
func (s *diskExecOwnership) read(name string, out any) error {
	f, e := s.root.OpenFile(name, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if e != nil {
		return e
	}
	defer f.Close()
	if e = checkPrivateOwnerFile(f); e != nil {
		return e
	}
	data, e := io.ReadAll(io.LimitReader(f, execOwnerRecordLimit+1))
	if e != nil {
		return e
	}
	if len(data) > execOwnerRecordLimit || json.Unmarshal(data, out) != nil {
		return errors.New("invalid execution ownership record; preserve for operator")
	}
	return nil
}
func (s *diskExecOwnership) publish(name string, value any) error {
	b, e := json.Marshal(value)
	if e != nil || len(b) > execOwnerRecordLimit {
		return errors.New("execution ownership record exceeds limit")
	}
	f, e := s.root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY|unix.O_NOFOLLOW, 0600)
	if e != nil {
		return e
	}
	n, e := f.Write(b)
	if e == nil && n != len(b) {
		e = io.ErrShortWrite
	}
	// Partial files are deliberately retained. Never dispatch if publication
	// failed; recovery must fail closed rather than guessing the request.
	return errors.Join(e, f.Sync(), f.Close(), s.sync())
}
func openDiskExecOwnership(state, mount string, scope execOwnerScope) (*diskExecOwnership, []p.RemoteExecStartRequest, error) {
	if !filepath.IsAbs(state) || scope.Version != 1 || scope.Workspace == "" || scope.Connector == "" || scope.RootIdentity == "" || !validLaunchID(scope.Journal) {
		return nil, nil, errors.New("explicit private execution ownership scope required")
	}
	if e := journal.ValidatePrivateDirectory(state); e != nil {
		return nil, nil, e
	}
	resolved, e := filepath.EvalSymlinks(state)
	if e != nil || pathsOverlap(resolved, mount) {
		return nil, nil, errors.New("execution state and mount overlap")
	}
	root, e := os.OpenRoot(resolved)
	if e != nil {
		return nil, nil, e
	}
	d, e := root.Open(".")
	if e != nil {
		root.Close()
		return nil, nil, e
	}
	var st unix.Stat_t
	e = unix.Fstat(int(d.Fd()), &st)
	d.Close()
	if e != nil || st.Uid != uint32(os.Geteuid()) || st.Mode&0077 != 0 {
		root.Close()
		return nil, nil, errors.New("execution state directory not private")
	}
	lock, e := root.OpenFile("native-exec.lock", os.O_CREATE|os.O_RDWR|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0600)
	if e != nil {
		root.Close()
		return nil, nil, e
	}
	s := &diskExecOwnership{root: root, lock: lock, scope: scope}
	fail := func(e error) (*diskExecOwnership, []p.RemoteExecStartRequest, error) {
		return nil, nil, errors.Join(e, s.Close())
	}
	if e = checkPrivateOwnerFile(lock); e != nil {
		return fail(e)
	}
	if e = unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); e != nil {
		return fail(errors.New("another harness owns this execution state"))
	}
	// Bound directory scanning; ignore unrelated hook/state files, never
	// ignore a malformed ownership file.
	d, e = root.Open(".")
	if e != nil {
		return fail(e)
	}
	names, e := d.Readdirnames(4097)
	d.Close()
	if e != nil && !errors.Is(e, io.EOF) {
		return fail(e)
	}
	if len(names) > 4096 {
		return fail(errors.New("execution state directory entry limit"))
	}
	var requests []p.RemoteExecStartRequest
	for _, name := range names {
		if !strings.HasPrefix(name, execOwnerPrefix) {
			continue
		}
		if len(requests) >= execOwnerLimit {
			return fail(errors.New("execution ownership quota exceeded"))
		}
		var record execOwnerRecord
		if e = s.read(name, &record); e != nil {
			return fail(e)
		}
		if record.Scope != scope || !validOwnedRequest(record.Request) || !ownedRequestScopeMatches(record.Request, scope) || record.Request.AuthorityJournal != scope.Journal || name != execOwnerFile(record.Request.ID) {
			return fail(errors.New("execution ownership record scope or identity differs"))
		}
		requests = append(requests, record.Request)
	}
	var actual execOwnerScope
	e = s.read(execOwnerScopeFile, &actual)
	if errors.Is(e, os.ErrNotExist) && len(requests) == 0 {
		e = s.publish(execOwnerScopeFile, scope)
		actual = scope
	}
	if e != nil {
		return fail(e)
	}
	if actual != scope {
		return fail(errors.New("execution ownership state belongs to a different authority"))
	}
	return s, requests, nil
}
func (s *diskExecOwnership) Record(r p.RemoteExecStartRequest) error {
	r.ApprovalID = ""
	if !validOwnedRequest(r) || r.AuthorityJournal != s.scope.Journal ||
		r.ConnectorID != s.scope.Connector || r.RootIdentity != s.scope.RootIdentity {
		return errors.New("invalid owned launch authority scope")
	}
	return s.publish(execOwnerFile(r.ID), execOwnerRecord{Scope: s.scope, Request: r})
}
func (s *diskExecOwnership) Forget(id string) error {
	if !validLaunchID(id) {
		return errors.New("invalid owned launch ID")
	}
	e := s.root.Remove(execOwnerFile(id))
	if e != nil && !errors.Is(e, os.ErrNotExist) {
		return e
	}
	return s.sync()
}
func (s *diskExecOwnership) Close() error { return errors.Join(s.lock.Close(), s.root.Close()) }

// attachExecOwnership is called before exposing the host to a harness.
// Recovery is explicit and cancels only previously recorded launches.
func (h *AuthorityTerminalHost) attachExecOwnership(ctx context.Context, dir, connector, rootIdentity string, recoverJobs bool) error {
	var identity p.RemoteExecIdentity
	if err := h.callRecovering(ctx, p.OperationRemoteExecInspect, struct{}{}, &identity); err != nil {
		return fmt.Errorf("owned execution protocol required: %w", err)
	}
	if identity.ConnectorID != connector || identity.RootIdentity != rootIdentity || !validLaunchID(identity.Journal) {
		return errors.New("execution journal identity does not match mounted authority")
	}
	s, requests, e := openDiskExecOwnership(dir, h.root, execOwnerScope{Version: 1, Workspace: h.workspace, Connector: connector, RootIdentity: rootIdentity, Journal: identity.Journal})
	if e != nil {
		return e
	}
	if len(requests) > 0 && !recoverJobs {
		return errors.Join(fmt.Errorf("%d unresolved execution ownership record(s); use explicit --recover-jobs after stopping the previous harness", len(requests)), s.Close())
	}
	h.ownership = s
	h.connectorID = connector
	h.rootIdentity = rootIdentity
	h.journalIdentity = identity.Journal
	for _, r := range requests {
		h.pending[r.ID] = r
	}
	// Do not launch any new command while a former process's ownership is
	// unresolved. Each cancellation is a proof, never a Start replay.
	for _, r := range requests {
		if e = h.cancelPendingLocked(ctx, r.ID); e != nil {
			h.ownership = nil
			return errors.Join(fmt.Errorf("recover launch %s: %w", r.ID, e), s.Close())
		}
	}
	return nil
}

// Keep persistent command records out of the account projection too.
// This is a layout check, not protection from arbitrary same-UID code.
func validateExecStateOutsideAccount(state, account string) error {
	if state == "" {
		return nil
	}
	if !filepath.IsAbs(state) {
		return errors.New("absolute execution state path required")
	}
	resolved, err := filepath.EvalSymlinks(state)
	if err != nil {
		return err
	}
	if pathsOverlap(resolved, account) {
		return errors.New("execution ownership state and account projection overlap")
	}
	return journal.ValidatePrivateDirectory(resolved)
}
