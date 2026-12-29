import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react';
import { Form, Input, Modal, Popconfirm, Popover, Radio, Spin, Tag, Typography, message } from 'antd';
import Button from '@/components/ui/AppButton';
import InlineNote from '@/components/ui/InlineNote';
import PoolScopePicker, { type PoolSelection } from '@/features/egress-upstream/PoolScopePicker';
import { egressUpstreamAPI } from '@/features/egress-upstream/egress-upstream-api';
import { applyEgressToAccounts, egressErrorText, egressRequestError } from '@/features/egress-upstream/bulk-egress';
import { describeProbeResult, poolScopeProblem, resolvePoolScope, sameUpstreamUnbound } from '@/features/egress-upstream/egress-upstream-presentation';
import type { EgressUpstream, EgressUpstreamView } from '@/features/egress-upstream/types';
import { CloudServerOutlined, ClusterOutlined, DeploymentUnitOutlined, DesktopOutlined, InfoCircleOutlined, LinkOutlined, ThunderboltOutlined } from '@ant-design/icons';
import { history } from '@umijs/max';
import { accountsAPI, watchEgressUpstreams } from '@/services/api';
import { getAccountPrimaryLabel } from '@/features/accounts/AccountBadges';
import AccountEgressRuntimePanel from './AccountEgressRuntimePanel';
import type {
  Account,
  AccountEgressApplyResult,
  AccountEgressBinding,
  AccountEgressBindingInput,
  AccountEgressMode,
  AccountEgressResponse,
  AccountEgressRuntimeStatus
} from '@/types';
import type { AccountEgressRuntimeView } from '@/types';
import {
  describeApplyResult,
  describeEgressError,
  describeRuntimeStatus,
  isRetiredEgressBinding,
  proxyUrlProblemForProvider
} from './zcode-egress-presentation';
import './account-overlays.css';

interface AccountEgressFormValues {
  mode: AccountEgressMode;
  proxyUrl?: string;
}

interface AccountEgressModalProps {
  account: Account | null;
  onClose: () => void;
  /** 嵌在「运行设置」的 Tab 里：不渲染自己的 Modal，动作收在面板底部。 */
  embedded?: boolean;
}

const DEFAULT_POOL_SELECTION: PoolSelection = { scope: { kind: 'all', groups: [], nodes: [] }, strategy: 'shared' };

/**
 * 说明气泡：默认收起的 info 图标，点击才展开。
 *
 * 为什么不做成常驻段落：这些内容（平台限制、探测语义、各来源的行为）对**已经知道**的
 * 用户是纯噪音，而这个弹窗的日常操作只是「选一个来源 + 填地址 + 保存」。按选项挂载
 * 说明，谁需要谁点开，弹窗本体保持可一眼扫完。
 *
 * 图标内嵌在 Radio 的 label 里（antd 的 .ant-radio-wrapper 就是 label），点击会冒泡成
 * 「选中该项」——所以这里必须 preventDefault + stopPropagation：看说明不该改变用户的选择。
 */
function EgressHint({ title, children }: { title: string; children: ReactNode }) {
  // 受控打开：span 不会因 Enter/Space 合成 click，键盘用户必须由这里显式切换。
  const [open, setOpen] = useState(false);
  const swallow = (event: { preventDefault: () => void; stopPropagation: () => void }) => {
    event.preventDefault();
    event.stopPropagation();
  };
  return (
    <Popover
      title={title}
      content={<div className="egress-hint">{children}</div>}
      trigger={['click']}
      open={open}
      onOpenChange={setOpen}
      // 向下展开、右对齐到图标：弹窗靠右时 rightTop 会冲出视口；autoAdjustOverflow 在底部空间
      // 不够时自动翻到上方。宽度封顶在视口内（见 .egress-hint-popover），长内容换行而不是被裁掉。
      placement="bottomRight"
      autoAdjustOverflow
      arrow={{ pointAtCenter: true }}
      getPopupContainer={() => document.body}
      overlayClassName="egress-hint-popover"
    >
      <span
        className="egress-hint-trigger"
        role="button"
        tabIndex={0}
        aria-label={`${title}说明`}
        aria-expanded={open}
        onClick={swallow}
        onKeyDown={(event) => {
          if (event.key === 'Escape') {
            if (open) swallow(event);
            setOpen(false);
            return;
          }
          if (event.key !== 'Enter' && event.key !== ' ') return;
          swallow(event);
          setOpen((current) => !current);
        }}
      >
        <InfoCircleOutlined />
      </span>
    </Popover>
  );
}

export function AccountEgressModal(props: AccountEgressModalProps) {
  const { account } = props;
  if (!account) return null;
  // 只在切换账号或重新打开时初始化草稿；列表/SSE 刷新会替换同一账号的对象。
  return <AccountEgressEditor key={`${account.provider}:${account.accountRef}`} {...props} account={account} />;
}

function AccountEgressEditor({ account, onClose, embedded = false }: AccountEgressModalProps & { account: Account }) {
  const { provider, accountRef } = account;
  const mounted = useRef(false);
  const liveRequest = useRef(0);
  const [form] = Form.useForm<AccountEgressFormValues>();
  const [loading, setLoading] = useState(true);
  const [bindingError, setBindingError] = useState('');
  const [liveError, setLiveError] = useState('');
  const [submitting, setSubmitting] = useState(false);
  const [binding, setBinding] = useState<AccountEgressBinding | null>(null);
  const [applyResult, setApplyResult] = useState<AccountEgressApplyResult | null>(null);
  const [runtime, setRuntime] = useState<AccountEgressRuntimeStatus | null>(null);
  const [runtimeError, setRuntimeError] = useState('');
  const [accountRuntimeView, setAccountRuntimeView] = useState<AccountEgressRuntimeView | null>(null);
  const mode = Form.useWatch('mode', form) || 'url';
  const watchedProxy = Form.useWatch('proxyUrl', form) || '';
  const [baseline, setBaseline] = useState<{ mode: AccountEgressMode; proxyUrl: string; poolSelection: PoolSelection } | null>(null);
  // 上游判定（节点能否访问该账号的上游、当前网络是否被拒）与出口池节点范围。
  const [upstreamView, setUpstreamView] = useState<EgressUpstreamView | null>(null);
  const [poolSelection, setPoolSelection] = useState<PoolSelection>(DEFAULT_POOL_SELECTION);
  const [probing, setProbing] = useState(false);
  const upstream = upstreamView?.upstreams.find((item) => item.accounts.some((entry) => entry.accountRef === accountRef)) || null;
  const upstreamAccount = upstream?.accounts.find((item) => item.accountRef === accountRef) || null;
  const usesNativeSettings = provider === 'zcode';
  const retired = isRetiredEgressBinding(binding);
  const sshId = binding?.mode === 'ssh' ? binding.proxyUrl?.trim() || '' : '';
  const invalidSsh = mode === 'ssh' && !/^ssh:\S+$/.test(sshId);
  const scopeProblem = mode === 'pool' ? poolScopeProblem(poolSelection.scope) : '';
  const proxyProblem = mode === 'url' ? proxyUrlProblemForProvider(watchedProxy, provider) : '';
  const saveDisabled = loading || Boolean(bindingError || scopeProblem) || invalidSsh || Boolean(proxyProblem);

  // 各来源的行为说明（按 provider 分叉：原生设置只认 HTTP(S) 代理）。
  const sourceHints: Record<AccountEgressMode, ReactNode> = {
    pool: (
      <>按所选范围和策略使用代理池节点。实际节点与可用性取决于账号车道、上游判定和池状态，可在「出口池」查看。</>
    ),
    url: usesNativeSettings ? (
      <>支持 http(s)://host:port 或 host:port。该客户端的原生代理字段只认 HTTP(S)，SOCKS5 请在本机代理客户端另开一个 HTTP 端口。</>
    ) : (
      <>支持 http(s)://host:port、socks5://host:port 与 host:port 简写；不支持 socks4 与带账号密码的地址。个别客户端只认 HTTP(S)（例如基于 Bun 的 opencode），填 SOCKS5 时保存会明确提示。</>
    ),
    system: usesNativeSettings ? (
      <>读取 macOS「系统设置 → 网络 → 代理」中已开启的 HTTPS / HTTP 系统代理（该客户端原生字段只认 HTTP(S)）。需先在系统设置开启代理开关；未开启时保存会提示原因并恢复原绑定，不会修改系统设置。</>
    ) : (
      <>读取 macOS「系统设置 → 网络 → 代理」中已开启的系统代理（HTTPS → HTTP → SOCKS5 顺序，只认 HTTP(S) 的客户端跳过 SOCKS5）。需先在系统设置开启代理开关；未开启时保存会提示原因并恢复原绑定，不会修改系统设置。</>
    ),
    tun: <>仅在检测到外部 TUN 时使用。AIH 不创建或启停 TUN，实际路由由系统决定。</>,
    direct: <>不为该账号注入代理。系统代理、外部 TUN 和客户端自身的网络设置仍可能影响实际路径。</>,
    ssh: (
      <>
        使用 AIH 管理的 SSH 环回隧道（例如 AWS 服务器）作为出口，不需要安装 mihomo。
        隧道由 SSH 主机里的「作为代理」开关维护；连接或令牌未就绪时启动会失败关闭。
      </>
    )
  };

  const showBinding = (response: AccountEgressResponse) => {
    setBinding(response.binding || null);
    setRuntime(response.runtime || null);
    setRuntimeError(response.runtimeError || '');
  };

  // 实时视图和编辑草稿分开。写入、探测和推送可能并发，旧响应不能覆盖新的车道或判定。
  const refreshLive = useCallback(async () => {
    const id = ++liveRequest.current;
    const [view, detail] = await Promise.allSettled([
      egressUpstreamAPI.view(accountRef),
      accountsAPI.getAccountEgressRuntime(provider, accountRef)
    ]);
    if (!mounted.current || id !== liveRequest.current) return null;
    setAccountRuntimeView(detail.status === 'fulfilled' ? detail.value.runtime : null);
    setLiveError([
      view.status === 'rejected' ? '上游判定刷新失败' : '',
      detail.status === 'rejected' ? '车道运行态读取失败' : ''
    ].filter(Boolean).join('；'));
    if (view.status !== 'fulfilled') return null;
    setUpstreamView(view.value);
    return view.value.upstreams.find((item) => item.accounts.some((entry) => entry.accountRef === accountRef)) || null;
  }, [accountRef, provider]);

  const probeNodes = async (nodes: string[]) => {
    if (!upstream || !nodes.length || probing) return;
    setProbing(true);
    try {
      const result = await egressUpstreamAPI.probe(upstream.id, nodes);
      if (!mounted.current) return;
      const feedback = describeProbeResult({ ...result, error: egressErrorText(result.error), message: egressErrorText(result.message) });
      message[feedback.tone](feedback.text);
      await refreshLive();
    } catch (error) {
      if (mounted.current) message.error(egressRequestError(error, '节点测试失败'));
    } finally {
      if (mounted.current) setProbing(false);
    }
  };

  /** 保存成功后：同上游还有没设置出口的账号，提示一起设置同样的出口（每个账号仍是独立绑定）。 */
  const offerSameUpstream = (input: AccountEgressBindingInput, latest: EgressUpstream) => {
    const others = sameUpstreamUnbound(latest, accountRef);
    if (others.length === 0) return;
    Modal.confirm({
      title: `${latest.host} 还有 ${others.length} 个账号未设置出口`,
      content: (
        <div className="egress-same-upstream">
          <p>它们与当前账号访问同一个上游，地区限制相同。要用同样的出口设置吗？之后每个账号仍可单独修改。</p>
          <p className="egress-same-upstream-list">{others.map((item) => item.label || item.accountRef).join('、')}</p>
        </div>
      ),
      okText: `一起设置 ${others.length} 个`,
      cancelText: '暂不',
      onOk: async () => {
        const result = await applyEgressToAccounts(
          others.map((item) => ({ provider: item.provider, accountRef: item.accountRef, label: item.label })),
          input
        );
        if (result.failed.length === 0) message.success(`已为另外 ${result.applied} 个账号设置出口`);
        else message.warning(`${result.applied} 个成功，${result.failed.length} 个失败（${result.failed.map((item) => `${item.label || item.accountRef}：${item.error}`).join('、')}）`);
        if (mounted.current) await refreshLive();
      }
    });
  };

  useEffect(() => {
    let cancelled = false;
    mounted.current = true;
    void refreshLive();
    const source = watchEgressUpstreams();
    source.onmessage = () => { void refreshLive(); };
    accountsAPI.getAccountEgress(provider, accountRef)
      .then((response) => {
        if (cancelled) return;
        if (!response.ok) throw new Error('读取账号出口绑定失败');
        showBinding(response);
        const current = response.binding && !response.binding.retired ? response.binding : null;
        const nextMode = current ? current.mode as AccountEgressMode : 'url';
        const nextProxy = current && current.mode === 'url' ? current.proxyUrl || '' : '';
        const nextPool: PoolSelection = current && current.mode === 'pool'
          ? { scope: current.scope || DEFAULT_POOL_SELECTION.scope, strategy: current.strategy || 'shared' }
          : DEFAULT_POOL_SELECTION;
        form.setFieldsValue({ mode: nextMode, proxyUrl: nextProxy });
        setPoolSelection(nextPool);
        setBaseline({ mode: nextMode, proxyUrl: nextProxy, poolSelection: nextPool });
      })
      .catch((error) => {
        if (!cancelled) setBindingError(egressRequestError(error, '读取账号出口绑定失败'));
      })
      .finally(() => { if (!cancelled) setLoading(false); });
    return () => {
      cancelled = true;
      mounted.current = false;
      liveRequest.current++;
      source.close();
    };
  }, [accountRef, provider, form, refreshLive]);

  const persistBinding = async (input: AccountEgressBindingInput | null) => {
    if (!mounted.current || submitting || loading || bindingError) return;
    setSubmitting(true);
    setApplyResult(null);
    try {
      const response = await accountsAPI.saveAccountEgress(provider, accountRef, input);
      if (!mounted.current) return;
      const { apply } = response;
      if (response.ok) showBinding(response);
      const description = describeApplyResult(apply || null);
      const matches = input ? response.binding?.mode === input.mode : response.binding === null;
      const saved = response.ok && matches && (!apply || (apply.ok && apply.applied !== false));
      if (!saved) {
        if (apply && (!apply.ok || apply.applied === false)) setApplyResult(apply);
        const warnText = description && description.color !== 'success' ? description.text : '出口设置未确认，请核对当前绑定';
        void message.open({
          type: description?.color === 'error' ? 'error' : 'warning',
          content: warnText,
          duration: 8
        });
      } else {
        setApplyResult(apply || null);
        if (!input) {
          form.setFieldsValue({ mode: 'url', proxyUrl: '' });
          setPoolSelection(DEFAULT_POOL_SELECTION);
          setBaseline({ mode: 'url', proxyUrl: '', poolSelection: DEFAULT_POOL_SELECTION });
        } else {
          const savedPool: PoolSelection = input.mode === 'pool' && input.scope
            ? { scope: input.scope, strategy: input.strategy || poolSelection.strategy || 'shared' }
            : DEFAULT_POOL_SELECTION;
          setBaseline({ mode: input.mode, proxyUrl: input.mode === 'url' ? input.proxyUrl || '' : '', poolSelection: savedPool });
        }
        if (description) message.success(description.text);
        else message.info(input ? '账号出口已保存，未返回应用结果' : '已解除绑定，未返回应用结果');
      }
      const latest = await refreshLive();
      if (saved && input && latest) offerSameUpstream(input, latest);
    } catch (error) {
      if (mounted.current) message.error(describeEgressError(egressRequestError(error, input ? '保存账号出口失败' : '解除账号出口绑定失败')));
    } finally {
      if (mounted.current) setSubmitting(false);
    }
  };

  const saveBinding = async () => {
    if (submitting || loading || bindingError) return;
    let values: AccountEgressFormValues;
    try {
      values = await form.validateFields();
    } catch {
      return;
    }
    const selectedMode = values.mode;
    if (!Object.prototype.hasOwnProperty.call(sourceHints, selectedMode)) return message.warning('请选择有效的出口来源');
    const proxyUrl = selectedMode === 'ssh' ? sshId : selectedMode === 'url' ? values.proxyUrl?.trim() || '' : '';
    if (selectedMode === 'ssh' && !/^ssh:\S+$/.test(proxyUrl)) return message.warning('SSH 出口引用无效，请重新选择出口');
    if (selectedMode === 'url' && !proxyUrl) return message.warning('请输入代理地址');
    if (selectedMode === 'url' && /(?:\*{3}|(?:%2a){3})[^/]*@/i.test(proxyUrl)) return message.warning('当前地址已脱敏，请重新填写完整代理地址');
    const scope = selectedMode === 'pool' ? resolvePoolScope(upstream?.nodes || [], poolSelection.scope).scope : null;
    const problem = scope && poolScopeProblem(scope);
    if (problem) return message.warning(problem);
    await persistBinding({ mode: selectedMode, proxyUrl, ...(scope ? { scope, strategy: poolSelection.strategy } : {}) });
  };

  const sameIdList = (a: string[], b: string[]) => [...a].sort().join('|') === [...b].sort().join('|');
  const currentDraftProxy = (mode === 'ssh' ? sshId : watchedProxy).trim();
  const currentScopeNorm = resolvePoolScope(upstream?.nodes || [], poolSelection.scope).scope;
  const baseScopeNorm = baseline ? resolvePoolScope(upstream?.nodes || [], baseline.poolSelection.scope).scope : currentScopeNorm;
  const draftDirty = Boolean(baseline) && (
    mode !== baseline!.mode ||
    ((mode === 'url' || mode === 'ssh') && currentDraftProxy !== baseline!.proxyUrl.trim()) ||
    (mode === 'pool' && (
      currentScopeNorm.kind !== baseScopeNorm.kind ||
      poolSelection.strategy !== baseline!.poolSelection.strategy ||
      !sameIdList(currentScopeNorm.nodes || [], baseScopeNorm.nodes || []) ||
      !sameIdList(currentScopeNorm.groups || [], baseScopeNorm.groups || [])
    ))
  );
  const resetDraft = () => {
    if (!baseline) return;
    form.setFieldsValue({ mode: baseline.mode, proxyUrl: baseline.proxyUrl });
    setPoolSelection(baseline.poolSelection);
  };

  const applyDescription = describeApplyResult(applyResult);
  const runtimeDescription = bindingError || runtimeError || (binding && !runtime?.resolved)
    ? { state: 'idle' as const, text: '出口状态暂不可用' }
    : describeRuntimeStatus(runtime);
  const resolvedEndpoint = runtime?.resolved?.ok ? runtime.resolved.proxyServer : '';

  const content = (
    <Spin spinning={loading || submitting}>
      <div className="account-egress-editor">
        {bindingError ? <InlineNote tone="error">读取账号出口绑定失败：{bindingError}，请重新打开。</InlineNote> : null}
        <AccountEgressRuntimePanel
          runtime={accountRuntimeView}
          loading={loading}
          statusText={runtimeDescription.text}
          statusState={runtimeDescription.state}
          endpoint={resolvedEndpoint}
          desktopRunning={runtime?.desktopRunning}
          desktopPid={runtime?.desktopPid}
          onOpenPool={mode === 'pool' || binding?.mode === 'pool' ? () => {
            onClose();
            history.push('/toolkit?panel=egress-pool');
          } : undefined}
        />
        {liveError ? <div className="egress-inline-warn">{liveError}</div> : null}
        {draftDirty ? (
          <div className="egress-draft-banner" role="status">
            <span>有未保存的出口修改，当前运行仍按已生效配置执行</span>
            <Button type="link" size="small" disabled={loading || submitting} onClick={resetDraft}>放弃修改</Button>
          </div>
        ) : null}
        {upstreamAccount?.network?.status === 'denied' ? (
          <InlineNote tone="error" description={upstreamAccount.network.detail}>
            当前网络（{upstreamAccount.network.geoText || '本机出口'}）被 {upstream?.host} 拒绝：请检查该账号的出口设置
          </InlineNote>
        ) : null}
        {retired ? (
          <Typography.Paragraph type="warning" className="egress-message">
            该账号的出口模式（{binding?.mode === 'group' ? '节点组' : '节点'}）已随 AIH 本地代理端口一起下线，启动会被阻止；
            请改为代理地址、系统代理或外部 TUN 后保存，或解除绑定。
          </Typography.Paragraph>
        ) : null}
        {runtimeError ? (
          <Typography.Paragraph type="warning" className="egress-message">
            运行态读取失败：{runtimeError}
          </Typography.Paragraph>
        ) : null}
        {applyDescription ? (
          <div className="egress-apply" role={applyResult?.ok && applyResult.applied !== false ? 'status' : 'alert'}>
            <Tag color={applyDescription.color}>{applyDescription.label}</Tag>
            <span className={applyResult?.ok && applyResult.applied !== false ? 'egress-apply-text' : 'egress-apply-text is-error'}>
              {applyDescription.text}
            </span>
          </div>
        ) : null}
        <Form form={form} layout="vertical" disabled={loading || submitting || Boolean(bindingError)} initialValues={{ mode: 'url' }}>
          <Form.Item
            name="mode"
            className="egress-mode-form-item"
            label={(
              <span className="egress-source-label">
                出口来源
                <EgressHint title="出口设置说明">
                  <p>账号出口设置不会改写系统代理，也不会创建或启停外部 TUN。可用方式取决于当前环境和客户端。</p>
                  <p>保存后请核对应用结果。解除绑定将恢复默认网络设置，与显式选择直连不同。</p>
                </EgressHint>
              </span>
            )}
          >
            <Radio.Group className="egress-source-group">
              <div className="egress-source-grid">
                {([
                  ['pool', 'AIH 出口池', <ClusterOutlined />],
                  ['url', usesNativeSettings ? '代理地址（HTTP）' : '代理地址', <LinkOutlined />],
                  ['system', '系统代理', <DesktopOutlined />],
                  ['tun', '外部 TUN', <DeploymentUnitOutlined />],
                  ['direct', '直连', <ThunderboltOutlined />]
                ] as Array<[AccountEgressMode, string, ReactNode]>).map(([value, label, icon]) => (
                  <Radio key={value} value={value} className="egress-source-option">
                    <span className="egress-source-option-body">
                      <span className="egress-source-icon" aria-hidden="true">{icon}</span>
                      <span className="egress-source-title">{label}</span>
                    </span>
                  </Radio>
                ))}
                {binding?.mode === 'ssh' ? (
                  <Radio value="ssh" className="egress-source-option">
                    <span className="egress-source-option-body">
                      <span className="egress-source-icon" aria-hidden="true"><CloudServerOutlined /></span>
                      <span className="egress-source-title">SSH 出口（当前绑定）</span>
                    </span>
                  </Radio>
                ) : null}
              </div>
            </Radio.Group>
          </Form.Item>
          <div className="egress-source-desc">{sourceHints[mode] || sourceHints.pool}</div>
          {/* 出口来源切换会换掉整块表单（池选择器 ↔ 代理地址）：按 mode 重挂一次再淡入。 */}
          <div key={mode} className="aih-fade-in">
            {invalidSsh ? <Typography.Text type="warning">SSH 引用不可用，请在「网络与出口」重新选择，或改用其他来源。</Typography.Text> : null}
            {mode === 'pool' ? (
              <PoolScopePicker
                upstream={upstream}
                groups={upstreamView?.groups || []}
                poolReady={Boolean(upstreamView?.pool.ready)}
                value={poolSelection}
                onChange={setPoolSelection}
                probing={probing}
                onProbe={(nodes) => void probeNodes(nodes)}
              />
            ) : null}
            {mode === 'url' ? (
              <Form.Item
                name="proxyUrl"
                label="代理地址"
                rules={[{ required: true, whitespace: true, message: '请输入代理地址' }]}
                validateStatus={proxyProblem ? 'error' : undefined}
                help={proxyProblem || undefined}
              >
                <Input
                  placeholder={usesNativeSettings ? '127.0.0.1:6152' : 'socks5://127.0.0.1:6153'}
                  autoComplete="off"
                  className="aih-mono-input"
                />
              </Form.Item>
            ) : null}
          </div>
        </Form>
      </div>
    </Spin>
  );

  if (embedded) {
    return (
      <div className="account-egress-embedded-shell">
        {content}
        <div className="account-panel-actions">
          <Popconfirm
            title="解除该账号的出口绑定？"
            description="解除后恢复默认网络设置，下次启动不再注入账号代理。已运行的客户端可能需要重启。"
            okText="解除绑定"
            cancelText="取消"
            okButtonProps={{ danger: true }}
            onConfirm={() => void persistBinding(null)}
          >
            <Button danger className="egress-unbind-btn" disabled={!binding || loading || submitting}>
              解除绑定
            </Button>
          </Popconfirm>
          <Button disabled={submitting} onClick={onClose}>关闭</Button>
          <Button
            type="primary"
            loading={submitting}
            disabled={saveDisabled}
            onClick={() => void saveBinding()}
          >
            保存并应用
          </Button>
        </div>
      </div>
    );
  }

  return (
    <Modal
      open
      title={`出口设置 · ${getAccountPrimaryLabel(account)}`}
      width={mode === 'pool' ? 780 : 640}
      destroyOnHidden
      closable={!submitting}
      keyboard={!submitting}
      maskClosable={!submitting}
      onCancel={onClose}
      footer={[
        <Popconfirm
          key="clear"
          title="解除该账号的出口绑定？"
          description="解除后恢复默认网络设置，下次启动不再注入账号代理。"
          okText="解除绑定"
          cancelText="取消"
          okButtonProps={{ danger: true }}
          onConfirm={() => void persistBinding(null)}
        >
          <Button danger disabled={!binding || loading || submitting}>解除绑定</Button>
        </Popconfirm>,
        <Button key="cancel" disabled={submitting} onClick={onClose}>
          关闭
        </Button>,
        <Button
          key="save"
          type="primary"
          loading={submitting}
          disabled={saveDisabled}
          onClick={() => void saveBinding()}
        >
          保存并应用
        </Button>
      ]}
    >
      {content}
    </Modal>
  );
}

// 兼容旧引用；页面和新代码统一使用通用命名。
export const ZcodeEgressModal = AccountEgressModal;
