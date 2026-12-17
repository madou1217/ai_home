'use strict';

// A self-contained, read-only UI contribution. Only count submitted text;
// there is no access to the browser selection, clipboard or editor history.
module.exports = {
  apply(ctx) {
    ctx.aih.register('example.text-stats.editor', (request) => {
      if (request?.schemaVersion !== 1) throw new Error('unsupported_schema_version');
      if (request.kind === 'describe') {
        return {
          schemaVersion: 1,
          title: '文本统计',
          actions: [{ name: 'count', label: '统计文本', mode: 'read' }]
        };
      }
      const text = request.params?.text;
      if (request.kind !== 'call' || request.action !== 'count' || request.phase !== 'execute'
          || typeof text !== 'string' || text.length > 32000) throw new Error('invalid_text');
      return {
        bytes: Buffer.byteLength(text, 'utf8'),
        characters: Array.from(text).length,
        lines: text ? text.split(/\r\n|\r|\n/).length : 0
      };
    });
  }
};
