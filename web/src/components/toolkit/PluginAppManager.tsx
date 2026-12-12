import { useEffect, useState } from 'react';
import { useDeviceOperationScope } from '@/hooks/use-device-operation-scope';
import { Spin } from 'antd';
import Button from '@/components/ui/AppButton';
import InlineNote from '@/components/ui/InlineNote';
import { toolkitAPI } from '@/services/api';
import AppManagerPanel from './AppManagerPanel';
import { toolkitRequestError } from './request-error';

export default function PluginAppManager({ contributionIds }: { contributionIds: string[] }) {
  const { target, isCurrent } = useDeviceOperationScope();
  const scope = [...new Set(contributionIds)].sort().join('|');
  const [appIds, setAppIds] = useState<string[] | null>(null);
  const [error, setError] = useState('');
  const [revision, setRevision] = useState(0);

  useEffect(() => {
    let cancelled = false;
    setAppIds(null);
    setError('');
    const read = async () => {
      try {
        const descriptors = await Promise.all(scope.split('|').filter(Boolean).map(async contributionId => {
          const result = await toolkitAPI.invokeAihPlugin({ contributionId, value: { kind: 'describe' }, timeoutMs: 10000 }, target);
          const descriptor = result.value as { ok?: boolean; apps?: Array<{ appId?: string }> } | undefined;
          if (!result.ok || descriptor?.ok === false || !Array.isArray(descriptor?.apps)) throw new Error('插件未返回应用清单');
          return descriptor.apps.map(app => app.appId).filter((id): id is string => typeof id === 'string' && Boolean(id));
        }));
        if (!cancelled && isCurrent()) setAppIds([...new Set(descriptors.flat())]);
      } catch (reason) {
        if (!cancelled && isCurrent()) setError(toolkitRequestError(reason, '读取插件应用失败'));
      }
    };
    void read();
    return () => { cancelled = true; };
  }, [scope, revision, target, isCurrent]);

  if (error) return <InlineNote tone="error" action={<Button size="small" onClick={() => setRevision(value => value + 1)}>重试</Button>}>{error}</InlineNote>;
  if (appIds === null) return <div role="status"><Spin size="small" /> 正在读取插件应用…</div>;
  return <AppManagerPanel key={scope} appIds={appIds} embedded />;
}
