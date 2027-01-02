package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
)

const proxyPoolUsage = "aih proxy pool [--pool-id 池ID] [--query 节点ID或关键词] [--page 页码] [--json]"

// Read the same projection as WebUI; never read local subscriptions for a
// remote manager, take a lease, change a selection or start the core here.
func runProxyPool(ctx context.Context, args []string, runtime commandRuntime) error {
	flags := flag.NewFlagSet("proxy pool", flag.ContinueOnError)
	ofFlagUsage(flags, "")
	flags.SetOutput(io.Discard)
	pool := flags.String("pool-id", "", "按稳定池 ID 筛选")
	query := flags.String("query", "", "按节点 ID、名称、协议或地址查询")
	page := flags.Int("page", 1, "页码")
	asJSON := flags.Bool("json", false, "输出 JSON")
	err := flags.Parse(args)
	if errors.Is(err, flag.ErrHelp) {
		_, err := fmt.Fprintln(runtime.stdout, proxyPoolUsage+"\n只读查询代理池和节点归属；每页 50 个节点。筛选不改变全局出口。")
		return err
	}
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "pool-id" && strings.TrimSpace(*pool) == "" {
			err = errors.New("empty pool id")
		}
	})
	if err != nil || flags.NArg() != 0 || *page < 1 || strings.HasPrefix(*pool, "--") {
		return fmt.Errorf("%w: 用法: %s", errInvalidCommand, proxyPoolUsage)
	}
	client, err := managementProxyClient(runtime)
	if err != nil {
		return err
	}
	view, err := client.PoolPage(ctx, strings.TrimSpace(*pool), strings.TrimSpace(*query), *page)
	if err != nil {
		return err
	}
	out := runtime.stdout
	if *asJSON {
		return json.NewEncoder(out).Encode(view)
	}
	if handled, wbErr := runProxyPoolWorkbench(ctx, runtime, view); handled {
		return wbErr
	}
	if renderProxyPoolHUD(runtime, view) {
		return nil
	}
	if !view.Available {
		fmt.Fprintln(out, "代理池暂无节点")
	} else if view.Status == nil || !view.Status.Ready {
		fmt.Fprintln(out, "内核未运行，仅显示配置")
	} else if view.Status.ActiveNodeID == "" {
		fmt.Fprintln(out, "全局出口：未选定")
	} else {
		fmt.Fprintf(out, "全局出口：%s · %s\n", displayEgressName(view.Status.ActiveNodeLabel), displayEgressName(view.Status.ActiveNodeID))
	}
	if s := view.Status; s != nil && s.Ready && s.LaneCount != nil && s.LaneSlots != nil {
		fmt.Fprintf(out, "全局车道：%d/%d\n", *s.LaneCount, *s.LaneSlots)
		for _, issue := range []struct {
			label string
			refs  []string
		}{
			{"等待车道（已保存，未生效）", s.LaneOverflowAccounts},
			{"会话车道减少", s.ReducedSessionAccounts},
			{"临时共享", s.SharedFallbackAccounts},
		} {
			if len(issue.refs) > 0 {
				fmt.Fprintf(out, "%s：%d 个账号", issue.label, len(issue.refs))
				for _, ref := range issue.refs {
					fmt.Fprintf(out, " · %s", displayEgressName(ref))
				}
				fmt.Fprintln(out)
			}
		}
	}
	labels := make(map[string]string, len(view.Pools))
	for _, p := range view.Pools {
		label := displayEgressName(p.Name)
		if p.GroupName != "" {
			label = displayEgressName(p.GroupName) + " / " + label
		}
		if !p.Enabled {
			label += "（已停用）"
		}
		labels[p.ID] = label
		fmt.Fprintf(out, "池 %s · %s · %d 个节点\n", displayEgressName(p.ID), label, p.NodeCount)
	}
	if pg := view.Pagination; pg != nil {
		fmt.Fprintf(out, "匹配 %d 个节点 · 第 %d/%d 页\n", pg.Total, pg.Page, pg.PageCount)
	}
	for _, n := range view.Nodes {
		var names []string
		for _, id := range n.PoolIDs {
			names = append(names, labels[id])
		}
		state := ""
		if n.Blocked {
			state = " · 全局拦截"
		} else if n.Cooling {
			state = " · 冷却中"
		}
		fmt.Fprintf(out, "%s · %s%s · 所属池 %d：%s\n", displayEgressName(n.ID), displayEgressName(n.Label), state, len(names), strings.Join(names, "、"))
	}
	return nil
}
