import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useDeviceOperationScope } from '@/hooks/use-device-operation-scope';
import type { WebUiTransportTarget } from '@/services/webui-auth-transport';
import { mailAPI, pending, type Config, type Letter, type Snapshot } from './mail-api';

function describe(err: unknown) {
  return err instanceof Error ? err.message : '邮箱服务不可用';
}

export function useMail(boundTarget: WebUiTransportTarget) {
  const { target, isCurrent, confirm } = useDeviceOperationScope(boundTarget);
  const api = useMemo(() => mailAPI(target), [target]);
  const [data, setData] = useState<Snapshot>();
  const [error, setError] = useState('');
  const [saving, setSaving] = useState(false);
  const [reading, setReading] = useState(false);
  const generation = useRef(0);
  const writing = useRef(false);

  const refresh = useCallback(async () => {
    if (writing.current || !isCurrent()) return;
    const version = ++generation.current;
    setReading(true);
    try {
      const next = await api.read();
      if (version !== generation.current || !isCurrent()) return;
      setData(next);
      setError('');
    } catch (err) {
      if (version === generation.current && isCurrent()) setError(describe(err));
    } finally {
      if (version === generation.current && isCurrent()) setReading(false);
    }
  }, [api, isCurrent]);

  useEffect(() => { void refresh(); return () => { generation.current++; }; }, [refresh]);
  useEffect(() => {
    // Follow only pending receipts. A lost response never resubmits a letter.
    if (error || reading || saving || !data?.receipts.some(pending)) return;
    const timer = window.setTimeout(refresh, 900);
    return () => window.clearTimeout(timer);
  }, [data, reading, saving, error, refresh]);

  const write = async (operation: () => Promise<void>) => {
    if (!isCurrent() || writing.current) return false;
    generation.current++;
    writing.current = true;
    setReading(false);
    setSaving(true);
    setError('');
    try {
      await operation();
      return isCurrent();
    } catch (err) {
      if (isCurrent()) setError(describe(err));
      return false;
    } finally {
      writing.current = false;
      if (isCurrent()) setSaving(false);
    }
  };

  const save = (config: Config, passwords?: Record<string, string>) => write(async () => {
    const result = await api.save(config, passwords);
    if (isCurrent()) setData(result);
  });
  const send = (letter: Letter, revision: number, id: string) => write(async () => {
    const receipt = await api.send(letter, revision, id);
    if (isCurrent()) setData(prev => prev && ({ ...prev, receipts: [receipt, ...prev.receipts.filter(r => r.id !== receipt.id)] }));
  });
  return { data, error, setError, reading, saving, save, send, confirm, refresh };
}
