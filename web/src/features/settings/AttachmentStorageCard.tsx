import { useEffect, useRef, useState } from 'react';
import { ReloadOutlined } from '@ant-design/icons';
import AppButton from '@/components/ui/AppButton';
import InlineNote from '@/components/ui/InlineNote';
import SettingSection from '@/components/ui/SettingSection';
import SettingStatusTag from '@/components/ui/SettingStatusTag';
import Reveal from '@/components/ui/Reveal';
import { resolveActiveTransportTarget, subscribeTransportTargetChange } from '@/services/webui-auth-transport';
import { readAttachmentStorage, sameAttachmentServer, type AttachmentInspection, type QueueSummary } from './attachment-storage-api';
import './attachment-storage.css';

const labels: Record<string, string> = {
  snapshot_unverified: '文件身份未确认', snapshot_invalid: '回收记录无效', file_identity_changed: '文件身份已变化',
  filesystem_retry: '文件系统操作失败，等待重试', upload_record_invalid: '上传记录无效',
  upload_has_reference: '上传目录仍有附件引用', upload_identity_changed: '上传目录身份已变化',
  upload_active: '上传仍在运行', upload_reservation_exists: '仍有上传预约，暂缓附件清理', other: '其他原因',
  reference_coverage_incomplete: '数据库引用覆盖不足', root_unavailable: '附件目录不可用',
  directory_unreadable: '目录无法读取', entry_unreadable: '目录项无法读取',
  unknown_directory: '未知目录未扫描', nonregular_entry: '非普通文件未扫描',
  entry_limit: '已达到扫描上限', deadline: '检查超时',
};
function reasonLabel(reason: string): string {
  return Object.prototype.hasOwnProperty.call(labels, reason) ? labels[reason] : '其他原因';
}
function bytes(n: number): string {
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB'];
  let unit = 0, value = n;
  while (value >= 1024 && unit < units.length - 1) { value /= 1024; unit++; }
  return value.toLocaleString('zh-CN', { maximumFractionDigits: unit ? 1 : 0 }) + ' ' + units[unit];
}
function date(n: number): string { return new Date(n).toLocaleString('zh-CN', { hour12: false }); }

function QueueDetails({ title, queue }: { title: string; queue: QueueSummary }) {
  const reasons = Object.entries(queue.reasons).filter(([, n]) => n > 0);
  return (
    <section className="attachment-storage-queue">
      <h3>{title}</h3>
      <dl className="attachment-storage-metrics">
        <div><dt>待处理</dt><dd>{queue.pending}</dd></div>
        <div><dt>已到期（含于待处理）</dt><dd>{queue.due}</dd></div>
        <div><dt>阻塞</dt><dd className={queue.blocked ? 'attachment-storage-warn' : undefined}>{queue.blocked}</dd></div>
        <div><dt>其他主机</dt><dd>{queue.otherHost}</dd></div>
        {queue.unknown > 0 && <div><dt>未知状态</dt><dd>{queue.unknown}</dd></div>}
      </dl>
      {reasons.length > 0 && <ul className="attachment-storage-reasons" aria-label={title + '原因'}>
        {reasons.map(([code, count]) => <li key={code}><span>{reasonLabel(code)}</span><span>{count}</span></li>)}
      </ul>}
    </section>
  );
}

function InspectionDetails({ report }: { report: AttachmentInspection }) {
  const [expanded, setExpanded] = useState(false);
  const { inventory: i } = report;
  const classes = [
    ['已登记附件', i.registered], ['受管任务', i.trackedWork],
    ['孤立候选', i.unreferencedCandidates], ['暂未分类', i.unclassified],
  ] as const;
  return (
    <div className="attachment-storage-report">
      <div className="attachment-storage-meta">检查时间：{date(report.observedAt)} · 已检查 {i.examinedEntries} / {i.entryLimit} 个目录项</div>
      {!i.complete && <InlineNote tone="warning" description={i.incompleteReasons.map(reasonLabel).join('；') || '扫描范围未完全覆盖'}>结果不完整，以下为已观察的数据。</InlineNote>}
      {!i.referenceCoverageComplete && <InlineNote tone="warning">引用覆盖不足，已停止生成孤立候选。</InlineNote>}
      <dl className="attachment-storage-overview">
        <div><dt>目录逻辑大小</dt><dd>{bytes(i.total.logicalBytes)}</dd><small>{i.total.files} 个普通文件</small></div>
        <div><dt>数据库附件引用</dt><dd>{report.references.records}</dd><small>{report.references.uniquePaths} 个独立路径（全库）</small></div>
      </dl>
      <section className="attachment-storage-group">
        <h3>文件分类</h3>
        <dl className="attachment-storage-lines">
          {classes.map(([label, value]) => <div key={label}><dt>{label}</dt><dd>{value.files} 个 · {bytes(value.logicalBytes)}</dd></div>)}
        </dl>
      </section>
      <QueueDetails title="附件回收队列" queue={report.releases} />
      <QueueDetails title="未完成上传队列" queue={report.uploads} />
      <section className="attachment-storage-group">
        <div className="attachment-storage-heading"><h3>历史孤立文件候选</h3>
          {i.candidates.length > 0 && <AppButton size="small" appVariant="quiet" disableDebounce aria-expanded={expanded} onClick={() => setExpanded(v => !v)}>{expanded ? '收起清单' : '查看清单（' + i.candidates.length + '）'}</AppButton>}
        </div>
        <p className="attachment-storage-meta">仅表示暂未观察到引用，不代表可以删除。{i.candidateListTruncated ? '仅展示前 50 条候选。' : ''}</p>
        {i.candidates.length === 0 && <p className="attachment-storage-meta">{i.referenceCoverageComplete ? '本次检查未发现候选文件。' : '本次未生成候选清单。'}</p>}
        <Reveal open={expanded}>
          <ul className="attachment-storage-candidates">
            {i.candidates.map((c, index) => <li key={c.relativePath + ':' + index}><span className="attachment-storage-path">{c.relativePath}</span><span className="attachment-storage-meta">{bytes(c.logicalBytes)} · {date(c.modifiedAt)}</span></li>)}
          </ul>
        </Reveal>
      </section>
      <p className="attachment-storage-meta">仅检查 AIH 聊天附件目录；逻辑大小不等于磁盘实际分配空间，不含原生 CLI 历史目录。</p>
    </div>
  );
}

export default function AttachmentStorageCard() {
  const [report, setReport] = useState<AttachmentInspection | null>(null);
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const target = useRef(resolveActiveTransportTarget());
  const active = useRef<AbortController | null>(null);

  useEffect(() => {
    const clearIfChanged = () => {
      const next = resolveActiveTransportTarget();
      if (sameAttachmentServer(target.current, next)) return;
      target.current = next;
      active.current?.abort();
      active.current = null;
      setReport(null); setError(''); setBusy(false);
    };
    const unsubscribe = subscribeTransportTargetChange(clearIfChanged);
    window.addEventListener('popstate', clearIfChanged);
    window.addEventListener('hashchange', clearIfChanged);
    window.addEventListener('focus', clearIfChanged);
    clearIfChanged();
    return () => {
      unsubscribe();
      window.removeEventListener('popstate', clearIfChanged);
      window.removeEventListener('hashchange', clearIfChanged);
      window.removeEventListener('focus', clearIfChanged);
      active.current?.abort(); active.current = null;
    };
  }, []);

  const inspect = async () => {
    active.current?.abort();
    const controller = new AbortController();
    const bound = resolveActiveTransportTarget();
    target.current = bound;
    active.current = controller;
    setReport(null); setError(''); setBusy(true);
    const valid = () => active.current === controller && !controller.signal.aborted &&
      sameAttachmentServer(bound, resolveActiveTransportTarget());
    try {
      const next = await readAttachmentStorage(bound, controller.signal);
      if (valid()) setReport(next);
    } catch (e) {
      if (valid()) setError(e instanceof Error ? e.message : '附件存储检查失败，请重试。');
    } finally {
      if (active.current === controller) { active.current = null; setBusy(false); }
    }
  };

  return (
    <SettingSection className="attachment-storage-card" title="附件存储" description="检查当前 Server 的附件占用和异常任务。只读，不删除文件。"
      status={<SettingStatusTag status={busy ? 'saving' : error ? 'error' : 'unset'} label={busy ? '检查中' : error ? '检查失败' : '只读'} compact />}
      extra={<AppButton size="small" icon={<ReloadOutlined />} disableDebounce loading={busy} onClick={() => void inspect()}>{report ? '重新检查' : '检查附件'}</AppButton>}>
      {error && <InlineNote tone="error">{error}</InlineNote>}
      {!report && !error && <p className="attachment-storage-meta">{busy ? '正在检查当前 Server…' : '按需检查，不在后台持续扫描。切换 Server 后请重新检查。'}</p>}
      {report && <InspectionDetails report={report} />}
    </SettingSection>
  );
}
