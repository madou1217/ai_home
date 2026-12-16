'use strict';

const { isDeepStrictEqual } = require('node:util');
const { historicalReader } = require('./requirements-historical-tools');
const { readTimeline } = require('./requirements-timeline');

const LIMIT = 64 * 1024 * 1024;
const MAX_CARDS = 200;
const MAX_PAGES = 128;
const MAX_PASSES = 4;
const raw = '/events?view=raw&scope=all&stage=all&limit=';

// Every exported card is auditable, including the dependencies added during
// collection. Never substitute a similarly named card on retry.
function select(snapshot, { ids, prefix }) {
  const items = snapshot?.requirements;
  if (!Array.isArray(items)) throw new Error('需求快照缺失');
  const index = new Map(items.map((v) => [v.id, v]));
  if (index.size !== items.length) throw new Error('需求 ID 重复');
  const selected = prefix ? items.filter((v) => v.title?.startsWith(prefix)).map((v) => v.id) : ids;
  if (!selected.length) throw new Error('没有匹配的需求');
  const cards = new Map();
  function include(id) {
    if (typeof id !== 'string' || !/^[A-Za-z0-9_-]{1,96}$/.test(id) || !index.has(id)) {
      throw new Error('需求或强制前置缺失，无法采集');
    }
    if (!cards.has(id)) cards.set(id, index.get(id));
    if (cards.size > MAX_CARDS) throw new Error('范围超过 200 卡，请缩小导出范围');
  }
  for (const id of selected) include(id);
  // Map iterators visit new entries in insertion order. Shared or cyclic
  // references never enqueue an ID twice; validity is checked by the audit.
  for (const card of cards.values()) {
    if (card.requirePublishedDependencies !== true) continue;
    for (const dep of card.dependsOn || []) include(dep);
    for (const change of card.interventions || []) if (change.worktree) include(change.worktree.baseRequirementId);
  }
  return { cards, primary: new Set(selected) };
}

async function runsFor(get, id) {
  const { runs } = await get('/' + id + '/stage-runs');
  if (!Array.isArray(runs)) throw new Error('阶段记录缺失');
  return runs;
}

async function collectPage(get, item, budget, history) {
  const { id } = item;
  const query = '/' + id + raw + '500';
  function charge(value) {
    budget -= Buffer.byteLength(JSON.stringify(value));
    if (budget < 0) throw new Error('事件超过 64 MiB，请缩小导出范围');
    return value;
  }
  const first = charge(await get(query));
  if ('historicalTools' in first) throw new Error('原始事件响应包含独立诊断字段');
  const head = { ...first, requirementId: id, older: [] };
  const cursors = new Set();
  let page = head.page;
  while (page?.hasMore) {
    const before = page.nextCursor;
    if (typeof before !== 'string' || !/^[a-zA-Z0-9_-]{1,1024}$/.test(before)
      || cursors.has(before) || cursors.size >= MAX_PAGES - 1) throw new Error('事件游标重复、无效或页数超限');
    cursors.add(before);
    const older = charge(await get(query + '&before=' + before));
    head.older.push({ ...older, before });
    page = older.page;
  }
  readTimeline(id, head, (valid) => { if (!valid) throw new Error('原始事件链不完整'); });
  if (item.workflow) {
    head.runs = charge(await runsFor(get, id));
    if (history) head.historicalTools = charge(await history(item, head.runs));
  }
  return head;
}

// A bulk export can span several automatic dispatches. Bracket collection
// with card reads AND recheck event heads and runs, which can move even when
// a projected card hasn't changed. Retry only dirty cards, not every page.
async function collectEvidence(get, selection) {
  const board = async () => select((await get('')).snapshot, selection);
  const history = selection.historicalTools ? historicalReader(get) : null;
  const initial = await board();
  let cards = initial.cards;
  const cache = new Map();
  let bytes = 0;
  let reads = 0;
  for (let pass = 1; pass <= MAX_PASSES; pass++) {
    for (const [id, item] of cards) {
      if (cache.has(id)) continue;
      const head = await collectPage(get, item, LIMIT - bytes, history);
      const size = Buffer.byteLength(JSON.stringify(head));
      bytes += size;
      if (bytes > LIMIT) throw new Error('事件超过 64 MiB，请缩小导出范围');
      cache.set(id, { head, size });
      reads++;
    }
    const changed = new Set();
    for (const [id, { head }] of cache) {
      const latest = await get('/' + id + raw + '1');
      if (latest.page?.afterCursor !== head.page.afterCursor || !isDeepStrictEqual(latest.events?.[0], head.events[0])
        || (head.runs && !isDeepStrictEqual(await runsFor(get, id), head.runs))
        || (head.historicalTools && !isDeepStrictEqual(await history(cards.get(id), head.runs), head.historicalTools))) changed.add(id);
    }
    const { cards: next, primary } = await board();
    if (!isDeepStrictEqual(primary, initial.primary) || next.size !== cards.size || [...cards.keys()].some((id) => !next.has(id))) {
      throw new Error('导出范围发生变化，请重新确认');
    }
    for (const [id, item] of next) if (!isDeepStrictEqual(cards.get(id), item)) changed.add(id);
    if (!changed.size) {
      const requirements = [...next.values()];
      const pages = requirements.map(({ id }) => cache.get(id).head);
      return { snapshot: { requirements }, timeline: { pages }, pass, reads };
    }
    for (const id of changed) {
      bytes -= cache.get(id).size;
      cache.delete(id);
    }
    cards = next;
  }
  throw new Error('连续读取仍有变化，未导出混合版本；请缩小范围或待阶段稳定');
}

module.exports = { collectEvidence, LIMIT };
