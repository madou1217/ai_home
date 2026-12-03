export function markdownOutline(source: string) {
  const headings: { title: string; depth: number; line: number }[] = [];
  let fence = '';
  let previous = '';
  source.split(/\r\n?|\n/).forEach((text, index) => {
    const marker = /^ {0,3}(`{3,}|~{3,})(.*)$/.exec(text);
    if (marker) {
      if (!fence) fence = marker[1];
      else if (marker[1][0] === fence[0] && marker[1].length >= fence.length && !marker[2].trim()) fence = '';
      previous = '';
      return;
    }
    if (fence) return;
    const prefix = /^ {0,3}(#{1,6})(?:\s+(.*?)\s*#*\s*|\s*)$/.exec(text);
    if (prefix) headings.push({ title: prefix[2] || '标题', depth: prefix[1].length, line: index + 1 });
    else if (previous.trim() && /^ {0,3}(?:=+|-+)\s*$/.test(text)) {
      headings.push({ title: previous.trim(), depth: text.trim()[0] === '=' ? 1 : 2, line: index });
    }
    previous = !prefix && text.trim() && !/^\s*(?:[-*+>]\s|\d+[.)]\s|\|)/.test(text) ? text : '';
  });
  return headings;
}
