package codexwire

import "github.com/madou1217/ai_home/internal/transport/http/inferenceapi"

// MaxRequestBytes 是 Codex 线协议（HTTP 与 WebSocket）的单请求上限。
//
// 与其它推理入口共用 inferenceapi.MaxRequestBodyBytes：长会话会带上解码后
// 才移除的加密推理，按单个用户回合的大小设限会误拒可续接历史。线上字节与
// 解压后的表示都受同一个上限约束。
const MaxRequestBytes int64 = inferenceapi.MaxRequestBodyBytes
