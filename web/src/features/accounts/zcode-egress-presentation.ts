import type {
  AccountEgressApplyResult,
  AccountEgressBinding,
  AccountEgressMode,
  AccountEgressRuntimeStatus
} from '@/types';

export const ACCOUNT_EGRESS_SOURCE_LABELS: Record<AccountEgressMode, string> = {
  url: '代理地址',
  system: '系统代理',
  tun: '外部 TUN',
  pool: 'AIH 出口池',
  direct: '直连',
  ssh: 'SSH 出口'
};

const EGRESS_ERROR_LABELS: Record<string, string> = {
  invalid_ssh_proxy: 'SSH 出口引用无效，请在网络与出口中重新选择',
  egress_binding_rollback_failed: '恢复原绑定失败',
  invalid_proxy_url: '代理地址无效',
  proxy_scheme_unsupported: '只支持 HTTP(S) 与 SOCKS5 代理地址',
  zcode_native_proxy_scheme_unsupported: '该客户端只支持 HTTP(S) 代理（原生代理字段或运行环境不认 SOCKS），SOCKS5 请改用 HTTP 端口',
  system_proxy_unavailable: '未检测到可用的系统代理',
  system_proxy_scheme_unavailable: '系统代理的协议类型不被该客户端支持（该客户端只认 HTTP(S) 代理，原生代理字段或运行环境不认 SOCKS）',
  tun_inactive: '未检测到已激活的外部 TUN',
  tun_state_unknown: '无法确认外部 TUN 状态',
  account_egress_mode_retired: '节点 / 分组出口已下线，请改绑',
  proxy_unreachable: '代理出口连通性探测失败',
  not_supported: '当前平台不支持账号出口',
  unknown_egress_mode: '出口绑定模式无效',
  invalid_egress_mode: '出口模式无效',
  egress_apply_failed: '出口应用失败',
  egress_pool_not_ready: 'AIH 出口池尚未就绪（出口池只由运行中的 aih server 提供；server 未运行、池启动中或启动失败时不可用）',
  egress_pool_no_allowed_nodes: '所选节点都被该账号的上游拒绝，出口池没有可用节点',
  egress_region_denied_all_nodes: '所选节点都被该账号的上游按地区拒绝，请换节点范围或调整上游地区规则',
  egress_pool_geo_pending: '正在查询节点的真实位置，查到后自动放行允许的节点',
  egress_pool_scope_empty: '所选范围里没有节点（分组为空或节点已删除）',
  egress_pool_lane_overflow: '出口池车道已满。可释放车道，或将同范围的账号改为「共享轮换」',
  egress_pool_all_nodes_blocked: '所选节点当前均被全局拦截或正在冷却，请检查出口池中的节点状态',
  egress_pool_lane_blocked: '账号车道被拦截，请检查节点状态和上游判定',
  egress_pool_lane_not_ready: '出口池正在为该账号选择节点，稍后重试',
  egress_pool_probe_unavailable: '出口池探测入口不可用（请重启 aih server 以加载新版出口池）',
  egress_region_denied: '当前网络被该账号的上游按地区拒绝，请设置出口',
  account_egress_region_denied: '当前网络被该账号的上游按地区拒绝，请设置出口',
  no_nodes_to_probe: '没有可测试的节点',
  upstream_not_found: '找不到该上游（账号可能已停用）',
  proxy_probe_failed: '代理连通性探测失败',
  egress_binding_read_failed: '读取出口绑定失败',
  egress_unsupported_provider: '该 Provider 不支持账号出口设置',
  egress_context_missing: '出口运行上下文缺失',
  egress_resolve_failed: '解析账号出口失败',
  launch_failed: '启动桌面客户端失败',
  ssh_proxy_unavailable: 'SSH 出口不可用（隧道未建立或端点失效）',
  ssh_proxy_resolver_missing: 'SSH 出口解析服务未就绪，请重启 aih server',
  account_desktop_egress_probe_failed: '读取桌面客户端运行状态失败',
  zcode_desktop_probe_failed: '读取桌面客户端运行状态失败',
  account_desktop_egress_close_failed: '关闭运行中的桌面客户端失败',
  zcode_desktop_close_failed: '关闭运行中的桌面客户端失败'
};

export function describeEgressError(code?: string | null) {
  const key = typeof code === 'string' ? code.trim() : '';
  return EGRESS_ERROR_LABELS[key] || key || '未知错误';
}

/**
 * 与服务端 internal/adapters/agy/egress/proxyurl.go 的 ProxyURLIssueForProvider 同口径：
 * 空串返回 '' 表示合法；非空返回人类可读原因。用于表单内联提示与「保存并应用」的实时禁用。
 */
export function proxyUrlProblemForProvider(raw: string, provider: string): string {
  const value = (raw || '').trim();
  if (!value) return '请输入代理地址';
  const narrowHttp = ['zcode', 'opencode'].includes(String(provider || '').trim().toLowerCase());
  let candidate = value;
  if (!value.includes('://')) {
    if (!/^[^\s:/?#]+:\d{1,5}$/.test(value)) return '请填 host:port 或 http(s)://host:port';
    candidate = 'http://' + value;
  }
  const match = /^([a-zA-Z][a-zA-Z0-9+.-]*):\/\/(.*)$/.exec(candidate);
  if (!match) return '请填写 scheme://host:port 或 host:port 格式';
  const scheme = match[1].toLowerCase();
  if (!['http', 'https', 'socks5', 'socks5h'].includes(scheme)) return '仅支持 http / https / socks5 / socks5h（不支持 socks4）';
  if (narrowHttp && (scheme === 'socks5' || scheme === 'socks5h')) return '该客户端只支持 HTTP(S)，SOCKS5 请另开 HTTP 端口';
  let parsed: URL;
  try {
    // 统一按 http:// 解析 authority 部分，兼容 socks5h 等非 WHATWG 特殊 scheme
    parsed = new URL('http://' + match[2]);
  } catch {
    return '代理地址无效，请检查主机与端口';
  }
  if (parsed.username || parsed.password) return '不支持在代理地址中携带账号密码';
  if (!parsed.hostname) return '缺少有效主机名';
  if (parsed.port) {
    const port = Number(parsed.port);
    if (!Number.isInteger(port) || port <= 0 || port > 65535) return '端口号需在 1–65535 之间';
  }
  if ((parsed.pathname && parsed.pathname !== '/') || parsed.search || parsed.hash) {
    return '不支持附带路径、查询参数或锚点';
  }
  return '';
}

export function isRetiredEgressBinding(binding?: AccountEgressBinding | null) {
  return Boolean(binding?.retired);
}

const EGRESS_REASON_LABELS: Record<string, string> = {
  proxy_probe_timeout: '连接代理超时，出口未在限定时间内响应',
  proxy_probe_failed: '代理探测失败',
  TimeoutError: '连接超时，出口未响应',
  ECONNREFUSED: '连接被拒绝（代理端口未监听或已关闭）',
  ECONNRESET: '连接被重置（代理链路异常或被上游断开）',
  EOF: '代理连接提前中断',
  missing_proxy_url: '未提供代理地址',
  invalid_target_url: '探测目标地址无效',
  ssh_proxy_resolver_missing: '服务端缺少 SSH 出口解析能力，请重启 aih server',
  error: '网络连接异常'
};

/**
 * 把 apply.reason（probeStatus、探测错误码或底层英文报错）转成可读中文说明，
 * 不把 exec scutil 找不到命令、unset 或 Go dial 原始错误直接拼给用户。
 * 返回空串表示不附加原因（直接保留主错误文案）。
 */
export function describeApplyReason(code?: string | null, reason?: string | null): string {
  const raw = typeof reason === 'string' ? reason.trim() : '';
  const normalizedCode = typeof code === 'string' ? code.trim() : '';
  const lower = raw.toLowerCase();

  if (normalizedCode === 'system_proxy_unavailable') {
    if (!raw || raw === 'unset') {
      return '系统 HTTP/HTTPS/SOCKS 代理均未开启；请在 macOS「系统设置 → 网络 → 详细信息 → 代理」开启后重试，或改用「AIH 出口池」/「代理地址」';
    }
    if (raw === 'unsupported') {
      return '当前环境不支持读取系统代理，请改用「AIH 出口池」或「代理地址」';
    }
    if (lower.includes('executable file not found') || lower.startsWith('exec:')) {
      return '系统代理探测命令不可用（server 运行环境异常，请更新并重启 aih server）';
    }
    return '读取系统代理配置失败，请检查系统网络设置，或改用「AIH 出口池」/「代理地址」';
  }

  if (!raw) return '';
  if (normalizedCode === 'tun_state_unknown' && (raw === 'unknown' || raw === 'unset')) {
    return '未确认到生效的 TUN 路由，请确认外部代理客户端已开启 TUN/增强模式';
  }
  if (EGRESS_ERROR_LABELS[raw]) return EGRESS_ERROR_LABELS[raw];
  if (EGRESS_REASON_LABELS[raw]) return EGRESS_REASON_LABELS[raw];
  const httpMatch = /^http_(\d{3})$/i.exec(raw);
  if (httpMatch) return '代理探测返回 HTTP ' + httpMatch[1] + '（节点或上游连通性异常）';

  if (lower.includes('executable file not found') || lower.startsWith('exec:')) {
    return '系统命令不可用（运行环境 PATH 异常，请更新并重启 aih server）';
  }
  if (lower.includes('context deadline exceeded') || lower.includes('timeout') || lower.includes('timed out')) {
    return '连接超时，出口未在限定时间内响应';
  }
  if (lower.includes('connection refused')) return '连接被拒绝（代理端口未监听或已关闭）';
  if (lower.includes('connection reset')) return '连接被重置（代理链路异常）';
  if (lower.includes('no such host') || lower.includes('name or service not known')) return '代理地址域名解析失败';
  if (lower.includes('proxy authentication required')) return '代理要求身份认证（暂不支持带账号密码的代理地址）';
  if (lower.includes('network is unreachable')) return '网络不可达（本机到代理端点的网络不通）';

  // 服务端直接返回的中文说明保留；未识别的英文堆栈与 snake_case 代码不直接展示。
  if (/[\u4e00-\u9fff]/.test(raw)) return raw;
  return '';
}

export function describeApplyResult(apply: AccountEgressApplyResult | null) {
  if (!apply) return null;
  if (!apply.ok || apply.applied === false) {
    const code = typeof apply.error === 'string' ? apply.error.trim() : '';
    const rawHeadline = code ? describeEgressError(code) : '';
    const headline = code && rawHeadline === code && /^[a-z][a-z0-9_]*$/.test(code) ? '' : rawHeadline;
    const reasonText = describeApplyReason(code, apply.reason);
    const detail = (code === 'system_proxy_unavailable' && reasonText)
      ? reasonText
      : [headline, reasonText && reasonText !== headline ? reasonText : ''].filter(Boolean).join('：') || '未返回失败原因';
    if (apply.rolledBack) return { color: 'warning', label: '已回退', text: '应用失败，已恢复原绑定：' + detail };
    if (apply.rolledBack === false || apply.rollbackError) {
      const reason = apply.rollbackError ? describeEgressError(apply.rollbackError) : '请核对当前绑定';
      return { color: 'error', label: '回滚失败', text: '应用失败：' + detail + '；回滚失败：' + reason };
    }
    return { color: 'error', label: '未应用', text: '应用失败：' + detail };
  }
  if (apply.status === 'restarted') {
    return { color: 'success', label: '已重启', text: '已按当前设置重启桌面实例。' };
  }
  if (apply.status === 'cleared') {
    return { color: 'success', label: '已解除', text: '已解除账号绑定，恢复默认网络设置。' };
  }
  return { color: 'success', label: '已应用', text: '账号出口设置已应用；已启动的客户端可能需要重新启动。' };
}

export function describeRuntimeStatus(runtime?: AccountEgressRuntimeStatus | null) {
  const resolved = runtime?.resolved;
  if (!resolved) return { state: 'idle' as const, text: '未绑定出口' };
  if (!resolved.ok) return { state: 'error' as const, text: `出口不可用：${describeEgressError(resolved.error)}` };
  if (resolved.direct) {
    return resolved.source === 'tun'
      ? { state: 'ready' as const, text: '已检测到外部 TUN' }
      : { state: 'ready' as const, text: '直连：不注入账号代理，仍受系统网络设置影响' };
  }
  const label = ACCOUNT_EGRESS_SOURCE_LABELS[resolved.source as AccountEgressMode] || '外部代理';
  return { state: 'ready' as const, text: `经${label}出口` };
}
