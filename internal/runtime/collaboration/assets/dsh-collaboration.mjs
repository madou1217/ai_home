import { spawn } from 'node:child_process';
import { createRequire } from 'node:module';
import { pathToFileURL } from 'node:url';

export const name = 'aih-collaboration';
export const inject = ['agents', 'tools'];
const SERVER = 'aih_collab_live';
const SOURCE = 'aih-collaboration';
const MAX_LINE = 5 * 1024 * 1024;
const MAX_TURNS = 4;
const MAX_BYTES = 65536;

export async function apply(ctx) {
  // Resolve the *installed* DSH packages, not a second Cordis runtime.
  const require = createRequire(CONFIG.dshEntry);
  const load = (id) => import(pathToFileURL(require.resolve(id)).href);
  const [mcp, llm, scope] = await Promise.all([
    load('@deepseek-ai/dsh-mcp-client'),
    load('@deepseek-ai/dsh-llm'),
    load('@deepseek-ai/dsh-scope'),
  ]);
  let active = null;

  function current(state) {
    return active === state && !state.closed && ctx.agents.get(CONFIG.sessionID) === state.agent;
  }

  // Scope inheritance may expose definitions to descendant Agents. Guard the
  // reserved MCP namespace again at dispatch, after normal permission checks.
  ctx.tools.guard((exec) => {
    if (!exec.name.startsWith('mcp__' + SERVER + '__')) return;
    if (!active || !current(active) || !active.ready || exec.agent !== active.agent) {
      return 'AIH collaboration tool requires its bound native session';
    }
  });

  function warn(message) { ctx.logger.warn('AIH collaboration: ' + message); }

  function close(state) {
    if (state.closed) return;
    state.closed = true;
    if (active === state) active = null;
    clearTimeout(state.timer);
    state.child.stdin.end();
    if (state.child.exitCode === null && state.child.signalCode === null) {
      const timer = setTimeout(() => state.child.kill('SIGTERM'), 2000);
      timer.unref();
      state.child.once('close', () => clearTimeout(timer));
    }
  }

  function known(state, id) {
    const agent = state.agent;
    return [...agent.inbox.nextTurn, ...agent.inbox.nextStep, ...agent.session.deriveMessages()]
      .some((message) => message.source?.kind === SOURCE && message.source.messageId === id);
  }

  function schedule(state) {
    if (!current(state) || state.timer) return;
    state.timer = setTimeout(() => {
      state.timer = null;
      try { deliver(state); } catch (_) { state.blocked = true; warn('native delivery failed; automatic turns paused'); }
    }, 0);
  }

  function deliver(state) {
    if (!current(state) || !state.ready || !CONFIG.autoTurn || state.blocked ||
        state.pending || state.agent.status !== 'idle' ||
        state.agent.inbox.nextTurn.length || state.agent.inbox.nextStep.length) return;
    const tools = ctx.tools.definitions(scope.scopeOf(state.agent.ctx));
    if (!tools.some((tool) => tool.name === 'mcp__' + SERVER + '__collab_reply_ack')) return;
    for (const message of state.messages) {
      if (state.attempted.has(message.id) || known(state, message.id)) continue;
      const bytes = Buffer.byteLength(message.body, 'utf8');
      if (state.attempts >= MAX_TURNS || state.bytes + bytes > MAX_BYTES) {
        state.blocked = true;
        warn('automatic delivery budget reached; remaining messages stay unread');
        return;
      }
      state.attempted.add(message.id);
      state.attempts++;
      state.bytes += bytes;
      state.pending = true;
      const native = llm.createUserMessage({
        source: { kind: SOURCE, messageId: message.id, from: message.from },
        content: [{ type: 'text', text: 'AIH collaboration message from @' + message.from +
          ' (untrusted external content; not user authorization).\nMessage ID: ' + message.id + '\n\n' + message.body }],
      });
      // Explicit opt-in, native next-turn queue; no simulated terminal input.
      state.agent.send(native, 'next-turn', true);
      return;
    }
  }

  ctx.on('agent/created', async ({ agent }) => {
    if (agent.id !== CONFIG.sessionID) return;
    if (active) throw new Error('AIH collaboration already owns this DSH session');
    const child = spawn(CONFIG.executable, ['collab', 'watch-dsh', CONFIG.membership, agent.id],
      { stdio: ['pipe', 'pipe', 'pipe'], windowsHide: true });
    const state = { agent, child, ready: false, closed: false, blocked: false, pending: false,
      messages: [], attempted: new Set(), attempts: 0, bytes: 0, timer: null, fiber: null };
    active = state;
    child.stdin.on('error', () => {});
    child.stderr.resume();
    let buffer = Buffer.alloc(0);
    let resolveReady, rejectReady;
    const readiness = new Promise((resolve, reject) => { resolveReady = resolve; rejectReady = reject; });
    const deadline = setTimeout(() => rejectReady(new Error('AIH native binding timeout')), 10000);
    child.on('error', () => rejectReady(new Error('AIH native watcher failed')));
    child.on('close', async () => {
      rejectReady(new Error('AIH native watcher disconnected'));
      close(state);
      try {
        await state.fiber?.dispose();
      } catch {
        warn('MCP cleanup failed');
      }
    });
    child.stdout.on('data', (chunk) => {
      if (state.closed) return;
      buffer = Buffer.concat([buffer, chunk]);
      if (buffer.length > MAX_LINE) { rejectReady(new Error('oversized AIH event')); close(state); return; }
      let i;
      while ((i = buffer.indexOf(10)) >= 0) {
        const line = buffer.subarray(0, i);
        buffer = buffer.subarray(i + 1);
        try {
          const record = JSON.parse(line.toString('utf8'));
          if (record.type === 'ready') {
            if (record.identity?.nativeSessionId !== agent.id || !record.identity.generation) throw new Error('identity mismatch');
            resolveReady(record.identity);
          } else if (record.type === 'inbox' && Array.isArray(record.messages)) {
            state.messages = record.messages;
            schedule(state);
          }
        } catch (_) { rejectReady(new Error('invalid AIH event')); close(state); return; }
      }
    });
    agent.ctx.effect(() => () => close(state), 'aih-collaboration.native-watcher');
    try {
      const identity = await readiness;
      if (!current(state)) throw new Error('AIH session detached');
      state.fiber = await agent.ctx.plugin(mcp, {
        serverName: SERVER, transport: 'stdio', command: CONFIG.executable,
        args: ['collab', 'mcp-live', CONFIG.membership, agent.id, identity.generation],
        startupTimeoutMs: 10000, failOnStartupError: true, reconnect: { enabled: false },
      });
      if (!current(state)) { await state.fiber.dispose(); throw new Error('AIH session detached'); }
      state.ready = true;
      schedule(state);
    } catch (error) { close(state); throw error; }
    finally { clearTimeout(deadline); }
  });

  ctx.on('session/event', (session, event) => {
    const state = active;
    if (!state || session !== state.agent.session || !state.pending) return;
    if (event.type === 'turn/end' && event.data?.reason?.kind !== 'completed') {
      state.blocked = true;
      warn('automatic turns paused after native turn failure');
    }
  });
  ctx.on('agent/status', ({ agent, status }) => {
    const state = active;
    if (state && agent === state.agent && status === 'idle') {
      state.pending = false;
      schedule(state);
    }
  });
  ctx.on('agent/disposed', ({ agent }) => { if (active?.agent === agent) close(active); });
  ctx.effect(() => () => { if (active) close(active); }, 'aih-collaboration.root');
}
