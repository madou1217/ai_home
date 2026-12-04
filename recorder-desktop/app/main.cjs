const { app, BrowserWindow, ipcMain, dialog, shell, Menu, protocol, net, clipboard } = require('electron');
const fs = require('node:fs/promises');
const path = require('node:path');
const { pathToFileURL } = require('node:url');
const { Recordings } = require('./recordings.cjs');
const { configureShortcuts } = require('./shortcuts.cjs');
const { useImage } = require('./lingua.cjs');
const { configureSources } = require('./sources.cjs');

protocol.registerSchemesAsPrivileged([{
  scheme: 'aih-media', privileges: { standard: true, secure: true, stream: true }
}]);

app.setName('AIH Recorder');
if (!app.requestSingleInstanceLock()) app.quit();
else {
  app.on('second-instance', () => {
    const win = BrowserWindow.getAllWindows()[0];
    if (win?.isMinimized()) win.restore();
    win?.focus();
  });
  app.whenReady().then(openStudio).catch(error => {
    dialog.showErrorBox('AIH Recorder', error.message);
    app.quit();
  });
}
app.on('window-all-closed', () => app.quit());

async function openStudio() {
  const config = path.join(app.getPath('userData'), 'folder.json');
  let folder = path.join(app.getPath('videos'), 'AIH Recorder');
  try {
    const saved = JSON.parse(await fs.readFile(config, 'utf8'));
    if (typeof saved === 'string' && path.isAbsolute(saved)) folder = saved;
  } catch { /* A first launch uses the system video folder. */ }
  const recordings = new Recordings(folder);
  const win = new BrowserWindow({
    width: 940, height: 740, minWidth: 600, minHeight: 560,
    title: 'AIH Recorder', backgroundColor: '#15191b', autoHideMenuBar: true,
    icon: path.join(__dirname, 'icon.png'),
    webPreferences: { preload: path.join(__dirname, 'preload.cjs'), backgroundThrottling: false, sandbox: true, contextIsolation: true, nodeIntegration: false }
  });
  app.setAboutPanelOptions({ applicationName: 'AIH Recorder', applicationVersion: app.getVersion() });
  if (process.platform === 'darwin') Menu.setApplicationMenu(Menu.buildFromTemplate([
    { role: 'appMenu' }, { role: 'editMenu' }, { role: 'windowMenu' }
  ]));
  else win.removeMenu();
  win.webContents.session.protocol.handle('aih-media', async request => {
    try {
      const url = new URL(request.url);
      if (url.host !== 'library' || request.method !== 'GET') return new Response(null, { status: 404 });
      const file = await recordings.resolve(decodeURIComponent(url.pathname.slice(1)));
      return await net.fetch(pathToFileURL(file).href, { headers: request.headers });
    } catch { return new Response(null, { status: 404 }); }
  });
  const page = pathToFileURL(path.join(__dirname, 'studio.html')).href;
  const trusted = frame => frame && !win.isDestroyed() && frame === win.webContents.mainFrame && frame.url === page;
  const screenAccess = configureSources(win, trusted);
  win.webContents.setWindowOpenHandler(() => ({ action: 'deny' }));
  win.webContents.on('will-navigate', event => event.preventDefault());
  let closeRequested = false;
  function handle(channel, action) {
    ipcMain.handle(channel, (event, ...args) => {
      if (!trusted(event.senderFrame)) throw new Error('请求来源无效');
      return action(...args);
    });
  }
  handle('studio', async () => ({ folder: recordings.folder, files: await recordings.list(), version: app.getVersion(), screenAccess: screenAccess() }));
  handle('choose-folder', async () => {
    if (recordings.active) throw new Error('请先结束录制');
    const pick = await dialog.showOpenDialog(win, { properties: ['openDirectory', 'createDirectory'] });
    if (!pick.canceled && !recordings.active) {
      const tmp = config + '.tmp';
      await fs.writeFile(tmp, JSON.stringify(pick.filePaths[0]), { mode: 0o600 });
      await fs.rename(tmp, config);
      recordings.folder = pick.filePaths[0];
    }
  });
  handle('open-folder', async () => {
    await fs.mkdir(recordings.folder, { recursive: true });
    const error = await shell.openPath(recordings.folder);
    if (error) throw new Error(error);
  });
  handle('reveal', async name => shell.showItemInFolder(await recordings.resolve(name)));
  handle('screen-settings', () => {
    if (process.platform === 'darwin') return shell.openExternal('x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture');
  });
  handle('begin', kind => recordings.begin(kind));
  handle('image-action', useImage);
  handle('copy-text', text => {
    if (typeof text !== 'string' || text.length > 1000000) throw new Error('文本无效');
    clipboard.writeText(text);
  });
  handle('append', bytes => recordings.append(bytes));
  handle('finish', async (complete, duration) => {
    try { await recordings.finish(complete === true, duration); }
    finally { if (closeRequested) setImmediate(() => win.close()); }
  });
  handle('snapshot', bytes => recordings.snapshot(bytes));
  win.on('close', event => {
    if (recordings.active) {
      event.preventDefault();
      closeRequested = true;
      win.webContents.send('stop-before-close');
    }
  });
  win.webContents.on('render-process-gone', async () => {
    await recordings.finish(false).catch(() => {});
    if (!win.isDestroyed()) win.destroy();
  });
  await configureShortcuts(win,handle);
  await win.loadURL(page);
}
