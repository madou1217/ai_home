import type { AppDeskInstance } from './app-desk-api';

export const cliTerminalHint = '按启动进程是否连接控制终端区分。无终端 CLI 可包含脚本和批量任务，不能据此判断是谁启动的。';

export function cliTerminalLabel(row: AppDeskInstance): string {
  if (row.kind !== 'cli' || typeof row.cliTerminal !== 'boolean') return '';
  return row.cliTerminal ? '有终端' : '无终端';
}

/** Only split a verified live total. Older servers cannot supply this breakdown. */
export function liveCliSummary(live: AppDeskInstance[]): string {
  let attached = 0, detached = 0, unknown = 0, other = 0;
  for (const row of live) {
    if (row.kind !== 'cli') other++;
    else if (row.cliTerminal === true) attached++;
    else if (row.cliTerminal === false) detached++;
    else unknown++;
  }
  if (!attached && !detached) return '';
  return [
    attached && `有终端 CLI ${attached}`,
    detached && `无终端 CLI ${detached}`,
    unknown && `终端未知 CLI ${unknown}`,
    other && `其他应用 ${other}`
  ].filter(Boolean).join(' · ');
}
