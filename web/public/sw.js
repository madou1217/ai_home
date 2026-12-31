// HarmonyOS 6 + dsh 极速高刷离线缓存 ServiceWorker
// CACHE_NAME 由构建脚本 web/scripts/stamp-sw-cache.js 用产物 hash 改写：文件名 hash 变了缓存名就变，
// 客户端不会继续吃旧缓存（改前端却忘记 bump 缓存版本，曾导致「服务端已更新但页面还是旧文案」）。
/* global URLPattern: readonly, console: readonly */
const CACHE_NAME = 'aih-hos6-pwa-dev';
const PRECACHE_URLS = [
  '/ui/',
  '/ui/manifest.json',
  '/ui/ai-home-logo.png'
];

// Returning from a fetch handler still requires the browser to start and
// dispatch to the worker. Route API traffic straight to the network even
// while the offline UI worker is asleep in a background tab.
const NETWORK_PATHS = ['/v0/*', '/v1/*', '/api/*', '/healthz', '/readyz'];

async function installNetworkRoutes(event) {
  if (typeof event.addRoutes !== 'function' || typeof URLPattern !== 'function') return;
  try {
    await event.addRoutes(NETWORK_PATHS.map((pathname) => ({
      condition: { urlPattern: new URLPattern({ baseURL: self.location.origin, pathname }) },
      source: 'network'
    })));
  } catch (error) {
    // Older implementations must still install the offline UI and fall
    // through to the browser's normal network stack in the fetch handler.
    console.warn('AIH: static API routing unavailable', error);
  }
}

self.addEventListener('install', (event) => {
  event.waitUntil(installNetworkRoutes(event));
  event.waitUntil(
    caches.open(CACHE_NAME).then((cache) => {
      return cache.addAll(PRECACHE_URLS);
    }).then(() => self.skipWaiting())
  );
});

self.addEventListener('activate', (event) => {
  event.waitUntil(
    caches.keys().then((keys) => {
      return Promise.all(
        keys.map((key) => {
          if (key.startsWith('aih-hos6-pwa-') && key !== CACHE_NAME) {
            return caches.delete(key);
          }
        })
      );
    }).then(() => self.clients.claim())
  );
});

self.addEventListener('fetch', (event) => {
  const url = new URL(event.request.url);

  // 只处理 http(s) 同源/跨源 GET 请求：扩展程序、data:、chrome-extension: 等 scheme
  // 无法被 Cache API 接受，否则 c.put 会抛 'Request scheme ... is unsupported'。
  if (event.request.method !== 'GET' || (url.protocol !== 'http:' && url.protocol !== 'https:')) {
    return;
  }

  // A version check must always go to the current server, never cached HTML.
  if (url.origin !== self.location.origin || url.searchParams.has('_aih_version_check')) return;

  // API 请求与 SSE 流式请求直连，不走缓存
  if (!url.pathname.startsWith('/ui/') || event.request.headers.get('accept')?.includes('text/event-stream')) {
    return;
  }

  // A Range or conditional request must reach ServeContent, never a cached 200.
  if (['range', 'if-match', 'if-none-match', 'if-modified-since', 'if-unmodified-since'].some(h => event.request.headers.has(h))) return;

  // 静态资源采用 Cache First；仅非哈希文件需要后台刷新。
  if (url.pathname.startsWith('/ui/static/') || url.pathname.endsWith('.js') || url.pathname.endsWith('.css') || url.pathname.endsWith('.png')) {
    const stampedBundle = CACHE_NAME !== 'aih-hos6-pwa-dev'
      && /\.[a-f0-9]{8,}\.(?:async\.)?(?:m?js|css)$/i.test(url.pathname);
    event.respondWith(
      caches.match(event.request, { cacheName: CACHE_NAME }).then((cached) => {
        if (cached) {
          // The stamp covers the source bytes of hashed JS/CSS (including
          // same-name rebundles), not arbitrary static files or dev output.
          if (stampedBundle && cached.headers.get('cache-control')?.split(',').some(v => v.trim().toLowerCase() === 'immutable')) return cached;
          fetch(event.request).then((networkRes) => {
            if (networkRes.ok) {
              caches.open(CACHE_NAME).then((c) => c.put(event.request, networkRes)).catch(() => {});
            }
          }).catch(() => {});
          return cached;
        }
        // On the first fill after a worker upgrade, revalidate even a fresh
        // immutable HTTP cache entry. A 304 can still reuse all of its bytes.
        return fetch(event.request, stampedBundle ? { cache: 'no-cache' } : undefined).then((res) => {
          if (res.ok) {
            const clone = res.clone();
            caches.open(CACHE_NAME).then((c) => c.put(event.request, clone)).catch(() => {});
          }
          return res;
        });
      })
    );
    return;
  }

  // HTML 导航页采用 Network First + Fallback to Cache
  if (event.request.mode === 'navigate') {
    event.respondWith(
      fetch(event.request, { cache: 'no-store' }).then((res) => {
        if (res.ok) {
          const clone = res.clone();
          caches.open(CACHE_NAME).then((c) => c.put(event.request, clone)).catch(() => {});
        }
        return res;
      }).catch(() => {
        return caches.match(event.request).then((cached) => cached || caches.match('/ui/'));
      })
    );
  }
});
