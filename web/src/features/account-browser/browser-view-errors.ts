type ErrorContext = 'capability' | 'runtime';

// Exact codes only: native, transport and JSON errors can contain private host details.
const messages = new Map<string, string>([
  ['browser_host_platform_unavailable', '所选 Server 尚未提供此平台的原生浏览器适配器（Windows / Linux 当前不支持）；不会回退到本机或其他 Server。'],
  ['browser_host_requires_macos14', '执行 Server 的浏览器适配器要求 macOS 14 或以上版本；不会切换到其他 Server。'],
  ['browser_host_os_version_unavailable', '无法确认执行 Server 的系统版本，请检查该 Server 后重新读取能力。'],
  ['browser_native_build_unavailable', '执行 Server 的原生窗口桥无法构建，请检查该 Server 的构建环境。'],
  ['browser_home_requires_absolute_path', '执行 Server 的浏览器资料目录配置无效，请由管理员检查目录配置。'],
  ['browser_capture_unavailable', '执行 Server 无法获取任务窗口画面，请检查窗口及录屏权限；本功能不会自动申请权限。'],
  ['browser_capture_stopped', '执行 Server 的画面采集已停止，请检查任务窗口后手动重新连接。'],
  ['browser_window_unavailable', '执行 Server 的任务窗口不可用，请检查窗口后手动重新连接。'],
  ['browser_input_permission_or_identity_lost', '执行 Server 的输入权限或任务窗口身份已失效，已停止控制；请检查后手动重新连接。'],
  ['browser_window_resized_reconnect', '执行 Server 的任务窗口尺寸已改变，请手动重新连接后继续操作。'],
  ['browser_identity_unavailable', '无法确认执行 Server 的浏览器身份，已停止操作；请检查浏览器后手动重试。'],
  ['browser_native_helper_stopped', '执行 Server 的原生窗口桥已停止，请检查该 Server 后手动重新连接。'],
  ['browser_native_event_invalid', '执行 Server 返回了无效的原生事件，已停止连接；请检查该 Server 版本。'],
  ['browser_native_event_too_large', '执行 Server 的原生事件超过大小限制，已停止连接；请检查该 Server。'],
  ['browser_native_protocol_invalid', '执行 Server 的原生窗口桥协议无效，已停止连接；请检查该 Server 版本。'],
  ['browser_browser_unavailable', '执行 Server 上的目标浏览器不可用，请检查是否已安装受支持的浏览器。'],
  ['browser_storage_unavailable', '执行 Server 无法使用浏览器资料目录，请由管理员检查目录及访问权限。'],
  ['browser_storage_unsafe', '执行 Server 的浏览器资料目录未通过安全检查，已拒绝启动；请由管理员检查目录配置。'],
  ['browser_cleanup_required', '执行 Server 的浏览器清理尚未完成，请先检查原生进程；不要重复启动。'],
  ['browser_system_permission_required', '执行 Server 缺少录屏或事件发送权限；本功能不会自动申请或修改系统权限。'],
  ['browser_surface_already_controlled', '已有窗口正在控制这个浏览器，请先关闭原连接。'],
  ['browser_frame_stale', '画面已过期，输入已暂停。'],
  ['browser_multiple_windows_not_supported', '检测到多个任务窗口，目前仅允许一个窗口。'],
  ['browser_control_backpressure', '控制链路繁忙，已安全断开。请手动重新连接；未确认操作不会自动重试。'],
  ['browser_capabilities_http_404', '所选 Server 尚未升级以提供浏览器能力查询，请升级该 Server 后重新读取；不会回退到本机。'],
  ['browser_capabilities_http_501', '所选 Server 尚未升级以提供浏览器能力查询，请升级该 Server 后重新读取；不会回退到本机。'],
  ['browser_capabilities_http_401', '所选 Server 的能力查询未通过身份认证，请检查 Server 凭据后重新读取。'],
  ['browser_capabilities_http_403', '无权读取所选 Server 的浏览器能力，请检查 Server 授权后重新读取。'],
  ['browser_capabilities_invalid', '所选 Server 返回的能力信息无效，请检查 Server 版本后重新读取。'],
  ['browser_connection_failed', '无法连接所选 Server 的浏览器，请检查该 Server 后手动重试。'],
  ['browser_stream_timeout', '与执行 Server 的画面连接已超时，请检查网络后手动重新连接。'],
  ['browser_stream_unavailable', '执行 Server 的画面流不可用，请检查该 Server 后手动重试。'],
  ['browser_stream_deadline_unavailable', '执行 Server 的画面流不支持写入超时，已拒绝远程控制；请检查该 Server 版本。'],
  ['browser_account_scope_unavailable', '登录任务已结束，无法打开授权浏览器。'],
  ['browser_session_not_found', '会话已不存在，刷新列表即可。'],
  ['browser_session_busy', '浏览器尚未退出，会话未删除；请稍后重试。'],
  ['browser_session_delete_failed', '删除会话失败，请稍后重试。'],
  ['browser_session_delete_timeout', '等待浏览器退出超时，会话未删除。'],
  ['browser_account_scope_required', '当前登录任务缺少账号绑定，无法打开账号资料浏览器；请重新发起登录。'],
  ['invalid_browser_scope', '浏览器请求范围无效，请重新打开授权页面。'],
  ['browser_account_not_found', '所选账号在 Server 上不存在，请刷新账号列表后重试。'],
  ['browser_surface_unavailable', '执行 Server 的浏览器运行环境不可用，未返回具体原因；请查看该 Server 日志后重试。'],
  ['browser_native_helper_unavailable', '执行 Server 无法启动原生窗口桥，请检查该 Server 的原生组件后重试。'],
  ['browser_event_unavailable', '执行 Server 的浏览器事件通道不可用，请手动重新连接。'],
  ['browser_screen_permission_required', '执行 Server 缺少录屏权限；本功能不会自动申请或修改系统权限。'],
  ['browser_input_unavailable', '执行 Server 未提供输入能力，操作未发送。'],
  ['browser_start_required', '浏览器尚未启动，请先发送启动命令。'],
  ['browser_already_started', '浏览器已经启动，请勿重复启动。'],
  ['invalid_browser_command', '浏览器命令无效，操作未发送。'],
  ['browser_control_lease_expired', '浏览器控制会话已结束，请手动重新启动。'],
  ['browser_control_lease_invalid', '浏览器控制凭据无效，请手动重新连接。'],
  ['browser_control_lease_missing', '浏览器控制会话尚未建立，请手动重新连接。'],
  ['browser_server_changed', '执行 Server 已切换，浏览器连接已关闭。'],
  ['browser_event_invalid', '执行 Server 返回了无效的浏览器事件，已停止连接。'],
  ['browser_event_truncated', '执行 Server 的浏览器事件不完整，已停止连接。'],
  ['invalid_browser_pointer', '浏览器拒绝了指针操作，操作未发送。'],
  ['invalid_browser_scroll', '浏览器拒绝了滚动操作，操作未发送。'],
  ['invalid_browser_text', '浏览器拒绝了文字输入，操作未发送。'],
  ['invalid_browser_url', '浏览器拒绝了该网址，操作未发送。'],
  ['unsupported_browser_command', '执行 Server 不支持该浏览器命令。'],
  ['unsupported_browser_key', '执行 Server 不支持该浏览器按键。'],
  ['browser_sources_unavailable', '执行 Server 尚未提供浏览器与登录信息导入清单，请升级该 Server。'],
  ['browser_sources_invalid', '执行 Server 返回的浏览器清单无效，请检查该 Server 版本。'],
  ['browser_cookie_import_platform_unavailable', '当前执行 Server 不支持导入其他浏览器的登录信息（目前仅 macOS）。'],
  ['browser_cookie_import_permission_required', 'macOS 阻止了读取所选浏览器的资料；请确认本机 Terminal 可访问该浏览器数据（或在“完全磁盘访问权限”中允许 aih-launch）后重试。'],
  ['browser_cookie_profiles_unavailable', '执行 Server 上没有可导入的浏览器资料。'],
  ['browser_cookie_profile_unavailable', '所选浏览器资料已不存在，请重新选择要导入的资料。'],
  ['browser_cookie_source_busy', '无法读取所选浏览器的 Cookie 数据库，请关闭该浏览器后重试。'],
  ['browser_cookie_keychain_denied', 'macOS 拒绝提供所选浏览器的钥匙串密钥；请在系统提示中允许后重试。'],
  ['browser_cookie_import_failed', '导入登录信息失败，浏览器已启动但未恢复登录状态。'],
  ['browser_tabs_permission_required', 'macOS 限制了执行 Server 读取其他浏览器的标签页；请在“系统设置 → 隐私与安全性 → 自动化”中允许 aih-launch 控制 Chrome / Edge，然后重试。'],
  ['browser_tabs_unavailable', '无法读取所选浏览器的标签页；请确认该浏览器正在运行。'],
  ['browser_import_busy', '已有一次导入正在进行，请稍候再试。'],
  ['browser_import_navigation_failed', '登录信息已导入，但所选页面未能打开；请手动输入网址。'],
  ['browser_session_limit', '同时打开的浏览器实例已达上限，请先关闭一个标签页或窗口。'],
  ['browser_window_resize_failed', '执行 Server 无法调整浏览器窗口大小，已保留当前画面。'],
  ['invalid_browser_resize', '请求的浏览器窗口尺寸无效，已保留当前画面。'],
  ['browser_fingerprint_busy', '浏览器正在运行，无法重置指纹；请先休眠该标签页。'],
  ['browser_proxy_unavailable', '所选代理出口当前不可用，已拒绝以直连启动；请重试或换一个节点。'],
  ['browser_fingerprint_unavailable', '执行 Server 暂不支持读取或重置指纹。'],
  ['browser_fingerprint_invalid', '执行 Server 返回的指纹信息无效。'],
  ['browser_fingerprint_apply_failed', '指纹未能应用到浏览器，已使用该资料的真实指纹继续运行。'],
  ['browser_fingerprint_http_409', '浏览器正在运行，无法重置指纹；请先休眠该标签页。'],
  ['browser_import_file_too_large', 'Cookie 文件过大（上限 32MB）。'],
  ['invalid_browser_import_file', '所选文件不是有效的 Cookies 数据库。'],
  ['invalid_browser_url', '所选页面地址无效。'],
  ['browser_import_unavailable', '执行 Server 当前没有可注入 Cookie 的浏览器，请先启动浏览器。'],
]);

// Status-only failures keep the HTTP status transport detail but must never
// degrade to the "Server unavailable" fallback when the cause is a local lease
// conflict, an expired login job or an outdated Server.
function httpStatusMessage(code: string): string | undefined {
  const match = /^browser_(capabilities|stream|command|sources|resume|tabs|fingerprint|import)_http_(\d{3})$/.exec(code);
  if (!match) return undefined;
  const scope = match[1];
  const status = Number(match[2]);
  const service = scope === 'capabilities'
    ? '能力查询'
    : scope === 'command'
      ? '控制命令'
      : scope === 'sources'
        ? '浏览器清单查询'
        : scope === 'resume'
          ? '会话恢复查询'
          : scope === 'tabs'
            ? '标签页查询'
            : scope === 'fingerprint'
              ? '指纹查询'
              : scope === 'import'
                ? '资料导入'
                : '画面连接';
  if (status === 401) return `执行 Server 的${service}未通过身份认证，请检查 Server 凭据后重试。`;
  if (status === 403) return `无权使用所选 Server 的${service}，请检查 Server 授权后重试。`;
  if (status === 404 || status === 501) {
    return `所选 Server 尚未升级以支持${service}，请升级该 Server 后重试；不会回退到本机。`;
  }
  if (status === 409) {
    return scope === 'stream'
      ? '已有窗口正在控制这个浏览器，请先关闭原连接后再启动。'
      : '浏览器状态与请求冲突，请关闭原连接后手动重试。';
  }
  if (status === 410) return '浏览器控制会话已结束，请手动重新启动。';
  if (status === 429) return '浏览器控制链路繁忙，请稍后手动重试。';
  if (status === 502 || status === 503 || status === 504) {
    return `执行 Server 的${service}暂时不可用（HTTP ${status}），请稍后手动重试。`;
  }
  return `执行 Server 的${service}失败（HTTP ${status}），请检查该 Server 后手动重试。`;
}

export function browserViewErrorMessage(failure: unknown, context: ErrorContext = 'runtime'): string {
  const code = typeof failure === 'string' ? failure : failure instanceof Error ? failure.message : '';
  return messages.get(code) || httpStatusMessage(code) || (context === 'capability'
    ? '无法读取所选 Server 的浏览器能力，请检查连接后重新读取；不会回退到本机。'
    : '执行 Server 的浏览器暂不可用，请检查该 Server 后手动重试。');
}
