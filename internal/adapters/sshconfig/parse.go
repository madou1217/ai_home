// Package sshconfig 解析、可视化编辑并解析 ~/.ssh/config 的可连接主机。
//
// 可视化编辑只暴露常用字段（Host 别名、HostName、User、Port、IdentityFile、
// ProxyJump）；其余指令、注释、Include 与 Match 段在保存时按原文保留。
package sshconfig

import (
	"fmt"
	"strconv"
	"strings"
)

// Directive 是配置块里一条原样保留的指令，仅用于界面展示。
type Directive struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// Host 是一个 Host 配置块的可视化视图。
type Host struct {
	ID            string      `json:"id,omitempty"`
	Aliases       []string    `json:"aliases"`
	HostName      string      `json:"hostName"`
	User          string      `json:"user"`
	Port          int         `json:"port"`
	IdentityFiles []string    `json:"identityFiles"`
	ProxyJump     []string    `json:"proxyJump"`
	Other         []Directive `json:"other,omitempty"`
}

type lineKind int

const (
	lineRaw lineKind = iota
	lineHostName
	lineUser
	linePort
	lineIdentityFile
	lineProxyJump
)

type blockLine struct {
	kind  lineKind
	raw   string
	value string
}

type block struct {
	id        string
	hostBlock bool
	header    string
	aliases   []string
	lines     []blockLine
}

type config struct {
	preamble []string
	blocks   []*block
}

func parseRaw(raw string) *config {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	if normalized == "" {
		return &config{}
	}
	lines := strings.Split(normalized, "\n")
	if strings.HasSuffix(normalized, "\n") {
		lines = lines[:len(lines)-1]
	}
	cfg := &config{}
	var current *block
	hostOrdinal := 0
	for _, line := range lines {
		line = strings.TrimSuffix(line, "\r")
		keyword, rest := directiveParts(line)
		switch strings.ToLower(keyword) {
		case "host":
			aliases := splitFields(rest)
			current = &block{
				id:        fmt.Sprintf("h%d", hostOrdinal),
				hostBlock: true,
				header:    line,
				aliases:   aliases,
			}
			hostOrdinal++
			cfg.blocks = append(cfg.blocks, current)
			continue
		case "match":
			current = &block{
				hostBlock: false,
				header:    line,
			}
			cfg.blocks = append(cfg.blocks, current)
			continue
		}
		if current == nil {
			cfg.preamble = append(cfg.preamble, line)
			continue
		}
		if current.hostBlock {
			current.lines = append(current.lines, parseBlockLine(line))
		} else {
			current.lines = append(current.lines, blockLine{kind: lineRaw, raw: line})
		}
	}
	return cfg
}

func parseBlockLine(line string) blockLine {
	keyword, rest := directiveParts(line)
	if keyword == "" {
		return blockLine{kind: lineRaw, raw: line}
	}
	value := unquoteValue(rest)
	switch strings.ToLower(keyword) {
	case "hostname":
		return blockLine{kind: lineHostName, raw: line, value: value}
	case "user":
		return blockLine{kind: lineUser, raw: line, value: value}
	case "port":
		if port, err := strconv.Atoi(value); err == nil && port >= 1 && port <= 65535 {
			return blockLine{kind: linePort, raw: line, value: value}
		}
		return blockLine{kind: lineRaw, raw: line}
	case "identityfile":
		return blockLine{kind: lineIdentityFile, raw: line, value: value}
	case "proxyjump":
		return blockLine{kind: lineProxyJump, raw: line, value: value}
	default:
		return blockLine{kind: lineRaw, raw: line}
	}
}

// directiveParts 拆分一行指令的关键字与值；注释和空行返回空关键字。
func directiveParts(line string) (string, string) {
	trimmed := strings.TrimLeft(line, " \t")
	if trimmed == "" || strings.HasPrefix(trimmed, "#") {
		return "", ""
	}
	end := len(trimmed)
	for index, r := range trimmed {
		if r == ' ' || r == '\t' || r == '=' {
			end = index
			break
		}
	}
	keyword := trimmed[:end]
	rest := strings.TrimSpace(trimmed[end:])
	if strings.HasPrefix(rest, "=") {
		rest = strings.TrimSpace(rest[1:])
	}
	return keyword, rest
}

// splitFields 按空白拆分并去掉可选的成对双引号。
func splitFields(value string) []string {
	var fields []string
	var buffer strings.Builder
	inQuotes := false
	flush := func() {
		if buffer.Len() == 0 {
			return
		}
		fields = append(fields, unquoteValue(buffer.String()))
		buffer.Reset()
	}
	for _, r := range value {
		switch r {
		case '"':
			inQuotes = !inQuotes
			buffer.WriteRune(r)
		case ' ', '\t':
			if inQuotes {
				buffer.WriteRune(r)
			} else {
				flush()
			}
		default:
			buffer.WriteRune(r)
		}
	}
	flush()
	return fields
}

func unquoteValue(value string) string {
	value = strings.TrimSpace(value)
	if len(value) >= 2 && strings.HasPrefix(value, "\"") && strings.HasSuffix(value, "\"") {
		inner := value[1 : len(value)-1]
		inner = strings.ReplaceAll(inner, `\"`, `"`)
		inner = strings.ReplaceAll(inner, `\\`, `\`)
		return inner
	}
	return value
}

func quoteValue(value string) string {
	if value == "" {
		return value
	}
	if !strings.ContainsAny(value, " \t\"#=") {
		return value
	}
	escaped := strings.ReplaceAll(value, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `"`, `\"`)
	return `"` + escaped + `"`
}

func parseProxyJump(value string) []string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil
	}
	if strings.EqualFold(trimmed, "none") {
		return []string{"none"}
	}
	var jumps []string
	for _, raw := range strings.Split(trimmed, ",") {
		if token := strings.TrimSpace(raw); token != "" {
			jumps = append(jumps, token)
		}
	}
	return jumps
}

func firstValue(lines []blockLine, kind lineKind) string {
	for _, line := range lines {
		if line.kind == kind && strings.TrimSpace(line.value) != "" {
			return strings.TrimSpace(line.value)
		}
	}
	return ""
}

func lineValues(lines []blockLine, kind lineKind) []string {
	var values []string
	for _, line := range lines {
		if line.kind == kind && strings.TrimSpace(line.value) != "" {
			values = append(values, strings.TrimSpace(line.value))
		}
	}
	return values
}

func (b *block) hosts() Host {
	host := Host{
		ID:            b.id,
		Aliases:       append([]string{}, b.aliases...),
		HostName:      firstValue(b.lines, lineHostName),
		User:          firstValue(b.lines, lineUser),
		IdentityFiles: lineValues(b.lines, lineIdentityFile),
	}
	if host.IdentityFiles == nil {
		host.IdentityFiles = []string{}
	}
	if portValue := firstValue(b.lines, linePort); portValue != "" {
		if port, err := strconv.Atoi(portValue); err == nil {
			host.Port = port
		}
	}
	for _, line := range b.lines {
		if line.kind == lineProxyJump {
			host.ProxyJump = parseProxyJump(line.value)
			break
		}
	}
	if host.ProxyJump == nil {
		host.ProxyJump = []string{}
	}
	for _, line := range b.lines {
		if line.kind != lineRaw {
			continue
		}
		keyword, rest := directiveParts(line.raw)
		if keyword == "" {
			continue
		}
		host.Other = append(host.Other, Directive{Key: keyword, Value: unquoteValue(rest)})
	}
	return host
}

// hosts 返回所有可编辑 Host 块（不含 Match 等保留段）。
func (cfg *config) hosts() []Host {
	hosts := make([]Host, 0, len(cfg.blocks))
	for _, b := range cfg.blocks {
		if b.hostBlock {
			hosts = append(hosts, b.hosts())
		}
	}
	return hosts
}

func (cfg *config) preservedSections() int {
	count := 0
	for _, b := range cfg.blocks {
		if !b.hostBlock {
			count++
		}
	}
	return count
}
