let connection: Promise<IDBDatabase> | undefined;
export function database() {
  if (connection) return connection;
  connection = new Promise<IDBDatabase>((resolve, reject) => {
    const request = indexedDB.open('aih.markdown-library', 3);
    request.onupgradeneeded = (event) => {
      const db = request.result;
      if (!db.objectStoreNames.contains('items')) {
        const items = db.createObjectStore('items', { keyPath: 'key' });
        items.createIndex('updated', 'updatedAt');
        items.createIndex('path', 'path');
      }
      if (!db.objectStoreNames.contains('bodies')) db.createObjectStore('bodies');
      if (!db.objectStoreNames.contains('settings')) db.createObjectStore('settings');
      if (!db.objectStoreNames.contains('history')) {
        const history = db.createObjectStore('history', { keyPath: 'path' });
        history.createIndex('opened', 'openedAt');
      }
      // v3：旧版本把任意路径打开的文件都写进了文档库。一次性标记为外部文档，
      // 让它们只出现在「打开历史」里，文档库只保留应用内创建的文档。
      if (event.oldVersion < 3 && db.objectStoreNames.contains('items')) {
        const items = request.transaction!.objectStore('items');
        const cursor = items.openCursor();
        cursor.onsuccess = () => {
          const current = cursor.result;
          if (!current) return;
          const item = current.value as { path?: string; external?: boolean };
          if (item.path && item.external === undefined) current.update({ ...item, external: true });
          current.continue();
        };
      }
    };
    request.onsuccess = () => {
      const db = request.result;
      db.onversionchange = () => { db.close(); connection = undefined; };
      resolve(db);
    };
    request.onerror = () => { connection = undefined; reject(request.error); };
  });
  return connection;
}
export function result<T>(request: IDBRequest<T>): Promise<T> {
  return new Promise((resolve, reject) => {
    request.onsuccess = () => resolve(request.result);
    request.onerror = () => reject(request.error);
  });
}
export function committed(tx: IDBTransaction) {
  return new Promise<void>((resolve, reject) => {
    tx.oncomplete = () => resolve();
    tx.onabort = () => reject(tx.error || new Error('文档库写入失败'));
    tx.onerror = () => reject(tx.error);
  });
}
