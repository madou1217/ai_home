// Old entry points retain the selected device and plugin while leaving Toolkit.
export function legacyPluginLocation(search: string): string | null {
  const params = new URLSearchParams(search);
  const panel = params.get('panel') || '';
  const resource = params.get('resource') || '';
  if (!['remote-desktop', 'aih-plugins', 'plugins'].includes(panel)
    && !(panel === 'native-resources' && (params.has('plugin') || !resource || resource === 'aih'))) return null;
  if (panel === 'remote-desktop') params.set('plugin', 'remote-desktop.apps');
  params.delete('panel');
  params.delete('resource');
  return '/plugins' + (params.size ? '?' + params.toString() : '');
}
