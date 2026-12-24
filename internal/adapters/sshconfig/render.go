package sshconfig

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	maxHosts          = 2000
	maxAliasesPerHost = 64
	maxIdentityFiles  = 16
	maxProxyJumps     = 5
)

// NormalizeHosts 清理界面输入：拆分空白/逗号分隔的别名与跳板、去空白项。
func NormalizeHosts(hosts []Host) []Host {
	normalized := make([]Host, 0, len(hosts))
	for _, host := range hosts {
		item := Host{
			ID:       strings.TrimSpace(host.ID),
			HostName: strings.TrimSpace(host.HostName),
			User:     strings.TrimSpace(host.User),
			Port:     host.Port,
		}
		for _, raw := range host.Aliases {
			for _, token := range strings.Fields(raw) {
				if token != "" {
					item.Aliases = append(item.Aliases, token)
				}
			}
		}
		for _, raw := range host.IdentityFiles {
			if token := strings.TrimSpace(raw); token != "" {
				item.IdentityFiles = append(item.IdentityFiles, token)
			}
		}
		for _, raw := range host.ProxyJump {
			trimmed := strings.TrimSpace(raw)
			if trimmed == "" {
				continue
			}
			if strings.Contains(trimmed, ",") {
				for _, part := range strings.Split(trimmed, ",") {
					if token := strings.TrimSpace(part); token != "" {
						item.ProxyJump = append(item.ProxyJump, token)
					}
				}
				continue
			}
			item.ProxyJump = append(item.ProxyJump, trimmed)
		}
		normalized = append(normalized, item)
	}
	return normalized
}

// ValidateHosts 校验可视化输入，错误消息直接面向 WebUI 用户。
func ValidateHosts(hosts []Host) error {
	if len(hosts) > maxHosts {
		return fmt.Errorf("Host 数量不能超过 %d 个", maxHosts)
	}
	for index, host := range hosts {
		label := hostLabel(host, index)
		if len(host.Aliases) == 0 {
			return fmt.Errorf("%s 至少需要一个 Host 别名", label)
		}
		if len(host.Aliases) > maxAliasesPerHost {
			return fmt.Errorf("%s 的 Host 别名不能超过 %d 个", label, maxAliasesPerHost)
		}
		for _, alias := range host.Aliases {
			if alias == "" || len(alias) > 200 || strings.ContainsAny(alias, " \t\r\n\x00") || strings.Contains(alias, "#") {
				return fmt.Errorf("%s 的 Host 别名无效（不能为空、含空白或控制字符）", label)
			}
		}
		if host.HostName != "" {
			if len(host.HostName) > 255 || hasControlOrSpace(host.HostName) {
				return fmt.Errorf("%s 的 HostName 不能包含空白或控制字符", label)
			}
		}
		if host.User != "" {
			if len(host.User) > 128 || hasControlOrSpace(host.User) {
				return fmt.Errorf("%s 的 User 不能包含空白或控制字符", label)
			}
		}
		if host.Port < 0 || host.Port > 65535 {
			return fmt.Errorf("%s 的端口必须在 1-65535 之间", label)
		}
		if len(host.IdentityFiles) > maxIdentityFiles {
			return fmt.Errorf("%s 的 IdentityFile 不能超过 %d 个", label, maxIdentityFiles)
		}
		for _, identity := range host.IdentityFiles {
			if identity == "" || len(identity) > 4096 || strings.ContainsAny(identity, "\r\n\x00") {
				return fmt.Errorf("%s 的 IdentityFile 路径无效", label)
			}
		}
		if len(host.ProxyJump) > maxProxyJumps {
			return fmt.Errorf("%s 的 ProxyJump 最多支持 %d 跳", label, maxProxyJumps)
		}
		if len(host.ProxyJump) > 1 {
			for _, jump := range host.ProxyJump {
				if strings.EqualFold(jump, "none") {
					return fmt.Errorf("%s 的 ProxyJump=none 不能与其他跳板同时存在", label)
				}
			}
		}
		for _, jump := range host.ProxyJump {
			if jump == "" || len(jump) > 300 || strings.ContainsAny(jump, " \t\r\n\x00,") {
				return fmt.Errorf("%s 的 ProxyJump 节点无效（不能含空白、逗号或控制字符）", label)
			}
		}
	}
	return nil
}

func hostLabel(host Host, index int) string {
	if len(host.Aliases) > 0 && host.Aliases[0] != "" {
		return "Host " + host.Aliases[0]
	}
	return fmt.Sprintf("第 %d 个 Host", index+1)
}

func hasControlOrSpace(value string) bool {
	for _, r := range value {
		if r <= ' ' || r == 0x7f || r == utf8.RuneError {
			return true
		}
	}
	return false
}

// Render 把提交的 Host 列表写回文档；原有注释、未知指令与 Match 段保留。
func (cfg *config) Render(hosts []Host) (string, error) {
	existing := make(map[string]*block, len(cfg.blocks))
	for _, b := range cfg.blocks {
		if b.hostBlock {
			existing[b.id] = b
		}
	}
	used := make(map[string]bool, len(hosts))
	var created []Host
	for _, host := range hosts {
		if host.ID == "" {
			created = append(created, host)
			continue
		}
		b, ok := existing[host.ID]
		if !ok || used[host.ID] {
			return "", fmt.Errorf("Host 配置项已不存在，请刷新后重试")
		}
		used[host.ID] = true
		applyHost(b, host)
	}
	kept := make([]*block, 0, len(cfg.blocks)+len(created))
	for _, b := range cfg.blocks {
		if b.hostBlock && !used[b.id] {
			continue
		}
		kept = append(kept, b)
	}
	for _, host := range created {
		kept = append(kept, newBlock(host))
	}
	cfg.blocks = kept
	return cfg.render(), nil
}

func (cfg *config) render() string {
	var lines []string
	lines = append(lines, cfg.preamble...)
	for index, b := range cfg.blocks {
		lines = append(lines, b.header)
		for _, line := range b.lines {
			lines = append(lines, line.raw)
		}
		if index < len(cfg.blocks)-1 {
			last := strings.TrimSpace(b.header)
			if len(b.lines) > 0 {
				last = strings.TrimSpace(b.lines[len(b.lines)-1].raw)
			}
			if last != "" {
				lines = append(lines, "")
			}
		}
	}
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\n") + "\n"
}

func applyHost(b *block, host Host) {
	if !sameStrings(b.aliases, host.Aliases) {
		b.header = "Host " + strings.Join(host.Aliases, " ")
		b.aliases = append([]string(nil), host.Aliases...)
	}
	setLines(b, lineHostName, "HostName", singleValue(host.HostName))
	setLines(b, lineUser, "User", singleValue(host.User))
	portValue := ""
	if host.Port > 0 {
		portValue = strconv.Itoa(host.Port)
	}
	setLines(b, linePort, "Port", singleValue(portValue))
	setLines(b, lineIdentityFile, "IdentityFile", host.IdentityFiles)
	proxyValue := ""
	if len(host.ProxyJump) > 0 {
		proxyValue = strings.Join(host.ProxyJump, ",")
	}
	setLines(b, lineProxyJump, "ProxyJump", singleValue(proxyValue))
}

func singleValue(value string) []string {
	if value == "" {
		return nil
	}
	return []string{value}
}

func setLines(b *block, kind lineKind, canonical string, desired []string) {
	current := make([]string, 0)
	for _, line := range b.lines {
		if line.kind == kind {
			current = append(current, line.value)
		}
	}
	if sameStrings(current, desired) {
		return
	}
	var next []blockLine
	wrote := false
	for _, line := range b.lines {
		if line.kind != kind {
			next = append(next, line)
			continue
		}
		if !wrote && len(desired) > 0 {
			indent := lineIndent(line.raw)
			for _, value := range desired {
				next = append(next, blockLine{
					kind:  kind,
					raw:   indent + canonical + " " + quoteValue(value),
					value: value,
				})
			}
			wrote = true
		}
	}
	if !wrote && len(desired) > 0 {
		indent := blockIndent(b)
		inserts := make([]blockLine, 0, len(desired))
		for _, value := range desired {
			inserts = append(inserts, blockLine{
				kind:  kind,
				raw:   indent + canonical + " " + quoteValue(value),
				value: value,
			})
		}
		next = insertBeforeTrailingBlanks(next, inserts)
	}
	b.lines = next
}

func insertBeforeTrailingBlanks(lines []blockLine, inserts []blockLine) []blockLine {
	cut := len(lines)
	for cut > 0 && strings.TrimSpace(lines[cut-1].raw) == "" {
		cut--
	}
	out := make([]blockLine, 0, len(lines)+len(inserts))
	out = append(out, lines[:cut]...)
	out = append(out, inserts...)
	out = append(out, lines[cut:]...)
	return out
}

func newBlock(host Host) *block {
	lines := make([]blockLine, 0, 6+len(host.IdentityFiles))
	add := func(kind lineKind, canonical, value string) {
		if value == "" {
			return
		}
		lines = append(lines, blockLine{
			kind:  kind,
			raw:   "  " + canonical + " " + quoteValue(value),
			value: value,
		})
	}
	add(lineHostName, "HostName", host.HostName)
	add(lineUser, "User", host.User)
	if host.Port > 0 {
		add(linePort, "Port", strconv.Itoa(host.Port))
	}
	for _, identity := range host.IdentityFiles {
		add(lineIdentityFile, "IdentityFile", identity)
	}
	if len(host.ProxyJump) > 0 {
		add(lineProxyJump, "ProxyJump", strings.Join(host.ProxyJump, ","))
	}
	return &block{
		hostBlock: true,
		header:    "Host " + strings.Join(host.Aliases, " "),
		aliases:   append([]string(nil), host.Aliases...),
		lines:     lines,
	}
}

func lineIndent(line string) string {
	end := 0
	for end < len(line) && (line[end] == ' ' || line[end] == '\t') {
		end++
	}
	if end == 0 {
		return "  "
	}
	return line[:end]
}

func blockIndent(b *block) string {
	for _, line := range b.lines {
		if strings.TrimSpace(line.raw) == "" {
			continue
		}
		return lineIndent(line.raw)
	}
	return "  "
}

func sameStrings(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}
