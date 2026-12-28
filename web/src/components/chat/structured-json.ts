import type { StatusTone } from './EventBlock';

export interface StructuredJsonVerdict {
  key: string;
  rawValue: string;
  label: string;
  tone: StatusTone;
}

export interface StructuredJsonField {
  key: string;
  label: string;
  value: string;
}

export interface StructuredJsonListField {
  key: string;
  label: string;
  items: string[];
}

export interface StructuredJsonMetaChip {
  key: string;
  value: string;
  displayValue: string;
  copyable: boolean;
}

export interface StructuredJsonSummary {
  kind: 'object' | 'array';
  count: number;
  formattedJson: string;
  isSemanticReport: boolean;
  verdict: StructuredJsonVerdict | null;
  proseFields: StructuredJsonField[];
  listFields: StructuredJsonListField[];
  metaChips: StructuredJsonMetaChip[];
}

const VERDICT_KEYS = ['verdict', 'decision', 'status', 'outcome', 'result', 'state', 'action'];

const PROSE_LABELS: Record<string, string> = {
  summary: '摘要',
  message: '说明',
  reason: '原因',
  explanation: '解释',
  analysis: '分析',
  conclusion: '结论',
  comment: '备注',
  notes: '笔记',
  report: '报告',
  description: '描述',
  details: '详情',
  recommendation: '建议'
};

const LIST_LABELS: Record<string, string> = {
  issues: '问题列表',
  findings: '发现项',
  blockers: '阻断项',
  warnings: '警告项',
  errors: '错误项',
  nextsteps: '下一步',
  next_steps: '下一步',
  recommendations: '建议列表',
  changes: '变更项'
};

const VERDICT_MAP: Record<string, { label: string; tone: StatusTone }> = {
  changes_requested: { label: '需修改', tone: 'attention' },
  request_changes: { label: '需修改', tone: 'attention' },
  needs_changes: { label: '需修改', tone: 'attention' },
  needs_revision: { label: '需修订', tone: 'attention' },
  blocked: { label: '已阻塞', tone: 'failed' },
  approved: { label: '通过', tone: 'success' },
  approve: { label: '通过', tone: 'success' },
  pass: { label: '通过', tone: 'success' },
  passed: { label: '通过', tone: 'success' },
  ok: { label: '正常', tone: 'success' },
  success: { label: '成功', tone: 'success' },
  completed: { label: '已完成', tone: 'success' },
  done: { label: '已完成', tone: 'success' },
  rejected: { label: '拒绝', tone: 'failed' },
  reject: { label: '拒绝', tone: 'failed' },
  fail: { label: '失败', tone: 'failed' },
  failed: { label: '失败', tone: 'failed' },
  error: { label: '错误', tone: 'failed' },
  pending: { label: '待处理', tone: 'running' },
  in_progress: { label: '进行中', tone: 'running' },
  running: { label: '运行中', tone: 'running' },
  cancelled: { label: '已取消', tone: 'cancelled' },
  canceled: { label: '已取消', tone: 'cancelled' }
};

function mapVerdict(key: string, rawValue: string): StructuredJsonVerdict {
  const normalized = rawValue.trim().toLowerCase().replace(/[\s-]+/g, '_');
  const mapped = VERDICT_MAP[normalized];
  if (mapped) {
    return { key, rawValue: rawValue.trim(), label: mapped.label, tone: mapped.tone };
  }
  return { key, rawValue: rawValue.trim(), label: rawValue.trim(), tone: 'neutral' };
}

function isCopyableMetaKey(key: string, val: string): boolean {
  return /(?:sha|commit|hash|id|digest|token|ref)$/i.test(key) || /^[0-9a-f]{32,64}$/i.test(val);
}

function formatMetaValue(val: string): string {
  if (/^[0-9a-f]{40,64}$/i.test(val)) {
    return `${val.slice(0, 8)}…${val.slice(-5)}`;
  }
  if (val.length > 48) {
    return `${val.slice(0, 28)}…${val.slice(-10)}`;
  }
  return val;
}

const MAX_JSON_INSPECT_LEN = 200_000;

export function parseStructuredJsonPayload(raw: string): StructuredJsonSummary | null {
  const trimmed = String(raw || '').trim();
  if (trimmed.length < 16 || trimmed.length > MAX_JSON_INSPECT_LEN) return null;

  const first = trimmed[0];
  const last = trimmed[trimmed.length - 1];
  const isObj = first === '{' && last === '}';
  const isArr = first === '[' && last === ']';
  if (!isObj && !isArr) return null;

  let parsed: unknown;
  try {
    parsed = JSON.parse(trimmed);
  } catch {
    return null;
  }

  if (parsed === null || typeof parsed !== 'object') return null;

  if (Array.isArray(parsed)) {
    if (parsed.length === 0) return null;
    return {
      kind: 'array',
      count: parsed.length,
      formattedJson: JSON.stringify(parsed, null, 2),
      isSemanticReport: false,
      verdict: null,
      proseFields: [],
      listFields: [],
      metaChips: []
    };
  }

  const record = parsed as Record<string, unknown>;
  const keys = Object.keys(record);
  if (keys.length === 0) return null;

  let verdict: StructuredJsonVerdict | null = null;
  const usedKeys = new Set<string>();

  for (const keyName of VERDICT_KEYS) {
    const matchedKey = keys.find((k) => k.toLowerCase() === keyName);
    if (matchedKey && typeof record[matchedKey] === 'string' && String(record[matchedKey]).trim()) {
      verdict = mapVerdict(matchedKey, String(record[matchedKey]));
      usedKeys.add(matchedKey);
      break;
    }
  }

  const proseFields: StructuredJsonField[] = [];
  const listFields: StructuredJsonListField[] = [];
  const metaChips: StructuredJsonMetaChip[] = [];

  for (const key of keys) {
    if (usedKeys.has(key)) continue;
    const val = record[key];
    const lowerKey = key.toLowerCase();

    if (typeof val === 'string' && val.trim() && lowerKey in PROSE_LABELS) {
      proseFields.push({ key, label: PROSE_LABELS[lowerKey], value: val.trim() });
      usedKeys.add(key);
      continue;
    }

    if (
      Array.isArray(val)
      && val.length > 0
      && lowerKey in LIST_LABELS
      && val.every((item) => typeof item === 'string' && item.trim())
    ) {
      listFields.push({ key, label: LIST_LABELS[lowerKey], items: val.map((item) => item.trim()) });
      usedKeys.add(key);
      continue;
    }

    if (typeof val === 'string' || typeof val === 'number' || typeof val === 'boolean') {
      const strVal = String(val).trim();
      if (strVal && strVal.length <= 120) {
        metaChips.push({
          key,
          value: strVal,
          displayValue: formatMetaValue(strVal),
          copyable: isCopyableMetaKey(key, strVal)
        });
      }
    }
  }

  const isSemanticReport = Boolean(verdict || proseFields.length > 0 || listFields.length > 0);

  return {
    kind: 'object',
    count: keys.length,
    formattedJson: JSON.stringify(parsed, null, 2),
    isSemanticReport,
    verdict,
    proseFields,
    listFields,
    metaChips
  };
}
