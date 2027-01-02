package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/madou1217/ai_home/core/providers"
	"github.com/madou1217/ai_home/internal/runtime/nativeresources"
)

// `aih provider <capabilities|doctor|ls>`：Provider 目录与原生资源边界。
//
// 旧入口的 caps/doctor 只是同一份 doctor 探测的两种视图；Go 的
// nativeresources.Report 已经是这两者的唯一事实来源，因此不再保留两套探测。
// `ls` 仍与账号列表分开：它回答「有哪些 Provider、各多少账号、有没有原生 CLI」。

const providerCommandUsage = `Usage: aih provider <capabilities|doctor|ls|models> [--json]

  models <provider> [accountID|accountRef] [--json]  Read cached Server models
  capabilities [--json]  Show every provider resource boundary and imported-host gap
  doctor [--json]        Add local runtime availability and managed-resource state
  ls [pattern...]        List providers with account counts and CLI availability
                         Patterns accept * and ? (quote them so the shell keeps them),
                         e.g. aih provider ls '*buddy*'
`

// runProviderCommand 执行一次 `aih provider`，arguments 含 "provider" 本身。
func runProviderCommand(ctx context.Context, arguments []string, runtime commandRuntime) error {
	rest := arguments[1:]
	if len(rest) == 0 && canRunOFWorkbench(runtime) {
		rest = []string{"capabilities"}
	}
	command := ""
	if len(rest) > 0 {
		command = strings.ToLower(strings.TrimSpace(rest[0]))
	}
	switch command {
	case "capabilities", "doctor", "ls":
	default:
		helpOut, helpDone := ofHelpOutput(runtime.stdout)
		defer helpDone()
		_, _ = fmt.Fprint(helpOut, providerCommandUsage)
		return nil
	}
	if containsArgument(rest[1:], "--help") || containsArgument(rest[1:], "-h") {
		helpOut, helpDone := ofHelpOutput(runtime.stdout)
		defer helpDone()
		_, _ = fmt.Fprint(helpOut, providerCommandUsage)
		return nil
	}
	if command == "ls" {
		return runProviderDirectory(ctx, rest[1:], runtime)
	}
	jsonOutput := containsArgument(rest[1:], "--json")
	aiHomeDir, err := resolveAIHome(runtime)
	if err != nil {
		return err
	}
	hostHomeDir, err := runtime.userHomeDir()
	if err != nil {
		return err
	}
	if override := strings.TrimSpace(readEnv(runtime.lookupEnv, "AIH_HOST_HOME")); override != "" {
		hostHomeDir = override
	}
	service, err := nativeresources.NewService(nativeresources.Config{
		AIHomeDir:   aiHomeDir,
		HostHomeDir: hostHomeDir,
		Env:         environMap(os.Environ()),
	})
	if err != nil {
		return err
	}
	report, err := service.Report(ctx)
	if err != nil {
		return err
	}
	if jsonOutput {
		encoder := json.NewEncoder(runtime.stdout)
		encoder.SetEscapeHTML(false)
		if encodeErr := encoder.Encode(report); encodeErr != nil {
			return encodeErr
		}
	} else if handled, wbErr := runProviderCapabilitiesWorkbench(ctx, runtime, command, report); handled {
		if wbErr != nil {
			return wbErr
		}
	} else {
		writeProviderDoctorText(runtime.stdout, command, report)
	}
	// 与旧入口一致：探测出现未知态时以非零退出，脚本据此发现环境问题。
	if !providerReportHealthy(report) {
		return cliExitCode{code: 1}
	}
	return nil
}

func writeProviderDoctorText(output io.Writer, command string, report nativeresources.ReportResponse) {
	if renderProviderDoctorHUD(output, command, report) {
		return
	}
	title := "capabilities"
	if command == "doctor" {
		title = "doctor"
	}
	_, _ = fmt.Fprintf(output, "Provider %s\n", title)
	for _, row := range report.Providers {
		state := func(kind string) string {
			if item, found := row.Resources[kind]; found {
				return item.State
			}
			return "unsupported"
		}
		runtimeState := "unavailable"
		if row.Runtime.Available {
			runtimeState = "available"
		}
		_, _ = fmt.Fprintf(
			output,
			"%s  runtime:%s  plugin:%s  skill:%s  mcp:%s\n",
			row.Provider, runtimeState, state("plugin"), state("skill"), state("mcp"),
		)
	}
	for _, row := range report.Hosts {
		reason := row.Reason
		if reason == "" {
			reason = "host_runtime_unavailable"
		}
		_, _ = fmt.Fprintf(output, "host/%s  %s  %s\n", row.Host, row.State, reason)
	}
}

// providerReportHealthy 与旧入口同口径：任一资源或宿主行处于未知态即不健康。
func providerReportHealthy(report nativeresources.ReportResponse) bool {
	for _, row := range report.Providers {
		for _, item := range row.Resources {
			if item.State == "unknown" {
				return false
			}
		}
	}
	for _, row := range report.Hosts {
		if row.State == "unknown" {
			return false
		}
	}
	return true
}

// runProviderDirectory 输出 Provider 目录：账号计数来自同一份账号快照。
func runProviderDirectory(ctx context.Context, arguments []string, runtime commandRuntime) error {
	catalog, err := providers.NewCatalog(providers.BuiltinManifest())
	if err != nil {
		return err
	}
	all := make([]string, 0, len(catalog.List()))
	for _, definition := range catalog.List() {
		all = append(all, definition.ID)
	}
	patterns := make([]string, 0, len(arguments))
	for _, argument := range arguments {
		if strings.HasPrefix(strings.TrimSpace(argument), "-") {
			continue
		}
		patterns = append(patterns, argument)
	}
	selected := all
	if len(patterns) > 0 {
		matched, matchErr := matchLSProviders(patterns, all)
		if matchErr != nil {
			return matchErr
		}
		selected = matched
	}
	counts := map[string]int{}
	if data, loadErr := loadLSData(ctx, runtime, lsOptions{}); loadErr == nil && data != nil {
		for _, account := range data.Accounts {
			if account == nil {
				continue
			}
			counts[strings.ToLower(strings.TrimSpace(account.Account.Provider))]++
		}
	}
	withCLI := make(map[string]bool)
	for _, name := range supportedCLINames(catalog) {
		withCLI[name] = true
	}
	totalAccounts := 0
	for _, provider := range selected {
		totalAccounts += counts[provider]
	}
	pal := staticCommandPalette(runtime.stdin, runtime.stdout)
	if pal.depth == depthNone {
		// 非 TTY / NO_COLOR：纯文本、列宽按字符数对齐，不输出任何 ANSI 序列。
		_, _ = fmt.Fprintf(runtime.stdout, "Providers (%d)\n\n", len(selected))
		for _, provider := range selected {
			count := counts[provider]
			suffix := "s"
			if count == 1 {
				suffix = ""
			}
			cliSuffix := ""
			if !withCLI[provider] {
				cliSuffix = " (no native CLI)"
			}
			padding := 20 - len(provider)
			if padding < 2 {
				padding = 2
			}
			_, _ = fmt.Fprintf(runtime.stdout, "  %s%s%d account%s%s\n", provider, strings.Repeat(" ", padding), count, suffix, cliSuffix)
		}
		_, _ = fmt.Fprintln(runtime.stdout)
		return nil
	}

	// TTY：OpenFactory 版式（顶栏 + 页头 + 卡片 + 纯文字底栏），静态打印一次退出。
	h, ok := newCLIHUD(runtime, "Provider 目录", "")
	if !ok {
		return nil
	}
	withAccounts, cliCount := 0, 0
	for _, provider := range selected {
		if counts[provider] > 0 {
			withAccounts++
		}
		if withCLI[provider] {
			cliCount++
		}
	}
	h.lines[0] = ofTopMark("Provider 目录", ofInk(pal, "●", ofGood)+fmt.Sprintf(" %d 有账号", withAccounts)+"   "+ofInk(pal, "●", ofPink)+fmt.Sprintf(" %d 个账号", totalAccounts))
	h.Lead(ofBold(pal, "Provider") + "  " + ofPill(pal, fmt.Sprintf("%d 个", len(selected)), ofPink))
	h.Lead(ofDimText(pal, fmt.Sprintf("%d 个可直接启动原生 CLI · %d 个已登录账号", cliCount, withAccounts)))
	h.Section(fmt.Sprintf("目录, %d", len(selected)), ofDimText(pal, "账号 · 原生 CLI"))
	nameW := 0
	for _, provider := range selected {
		nameW = maxInt(nameW, displayWidth(ofBrandOf(provider).name)+displayWidth(provider)+3)
	}
	nameW = minInt(nameW+2, maxInt(18, h.inner-30))
	for _, provider := range selected {
		brand := ofBrandOf(provider)
		name := ofInk(pal, brand.sign, brand.color) + " " + ofBold(pal, brand.name)
		if !strings.EqualFold(brand.name, provider) {
			name += " " + ofDimText(pal, provider)
		}
		count := counts[provider]
		countText := ofDimText(pal, "无账号")
		if count > 0 {
			countText = ofInk(pal, "●", ofGood) + " " + fmt.Sprintf("%d 个账号", count)
		}
		cli := ofPill(pal, "CLI", ofGood)
		if !withCLI[provider] {
			cli = ofDimText(pal, "仅网关")
		}
		left := ofPad(ofCut(name, nameW), nameW) + "  " + ofPad(countText, 12)
		h.Row(ofEnds(left, cli, h.inner))
	}
	h.KeycapFooter([][2]string{
		{"aih <provider> login", "添加账号"},
		{"aih provider models <p>", "模型目录"},
		{"aih ls", "账号池"},
	})
	h.WriteTo(runtime.stdout)
	return nil
}

// supportedCLINames 返回合同里声明了原生 CLI 的 Provider。
func supportedCLINames(catalog *providers.Catalog) []string {
	names := make([]string, 0)
	for _, definition := range catalog.List() {
		if definition.CLI != nil {
			names = append(names, definition.ID)
		}
	}
	sort.Strings(names)
	return names
}

func environMap(entries []string) map[string]string {
	env := make(map[string]string, len(entries))
	for _, entry := range entries {
		key, value, ok := strings.Cut(entry, "=")
		if ok && key != "" {
			env[key] = value
		}
	}
	return env
}
