const DEFAULT_TTL_MS = 5 * 60 * 1000;
const MAX_ENTRIES = 48;

interface CacheEntry<T> {
  data: T;
  savedAt: number;
}

const store = new Map<string, CacheEntry<unknown>>();

function cacheKey(scope: string, key: string): string {
  return `${scope || 'default'}::${key}`;
}

export function readRouteSnapshot<T>(
  scope: string,
  key: string,
  maxAgeMs = DEFAULT_TTL_MS,
): T | undefined {
  const fullKey = cacheKey(scope, key);
  const entry = store.get(fullKey);
  if (!entry) return undefined;
  if (Date.now() - entry.savedAt > maxAgeMs) {
    store.delete(fullKey);
    return undefined;
  }
  // Refresh insertion order (LRU)
  store.delete(fullKey);
  store.set(fullKey, entry);
  return entry.data as T;
}

export function writeRouteSnapshot<T>(scope: string, key: string, data: T): void {
  const fullKey = cacheKey(scope, key);
  if (store.has(fullKey)) {
    store.delete(fullKey);
  }
  store.set(fullKey, { data, savedAt: Date.now() });
  while (store.size > MAX_ENTRIES) {
    const oldest = store.keys().next().value;
    if (oldest === undefined) break;
    store.delete(oldest);
  }
}

export function clearRouteSnapshots(scope?: string): void {
  if (!scope) {
    store.clear();
    return;
  }
  const prefix = `${scope}::`;
  for (const key of Array.from(store.keys())) {
    if (key.startsWith(prefix)) {
      store.delete(key);
    }
  }
}
