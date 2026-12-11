'use strict';

const { normalizeAccountId } = require('./accounts');

function instance(account) {
  const identity = { email: account.email || '', deviceId: account.deviceId || '', pid: String(account.childPid || account.supervisorPid || '') };
  if (account.verificationUri) identity.verificationUri = account.verificationUri;
  if (account.userCode) identity.userCode = account.userCode;
  const actions = [];
  if (account.state === 'waiting_auth' || account.state === 'starting') {
    actions.push({ id: 'stop', label: '停止', confirm: true });
  } else if (!account.authenticated) actions.push({ id: 'login', label: '登录', kind: 'primary' });
  else if (!account.running) actions.push({ id: 'start', label: '启动', kind: 'primary' });
  else actions.push({ id: 'restart', label: '重启' }, { id: 'stop', label: '停止', confirm: true });
  actions.push({ id: 'logs', label: '日志' });
  if (account.authenticated) actions.push({ id: 'logout', label: '登出', kind: 'danger', confirm: true });
  actions.push({ id: 'remove', label: '删除', kind: 'danger', confirm: true });
  return {
    instanceId: account.accountId, label: account.displayName || account.accountId,
    state: account.state, online: Boolean(account.online), identity, actions,
    updatedAt: account.updatedAt || ''
  };
}

// app.instances adapts the existing account lifecycle; it does not create a
// second account store, start path, or authentication implementation.
function createRuntimeHandler(handle) {
  return async function runtime(value, config) {
    const kind = String(value.kind || 'list');
    if (kind === 'list') {
      const result = await handle({ action: 'list' }, config);
      return { instances: (result.accounts || []).map(instance), actions: [
        { id: 'create', label: '添加账号', kind: 'primary' },
        { id: 'install', label: '安装或更新运行环境', confirm: true }
      ] };
    }
    const accountId = normalizeAccountId(value.instanceId);
    if (kind === 'logs') {
      if (!accountId) return { instanceId: '', lines: ['需要有效实例标识'] };
      const result = await handle({ action: 'logs', accountId, lines: value.lines }, config);
      const lines = (result.lines || []).map(line => String(line).slice(0, 512));
      while (lines.length > 1 && lines.join('\n').length > 30000) lines.shift();
      return { instanceId: accountId, logPath: result.logPath, lines };
    }
    if (kind !== 'operate') return { ok: false, changed: false, message: '未知实例请求' };
    const action = String(value.action || '');
    if (!['create', 'install', 'login', 'start', 'stop', 'restart', 'logout', 'remove'].includes(action)) {
      return { ok: false, changed: false, message: '未声明的实例操作' };
    }
    if (!['create', 'install'].includes(action) && !accountId) {
      return { ok: false, changed: false, message: '需要有效实例标识' };
    }
    if (['install', 'stop', 'logout', 'remove'].includes(action) && value.confirmed !== true) {
      return { ok: false, changed: false, message: '此操作需要确认' };
    }
    const result = await handle({
      action: action === 'create' ? 'login' : action,
      ...(accountId ? { accountId } : {}),
      name: value.label || value.name,
      confirmed: value.confirmed === true
    }, config);
    const account = result.account;
    const ok = result.ok !== false && !account?.failure;
    return {
      ok, changed: Boolean(result.changed),
      message: result.error?.message || account?.failure || (ok ? '操作已完成' : '操作失败'),
      verificationUri: result.verificationUri || account?.verificationUri || '',
      userCode: result.userCode || account?.userCode || '',
      instance: account ? instance(account) : undefined,
      warnings: result.warnings || []
    };
  };
}

module.exports = { createRuntimeHandler };
