const { contextBridge, ipcRenderer } = require('electron');

const api = {};
for (const channel of ['studio', 'choose-folder', 'open-folder', 'screen-settings', 'reveal', 'begin', 'append', 'finish', 'snapshot', 'copy-text', 'image-action', 'shortcut-save', 'shortcut-list']) {
  api[channel] = (...args) => ipcRenderer.invoke(channel, ...args);
}
api.choose = id => ipcRenderer.send('source-choice', id);
for (const channel of ['sources', 'picker-closed', 'stop-before-close']) {
  api[channel] = callback => ipcRenderer.on(channel, (_event, value) => callback(value));
}
contextBridge.exposeInMainWorld('studio', api);
