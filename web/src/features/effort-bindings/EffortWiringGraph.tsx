import { useMemo, useState } from 'react';
import { Button, Select, Tooltip } from 'antd';
import { ClusterOutlined, IdcardOutlined, LinkOutlined, PlusOutlined } from '@ant-design/icons';
import type { EffortBindingRule } from '@/services/api';
import {
  CANONICAL_EFFORTS,
  EFFORT_SHORT_LABELS,
  targetNodeKeyForDraft,
  targetNodeKeyForRule,
  type DraftEdge,
  type TargetNodeOption,
} from './effort-binding-presentation';

const CANVAS_W = 1040;
const LEFT_W = 236;
const RIGHT_X = 796;
const RIGHT_W = 244;
const SRC_STEP = 76;
const SRC_H = 64;
const TGT_STEP = 86;
const TGT_H = 74;
const TOP_PAD = 8;

interface EffortWiringGraphProps {
  activeSource: string;
  onSelectSource: (source: string) => void;
  savedRules: EffortBindingRule[];
  activeDraft: DraftEdge[];
  dirtySources: string[];
  targets: TargetNodeOption[];
  selectedEdgeId: string | null;
  onSelectEdge: (id: string) => void;
  onConnectTarget: (target: TargetNodeOption, targetEffort: string) => void;
  showAllWires: boolean;
}

const TARGET_EFFORT_OPTIONS = CANONICAL_EFFORTS.map((value) => ({
  value,
  label: value === 'ultra' ? 'Ultra（线上 max）' : (EFFORT_SHORT_LABELS[value] || value) + '（' + value + '）',
}));

function bezierPath(sx: number, sy: number, tx: number, ty: number): string {
  const dx = (tx - sx) / 2;
  return 'M ' + sx + ' ' + sy + ' C ' + (sx + dx) + ' ' + sy + ', ' + (tx - dx) + ' ' + ty + ', ' + tx + ' ' + ty;
}

export function EffortWiringGraph(props: EffortWiringGraphProps) {
  const {
    activeSource,
    onSelectSource,
    savedRules,
    activeDraft,
    dirtySources,
    targets,
    selectedEdgeId,
    onSelectEdge,
    onConnectTarget,
    showAllWires,
  } = props;

  const [targetChoices, setTargetChoices] = useState<Record<string, string>>({});
  const dirtySet = useMemo(() => new Set(dirtySources), [dirtySources]);

  const sourcePositions = useMemo(() => {
    const map = new Map<string, { y: number; centerY: number }>();
    CANONICAL_EFFORTS.forEach((source, index) => {
      const y = TOP_PAD + index * SRC_STEP;
      map.set(source, { y, centerY: y + SRC_H / 2 });
    });
    return map;
  }, []);

  const targetPositions = useMemo(() => {
    const map = new Map<string, { y: number; centerY: number; option: TargetNodeOption }>();
    targets.forEach((option, index) => {
      const y = TOP_PAD + index * TGT_STEP;
      map.set(option.key, { y, centerY: y + TGT_H / 2, option });
    });
    return map;
  }, [targets]);

  const savedCounts = useMemo(() => {
    const counts: Record<string, number> = {};
    for (const rule of savedRules) {
      if (rule.enabled) counts[rule.source] = (counts[rule.source] || 0) + 1;
    }
    return counts;
  }, [savedRules]);

  const priorityTierRank = useMemo(() => {
    const priorities = Array.from(new Set(activeDraft.map((e) => e.priority))).sort((a, b) => b - a);
    const map = new Map<number, number>();
    priorities.forEach((p, i) => map.set(p, i));
    return map;
  }, [activeDraft]);

  const leftHeight = TOP_PAD * 2 + CANONICAL_EFFORTS.length * SRC_STEP - (SRC_STEP - SRC_H);
  const rightHeight = TOP_PAD * 2 + Math.max(1, targets.length) * TGT_STEP;
  const canvasH = Math.max(leftHeight, rightHeight, 360);

  return (
    <div className="effb-graph-scroll">
      <div className="effb-graph-inner" style={{ width: CANVAS_W }}>
        <div className="effb-graph-col-headers" style={{ width: CANVAS_W }}>
          <div className="effb-col-header">客户端档位（Source）</div>
          <div className="effb-col-header-center">
            {showAllWires ? '已叠加显示其他档位已保存连线（淡色）' : '点击左侧档位切换编辑；点击目标卡「接线」或曲线选中连线'}
          </div>
          <div className="effb-col-header">绑定目标（账号池 / 具体账号）</div>
        </div>
        <div className="effb-graph-body" style={{ width: CANVAS_W, height: canvasH }}>
          <svg
            className="effb-svg"
            width={CANVAS_W}
            height={canvasH}
            viewBox={'0 0 ' + CANVAS_W + ' ' + canvasH}
            aria-hidden="true"
          >
            {showAllWires ? CANONICAL_EFFORTS.filter((s) => s !== activeSource).flatMap((s) => {
              const sp = sourcePositions.get(s);
              if (!sp) return [];
              return savedRules.filter((r) => r.source === s && r.enabled !== false).map((rule) => {
                const tp = targetPositions.get(targetNodeKeyForRule(rule));
                if (!tp) return null;
                return (
                  <path
                    key={'ghost-' + rule.id}
                    d={bezierPath(LEFT_W, sp.centerY, RIGHT_X, tp.centerY)}
                    className="effb-wire-ghost"
                    fill="none"
                  />
                );
              });
            }) : null}

            {activeDraft.map((edge) => {
              const sp = sourcePositions.get(activeSource);
              const tp = targetPositions.get(targetNodeKeyForDraft(edge));
              if (!sp || !tp) return null;
              const d = bezierPath(LEFT_W, sp.centerY, RIGHT_X, tp.centerY);
              const mx = (LEFT_W + RIGHT_X) / 2;
              const my = (sp.centerY + tp.centerY) / 2;
              const label = (edge.enabled ? '' : '停:') + (edge.targetEffort === 'ultra' ? 'ultra→max' : edge.targetEffort);
              const pillW = Math.max(52, label.length * 7.5 + 18);
              const rank = priorityTierRank.get(edge.priority) ?? 0;
              const selected = selectedEdgeId === edge.id;
              const strokeClass = 'effb-wire-stroke effb-tier-stroke-' + (rank % 5)
                + (edge.enabled ? '' : ' effb-wire-stroke--disabled')
                + (selected ? ' effb-wire-stroke--selected' : '');
              return (
                <g key={edge.id}>
                  <path
                    d={d}
                    className="effb-wire-hit"
                    fill="none"
                    onClick={() => onSelectEdge(edge.id)}
                  >
                    <title>{activeSource + ' → ' + tp.option.title + ' · 目标档位 ' + edge.targetEffort + ' · P' + edge.priority}</title>
                  </path>
                  <path d={d} className={strokeClass} fill="none" pointerEvents="none" />
                  <g
                    className={'effb-wire-pill' + (selected ? ' effb-wire-pill--selected' : '')}
                    transform={'translate(' + mx + ', ' + my + ')'}
                    onClick={() => onSelectEdge(edge.id)}
                  >
                    <title>{'点击选中连线：目标档位 ' + edge.targetEffort + '，Priority ' + edge.priority + '（下方可修改）'}</title>
                    <rect x={-pillW / 2} y={-11} width={pillW} height={22} rx={2} />
                    <text y={4} textAnchor="middle">{label}</text>
                  </g>
                </g>
              );
            })}

            <circle cx={LEFT_W} cy={(sourcePositions.get(activeSource)?.centerY) ?? 0} r={4} className="effb-port-dot" />
          </svg>

          <div className="effb-source-col" style={{ width: LEFT_W }}>
            {CANONICAL_EFFORTS.map((source, index) => {
              const pos = sourcePositions.get(source);
              const active = source === activeSource;
              const savedCount = savedCounts[source] || 0;
              return (
                <button
                  type="button"
                  key={source}
                  className={'effb-source-card' + (active ? ' effb-source-card--active' : '')}
                  style={{ top: pos?.y ?? (TOP_PAD + index * SRC_STEP), height: SRC_H, width: LEFT_W }}
                  onClick={() => onSelectSource(source)}
                  aria-pressed={active}
                  title={'选择客户端档位 ' + source + ' 编辑它的目标连线'}
                >
                  <span className="effb-source-top">
                    <span className="effb-source-name">{EFFORT_SHORT_LABELS[source] || source}</span>
                    <code className="effb-source-code">{source}</code>
                    {dirtySet.has(source) ? <span className="effb-dirty-dot" title="有未保存改动" /> : null}
                  </span>
                  <span className="effb-source-meta">
                    {savedCount > 0 ? savedCount + ' 条已保存连线' : '未绑定 · 自动对齐'}
                  </span>
                </button>
              );
            })}
          </div>

          <div className="effb-target-col" style={{ left: RIGHT_X, width: RIGHT_W }}>
            {targets.length === 0 ? (
              <div className="effb-target-empty" style={{ top: TOP_PAD }}>
                没有符合筛选条件的目标节点，可清空搜索或关闭「只显示已连线」。
              </div>
            ) : targets.map((option, index) => {
              const pos = targetPositions.get(option.key);
              const chosenEffort = targetChoices[option.key] ?? activeSource;
              const connected = activeDraft.some((edge) => targetNodeKeyForDraft(edge) === option.key);
              return (
                <div
                  key={option.key}
                  className={'effb-target-card' + (connected ? ' effb-target-card--connected' : '')}
                  style={{ top: pos?.y ?? (TOP_PAD + index * TGT_STEP), height: TGT_H, width: RIGHT_W }}
                >
                  <div className="effb-target-head">
                    <span className="effb-target-icon" aria-hidden="true">
                      {option.kind === 'pool' ? <ClusterOutlined /> : <IdcardOutlined />}
                    </span>
                    <span className="effb-target-title" title={option.title}>{option.title}</span>
                    {!option.enabled ? <span className="effb-offline-tag">已停用</span> : null}
                  </div>
                  <div className="effb-target-sub" title={option.subTitle}>{option.subTitle}</div>
                  <div className="effb-target-actions">
                    <Select
                      size="small"
                      className="effb-target-effort-select"
                      aria-label={'连线到 ' + option.title + ' 的目标档位'}
                      value={chosenEffort}
                      options={TARGET_EFFORT_OPTIONS}
                      onChange={(val) => setTargetChoices((prev) => ({ ...prev, [option.key]: val }))}
                    />
                    <Tooltip title={'把客户端 ' + activeSource + ' 按目标档位 ' + chosenEffort + ' 连到 ' + option.title + '（暂存草稿，保存后生效）'}>
                      <Button
                        size="small"
                        type="primary"
                        ghost
                        icon={<PlusOutlined />}
                        aria-label={'接线到 ' + option.title}
                        onClick={() => onConnectTarget(option, chosenEffort)}
                      >
                        接线
                      </Button>
                    </Tooltip>
                  </div>
                </div>
              );
            })}
          </div>
        </div>
      </div>
      <div className="effb-graph-legend">
        <span><LinkOutlined /> 连线徽标显示目标档位（ultra→max 表示仅匹配声明 ultra 的目标，线上安全发 max）</span>
        <span>优先级层颜色图例：第 1 层 / 第 2 层 / 第 3 层 / 第 4 层 / 第 5 层+</span>
      </div>
    </div>
  );
}
