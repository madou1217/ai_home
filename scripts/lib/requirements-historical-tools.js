'use strict';

// Only query sealed attempts with missing model observations. These are
// read-time diagnostics, not input to identity, recovery or release checks.
const present = (value) => typeof value === 'string' && value.trim() !== '';
const positive = (value) => Number.isSafeInteger(value) && value > 0;
const safeId = (id) => typeof id === 'string' && /^[A-Za-z0-9_-]{1,96}$/.test(id);
const invalid = () => new Error('历史工具诊断与封存的执行记录不匹配');

function targets(item, runs) {
  if (!item?.workflow || !Array.isArray(runs) || !safeId(item.id)) throw invalid();
  // An unclaimed staged card can still be at revision zero.
  if (runs.length && !positive(item.executionRevision)) throw invalid();
  const result = [];
  for (const [index, run] of runs.entries()) {
    if (run?.stage !== 'do' || !['paused', 'failed'].includes(run.status) || item.activeStageRunId === run.id
      || run.controlIntent || run.unconfirmed || run.recovery || run.deferredLoopId || !run.boundarySha
      || run.requested?.provider !== 'codex' || run.observed?.provider !== 'codex'
      || (run.observed.model !== undefined && run.observed.model !== '')) continue;
    if (!safeId(run.id) || !positive(run.revision) || run.revision > item.executionRevision
      || !present(run.sessionId) || !present(run.nativeThreadId) || !present(run.turnId) || run.boundaryTurnId !== run.turnId
      || !positive(run.cursor) || !present(run.requested.accountRef) || run.observed.accountRef !== run.requested.accountRef
      || typeof run.boundarySha !== 'string' || !/^(?:[a-f0-9]{40}|[a-f0-9]{64})$/.test(run.boundarySha)) throw invalid();
    result.push(index);
  }
  if (result.length) {
    const turns = runs.map((run) => run?.turnId).filter(present);
    if (new Set(runs.map((run) => run?.id)).size !== runs.length || new Set(turns).size !== turns.length) throw invalid();
  }
  return result;
}

function summary(item, run, record) {
  if (!record || record.requirementId !== item.id || record.stageRunId !== run.id || record.revision !== run.revision
    || record.turnId !== run.turnId || record.cursor !== run.cursor || record.shellComparison !== undefined) throw invalid();
  const { unknownCount, firstUnknownSeq, pending, terminalUnknown, modelCheck } = record;
  if (!Number.isSafeInteger(unknownCount) || unknownCount < 0 || unknownCount >= run.cursor || unknownCount >= 32768
    || !Number.isSafeInteger(firstUnknownSeq) || firstUnknownSeq < 0 || firstUnknownSeq > run.cursor - unknownCount
    || (unknownCount === 0) !== (firstUnknownSeq === 0) || (unknownCount && run.cursor - firstUnknownSeq >= 32768)
    || typeof pending !== 'boolean' || typeof terminalUnknown !== 'boolean'
    || !['matched', 'mismatch', 'unavailable'].includes(modelCheck)) throw invalid();
  return { modelCheck, unknownCount, firstUnknownSeq, pending, terminalUnknown };
}

// Budget includes rereads and retries across the entire export, not per card.
function historicalReader(get) {
  let remaining = 32;
  return async (item, runs) => {
    const entries = [];
    for (const index of targets(item, runs)) {
      if (--remaining < 0) throw new Error('历史诊断读取超过 32 次，请缩小范围');
      const run = runs[index];
      const { evidence } = await get(`/${item.id}/stage-runs/${run.id}/tool-evidence`);
      const stats = summary(item, run, evidence);
      entries.push({ requirementId: item.id, stageRunId: run.id, revision: run.revision,
        turnId: run.turnId, cursor: run.cursor, ...stats });
    }
    return entries;
  };
}

function historicalSummary(item, { runs, historicalTools }) {
  const indices = targets(item, runs);
  if (!Array.isArray(historicalTools) || historicalTools.length !== indices.length) throw invalid();
  return indices.map((index, i) => ({ runIndex: index, ...summary(item, runs[index], historicalTools[i]) }));
}

module.exports = { historicalReader, historicalSummary };
