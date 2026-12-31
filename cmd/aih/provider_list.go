package main

import (
	"context"
	"fmt"
	"io"
	"strings"
)

// runProviderList 实现 aih <provider|name|glob> ls [id]：
// provider 位与 aih ls --scope / aih ls <pattern> 共用同一套选择器（精确 → 子串 → 通配符），
// 因此帮助里写的 `aih buddy ls`、`aih '*buddy*' ls` 与 `aih '*' ls` 都真实可用。
func runProviderList(ctx context.Context, providerID string, arguments []string, runtime commandRuntime) error {
	parsed, err := parseLSArguments(arguments)
	if err != nil {
		return err
	}
	if parsed.Help {
		writeProviderListUsage(runtime.stdout, providerID)
		return nil
	}
	providers, matchErr := matchLSProviders([]string{providerID}, lsProviderNames())
	if matchErr != nil {
		return matchErr
	}
	if len(parsed.Scope) > 0 {
		scopeProviders, scopeErr := matchLSProviders(parsed.Scope, lsProviderNames())
		if scopeErr != nil {
			return scopeErr
		}
		inScope := make(map[string]bool, len(scopeProviders))
		for _, provider := range scopeProviders {
			inScope[provider] = true
		}
		overlap := make([]string, 0, len(providers))
		for _, provider := range providers {
			if inScope[provider] {
				overlap = append(overlap, provider)
			}
		}
		if len(overlap) == 0 {
			return fmt.Errorf("%w: --scope %s 与 %s 不重叠", errInvalidCommand, strings.Join(parsed.Scope, " "), providerID)
		}
		providers = overlap
	}
	if len(parsed.Positional) > 0 {
		return fmt.Errorf("%w: 账号 ID 必须是正整数", errInvalidCommand)
	}
	return runLSList(ctx, runtime, lsOptions{Providers: providers, FilterID: parsed.FilterID, ProviderExplicit: true, JSON: parsed.JSON, Server: parsed.Server, SelectServer: parsed.SelectServer})
}

func writeProviderListUsage(output io.Writer, providerID string) {
	output, helpDone := ofHelpOutput(output)
	defer helpDone()
	writeLSHelp(output, paletteFor(output), "aih "+providerID+" ls")
}

func titleCase(value string) string {
	text := strings.TrimSpace(value)
	if text == "" {
		return ""
	}
	return strings.ToUpper(text[:1]) + text[1:]
}
