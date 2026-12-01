'use strict';

const { execFile } = require('node:child_process');
const { promisify } = require('node:util');
const path = require('node:path');
const exec = promisify(execFile);
const id = 'example.scheduled-task.echo';

module.exports = {
  apply(ctx) {
    ctx.aih.register(id, async (request, context) => {
      if (request?.schemaVersion !== 1) throw new Error('unsupported_schema_version');
      if (request.kind === 'describe') {
        return {
          schemaVersion: 1,
          label: '示例 · 执行脚本',
          description: '启动插件包内的独立脚本，并将输出作为任务摘要。',
          timeoutMs: 10000,
          params: [
            { key: 'message', label: '消息', type: 'string', required: true },
            { key: 'uppercase', label: '转为大写', type: 'boolean' },
          ],
        };
      }
      if (request.kind !== 'run') throw new Error('unsupported_operation');
      const { message, uppercase } = request.params || {};
      if (typeof message !== 'string') return { schemaVersion: 1, status: 'error', error: 'invalid_message' };
      try {
        const { stdout } = await exec(process.execPath, [
          path.join(__dirname, 'task.js'), message, uppercase === true ? '1' : '0'
        ], { signal: context.signal, maxBuffer: 8192, windowsHide: true });
        return { schemaVersion: 1, status: 'ok', summary: stdout.trim().slice(0, 400) };
      } catch (_) {
        return { schemaVersion: 1, status: 'error', error: context.signal.aborted ? 'script_cancelled' : 'script_failed' };
      }
    });
  },
};
