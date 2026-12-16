import { useEffect, useState } from 'react';
import type { FormInstance } from 'antd';
import { aggregatorErrorText, responseErrorCode } from './aggregator-presentation';
import { resolveGroupNames } from './custom-groups';
import { subscriptionAggregatorAPI } from './subscription-aggregator-api';
import type { AggregatorDraftNode, AggregatorProfileInput, AggregatorSource } from './types';

async function preview({ sources, filter, naming, dedupe }: AggregatorProfileInput) {
  const result = await subscriptionAggregatorAPI.previewNodes({ sources, filter, naming, dedupe });
  if (!result.ok || !Array.isArray(result.nodes)) throw new Error('读取节点列表失败');
  return result.nodes;
}

/** 即使不打开策略组页，也只按原配置迁移一次。预览失败不破坏旧引用。 */
export function useLegacyGroupNames(form: FormInstance<AggregatorProfileInput>, profile: AggregatorProfileInput | null) {
  const [resolving, setResolving] = useState(false);
  useEffect(() => {
    if (!profile?.groups.custom?.some((group) => group.nodes?.names?.length)) {
      setResolving(false);
      return;
    }
    let cancelled = false;
    setResolving(true);
    preview(profile).then((nodes) => {
      if (cancelled) return;
      const current = form.getFieldValue(['groups', 'custom']) as AggregatorProfileInput['groups']['custom'];
      resolveGroupNames(current, nodes).forEach((group, index) => {
        if (current[index].nodes?.names?.length) form.setFieldValue(['groups', 'custom', index, 'nodes'], group.nodes);
      });
    }).catch(() => {
      // 旧名称仍在独立表单项中显示，保留到下一次编辑再尝试解析。
    }).finally(() => {
      if (!cancelled) setResolving(false);
    });
    return () => { cancelled = true; };
  }, [form, profile]);
  return resolving;
}

/**
 * 编辑中（未保存）的配置会选中的节点，给自建组勾选节点与实时匹配用。
 * 订阅源范围、过滤、改名都在别的页签上改，所以只在 active（策略组页打开）时拉取，每次切回来重新拉。
 */
export function useDraftNodes(form: FormInstance<AggregatorProfileInput>, active: boolean, sources: AggregatorSource[]) {
  const [nodes, setNodes] = useState<AggregatorDraftNode[] | null>(null);
  const [error, setError] = useState('');

  useEffect(() => {
    setError('');
    if (!active) {
      setNodes(null);
      return;
    }
    // 新的源快照只重算候选，不重置正在编辑的策略和已选 ID。
    let cancelled = false;
    const values = form.getFieldsValue(true) as AggregatorProfileInput;
    preview(values)
      .then((result) => {
        if (!cancelled) setNodes(result);
      })
      .catch((loadError) => {
        if (cancelled) return;
        setNodes(null);
        setError(aggregatorErrorText(responseErrorCode(loadError), '读取节点列表失败'));
      });
    return () => {
      cancelled = true;
    };
  }, [active, form, sources]);

  return { nodes, error };
}
