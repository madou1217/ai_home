import type { Code, Root, RootContent } from 'mdast';

interface SourceLine {
  start: number;
  end: number;
  text: string;
}

interface RawMermaidRegion {
  start: number;
  end: number;
  code: string;
}

const DIAGRAM_HEADER = /^\s*(?:(?:flowchart|graph)(?:\s+(?:TB|TD|BT|RL|LR))?\s*(?:;.*)?|sequenceDiagram|classDiagram(?:-v2)?(?:\s+.*)?|stateDiagram(?:-v2)?(?:\s+.*)?|erDiagram|journey|gantt|pie(?:\s+(?:showData|title\b.*))?|quadrantChart|requirementDiagram|gitGraph(?:\s+.*)?|mindmap|timeline(?:\s+title\b.*)?|C4\w+|sankey-beta|xychart-beta(?:\s+.*)?|block-beta|packet-beta|kanban|architecture-beta|radar-beta)\s*$/;
const MERMAID_KEYWORD = /^(?:participant|actor|create|destroy|activate|deactivate|autonumber|loop|alt|else|opt|par|and|critical|option|break|rect|box|subgraph|direction|classDef|class|style|linkStyle|click|accTitle|accDescr|section|dateFormat|axisFormat|tickInterval|todayMarker|excludes|includes|title)\b|^(?:note|Note)\s+(?:over|left of|right of)\b|^end$/;
const MERMAID_SYNTAX = /(?:-->|---|-\.->|-\.-|==>|==|-->>|->>|--x|--\)|->|<-|\|>|<\|)|[\[\]{}]|%%|::|:\s*\S/;
const BLOCK_BOUNDARY = /^\s{0,3}(?:#{1,6}\s|>|`{3,}|~{3,})/;
const HORIZONTAL_RULE = /^\s{0,3}(?:-{3,}|\*{3,}|_{3,})\s*$/;

function splitSourceLines(source: string): SourceLine[] {
  const lines: SourceLine[] = [];
  const pattern = /([^\r\n]*)(\r\n|\r|\n|$)/g;
  let match: RegExpExecArray | null;
  while ((match = pattern.exec(source))) {
    if (match[0].length === 0) break;
    lines.push({ start: match.index, end: match.index + match[1].length, text: match[1] });
    if (!match[2]) break;
  }
  return lines;
}

function indentWidth(text: string): number {
  const match = /^[ \t]*/.exec(text);
  return match ? match[0].replace(/\t/g, '    ').length : 0;
}

function looksLikeMermaidLine(text: string): boolean {
  const trimmed = text.trim();
  if (!trimmed) return false;
  return MERMAID_KEYWORD.test(trimmed) || MERMAID_SYNTAX.test(trimmed);
}

function detectRawMermaid(source: string): RawMermaidRegion[] {
  const lines = splitSourceLines(source);
  const regions: RawMermaidRegion[] = [];
  let fence: { char: string; length: number } | null = null;
  for (let i = 0; i < lines.length; i++) {
    const raw = lines[i].text;
    if (fence) {
      if (new RegExp(`^\\s{0,3}${fence.char}{${fence.length},}\\s*$`).test(raw)) fence = null;
      continue;
    }
    const opener = /^\s{0,3}(`{3,}|~{3,})/.exec(raw);
    if (opener) {
      fence = { char: opener[1][0], length: opener[1].length };
      continue;
    }
    if (i > 0 && lines[i - 1].text.trim() !== '') continue;
    if (!DIAGRAM_HEADER.test(raw)) continue;

    const baseIndent = indentWidth(raw);
    const body: string[] = [raw];
    let lastIndex = i;
    let pendingBlank: string[] = [];
    for (let j = i + 1; j < lines.length; j++) {
      const text = lines[j].text;
      if (text.trim() === '') {
        pendingBlank.push(text);
        continue;
      }
      const indent = indentWidth(text);
      const continued = !BLOCK_BOUNDARY.test(text) && !HORIZONTAL_RULE.test(text)
        && (indent > baseIndent || looksLikeMermaidLine(text));
      if (!continued) break;
      body.push(...pendingBlank, text);
      pendingBlank = [];
      lastIndex = j;
    }
    if (lastIndex === i) continue;

    const nonBlank = body.filter((line) => line.trim() !== '');
    const commonIndent = Math.min(...nonBlank.map((line) => /^ */.exec(line)?.[0].length || 0));
    const code = body.map((line) => line.trim() ? line.slice(commonIndent) : '').join('\n');
    regions.push({ start: lines[i].start, end: lines[lastIndex].end, code });
    i = lastIndex;
  }
  return regions;
}

// 预览时识别没有 ```mermaid 围栏的图源码，按原位置合成 Mermaid 代码块；原文不变。
export function remarkRawMermaid(source: string) {
  const regions = detectRawMermaid(source);
  return () => (tree: Root) => {
    if (!regions.length || !tree.children.length) return;
    const lineStarts = [0];
    for (const match of source.matchAll(/\r\n|\r|\n/g)) lineStarts.push(match.index! + match[0].length);
    const pointAt = (offset: number) => {
      let low = 0;
      let high = lineStarts.length - 1;
      while (low < high) {
        const mid = (low + high + 1) >> 1;
        if (lineStarts[mid] <= offset) low = mid; else high = mid - 1;
      }
      return { line: low + 1, column: offset - lineStarts[low] + 1, offset };
    };

    const children = tree.children as RootContent[];
    const next: RootContent[] = [];
    let regionIndex = 0;
    for (let i = 0; i < children.length; i++) {
      const start = children[i].position?.start.offset;
      const end = children[i].position?.end.offset;
      if (start === undefined || end === undefined) {
        next.push(children[i]);
        continue;
      }
      while (regionIndex < regions.length && regions[regionIndex].end <= start) regionIndex++;
      const region = regions[regionIndex];
      if (!region || start !== region.start || end > region.end) {
        next.push(children[i]);
        continue;
      }
      let last = i;
      while (last + 1 < children.length) {
        const nextStart = children[last + 1].position?.start.offset;
        const nextEnd = children[last + 1].position?.end.offset;
        if (nextStart === undefined || nextEnd === undefined || nextEnd > region.end) break;
        last++;
      }
      const code: Code = {
        type: 'code', lang: 'mermaid', meta: null, value: region.code,
        position: { start: pointAt(region.start), end: pointAt(region.end) }
      };
      next.push(code);
      i = last;
      regionIndex++;
    }
    tree.children = next;
  };
}
