//go:build linux

package netguard

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const linuxCgroupRoot = "/sys/fs/cgroup/aih-netguard"

// LinuxGuard enforces strict_proxy for a cgroup v2 process tree using an
// nftables output chain: loopback is allowed (proxy/AIH gateway/MCP), every
// other external connection from the cgroup is dropped.
//
// It requires cgroup v2 and passwordless sudo for `mkdir`, `tee`/`sh`, and
// `nft`. The process tree inherits the cgroup automatically, so child
// processes are covered without PID polling.
type LinuxGuard struct {
	options Options

	mu                             sync.Mutex
	id                             string
	cgroup                         string
	table                          string
	started                        bool
	protected                      int
	dnsBridge                      *DoHBridge
	dnsBridge6                     *DoHBridge
	ownsGroup, ownsFilter, ownsDNS bool
	redirectV4                     net.Listener
	redirectV6                     net.Listener
	redirectPort4                  uint16
	redirectPort6                  uint16
	natTable                       string
}

// NewLinuxGuard creates a Linux strict guard.
func NewLinuxGuard(options Options) (Guard, error) {
	if options.Policy.Mode != ModeStrict {
		return NewNoop(options), nil
	}
	if err := options.Policy.Validate(options.ProxyURL); err != nil {
		return nil, err
	}
	id := sanitizeID(options.InstanceID)
	if id == "" {
		return nil, errors.New("Linux strict guard 需要实例 ID")
	}
	return &LinuxGuard{
		options: options,
		id:      id,
		cgroup:  linuxCgroupRoot + "/" + id,
		table:   "aih_ng_" + id,
	}, nil
}

func (guard *LinuxGuard) Start(ctx context.Context) (err error) {
	if guard == nil {
		return errors.New("netguard: nil guard")
	}
	guard.mu.Lock()
	defer guard.mu.Unlock()
	if guard.started {
		return nil
	}
	if guard.ownsGroup || guard.ownsFilter || guard.ownsDNS || guard.natTable != "" {
		return errors.New("Linux Guard 上次清理未完成，请先核对并重试 Stop，未重新创建资源")
	}
	// Never delete an existing table/group to make room: IDs may collide
	// with another resident instance or an unconfirmed previous run.
	if err := sudoRun(ctx, "mkdir", "-p", linuxCgroupRoot); err != nil {
		return fmt.Errorf("创建 cgroup 根目录失败: %w", err)
	}
	if err := sudoRun(ctx, "mkdir", guard.cgroup); err != nil {
		return fmt.Errorf("无法独占 cgroup，未替换已有实例: %w", err)
	}
	guard.ownsGroup = true
	defer func() {
		if err != nil {
			cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			err = errors.Join(err, guard.cleanupLocked(cleanup))
		}
	}()
	if err := sudoRun(ctx, "nft", "create", "table", "inet", guard.table); err != nil {
		return fmt.Errorf("创建 nft table 失败: %w", err)
	}
	guard.ownsFilter = true
	if err := sudoRun(ctx, "nft", "add", "chain", "inet", guard.table, "output",
		"{ type filter hook output priority 0; policy accept; }"); err != nil {
		return fmt.Errorf("创建 nft chain 失败: %w", err)
	}
	path := "aih-netguard/" + guard.id
	if guard.options.Policy.DNS == DNSBridge && guard.options.ProxyURL != "" {
		if err := guard.startDNS(ctx, path); err != nil {
			return err
		}
	}
	rules := [][]string{
		{"add", "rule", "inet", guard.table, "output", "socket", "cgroupv2", "level", "2", strconv.Quote(path), "ip", "daddr", "127.0.0.0/8", "accept"},
		{"add", "rule", "inet", guard.table, "output", "socket", "cgroupv2", "level", "2", strconv.Quote(path), "ip6", "daddr", "::1", "accept"},
		{"add", "rule", "inet", guard.table, "output", "socket", "cgroupv2", "level", "2", strconv.Quote(path), "drop"},
	}
	for _, rule := range rules {
		if err := sudoRun(ctx, "nft", rule...); err != nil {
			return fmt.Errorf("安装 nft 规则失败: %w", err)
		}
	}
	if linuxTransparentEnabled() {
		if err := guard.startTransparentRedirect(ctx, path); err != nil {
			return err
		}
	}
	guard.started = true
	return nil
}

// DNS must win before the general TCP redirect (-100). Only install a
// redirect for a family with both UDP and TCP loopback listeners.
func (guard *LinuxGuard) startDNS(ctx context.Context, path string) error {
	table := guard.table + "_dns"
	if err := sudoRun(ctx, "nft", "create", "table", "inet", table); err != nil {
		return fmt.Errorf("创建 DNS nat table 失败: %w", err)
	}
	guard.ownsDNS = true
	if err := sudoRun(ctx, "nft", "add", "chain", "inet", table, "output", "{ type nat hook output priority -101; policy accept; }"); err != nil {
		return fmt.Errorf("创建 DNS nat chain 失败: %w", err)
	}
	for _, family := range []struct{ name, addr string }{{"ipv4", "127.0.0.1:0"}, {"ipv6", "[::1]:0"}} {
		bridge, err := NewDoHBridgeOn(guard.options.ProxyURL, "https://1.1.1.1/dns-query", family.addr)
		if family.name == "ipv6" && (errors.Is(err, syscall.EAFNOSUPPORT) || errors.Is(err, syscall.EADDRNOTAVAIL)) {
			continue
		}
		if err != nil {
			return fmt.Errorf("启动 %s DoH 桥失败: %w", family.name, err)
		}
		if family.name == "ipv4" {
			guard.dnsBridge = bridge
		} else {
			guard.dnsBridge6 = bridge
		}
		_, port, err := net.SplitHostPort(bridge.Addr())
		if err != nil {
			return err
		}
		for _, transport := range []string{"udp", "tcp"} {
			if err := sudoRun(ctx, "nft", "add", "rule", "inet", table, "output", "socket", "cgroupv2", "level", "2", strconv.Quote(path), "meta", "nfproto", family.name, transport, "dport", "53", "redirect", "to", ":"+port); err != nil {
				return fmt.Errorf("安装 %s %s DNS redirect 失败: %w", family.name, transport, err)
			}
		}
	}
	return nil
}

func (guard *LinuxGuard) SetProcessTree(ctx context.Context, rootPID int, pids []int) error {
	if guard == nil {
		return errors.New("netguard: nil guard")
	}
	guard.mu.Lock()
	started := guard.started
	guard.mu.Unlock()
	if !started {
		if err := guard.Start(ctx); err != nil {
			return err
		}
	}
	guard.mu.Lock()
	defer guard.mu.Unlock()
	if !guard.started {
		return errors.New("Linux Guard 已停止")
	}
	seen := make(map[int]struct{})
	for _, pid := range pids {
		if pid > 0 {
			seen[pid] = struct{}{}
		}
	}
	if rootPID > 0 {
		seen[rootPID] = struct{}{}
		for _, pid := range linuxDescendants(rootPID) {
			seen[pid] = struct{}{}
		}
	}
	if len(seen) == 0 {
		return errors.New("Linux Guard 没有可挂载的 PID")
	}
	for pid := range seen {
		// Writing a PID moves the process; descendants inherit the cgroup.
		script := "echo " + strconv.Itoa(pid) + " > " + shellQuote(guard.cgroup+"/cgroup.procs")
		if err := sudoRun(ctx, "sh", "-c", script); err != nil {
			return fmt.Errorf("将 PID %d 加入 cgroup 失败: %w", pid, err)
		}
	}
	guard.protected = len(seen)
	return nil
}

func (guard *LinuxGuard) Stop(ctx context.Context) error {
	if guard == nil {
		return nil
	}
	guard.mu.Lock()
	defer guard.mu.Unlock()
	return guard.cleanupLocked(ctx)
}

func (guard *LinuxGuard) cleanupLocked(ctx context.Context) error {
	guard.started, guard.protected = false, 0
	var problems []error
	if err := guard.stopTransparentRedirect(ctx); err != nil {
		problems = append(problems, err)
	}
	if guard.ownsDNS {
		if err := sudoRun(ctx, "nft", "delete", "table", "inet", guard.table+"_dns"); err != nil {
			problems = append(problems, fmt.Errorf("清理 DNS 表失败: %w", err))
		} else {
			guard.ownsDNS = false
		}
	}
	problems = append(problems, guard.dnsBridge.Close(), guard.dnsBridge6.Close())
	guard.dnsBridge, guard.dnsBridge6 = nil, nil
	if guard.ownsFilter {
		if err := sudoRun(ctx, "nft", "delete", "table", "inet", guard.table); err != nil {
			problems = append(problems, fmt.Errorf("清理过滤表失败: %w", err))
		} else {
			guard.ownsFilter = false
		}
	}
	if guard.ownsGroup {
		if err := sudoRun(ctx, "rmdir", guard.cgroup); err != nil {
			problems = append(problems, fmt.Errorf("清理 cgroup 失败: %w", err))
		} else {
			guard.ownsGroup = false
		}
	}
	return errors.Join(problems...)
}

// linuxDescendants returns the current process tree below root by reading
// /proc/<pid>/stat. Assigning only the root PID to a cgroup does not move
// children that already exist, so they must be added explicitly at attach time.
func linuxDescendants(root int) []int {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	children := make(map[int][]int)
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		data, err := os.ReadFile("/proc/" + entry.Name() + "/stat")
		if err != nil {
			continue
		}
		text := string(data)
		end := strings.LastIndex(text, ")")
		if end < 0 {
			continue
		}
		fields := strings.Fields(text[end+1:])
		if len(fields) < 2 {
			continue
		}
		ppid, err := strconv.Atoi(fields[1])
		if err != nil {
			continue
		}
		children[ppid] = append(children[ppid], pid)
	}
	var out []int
	queue := []int{root}
	seen := map[int]struct{}{root: {}}
	for len(queue) > 0 {
		parent := queue[0]
		queue = queue[1:]
		for _, child := range children[parent] {
			if _, exists := seen[child]; exists {
				continue
			}
			seen[child] = struct{}{}
			queue = append(queue, child)
			out = append(out, child)
		}
	}
	return out
}

func (guard *LinuxGuard) Status() GuardStatus {
	guard.mu.Lock()
	defer guard.mu.Unlock()
	status := GuardStatus{Active: guard.started && guard.protected > 0, Mode: ModeStrict, Backend: "cgroup+nftables", ProtectedPIDs: guard.protected, DNSMode: guard.options.Policy.DNS}
	if guard.dnsBridge != nil {
		status.DNSAddr = guard.dnsBridge.Addr()
	}
	return status
}

func (guard *LinuxGuard) Audit(context.Context) (Audit, error) {
	return Audit{DNSMode: guard.options.Policy.DNS, Notes: []string{"cgroup v2 output chain drops non-loopback traffic"}}, nil
}

func sudoRun(ctx context.Context, name string, args ...string) error {
	command := exec.CommandContext(ctx, "sudo", append([]string{"-n", name}, args...)...)
	output, err := command.CombinedOutput()
	if err != nil {
		message := strings.TrimSpace(string(output))
		if message != "" {
			return fmt.Errorf("%s: %s", err, message)
		}
		return err
	}
	return nil
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

func sanitizeID(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	var builder strings.Builder
	for _, character := range value {
		if (character >= 'a' && character <= 'z') || (character >= '0' && character <= '9') || character == '_' || character == '-' {
			builder.WriteRune(character)
		}
	}
	return builder.String()
}
