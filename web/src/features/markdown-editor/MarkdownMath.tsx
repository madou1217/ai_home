import { memo, useMemo } from 'react';
import katex from 'katex';

export default memo(function MarkdownMath({ formula, block = false }: { formula: string; block?: boolean }) {
  const markup = useMemo(() => katex.renderToString(formula, {
    displayMode: block, output: 'mathml', throwOnError: false, trust: false, maxSize: 20,
  }), [formula, block]);
  return <span className="md-formula" dangerouslySetInnerHTML={{ __html: markup }} />;
});
