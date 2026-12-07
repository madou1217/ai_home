package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	"github.com/madou1217/ai_home/core/network"
	ni "github.com/madou1217/ai_home/internal/adapters/networkidentity"
	"github.com/madou1217/ai_home/internal/runtime/autostart"
	ec "github.com/madou1217/ai_home/internal/runtime/clipboarde2eeclient"
	rt "github.com/madou1217/ai_home/internal/runtime/clipboarde2eeruntime"
	nf "github.com/madou1217/ai_home/internal/runtime/networkfabric"
)

func isClipboardResidentRun(args []string) bool {
	if len(args) < 3 || args[0] != "network" || args[1] != "clipboard-e2ee" {
		return false
	}
	positional, _, err := extractClipboardE2EEOptions(args[2:], nil)
	return err == nil && len(positional) > 0 && positional[0] == "resident-run"
}

// validClipboardResidentArgs checks positional arguments after the common
// Clipboard flags have been parsed. Path and certificate checks run at startup.
func validClipboardResidentArgs(args []string) bool {
	if len(args) == 0 {
		return false
	}
	switch args[0] {
	case "relay":
		return len(args) == 5
	case "relay-tailnet":
		return len(args) == 7
	case "sync-watch-path", "sync-console-path", "send-watch-path":
		return len(args) == 6 || len(args) == 9
	default:
		return false
	}
}

// clipboardServiceArgs renders a command that can run without an interactive
// terminal. Only options delivered to the service participate in validation.
func clipboardServiceArgs(args []string) ([]string, error) {
	positional, flags, err := extractClipboardE2EEOptions(args, nil)
	if err != nil {
		return nil, err
	}
	if len(positional) < 2 || positional[0] != "resident-run" || !validClipboardResidentArgs(positional[1:]) {
		return nil, errors.New("clipboard autostart requires resident-run <role> and its approved arguments")
	}
	operation := strings.TrimSuffix(positional[1], "-path")
	// Only watch roles accept clipboard peers. Their first operand identifies the issuer.
	if err := validateClipboardOperationFlags(operation, network.NodeID(positional[2]), flags); err != nil {
		return nil, err
	}
	if operation == "sync-console" {
		if !flags.headless {
			return nil, errors.New("clipboard console autostart requires --headless and --credential-file")
		}
		if err := validateHeadlessConsoleAuth(flags, nil); err != nil {
			return nil, err
		}
	}
	// Preserve the ordering and values of repeated options.
	return append(positional, flags.rawOptions...), nil
}

type clipboardResidentPolicy struct {
	Headless       bool
	CredentialFile string
	AutoCapture    bool
	AutoPaste      bool
	Recipients     []network.NodeID
	PollInterval   time.Duration
	MaxTextBytes   int
}

// Bind effective background permissions after CLI and environment resolution.
// Omitting a default policy preserves receipts issued for ordinary roles.
func (f clipboardE2EEFlags) residentPolicy() *clipboardResidentPolicy {
	if !f.headless && !f.bridgeEnabled() {
		return nil
	}
	p := &clipboardResidentPolicy{Headless: f.headless, AutoCapture: f.autoCapture, AutoPaste: f.autoPaste}
	if f.headless {
		// An empty path selects the environment-authorized stdout destination.
		// Keep the actual file operand: cleaning a path through a symlink can change its target.
		p.CredentialFile = f.credentialFile
	}
	if f.bridgeEnabled() {
		p.PollInterval = f.captureInterval
		if p.PollInterval == 0 {
			p.PollInterval = ec.DefaultBridgePollInterval
		}
		p.MaxTextBytes = f.captureMaxBytes
		if p.MaxTextBytes == 0 {
			p.MaxTextBytes = ec.DefaultBridgeMaxTextBytes
		}
	}
	if f.autoCapture {
		peers := slices.Clone(f.capturePeers)
		slices.Sort(peers)
		p.Recipients = slices.Compact(peers)
	}
	return p
}

// This binding includes the immutable path incarnations and local issuer
// epoch, not just the arguments. Leaf renewal for the same identity and
// root set remains allowed. It is not a DB rollback or binary attestation.
func residentFingerprint(ctx context.Context, s *ni.Store, m *nf.Manager, certs *rt.Certificates, paths *nf.ClipboardMailboxPaths, home string, args []string, flags clipboardE2EEFlags) ([32]byte, error) {
	var zero [32]byte
	spec := struct {
		Domain string
		Home   string
		Node   network.NodeID
		Args   []string
		Roots  [32]byte
		Paths  [2]network.PathVersion
		Epoch  uint64
		Policy *clipboardResidentPolicy `json:",omitempty"`
	}{Domain: "aih-clipboard-resident-approval/1", Home: home, Node: m.NodeID(), Args: args, Roots: certs.RootFingerprint(), Policy: flags.residentPolicy()}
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

func withResidentApproval(ctx context.Context, r commandRuntime, s *ni.Store, mode string, expected int64, fp [32]byte, demand autostart.ClipboardLaunchdDemand, work func() error) error {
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
		e = demand.Run(claim.Starts < wire.ResidentMaxStarts, work)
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
