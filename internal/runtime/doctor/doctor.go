// Package doctor implements unified host, service, network fabric, workspace
// FUSE/sandbox, plugin trust, database integrity, and backup freshness checks.
package doctor

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/madou1217/ai_home/application/serverconfig"
	"github.com/madou1217/ai_home/core/network"
	"github.com/madou1217/ai_home/internal/adapters/appstate"
	"github.com/madou1217/ai_home/internal/adapters/pluginartifact"
	"github.com/madou1217/ai_home/internal/adapters/plugintrust"
	"github.com/madou1217/ai_home/internal/runtime/autostart"
	"github.com/madou1217/ai_home/internal/runtime/clipboarde2eeruntime"
	"github.com/madou1217/ai_home/internal/runtime/distributioninstall"
	"github.com/madou1217/ai_home/internal/runtime/drbackup"
	"github.com/madou1217/ai_home/internal/runtime/remotebackup"
	"github.com/madou1217/ai_home/internal/runtime/serveridentity"
)

// CheckStatus classifies the outcome of one diagnostic check.
type CheckStatus string

const (
	StatusPass CheckStatus = "pass"
	StatusWarn CheckStatus = "warn"
	StatusFail CheckStatus = "fail"
)

// Options configures a doctor diagnostic run.
type Options struct {
	AIHomeDir string
	HostHome  string
	LookupEnv func(string) (string, bool)
	Timeout   time.Duration
	// OnProgress observes each check before and after execution, synchronously.
	// A nil observer preserves the existing non-interactive report contract.
	OnProgress func(Progress)
}

// Progress identifies measured work; Result is nil while a check is running.
// Observers must return promptly and must not mutate the result.
type Progress struct {
	Index  int
	Total  int
	ID     string
	Name   string
	Result *CheckResult
}

// HostInfo captures static host and runtime facts.
type HostInfo struct {
	GOOS      string `json:"goos"`
	GOARCH    string `json:"goarch"`
	GoVersion string `json:"goVersion"`
	NumCPU    int    `json:"numCpu"`
	AIHomeDir string `json:"aiHomeDir"`
}

// CheckResult is one diagnostic item with optional structured details and remediation.
type CheckResult struct {
	ID          string         `json:"id"`
	Category    string         `json:"category"`
	Name        string         `json:"name"`
	Status      CheckStatus    `json:"status"`
	Summary     string         `json:"summary"`
	Remediation string         `json:"remediation,omitempty"`
	Details     map[string]any `json:"details,omitempty"`
}

// Summary tallies check counts across the report.
type Summary struct {
	Pass  int `json:"pass"`
	Warn  int `json:"warn"`
	Fail  int `json:"fail"`
	Total int `json:"total"`
}

// Report is the complete structured result returned by Run.
type Report struct {
	Healthy   bool          `json:"healthy"`
	CheckedAt time.Time     `json:"checkedAt"`
	Host      HostInfo      `json:"host"`
	Summary   Summary       `json:"summary"`
	Checks    []CheckResult `json:"checks"`
}

// Run executes all diagnostic checks against the local host and AIH_HOME.
func Run(ctx context.Context, opts Options) Report {
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	lookupEnv := opts.LookupEnv
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}
	hostHome := strings.TrimSpace(opts.HostHome)
	if hostHome == "" {
		if envHome, ok := lookupEnv("HOME"); ok && strings.TrimSpace(envHome) != "" {
			hostHome = strings.TrimSpace(envHome)
		} else if h, err := os.UserHomeDir(); err == nil {
			hostHome = h
		}
	}
	aiHome := strings.TrimSpace(opts.AIHomeDir)
	if aiHome == "" {
		if envAI, ok := lookupEnv("AIH_HOME_DIR"); ok && strings.TrimSpace(envAI) != "" {
			aiHome = strings.TrimSpace(envAI)
		} else if hostHome != "" {
			aiHome = filepath.Join(hostHome, ".ai_home")
		}
	}
	if abs, err := filepath.Abs(aiHome); err == nil {
		aiHome = filepath.Clean(abs)
	}

	report := Report{
		CheckedAt: time.Now().UTC(),
		Host: HostInfo{
			GOOS:      runtime.GOOS,
			GOARCH:    runtime.GOARCH,
			GoVersion: runtime.Version(),
			NumCPU:    runtime.NumCPU(),
			AIHomeDir: aiHome,
		},
	}

	tasks := []struct {
		id   string
		name string
		run  func() CheckResult
	}{
		{"host.runtime", "Host runtime", func() CheckResult { return checkHostRuntime(report.Host) }},
		{"host.fd_limit", "File descriptor limit", checkFDLimit},
		{"host.disk_space", "Disk space", func() CheckResult { return checkDiskSpace(aiHome) }},
		{"server.reachability", "Local server", func() CheckResult { return checkLocalServer(runCtx, aiHome) }},
		{"server.autostart", "Resident services", func() CheckResult { return checkResidentServices(runCtx, aiHome, hostHome, lookupEnv) }},
		{"network.identity_db", "Network identity database", func() CheckResult { return checkNetworkFabricDB(runCtx, aiHome) }},
		{"network.certificates", "Clipboard certificates", func() CheckResult { return checkClipboardCertificates(aiHome, lookupEnv) }},
		{"network.outbound_interface", "Outbound interface", checkOutboundInterface},
		{"workspace.fuse_sandbox", "Workspace readiness", func() CheckResult { return checkPlatformWorkspaceReadiness(runCtx, aiHome) }},
		{"plugins.trust_policy", "Plugin trust policy", func() CheckResult { return checkPluginTrustAndPolicy(aiHome) }},
		{"storage.aih_db", "Primary database integrity", func() CheckResult { return checkBusinessDatabase(runCtx, aiHome) }},
		{"storage.backup_freshness", "Backup freshness", func() CheckResult { return checkBackupFreshness(aiHome) }},
	}

	for index, task := range tasks {
		progress := Progress{Index: index + 1, Total: len(tasks), ID: task.id, Name: task.name}
		if opts.OnProgress != nil {
			opts.OnProgress(progress)
		}
		result := CheckResult{ID: task.id, Name: task.name, Status: StatusWarn, Summary: "canceled; not checked"}
		if !errors.Is(runCtx.Err(), context.Canceled) {
			result = task.run()
		}
		report.Checks = append(report.Checks, result)
		report.Summary.Total++
		switch result.Status {
		case StatusPass:
			report.Summary.Pass++
		case StatusWarn:
			report.Summary.Warn++
		case StatusFail:
			report.Summary.Fail++
		}
		if opts.OnProgress != nil {
			progress.Result = &result
			opts.OnProgress(progress)
		}
	}
	report.Healthy = report.Summary.Fail == 0
	return report
}

func checkHostRuntime(host HostInfo) CheckResult {
	return CheckResult{
		ID:       "host.runtime",
		Category: "host",
		Name:     "Host OS & Runtime",
		Status:   StatusPass,
		Summary:  fmt.Sprintf("%s/%s, %d CPUs, %s", host.GOOS, host.GOARCH, host.NumCPU, host.GoVersion),
		Details: map[string]any{
			"goos":      host.GOOS,
			"goarch":    host.GOARCH,
			"numCpu":    host.NumCPU,
			"goVersion": host.GoVersion,
			"aiHome":    host.AIHomeDir,
		},
	}
}

func checkFDLimit() CheckResult {
	soft, hard, supported, err := queryFDLimit()
	if !supported {
		return CheckResult{
			ID:       "host.fd_limit",
			Category: "host",
			Name:     "Open File Descriptor Limit",
			Status:   StatusPass,
			Summary:  "not applicable on Windows (kernel handle table)",
		}
	}
	if err != nil {
		return CheckResult{
			ID:          "host.fd_limit",
			Category:    "host",
			Name:        "Open File Descriptor Limit",
			Status:      StatusWarn,
			Summary:     fmt.Sprintf("unable to query RLIMIT_NOFILE: %v", err),
			Remediation: "Verify shell/service open-file limits with: ulimit -n",
		}
	}
	res := CheckResult{
		ID:       "host.fd_limit",
		Category: "host",
		Name:     "Open File Descriptor Limit",
		Status:   StatusPass,
		Summary:  fmt.Sprintf("soft=%d hard=%d", soft, hard),
		Details:  map[string]any{"soft": soft, "hard": hard},
	}
	switch {
	case soft < 1024:
		res.Status = StatusFail
		res.Remediation = "Open FD limit is critically low (<1024); raise with `ulimit -n 65536` or reinstall the managed service via `aih server autostart install`."
	case soft < 8192:
		res.Status = StatusWarn
		res.Remediation = "Raise soft open-file limit to at least 8192 (`ulimit -n 65536`) for high-concurrency SSE/PTY/FUSE workloads."
	}
	return res
}

func checkDiskSpace(aiHome string) CheckResult {
	const (
		warnThreshold = 1 << 30   // 1 GiB
		failThreshold = 256 << 20 // 256 MiB
	)
	probeExisting := func(path string) string {
		cur := path
		for {
			if _, err := os.Stat(cur); err == nil {
				return cur
			}
			parent := filepath.Dir(cur)
			if parent == cur {
				return cur
			}
			cur = parent
		}
	}
	aiProbe := probeExisting(aiHome)
	tmpProbe := probeExisting(os.TempDir())

	aiFree, aiTotal, aiErr := queryDiskSpace(aiProbe)
	tmpFree, tmpTotal, tmpErr := queryDiskSpace(tmpProbe)

	res := CheckResult{
		ID:       "host.disk_space",
		Category: "host",
		Name:     "Disk Space (AIH_HOME & Temp)",
		Status:   StatusPass,
		Details: map[string]any{
			"aiHomePath":      aiProbe,
			"aiHomeFreeBytes": aiFree,
			"tmpPath":         tmpProbe,
			"tmpFreeBytes":    tmpFree,
		},
	}
	if aiErr != nil || tmpErr != nil {
		res.Status = StatusWarn
		res.Summary = fmt.Sprintf("statfs check partial (aiHomeErr=%v, tmpErr=%v)", aiErr, tmpErr)
		res.Remediation = "Verify AIH_HOME and temporary directory mount points are accessible."
		return res
	}
	fmtGiB := func(b uint64) string { return fmt.Sprintf("%.2f GiB", float64(b)/(1<<30)) }
	res.Summary = fmt.Sprintf("AIH_HOME free=%s/%s, tmp free=%s/%s", fmtGiB(aiFree), fmtGiB(aiTotal), fmtGiB(tmpFree), fmtGiB(tmpTotal))

	minFree := aiFree
	if tmpFree < minFree {
		minFree = tmpFree
	}
	if minFree < failThreshold {
		res.Status = StatusFail
		res.Remediation = "Free disk space is below 256 MiB; reclaim space before running upgrades, SQLite writes, or snapshots."
	} else if minFree < warnThreshold {
		res.Status = StatusWarn
		res.Remediation = "Free disk space is below 1 GiB; prune old logs or run package cleanup to maintain headroom."
	}
	return res
}

// An older installation may only specify an endpoint. It remains useful as a
// connectivity hint, but only the live daemon's own record identifies its home.
func doctorServerEndpoint(ctx context.Context, home string, record serveridentity.Instance) (string, int, string) {
	if serverconfig.IsValidPort(record.Port) {
		return record.Host, record.Port, "runtime"
	}
	var cfg struct {
		Host string `json:"host"`
		Port int    `json:"port"`
	}
	dbPath := filepath.Join(home, "aih.db")
	if _, err := os.Stat(dbPath); err == nil {
		raw, found, err := appstate.ReadKV(ctx, dbPath, appstate.KeyServerConfig)
		if err == nil && found && json.Unmarshal([]byte(raw), &cfg) == nil && serverconfig.IsValidPort(cfg.Port) {
			return cfg.Host, cfg.Port, "configuration"
		}
	}
	return serverconfig.DefaultHost, serverconfig.DefaultPort, "default"
}

func checkLocalServer(ctx context.Context, aiHome string) CheckResult {
	record, recordErr := serveridentity.Read(aiHome)
	host, port, source := doctorServerEndpoint(ctx, aiHome, record)
	probeHost := serverconfig.NormalizeHost(strings.Trim(strings.TrimSpace(host), "[]"))
	if probeHost == "::" {
		probeHost = "::1"
	}
	res := CheckResult{
		ID:          "server.reachability",
		Category:    "server",
		Name:        "Local AIH Server Reachability",
		Status:      StatusWarn,
		Details:     map[string]any{"endpointSource": source, "pid": 0},
		Remediation: "Check the listener and runtime record for this AIH_HOME with `aih server status`.",
	}
	if !serverconfig.IsLoopbackHostValue(probeHost) {
		res.Summary = fmt.Sprintf("%s address %q is not a loopback listener", source, host)
		return res
	}
	baseURL := "http://" + net.JoinHostPort(probeHost, strconv.Itoa(port))
	res.Details["endpoint"] = baseURL
	client := &http.Client{
		Timeout:       2 * time.Second,
		Transport:     &http.Transport{Proxy: nil},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/healthz", nil)
	if err != nil {
		res.Summary = fmt.Sprintf("unable to build probe for %s: %v", baseURL, err)
		return res
	}
	resp, err := client.Do(req)
	if err != nil {
		res.Summary = fmt.Sprintf("unreachable at %s (%v)", baseURL, err)
		res.Remediation = "Start the local server with `aih server start` or `aih server autostart install`."
		return res
	}
	defer resp.Body.Close()
	res.Details["httpStatus"] = resp.StatusCode
	if resp.StatusCode != http.StatusOK {
		res.Summary = fmt.Sprintf("server at %s returned HTTP %d", baseURL, resp.StatusCode)
		return res
	}
	var health struct {
		OK      bool   `json:"ok"`
		Service string `json:"service"`
		Version string `json:"version"`
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, (64<<10)+1))
	if err != nil || len(body) > 64<<10 || json.Unmarshal(body, &health) != nil || !health.OK || health.Service != "aih-server" {
		res.Summary = fmt.Sprintf("HTTP 200 at %s did not return a healthy AIH server response", baseURL)
		return res
	}
	if source != "runtime" {
		res.Summary = fmt.Sprintf("AIH responds at %s; no verified listener record for this AIH_HOME", baseURL)
		if recordErr != nil && !errors.Is(recordErr, os.ErrNotExist) {
			res.Details["runtimeRecordError"] = recordErr.Error()
		}
		return res
	}
	current, err := serveridentity.Read(aiHome)
	if err != nil || current != record {
		res.Summary = fmt.Sprintf("AIH responds at %s; its listener record changed during the check", baseURL)
		return res
	}
	if err := record.Verify(ctx, aiHome); err != nil {
		res.Summary = fmt.Sprintf("AIH responds at %s; listener ownership unverified: %v", baseURL, err)
		return res
	}
	version := strings.TrimSpace(health.Version)
	if version == "" && record.SHA256 != "" {
		if receipt, err := distributioninstall.ReadReceipt(aiHome); err == nil && strings.EqualFold(receipt.BinarySHA256, record.SHA256) {
			version = strings.TrimSpace(receipt.ReleaseVersion)
		}
	}
	res.Status = StatusPass
	res.Remediation = ""
	res.Details["version"] = version
	res.Details["pid"] = record.PID
	res.Summary = fmt.Sprintf("reachable at %s (HTTP %d) pid=%d", baseURL, resp.StatusCode, record.PID)
	if version != "" {
		res.Summary += " version=" + version
	}
	return res
}

func checkResidentServices(ctx context.Context, aiHome, hostHome string, lookupEnv func(string) (string, bool)) CheckResult {
	serverLabel := autostart.DefaultLabel
	if envLabel, ok := lookupEnv("AIH_AUTOSTART_LABEL"); ok && strings.TrimSpace(envLabel) != "" {
		serverLabel = strings.TrimSpace(envLabel)
	}
	roles := []struct {
		role  autostart.ServiceRole
		label string
	}{
		{autostart.RoleServer, serverLabel},
		{autostart.RoleConnector, autostart.ConnectorLabel},
		{autostart.RoleClipboard, autostart.ClipboardLabel},
	}

	details := make(map[string]any, len(roles))
	var summaries []string
	var remediations []string
	status := StatusPass

	for _, item := range roles {
		var st autostart.Status
		err := ctx.Err()
		if err == nil {
			st, err = autostart.StatusFor(ctx, autostart.Options{
				Label:    item.label,
				Home:     aiHome,
				HostHome: hostHome,
			})
		}
		if err == nil {
			err = ctx.Err()
		}
		if err != nil {
			status = StatusWarn
			details[string(item.role)] = map[string]any{
				"state": "unknown",
				"error": err.Error(),
			}
			summaries = append(summaries, fmt.Sprintf("%s=unknown(query-unavailable)", item.role))
			remediations = append(remediations, fmt.Sprintf("Retry `aih server autostart status --role %s --json` with sufficient time and service-manager access.", item.role))
			continue
		}
		details[string(item.role)] = st
		state := "not-installed"
		if st.Installed && st.Loaded {
			state = "running"
		} else if st.Installed {
			state = "installed-stopped"
		}
		labelText := fmt.Sprintf("%s=%s(%s)", item.role, state, st.Backend)
		if st.PID > 0 {
			labelText += fmt.Sprintf("[pid=%d]", st.PID)
		}
		summaries = append(summaries, labelText)
		if st.Installed && st.LingerEnabled != nil && !*st.LingerEnabled {
			status = StatusWarn
			if st.Remediation != "" {
				remediations = append(remediations, st.Remediation)
			}
		} else if item.role == autostart.RoleServer && st.Installed && !st.Loaded {
			status = StatusWarn
			remediations = append(remediations, "AIH server service is installed but not loaded; start it with `aih server autostart restart`.")
		}
	}

	res := CheckResult{
		ID:       "server.autostart",
		Category: "server",
		Name:     "Autostart & Resident Services",
		Status:   status,
		Summary:  strings.Join(summaries, ", "),
		Details:  details,
	}
	if len(remediations) > 0 {
		res.Remediation = strings.Join(dedupeStrings(remediations), "; ")
	}
	return res
}

func checkNetworkFabricDB(ctx context.Context, aiHome string) CheckResult {
	dbPath := filepath.Join(aiHome, "network-fabric", "identity.db")
	res := CheckResult{
		ID:       "network.identity_db",
		Category: "network",
		Name:     "Network Fabric Identity DB",
		Status:   StatusPass,
		Details:  map[string]any{"path": dbPath},
	}
	info, err := os.Lstat(dbPath)
	if errors.Is(err, os.ErrNotExist) {
		res.Summary = "not initialized (no network-fabric/identity.db present)"
		return res
	}
	if err != nil {
		res.Status = StatusFail
		res.Summary = fmt.Sprintf("unable to stat identity DB: %v", err)
		res.Remediation = "Verify permissions on AIH_HOME/network-fabric/identity.db."
		return res
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		res.Status = StatusFail
		res.Summary = "identity.db is not a regular file"
		res.Remediation = "Replace symlink or non-regular file with a verified identity.db backup."
		return res
	}
	check, checkErr := drbackup.QuickCheckSQLite(ctx, dbPath)
	if checkErr != nil || !strings.EqualFold(check, "ok") {
		res.Status = StatusFail
		res.Summary = fmt.Sprintf("PRAGMA quick_check failed: %q (%v)", check, checkErr)
		res.Remediation = "Stop all Fabric owners and restore network-fabric/identity.db from a verified DR snapshot (`aih backup restore-snapshot`)."
		return res
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		res.Status = StatusWarn
		res.Summary = fmt.Sprintf("PRAGMA quick_check=ok, permissions too broad (%#o)", info.Mode().Perm())
		res.Remediation = fmt.Sprintf("Restrict identity DB permissions: chmod 0600 %s", dbPath)
		return res
	}
	res.Summary = fmt.Sprintf("present, size=%d B, PRAGMA quick_check=ok", info.Size())
	return res
}

func checkClipboardCertificates(aiHome string, lookupEnv func(string) (string, bool)) CheckResult {
	res := CheckResult{
		ID:       "network.certificates",
		Category: "network",
		Name:     "Clipboard E2EE TLS Certificates",
		Status:   StatusPass,
	}
	candidates := make([]string, 0, 8)
	for _, key := range []string{"AIH_CLIPBOARD_CA_CERT", "AIH_CLIPBOARD_LEAF_CERT"} {
		if val, ok := lookupEnv(key); ok && strings.TrimSpace(val) != "" {
			candidates = append(candidates, strings.TrimSpace(val))
		}
	}
	for _, dir := range []string{
		filepath.Join(aiHome, "network-fabric"),
		filepath.Join(aiHome, "network-fabric", "certs"),
	} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			lower := strings.ToLower(entry.Name())
			if strings.HasSuffix(lower, ".pem") || strings.HasSuffix(lower, ".crt") {
				candidates = append(candidates, filepath.Join(dir, entry.Name()))
			}
		}
	}
	candidates = dedupeStrings(candidates)

	now := time.Now()
	var checked int
	var earliest time.Time
	var earliestFile string
	var expiredFiles []string
	var criticalFiles []string
	var expiringFiles []string

	for _, file := range candidates {
		raw, err := os.ReadFile(file)
		if err != nil || len(raw) > 256*1024 {
			continue
		}
		rest := raw
		for len(rest) > 0 {
			var block *pem.Block
			block, rest = pem.Decode(rest)
			if block == nil {
				break
			}
			if block.Type != "CERTIFICATE" {
				continue
			}
			cert, parseErr := x509.ParseCertificate(block.Bytes)
			if parseErr != nil {
				continue
			}
			checked++
			if earliest.IsZero() || cert.NotAfter.Before(earliest) {
				earliest = cert.NotAfter
				earliestFile = filepath.Base(file)
			}
			rem := cert.NotAfter.Sub(now)
			switch {
			case rem <= 0:
				expiredFiles = append(expiredFiles, filepath.Base(file))
			case rem <= 24*time.Hour:
				criticalFiles = append(criticalFiles, filepath.Base(file))
			case rem <= 7*24*time.Hour:
				expiringFiles = append(expiringFiles, filepath.Base(file))
			}
		}
	}

	if checked == 0 {
		res.Summary = fmt.Sprintf("no active clipboard TLS certificates configured (monitor interval %s)", clipboarde2eeruntime.CertificateMonitorInterval)
		return res
	}
	res.Details = map[string]any{
		"checkedCertificates": checked,
		"earliestExpiry":      earliest.UTC().Format(time.RFC3339),
		"earliestFile":        earliestFile,
	}
	if len(expiredFiles) > 0 {
		res.Status = StatusFail
		res.Summary = fmt.Sprintf("%d certificate(s) expired: %s", len(expiredFiles), strings.Join(dedupeStrings(expiredFiles), ", "))
		res.Remediation = "Renew expired leaf/CA certificates atomically and send SIGHUP (or restart resident role) to reload the root CA bundle."
		return res
	}
	if len(criticalFiles) > 0 {
		res.Status = StatusWarn
		res.Summary = fmt.Sprintf("%d certificate(s) expiring within 24h (earliest %s in %s)", len(criticalFiles), earliestFile, earliest.Sub(now).Round(time.Minute))
		res.Remediation = "Rotate expiring certificate immediately; leaf PEM reloads atomically and CA bundle reloads on SIGHUP."
		return res
	}
	if len(expiringFiles) > 0 {
		res.Status = StatusWarn
		res.Summary = fmt.Sprintf("%d certificate(s) expiring within 7d (earliest %s in %s)", len(expiringFiles), earliestFile, earliest.Sub(now).Round(time.Hour))
		res.Remediation = "Schedule certificate renewal before expiry."
		return res
	}
	res.Summary = fmt.Sprintf("%d certificate(s) valid; earliest expiry %s (%s)", checked, earliest.UTC().Format("2006-01-02"), earliestFile)
	return res
}

func checkOutboundInterface() CheckResult {
	res := CheckResult{
		ID:       "network.outbound_interface",
		Category: "network",
		Name:     "Physical Outbound Network Interface",
		Status:   StatusPass,
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		res.Status = StatusWarn
		res.Summary = fmt.Sprintf("unable to enumerate network interfaces: %v", err)
		res.Remediation = "Verify host network stack and permissions."
		return res
	}
	active := make([]string, 0, 4)
	skippedVirtual := make([]string, 0, 4)
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		if network.IsProxyTUNInterface(iface.Name) {
			skippedVirtual = append(skippedVirtual, iface.Name)
			continue
		}
		addrs, aErr := iface.Addrs()
		if aErr != nil {
			continue
		}
		for _, addr := range addrs {
			var ip net.IP
			switch v := addr.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() {
				continue
			}
			if parsed, ok := netip.AddrFromSlice(ip); ok && network.IsFakeIP(parsed.Unmap()) {
				skippedVirtual = append(skippedVirtual, fmt.Sprintf("%s(%s:fake-ip)", iface.Name, parsed.Unmap().String()))
				continue
			}
			active = append(active, fmt.Sprintf("%s(%s)", iface.Name, ip.String()))
			break
		}
	}
	sort.Strings(active)
	sort.Strings(skippedVirtual)
	res.Details = map[string]any{"interfaces": active}
	if len(skippedVirtual) > 0 {
		res.Details["skippedVirtualOrFakeIP"] = skippedVirtual
	}
	if len(active) == 0 {
		res.Status = StatusWarn
		res.Summary = "no active non-loopback unicast interface detected"
		res.Remediation = "Verify physical network interface or VPN link is up for remote peers and relays."
		return res
	}
	display := active
	if len(display) > 4 {
		display = append(display[:4], fmt.Sprintf("+%d more", len(active)-4))
	}
	res.Summary = fmt.Sprintf("%d active interface(s): %s", len(active), strings.Join(display, ", "))
	return res
}

func checkPluginTrustAndPolicy(aiHome string) CheckResult {
	res := CheckResult{
		ID:       "plugins.trust_policy",
		Category: "security",
		Name:     "Plugin Trust Store & Signed-Only Policy",
		Status:   StatusPass,
	}
	enforced := pluginartifact.GlobalRequireSignedPlugins()
	store, err := plugintrust.NewTrustStore(aiHome)
	if err != nil {
		res.Status = StatusFail
		res.Summary = fmt.Sprintf("trust store unavailable: %v", err)
		res.Remediation = "Verify AIH_HOME_DIR is set to a valid writable directory."
		return res
	}
	records, err := store.ReadRecords()
	if err != nil {
		res.Status = StatusFail
		res.Summary = fmt.Sprintf("trusted-keys.json invalid: %v", err)
		res.Remediation = fmt.Sprintf("Repair or restore %s from a verified DR snapshot.", store.File())
		return res
	}
	var active, expired, revoked int
	for _, rec := range records {
		switch {
		case rec.Revoked:
			revoked++
		case rec.Expired:
			expired++
		default:
			active++
		}
	}
	res.Details = map[string]any{
		"trustStoreFile":       store.File(),
		"activeKeys":           active,
		"expiredKeys":          expired,
		"revokedKeys":          revoked,
		"requireSignedPlugins": enforced,
	}
	policyText := "optional"
	if enforced {
		policyText = "enforced (AIH_REQUIRE_SIGNED_PLUGINS=1)"
	}
	res.Summary = fmt.Sprintf("keys active=%d expired=%d revoked=%d; signed-only=%s", active, expired, revoked, policyText)

	var hints []string
	if expired > 0 || revoked > 0 {
		res.Status = StatusWarn
		hints = append(hints, "remove or rotate expired/revoked publisher keys in plugins/trusted-keys.json")
	}
	if !enforced {
		res.Status = StatusWarn
		hints = append(hints, "set AIH_REQUIRE_SIGNED_PLUGINS=1 in production to require signed plugins")
	}
	if len(hints) > 0 {
		res.Remediation = strings.Join(hints, "; ")
	}
	return res
}

func checkBusinessDatabase(ctx context.Context, aiHome string) CheckResult {
	dbPath := filepath.Join(aiHome, "aih.db")
	res := CheckResult{
		ID:       "storage.aih_db",
		Category: "storage",
		Name:     "Primary Database Integrity (aih.db)",
		Status:   StatusPass,
		Details:  map[string]any{"path": dbPath},
	}
	info, err := os.Stat(dbPath)
	if errors.Is(err, os.ErrNotExist) {
		res.Status = StatusWarn
		res.Summary = "aih.db not created yet"
		res.Remediation = "Start AIH server or run `aih install` to initialize aih.db."
		return res
	}
	if err != nil {
		res.Status = StatusFail
		res.Summary = fmt.Sprintf("unable to access aih.db: %v", err)
		res.Remediation = "Check ownership and read permissions on AIH_HOME/aih.db."
		return res
	}
	res.Details["sizeBytes"] = info.Size()
	qcCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	check, checkErr := drbackup.QuickCheckSQLite(qcCtx, dbPath)
	if errors.Is(ctx.Err(), context.Canceled) {
		res.Status = StatusWarn
		res.Summary = "database integrity check canceled; integrity not verified"
		res.Remediation = "Retry aih doctor when ready; cancellation is not evidence of database corruption."
		return res
	}
	if checkErr != nil && (errors.Is(checkErr, context.DeadlineExceeded) || strings.Contains(strings.ToLower(checkErr.Error()), "deadline exceeded")) {
		probeCtx, probeCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer probeCancel()
		if schemaVer, probeErr := drbackup.ProbeSQLiteSchema(probeCtx, dbPath); probeErr == nil {
			res.Status = StatusWarn
			res.Summary = fmt.Sprintf("size=%.2f MiB, readable (schema_version=%d); PRAGMA quick_check timed out on large live DB", float64(info.Size())/(1<<20), schemaVer)
			res.Remediation = "Run an offline snapshot verification (`aih backup snapshot` + `aih backup verify-snapshot`) during low load."
			res.Details["schemaVersion"] = schemaVer
			return res
		}
	}
	if checkErr != nil || !strings.EqualFold(check, "ok") {
		res.Status = StatusFail
		res.Summary = fmt.Sprintf("PRAGMA quick_check failed: %q (%v)", check, checkErr)
		res.Remediation = "Stop aih-server immediately and restore aih.db from a verified snapshot (`aih backup restore-snapshot`)."
		return res
	}
	res.Summary = fmt.Sprintf("size=%.2f MiB, PRAGMA quick_check=ok", float64(info.Size())/(1<<20))
	return res
}

func checkBackupFreshness(aiHome string) CheckResult {
	res := CheckResult{
		ID:       "storage.backup_freshness",
		Category: "storage",
		Name:     "Backup & Rollback Freshness",
		Status:   StatusPass,
	}
	var latest time.Time
	var source string

	// 1. Remote backup state
	if state, err := remotebackup.ReadBackupState(aiHome); err == nil {
		for id, entry := range state.Targets {
			if ts, parseErr := time.Parse(time.RFC3339, strings.TrimSpace(entry.LastOkAt)); parseErr == nil {
				if ts.After(latest) {
					latest = ts
					source = "remote-backup:" + id
				}
			}
		}
	}
	// 2. Local DR snapshots under AIH_HOME/backups/*
	if entries, err := os.ReadDir(filepath.Join(aiHome, "backups")); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			mPath := filepath.Join(aiHome, "backups", entry.Name(), drbackup.ManifestFileName)
			raw, readErr := os.ReadFile(mPath)
			if readErr != nil || len(raw) > 512*1024 {
				continue
			}
			var m drbackup.Manifest
			if json.Unmarshal(raw, &m) == nil && m.CreatedAt.After(latest) {
				latest = m.CreatedAt
				source = "dr-snapshot:" + entry.Name()
			}
		}
	}
	// 3. Distribution install rollback points
	if points, err := distributioninstall.ListRollbackPoints(aiHome); err == nil && len(points) > 0 {
		if info, statErr := os.Stat(points[0].JournalPath); statErr == nil && info.ModTime().After(latest) {
			latest = info.ModTime().UTC()
			source = "install-rollback:" + points[0].ID
		}
	}

	if latest.IsZero() {
		res.Status = StatusWarn
		res.Summary = "no verified DR snapshot, remote backup, or rollback point found"
		res.Remediation = "Create a verified local DR snapshot with: aih backup snapshot --out <AIH_HOME>/backups/manual-$(date +%Y%m%d)"
		return res
	}
	age := time.Since(latest)
	res.Details = map[string]any{
		"latestAt": latest.UTC().Format(time.RFC3339),
		"source":   source,
		"ageHours": int(age.Hours()),
	}
	if age > 7*24*time.Hour {
		res.Status = StatusWarn
		res.Summary = fmt.Sprintf("latest backup is %d days old (%s)", int(age.Hours()/24), source)
		res.Remediation = "Refresh DR snapshot (`aih backup snapshot --out ...`) or run `aih backup run`."
		return res
	}
	res.Summary = fmt.Sprintf("fresh (%s ago via %s)", age.Round(time.Minute), source)
	return res
}

func dedupeStrings(items []string) []string {
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		if _, ok := seen[item]; ok {
			continue
		}
		seen[item] = struct{}{}
		out = append(out, item)
	}
	return out
}
