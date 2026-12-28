// Package nativeusage 读取 Antigravity CLI（agy）本地会话库中的模型用量。
//
// agy 把每个会话保存在 <config>/conversations/<session-uuid>.db（SQLite）：
//   - gen_metadata(idx, data)：每行是一代模型调用，data 是 protobuf 编码的
//     CortexStepGeneratorMetadata，其中 field 1 是 ChatModelMetadata：
//     field 4 usage (ModelUsageStats)：
//     field 2 input_tokens（不含缓存读）, field 3 output_tokens（含思考）,
//     field 4 cache_write_tokens, field 5 cache_read_tokens,
//     field 7 message_id, field 9 thinking_output_tokens, field 11 response_id
//     field 19 response_model / field 22 response_model_full：上游模型 ID
//     field 20 custom_metadata：request_id 等标签
//     field 2 step_indices：本代关联的 steps.idx 列表（packed varint 或裸 varint）。
//   - steps(idx, step_type, metadata)：metadata 是 CortexStepMetadata，field 1 created_at、
//     field 7 finished_generating_at、field 8 completed_at（google.protobuf.Timestamp）。
//   - trajectory_metadata_blob(data)：field 7 workspace_uris（file:// URI），用于提取 cwd。
package nativeusage

import (
	"math"
	"net/url"
	"strings"
)

// GenerationUsage 是一代模型调用的可计费 token 明细（各列互不重算）。
type GenerationUsage struct {
	GenIndex         int64
	StepIndices      []int64
	Model            string
	InputTokens      int64
	OutputTokens     int64
	CacheReadTokens  int64
	CacheWriteTokens int64
	ReasoningTokens  int64
	RequestID        string
	TimestampMS      int64
}

// PromptUsage 是一条用户输入步骤（CORTEX_STEP_TYPE_USER_INPUT = 14）。
type PromptUsage struct {
	StepIndex   int64
	TimestampMS int64
}

// StepTimes 保存一个步骤的关键时间点（毫秒）。
type StepTimes struct {
	CreatedMS   int64
	CompletedMS int64
	FinishedMS  int64
}

// EndMS 返回该步骤适合记账的完成时刻（completed → finished → created）。
func (t StepTimes) EndMS() int64 {
	if t.CompletedMS > 0 {
		return t.CompletedMS
	}
	if t.FinishedMS > 0 {
		return t.FinishedMS
	}
	return t.CreatedMS
}

// ParseGeneratorMetadata 解析 gen_metadata.data（CortexStepGeneratorMetadata）。
func ParseGeneratorMetadata(genIndex int64, data []byte) (GenerationUsage, error) {
	out := GenerationUsage{GenIndex: genIndex}
	outer, err := parseWireFields(data)
	if err != nil {
		return GenerationUsage{}, err
	}
	for _, f := range outer {
		switch f.num {
		case 2:
			if f.wire == 0 {
				out.StepIndices = append(out.StepIndices, int64(f.varint))
			} else if f.wire == 2 {
				pos := 0
				for pos < len(f.bytes) {
					v, vErr := readVarint(f.bytes, &pos)
					if vErr != nil {
						return GenerationUsage{}, vErr
					}
					out.StepIndices = append(out.StepIndices, int64(v))
				}
			}
		}
	}

	chatRaw := firstMessageField(outer, 1)
	if chatRaw == nil {
		return out, nil
	}
	chat, err := parseWireFields(chatRaw)
	if err != nil {
		return GenerationUsage{}, err
	}
	out.Model = firstStringField(chat, 19)
	if out.Model == "" {
		out.Model = firstStringField(chat, 22)
	}
	if out.Model == "" {
		out.Model = firstStringField(chat, 21)
	}
	out.Model = strings.TrimSpace(out.Model)

	for _, f := range chat {
		if f.num == 20 && f.wire == 2 {
			entry, entryErr := parseWireFields(f.bytes)
			if entryErr != nil {
				continue
			}
			if firstStringField(entry, 1) == "request_id" && out.RequestID == "" {
				out.RequestID = strings.TrimSpace(firstStringField(entry, 2))
			}
		}
	}

	usageRaw := firstMessageField(chat, 4)
	if usageRaw == nil {
		return out, nil
	}
	usage, err := parseWireFields(usageRaw)
	if err != nil {
		return GenerationUsage{}, err
	}
	var (
		input, outputTotal, cacheWrite, cacheRead, thinking uint64
	)
	for _, f := range usage {
		if f.wire != 0 {
			continue
		}
		switch f.num {
		case 2:
			input = f.varint
		case 3:
			outputTotal = f.varint
		case 4:
			cacheWrite = f.varint
		case 5:
			cacheRead = f.varint
		case 9:
			thinking = f.varint
		}
	}
	for _, f := range usage {
		if f.wire != 2 {
			continue
		}
		if f.num == 7 && len(f.bytes) > 0 {
			out.RequestID = strings.TrimSpace(string(f.bytes))
		} else if f.num == 11 && len(f.bytes) > 0 && out.RequestID == "" {
			out.RequestID = strings.TrimSpace(string(f.bytes))
		}
	}

	out.InputTokens = clampUint64(input)
	out.CacheReadTokens = clampUint64(cacheRead)
	out.CacheWriteTokens = clampUint64(cacheWrite)
	out.ReasoningTokens = clampUint64(thinking)
	// ModelUsageStats.output_tokens = thinking_output_tokens + response_output_tokens；
	// model_usage_records 的输出列与推理列互斥，所以非推理输出取差值。
	if thinking <= outputTotal {
		out.OutputTokens = clampUint64(outputTotal - thinking)
	} else {
		out.OutputTokens = 0
		out.ReasoningTokens = clampUint64(outputTotal)
	}
	return out, nil
}

// ParseStepTimes 从 steps.metadata 解析时间戳字段（秒 + 纳秒）。
func ParseStepTimes(data []byte) StepTimes {
	fields, err := parseWireFields(data)
	if err != nil || len(fields) == 0 {
		return StepTimes{}
	}
	var out StepTimes
	for _, f := range fields {
		if f.wire != 2 {
			continue
		}
		ms := parseTimestampMillis(f.bytes)
		switch f.num {
		case 1:
			if out.CreatedMS == 0 {
				out.CreatedMS = ms
			}
		case 7:
			out.FinishedMS = ms
		case 8:
			out.CompletedMS = ms
		}
	}
	return out
}

func parseTimestampMillis(data []byte) int64 {
	fields, err := parseWireFields(data)
	if err != nil {
		return 0
	}
	var sec, nsec uint64
	for _, f := range fields {
		if f.wire != 0 {
			continue
		}
		if f.num == 1 {
			sec = f.varint
		} else if f.num == 2 {
			nsec = f.varint
		}
	}
	if sec == 0 || sec > uint64(math.MaxInt64/1000-1) {
		return 0
	}
	return int64(sec)*1000 + int64(nsec/1_000_000)
}

// ParseWorkspaceCWD 从 trajectory_metadata_blob.data 提取工作目录（file:// URI）。
func ParseWorkspaceCWD(data []byte) string {
	fields, err := parseWireFields(data)
	if err != nil {
		return ""
	}
	for _, f := range fields {
		if f.num == 7 && f.wire == 2 {
			if cwd := fileURIToPath(string(f.bytes)); cwd != "" {
				return cwd
			}
		}
	}
	// 兜底：field 1 workspaces 子消息里的第一个 URI 字符串。
	for _, f := range fields {
		if f.num == 1 && f.wire == 2 {
			sub, subErr := parseWireFields(f.bytes)
			if subErr != nil {
				continue
			}
			for _, sf := range sub {
				if sf.wire == 2 {
					if cwd := fileURIToPath(string(sf.bytes)); cwd != "" {
						return cwd
					}
				}
			}
		}
	}
	return ""
}

func fileURIToPath(raw string) string {
	s := strings.TrimSpace(raw)
	if !strings.HasPrefix(s, "file://") {
		return ""
	}
	rest := strings.TrimPrefix(s, "file://")
	if i := strings.IndexByte(rest, '?'); i >= 0 {
		rest = rest[:i]
	}
	if i := strings.IndexByte(rest, '#'); i >= 0 {
		rest = rest[:i]
	}
	decoded, err := url.PathUnescape(rest)
	if err != nil || decoded == "" {
		return ""
	}
	return decoded
}

func clampUint64(v uint64) int64 {
	if v > math.MaxInt64 {
		return math.MaxInt64
	}
	return int64(v)
}
