package main

import (
	"fmt"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/harnessrun"
)

// Cached catalog facts stay intact across resize: complete IDs first, optional
// capability facts second. Missing upstream capabilities have no placeholder.
func buildModelsHUD(runtime commandRuntime, result harnessrun.ModelsList, origin *serverReadOrigin) (*cliHUD, bool) {
	provider := result.Provider
	if provider == "" {
		provider = "全部 Provider"
	}
	scope := provider
	if result.Harness != "" {
		scope = result.Harness + " / " + provider
	}
	if result.AccountRef != "" {
		scope += " / " + result.AccountRef
	}
	if origin != nil {
		scope += " · " + origin.Name
	}
	h, ok := newCLIHUD(runtime, "模型目录", scope)
	if !ok {
		return nil, false
	}
	h.Lead(h.p.dim("Server 缓存 · 只读 · 不刷新上游，不启动原生 CLI"))
	if origin != nil {
		h.KV("Server", origin.Name+" · "+origin.ProfileID, 8)
	}
	if result.AccountRef != "" {
		h.KV("作用域", h.p.dim(scope), 8)
	}
	h.Section("可见模型", fmt.Sprintf("%d 项", len(result.Data)))
	if len(result.Data) == 0 {
		h.Empty("当前范围没有可见模型。")
	} else {
		h.Block(func(view *cliHUD) {
			digits := len(fmt.Sprint(len(result.Data)))
			for index, model := range result.Data {
				if index > 0 {
					view.Row("")
				}
				prefix := fmt.Sprintf("%*d  ", digits, index+1)
				space := strings.Repeat(" ", displayWidth(prefix))
				idWidth := maxInt(1, view.inner-displayWidth(prefix))
				for i, line := range terminalWrap(model.ID, idWidth) {
					lead := space
					if i == 0 {
						lead = view.p.dim(prefix)
					}
					view.Row(lead + view.Paint(line, cliToneNeutral, true))
				}
				facts := []string{}
				if len(model.Providers) > 0 {
					facts = append(facts, "Provider "+strings.Join(model.Providers, ", "))
				}
				if model.Modalities != nil {
					if len(model.Modalities.Input) > 0 {
						facts = append(facts, "输入 "+strings.Join(model.Modalities.Input, ", "))
					}
					if len(model.Modalities.Output) > 0 {
						facts = append(facts, "输出 "+strings.Join(model.Modalities.Output, ", "))
					}
				}
				if len(model.ReasoningEfforts) > 0 {
					facts = append(facts, "推理 "+strings.Join(model.ReasoningEfforts, " / "))
				}
				for _, line := range terminalWordWrap(strings.Join(facts, " · "), idWidth) {
					view.Row(space + view.p.dim(line))
				}
			}
		})
	}
	h.KeycapFooter([][2]string{{"/", "搜索模型与能力"}, {"--json", "完整结构化目录"}})
	return h, true
}
