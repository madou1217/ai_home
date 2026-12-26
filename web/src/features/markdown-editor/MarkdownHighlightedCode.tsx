import HighlightedCode from '@/components/code/HighlightedCode';

export default function MarkdownHighlightedCode({ body, language }: { body: string; language: string }) {
  return <HighlightedCode body={body} language={language} skin="document" />;
}
