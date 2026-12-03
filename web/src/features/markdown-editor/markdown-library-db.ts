let connection: Promise<IDBDatabase> | undefined;
export function database() {
  if (connection) return connection;
  connection = new Promise<IDBDatabase>((resolve, reject) => {
    const request = indexedDB.open('aih.markdown-library', 1);
    request.onupgradeneeded = () => {
      const items = request.result.createObjectStore('items', { keyPath: 'key' });
      items.createIndex('updated', 'updatedAt');
      items.createIndex('path', 'path');
      request.result.createObjectStore('bodies');
      request.result.createObjectStore('settings');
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
