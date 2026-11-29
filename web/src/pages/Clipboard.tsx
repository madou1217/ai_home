import { useEffect } from 'react';

/**
 * The retired standalone Paste Nexus page (/ui/paste/) is gone. Keep this
 * route as a thin bridge so old bookmarks and links land on the workspace
 * HUD route (/clipboard) instead of a 404.
 */
export default function ClipboardPage() {
  useEffect(() => {
    window.location.replace('/clipboard');
  }, []);
  return null;
}
