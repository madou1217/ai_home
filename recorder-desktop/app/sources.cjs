const { desktopCapturer, ipcMain, systemPreferences } = require('electron');

function configureSources(win, trusted) {
  const session = win.webContents.session;
  let pending;
  function settle(source) {
    if (!pending) return;
    const { reply, timer } = pending;
    pending = undefined;
    clearTimeout(timer);
    reply(source ? { video: source } : {});
    if (!win.isDestroyed()) win.webContents.send('picker-closed');
  }
  const isLocal = frame => !win.isDestroyed() && trusted(frame);
  session.setPermissionRequestHandler((contents, permission, callback, details) => {
    const local = contents === win.webContents && details.isMainFrame && isLocal(contents.mainFrame);
    callback(local && (permission === 'display-capture' ||
      (permission === 'media' && details.mediaTypes?.every(type => type === 'audio'))));
  });
  session.setPermissionCheckHandler((contents, permission, _origin, details) =>
    contents === win.webContents && isLocal(contents.mainFrame) &&
    (permission === 'display-capture' || (permission === 'media' && details.mediaType === 'audio')));
  session.setDisplayMediaRequestHandler(async (request, reply) => {
    if (!request.videoRequested || !isLocal(request.frame) || pending) return reply({});
    try {
      const sources = await desktopCapturer.getSources({ types: ['screen', 'window'], thumbnailSize: { width: 240, height: 146 } });
      if (!isLocal(request.frame) || !sources.length) return reply({});
      // PipeWire presents the compositor's chooser when getSources is called.
      if (process.platform === 'linux' && process.env.XDG_SESSION_TYPE === 'wayland' && sources.length === 1) {
        return reply({ video: sources[0] });
      }
      pending = { sources, reply, timer: setTimeout(() => settle(), 120000) };
      win.webContents.send('sources', sources.map(source => ({
        id: source.id, name: source.name, thumbnail: source.thumbnail.toDataURL()
      })));
    } catch {
      reply({});
    }
  }, { useSystemPicker: true });
  ipcMain.on('source-choice', (event, id) => {
    if (isLocal(event.senderFrame) && pending) settle(pending.sources.find(source => source.id === id));
  });
  win.once('closed', () => { settle(); ipcMain.removeAllListeners('source-choice'); });
  return () => process.platform === 'darwin' ? systemPreferences.getMediaAccessStatus('screen') : '';
}
module.exports = { configureSources };
