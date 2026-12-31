package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/nativeagentrun"
)

func runUsageHistoryPrune(ctx context.Context, args []string, runtime commandRuntime) error {
	for _, arg := range args {
		if isRootHelp(arg) {
			out, done := ofHelpOutput(runtime.stdout)
			fmt.Fprintln(out, "用法: aih usage history-prune [--json]\n      aih usage history-prune --apply <generation> --confirm <token> [--json]\n默认仅预览；执行只移除显式确认的非活动恢复代。")
			done()
			return nil
		}
	}
	jsonOutput := len(args) > 0 && args[len(args)-1] == "--json"
	if jsonOutput {
		args = args[:len(args)-1]
	}
	apply := len(args) == 4 && args[0] == "--apply" && args[2] == "--confirm"
	if len(args) != 0 && !apply {
		return errors.New("usage: aih usage history-prune [--json] | --apply <generation> --confirm <token> [--json]")
	}
	home, err := resolveAIHome(runtime)
	if err != nil {
		return err
	}
	bounded, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if !apply {
		report, err := nativeagentrun.PreviewHistoryPrune(bounded, home)
		if err != nil {
			return err
		}
		if jsonOutput {
			return json.NewEncoder(runtime.stdout).Encode(report)
		}
		if renderHistoryPrunePreviewHUD(runtime, report) {
			return nil
		}
		fmt.Fprintln(runtime.stdout, "Preview only; original index and authoritative records are preserved.")
		if len(report.Candidates) == 0 {
			fmt.Fprintln(runtime.stdout, "No recovery generations.")
		}
		for _, c := range report.Candidates {
			fmt.Fprintf(runtime.stdout, "%s  %s  %d bytes (%d files)\n", c.Generation, c.Status, c.LogicalBytes, c.Files)
			if c.Confirmation != "" {
				fmt.Fprintf(runtime.stdout, "  aih usage history-prune --apply %s --confirm %s\n", c.Generation, c.Confirmation)
			}
		}
		return nil
	}
	report, err := nativeagentrun.PruneHistoryGeneration(bounded, home, args[1], args[3])
	if jsonOutput {
		if e := json.NewEncoder(runtime.stdout).Encode(report); err == nil {
			err = e
		}
	} else if !renderOperationHUD(runtime, "历史代清理", "执行结果", []cliKV{{"恢复代", report.Generation}, {"移除文件", fmt.Sprint(report.RemovedFiles)}, {"逻辑字节", fmt.Sprint(report.LogicalBytes)}, {"完成", fmt.Sprint(report.Removed)}}, nil) {
		fmt.Fprintf(runtime.stdout, "Generation: %s; removed files: %d; logical bytes: %d; complete: %t\n", report.Generation, report.RemovedFiles, report.LogicalBytes, report.Removed)
	}
	return err
}
