//go:build linux

package remoteworkspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

const ptyOwnerPrefix = "native-pty-launch-"

type ptyOwnerRecord struct {
	Scope   execOwnerScope
	Request p.PTYOpenRequest
}
type diskPTYOwnership struct {
	store *diskExecOwnership
	scope execOwnerScope
}

func ptyOwnerFile(id string) string { return ptyOwnerPrefix + id + ".json" }
func (s *diskPTYOwnership) RecordPTY(r p.PTYOpenRequest) error {
	r.ApprovalID = ""
	if !validOwnedRequest(r.RemoteExecStartRequest) || r.ConnectorID != s.scope.Connector || r.RootIdentity != s.scope.RootIdentity ||
		r.AuthorityJournal != s.scope.Journal || r.Rows < 1 || r.Rows > 200 || r.Cols < 2 || r.Cols > 500 {
		return errors.New("invalid owned PTY launch")
	}
	return s.store.publish(ptyOwnerFile(r.ID), ptyOwnerRecord{Scope: s.scope, Request: r})
}
func (s *diskPTYOwnership) ForgetPTY(id string) error {
	if !validLaunchID(id) {
		return errors.New("invalid owned PTY identity")
	}
	if err := s.store.root.Remove(ptyOwnerFile(id)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return s.store.sync()
}
func (s *diskExecOwnership) readPTYRecords() ([]ptyOwnerRecord, error) {
	d, err := s.root.Open(".")
	if err != nil {
		return nil, err
	}
	names, err := d.Readdirnames(4097)
	d.Close()
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if len(names) > 4096 {
		return nil, errors.New("execution ownership state entry limit")
	}
	var records []ptyOwnerRecord
	for _, name := range names {
		if !strings.HasPrefix(name, ptyOwnerPrefix) {
			continue
		}
		if len(records) >= authorityPTYLimit {
			return nil, errors.New("PTY ownership quota exceeded")
		}
		var r ptyOwnerRecord
		if err = s.read(name, &r); err != nil {
			return nil, err
		}
		if r.Scope.Version != s.scope.Version || r.Scope.Workspace != s.scope.Workspace || r.Scope.Connector != s.scope.Connector || r.Scope.RootIdentity != s.scope.RootIdentity || !validLaunchID(r.Scope.Journal) || r.Request.AuthorityJournal != r.Scope.Journal || !validOwnedRequest(r.Request.RemoteExecStartRequest) || !ownedRequestScopeMatches(r.Request.RemoteExecStartRequest, r.Scope) || name != ptyOwnerFile(r.Request.ID) || r.Request.Rows < 1 || r.Request.Rows > 200 || r.Request.Cols < 2 || r.Request.Cols > 500 {
			return nil, errors.New("PTY ownership record scope or identity differs")
		}
		records = append(records, r)
	}
	return records, nil
}

// The execution owner already holds the exclusive directory lock. PTY
// receipts share that lock but bind the distinct PTY authority journal.
func attachPTYOwnership(ctx context.Context, terminals *AuthorityTerminalHost, h *AuthorityPTYHost, recoverJobs bool) error {
	store, ok := terminals.ownership.(*diskExecOwnership)
	if !ok {
		return errors.New("durable execution state required for PTY ownership")
	}
	records, err := store.readPTYRecords()
	if err != nil {
		return err
	}
	if h == nil {
		if len(records) > 0 {
			return errors.New("unresolved PTY ownership requires isolated PTY capability and explicit recovery")
		}
		return nil
	}
	if len(records) > 0 && !recoverJobs {
		return errors.New("unresolved PTY ownership; use --recover-jobs after stopping the previous harness")
	}
	var identity p.RemoteExecIdentity
	if err = h.call(ctx, p.OperationPTYInspectOwned, struct{}{}, &identity); err != nil {
		return fmt.Errorf("owned PTY protocol required: %w", err)
	}
	if identity.ConnectorID != store.scope.Connector || identity.RootIdentity != store.scope.RootIdentity || !validLaunchID(identity.Journal) {
		return errors.New("PTY journal does not match mounted authority")
	}
	scope := store.scope
	scope.Journal = identity.Journal
	owner := &diskPTYOwnership{store: store, scope: scope}
	for _, record := range records {
		if record.Scope != scope {
			return errors.New("PTY journal identity changed; preserve prior ownership")
		}
	}
	h.ownership = owner
	h.ptyJournal = identity.Journal
	h.ptyRootIdentity = identity.RootIdentity
	for _, record := range records {
		if err = h.cancelOwned(ctx, record.Request); err != nil {
			return fmt.Errorf("recover PTY %s: %w", record.Request.ID, err)
		}
		if err = owner.ForgetPTY(record.Request.ID); err != nil {
			return err
		}
	}
	return nil
}
