import type { FailedTurn, SessionProjection } from '@/chat-runtime';

export function capacityRetryAt(failure?: FailedTurn): number | undefined {
  if (!failure || failure.outcomeUnknown || failure.error.code !== 'chat_upstream_model_overloaded') return;
  const at = failure.error.retryAtMs;
  if (at && at > failure.failedAt && at - failure.failedAt <= 86_400_000) return at;
}

export function turnFailureMessage(failure: FailedTurn, now = Date.now()): string {
  if (failure.outcomeUnknown) return '本轮结果未确认，待发消息已暂停；如涉及文件或外部操作，请先核对实际结果。';
  if (failure.error.code === 'chat_upstream_model_overloaded') {
    const retryAt = capacityRetryAt(failure);
    if (!retryAt) return '当前模型暂时容量不足，请稍后重试或切换模型。';
    if (retryAt <= now) return '上次请求时模型容量不足，现在可以重试。';
    const when = new Date(retryAt);
    const day = when.toDateString() === new Date(now).toDateString() ? '' : '明天 ';
    const clock = when.toLocaleTimeString('zh-CN', { hour12: false });
    return `当前模型暂时容量不足，建议在${day}${clock} 后重试，或切换模型。`;
  }
  if (failure.error.code === 'chat_upstream_rate_limited') {
    return '上游请求已达频率限制，请稍后重试。';
  }
  switch (failure.error.code) {
    case 'chat_upstream_connection_closed':
      return '尚未收到上游响应，连接已断开。请检查网络出口后重试。';
    case 'chat_upstream_connection_reset':
      return '上游连接被重置，请稍后重试。';
    case 'chat_upstream_stream_disconnected':
    case 'chat_upstream_stream_incomplete':
    case 'chat_upstream_stream_failed':
      return '上游连接中断，回复可能不完整。';
    case 'chat_upstream_request_timeout':
      return '上游请求超时，请稍后重试。';
    case 'chat_upstream_unavailable':
      return '上游推理服务暂时不可用，请稍后重试。';
    case 'chat_gateway_account_egress_unavailable':
      return '账号绑定的网络出口不可用，请检查出口设置。';
  }
  if (failure.error.code === 'chat_runtime_unavailable' && failure.error.message === 'Inference service is unavailable') {
    return '推理服务暂时不可用，请稍后重试。';
  }
  if (failure.error.code === 'provider_cli_not_found') {
    return '运行 AIH Server 的主机未找到所选 CLI，请检查该主机的安装路径后重试。';
  }
  const diagnostic = `${failure.error.code} ${failure.error.message || ''}`;
  if (/auth_invalid|invalid_grant|invalid_authentication|reauth_required/i.test(diagnostic)) {
    return '此账号的登录凭据已失效，请重新登录后重试。';
  }
  if (/remote_pool_unavailable|no_available_account/i.test(diagnostic)) {
    return '账号池暂时不可用（正在冷却或暂无可用账号），请稍后重试；如果使用远端 Server，请检查远端配置。';
  }
  return '本轮执行失败。';
}

export function turnProgressText(projection: SessionProjection, now: number): string {
  if (!['starting', 'running', 'interrupting', 'completing', 'recovering'].includes(projection.state)) return '';
  const turn = projection.activeTurn;
  const hasOutput = projection.items.some((item) => item.turnId === turn?.turnId && (
    item.kind === 'message' ? item.detail.role === 'assistant' && Boolean(item.content?.trim())
      : ['reasoning', 'tool', 'shell', 'plan'].includes(item.kind)
  ));
  const label = projection.state === 'interrupting' ? '正在停止'
    : projection.state === 'recovering' ? '正在恢复连接'
      : projection.state === 'completing' ? '正在收尾'
        : hasOutput ? '生成中' : '等待响应';
  const seconds = turn?.startedAt === undefined ? null : Math.max(0, Math.floor((now - turn.startedAt) / 1000));
  return seconds === null ? `${label}…` : `${label} · 已用时 ${seconds} 秒`;
}
