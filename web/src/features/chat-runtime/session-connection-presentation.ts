import type { SessionConnectionState } from '@/chat-runtime';

export interface SessionConnectionPresentation {
  readonly interactive: boolean;
  readonly label: string;
  readonly notice?: string;
}

export interface RuntimeFailurePresentation {
  readonly title: string;
  readonly description: string;
}

interface RuntimeFailureDiagnostic {
  readonly code: string;
  readonly message: string;
}

export function sessionConnectionPresentation(
  state: SessionConnectionState,
): SessionConnectionPresentation {
  return PRESENTATION_BY_STATE[state];
}

export function runtimeFailurePresentation(
  failure: RuntimeFailureDiagnostic,
): RuntimeFailurePresentation {
  const known = FAILURE_PRESENTATION_BY_CODE[failure.code];
  if (known) return known;
  const message = failure.message.trim();
  if (/^(failed to fetch|network error|networkerror when attempting to fetch resource\.?)$/i.test(message)) {
    return {
      title: '无法连接当前 AIH Server',
      description: '请检查当前设备的网络和 Server 地址，连接恢复后重试。',
    };
  }
  if (message === 'Inference service is unavailable') {
    return {
      title: '推理服务暂时不可用',
      description: '当前运行环境未能连接推理服务，请检查所选账号和网络出口后重试。',
    };
  }
  return {
    ...DEFAULT_FAILURE_PRESENTATION,
    description: message && message !== failure.code
      ? message.slice(0, 512)
      : `故障代码：${failure.code}。请检查当前 Server 后重试。`,
  };
}

const DEFAULT_FAILURE_PRESENTATION: RuntimeFailurePresentation = {
  title: 'AIH Chat Runtime 暂时不可用',
  description: '连接运行环境失败，请稍后重试。',
};

const FAILURE_PRESENTATION_BY_CODE: Readonly<Record<string, RuntimeFailurePresentation>> = {
  native_account_reauth_required: {
    title: '账号需要重新登录',
    description: '会话要用的账号凭据已过期且无法自动刷新。请在账号管理中重新登录该账号，或用其他账号新建/重绑会话。',
  },
  native_account_refresh_unavailable: {
    title: '账号凭据刷新暂不可用',
    description: '账号 OAuth 刷新暂时失败（网络或上游不可用）。请稍后重试，或临时改用其他账号。',
  },
  native_account_identity_changed: {
    title: '账号凭据已变化',
    description: '账号凭据刚被并发刷新或迁移，请重新打开该会话。',
  },
  native_credential_invalid: {
    title: '账号凭据无效',
    description: '账号凭据不完整或格式不受支持，请重新导入或登录该账号。',
  },
  native_account_disabled: {
    title: '会话绑定的账号已停用',
    description: '请在账号管理中启用原账号后重新打开，或用其他账号新建会话。',
  },
  native_account_not_found: {
    title: '找不到会话绑定的账号',
    description: '请检查原账号是否仍在当前服务器上，或用其他账号新建会话。',
  },
  chat_runtime_unauthorized: {
    title: '当前 Server 的管理凭据无效',
    description: '请在 Server 管理中更新当前设备的管理密钥后重试。',
  },
  chat_runtime_http_401: {
    title: '当前 Server 的管理凭据无效',
    description: '请在 Server 管理中更新当前设备的管理密钥后重试。',
  },
  chat_runtime_http_403: {
    title: '当前 Server 拒绝了会话访问',
    description: '请检查当前设备的管理凭据和会话访问权限后重试。',
  },
  provider_cli_not_found: {
    title: '未找到运行会话所需的 CLI',
    description: '请检查运行该会话的 AIH Server 是否可以启动对应的 CLI。',
  },
  chat_session_not_found: {
    title: '当前设备上找不到这条会话',
    description: '请核对当前设备，刷新会话列表后重新打开。',
  },
  chat_session_account_mismatch: {
    title: '会话绑定的账号已变化',
    description: '请刷新会话列表后重新打开，确认运行账号再发送。',
  },
  chat_session_identity_mismatch: {
    title: '会话与当前工作区或账号不匹配',
    description: '请从会话所属项目重新打开，或在当前工作区新建会话。',
  },
  chat_session_account_required: {
    title: 'AIH Server 需要刷新',
    description: '服务端仍在使用旧版会话协议，请重启 AIH Server 后重试。',
  },
  chat_session_execution_account_required: {
    title: '请选择运行凭据',
    description: '请选择当前 provider 可用的 OAuth 或 API Key 凭据。',
  },
  chat_execution_credential_change_conflict: {
    title: '当前会话正在运行',
    description: '请等待当前回复结束后再切换运行凭据。',
  },
  provider_runtime_not_found: {
    title: '未找到 provider CLI',
    description: '请确认当前 provider 的 CLI 已安装并可从 PATH 访问。',
  },
  provider_runtime_unhealthy: {
    title: 'Codex CLI 无法启动',
    description: 'PATH 默认的 Codex CLI 已损坏或不可执行，请修复默认安装后重试。',
  },
  chat_provider_driver_unavailable: {
    title: '当前 provider 尚不可用',
    description: 'AIH Chat Runtime 尚未注册该 provider 的原生驱动。',
  },
  codex_app_server_tmux_unavailable: {
    title: 'Codex 运行环境未就绪',
    description: '当前系统缺少可用的持久会话引擎，请完成环境配置后重试。',
  },
  codex_app_server_not_ready: {
    title: 'Codex Runtime 启动超时',
    description: 'Codex 原生运行环境未能及时就绪，请重试。',
  },
  codex_app_server_process_exited: {
    title: 'Codex CLI 无法启动',
    description: 'PATH 默认的 Codex CLI 启动后立即退出，请修复默认安装后重试。',
  },
  remote_pool_unavailable: {
    title: '远端 Codex 账号池暂时不可用',
    description: '远程 Server 的账号池正在冷却或暂时没有可用账号，请稍后重试；本机凭据不一定有问题。',
  },
};

const PRESENTATION_BY_STATE: Readonly<
  Record<SessionConnectionState, SessionConnectionPresentation>
> = {
  connecting: {
    // 连接期间不再锁住输入：消息可以先写、先回显，命令在 startTask 完成后才真正下发。
    // 这样慢快照/慢网络只影响数据到达时间，不会让整个工作区变成「操作已暂停」。
    interactive: true,
    label: '正在连接',
  },
  connected: {
    interactive: true,
    label: '实时已连接',
  },
  reconnecting: {
    interactive: false,
    label: '正在重连',
    notice: '实时连接已中断，恢复前会话操作已暂停。',
  },
  resyncing: {
    // 重同步只影响快照新鲜度，不锁输入：消息可以先写，命令等这一轮快照完成后再下发。
    interactive: true,
    label: '正在同步',
  },
};
