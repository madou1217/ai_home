// DSH 0.2.1-rc.5 Cordis plugin. No local command or filesystem execution.
import net from 'node:net';

export const name = 'aih-native-authority';
export const inject = ['tools'];

const frameLimit = 4 * 1024 * 1024;
const expectedNames = ['read_file', 'list_directory', 'create_file', 'replace_file', 'run_command'];

function exchange(socket, request, signal) {
  return new Promise((resolve, reject) => {
    if (signal?.aborted) { reject(new Error('authority request cancelled')); return; }
    const data = Buffer.from(JSON.stringify(request) + '\n');
    if (data.length > frameLimit) { reject(new Error('authority request too large')); return; }
    const conn = net.createConnection(socket);
    let chunks = [];
    let size = 0;
    let settled = false;
    const timer = setTimeout(() => finish(new Error('authority response deadline')), 31 * 60 * 1000);
    const abort = () => finish(new Error('authority request cancelled; outcome may be unresolved'));
    function finish(err, result) {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      signal?.removeEventListener('abort', abort);
      conn.destroy();
      chunks = [];
      if (err) reject(err); else resolve(result);
    }
    signal?.addEventListener('abort', abort, { once: true });
    if (signal?.aborted) { abort(); return; }
    conn.once('connect', () => conn.write(data));
    conn.on('data', chunk => {
      size += chunk.length;
      if (size > frameLimit) { finish(new Error('authority response too large')); return; }
      chunks.push(chunk);
      if (!chunk.includes(10)) return;
      try {
        const raw = Buffer.concat(chunks);
        const end = raw.indexOf(10);
        if (end !== raw.length - 1) throw new Error('unexpected authority frame');
        const value = JSON.parse(raw.subarray(0, end).toString('utf8'));
        if (typeof value.success !== 'boolean' || typeof value.text !== 'string') throw new Error('invalid authority response');
        finish(null, value);
      } catch (error) { finish(error); }
    });
    conn.once('error', error => finish(error));
    conn.once('end', () => finish(new Error('authority disconnected without result')));
    conn.once('close', () => finish(new Error('authority connection closed')));
  });
}

export async function apply(ctx) {
  const socket = process.env.AIH_DSH_SOCKET;
  const nonce = process.env.AIH_DSH_NONCE;
  const defs = JSON.parse(process.env.AIH_DSH_TOOLS ?? 'null');
  // Never admit a partially configured plugin or silently use local tools.
  if (!socket?.startsWith('/') || !/^[0-9a-f-]{36}$/.test(nonce ?? '') ||
      !Array.isArray(defs) || defs.length !== expectedNames.length ||
      defs.some((def, index) => def.name !== expectedNames[index] || def.type !== 'function' ||
        def.inputSchema?.type !== 'object' || def.inputSchema.additionalProperties !== false)) {
    throw new Error('invalid AIH authority tool configuration');
  }
  const names = new Set(expectedNames.map(n => 'aih_' + n));
  // The installed DSH version implements monotonic global guards. Even an
  // allow result from a pre-execute listener cannot override this denial.
  ctx.tools.guard(exec => names.has(exec.name) ? undefined : 'Only AIH authority tools may execute in this profile');
  for (const def of defs) {
    ctx.tools.register({
      name: 'aih_' + def.name,
      description: def.description,
      parameters: def.inputSchema,
      output: {
        schema: {
          type: 'object', additionalProperties: false,
          required: ['success', 'text'],
          properties: { success: { type: 'boolean' }, text: { type: 'string' } },
        },
        render(_args, value) { return [{ type: 'text', text: value.text }]; },
      },
      async execute(args, exec) {
        const callId = String(exec.callId);
        const sessionId = exec.agent?.session?.id;
        if (typeof sessionId !== 'string' || !sessionId) throw new Error('authority tool requires the admitted DSH session');
        return await exchange(socket, { nonce, action: 'call', sessionId, callId, tool: def.name, arguments: args }, exec.signal);
      },
    });
  }
  // Only after every registration and the guard succeeded.
  const ready = await exchange(socket, { nonce, action: 'ready' });
  if (!ready.success || ready.text !== 'aih-dsh-tools-v1') throw new Error('authority plugin readiness rejected');
}
