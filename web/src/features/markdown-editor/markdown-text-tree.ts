// 文档里常用制表符画出层级树；Markdown 默认把段内换行折叠为空格，
// 这里识别这类段落，让预览按预格式化文本保留缩进与换行。
const TREE_GLYPH = /[├└│┌┐┘┤┬┴┼╔╗╚╝╠╣║╦╩╬]/;
const ASCII_TREE_LINE = /^\s*(?:\|--|`--|\+--|\|[-+]|\+-)/;

export function isTextTreeParagraph(text: string): boolean {
  const lines = text.split(/\r\n|\r|\n/).filter((line) => line.trim().length > 0);
  if (lines.length < 2) return false;
  return lines.some((line) => TREE_GLYPH.test(line) || ASCII_TREE_LINE.test(line));
}
