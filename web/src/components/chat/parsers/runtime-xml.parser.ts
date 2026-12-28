import type { BlockParser } from './types';
import { decodeBasicXmlEntities } from './xml-block';

export const RUNTIME_XML_TAGS = new Set([
  'background-result',
  'system-update',
  'untrusted_objective',
  'fork-notice',
  'system-reminder',
  'system-message',
  'environment_context',
  'shell',
  'local-command-stdout',
  'command-name',
  'command-message',
  'command-args',
  'skill_content'
]);

const ORPHAN_RUNTIME_CLOSE_TAGS = new Set([
  ...RUNTIME_XML_TAGS,
  'task-notification',
  'oai-mem-citation',
  'rule',
  'skill_files'
]);

const KNOWN_SIMPLE_ATTRS = new Set([
  'kind',
  'id',
  'state',
  'name',
  'title',
  'status',
  'source',
  'jobid',
  'shellid'
]);

function parseXmlAttributes(attrText: string): Record<string, string> {
  const attrs: Record<string, string> = {};
  const raw = String(attrText || '').trim();
  if (!raw) return attrs;

  const commandIdx = raw.search(/\bcommand\s*=\s*"/i);
  const headText = commandIdx >= 0 ? raw.slice(0, commandIdx) : raw;

  const attrPattern = /([a-zA-Z_][a-zA-Z0-9_:-]*)\s*=\s*"([^"]*)"/g;
  let match: RegExpExecArray | null;
  while ((match = attrPattern.exec(headText)) !== null) {
    const key = match[1].toLowerCase();
    if (KNOWN_SIMPLE_ATTRS.has(key) || commandIdx < 0) {
      attrs[match[1]] = match[2];
    }
  }

  if (commandIdx >= 0) {
    const openQuoteIdx = raw.indexOf('"', commandIdx);
    const closeQuoteIdx = raw.lastIndexOf('"');
    if (openQuoteIdx >= 0 && closeQuoteIdx > openQuoteIdx) {
      attrs.command = raw.slice(openQuoteIdx + 1, closeQuoteIdx);
    }
    if (closeQuoteIdx >= 0 && closeQuoteIdx + 1 < raw.length) {
      const tailText = raw.slice(closeQuoteIdx + 1);
      while ((match = attrPattern.exec(tailText)) !== null) {
        attrs[match[1]] = match[2];
      }
    }
  }

  return attrs;
}

function findOpeningTagClose(header: string, tagName: string): number {
  const afterName = tagName.length + 1;
  const hasCommandAttr = /\bcommand\s*=\s*"/i.test(header.slice(afterName));
  if (hasCommandAttr) {
    // Shell commands may contain redirection `>` and even unescaped inner quotes like `echo "EXIT=$?"`.
    // Prefer the final `">` on a complete tag header; avoid stopping at `> file.log`.
    const cmdQuoteClose = header.search(/"\s*>/);
    if (cmdQuoteClose >= 0) {
      // Find the rightmost `">` that is actually the end of the opening tag attributes.
      let lastClose = -1;
      for (let i = afterName; i < header.length; i += 1) {
        if (header[i] === '>') {
          let j = i - 1;
          while (j >= afterName && /\s/.test(header[j])) j -= 1;
          if (header[j] === '"') {
            lastClose = i;
          }
        }
      }
      if (lastClose >= 0) {
        // Ensure there's no unclosed trailing attribute like `foo="bar` after lastClose?
        // If command had `echo "EXIT=$?"">`, the rightmost `">` is the real tag close.
        return lastClose;
      }
    }
    return -1;
  }

  let quote: string | null = null;
  for (let i = afterName; i < header.length; i += 1) {
    const ch = header[i];
    if (quote) {
      if (ch === quote) quote = null;
      continue;
    }
    if (ch === '"' || ch === "'") {
      quote = ch;
      continue;
    }
    if (ch === '>') return i;
  }
  return -1;
}

function matchOpenTagStart(rawLine: string): { tagName: string; decoded: string } | null {
  const decoded = decodeBasicXmlEntities(String(rawLine || '')).trimStart();
  if (!decoded.startsWith('<') || decoded.startsWith('</')) return null;
  const m = decoded.match(/^<([a-zA-Z][a-zA-Z0-9_-]*)(?=\s|>|$)/);
  if (!m) return null;
  const tagName = m[1];
  if (!RUNTIME_XML_TAGS.has(tagName.toLowerCase())) return null;
  return { tagName, decoded };
}

function findCloseTagEnd(decodedLine: string, lowerTag: string): { bodyBefore: string; matched: boolean } {
  const closeToken = `</${lowerTag}>`;
  const trimmed = decodedLine.trim();
  if (trimmed.toLowerCase() === closeToken) {
    return { bodyBefore: '', matched: true };
  }
  const idx = decodedLine.toLowerCase().lastIndexOf(closeToken);
  if (idx >= 0) {
    const after = decodedLine.slice(idx + closeToken.length).trim();
    if (!after) {
      return { bodyBefore: decodedLine.slice(0, idx), matched: true };
    }
  }
  return { bodyBefore: '', matched: false };
}

function hasTrailingOpenCloseOnLine(line: string, lowerTag: string): number {
  const closeToken = `</${lowerTag}>`;
  return line.toLowerCase().lastIndexOf(closeToken);
}

export const runtimeXmlParser: BlockParser = {
  name: 'common.runtime-xml',
  parse: ({ lines, index, inCodeBlock }) => {
    if (inCodeBlock) return null;

    const firstLineRaw = String(lines[index] || '');
    const firstTrimmedDecoded = decodeBasicXmlEntities(firstLineRaw).trim();

    // Suppress orphan closing tags for known runtime XML wrappers so truncated payloads
    // never emit empty `/background-result` or `/system-update` boxes.
    const orphanMatch = firstTrimmedDecoded.match(/^<\/([a-zA-Z][a-zA-Z0-9_-]*)>$/);
    if (orphanMatch && ORPHAN_RUNTIME_CLOSE_TAGS.has(orphanMatch[1].toLowerCase())) {
      return { consumed: 1 };
    }

    const start = matchOpenTagStart(firstLineRaw);
    if (!start) return null;

    const { tagName } = start;
    const lowerTag = tagName.toLowerCase();

    // 1. Collect complete opening tag header (supports multi-line attributes such as `command="line1\nline2"`).
    let header = start.decoded;
    let cursor = index;
    let closeBracketIdx = findOpeningTagClose(header, tagName);

    const MAX_HEADER_LINES = 80;
    while (closeBracketIdx < 0 && cursor + 1 < lines.length && (cursor - index) < MAX_HEADER_LINES) {
      cursor += 1;
      const nextDecoded = decodeBasicXmlEntities(String(lines[cursor] || ''));
      header = `${header}\n${nextDecoded}`;
      closeBracketIdx = findOpeningTagClose(header, tagName);
    }

    if (closeBracketIdx < 0) return null;

    const attrText = header.slice(tagName.length + 1, closeBracketIdx).trim();
    const attrs = attrText ? parseXmlAttributes(attrText) : undefined;
    const remainderAfterOpen = header.slice(closeBracketIdx + 1);

    // 2. Single-line complete element: `<tag ...>body</tag>`
    const inlineCloseIdx = hasTrailingOpenCloseOnLine(remainderAfterOpen, lowerTag);
    if (inlineCloseIdx >= 0 && !remainderAfterOpen.slice(inlineCloseIdx + lowerTag.length + 3).trim()) {
      const value = remainderAfterOpen.slice(0, inlineCloseIdx).trim();
      return {
        consumed: cursor - index + 1,
        block: { type: 'tag', name: tagName, value, ...(attrs && Object.keys(attrs).length > 0 ? { attrs } : {}) }
      };
    }

    // 3. Multi-line element: collect body until matching `</tag>`
    const bodyLines: string[] = [];
    if (remainderAfterOpen.trim()) {
      bodyLines.push(remainderAfterOpen);
    }

    let bodyCursor = cursor + 1;
    let closed = false;
    while (bodyCursor < lines.length) {
      const rawBodyLine = String(lines[bodyCursor] || '');
      const decodedBodyLine = decodeBasicXmlEntities(rawBodyLine);
      const closeCheck = findCloseTagEnd(decodedBodyLine, lowerTag);
      if (closeCheck.matched) {
        if (closeCheck.bodyBefore.trim()) {
          bodyLines.push(closeCheck.bodyBefore);
        }
        closed = true;
        break;
      }
      bodyLines.push(decodedBodyLine);
      bodyCursor += 1;
    }

    if (!closed) return null;

    return {
      consumed: bodyCursor - index + 1,
      block: {
        type: 'tag',
        name: tagName,
        value: bodyLines.join('\n').trim(),
        ...(attrs && Object.keys(attrs).length > 0 ? { attrs } : {})
      }
    };
  }
};

export const runtimeXmlParsers = [runtimeXmlParser];
