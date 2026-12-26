import { memo, type ImgHTMLAttributes } from 'react';
import { useAuthorizedMediaUrl } from '@/hooks/useAuthorizedMediaUrl';
import styles from './message-bubble.module.css';

interface Props extends Omit<ImgHTMLAttributes<HTMLImageElement>, 'src'> {
  source: string;
  fallbackSource?: string;
}

function AuthorizedMarkdownImage({ source, fallbackSource = '', alt, ...props }: Props) {
  const media = useAuthorizedMediaUrl(source);
  const fallback = useAuthorizedMediaUrl(media.url ? '' : fallbackSource);
  const resolvedUrl = media.url || fallback.url;

  if (resolvedUrl) {
    return <img {...props} src={resolvedUrl} alt={alt || ''} />;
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
