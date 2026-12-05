import { useEffect, useState } from 'react';
import { SwapOutlined } from '@ant-design/icons';
import { Button, Modal, Spin, message } from 'antd';
import { toolkitAPI } from '@/services/api';
import type { ManagedAppInstallSource, ManagedAppItem } from '@/types';
import { toolkitRequestError } from './request-error';
import './AppInstallSourceSelector.css';

type SourceChoice = { method: string; path: string };
type SourceOption = SourceChoice & { label: string; version?: string; status: string; disabled: boolean; needsManager?: boolean };

function sourceOptions(view: ManagedAppInstallSource): SourceOption[] {
  return view.methods.flatMap((method): SourceOption[] => {
    if (method.instances?.length) {
      return method.instances.map((instance) => ({
        method: method.id, label: method.label, path: instance.path,
        version: instance.version, status: '已安装', disabled: false
      }));
    }
    const canInstall = method.installable && method.available;
    return [{
      method: method.id, label: method.label, path: '',
      status: canInstall ? '可安装' : method.installable ? '安装工具不可用' : '未检测到安装',
      disabled: !method.installable, needsManager: method.installable && !method.available
    }];
  });
}

function sameChoice(left: SourceChoice, right: SourceChoice) {
  return left.method === right.method && left.path === right.path;
}

function SourceDialog({ app, busy, onClose, onSaved }: {
  app: ManagedAppItem; busy?: boolean; onClose: () => void; onSaved: () => Promise<void>;
}) {
  const [view, setView] = useState<ManagedAppInstallSource | null>(null);
  const [draft, setDraft] = useState<SourceChoice>({ method: '', path: '' });
  const [request, setRequest] = useState(0);
  const [error, setError] = useState('');
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    let active = true;
    setView(null);
    setError('');
    toolkitAPI.getAppInstallSource(app.id).then((data) => {
      if (!active) return;
      setView(data);
      setDraft({ method: data.selectedMethod, path: data.selectedPath || '' });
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
      await toolkitAPI.setAppInstallSource(app.id, selected.method, selected.path);
      await onSaved();
      message.success(selected.path ? '已切换到 ' + selected.label + ' 的已安装副本' : '下次安装将使用 ' + selected.label);
      onClose();
    } catch (failure) {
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
          <legend>选择安装工具或本机已安装的副本</legend>
          {choices.map((choice) => (
            <label key={JSON.stringify([choice.method, choice.path])} className="toolkit-source-option">
              <input type="radio" name={'install-source-' + app.id} checked={sameChoice(choice, draft)}
                disabled={busy || saving || choice.disabled} onChange={() => setDraft(choice)} />
              <span className="toolkit-source-option-body">
                <span className="toolkit-source-option-title">
                  <strong>{choice.label}</strong>
                  <span>{choice.version ? choice.version + ' · ' : ''}{choice.status}</span>
                  {sameChoice(choice, original) ? <span className="toolkit-source-current">当前选择</span> : null}
                </span>
                {choice.path ? <code>{choice.path}</code> : null}
              </span>
            </label>
          ))}
          {original.path && !choices.some((choice) => sameChoice(choice, original)) ? (
            <p className="toolkit-source-message">原先选定的路径已不可用 <code>{original.path}</code></p>
          ) : null}
          {choices.length === 0 ? <p className="toolkit-source-message">当前主机没有检测到可用安装方式。</p> : null}
          {changed && selected && !selected.path ? (
            <p className="toolkit-source-message">{selected.needsManager
              ? '可以保存此选择。请先在这台主机上配置 ' + selected.label + '，然后重新探测并安装。'
              : '保存后，使用应用卡片上的安装按钮，通过 ' + selected.label + ' 安装。'}</p>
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
