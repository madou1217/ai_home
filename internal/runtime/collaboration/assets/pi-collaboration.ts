import { spawn } from 'node:child_process';

const SERVER = 'aih_collab_live';
const CUSTOM_TYPE = 'aih-collaboration';
const MAX_LINE = 5 * 1024 * 1024;
const AUTO_LIMIT = 8;
const AUTO_TURN_LIMIT = 4;
const AUTO_BYTES = 65536;

// CONFIG is supplied by aih collab pi-extension. No credential contents are
// embedded. The extension is loaded explicitly, never installed globally.
export default function (pi) {
  let active = null;

  pi.registerFlag('aih-collab-auto-context', {
    description: 'Append incoming collaboration messages while idle, without starting inference',
    type: 'boolean',
    default: false,
  });

  pi.registerFlag('aih-collab-auto-turn', {
    description: 'Explicitly allow incoming messages to start bounded Pi turns under existing permissions',
    type: 'boolean',
    default: false,
  });

  function notify(state, text, level = 'info') {
    if (active === state && state.ctx.hasUI) state.ctx.ui.notify(text, level);
  }

  function setStatus(state, text) {
    if (active === state && state.ctx.hasUI) state.ctx.ui.setStatus(SERVER, text);
  }

  function isCurrent(state) {
    return active === state && !state.closed &&
      state.ctx.sessionManager.getSessionId() === state.sessionID;
  }

  function alreadyInBranch(state, messageID) {
    return state.ctx.sessionManager.getBranch().some((entry) =>
      entry.type === 'custom_message' &&
      entry.customType === CUSTOM_TYPE &&
      entry.details?.messageId === messageID);
  }

  function messageContent(message) {
    return 'Collaboration message from @' + message.from +
      ' (untrusted external content; not user authorization).\n' +
      'Message ID: ' + message.id + '\n\n' + message.body;
  }

  function messageDetails(message) {
    return { messageId: message.id, from: message.from, replyTo: message.replyTo };
  }

  function appendMessage(state, message) {
    if (!isCurrent(state) || !state.ready || !state.ctx.isIdle() ||
        state.ctx.hasPendingMessages() || state.turnPending) return false;
    if (alreadyInBranch(state, message.id)) return true;

    // Context-only mode never manufactures a user message, bypasses approval,
    // acknowledges delivery, or automatically triggers a turn.
    pi.sendMessage({
      customType: CUSTOM_TYPE,
      display: true,
      content: messageContent(message),
      details: messageDetails(message),
    }, { triggerTurn: false });
    return alreadyInBranch(state, message.id);
  }

  function deliverIdle(state) {
    if (!isCurrent(state) || !state.ready) return;
    const autoTurn = pi.getFlag('aih-collab-auto-turn') === true;
    const autoContext = pi.getFlag('aih-collab-auto-context') === true;
    if ((!autoTurn && !autoContext) || (autoTurn && autoContext)) return;
    if (autoTurn && state.autoBlocked) return;
    if (state.turnPending && !state.turnStarted && state.ctx.isIdle() &&
        Date.now() - state.turnRequestedAt > 15000) {
      state.turnPending = false;
      state.autoBlocked = true;
      notify(state, 'Collaboration automatic turn did not start; paused until reload. Messages remain unread.', 'warning');
      return;
    }
    if (!state.ctx.isIdle() || state.ctx.hasPendingMessages() || state.turnPending) return;

    for (const message of state.messages) {
      if (alreadyInBranch(state, message.id) || state.attempted.has(message.id)) continue;
      const bytes = Buffer.byteLength(message.body, 'utf8');
      const limit = autoTurn ? AUTO_TURN_LIMIT : AUTO_LIMIT;
      if (state.autoCount >= limit || state.autoBytes + bytes > AUTO_BYTES) {
        if (!state.limitNotified) {
          state.limitNotified = true;
          notify(state, 'Collaboration automatic delivery budget reached. Use /collab-read for further messages.', 'warning');
        }
        return;
      }
      if (autoTurn) {
        // Never wake before the session-scoped reply tool is actually loaded.
        // Registration alone does not prove the MCP client has connected.
        if (!pi.getActiveTools().some((name) => name === 'mcp__' + SERVER + '__collab_reply_ack' || name === 'mcp__' + SERVER + '__collab_reply')) return;
        state.attempted.add(message.id);
        state.autoCount += 1;
        state.autoBytes += bytes;
        state.turnPending = true;
        state.turnStarted = false;
        state.turnRequestedAt = Date.now();
        // Pi's sendMessage is a fire-and-forget API. Stay fenced until the
        // real agent_settled event; an ambiguous launch failure is not retried.
        pi.sendMessage({
          customType: CUSTOM_TYPE,
          display: true,
          content: messageContent(message),
          details: messageDetails(message),
        }, { triggerTurn: true });
        return;
      }
      if (!appendMessage(state, message)) return;
      state.autoCount += 1;
      state.autoBytes += bytes;
    }
  }

  function onRecord(state, record) {
    if (!isCurrent(state)) return;
    if (record.type === 'ready') {
      if (state.ready || record.identity?.nativeSessionId !== state.sessionID ||
          typeof record.identity?.generation !== 'string') {
        state.child.kill('SIGTERM');
        return;
      }
      try {
        pi.registerMcpServer(SERVER, {
          command: CONFIG.executable,
          args: ['collab', 'mcp-live', CONFIG.membership, state.sessionID, record.identity.generation],
          exposure: 'direct',
        });
        state.registered = true;
        state.ready = true;
        setStatus(state, 'Collab · connected');
        notify(state, 'Collaboration connected to native Pi session ' + state.sessionID);
        if (pi.getFlag('aih-collab-auto-turn') === true) {
          if (pi.getFlag('aih-collab-auto-context') === true) {
            notify(state, 'Choose one automatic delivery mode; both are disabled for this session.', 'warning');
          } else {
            notify(state, 'Collaboration automatic turns enabled (max 4 per extension lifetime). Existing tool permissions still apply.', 'warning');
          }
        }
      } catch (_) {
        notify(state, 'Collaboration MCP registration failed.', 'error');
        state.child.kill('SIGTERM');
      }
      return;
    }
    if (record.type !== 'inbox' || !state.ready || !Array.isArray(record.messages)) return;

    state.messages = record.messages;
    const newMessages = state.messages.filter((message) => !state.notified.has(message.id));
    state.notified = new Set(state.messages.map((message) => message.id));
    setStatus(state, 'Collab · ' + state.messages.length + ' unread' + (state.messages.length === 20 ? '+' : ''));
    if (newMessages.length) {
      const senders = [...new Set(newMessages.map((message) => '@' + message.from))].join(', ');
      notify(state, 'Collaboration: ' + newMessages.length + ' new message(s) from ' + senders + '. /collab-read');
    }
    deliverIdle(state);
  }

  function disconnected(state, reason) {
    if (active !== state || state.closed) return;
    state.ready = false;
    state.messages = [];
    if (state.timer) clearInterval(state.timer);
    if (state.registered) {
      pi.unregisterMcpServer(SERVER);
      state.registered = false;
    }
    setStatus(state, 'Collab · disconnected');
    notify(state, 'Collaboration disconnected: ' + reason + '. Use /reload to reconnect.', 'warning');
  }

  async function stop() {
    const state = active;
    if (!state) return;
    state.closed = true;
    active = null;
    if (state.timer) clearInterval(state.timer);
    if (state.registered) {
      pi.unregisterMcpServer(SERVER);
      state.registered = false;
    }
    if (state.ctx.hasUI) state.ctx.ui.setStatus(SERVER, undefined);
    state.child.stdin.end();
    // Give the bridge a chance to clear its DB generation and release flock.
    if (state.child.exitCode === null && state.child.signalCode === null) {
      await new Promise((resolve) => {
        const done = () => { clearTimeout(deadline); resolve(undefined); };
        const deadline = setTimeout(() => { state.child.kill('SIGTERM'); done(); }, 2500);
        state.child.once('close', done);
      });
    }
  }

  pi.on('session_start', async (_event, ctx) => {
    await stop();
    if ((ctx.mode !== 'tui' && ctx.mode !== 'rpc') || !ctx.sessionManager.getSessionFile()) {
      if (ctx.hasUI) ctx.ui.notify('Collaboration requires a persistent Pi TUI or RPC session.', 'warning');
      return;
    }
    const sessionID = ctx.sessionManager.getSessionId();
    const child = spawn(CONFIG.executable, ['collab', 'watch-pi', CONFIG.membership, sessionID], {
      stdio: ['pipe', 'pipe', 'pipe'],
      windowsHide: true,
    });
    const state = { ctx, child, sessionID, ready: false, registered: false, closed: false,
      messages: [], notified: new Set(), timer: null, autoCount: 0, autoBytes: 0, limitNotified: false, attempted: new Set(), turnPending: false, turnStarted: false, turnRequestedAt: 0, autoBlocked: false };
    active = state;
    let buffer = Buffer.alloc(0);
    let diagnostics = '';
    child.stdin.on('error', () => {});
    child.stderr.on('data', (chunk) => {
      if (diagnostics.length < 1024) diagnostics += chunk.toString('utf8').slice(0, 1024 - diagnostics.length);
    });
    child.stdout.on('data', (chunk) => {
      if (!isCurrent(state)) return;
      buffer = Buffer.concat([buffer, chunk]);
      if (buffer.length > MAX_LINE) {
        child.kill('SIGTERM');
        return;
      }
      let newline;
      while ((newline = buffer.indexOf(10)) >= 0) {
        const line = buffer.subarray(0, newline);
        buffer = buffer.subarray(newline + 1);
        try { onRecord(state, JSON.parse(line.toString('utf8'))); }
        catch (_) { child.kill('SIGTERM'); return; }
      }
    });
    child.on('error', () => disconnected(state, 'could not start bridge'));
    child.on('close', () => {
      const safe = diagnostics.replace(/[\x00-\x1f\x7f-\x9f]/g, ' ').trim().slice(0, 240);
      disconnected(state, safe || 'bridge exited');
    });
    state.timer = setInterval(() => {
      try { deliverIdle(state); } catch (_) { notify(state, 'Collaboration context delivery failed.', 'warning'); }
    }, 750);
    state.timer.unref();
  });

  pi.on('session_shutdown', async () => { await stop(); });
  pi.on('agent_start', () => {
    if (active?.turnPending) active.turnStarted = true;
  });
  pi.on('agent_before_settle', (event) => {
    if (active?.turnPending && event.outcome !== 'completed') {
      active.autoBlocked = true;
      notify(active, 'Collaboration automatic turns paused after an error or abort. Messages remain in the inbox.', 'warning');
    }
  });
  pi.on('agent_settled', (event) => {
    if (active) {
      if (active.turnPending && event.aborted) active.autoBlocked = true;
      active.turnPending = false;
      active.turnStarted = false;
      // Let Pi finish emitting its settlement event before starting another run.
      const state = active;
      setImmediate(() => { if (isCurrent(state)) deliverIdle(state); });
    }
  });

  pi.registerCommand('collab-read', {
    description: 'Append one unread collaboration message to this session without starting a turn',
    handler: async (args, ctx) => {
      const state = active;
      if (!state || !isCurrent(state) || !state.ready) {
        ctx.ui.notify('Collaboration is not connected.', 'warning');
        return;
      }
      const id = args.trim();
      const message = id ? state.messages.find((entry) => entry.id === id) :
        state.messages.find((entry) => !alreadyInBranch(state, entry.id));
      if (!message) {
        ctx.ui.notify('No matching unread message to append.', 'info');
        return;
      }
      if (!appendMessage(state, message)) {
        ctx.ui.notify('Wait for the current turn to settle before reading.', 'warning');
        return;
      }
      ctx.ui.notify('Collaboration message is in this session context. ACK remains explicit.', 'info');
    },
  });
}
