import { useLayoutEffect, useState } from 'react';
import { Input, Select } from 'antd';
import { CodeOutlined, EyeInvisibleOutlined } from '@ant-design/icons';
import Button from '@/components/ui/AppButton';
import Reveal from '@/components/ui/Reveal';
import { useProxyCandidates } from '@/features/proxy-serve/use-proxy-candidates';
import {
  formatAppActionPlan,
  type AppActionPlanPresentation
} from '@/features/app-install/app-install-presentation';
import './AppActionConfirmContent.css';

// Undefined is an incomplete explicit choice, not permission to inherit.
export type AppActionProxySelection = (value: string | undefined) => void;

interface AppActionConfirmContentProps {
  summary: string;
  plans: AppActionPlanPresentation[];
  metadata?: Array<{ label: string; value: string }>;
  proxy?: AppActionProxySelection;
}

const CUSTOM_PROXY_VALUE = '__custom_proxy__';

function validInstallProxy(value: string) {
  if (!/^https?:\/\//i.test(value) || /[\s?#\\]/.test(value)) return false;
  try {
    const url = new URL(value);
    return Boolean(url.hostname) && url.port !== '0' && url.pathname === '/' && !value.replace(/\/$/, '').endsWith(':');
  } catch {
    return false;
  }
}

// Only a mounted install/update confirmation watches the live catalog. The
// in-process installation resolver takes raw IDs, not the CLI selector syntax.
function InstallProxyPicker({ onChange }: { onChange: AppActionProxySelection }) {
  const [choice, setChoice] = useState('');
  const [custom, setCustom] = useState('');
  const candidates = useProxyCandidates();
  const isCustom = choice === CUSTOM_PROXY_VALUE;
  const value = isCustom ? custom.trim() : candidates.bySelector.get(choice)?.id ?? choice;
  const issue = isCustom ? (validInstallProxy(value) ? '' : '请填写有效的 HTTP(S) 代理地址')
    : value.includes('://') ? '该节点 ID 不能作为安装代理，请重新选择' : candidates.issue(choice);
  useLayoutEffect(() => {
    onChange(issue ? undefined : value);
  }, [onChange, issue, value]);

  return (
    <div className="app-action-confirm-content__proxy">
      <span className="app-action-confirm-content__proxy-label">安装 / 更新代理</span>
      <Select
        showSearch optionFilterProp="label" aria-label="安装 / 更新代理"
        value={choice} onChange={setChoice}
        options={[
          { value: '', label: '继承当前环境（不指定）' },
          ...candidates.options,
          { value: CUSTOM_PROXY_VALUE, label: '自定义 HTTP(S) 代理…' }
        ]}
      />
      {isCustom ? (
        <Input.Password
          aria-label="自定义安装代理" autoComplete="off" value={custom}
          placeholder="http://127.0.0.1:8080" status={issue ? 'error' : undefined}
          onChange={(event) => setCustom(event.target.value)}
        />
      ) : null}
      <span className="app-action-confirm-content__proxy-hint" role="status">
        {issue || '仅本次任务使用；不会修改服务端全局代理池或系统代理。'}
        {candidates.problem && !isCustom ? (
          <Button size="small" type="link" onClick={() => void candidates.refresh()}>刷新出口</Button>
        ) : null}
      </span>
    </div>
  );
}

/** 安装确认默认只展示意图，命令详情按需展开，避免长脚本淹没关键操作。 */
export default function AppActionConfirmContent({
  summary,
  plans,
  metadata = [],
  proxy
}: AppActionConfirmContentProps) {
  const [detailsOpen, setDetailsOpen] = useState(false);

  return (
    <div className="app-action-confirm-content">
      <p>{summary}</p>
      {metadata.length ? (
        <dl className="app-action-confirm-content__metadata">
          {metadata.map((item) => (
            <div key={item.label}>
              <dt>{item.label}</dt>
              <dd>{item.value}</dd>
            </div>
          ))}
        </dl>
      ) : null}
      {proxy ? <InstallProxyPicker onChange={proxy} /> : null}
      <Button
        type="text"
        size="small"
        icon={detailsOpen ? <EyeInvisibleOutlined /> : <CodeOutlined />}
        aria-expanded={detailsOpen}
        disableDebounce
        onClick={() => setDetailsOpen((current) => !current)}
      >
        {detailsOpen ? '收起命令详情' : '查看命令详情'}
      </Button>
      <Reveal open={detailsOpen}>
        <div className="app-action-confirm-content__plans">
          {plans.length ? plans.map((plan) => (
            <section key={plan.id}>
              <strong>{plan.label || plan.id}</strong>
              <pre><code>{formatAppActionPlan(plan)}</code></pre>
            </section>
          )) : (
            <span className="app-action-confirm-content__empty">该操作由应用生命周期服务执行，没有可展示的命令。</span>
          )}
        </div>
      </Reveal>
    </div>
  );
}
