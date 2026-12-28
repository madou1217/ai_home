import type { BlockParser } from './types';

const STANDARD_HTML_SVG_TAGS = new Set([
  'a', 'article', 'aside', 'audio', 'b', 'blockquote', 'body', 'br', 'button',
  'canvas', 'circle', 'clippath', 'code', 'defs', 'del', 'details', 'div',
  'ellipse', 'em', 'figcaption', 'figure', 'footer', 'form', 'g', 'h1', 'h2',
  'h3', 'h4', 'h5', 'h6', 'head', 'header', 'hr', 'html', 'i', 'iframe', 'img',
  'input', 'ins', 'kbd', 'label', 'li', 'line', 'lineargradient', 'link', 'main',
  'mark', 'mask', 'meta', 'nav', 'ol', 'option', 'p', 'path', 'polygon',
  'polyline', 'pre', 'radialgradient', 'rect', 'script', 'section', 'select',
  'small', 'source', 'span', 'stop', 'strong', 'style', 'sub', 'summary', 'sup',
  'svg', 'symbol', 'table', 'tbody', 'td', 'template', 'text', 'textarea', 'th',
  'thead', 'title', 'tr', 'tspan', 'ul', 'use', 'video'
]);

export const genericXmlParser: BlockParser = {
  name: 'common.xml',
  parse: ({ lines, index, inCodeBlock }) => {
    if (inCodeBlock) return null;
    const line = lines[index].trim();

    const tagStartMatch = line.match(/^<([a-zA-Z0-9_.-]+)(?:\s+[^>]*)?>$/);
    if (tagStartMatch) {
      const tagName = tagStartMatch[1];
      // Skip PascalCase JSX components and standard HTML/SVG tags so prose/code snippets
      // never turn into broken EventBlocks.
      if (/^[A-Z]/.test(tagName) || STANDARD_HTML_SVG_TAGS.has(tagName.toLowerCase())) {
        return null;
      }
      let tempIndex = index + 1;
      let closed = false;
      while (tempIndex < lines.length) {
        if (lines[tempIndex].trim() === `</${tagName}>`) {
          closed = true;
          break;
        }
        tempIndex += 1;
      }
      if (closed) {
        const tagLines: string[] = [];
        let cur = index + 1;
        while (cur < lines.length && lines[cur].trim() !== `</${tagName}>`) {
          tagLines.push(lines[cur]);
          cur += 1;
        }
        return {
          consumed: cur - index + 1,
          block: { type: 'tag', name: tagName, value: tagLines.join('\n').trim() }
        };
      }
    }

    return null;
  }
};

export const thinkingParser: BlockParser = {
  name: 'common.thinking',
  parse: ({ lines, index }) => {
    if (lines[index] === ':::thinking') {
      const thinkingLines: string[] = [];
      let cur = index + 1;
      while (cur < lines.length && lines[cur] !== ':::') {
        thinkingLines.push(lines[cur]);
        cur += 1;
      }
      if (cur < lines.length && lines[cur] === ':::') {
        cur += 1;
      }
      return {
        consumed: cur - index,
        block: { type: 'thinking', value: thinkingLines.join('\n').trim() }
      };
    }
    return null;
  }
};

export const commonParsers = [genericXmlParser, thinkingParser];
