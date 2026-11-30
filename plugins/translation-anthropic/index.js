'use strict';

const ID = 'plugin-anthropic';
const CONTRIBUTION = 'aih.translation.anthropic.translate';
const MAX_OUTPUT = 2 * 1024 * 1024;

const baseDescriptor = require('./descriptor.json');
const descriptor = { ...baseDescriptor, id: 'plugin-' + baseDescriptor.id, label: baseDescriptor.label + ' (Plugin)' };

function failure(code, status = 0, retryable = false) {
  return { error: { code, status, retryable } };
}

function endpointURL(value) {
  const url = new URL(value);
  if (!['https:', 'http:'].includes(url.protocol) || url.username || url.password || url.search || url.hash) throw new Error('invalid_endpoint');
  const path = url.pathname.replace(/\/+$/, '');
  url.pathname = path.endsWith('/messages') ? path : (path.endsWith('/v1') ? path : path + '/v1') + '/messages';
  return url;
}

// Consume actual upstream SSE, including split UTF-8, CRLF and multi-line events.
async function *readSSE(body) {
  const decoder = new TextDecoder();
  let buffer = '', data = [];
  let dataBytes = 0;
  for await (const chunk of body) {
    buffer += decoder.decode(chunk, { stream: true });
    if (buffer.length > MAX_OUTPUT) throw new Error('oversized_sse');
    let newline;
    while ((newline = buffer.indexOf('\n')) >= 0) {
      const line = buffer.slice(0, newline).replace(/\r$/, '');
      buffer = buffer.slice(newline + 1);
      if (!line) {
        if (data.length) yield data.join('\n');
        data = []; dataBytes = 0;
      } else if (line.startsWith('data:')) {
        const value = line.slice(5).replace(/^ /, '');
        dataBytes += value.length;
        if (dataBytes > MAX_OUTPUT) throw new Error('oversized_sse');
        data.push(value);
      }
    }
  }
  buffer += decoder.decode();
  if (buffer.length || data.length) throw new Error('truncated_sse');
}

async function readComplete(response) {
  const parts = []; let size = 0;
  for await (const chunk of response.body) {
    size += chunk.byteLength;
    if (size > MAX_OUTPUT) throw Error('oversized_response');
    parts.push(Buffer.from(chunk));
  }
  const result = JSON.parse(Buffer.concat(parts).toString('utf8'));
  if (result.stop_reason && result.stop_reason !== 'end_turn' && result.stop_reason !== 'stop_sequence') return failure('translation_response_invalid',0,true);
  const text = (result.content || []).filter(b=>b.type==='text').map(b=>b.text||'').join('');
  if (!text.trim()) return failure('translation_response_invalid',0,true);
  const u=result.usage;
  const valid=n=>Number.isSafeInteger(n)&&n>=0?n:0;
  return {text,...(u?{usage:{inputTokens:valid(u.input_tokens),outputTokens:valid(u.output_tokens)}}:{})};
}

async function translate(value, context) {
  const config = value.config || {};
  if (!config.apiKey || !config.model || !config.endpoint || !context.emitTranslationDelta) return failure('translation_config_invalid');
  let url;
  try { url = endpointURL(config.endpoint); } catch (_) { return failure('translation_config_invalid'); }
  if (!Array.isArray(value.messages) || !value.messages.length || value.messages.some(m => !['system', 'user'].includes(m.role) || typeof m.content !== 'string')) return failure('translation_config_invalid');
  const mode = config.responseMode || "auto";
  if (!["auto","stream","complete"].includes(mode)) return failure("translation_config_invalid");
  try {
    const response = await fetch(url, {
      method: 'POST',
      redirect: 'error',
      signal: context.signal,
      headers: { 'x-api-key': config.apiKey, 'anthropic-version': '2023-06-01', 'content-type': 'application/json', accept: 'text/event-stream' },
      body: JSON.stringify({
        model: value.provider === ID && value.model && value.model !== 'default' ? value.model : config.model,
        system: value.messages.filter(m=>m.role==="system").map(m=>m.content).join("\n"),
        messages: value.messages.filter(m=>m.role==="user"),
        stream: mode !== "complete",
        max_tokens: Number.isInteger(value.maxTokens) && value.maxTokens > 0 ? value.maxTokens : 4096
      })
    });
    if (!response.ok) {
      await response.body?.cancel();
      const status = response.status;
      return failure(status === 429 ? 'translation_rate_limited' : status === 401 || status === 403 ? 'translation_auth_failed' : 'translation_plugin_failed', status, status === 429 || status === 408 || status >= 500);
    }
    if (response.body && mode !== 'stream' && response.headers.get('content-type')?.toLowerCase().includes('application/json')) return await readComplete(response);
    if (!response.body || !response.headers.get('content-type')?.toLowerCase().includes('text/event-stream')) {
      await response.body?.cancel();
      return failure('translation_response_invalid', 0, true);
    }
    let bytes = 0, usage, complete = false;
    for await (const data of readSSE(response.body)) {
      const event=JSON.parse(data);
      if (event.type==='error') return failure('translation_plugin_failed',0,true);
      if (event.type==='message_stop') {complete=true;break;}
      if (event.type==='message_start' || event.type==='message_delta') {
        const u=event.message?.usage || event.usage;
        if (u) {
          usage ||= {};
          if(Number.isSafeInteger(u.input_tokens)&&u.input_tokens>=0) usage.inputTokens=u.input_tokens;
          if(Number.isSafeInteger(u.output_tokens)&&u.output_tokens>=0) usage.outputTokens=u.output_tokens;
        }
        const reason=event.delta?.stop_reason;
        if(reason && reason!=='end_turn' && reason!=='stop_sequence') return failure('translation_response_invalid',0,true);
      }
      const content=event.type==='content_block_delta'&&event.delta?.type==='text_delta'?event.delta.text:undefined;
      if (typeof content !== 'string' || !content) continue;
      bytes += Buffer.byteLength(content);
      if (bytes > MAX_OUTPUT) return failure('translation_response_invalid');
      // Preserve actual upstream delta order; split only to meet the RPC frame limit.
      let part = '', partBytes = 0;
      for (const rune of content) {
        const size = Buffer.byteLength(rune);
        if (partBytes + size > 8000) { await context.emitTranslationDelta(part); part = ''; partBytes = 0; }
        part += rune; partBytes += size;
      }
      if (part) await context.emitTranslationDelta(part);
    }
    return complete && bytes ? { done: true, usage } : failure('translation_response_invalid', 0, true);
  } catch (_) {
    return context.signal.aborted ? failure('translation_aborted') : failure('translation_plugin_failed', 0, true);
  }
}

module.exports = {
  apply(ctx) {
    const identity = ctx.aih.instance().pluginId;
    const bundled = identity === 'aih.bundled.translation.anthropic';
    const active = bundled ? baseDescriptor : descriptor;
    ctx.aih.register(bundled ? identity + '.translate' : CONTRIBUTION, (value, context) => {
      if (value?.schemaVersion !== 1) return failure('translation_config_invalid');
      if (value.kind === 'describe') return active;
      if (value.kind !== 'translate' || value.provider !== active.id || value.stream !== true) return failure('translation_config_invalid');
      return translate(value, context);
    });
  }
};
