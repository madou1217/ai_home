package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	"github.com/madou1217/ai_home/core/network"
	ni "github.com/madou1217/ai_home/internal/adapters/networkidentity"
	rt "github.com/madou1217/ai_home/internal/runtime/clipboarde2eeruntime"
	nf "github.com/madou1217/ai_home/internal/runtime/networkfabric"
)

// This binding includes the immutable path incarnations and local issuer
// epoch, not just the arguments. Leaf renewal for the same identity and
// root set remains allowed. It is not a DB rollback or binary attestation.
func residentFingerprint(ctx context.Context, s *ni.Store, m *nf.Manager, certs *rt.Certificates, paths *nf.ClipboardMailboxPaths, home string, args []string) ([32]byte, error) {
	var zero [32]byte
	spec := struct {
		Domain string
		Home   string
		Node   network.NodeID
		Args   []string
		Roots  [32]byte
		Paths  [2]network.PathVersion
		Epoch  uint64
	}{Domain: "aih-clipboard-resident-approval/1", Home: home, Node: m.NodeID(), Args: args, Roots: certs.RootFingerprint()}
	if paths != nil {
		tr, e := s.Get(ctx, paths.Issuer())
		if e != nil {
			return zero, e
		}
		if e = paths.Check(ctx, tr.Epoch); e != nil {
			return zero, e
		}
		spec.Paths = paths.ApprovalVersions()
		spec.Epoch = tr.Epoch
	}
	raw, e := json.Marshal(spec)
	if e != nil {
		return zero, e
	}
	return sha256.Sum256(raw), nil
}

func withResidentApproval(ctx context.Context, r commandRuntime, s *ni.Store, mode string, expected int64, fp [32]byte, work func() error) error {
	switch mode {
	case "":
		return work()
	case "approve":
		a, e := s.ArmClipboardResident(ctx, fp, expected)
		if e != nil {
			return e
		}
		return json.NewEncoder(r.stdout).Encode(a)
	case "run":
		claim, e := s.BeginClipboardResident(ctx, fp)
		if e != nil {
			return e
		}
		// A panic or process death must leave the durable start outstanding.
		e = work()
		clean := ctx.Err() != nil && e == nil
		finish, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		terminal := s.FinishClipboardResident(finish, claim, clean)
		if e == nil && !clean {
			e = fmt.Errorf("%w: unexpected role exit", wire.ErrResidentApproval)
		}
		return errors.Join(e, terminal)
	default:
		return wire.ErrResidentApproval
	}
}
