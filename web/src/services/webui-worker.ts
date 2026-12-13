const WORKER = '/ui/sw.js';

function isLoopback() {
  return ['127.0.0.1', 'localhost', '[::1]'].includes(location.hostname);
}

export function hasLocalWebUiWorker() {
  return isLoopback() && navigator.serviceWorker?.controller?.scriptURL === location.origin + WORKER;
}

let configured = false;

export function configureWebUiWorker() {
  if (configured || typeof window === 'undefined' || process.env.NODE_ENV !== 'production' || !('serviceWorker' in navigator)) return;
  configured = true;
  const register = () => {
    void navigator.serviceWorker.register(WORKER, { updateViaCache: 'none' }).catch(() => {});
  };
  if (isLoopback()) {
    const installed = window.matchMedia('(display-mode: standalone), (display-mode: minimal-ui), (display-mode: window-controls-overlay)').matches
      || (navigator as Navigator & { standalone?: boolean }).standalone;
    if (!installed) {
      // Don't put ordinary local tabs behind a new offline worker. Never
      // unregister an existing one: a standalone app can share its scope.
      window.addEventListener('appinstalled', register, { once: true });
      return;
    }
  }
  if (document.readyState === 'complete') register();
  else window.addEventListener('load', register, { once: true });
}
