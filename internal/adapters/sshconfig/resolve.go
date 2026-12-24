package sshconfig

import (
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/madou1217/ai_home/internal/adapters/sshremote"
)

const (
	maxIncludeDepth = 8
	maxIncludeFiles = 64
)

// ChainHop 是测试连接时实际解析出的一跳（最后一项是目标主机）。
type ChainHop struct {
	Alias        string `json:"alias"`
	Host         string `json:"host"`
	User         string `json:"user"`
	Port         int    `json:"port"`
	IdentityFile string `json:"identityFile,omitempty"`
	Target       bool   `json:"target,omitempty"`
}

// Resolved 是测试连接需要的 SSH 配置与解析后的完整链路。
type Resolved struct {
	Config sshremote.Config
	Chain  []ChainHop
}

// RuleSet 是展开 Include 后的解析规则集合，用于真实探测。
type RuleSet struct {
	blocks []*block
	home   string
}

// LoadRules 读取 ~/.ssh/config 并展开 Include（相对路径按 ~/.ssh 解析）。
func LoadRules(homeDir string) (*RuleSet, error) {
	path, err := ConfigPath(homeDir)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("读取 ~/.ssh/config 失败: %w", err)
		}
		raw = nil
	}
	expanded := expandIncludes(string(raw), homeDir, 0, map[string]bool{})
	return &RuleSet{blocks: parseRaw(expanded).blocks, home: strings.TrimSpace(homeDir)}, nil
}

func expandIncludes(raw, homeDir string, depth int, seen map[string]bool) string {
	if depth > maxIncludeDepth {
		return raw
	}
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	var out []string
	count := 0
	for _, line := range lines {
		keyword, rest := directiveParts(line)
		if !strings.EqualFold(keyword, "include") || rest == "" {
			out = append(out, line)
			continue
		}
		var included []string
		for _, pattern := range splitFields(rest) {
			for _, path := range resolveIncludePatterns(pattern, homeDir) {
				if count >= maxIncludeFiles {
					break
				}
				real, err := filepath.EvalSymlinks(path)
				if err != nil {
					real = path
				}
				if seen[real] {
					continue
				}
				content, err := os.ReadFile(path)
				if err != nil {
					continue
				}
				seen[real] = true
				count++
				included = append(included, expandIncludes(string(content), homeDir, depth+1, seen))
			}
		}
		if len(included) == 0 {
			out = append(out, line)
			continue
		}
		for _, content := range included {
			content = strings.TrimSuffix(content, "\n")
			if content != "" {
				out = append(out, strings.Split(content, "\n")...)
			}
		}
	}
	return strings.Join(out, "\n")
}

func resolveIncludePatterns(pattern, homeDir string) []string {
	pattern = unquoteValue(pattern)
	if pattern == "" {
		return nil
	}
	if strings.HasPrefix(pattern, "~/") {
		pattern = filepath.Join(homeDir, strings.TrimPrefix(pattern, "~/"))
	} else if !filepath.IsAbs(pattern) {
		pattern = filepath.Join(homeDir, ".ssh", pattern)
	}
	matches, err := filepath.Glob(pattern)
	if err != nil {
		return nil
	}
	sort.Strings(matches)
	return matches
}

// ResolveAlias 解析一个已保存（或 Include 引入）的 Host 别名。
func (rules *RuleSet) ResolveAlias(alias string) (Resolved, error) {
	alias = strings.TrimSpace(alias)
	if alias == "" {
		return Resolved{}, errors.New("请填写要测试的 Host 别名")
	}
	config, err := rules.resolveTarget(alias, nil, alias)
	if err != nil {
		return Resolved{}, err
	}
	return rules.buildResolved(config, alias, nil)
}

// ResolveDraft 解析编辑中的（尚未保存的）Host 配置，跳板机仍按当前文件查找。
func (rules *RuleSet) ResolveDraft(host Host) (Resolved, error) {
	alias := ""
	if len(host.Aliases) > 0 {
		alias = strings.TrimSpace(host.Aliases[0])
	}
	if alias == "" {
		return Resolved{}, errors.New("请先填写 Host 别名再测试")
	}
	config := hostToRemoteConfig(host, alias, rules.home)
	resolved, err := rules.buildResolved(config, alias, &host)
	if err != nil {
		return Resolved{}, err
	}
	return resolved, nil
}

// Effective 描述一个 Host 别名合并所有匹配配置块后的结果。
type effectiveHost struct {
	hostName      string
	user          string
	port          int
	identityFiles []string
	proxyJump     []string
	hasProxyJump  bool
	matched       bool
}

func (rules *RuleSet) effective(alias string) effectiveHost {
	result := effectiveHost{}
	for _, b := range rules.blocks {
		if !b.hostBlock || !hostMatches(b.aliases, alias) {
			continue
		}
		result.matched = true
		if result.hostName == "" {
			result.hostName = firstValue(b.lines, lineHostName)
		}
		if result.user == "" {
			result.user = firstValue(b.lines, lineUser)
		}
		if result.port == 0 {
			if portValue := firstValue(b.lines, linePort); portValue != "" {
				if port, err := strconv.Atoi(portValue); err == nil {
					result.port = port
				}
			}
		}
		result.identityFiles = append(result.identityFiles, lineValues(b.lines, lineIdentityFile)...)
		if !result.hasProxyJump {
			for _, line := range b.lines {
				if line.kind == lineProxyJump {
					result.proxyJump = parseProxyJump(line.value)
					result.hasProxyJump = true
					break
				}
			}
		}
	}
	return result
}

func (rules *RuleSet) resolveTarget(alias string, override *Host, label string) (sshremote.Config, error) {
	if override != nil {
		return hostToRemoteConfig(*override, label, rules.home), nil
	}
	eff := rules.effective(alias)
	return rules.effectiveToConfig(eff, alias, label), nil
}

func (rules *RuleSet) effectiveToConfig(eff effectiveHost, alias, label string) sshremote.Config {
	hostName := eff.hostName
	if hostName == "" {
		hostName = alias
	}
	port := eff.port
	if port == 0 {
		port = sshremote.DefaultPort
	}
	config := sshremote.Config{
		Host:     hostName,
		Port:     port,
		User:     eff.user,
		AuthType: sshremote.AuthAgent,
		HomeDir:  rules.home,
	}
	if len(eff.identityFiles) > 0 {
		config.AuthType = sshremote.AuthKeyFile
		config.IdentityFile = eff.identityFiles[0]
	}
	return config
}

func hostToRemoteConfig(host Host, alias, home string) sshremote.Config {
	hostName := strings.TrimSpace(host.HostName)
	if hostName == "" {
		hostName = alias
	}
	port := host.Port
	if port == 0 {
		port = sshremote.DefaultPort
	}
	config := sshremote.Config{
		Host:     hostName,
		Port:     port,
		User:     strings.TrimSpace(host.User),
		AuthType: sshremote.AuthAgent,
		HomeDir:  home,
	}
	for _, identity := range host.IdentityFiles {
		trimmed := strings.TrimSpace(identity)
		if trimmed != "" {
			config.AuthType = sshremote.AuthKeyFile
			config.IdentityFile = trimmed
			break
		}
	}
	return config
}

func (rules *RuleSet) buildResolved(target sshremote.Config, label string, override *Host) (Resolved, error) {
	var jumps []string
	if override != nil {
		jumps = append([]string(nil), override.ProxyJump...)
	} else {
		eff := rules.effective(label)
		jumps = append([]string(nil), eff.proxyJump...)
	}
	if len(jumps) == 1 && strings.EqualFold(jumps[0], "none") {
		jumps = nil
	}
	if len(jumps) > maxProxyJumps {
		return Resolved{}, fmt.Errorf("ProxyJump 最多支持 %d 跳", maxProxyJumps)
	}
	visited := map[string]bool{strings.ToLower(label): true}
	var jumpConfigs []sshremote.Config
	var hops []ChainHop
	for _, token := range jumps {
		jumpConfig, hop, err := rules.resolveJump(token, visited)
		if err != nil {
			return Resolved{}, err
		}
		jumpConfigs = append(jumpConfigs, jumpConfig)
		hops = append(hops, hop)
	}
	// sshremote 的 Config.Jump 表示「紧邻上一跳」：B,C 链路需要 target.Jump=C、C.Jump=B。
	if len(jumpConfigs) > 0 {
		prev := jumpConfigs[0]
		for index := 1; index < len(jumpConfigs); index++ {
			current := jumpConfigs[index]
			prevCopy := prev
			current.Jump = &prevCopy
			prev = current
		}
		target.Jump = &prev
	}
	displayUser := func(config sshremote.Config) string {
		if strings.TrimSpace(config.User) != "" {
			return config.User
		}
		return currentUserName()
	}
	hops = append(hops, ChainHop{
		Alias:        label,
		Host:         target.Host,
		User:         displayUser(target),
		Port:         target.Port,
		IdentityFile: target.IdentityFile,
		Target:       true,
	})
	return Resolved{Config: target, Chain: hops}, nil
}

func (rules *RuleSet) resolveJump(token string, visited map[string]bool) (sshremote.Config, ChainHop, error) {
	spec, err := parseJumpToken(token)
	if err != nil {
		return sshremote.Config{}, ChainHop{}, err
	}
	key := strings.ToLower(spec.host)
	if visited[key] {
		return sshremote.Config{}, ChainHop{}, fmt.Errorf("ProxyJump 存在循环跳板: %s", spec.host)
	}
	visited[key] = true
	eff := rules.effective(spec.host)
	hostName := eff.hostName
	if hostName == "" {
		hostName = spec.host
	}
	port := eff.port
	if spec.port > 0 {
		port = spec.port
	}
	if port == 0 {
		port = sshremote.DefaultPort
	}
	user := eff.user
	if spec.user != "" {
		user = spec.user
	}
	config := sshremote.Config{
		Host:     hostName,
		Port:     port,
		User:     user,
		AuthType: sshremote.AuthAgent,
		HomeDir:  rules.home,
	}
	if len(eff.identityFiles) > 0 {
		config.AuthType = sshremote.AuthKeyFile
		config.IdentityFile = eff.identityFiles[0]
	}
	displayUser := user
	if displayUser == "" {
		displayUser = currentUserName()
	}
	hop := ChainHop{
		Alias:        spec.host,
		Host:         hostName,
		User:         displayUser,
		Port:         port,
		IdentityFile: config.IdentityFile,
	}
	// 跳板别名自身的 ProxyJump 不在这里递归；链路只由目标 Host 的 ProxyJump 列表决定。
	return config, hop, nil
}

type jumpSpec struct {
	user string
	host string
	port int
}

func parseJumpToken(token string) (jumpSpec, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return jumpSpec{}, errors.New("ProxyJump 节点不能为空")
	}
	spec := jumpSpec{}
	rest := token
	if at := strings.LastIndex(rest, "@"); at >= 0 {
		spec.user = rest[:at]
		rest = rest[at+1:]
	}
	if strings.HasPrefix(rest, "[") {
		end := strings.Index(rest, "]")
		if end < 0 {
			return jumpSpec{}, fmt.Errorf("ProxyJump 节点格式无效: %s", token)
		}
		spec.host = rest[1:end]
		rest = rest[end+1:]
		if strings.HasPrefix(rest, ":") {
			port, err := strconv.Atoi(strings.TrimPrefix(rest, ":"))
			if err != nil || port < 1 || port > 65535 {
				return jumpSpec{}, fmt.Errorf("ProxyJump 端口无效: %s", token)
			}
			spec.port = port
		} else if rest != "" {
			return jumpSpec{}, fmt.Errorf("ProxyJump 节点格式无效: %s", token)
		}
	} else if colon := strings.LastIndex(rest, ":"); colon >= 0 && strings.Count(rest, ":") == 1 {
		spec.host = rest[:colon]
		port, err := strconv.Atoi(rest[colon+1:])
		if err != nil || port < 1 || port > 65535 {
			return jumpSpec{}, fmt.Errorf("ProxyJump 端口无效: %s", token)
		}
		spec.port = port
	} else {
		spec.host = rest
	}
	if spec.host == "" {
		return jumpSpec{}, fmt.Errorf("ProxyJump 节点缺少主机名: %s", token)
	}
	return spec, nil
}

func hostMatches(patterns []string, alias string) bool {
	positive := false
	matchedPositive := false
	for _, raw := range patterns {
		pattern := raw
		negated := strings.HasPrefix(pattern, "!")
		if negated {
			pattern = pattern[1:]
		}
		if pattern == "" {
			continue
		}
		if negated {
			positive = true
			if globMatch(pattern, alias) {
				return false
			}
			continue
		}
		matchedPositive = true
		if globMatch(pattern, alias) {
			positive = true
		}
	}
	return positive && matchedPositive
}

func globMatch(pattern, value string) bool {
	pattern = strings.ToLower(pattern)
	value = strings.ToLower(value)
	ok, err := filepath.Match(pattern, value)
	if err == nil && ok {
		return true
	}
	// filepath.Match 把路径分隔符当特殊字符；Host 别名/主机名里出现时按普通字符匹配。
	simplified := patternGlob(pattern, value)
	return simplified
}

func patternGlob(pattern, value string) bool {
	// 简单 glob：* 任意字符（含点与斜杠）、? 单字符。
	p, v := []rune(pattern), []rune(value)
	memo := make(map[int]map[int]bool)
	var match func(pi, vi int) bool
	match = func(pi, vi int) bool {
		if pi == len(p) {
			return vi == len(v)
		}
		if row, ok := memo[pi]; ok {
			if cached, found := row[vi]; found {
				return cached
			}
		} else {
			memo[pi] = map[int]bool{}
		}
		result := false
		switch p[pi] {
		case '*':
			result = match(pi+1, vi) || (vi < len(v) && match(pi, vi+1))
		case '?':
			result = vi < len(v) && match(pi+1, vi+1)
		default:
			result = vi < len(v) && p[pi] == v[vi] && match(pi+1, vi+1)
		}
		memo[pi][vi] = result
		return result
	}
	return match(0, 0)
}

func currentUserName() string {
	if current, err := user.Current(); err == nil && current.Username != "" {
		return current.Username
	}
	for _, key := range []string{"USER", "USERNAME"} {
		if value := strings.TrimSpace(os.Getenv(key)); value != "" {
			return value
		}
	}
	return ""
}
