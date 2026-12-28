// Package effortalign 在派发到上游之前，把客户端的推理强度档位压进目标模型的档位阶梯。
//
// 动机：客户端协议与上游模型各有自己的档位语言。Claude Code 的 Messages 客户端最高只发
// max，Codex 的 Responses 客户端还认识 xhigh/ultra，而目标模型可能只有 low/high/max
// （kimi k3）或 low/medium（Codex Lite）。原样透传的后果由各家上游适配器就地处理——
// 每处各夹一次、方向还可能相反（Claude 把 xhigh 压成 max，Kimi 原样透传），最终没人说得清
// 「用户要的强度到底落实成了什么」。
//
// 本包只做协议中立的 Canonical 变换：读请求里的 reasoning 意图 + 客户端协议，按目标
// 模型的档位阶梯对齐后写回。规则本身在 core/inference（AlignReasoningEffort），
// Go 与 Node 两侧同构。
package effortalign

import (
	"errors"

	"github.com/madou1217/ai_home/core/inference"
)

// ErrInvalidDependencies 表示对齐器缺少阶梯读取端口。
var ErrInvalidDependencies = errors.New("effort 对齐器依赖无效")

// LadderReader 返回模型声明的推理强度档位（升序）。
type LadderReader interface {
	LookupReasoningEfforts(providerID string, modelID string) ([]inference.ReasoningEffort, bool)
}

// Aligner 把请求的推理强度对齐到目标模型的阶梯。
type Aligner struct {
	ladders LadderReader
}

// New 创建对齐器；ladders 为 nil 时创建的是「什么都不做」的对齐器（便于组合根按开关接线）。
func New(ladders LadderReader) *Aligner {
	return &Aligner{ladders: ladders}
}

// Apply 返回对齐后的请求。
//
// 三种情况原样返回（不改写请求，也不丢强度意图）：
//   - 没有配置阶梯读取端口，或请求没有强度意图；
//   - 目录里查不到目标模型的档位（不猜：查不到就不动，交给上游适配器按原规则处理）；
//   - 对齐结果与请求相同。
//
// 请求档位无法定序、或目标阶梯为空时，**去掉整个 reasoning 意图**：让上游按自己的默认
// 强度工作，比塞一个不存在的档位去撞 400 更好。
func (aligner *Aligner) Apply(
	request inference.Request,
	providerID inference.ProviderID,
	effectiveModel string,
) inference.Request {
	if aligner == nil || aligner.ladders == nil {
		return request
	}
	reasoning, hasReasoning := request.Reasoning()
	requested := reasoning.Effort()
	if !hasReasoning || requested == "" {
		return request
	}
	if request.HasExplicitReasoningEffort() {
		// 编排层（如 effort bindings）已按目标模型与账号解析并固定线上档位，
		// 这里再按客户端阶梯位置对齐一次会破坏显式绑定结果。
		return request
	}
	ladder, found := aligner.ladders.LookupReasoningEfforts(string(providerID), effectiveModel)
	if !found {
		return request
	}
	aligned, ok := inference.AlignReasoningEffort(
		requested,
		clientLadder(request.ClientProtocol()),
		ladder,
	)
	if !ok {
		// 目标没有档位：去掉强度意图（保留 budget/adaptive 的其它语义由 WithEffort 之外的路径承担），
		// 无法定序同理。
		return request.ReplaceReasoning(nil)
	}
	if aligned == requested {
		return request
	}
	updated, err := reasoning.WithEffort(aligned)
	if err != nil {
		return request
	}
	// 按轮强度（Anthropic 中途 system 消息）与请求级强度必须一致，否则同一轮会出现
	// 「首轮 high、后续轮 max」的漂移。
	return request.ReplaceReasoning(&updated).AlignTurnEfforts(aligned)
}

// ResolveTargetEffort 计算绑定目标档位在目标模型上的资格与线上发送值。
//
// 返回 ok=false 表示目标阶梯已知且不含 target：显式绑定要求精确命中目标阶梯，
// 不能把绑定到 xhigh 的请求静默降到 low。
//
// ultra 是 Codex 客户端别名而非线上值：资格判定仍看目标是否声明了 ultra
// （这样「只绑 ultra」只会命中声明了 ultra 的模型/账号），线上值则复用
// AlignReasoningEffort 的 ultra 收敛规则落到 max（或最强非 ultra 档）。
// ladderKnown=false（没有可用阶梯事实）时不猜缺档，除 ultra 收敛为 max 外原样发送。
func ResolveTargetEffort(
	target inference.ReasoningEffort,
	ladder []inference.ReasoningEffort,
	ladderKnown bool,
) (inference.ReasoningEffort, bool) {
	if !target.IsValid() {
		return "", false
	}
	if ladderKnown && len(ladder) > 0 {
		// 先做精确阶梯成员判定（含 ultra）：目标未声明 ultra 时不能因为 ultra 可以被
		// 客户端算法降级成 max 就放行「只绑 ultra」的连线——用户语义是 ultra 仅命中支持 ultra 的目标。
		declared := false
		for _, value := range ladder {
			if value == target {
				declared = true
				break
			}
		}
		if !declared {
			return "", false
		}
		if target == inference.ReasoningEffortUltra {
			// 资格已确认声明 ultra；线上 wire 仍需收敛为 max（或最强非 ultra 档），避免上游 400。
			wire, ok := inference.AlignReasoningEffort(target, nil, ladder)
			return wire, ok && wire != ""
		}
		return target, true
	}
	if target == inference.ReasoningEffortUltra {
		return inference.ReasoningEffortMax, true
	}
	return target, true
}

// clientLadder 返回客户端协议能表达的档位。
//
// 返回 nil 表示「不做整体位移，按目标阶梯就近对齐」——用于服务端自己合成的请求
// （例如内部工具轮次）与 Gemini 这类没有档位词汇的入口。
func clientLadder(protocol inference.ClientProtocolID) []inference.ReasoningEffort {
	switch protocol {
	case inference.ClientProtocolAnthropicMessages:
		// Anthropic Messages 的 output_config.effort 只接受这五档（见
		// internal/adapters/clientprotocol/anthropicmessages 的 decodeEffort）。
		return []inference.ReasoningEffort{
			inference.ReasoningEffortLow,
			inference.ReasoningEffortMedium,
			inference.ReasoningEffortHigh,
			inference.ReasoningEffortXHigh,
			inference.ReasoningEffortMax,
		}
	case inference.ClientProtocolOpenAIResponses, inference.ClientProtocolOpenAIChatCompletions:
		// OpenAI 系客户端认 Canonical 全阶梯（含 none/minimal/xhigh/ultra）。
		return nil
	default:
		return nil
	}
}
