// Package webuiremotetargetsapi exposes the read-only remote execution target
// projection. It joins existing Server identity, SSH workspace, provider and
// account/model facts without copying credentials or inventing execution state.
package webuiremotetargetsapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os/exec"
	"strconv"
	"strings"
	"time"

	accountapp "github.com/madou1217/ai_home/application/accounts"
	runtimecore "github.com/madou1217/ai_home/core/accountruntime"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/core/harnesses"
	"github.com/madou1217/ai_home/core/providers"
	"github.com/madou1217/ai_home/internal/remoteexecution"
	"github.com/madou1217/ai_home/internal/runtime/providercli/sessionchat"
	"github.com/madou1217/ai_home/internal/runtime/toolkit/apps"
)

const sshLiveProbeTimeout = 2 * time.Second

// ConnectorSessionProbe holds live connector session health for preflight checks.
type ConnectorSessionProbe struct {
	Online      bool
	SessionID   string
	ConnectedAt int64
	LastSeenAt  int64
	Platform    string
	RunCommand  bool
}

// AccountBlockReader reads active runtime blocks for live account preflight checks.
type AccountBlockReader interface {
	ListAccountBlocks(context.Context) ([]runtimecore.AccountBlock, error)
}

// AccountRoutingExclusionReader reads manual or derived routing exclusions for live account preflight checks.
type AccountRoutingExclusionReader interface {
	RoutingExclusionState(ctx context.Context, ref accountcore.AccountRef) (manual, derived bool, reason string, err error)
}

var (
	ErrInvalidSource = errors.New("remote execution target source is invalid")
)

// AccountModelReader is the existing account/model catalog read port.
type AccountModelReader interface {
	ListAllAccountModels(context.Context) (accountapp.AccountModelCatalog, error)
}

// AccountOverviewReader is the existing non-secret account projection read port.
type AccountOverviewReader interface {
	GetAccountOverview(context.Context, accountcore.AccountRef) (accountapp.AccountOverview, error)
}

// SSHConnectionReader reads the sanitized SSH connection projection.
// The remote-target projection depends on the read port, not on the SSH HTTP
// handler, so the composition root can reuse the existing source without
// coupling two inbound adapters together.
type SSHConnectionReader interface {
	ReadConnections(context.Context) (string, bool, error)
}

// SSHWorkspaceReader reads the sanitized SSH workspace projection.
type SSHWorkspaceReader interface {
	ReadWorkspaces(context.Context) (string, bool, error)
}

// FactsSource composes already-owned read models into one consistent target
// snapshot. It does not probe SSH or start an Agent; those belong to preflight
// and supervisor layers.
type FactsSource struct {
	ServerID       func(context.Context) (string, error)
	Connections    SSHConnectionReader
	Workspaces     SSHWorkspaceReader
	Catalog        *providers.Catalog
	AccountModels  AccountModelReader
	AccountDetails AccountOverviewReader
	// ConnectorWorkspaces is optional. It projects locally enrolled workspaces
	// with their current online/offline state; it never opens a connector RPC.
	ConnectorWorkspaces func(context.Context) ([]remoteexecution.WorkspaceFact, error)
	// ConnectorLiveStatus is optional. It returns live hub session diagnostics
	// for a connector-backed workspace during /preflight checks.
	ConnectorLiveStatus func(context.Context, string) (ConnectorSessionProbe, bool)
	// AccountBlocks is optional. Used during /preflight to detect active runtime blocks.
	AccountBlocks AccountBlockReader
	// RoutingExclusions is optional. Used during /preflight to detect manual/derived routing exclusions.
	RoutingExclusions AccountRoutingExclusionReader
}

func (source FactsSource) Read(ctx context.Context) (remoteexecution.Facts, error) {
	if ctx == nil || source.ServerID == nil || source.Connections == nil || source.Workspaces == nil ||
		source.Catalog == nil || source.AccountModels == nil || source.AccountDetails == nil {
		return remoteexecution.Facts{}, ErrInvalidSource
	}
	serverID, err := source.ServerID(ctx)
	if err != nil || strings.TrimSpace(serverID) == "" {
		return remoteexecution.Facts{}, fmt.Errorf("read server identity: %w", err)
	}
	connectionsRaw, connectionsFound, err := source.Connections.ReadConnections(ctx)
	if err != nil {
		return remoteexecution.Facts{}, fmt.Errorf("read ssh connections: %w", err)
	}
	workspacesRaw, workspacesFound, err := source.Workspaces.ReadWorkspaces(ctx)
	if err != nil {
		return remoteexecution.Facts{}, fmt.Errorf("read ssh workspaces: %w", err)
	}
	connections := decodeConnections(connectionsRaw, connectionsFound)
	workspaces, err := decodeWorkspaces(workspacesRaw, workspacesFound, connections)
	if err != nil {
		return remoteexecution.Facts{}, err
	}
	if source.ConnectorWorkspaces != nil {
		connectorWorkspaces, connectorErr := source.ConnectorWorkspaces(ctx)
		if connectorErr != nil {
			return remoteexecution.Facts{}, fmt.Errorf("read workspace connectors: %w", connectorErr)
		}
		workspaces = append(workspaces, connectorWorkspaces...)
	}
	for i := range workspaces {
		workspaces[i].Binding = workspaceBinding(workspaces[i], connections)
	}
	models, err := source.AccountModels.ListAllAccountModels(ctx)
	if err != nil {
		return remoteexecution.Facts{}, fmt.Errorf("read account models: %w", err)
	}
	accountsByRef := make(map[string]accountapp.AccountOverview, len(models.Sets))
	for _, set := range models.Sets {
		overview, overviewErr := source.AccountDetails.GetAccountOverview(ctx, set.AccountRef)
		if overviewErr != nil {
			continue
		}
		accountsByRef[overview.Account().Ref().String()] = overview
	}

	runners, cliAvailable := runnerFacts(source.Catalog, source.ConnectorWorkspaces != nil)
	facts := remoteexecution.Facts{
		ServerID:   strings.TrimSpace(serverID),
		Workspaces: workspaces,
		Runners:    runners,
		Accounts:   make([]remoteexecution.AccountFact, 0, len(models.Sets)),
		Models:     make([]remoteexecution.ModelFact, 0),
	}
	for _, set := range models.Sets {
		accountRef := set.AccountRef.String()
		overview, found := accountsByRef[accountRef]
		if !found {
			// A model row without its base account cannot form an executable target.
			// Keep it out rather than fabricating enabled/credential state.
			continue
		}
		account := overview.Account()
		facts.Accounts = append(facts.Accounts, remoteexecution.AccountFact{
			AccountRef:        accountRef,
			CLIAccountID:      account.CLIAccountID().String(),
			Provider:          set.ProviderID,
			Enabled:           account.Enabled(),
			CredentialKnown:   overview.HasCredential(),
			ModelCount:        len(set.Models),
			EffectiveModels:   effectiveModelCount(set.Models),
			ModelCatalogKnown: set.LastSource != "" || len(set.Models) > 0,
		})
		available, cached := cliAvailable[set.ProviderID]
		if !cached {
			available = serverAgentCLI(source.Catalog, set.ProviderID)
			cliAvailable[set.ProviderID] = available
		}
		for _, model := range set.Models {
			catalogID := model.ModelID().String()
			cliName := cliModelName(set.ProviderID, catalogID)
			facts.Models = append(facts.Models, remoteexecution.ModelFact{
				AccountRef:            accountRef,
				Provider:              set.ProviderID,
				CatalogModelID:        catalogID,
				CLIModelName:          cliName,
				Effective:             model.Effective(),
				CatalogAvailable:      model.UpstreamAvailable(),
				NativeLaunchAvailable: available,
				ServerCLIAvailable:    available,
			})
		}
	}
	return facts, nil
}

func supportsRemoteToolsHarness(id string) bool {
	switch strings.ToLower(strings.TrimSpace(id)) {
	case "agy", "codex", "claude", "opencode", "pi", "dsh", "dsh-tui":
		return true
	default:
		return false
	}
}

// serverAgentCLI reports whether the local/server host has the harness CLI binary installed.
func serverAgentCLI(catalog *providers.Catalog, id string) bool {
	normalized := strings.ToLower(strings.TrimSpace(id))
	if normalized == "" {
		return false
	}
	if resolved := strings.TrimSpace(apps.ResolveProviderCLIPath(normalized, apps.Options{})); resolved != "" {
		return true
	}
	binary := normalized
	if catalog != nil {
		if def, ok := catalog.Get(normalized); ok && def.CLI != nil && strings.TrimSpace(def.CLI.BinaryName) != "" {
			binary = strings.TrimSpace(def.CLI.BinaryName)
		}
	}
	_, err := exec.LookPath(binary)
	return err == nil
}

func harnessBinaryAvailable(id, binaryName string) bool {
	normalized := strings.ToLower(strings.TrimSpace(id))
	if resolved := strings.TrimSpace(apps.ResolveProviderCLIPath(normalized, apps.Options{})); resolved != "" {
		return true
	}
	binary := strings.TrimSpace(binaryName)
	if binary == "" {
		binary = normalized
	}
	if binary == "" {
		return false
	}
	_, err := exec.LookPath(binary)
	return err == nil
}

func runnerFacts(catalog *providers.Catalog, hasConnectorApproval bool) ([]remoteexecution.RunnerFact, map[string]bool) {
	result := make([]remoteexecution.RunnerFact, 0)
	cliAvailable := make(map[string]bool)
	seen := make(map[string]bool)
	for _, definition := range catalog.List() {
		if definition.CLI == nil || definition.CLI.Headless == nil {
			continue
		}
		binName := strings.TrimSpace(definition.CLI.BinaryName)
		if binName == "" {
			binName = definition.ID
		}
		available := harnessBinaryAvailable(definition.ID, binName)
		cliAvailable[definition.ID] = available
		seen[strings.ToLower(definition.ID)] = true

		capabilities := []string{"headless"}
		if definition.NativeBoundary != nil && len(definition.NativeBoundary.Sessions.Flags) > 0 {
			capabilities = append(capabilities, "session")
		}
		supportsRemoteTools := supportsRemoteToolsHarness(definition.ID)
		supportsApproval := supportsRemoteTools && hasConnectorApproval
		reason := "remote tool channel is available through the Workspace Connector"
		if supportsRemoteTools {
			capabilities = append(capabilities, "remote-tools")
			if supportsApproval {
				capabilities = append(capabilities, "approval")
			}
		} else {
			reason = "agent has no structured tool channel; remote tools stay unsupported"
		}
		if available {
			capabilities = append(capabilities, "native-launch")
		}
		status := "declared"
		if available {
			status = "available"
		}
		result = append(result, remoteexecution.RunnerFact{
			ID:                  definition.ID,
			Provider:            definition.ID,
			Kind:                "native-cli",
			Status:              status,
			SupportsHeadless:    true,
			SupportsRemoteTools: supportsRemoteTools,
			SupportsApproval:    supportsApproval,
			Capabilities:        capabilities,
			Reason:              reason,
		})
	}
	for _, h := range harnesses.List() {
		id := strings.ToLower(strings.TrimSpace(h.ID))
		if id == "" || seen[id] {
			continue
		}
		if !supportsRemoteToolsHarness(id) {
			continue
		}
		seen[id] = true
		available := harnessBinaryAvailable(id, h.BinaryName)
		cliAvailable[id] = available
		supportsApproval := hasConnectorApproval
		capabilities := []string{"headless", "remote-tools"}
		if h.SupportsCrossProvider {
			capabilities = append(capabilities, "cross-provider")
		}
		if supportsApproval {
			capabilities = append(capabilities, "approval")
		}
		if available {
			capabilities = append(capabilities, "native-launch")
		}
		status := "declared"
		if available {
			status = "available"
		}
		result = append(result, remoteexecution.RunnerFact{
			ID:                  h.ID,
			Provider:            "",
			Kind:                "external-harness",
			Status:              status,
			SupportsHeadless:    true,
			SupportsRemoteTools: true,
			SupportsApproval:    supportsApproval,
			Capabilities:        capabilities,
			Reason:              "remote workspace harness adapter available through the Workspace Connector",
		})
	}
	return result, cliAvailable
}

// ProbePreflight performs real bounded liveness checks on a resolved target.
func (source FactsSource) ProbePreflight(ctx context.Context, target remoteexecution.ExecutionTarget) []remoteexecution.PreflightStage {
	checks := make([]remoteexecution.PreflightStage, 0, 2)
	transport := strings.TrimSpace(target.Transport)
	if transport == "" {
		transport = remoteexecution.TransportSSH
	}
	switch transport {
	case remoteexecution.TransportConnector:
		checks = append(checks, source.probeConnector(ctx, target))
	case remoteexecution.TransportSSH:
		checks = append(checks, source.probeSSH(ctx, target))
	}
	checks = append(checks, source.probeAccount(ctx, target))
	return checks
}

func (source FactsSource) probeConnector(ctx context.Context, target remoteexecution.ExecutionTarget) remoteexecution.PreflightStage {
	if source.ConnectorLiveStatus != nil {
		status, ok := source.ConnectorLiveStatus(ctx, target.WorkspaceID)
		if !ok || !status.Online {
			return remoteexecution.PreflightStage{
				Name:   remoteexecution.StageLiveConnector,
				Status: remoteexecution.StatusBlocked,
				Code:   "connector_session_offline",
				Detail: "workspace connector has no active live session",
			}
		}
		detail := fmt.Sprintf("connector session %s online", status.SessionID)
		if status.LastSeenAt > 0 {
			age := time.Since(time.UnixMilli(status.LastSeenAt)).Round(time.Millisecond)
			if age < 0 {
				age = 0
			}
			detail += fmt.Sprintf(" (last seen %s ago, runCommand=%t)", age, status.RunCommand)
		} else {
			detail += fmt.Sprintf(" (runCommand=%t)", status.RunCommand)
		}
		return remoteexecution.PreflightStage{
			Name:   remoteexecution.StageLiveConnector,
			Status: remoteexecution.StatusOK,
			Detail: detail,
		}
	}
	if source.ConnectorWorkspaces != nil {
		workspaces, err := source.ConnectorWorkspaces(ctx)
		if err != nil {
			return remoteexecution.PreflightStage{
				Name:   remoteexecution.StageLiveConnector,
				Status: remoteexecution.StatusBlocked,
				Code:   "connector_probe_failed",
				Detail: err.Error(),
			}
		}
		for _, ws := range workspaces {
			if ws.ID == target.WorkspaceID {
				if strings.EqualFold(strings.TrimSpace(ws.State), "online") {
					return remoteexecution.PreflightStage{
						Name:   remoteexecution.StageLiveConnector,
						Status: remoteexecution.StatusOK,
						Detail: "workspace connector state is online",
					}
				}
				return remoteexecution.PreflightStage{
					Name:   remoteexecution.StageLiveConnector,
					Status: remoteexecution.StatusBlocked,
					Code:   "connector_session_offline",
					Detail: fmt.Sprintf("workspace connector state is %s", ws.State),
				}
			}
		}
	}
	return remoteexecution.PreflightStage{
		Name:   remoteexecution.StageLiveConnector,
		Status: remoteexecution.StatusUnknown,
		Code:   "connector_probe_unavailable",
		Detail: "workspace connector live hub is not attached",
	}
}

func (source FactsSource) probeSSH(ctx context.Context, target remoteexecution.ExecutionTarget) remoteexecution.PreflightStage {
	if source.Connections == nil {
		return remoteexecution.PreflightStage{
			Name:   remoteexecution.StageLiveSSH,
			Status: remoteexecution.StatusUnknown,
			Code:   "ssh_probe_unavailable",
			Detail: "ssh connection source is unavailable",
		}
	}
	raw, found, err := source.Connections.ReadConnections(ctx)
	if err != nil {
		return remoteexecution.PreflightStage{
			Name:   remoteexecution.StageLiveSSH,
			Status: remoteexecution.StatusBlocked,
			Code:   "ssh_connection_read_failed",
			Detail: err.Error(),
		}
	}
	connections := decodeConnections(raw, found)
	workspace := remoteexecution.WorkspaceFact{ID: target.WorkspaceID, Transport: target.Transport, ConnectionID: target.ConnectionID, RemoteRoot: target.WorkspaceRoot}
	if target.WorkspaceBinding != "" && workspaceBinding(workspace, connections) != target.WorkspaceBinding {
		return remoteexecution.PreflightStage{Name: remoteexecution.StageLiveSSH, Status: remoteexecution.StatusBlocked, Code: "target_workspace_changed", Detail: "SSH route changed after resolution; select the workspace again"}
	}
	conn, ok := connections[target.ConnectionID]
	if !ok || strings.TrimSpace(conn.Host) == "" {
		return remoteexecution.PreflightStage{
			Name:   remoteexecution.StageLiveSSH,
			Status: remoteexecution.StatusBlocked,
			Code:   "ssh_connection_missing",
			Detail: "ssh connection host is not configured",
		}
	}
	probeConn := conn
	viaNote := ""
	if conn.EgressConnectionID != "" {
		if conn.ID == conn.EgressConnectionID {
			return remoteexecution.PreflightStage{Name: remoteexecution.StageLiveSSH, Status: remoteexecution.StatusBlocked, Code: "ssh_route_cycle", Detail: "SSH jump host refers to itself"}
		}
		jump, ok := connections[conn.EgressConnectionID]
		if !ok || strings.TrimSpace(jump.Host) == "" {
			return remoteexecution.PreflightStage{Name: remoteexecution.StageLiveSSH, Status: remoteexecution.StatusBlocked, Code: "ssh_jump_missing", Detail: "configured SSH jump host is unavailable"}
		}
		if jump.EgressConnectionID != "" {
			return remoteexecution.PreflightStage{Name: remoteexecution.StageLiveSSH, Status: remoteexecution.StatusUnknown, Code: "ssh_route_unverified", Detail: "multi-hop SSH route requires an end-to-end connection check"}
		}
		probeConn = jump
		viaNote = " (configured jump host)"
	}
	port := probeConn.Port
	if port <= 0 || port > 65535 {
		port = 22
	}
	addr := net.JoinHostPort(strings.TrimSpace(probeConn.Host), strconv.Itoa(port))
	probeCtx, cancel := context.WithTimeout(ctx, sshLiveProbeTimeout)
	defer cancel()
	started := time.Now()
	dialer := net.Dialer{Timeout: sshLiveProbeTimeout}
	tcpConn, dialErr := dialer.DialContext(probeCtx, "tcp", addr)
	elapsed := time.Since(started).Milliseconds()
	if dialErr != nil {
		return remoteexecution.PreflightStage{
			Name:   remoteexecution.StageLiveSSH,
			Status: remoteexecution.StatusBlocked,
			Code:   "ssh_tcp_unreachable",
			Detail: fmt.Sprintf("tcp probe failed for %s%s (%dms): %v", addr, viaNote, elapsed, dialErr),
		}
	}
	_ = tcpConn.Close()
	if conn.EgressConnectionID != "" {
		return remoteexecution.PreflightStage{
			Name: remoteexecution.StageLiveSSH, Status: remoteexecution.StatusUnknown, Code: "ssh_destination_unverified",
			Detail: fmt.Sprintf("jump host %s reachable (%dms); SSH destination not probed", addr, elapsed),
		}
	}
	return remoteexecution.PreflightStage{
		Name:   remoteexecution.StageLiveSSH,
		Status: remoteexecution.StatusUnknown,
		Code:   "ssh_auth_unverified",
		Detail: fmt.Sprintf("TCP reachable at %s (%dms); SSH identity and authentication not probed", addr, elapsed),
	}
}

func (source FactsSource) probeAccount(ctx context.Context, target remoteexecution.ExecutionTarget) remoteexecution.PreflightStage {
	if source.AccountDetails == nil {
		return remoteexecution.PreflightStage{
			Name:   remoteexecution.StageLiveAccount,
			Status: remoteexecution.StatusUnknown,
			Code:   "account_probe_unavailable",
			Detail: "account details reader is unavailable",
		}
	}
	ref, err := accountcore.ParseAccountRef(target.AccountRef)
	if err != nil {
		return remoteexecution.PreflightStage{
			Name:   remoteexecution.StageLiveAccount,
			Status: remoteexecution.StatusBlocked,
			Code:   "account_ref_invalid",
			Detail: err.Error(),
		}
	}
	overview, err := source.AccountDetails.GetAccountOverview(ctx, ref)
	if err != nil {
		return remoteexecution.PreflightStage{
			Name:   remoteexecution.StageLiveAccount,
			Status: remoteexecution.StatusBlocked,
			Code:   "account_not_found",
			Detail: err.Error(),
		}
	}
	if !overview.Account().Enabled() {
		return remoteexecution.PreflightStage{
			Name:   remoteexecution.StageLiveAccount,
			Status: remoteexecution.StatusBlocked,
			Code:   "account_disabled",
			Detail: "account is disabled",
		}
	}
	if !overview.HasCredential() {
		return remoteexecution.PreflightStage{
			Name:   remoteexecution.StageLiveAccount,
			Status: remoteexecution.StatusBlocked,
			Code:   "account_credential_missing",
			Detail: "account has no stored credential",
		}
	}
	if source.AccountBlocks == nil || source.RoutingExclusions == nil {
		return remoteexecution.PreflightStage{Name: remoteexecution.StageLiveAccount, Status: remoteexecution.StatusUnknown, Code: "account_policy_unavailable", Detail: "account routing policy readers are unavailable"}
	}
	blocks, blockErr := source.AccountBlocks.ListAccountBlocks(ctx)
	if blockErr != nil {
		return remoteexecution.PreflightStage{Name: remoteexecution.StageLiveAccount, Status: remoteexecution.StatusUnknown, Code: "account_blocks_unavailable", Detail: "account runtime blocks could not be checked"}
	}
	now := time.Now().UTC()
	for _, block := range blocks {
		if block.AccountRef() != ref {
			continue
		}
		if block.Until().IsZero() || block.Until().After(now) {
			detail := fmt.Sprintf("runtime block (%s/%s)", block.Kind(), block.Scope())
			if strings.TrimSpace(block.Reason()) != "" {
				detail += ": " + strings.TrimSpace(block.Reason())
			}
			if !block.Until().IsZero() {
				detail += " until " + block.Until().UTC().Format(time.RFC3339)
			}
			return remoteexecution.PreflightStage{
				Name:   remoteexecution.StageLiveAccount,
				Status: remoteexecution.StatusBlocked,
				Code:   "account_runtime_blocked",
				Detail: detail,
			}
		}
	}
	manual, derived, reason, exclErr := source.RoutingExclusions.RoutingExclusionState(ctx, ref)
	if exclErr != nil {
		return remoteexecution.PreflightStage{Name: remoteexecution.StageLiveAccount, Status: remoteexecution.StatusUnknown, Code: "account_exclusions_unavailable", Detail: "account routing exclusions could not be checked"}
	}
	if manual || derived {
		kind := "derived"
		if manual {
			kind = "manual"
		}
		detail := fmt.Sprintf("account excluded from routing (%s)", kind)
		if strings.TrimSpace(reason) != "" {
			detail += ": " + strings.TrimSpace(reason)
		}
		return remoteexecution.PreflightStage{
			Name:   remoteexecution.StageLiveAccount,
			Status: remoteexecution.StatusBlocked,
			Code:   "account_routing_excluded",
			Detail: detail,
		}
	}
	quotaDesc := "quota unprobed"
	if quota, found := overview.QuotaState(); found {
		if strings.EqualFold(quota.Status(), "exhausted") {
			detail := "account quota is exhausted"
			if quota.Reason() != "" {
				detail += ": " + quota.Reason()
			}
			return remoteexecution.PreflightStage{
				Name:   remoteexecution.StageLiveAccount,
				Status: remoteexecution.StatusBlocked,
				Code:   "account_quota_exhausted",
				Detail: detail,
			}
		}
		quotaDesc = "quota " + quota.Status()
		if quota.HasNumericRemaining() {
			quotaDesc += fmt.Sprintf(" (%.1f%% remaining)", float64(quota.RemainingBPS())/100.0)
		}
	}
	return remoteexecution.PreflightStage{
		Name:   remoteexecution.StageLiveAccount,
		Status: remoteexecution.StatusOK,
		Detail: fmt.Sprintf("account active, credential present, %s", quotaDesc),
	}
}

func cliModelName(provider, model string) string {
	if strings.EqualFold(provider, "agy") {
		return sessionchat.ResolveAgyCliModelName(model)
	}
	return strings.TrimSpace(model)
}

func effectiveModelCount(models []accountapp.AccountModel) int {
	count := 0
	for _, model := range models {
		if model.Effective() {
			count++
		}
	}
	return count
}

type connectionFact struct {
	ID                 string
	Label              string
	Host               string
	Port               int
	User               string
	EgressConnectionID string
}

func decodeConnections(raw string, found bool) map[string]connectionFact {
	result := map[string]connectionFact{}
	if !found || strings.TrimSpace(raw) == "" {
		return result
	}
	var values []map[string]any
	if json.Unmarshal([]byte(raw), &values) != nil {
		return result
	}
	for _, value := range values {
		id := stringValue(value["id"])
		if id == "" {
			continue
		}
		result[id] = connectionFact{
			ID:                 id,
			Label:              stringValue(value["label"]),
			Host:               stringValue(value["host"]),
			Port:               intValue(value["port"]),
			User:               stringValue(value["user"]),
			EgressConnectionID: stringValue(value["egressConnectionId"]),
		}
	}
	return result
}

func intValue(value any) int {
	switch v := value.(type) {
	case float64:
		return int(v)
	case int:
		return v
	case string:
		parsed, _ := strconv.Atoi(strings.TrimSpace(v))
		return parsed
	default:
		return 0
	}
}

func decodeWorkspaces(raw string, found bool, connections map[string]connectionFact) ([]remoteexecution.WorkspaceFact, error) {
	result := make([]remoteexecution.WorkspaceFact, 0)
	if !found || strings.TrimSpace(raw) == "" {
		return result, nil
	}
	var values []map[string]any
	if err := json.Unmarshal([]byte(raw), &values); err != nil {
		return nil, fmt.Errorf("decode ssh workspaces: %w", err)
	}
	for _, value := range values {
		id := stringValue(value["id"])
		connectionID := stringValue(value["connectionId"])
		remoteRoot := stringValue(value["remoteRoot"])
		label := stringValue(value["label"])
		if id == "" || connectionID == "" || remoteRoot == "" || label == "" {
			continue
		}
		connection := connections[connectionID]
		host := connection.Host
		if connection.User != "" && host != "" {
			host = connection.User + "@" + host
		}
		result = append(result, remoteexecution.WorkspaceFact{
			ID: id, Transport: remoteexecution.TransportSSH,
			ConnectionID: connectionID, ConnectionLabel: connection.Label,
			Host: host, Label: label, RemoteRoot: remoteRoot,
		})
	}
	return result, nil
}

func stringValue(value any) string {
	text, _ := value.(string)
	return strings.TrimSpace(text)
}
