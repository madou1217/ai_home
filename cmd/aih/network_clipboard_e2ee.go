package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	app "github.com/madou1217/ai_home/application/clipboarde2ee"
	ec "github.com/madou1217/ai_home/internal/runtime/clipboarde2eeclient"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	"github.com/madou1217/ai_home/core/network"
	"github.com/madou1217/ai_home/internal/adapters/clipboardmailbox"
	ni "github.com/madou1217/ai_home/internal/adapters/networkidentity"
	nt "github.com/madou1217/ai_home/internal/adapters/networktransport"
	"github.com/madou1217/ai_home/internal/runtime/autostart"
	rt "github.com/madou1217/ai_home/internal/runtime/clipboarde2eeruntime"
	nf "github.com/madou1217/ai_home/internal/runtime/networkfabric"
	ui "github.com/madou1217/ai_home/internal/transport/http/clipboardlocalui"
	"golang.org/x/term"
)

// CLI daemon selectors are local explicit inputs. The runtime repeats the
// live daemon/peer validation at dial or bind; no PATH/default socket lookup.
func validateClipboardDaemon(binary, socket string) error {
	if !filepath.IsAbs(binary) || strings.TrimSpace(binary) != binary || strings.TrimSpace(socket) != socket || binary == socket || !nt.TailscaleSocketSupported(socket) {
		return network.ErrPath
	}
	return nil
}
func clipboardOverlayConfig(binary, socket, peer string) (*nt.TailscaleConfig, error) {
	if e := validateClipboardDaemon(binary, socket); e != nil {
		return nil, e
	}
	// Tailscale's stable peer ID (or node-key map key) is NOT an AIH NodeID.
	// The adapter must match it to exactly one live peer/address.
	if peer == "" || len(peer) > 256 || strings.ContainsAny(peer, " \t\r\n\x00") {
		return nil, network.ErrPath
	}
	return &nt.TailscaleConfig{Binary: binary, Socket: socket, PeerID: peer}, nil
}

func runNetworkClipboardE2EE(ctx context.Context, args []string, r commandRuntime) (retErr error) {
	if len(args) == 0 || args[0] == "help" || isRootHelp(args[0]) {
		helpOut, helpDone := ofHelpOutput(r.stdout)
		defer helpDone()
		_, e := fmt.Fprintln(helpOut, `aih network clipboard-e2ee — explicit foreground operation (production deployment requires separate approval)
  resident-status
  capacity-status
  witness-init <absolute-independent-private-directory> <trusted-sha256>
  witness-status
  schema-fence-status (offline, independent witness)
  schema-fence-enable <trusted-current-sha256> (irreversible cold-start compatibility barrier)
  receipt-index-bind <absolute-private-directory> <revision> <trusted-current-sha256> (irreversible mandatory index binding)
  receipt-index-migrate <bound-directory> <bound-revision> <trusted-current-sha256> <verified-replica-directory> (irreversible archived receipt migration)
  history-index-rotate <absolute-private-directory> <newer-revision> <trusted-current-sha256> (verified complete archive rotation)
  history-index-enforce <absolute-private-directory> <revision> <trusted-current-sha256> (irreversible complete five-history fence)
  receipt-index-recover <running-revision> (exact prepared binding transition)
  history-rollover <trusted-current-sha256> <approved-candidate-sha256> <classification-time> <verified-replica-directory>
  history-rollover-recover <running-revision> <verified-replica-directory>
  history-rollover-capacity <trusted-current-sha256> <verified-replica-directory>
  history-rollover-preview <trusted-current-sha256> <verified-replica-directory>
  outbox-index-migrate <trusted-current-sha256> <verified-replica-directory>
  outbox-index-recover <running-revision> <verified-replica-directory>
  exchange-index-migrate <trusted-current-sha256> <verified-replica-directory>
  exchange-index-recover <running-revision> <verified-replica-directory>
  disposition-index-migrate <trusted-current-sha256> <verified-replica-directory>
  disposition-index-recover <running-revision> <verified-replica-directory>
  identity-compact-preview <trusted-current-sha256> (offline private-copy estimate only)
  identity-compact <trusted-current-sha256> <approved-preview-sha256> <verified-replica-directory>
  identity-compact-recover <running-revision> <verified-replica-directory>
  witness-recovery-inspect  (offline running witness comparison; never approves startup)
  witness-recover-admission <revision>  (offline cancel only proven pre-write admission)
  witness-recover-runtime <revision>  (offline recover only an independently witnessed runtime checkpoint)
  backup-checkpoint  (offline exact DB fingerprint; retain externally)
  metadata-export <absolute-private-directory> (historical metadata only, independent witness)
  metadata-archive-list (independently registered historical copies)
  metadata-archive-verify <absolute-private-directory> <revision>
  history-segment-authority-bind <trusted-current-sha256> <approved-single-generation-chain-sha256> <old-replica> <primary-segments> <replica-segments>
  history-segment-authority-leaf-audit <trusted-current-sha256> (selected v10 only; no new authority admission)
  history-hierarchical-stage <trusted-current-sha256> <new-primary> <new-replica> (private import material only; no root admission)
  history-hierarchical-root-prepare <checkpoint> <stage-seal> <origin-seal> <stage-primary> <stage-replica> <origin-primary> <origin-replica> <new-root-primary> <new-root-replica> (two canonical stdin records: inventory, policy; complete initial Root, NOT IMPORT)
  history-hierarchical-root-verify <checkpoint> <stage-seal> <origin-seal> <root-digest> <stage-primary> <stage-replica> <origin-primary> <origin-replica> <root-primary> <root-replica> (full original-row/index verification; never select by latest filename)
  history-hierarchical-import-source-predict <checkpoint> <stage-seal> <origin-seal> <root-digest> <op-id> <stage-primary> <stage-replica> <origin-primary> <origin-replica> <root-primary> <root-replica> <new-private-prediction-directory> (same two canonical stdin records; fixed source S1 transaction on retained private B/A only)
  history-hierarchical-origin-register <checkpoint> <stage-seal> <stage-primary> <stage-replica> <new-origin-primary> <new-origin-replica> (canonical approval JSON on stdin; components only, NOT Root admission)
  history-hierarchical-origin-verify <checkpoint> <stage-seal> <origin-seal> <stage-primary> <stage-replica> <origin-primary> <origin-replica> (same explicit approval JSON)
  history-hierarchical-stage-verify <trusted-current-sha256> <trusted-seal-sha256> <primary> <replica> (reselect current authority; never activate)
  history-segment-authority-repack-preview <trusted-current-sha256>
  history-segment-authority-repack <trusted-current-sha256> <approved-plan-sha256> <new-primary> <new-replica>
  history-segment-authority-repack-recover <running-revision>
  history-segment-authority-capacity <trusted-current-sha256>
  history-segment-authority-compact-preview <trusted-current-sha256>
  history-segment-authority-compact <trusted-current-sha256> <approved-preview-sha256>
  history-segment-authority-compact-recover <running-revision>
  history-segment-authority-append <trusted-current-sha256>
  history-segment-authority-recover <running-revision>
  history-segment-chain-preview <primary-segments> <replica-segments> <revision> [<revision> ...]
  history-segment-chain-verify <primary-segments> <replica-segments> <approved-chain-sha256> <revision> [<revision> ...]
  history-segment-lookup <absolute-private-directory> <revision> <kind> <node-id> <id-or-cursor> [<kind> <node-id> <id-or-cursor> ...]
  metadata-archive-lookup <absolute-private-directory> <revision> <disposition|exchange|confirmed|receipt|outbox> <node-id> <id-or-cursor>
  metadata-receipt-compare <absolute-private-directory> <revision> <sender-node-id> <message-id>
  history-segment-stage <source-directory> <destination-directory> <revision>
  history-segment-verify <absolute-private-directory> <revision>
  history-segment-index-audit <primary-segments> <replica-segments> <revision> (disposable seven-lane audit; not authority admission)
  metadata-archive-replicate <source-directory> <destination-directory> <revision>
  backup-verify <trusted-sha256>  (exact image match, not startup approval)
  capacity-prune-expired
  disposition-archive-status  (offline, independent witness required)
  disposition-archive         (offline, at most 256 old approvals)
  exchange-archive-status     (offline, independent witness required)
  exchange-archive            (offline, at most 256 unreferenced history IDs)
  confirmed-archive-status    (offline, shared Exchange history quota)
  confirmed-archive           (offline, at most 256 unreferenced confirmed IDs)
  receipt-archive-status      (offline, independent witness required)
  receipt-archive             (offline, at most 256 already-pruned receipts)
  outbox-archive-status       (offline, independent witness required)
  outbox-archive              (offline, at most 256 terminal receipts)
  outbox-list <issuer-node-id> [<before-local-sequence>] (offline local operator: any explicitly selected retained issuer)
  resident-disarm <revision>
  resident-approve <revision> <relay|relay-tailnet|sync-watch-path|sync-console-path|send-watch-path> <role-arguments...>
  resident-run <relay|relay-tailnet|sync-watch-path|sync-console-path|send-watch-path> <role-arguments...>
  csr <private-ip>
  csr-tailnet <local-tailnet-ip> <absolute-tailscale> <socket>
  relay-tailnet <https-ip:port> <token-ip:port> <absolute-ca.pem> <absolute-leaf.pem> <absolute-tailscale> <socket>
  mailbox-path-add <path-id> <issuer-node-id> <literal-ip:port> <tcp|tailscale>
  console-path <issuer-node-id> <https-path-id> <token-path-id> <absolute-ca.pem> <absolute-leaf.pem> [<absolute-tailscale> <socket> <peer-id>]
  enqueue-text-path <issuer-node-id> <https-path-id> <token-path-id> <absolute-ca.pem> <absolute-leaf.pem> <recipient-node-id> [<absolute-tailscale> <socket> <peer-id>]
  send-once-path <issuer-node-id> <https-path-id> <token-path-id> <absolute-ca.pem> <absolute-leaf.pem> [<absolute-tailscale> <socket> <peer-id>]
  send-watch-path <issuer-node-id> <https-path-id> <token-path-id> <absolute-ca.pem> <absolute-leaf.pem> [<absolute-tailscale> <socket> <peer-id>]
  sync-console-path <issuer-node-id> <https-path-id> <token-path-id> <absolute-ca.pem> <absolute-leaf.pem> [<absolute-tailscale> <socket> <peer-id>]
  sync-watch-path <issuer-node-id> <https-path-id> <token-path-id> <absolute-ca.pem> <absolute-leaf.pem> [<absolute-tailscale> <socket> <peer-id>]
  pull-once-path <issuer-node-id> <https-path-id> <token-path-id> <absolute-ca.pem> <absolute-leaf.pem> [<absolute-tailscale> <socket> <peer-id>]
  relay <https-ip:port> <token-ip:port> <absolute-ca.pem> <absolute-leaf.pem>
  console <issuer-node-id> <https-ip:port> <token-ip:port> <absolute-ca.pem> <absolute-leaf.pem>
  enqueue-text <issuer-node-id> <https-ip:port> <token-ip:port> <absolute-ca.pem> <absolute-leaf.pem> <recipient-node-id> (UTF-8 stdin, 1h expiry)
  send-once <issuer-node-id> <https-ip:port> <token-ip:port> <absolute-ca.pem> <absolute-leaf.pem>
  send-watch <issuer-node-id> <https-ip:port> <token-ip:port> <absolute-ca.pem> <absolute-leaf.pem>
  key-listen <peer-node-id> <private-ip:port> <stage|confirm|commit> <generation|exchange-id>
  key-dial   <peer-node-id> <private-ip:port> <stage|confirm|commit> <generation|exchange-id>
  key-path-add <path-id> <peer-node-id> <literal-ip:port> <tcp|tailscale>
  key-dial-path <peer-node-id> <path-id> <stage|confirm|commit> <generation|exchange-id> [<absolute-tailscale> <socket> <peer-id>]
  key-listen-tailnet <peer-node-id> <tailnet-ip:port> <stage|confirm|commit> <generation|exchange-id> <absolute-tailscale> <socket>
Registered paths do not grant trust. Tailnet paths require explicit daemon and live peer ID.
Tailnet listeners require a native local IP bind. Foreground roles do not mount management routes.
No Serve/Funnel or system route changes; no automatic fallback.
Use a separate installation identity for the opaque relay. Pair and verify NodeIDs first.
Certificates must be issued by an explicit external CA for the existing Ed25519 identity.
Replace leaf PEM atomically to renew; restart to change CA roots. No private key export.
The console requires an interactive local terminal unless --headless is explicitly supplied with --credential-file <abs-path> (or AIH_CLIPBOARD_HEADLESS_TOKEN). Do not forward its loopback port.
Stop any other Fabric owner before use. sync-watch-path owns both durable send and pull; stop it before offline administration.
Opt-in OS clipboard bridge flags (for sync-watch-path, sync-console-path, send-watch, console):
  --auto-capture --capture-peer <node-id> [--capture-interval 750ms] [--capture-max-bytes 262144]
  --auto-paste
  --headless [--credential-file <abs-path>]
Resident roles emit local certificate status; a changed CA can be reloaded via SIGHUP or explicit reload.`)
		return e
	}
	var demand autostart.ClipboardLaunchdDemand
	var err error
	if args[0] == "resident-run" {
		demand, err = autostart.PrepareClipboardLaunchdRun()
		if err != nil {
			return err
		}
	}
	args, cliOpts, err := extractClipboardE2EEOptions(args, r.lookupEnv)
	if err != nil {
		return err
	}
	if len(args) == 0 {
		return errInvalidCommand
	}
	switch args[0] {
	case "identity-compact-preview", "identity-compact", "identity-compact-recover", "disposition-index-migrate", "disposition-index-recover", "exchange-index-migrate", "exchange-index-recover", "outbox-index-migrate", "outbox-index-recover", "history-rollover-capacity", "history-rollover-preview", "history-rollover", "history-rollover-recover":
		return runIdentityCompactPreview(ctx, args, r)
	case "schema-fence-status", "schema-fence-enable", "receipt-index-bind", "receipt-index-recover", "history-index-enforce", "history-index-rotate", "receipt-index-migrate":
		return runIdentitySchemaFence(ctx, args, r)
	case "disposition-archive-status", "disposition-archive", "exchange-archive-status", "exchange-archive", "confirmed-archive-status", "confirmed-archive", "receipt-archive-status", "receipt-archive", "outbox-archive-status", "outbox-archive":
		return runClipboardMetadataArchive(ctx, args, r)
	case "history-hierarchical-import-source-predict":
		return runHistoryHierarchicalImportSource(ctx, args, r)
	case "history-hierarchical-root-prepare", "history-hierarchical-root-verify":
		return runHistoryHierarchicalRoot(ctx, args, r)
	case "history-hierarchical-origin-register", "history-hierarchical-origin-verify":
		return runHistoryHierarchicalOrigin(ctx, args, r)
	case "history-hierarchical-stage", "history-hierarchical-stage-verify":
		return runHistoryHierarchicalStage(ctx, args, r)
	case "history-segment-authority-leaf-audit":
		return runHistorySegmentLeafAudit(ctx, args, r)
	case "history-segment-authority-repack-preview", "history-segment-authority-capacity", "history-segment-authority-compact-preview", "history-segment-authority-compact", "history-segment-authority-compact-recover":
		return runHistorySegmentMaintenance(ctx, args, r)
	case "history-segment-authority-bind", "history-segment-authority-recover", "history-segment-authority-append", "history-segment-authority-repack", "history-segment-authority-repack-recover":
		return runHistorySegmentAuthority(ctx, args, r)
	case "history-segment-chain-preview", "history-segment-chain-verify":
		return runHistorySegmentChain(ctx, args, r)
	case "metadata-archive-lookup", "metadata-receipt-compare", "history-segment-lookup":
		return runClipboardMetadataLookup(ctx, args, r)
	case "metadata-export", "metadata-archive-list", "metadata-archive-verify", "metadata-archive-replicate", "history-segment-stage", "history-segment-verify", "history-segment-index-audit":
		return runClipboardExternalArchive(ctx, args, r)
	case "witness-init", "witness-status", "witness-recovery-inspect", "witness-recover-admission", "witness-recover-runtime":
		return runClipboardWitness(ctx, args, r)
	}
	if args[0] == "backup-checkpoint" || args[0] == "backup-verify" {
		return runClipboardBackupCheckpoint(ctx, args, r)
	}
	// Offline-only local maintenance. The same store lease fences a running
	// owner; no operation deletes history or modifies trust. Offline operator
	// may explicitly inspect any retained issuer; online console is pinned.
	if args[0] == "capacity-status" || args[0] == "capacity-prune-expired" || args[0] == "outbox-list" {
		if args[0] == "outbox-list" {
			if len(args) < 2 || len(args) > 3 || !network.ValidNodeID(network.NodeID(args[1])) {
				return errInvalidCommand
			}
		} else if len(args) != 1 {
			return errInvalidCommand
		}
		home, e := resolveAIHomeDir(r)
		if e != nil {
			return e
		}
		store, e := openNetworkStore(ctx, filepath.Join(home, "network-fabric"), r)
		if e != nil {
			return e
		}
		defer func() {
			if e := store.Close(); e != nil {
				retErr = errors.Join(retErr, e)
			}
		}()
		var result any
		switch args[0] {
		case "capacity-status":
			result, e = store.ClipboardCapacity(ctx)
		case "capacity-prune-expired":
			result, e = store.PruneClipboardExpired(ctx)
		case "outbox-list":
			before := ""
			if len(args) == 3 {
				before = args[2]
			}
			result, e = store.ListClipboardOutbox(ctx, network.NodeID(args[1]), before)
		}
		if e != nil {
			return e
		}
		return json.NewEncoder(r.stdout).Encode(result)
	}
	// Only these explicit local operations can arm or consume managed starts.
	mode := ""
	var expectedRevision int64
	if args[0] == "resident-status" || args[0] == "resident-disarm" {
		if args[0] == "resident-status" && len(args) != 1 || args[0] == "resident-disarm" && len(args) != 2 {
			return errInvalidCommand
		}
		if args[0] == "resident-disarm" {
			v, e := strconv.ParseInt(args[1], 10, 64)
			if e != nil || v <= 0 || strconv.FormatInt(v, 10) != args[1] {
				return errInvalidCommand
			}
			expectedRevision = v
		}
		home, e := resolveAIHomeDir(r)
		if e != nil {
			return e
		}
		store, e := openNetworkStore(ctx, filepath.Join(home, "network-fabric"), r)
		if e != nil {
			return e
		}
		defer func() {
			if e := store.Close(); e != nil {
				retErr = errors.Join(retErr, e)
			}
		}()
		if args[0] == "resident-disarm" {
			v, e := store.DisarmClipboardResident(ctx, expectedRevision)
			if e != nil {
				return e
			}
			return json.NewEncoder(r.stdout).Encode(v)
		}
		v, e := store.ClipboardResidentStatus(ctx)
		if e != nil {
			return e
		}
		return json.NewEncoder(r.stdout).Encode(v)
	}
	if args[0] == "resident-approve" || args[0] == "resident-run" {
		if args[0] == "resident-approve" {
			if len(args) < 3 {
				return errInvalidCommand
			}
			v, e := strconv.ParseInt(args[1], 10, 64)
			if e != nil || v < 0 || strconv.FormatInt(v, 10) != args[1] {
				return errInvalidCommand
			}
			expectedRevision = v
			mode = "approve"
			args = args[2:]
		} else {
			if len(args) < 2 {
				return errInvalidCommand
			}
			mode = "run"
			args = args[1:]
		}
		if !validClipboardResidentArgs(args) {
			return errInvalidCommand
		}
	}
	var ip netip.Addr
	var https, token netip.AddrPort
	var issuer, recipient network.NodeID
	var ca, leaf, phase, param string
	var generation uint64
	var pathID, httpsPathID, tokenPathID network.PathID
	var registered bool
	operation := args[0]
	var pathTransport string
	var overlay *nt.TailscaleConfig
	var localBinary, localSocket string
	switch args[0] {
	case "csr":
		if len(args) != 2 {
			return errInvalidCommand
		}
		ip, err = netip.ParseAddr(args[1])
		if err != nil || !ip.IsValid() || ip.Zone() != "" || ip.Is4In6() || !ip.IsLoopback() && !ip.IsPrivate() {
			return rt.ErrEndpoint
		}
	case "csr-tailnet":
		if len(args) != 4 {
			return errInvalidCommand
		}
		ip, err = netip.ParseAddr(args[1])
		if err != nil || !nt.IsTailscaleIP(ip) {
			return rt.ErrEndpoint
		}
		localBinary, localSocket = args[2], args[3]
		if e := validateClipboardDaemon(localBinary, localSocket); e != nil {
			return e
		}
	case "relay-tailnet":
		if len(args) != 7 {
			return errInvalidCommand
		}
		https, err = netip.ParseAddrPort(args[1])
		if err != nil || https.Port() == 0 || !nt.IsTailscaleIP(https.Addr()) {
			return rt.ErrEndpoint
		}
		token, err = netip.ParseAddrPort(args[2])
		if err != nil || token.Port() == 0 || https == token || https.Addr() != token.Addr() {
			return rt.ErrEndpoint
		}
		ca, leaf = args[3], args[4]
		if !filepath.IsAbs(ca) || !filepath.IsAbs(leaf) {
			return rt.ErrCertificate
		}
		ip = https.Addr()
		localBinary, localSocket = args[5], args[6]
		if e := validateClipboardDaemon(localBinary, localSocket); e != nil {
			return e
		}
		operation = "relay"
	case "console-path", "enqueue-text-path", "send-once-path", "send-watch-path", "pull-once-path", "sync-watch-path", "sync-console-path":
		registered = true
		operation = strings.TrimSuffix(args[0], "-path")
		size := 6
		if operation == "enqueue-text" {
			size = 7
		}
		if len(args) != size && len(args) != size+3 {
			return errInvalidCommand
		}
		issuer = network.NodeID(args[1])
		if !network.ValidNodeID(issuer) {
			return network.ErrIdentity
		}
		httpsPathID, tokenPathID = network.PathID(args[2]), network.PathID(args[3])
		if !network.ValidServiceID(network.ServiceID(httpsPathID)) || !network.ValidServiceID(network.ServiceID(tokenPathID)) || httpsPathID == tokenPathID {
			return network.ErrPath
		}
		ca, leaf = args[4], args[5]
		if !filepath.IsAbs(ca) || !filepath.IsAbs(leaf) {
			return rt.ErrCertificate
		}
		if operation == "enqueue-text" {
			recipient = network.NodeID(args[6])
			if !network.ValidNodeID(recipient) || recipient == issuer {
				return network.ErrIdentity
			}
		}
		if operation == "console" || (operation == "sync-console" && mode != "approve") {
			if cliOpts.headless {
				if err := validateHeadlessConsoleAuth(cliOpts, r.lookupEnv); err != nil {
					return err
				}
			} else if r.stdin != os.Stdin || !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stderr.Fd())) {
				return errors.New("clipboard console requires an interactive terminal (pass --headless with --credential-file or AIH_CLIPBOARD_HEADLESS_TOKEN for non-interactive use)")
			}
		}
		if len(args) == size+3 {
			overlay, err = clipboardOverlayConfig(args[size], args[size+1], args[size+2])
			if err != nil {
				return err
			}
		}
	case "relay", "console", "enqueue-text", "send-once", "send-watch":
		offset := 1
		if args[0] != "relay" {
			size := 6
			if args[0] == "enqueue-text" {
				size = 7
			}
			if len(args) != size {
				return errInvalidCommand
			}
			issuer = network.NodeID(args[1])
			if !network.ValidNodeID(issuer) {
				return network.ErrIdentity
			}
			if args[0] == "enqueue-text" {
				recipient = network.NodeID(args[6])
				if !network.ValidNodeID(recipient) || recipient == issuer {
					return network.ErrIdentity
				}
			}
			if args[0] == "console" {
				if cliOpts.headless {
					if err := validateHeadlessConsoleAuth(cliOpts, r.lookupEnv); err != nil {
						return err
					}
				} else if r.stdin != os.Stdin || !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stderr.Fd())) {
					return errors.New("clipboard console requires an interactive terminal (pass --headless with --credential-file or AIH_CLIPBOARD_HEADLESS_TOKEN for non-interactive use)")
				}
			}
			offset = 2
		} else if len(args) != 5 {
			return errInvalidCommand
		}
		https, err = rt.Endpoint(args[offset])
		if err != nil {
			return err
		}
		token, err = rt.Endpoint(args[offset+1])
		if err != nil {
			return err
		}
		if https.Addr() != token.Addr() || https == token {
			return rt.ErrEndpoint
		}
		ca, leaf = args[offset+2], args[offset+3]
		if !filepath.IsAbs(ca) || !filepath.IsAbs(leaf) {
			return rt.ErrCertificate
		}
		ip = https.Addr()
	case "key-path-add", "mailbox-path-add":
		if len(args) != 5 {
			return errInvalidCommand
		}
		pathID = network.PathID(args[1])
		issuer = network.NodeID(args[2])
		if !network.ValidServiceID(network.ServiceID(pathID)) || !network.ValidNodeID(issuer) {
			return network.ErrPath
		}
		token, err = netip.ParseAddrPort(args[3])
		if err != nil || token.Port() == 0 {
			return network.ErrPath
		}
		pathTransport = args[4]
		if pathTransport != "tcp" && pathTransport != "tailscale" {
			return network.ErrPathMode
		}
	case "key-listen", "key-dial", "key-dial-path", "key-listen-tailnet":
		switch args[0] {
		case "key-dial-path":
			if len(args) != 5 && len(args) != 8 {
				return errInvalidCommand
			}
			pathID = network.PathID(args[2])
			if !network.ValidServiceID(network.ServiceID(pathID)) {
				return network.ErrPath
			}
			if len(args) == 8 {
				overlay, err = clipboardOverlayConfig(args[5], args[6], args[7])
				if err != nil {
					return err
				}
			}
		case "key-listen-tailnet":
			if len(args) != 7 {
				return errInvalidCommand
			}
			token, err = netip.ParseAddrPort(args[2])
			if err != nil || token.Port() == 0 || !nt.IsTailscaleIP(token.Addr()) {
				return network.ErrPath
			}
			localBinary, localSocket = args[5], args[6]
			if e := validateClipboardDaemon(localBinary, localSocket); e != nil {
				return e
			}
		default:
			if len(args) != 5 {
				return errInvalidCommand
			}
			token, err = rt.Endpoint(args[2])
			if err != nil {
				return err
			}
		}
		issuer = network.NodeID(args[1])
		if !network.ValidNodeID(issuer) {
			return network.ErrIdentity
		}
		phase, param = args[3], args[4]
		switch phase {
		case "stage":
			generation, err = strconv.ParseUint(param, 10, 62)
			if err != nil || strconv.FormatUint(generation, 10) != param {
				return errInvalidCommand
			}
		case "confirm", "commit":
			d, e := hex.DecodeString(param)
			if e != nil || len(d) != 16 || hex.EncodeToString(d) != param || param == "00000000000000000000000000000000" {
				return errInvalidCommand
			}
		default:
			return errInvalidCommand
		}
	default:
		return errInvalidCommand
	}
	if err := validateClipboardOperationFlags(operation, issuer, cliOpts); err != nil {
		return err
	}
	home, err := resolveAIHomeDir(r)
	if err != nil {
		return err
	}
	s, err := openNetworkStore(ctx, filepath.Join(home, "network-fabric"), r)
	if err != nil {
		return err
	}
	m, err := nf.New(ctx, s)
	if err != nil {
		return errors.Join(err, s.AbortOpen())
	}
	runtimeMode, _ := r.lookupEnv("AIH_NETWORK_RUNTIME_WITNESS")
	relayStartup := runtimeMode == "1" && operation == "relay"
	if !relayStartup {
		if err = s.ActivateRuntimeWitness(ctx); err != nil {
			return errors.Join(err, m.Close(), s.AbortOpen())
		}
	}

	defer func() {
		if e := m.Close(); e != nil {
			retErr = errors.Join(retErr, e)
			return
		}
		if relayStartup {
			retErr = errors.Join(retErr, s.AbortOpen())
		} else {
			retErr = errors.Join(retErr, s.Close())
		}
	}()
	switch args[0] {
	case "csr", "csr-tailnet":
		var b []byte
		var e error
		if args[0] == "csr-tailnet" {
			b, e = rt.TailnetCSR(ctx, s, m.NodeID(), ip, localBinary, localSocket)
		} else {
			b, e = rt.CSR(ctx, s, m.NodeID(), ip)
		}
		if e != nil {
			return e
		}
		_, e = r.stdout.Write(b)
		return e
	case "key-path-add", "mailbox-path-add":
		candidate := rt.KeyPathCandidate
		if args[0] == "mailbox-path-add" {
			candidate = rt.MailboxPathCandidate
		}
		c, e := candidate(m.NodeID(), issuer, pathID, token.String(), pathTransport)
		if e != nil {
			return e
		}
		reg, e := nf.OpenRegistry(ctx, m.NodeID(), s)
		if e != nil {
			return e
		}
		if e = reg.RegisterContext(ctx, c); e != nil {
			return e
		}
		return json.NewEncoder(r.stdout).Encode(c)
	case "key-dial-path":
		reg, e := nf.OpenRegistry(ctx, m.NodeID(), s)
		if e != nil {
			return e
		}
		dial, e := rt.NewKeyPathDial(m, reg, issuer, pathID, overlay)
		if e != nil {
			return e
		}
		return runClipboardKeyPhase(ctx, r, s, m, issuer, netip.AddrPort{}, false, phase, param, generation, dial)
	case "key-listen-tailnet":
		if e := nt.ValidateLocalTailscaleIP(ctx, localBinary, localSocket, token.Addr()); e != nil {
			return e
		}
		return runClipboardKeyPhase(ctx, r, s, m, issuer, token, true, phase, param, generation, nil)
	case "key-listen", "key-dial":
		return runClipboardKeyPhase(ctx, r, s, m, issuer, token, args[0] == "key-listen", phase, param, generation, nil)
	}
	var paths *nf.ClipboardMailboxPaths
	var certs *rt.Certificates
	if registered {
		reg, e := nf.OpenRegistry(ctx, m.NodeID(), s)
		if e != nil {
			return e
		}
		paths, e = rt.NewMailboxPaths(m, reg, issuer, httpsPathID, tokenPathID, overlay)
		if e != nil {
			return e
		}
		certs, err = rt.OpenMailboxPathCertificates(ctx, s, m, paths, ca, leaf)
	} else if args[0] == "relay-tailnet" {
		certs, err = rt.OpenTailnetRelayCertificates(ctx, s, m.NodeID(), ca, leaf, ip, localBinary, localSocket)
	} else {
		certs, err = rt.OpenCertificates(ctx, s, m.NodeID(), ca, leaf, ip, operation == "relay")
	}
	if err != nil {
		return err
	}
	defer certs.Close()
	var fp [32]byte
	if mode != "" {
		fp, err = residentFingerprint(ctx, s, m, certs, paths, home, args, cliOpts)
		if err != nil {
			return err
		}
	}
	runRole := func(work func() error) error {
		return withResidentApproval(ctx, r, s, mode, expectedRevision, fp, demand, work)
	}
	if operation == "relay" {
		db, e := s.ClipboardMailboxDB(ctx)
		if e != nil {
			return e
		}
		mb, e := clipboardmailbox.NewWithTransactions(ctx, db, m.NodeID())
		if e != nil {
			return e
		}
		if relayStartup {
			if e = s.ActivateRuntimeWitness(ctx); e != nil {
				return e
			}
			relayStartup = false
		}
		return runRole(func() error {
			var relay *rt.Relay
			if args[0] == "relay-tailnet" {
				relay, e = rt.OpenTailnetRelay(ctx, m, mb, certs, https, token, localBinary, localSocket)
			} else {
				relay, e = rt.OpenRelay(ctx, m, mb, certs, https, token)
			}
			if e != nil {
				return e
			}
			_, _ = fmt.Fprintf(r.stdout, "clipboard E2EE relay ready: HTTPS %s; token %s; node %s\n", https, token, m.NodeID())
			e = runClipboardResident(ctx, r.stderr, certs, "relay", relay.Wait)
			// Shutdown must join before clearing keys/closing store; the listener
			// and operation deadlines bound normal shutdown. No premature release.
			closeErr := relay.Close(context.Background())
			return errors.Join(e, closeErr)
		})
	}
	var client *ec.Client
	if registered {
		client, err = rt.NewRegisteredDeviceClient(ctx, m, paths, certs)
	} else {
		client, err = rt.NewDeviceClient(ctx, m, s, issuer, https, token, certs)
	}
	if err != nil {
		return err
	}
	if operation == "sync-console" {
		return runRole(func() error {
			lineOut := &lockedLineWriter{w: r.stderr}
			var bridgeOpts *rt.BridgeOptions
			if cliOpts.bridgeEnabled() {
				bridgeOpts, err = buildClipboardBridgeOptions(cliOpts, m.NodeID(), issuer, emitClipboardBridgeEvents(lineOut, "sync-console"))
				if err != nil {
					return err
				}
			}
			var cleanupCreds func()
			defer func() {
				if cleanupCreds != nil {
					cleanupCreds()
				}
			}()
			return runClipboardResident(ctx, lineOut, certs, "sync-console", func(life context.Context) error {
				return rt.RunDeviceConsoleWatchWithBridge(life, m, s, client, func(access ui.Access) error {
					if cliOpts.headless {
						cleanup, e := deliverHeadlessConsoleAccess(cliOpts, r, lineOut, access)
						cleanupCreds = cleanup
						return e
					}
					_, e := fmt.Fprintf(os.Stderr, "Local E2EE console: %s\nSession credential: %s\nKeep this terminal private. Ctrl+C stops synchronization and console.\n", access.Origin, access.Secret)
					return e
				}, bridgeOpts)
			})
		})
	}
	if operation == "sync-watch" {
		return runRole(func() error {
			lineOut := &lockedLineWriter{w: r.stderr}
			var bridgeOpts *rt.BridgeOptions
			if cliOpts.bridgeEnabled() {
				bridgeOpts, err = buildClipboardBridgeOptions(cliOpts, m.NodeID(), issuer, emitClipboardBridgeEvents(lineOut, "sync-watch"))
				if err != nil {
					return err
				}
			}
			return runClipboardResident(ctx, lineOut, certs, "sync-watch", func(life context.Context) error {
				return rt.RunDeviceWatchWithBridge(life, m, s, client, bridgeOpts)
			})
		})
	}
	if operation == "pull-once" {
		codec, e := app.New(m.NodeID(), s)
		if e != nil {
			return e
		}
		recv, e := app.NewReceiver(client, s, codec)
		if e != nil {
			return e
		}
		result, e := recv.PullOnce(ctx)
		if e != nil {
			return e
		}
		return json.NewEncoder(r.stdout).Encode(result)
	}
	if operation != "console" {
		sender, e := ec.NewSender(client, s)
		if e != nil {
			return e
		}
		switch operation {
		case "enqueue-text":
			if recipient == m.NodeID() {
				return network.ErrIdentity
			}
			p, e := io.ReadAll(io.LimitReader(r.stdin, wire.MaxPlaintext+1))
			defer clear(p)
			if e != nil {
				return e
			}
			if len(p) == 0 || len(p) > wire.MaxPlaintext || !utf8.Valid(p) {
				return wire.ErrEnvelope
			}
			codec, e := app.New(m.NodeID(), s)
			if e != nil {
				return e
			}
			envelope, e := codec.Seal(ctx, recipient, p, time.Hour)
			if e != nil {
				return e
			}
			st, e := sender.Enqueue(ctx, envelope)
			if e != nil {
				return e
			}
			return json.NewEncoder(r.stdout).Encode(st)
		case "send-once":
			st, e := sender.SendOnce(ctx)
			if e != nil {
				return e
			}
			if e = json.NewEncoder(r.stdout).Encode(st); e != nil {
				return e
			}
			if st.State == wire.OutboxBlocked {
				return wire.ErrOutboxBlocked
			}
			return nil
		case "send-watch":
			e = runRole(func() error {
				lineOut := &lockedLineWriter{w: r.stderr}
				if !cliOpts.autoCapture {
					return runClipboardResident(ctx, lineOut, certs, "send-watch", sender.Run)
				}
				codec, codecErr := app.New(m.NodeID(), s)
				if codecErr != nil {
					return codecErr
				}
				bridgeOpts, bErr := buildClipboardBridgeOptions(cliOpts, m.NodeID(), issuer, emitClipboardBridgeEvents(lineOut, "send-watch"))
				if bErr != nil {
					return bErr
				}
				bridge, bErr := ec.NewOSBridge(ec.BridgeConfig{
					Sender:       sender,
					Codec:        codec,
					Recipients:   bridgeOpts.Recipients,
					AutoCapture:  true,
					PollInterval: bridgeOpts.PollInterval,
					MaxTextBytes: bridgeOpts.MaxTextBytes,
					OnEvent:      bridgeOpts.OnEvent,
				})
				if bErr != nil {
					return bErr
				}
				return runClipboardResident(ctx, lineOut, certs, "send-watch", func(life context.Context) error {
					return runJoinedWorkers(life, sender.Run, bridge.Run)
				})
			})
			return e
		}
	}
	lineOut := &lockedLineWriter{w: r.stderr}
	var standaloneBridge *ec.OSBridge
	if cliOpts.bridgeEnabled() {
		codec, codecErr := app.New(m.NodeID(), s)
		if codecErr != nil {
			return codecErr
		}
		var recv *app.Receiver
		if cliOpts.autoPaste {
			recv, err = app.NewReceiver(client, s, codec)
			if err != nil {
				return err
			}
		}
		var sender *ec.Sender
		if cliOpts.autoCapture {
			sender, err = ec.NewSender(client, s)
			if err != nil {
				return err
			}
		}
		bridgeOpts, bErr := buildClipboardBridgeOptions(cliOpts, m.NodeID(), issuer, emitClipboardBridgeEvents(lineOut, "console"))
		if bErr != nil {
			return bErr
		}
		standaloneBridge, err = ec.NewOSBridge(ec.BridgeConfig{
			Sender:       sender,
			Codec:        codec,
			Receiver:     recv,
			Recipients:   bridgeOpts.Recipients,
			AutoCapture:  bridgeOpts.AutoCapture,
			AutoPaste:    bridgeOpts.AutoPaste,
			PollInterval: bridgeOpts.PollInterval,
			MaxTextBytes: bridgeOpts.MaxTextBytes,
			OnEvent:      bridgeOpts.OnEvent,
		})
		if err != nil {
			return err
		}
	}
	c, access, e := rt.OpenDeviceConsole(ctx, m, s, client)
	if e != nil {
		return e
	}
	var cleanupCreds func()
	defer func() {
		if cleanupCreds != nil {
			cleanupCreds()
		}
	}()
	if cliOpts.headless {
		cleanupCreds, e = deliverHeadlessConsoleAccess(cliOpts, r, lineOut, access)
	} else {
		_, e = fmt.Fprintf(os.Stderr, "Local E2EE console: %s\nSession credential: %s\nKeep this terminal private. Ctrl+C stops the console.\n", access.Origin, access.Secret)
	}
	access.Secret = ""
	if e == nil {
		if standaloneBridge != nil {
			e = runJoinedWorkers(ctx, c.Wait, standaloneBridge.Run)
		} else {
			e = c.Wait(ctx)
		}
	}
	closeErr := c.Close(context.Background())
	if ctx.Err() != nil && errors.Is(e, ctx.Err()) {
		e = nil
	}
	return errors.Join(e, closeErr)
}

func runClipboardKeyPhase(parent context.Context, r commandRuntime, s *ni.Store, m *nf.Manager, peer network.NodeID, endpoint netip.AddrPort, listen bool, phase, id string, generation uint64, pathDial func(context.Context) (*nf.Channel, error)) error {
	if peer == m.NodeID() {
		return network.ErrIdentity
	}
	trust, err := s.Get(parent, peer)
	if err != nil {
		return err
	}
	if trust.State != network.Trusted || !trust.AllowedServices[network.ClipboardSyncKeyService] {
		return network.ErrTrust
	}
	if phase == "stage" {
		g, e := s.ClipboardPeerKeyGeneration(parent, peer, trust.Epoch)
		if e != nil {
			return e
		}
		if g != generation {
			return network.ErrEpoch
		}
	} else if phase == "confirm" {
		k, e := s.GetStagedClipboardPeerKey(parent, peer, trust.Epoch)
		defer clear(k.Secret[:])
		if e != nil {
			return e
		}
		if k.ExchangeID != id {
			return network.ErrEpoch
		}
	}
	ctx, cancel := context.WithTimeout(parent, 90*time.Second)
	defer cancel()
	var ch *nf.Channel
	if listen {
		l, e := (&net.ListenConfig{}).Listen(ctx, "tcp", endpoint.String())
		if e != nil {
			return e
		}
		defer l.Close()
		stop := context.AfterFunc(ctx, func() { l.Close() })
		defer stop()
		_, _ = fmt.Fprintf(r.stdout, "clipboard key %s listening on %s\n", phase, endpoint)
		raw, e := l.Accept()
		if e != nil {
			return e
		}
		ch, e = m.Accept(ctx, raw, network.ClipboardSyncKeyService)
		if e != nil {
			return e
		}
	} else if pathDial != nil {
		ch, err = pathDial(ctx)
		if err != nil {
			return err
		}
	} else {
		raw, e := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp", endpoint.String())
		if e != nil {
			return e
		}
		ch, e = m.Dial(ctx, raw, peer, network.ClipboardSyncKeyService)
		if e != nil {
			return e
		}
	}
	defer ch.Close()
	if ch.Peer() != peer || ch.Epoch() != trust.Epoch {
		return network.ErrEpoch
	}
	switch phase {
	case "stage":
		p, e := ch.NegotiateClipboardKeyProposal(ctx, generation)
		defer clear(p.Secret[:])
		if e != nil {
			return e
		}
		k := p.Stage()
		defer clear(k.Secret[:])
		if e = s.StageClipboardPeerKey(ctx, k); e != nil {
			return e
		}
		return json.NewEncoder(r.stdout).Encode(map[string]any{"state": "staged", "exchangeId": k.ExchangeID, "generation": k.LocalGeneration})
	case "confirm":
		if e := ch.ConfirmClipboardKeyStage(ctx); e != nil {
			return e
		}
	case "commit":
		if e := ch.CommitClipboardKeyStage(ctx, id); e != nil {
			return e
		}
	}
	return json.NewEncoder(r.stdout).Encode(map[string]any{"state": phase + "-complete", "exchangeId": id})
}

type clipboardE2EEFlags struct {
	rawOptions      []string
	headless        bool
	credentialFile  string
	autoCapture     bool
	autoPaste       bool
	capturePeers    []network.NodeID
	captureInterval time.Duration
	captureMaxBytes int
}

func validateClipboardOperationFlags(operation string, issuer network.NodeID, cliOpts clipboardE2EEFlags) error {
	if cliOpts.headless && operation != "console" && operation != "sync-console" {
		return fmt.Errorf("%w: --headless is only valid with console, console-path, or sync-console-path", errInvalidCommand)
	}
	if cliOpts.bridgeEnabled() {
		switch operation {
		case "sync-watch", "sync-console", "console":
		case "send-watch":
			if cliOpts.autoPaste {
				return fmt.Errorf("%w: --auto-paste requires sync-watch, sync-console, or console", errInvalidCommand)
			}
		default:
			return fmt.Errorf("%w: --auto-capture/--auto-paste is not supported for %s", errInvalidCommand, operation)
		}
		if cliOpts.autoCapture && len(cliOpts.capturePeers) == 0 {
			return fmt.Errorf("%w: --auto-capture requires at least one --capture-peer <node-id> (or AIH_CLIPBOARD_CAPTURE_PEERS)", errInvalidCommand)
		}
		for _, peer := range cliOpts.capturePeers {
			if !network.ValidNodeID(peer) || peer == issuer {
				return network.ErrIdentity
			}
		}
	}
	return nil
}

func (f clipboardE2EEFlags) bridgeEnabled() bool {
	return f.autoCapture || f.autoPaste
}

func extractClipboardE2EEOptions(args []string, lookupEnv func(string) (string, bool)) ([]string, clipboardE2EEFlags, error) {
	var opts clipboardE2EEFlags
	positional := make([]string, 0, len(args))
	readVal := func(i int, inline string, hasInline bool, name string) (string, int, error) {
		if hasInline {
			val := strings.TrimSpace(inline)
			if val == "" {
				return "", i, fmt.Errorf("%w: %s requires a value", errInvalidCommand, name)
			}
			return val, i, nil
		}
		if i+1 >= len(args) {
			return "", i, fmt.Errorf("%w: %s requires a value", errInvalidCommand, name)
		}
		val := strings.TrimSpace(args[i+1])
		if val == "" || strings.HasPrefix(val, "--") {
			return "", i, fmt.Errorf("%w: %s requires a value", errInvalidCommand, name)
		}
		return val, i + 1, nil
	}
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !strings.HasPrefix(tok, "--") {
			positional = append(positional, tok)
			continue
		}
		first := i
		name, inline, hasInline := strings.Cut(tok, "=")
		switch name {
		case "--headless":
			if hasInline {
				return nil, opts, fmt.Errorf("%w: --headless takes no value", errInvalidCommand)
			}
			opts.headless = true
		case "--credential-file", "--headless-credential-file":
			val, next, err := readVal(i, inline, hasInline, name)
			if err != nil {
				return nil, opts, err
			}
			opts.credentialFile = val
			i = next
		case "--auto-capture":
			if hasInline {
				return nil, opts, fmt.Errorf("%w: --auto-capture takes no value", errInvalidCommand)
			}
			opts.autoCapture = true
		case "--auto-paste":
			if hasInline {
				return nil, opts, fmt.Errorf("%w: --auto-paste takes no value", errInvalidCommand)
			}
			opts.autoPaste = true
		case "--capture-peer":
			val, next, err := readVal(i, inline, hasInline, name)
			if err != nil {
				return nil, opts, err
			}
			for _, item := range strings.Split(val, ",") {
				if trimmed := strings.TrimSpace(item); trimmed != "" {
					opts.capturePeers = append(opts.capturePeers, network.NodeID(trimmed))
				}
			}
			i = next
		case "--capture-interval":
			val, next, err := readVal(i, inline, hasInline, name)
			if err != nil {
				return nil, opts, err
			}
			dur, parseErr := time.ParseDuration(val)
			if parseErr != nil || dur < ec.MinBridgePollInterval || dur > ec.MaxBridgePollInterval {
				return nil, opts, fmt.Errorf("%w: --capture-interval must be between %s and %s", errInvalidCommand, ec.MinBridgePollInterval, ec.MaxBridgePollInterval)
			}
			opts.captureInterval = dur
			i = next
		case "--capture-max-bytes":
			val, next, err := readVal(i, inline, hasInline, name)
			if err != nil {
				return nil, opts, err
			}
			n, parseErr := strconv.Atoi(val)
			if parseErr != nil || n < 1 || n > wire.MaxPlaintext {
				return nil, opts, fmt.Errorf("%w: --capture-max-bytes must be between 1 and %d", errInvalidCommand, wire.MaxPlaintext)
			}
			opts.captureMaxBytes = n
			i = next
		default:
			return nil, opts, fmt.Errorf("%w: unknown option %s", errInvalidCommand, name)
		}
		opts.rawOptions = append(opts.rawOptions, args[first:i+1]...)
	}
	if lookupEnv != nil {
		if opts.credentialFile == "" {
			if envFile, ok := lookupEnv("AIH_CLIPBOARD_HEADLESS_CREDENTIAL_FILE"); ok && strings.TrimSpace(envFile) != "" {
				opts.credentialFile = strings.TrimSpace(envFile)
			}
		}
		if opts.autoCapture && len(opts.capturePeers) == 0 {
			if envPeers, ok := lookupEnv("AIH_CLIPBOARD_CAPTURE_PEERS"); ok && strings.TrimSpace(envPeers) != "" {
				for _, item := range strings.Split(envPeers, ",") {
					if trimmed := strings.TrimSpace(item); trimmed != "" {
						opts.capturePeers = append(opts.capturePeers, network.NodeID(trimmed))
					}
				}
			}
		}
	}
	return positional, opts, nil
}

func validateHeadlessConsoleAuth(opts clipboardE2EEFlags, lookupEnv func(string) (string, bool)) error {
	if opts.credentialFile != "" {
		if !filepath.IsAbs(opts.credentialFile) || strings.TrimSpace(opts.credentialFile) != opts.credentialFile {
			return errors.New("clipboard headless --credential-file must be an absolute path")
		}
		if info, err := os.Lstat(opts.credentialFile); err == nil {
			if info.Mode()&os.ModeSymlink != 0 || info.IsDir() {
				return errors.New("clipboard headless --credential-file must be a regular non-symlink file path")
			}
		}
		parent := filepath.Dir(opts.credentialFile)
		parentInfo, err := os.Stat(parent)
		if err != nil || !parentInfo.IsDir() {
			return fmt.Errorf("clipboard headless --credential-file parent directory unavailable: %s", parent)
		}
		return nil
	}
	if lookupEnv != nil {
		if token, ok := lookupEnv("AIH_CLIPBOARD_HEADLESS_TOKEN"); ok {
			trimmed := strings.TrimSpace(token)
			if len(trimmed) >= 32 && trimmed == token && !strings.ContainsAny(trimmed, " \t\r\n") {
				return nil
			}
			return errors.New("AIH_CLIPBOARD_HEADLESS_TOKEN must be at least 32 non-whitespace characters")
		}
	}
	return errors.New("clipboard headless mode requires --credential-file <abs-path> (or AIH_CLIPBOARD_HEADLESS_CREDENTIAL_FILE) or AIH_CLIPBOARD_HEADLESS_TOKEN")
}

func deliverHeadlessConsoleAccess(opts clipboardE2EEFlags, r commandRuntime, lineOut io.Writer, access ui.Access) (func(), error) {
	if opts.credentialFile != "" {
		payload, err := json.Marshal(struct {
			Origin   string `json:"origin"`
			Secret   string `json:"secret"`
			Headless bool   `json:"headless"`
			PID      int    `json:"pid"`
			IssuedAt string `json:"issuedAt"`
		}{
			Origin:   access.Origin,
			Secret:   access.Secret,
			Headless: true,
			PID:      os.Getpid(),
			IssuedAt: time.Now().UTC().Format(time.RFC3339),
		})
		if err != nil {
			return nil, err
		}
		payload = append(payload, '\n')
		var nonce [6]byte
		_, _ = rand.Read(nonce[:])
		tmp := fmt.Sprintf("%s.%d.%s.tmp", opts.credentialFile, os.Getpid(), hex.EncodeToString(nonce[:]))
		f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			clear(payload)
			return nil, err
		}
		_, writeErr := f.Write(payload)
		clear(payload)
		syncErr := f.Sync()
		closeErr := f.Close()
		if writeErr != nil || syncErr != nil || closeErr != nil {
			_ = os.Remove(tmp)
			return nil, errors.Join(writeErr, syncErr, closeErr)
		}
		if err := os.Rename(tmp, opts.credentialFile); err != nil {
			_ = os.Remove(tmp)
			return nil, err
		}
		notice, _ := json.Marshal(map[string]any{
			"event":          "clipboard_e2ee_console_ready",
			"mode":           "headless",
			"origin":         access.Origin,
			"credentialFile": opts.credentialFile,
		})
		notice = append(notice, '\n')
		_, err = lineOut.Write(notice)
		cleanup := func() { _ = os.Remove(opts.credentialFile) }
		return cleanup, err
	}
	line, err := json.Marshal(struct {
		Event    string `json:"event"`
		Mode     string `json:"mode"`
		Origin   string `json:"origin"`
		Secret   string `json:"secret"`
		IssuedAt string `json:"issuedAt"`
	}{
		Event:    "clipboard_e2ee_console_ready",
		Mode:     "headless",
		Origin:   access.Origin,
		Secret:   access.Secret,
		IssuedAt: time.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		return nil, err
	}
	line = append(line, '\n')
	_, err = r.stdout.Write(line)
	clear(line)
	return nil, err
}

func buildClipboardBridgeOptions(opts clipboardE2EEFlags, local, issuer network.NodeID, onEvent func(ec.BridgeEvent)) (*rt.BridgeOptions, error) {
	for _, peer := range opts.capturePeers {
		if !network.ValidNodeID(peer) || peer == local || peer == issuer {
			return nil, network.ErrIdentity
		}
	}
	return &rt.BridgeOptions{
		AutoCapture:  opts.autoCapture,
		AutoPaste:    opts.autoPaste,
		Recipients:   append([]network.NodeID(nil), opts.capturePeers...),
		PollInterval: opts.captureInterval,
		MaxTextBytes: opts.captureMaxBytes,
		OnEvent:      onEvent,
	}, nil
}

func runJoinedWorkers(ctx context.Context, first, second func(context.Context) error) error {
	life, cancel := context.WithCancel(ctx)
	defer cancel()
	doneA := make(chan error, 1)
	doneB := make(chan error, 1)
	go func() { doneA <- first(life) }()
	go func() { doneB <- second(life) }()
	var primary, secondary error
	select {
	case primary = <-doneA:
		cancel()
		secondary = <-doneB
	case primary = <-doneB:
		cancel()
		secondary = <-doneA
	}
	if secondary == context.Canceled {
		secondary = nil
	}
	if ctx.Err() != nil {
		if primary == ctx.Err() {
			primary = nil
		}
		if secondary == ctx.Err() {
			secondary = nil
		}
	}
	return errors.Join(primary, secondary)
}
