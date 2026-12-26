import { memo, type ImgHTMLAttributes } from 'react';
import { ExpandOutlined } from '@ant-design/icons';
import { Image } from 'antd';
import { useAuthorizedMediaUrl } from '@/hooks/useAuthorizedMediaUrl';
import styles from './message-bubble.module.css';

interface Props extends Omit<ImgHTMLAttributes<HTMLImageElement>, 'src'> {
  source: string;
  fallbackSource?: string;
}

function AuthorizedMarkdownImage({
  source,
  fallbackSource = '',
  alt,
  className,
  style,
  title,
  id,
  width,
  height,
}: Props) {
  const media = useAuthorizedMediaUrl(source);
  const fallback = useAuthorizedMediaUrl(media.url ? '' : fallbackSource);
  const resolvedUrl = media.url || fallback.url;

  if (resolvedUrl) {
    return (
      <Image
        id={id}
        src={resolvedUrl}
        alt={alt || ''}
        title={title}
        width={width}
        height={height}
        style={style}
        className={className}
        preview={{
          mask: (
            <span className={styles.imagePreviewMask}>
              <ExpandOutlined /> 预览
            </span>
          ),
        }}
      />
    );
  }
  if (media.loading || (fallbackSource && fallback.loading)) {
    return null;
  }
  return (
    <span
      className={styles.imageReferenceMissing}
      role="img"
      aria-label={alt || '图片未读取到'}
      title={media.error || source}
    >
      图片未读取到
    </span>
  );
}

export default memo(AuthorizedMarkdownImage);
