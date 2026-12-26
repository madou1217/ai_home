import { useEffect, useState } from 'react';
import { useDeviceOperationScope } from '@/hooks/use-device-operation-scope';
import { SwapOutlined } from '@ant-design/icons';
import { Modal, Spin, message } from 'antd';
import Button from '@/components/ui/AppButton';
import { toolkitAPI } from '@/services/api';
import type { ManagedAppInstallSource, ManagedAppItem } from '@/types';
import { toolkitRequestError } from './request-error';
import './AppInstallSourceSelector.css';

type SourceChoice = { method: string; path: string };
type SourceMethod = ManagedAppInstallSource['methods'][number];
type SourceOption = SourceChoice & { source: SourceMethod; version?: string; status: string; disabled: boolean };

function sourceOptions(view: ManagedAppInstallSource): SourceOption[] {
  return view.methods.map((source) => {
    const instance = source.instances[0];
    const status = instance ? '已安装' : source.installationIssue ? '需修复' : '未安装';
    return {
      source, method: source.id, path: instance?.path || '',
      version: instance?.version || (!instance ? source.availableVersion : undefined),
      status, disabled: !instance && !source.installable
    };
  });
}

function sameChoice(left: SourceChoice, right: SourceChoice) {
  return left.method === right.method && left.path === right.path;
}

function SourceDialog({ app, busy, onClose, onSaved }: {
  app: ManagedAppItem; busy?: boolean; onClose: () => void; onSaved: () => Promise<void>;
}) {
  const { target, isCurrent } = useDeviceOperationScope();
  const [view, setView] = useState<ManagedAppInstallSource | null>(null);
  const [draft, setDraft] = useState<SourceChoice>({ method: '', path: '' });
  const [request, setRequest] = useState(0);
  const [error, setError] = useState('');
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    let active = true;
    setView(null);
    setError('');
    toolkitAPI.getAppInstallSource(app.id, target).then((data) => {
      if (!active) return;
      setView(data);
      const selectedMethod = data.methods.find((method) => method.id === data.selectedMethod);
      setDraft({ method: data.selectedMethod, path: data.selectedPath || selectedMethod?.instances[0]?.path || '' });
    }).catch((failure: unknown) => {
      if (active) setError(toolkitRequestError(failure, '探测安装来源失败'));
    });
    return () => { active = false; };
  }, [app.id, request]);

  const original = { method: view?.selectedMethod || '', path: view?.selectedPath || '' };
  const choices = view ? sourceOptions(view) : [];
  const changed = !sameChoice(draft, original);
  const selected = choices.find((choice) => sameChoice(choice, draft));
  const save = async () => {
    if (!selected || selected.disabled || !changed || busy || saving) return;
    setSaving(true);
    setError('');
    try {
      await toolkitAPI.setAppInstallSource(app.id, selected.method, selected.path, target);
      await onSaved();
      message.success(selected.path ? '当前安装方式已切换为 ' + selected.source.label : '下次安装将使用 ' + selected.source.label);
      onClose();
    } catch (failure) {
      if (!isCurrent()) return;
      setError(toolkitRequestError(failure, '切换安装方式失败'));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Modal
      open title={app.name + ' · 安装方式'} onCancel={onClose}
      closable={!saving} maskClosable={!saving} keyboard={!saving}
      cancelText="取消" cancelButtonProps={{ disabled: saving }}
      okText="使用所选方式" onOk={() => void save()} confirmLoading={saving}
      okButtonProps={{ disabled: busy || !changed || !selected || selected.disabled }}
    >
      {!view && !error ? <div className="toolkit-source-loading"><Spin size="small" /> 正在探测本机安装来源</div> : null}
      {view ? (
        <fieldset className="toolkit-source-options" disabled={busy || saving}>
          <legend>选择此应用的安装和更新方式</legend>
          {choices.map((choice) => (
            <label key={choice.method} className="toolkit-source-option">
              <input type="radio" name={'install-source-' + app.id} checked={sameChoice(choice, draft)}
                disabled={busy || saving || choice.disabled} onChange={() => setDraft(choice)} />
              <span className="toolkit-source-option-body">
                <span className="toolkit-source-option-title">
                  <strong>{choice.source.label}</strong>
                  <span>{choice.status}{choice.version ? (choice.path ? ' ' : ' · 可安装 ') + choice.version : ''}</span>
                  {choice.method === original.method ? <span className="toolkit-source-current">当前选择</span> : null}
                </span>
                {choice.source.package ? <code className="toolkit-source-package">{choice.source.package}</code> : null}
                {choice.source.duplicateCount ? <span className="toolkit-source-note">另检测到 {choice.source.duplicateCount} 个同方式的副本，当前只管理一个安装路径。</span> : null}
                {!choice.version && choice.source.package && !choice.path ? <span className="toolkit-source-note">可安装版本尚未核实</span> : null}
                {choice.source.installationIssue ? <span className="toolkit-source-note">{choice.source.installationIssue}</span> : null}
                {choice.source.prepareManager && !choice.path ? <span className="toolkit-source-note">安装时自动准备 {choice.source.label}</span> : null}
              </span>
            </label>
          ))}
          {original.path && !choices.some((choice) => sameChoice(choice, original)) ? (
            <p className="toolkit-source-message">原先选定的路径已不可用 <code>{original.path}</code></p>
          ) : null}
          {choices.length === 0 ? <p className="toolkit-source-message">当前主机没有检测到可用安装方式。</p> : null}
          {selected?.path ? (
            <details key={selected.method} className="toolkit-source-path">
              <summary>查看安装路径</summary>
              <code>{selected.path}</code>
            </details>
          ) : null}
          {selected && !selected.path && selected.source.prerequisite && !selected.source.prepareManager ? (
            <p className="toolkit-source-message">{selected.source.prerequisite}
              {selected.source.prerequisiteURL?.startsWith('https://') ? <> <a href={selected.source.prerequisiteURL} target="_blank" rel="noreferrer">查看官方安装说明</a></> : null}
            </p>
          ) : null}
          {changed && selected?.path && selected.method === original.method && !original.path ? (
            <p className="toolkit-source-message">已发现此方式安装的应用，确认后将使用上方路径。</p>
          ) : null}
          {changed && selected && !selected.path ? (
            <p className="toolkit-source-message">保存后，使用应用卡片上的安装按钮通过 {selected.source.label} 安装。</p>
          ) : null}
        </fieldset>
      ) : null}
      {error ? <div role="alert" className="toolkit-source-error">{error}
        <Button size="small" type="link" disabled={saving} onClick={() => setRequest((n) => n + 1)}>重新探测</Button>
      </div> : null}
    </Modal>
  );
}

export default function AppInstallSourceSelector({ app, busy, onSaved }: {
  app: ManagedAppItem; busy?: boolean; onSaved: () => Promise<void>;
}) {
  const [open, setOpen] = useState(false);
  return (
    <>
      <Button type="link" size="small" icon={<SwapOutlined />} disabled={busy}
        className="toolkit-source-trigger" aria-label={app.name + ' 安装方式'} onClick={() => setOpen(true)}>
        {app.installMethodLabel || app.installMethod || '选择方式'}
      </Button>
      {open ? <SourceDialog app={app} busy={busy} onSaved={onSaved} onClose={() => setOpen(false)} /> : null}
    </>
  );
}
