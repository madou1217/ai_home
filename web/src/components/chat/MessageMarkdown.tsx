import { Children, isValidElement, lazy, memo, Suspense, useMemo, type ReactElement, type ReactNode } from 'react';
import ReactMarkdown from 'react-markdown';
import {
  SHARED_REMARK_PLUGINS,
  isTextTreeParagraph,
  normalizeMarkdownUrl,
  remarkRawMermaid,
} from '@/components/code/markdown-pipeline';
import HtmlCodeBlock from './HtmlCodeBlock';
import SvgCodeBlock from './SvgCodeBlock';
import CodeBlock from './CodeBlock';
import MermaidBlock from './MermaidBlock';
import { isSvgCodeBlock, parseMarkdownCarouselSlides } from './file-preview-utils';
import { shouldRenderMarkdown } from './markdown-detection';
import styles from './message-bubble.module.css';

const Formula = lazy(() => import('@/features/markdown-editor/MarkdownMath'));

interface Props {
  value: string;
  components?: any;
  inline?: boolean;
  className?: string;
  forceMarkdown?: boolean;
}

function resolveCarouselSlides(children: ReactNode) {
  const nodes = Children.toArray(children);
  if (nodes.length !== 1 || !isValidElement(nodes[0])) return [];
  const codeNode = nodes[0] as ReactElement<{
    className?: string;
    children?: ReactNode;
  }>;
  const language = String(codeNode.props.className || '').match(/(?:^|\s)language-([^\s]+)/)?.[1] || '';
  return parseMarkdownCarouselSlides(language, String(codeNode.props.children || ''));
}

function resolveCodeMeta(children: ReactNode): { language: string; rawCode: string } | null {
  const nodes = Children.toArray(children);
  if (nodes.length !== 1 || !isValidElement(nodes[0])) return null;
  const codeNode = nodes[0] as ReactElement<{ className?: string; children?: ReactNode }>;
  const language = String(codeNode.props.className || '').match(/(?:^|\s)language-([^\s]+)/)?.[1] || '';
  return { language, rawCode: String(codeNode.props.children || '') };
}

function isHtmlBlock(children: ReactNode) {
  const meta = resolveCodeMeta(children);
  if (!meta || isSvgCodeBlock(meta.language, meta.rawCode)) return null;
  const langLower = meta.language.toLowerCase();
  const rawCode = meta.rawCode.trim();
  const isHtmlLang = langLower === 'html' || langLower === 'htm';
  const hasHtmlTags = /<(!doctype|html|head|body|div|script|style)/i.test(rawCode);

  if ((isHtmlLang && rawCode.length > 20) || (hasHtmlTags && (rawCode.includes('</html>') || rawCode.includes('</div>')))) {
    return { code: meta.rawCode, language: langLower || 'html' };
  }
  return null;
}

function extractNodeText(node: any): string {
  if (!node) return '';
  if (node.type === 'text') return String(node.value || '');
  if (Array.isArray(node.children)) return node.children.map(extractNodeText).join('');
  return '';
}

function MarkdownCarousel({ slides, components }: { slides: string[]; components?: any }) {
  return (
    <div className={styles.markdownCarousel} role="region" aria-label={`图片轮播，共 ${slides.length} 张`}>
      {slides.map((slide, index) => (
        <div
          key={`${index}-${slide.slice(0, 80)}`}
          className={styles.markdownCarouselSlide}
          role="group"
          aria-label={`第 ${index + 1} 张，共 ${slides.length} 张`}
        >
          <MessageMarkdown value={slide} components={components} forceMarkdown />
        </div>
      ))}
    </div>
  );
}

function MessageMarkdown({
  value,
  components,
  inline = false,
  className = '',
  forceMarkdown = false,
}: Props) {
  const markdown = forceMarkdown || shouldRenderMarkdown(value);
  const remarkPlugins = useMemo(
    () => (inline ? SHARED_REMARK_PLUGINS : [...SHARED_REMARK_PLUGINS, remarkRawMermaid(value)]),
    [inline, value]
  );
  const classNames = [
    inline ? styles.messageMarkdownInline : styles.messageMarkdown,
    !markdown ? styles.messageMarkdownPlain : '',
    className,
  ].filter(Boolean).join(' ');

  if (!markdown) {
    const Wrapper = inline ? 'span' : 'div';
    return <Wrapper className={classNames}>{value}</Wrapper>;
  }

  const markdownComponents = inline
    ? {
        ...components,
        p({ children, ...props }: any) {
          return <span {...props}>{children}</span>;
        },
        code({ node, className: codeCls, children, ...props }: any) {
          if (String(codeCls || '').includes('math-inline')) {
            const formula = extractNodeText(node) || String(children || '');
            return (
              <Suspense fallback={formula}>
                <Formula formula={formula} />
              </Suspense>
            );
          }
          return <code className={codeCls} {...props}>{children}</code>;
        },
      }
    : {
        ...components,
        p({ node, children, className: pCls, ...props }: any) {
          const tree = node ? isTextTreeParagraph(extractNodeText(node)) : false;
          const nextCls = tree ? [pCls, styles.markdownTextTree].filter(Boolean).join(' ') : pCls;
          return <p className={nextCls} {...props}>{children}</p>;
        },
        code({ node, className: codeCls, children, ...props }: any) {
          if (String(codeCls || '').includes('math-inline')) {
            const formula = extractNodeText(node) || String(children || '');
            return (
              <Suspense fallback={formula}>
                <Formula formula={formula} />
              </Suspense>
            );
          }
          return <code className={codeCls} {...props}>{children}</code>;
        },
        pre({ children, ...props }: any) {
          const slides = resolveCarouselSlides(children);
          if (slides.length > 0) {
            return <MarkdownCarousel slides={slides} components={components} />;
          }

          const meta = resolveCodeMeta(children);
          const langLower = meta?.language.toLowerCase() || '';
          if (meta && langLower === 'mermaid') {
            return <MermaidBlock code={meta.rawCode} />;
          }
          if (meta && langLower === 'math') {
            return (
              <Suspense fallback={<pre {...props}>{children}</pre>}>
                <Formula formula={meta.rawCode} block />
              </Suspense>
            );
          }

          if (meta && isSvgCodeBlock(meta.language, meta.rawCode)) {
            return <SvgCodeBlock code={meta.rawCode} />;
          }

          const htmlBlock = isHtmlBlock(children);
          if (htmlBlock) {
            return <HtmlCodeBlock code={htmlBlock.code} language={htmlBlock.language} />;
          }

          const ExternalPre = components && components.pre;
          if (ExternalPre) {
            return <ExternalPre {...props}>{children}</ExternalPre>;
          }

          if (meta) {
            return <CodeBlock code={meta.rawCode} language={meta.language} />;
          }

          return <pre {...props}>{children}</pre>;
        },
      };

  const MarkdownWrapper = inline ? 'span' : 'div';

  return (
    <MarkdownWrapper className={classNames}>
      <ReactMarkdown
        remarkPlugins={remarkPlugins}
        components={markdownComponents}
        urlTransform={normalizeMarkdownUrl}
      >
        {value}
      </ReactMarkdown>
    </MarkdownWrapper>
  );
}

export default memo(MessageMarkdown);
