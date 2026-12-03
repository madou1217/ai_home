// AppKit needs the hit regions before a press reaches the webview.
(() => {
  if (window.top !== window) return;
  let pending = false;
  let lastLayout = '';
  let areas = [];
  let observed = new Set();
  let modal;
  const resize = new ResizeObserver(schedule);
  const controlsSelector = 'button, a, input:not([readonly]), select, textarea, [contenteditable="true"]';

  function rect(element) {
    const { left, top, right, bottom } = element.getBoundingClientRect();
    return [left / innerWidth, top / innerHeight, right / innerWidth, bottom / innerHeight];
  }

  function publish() {
    pending = false;
    const regions = [];
    const controls = [];
    modal = document.querySelector('dialog[open]');
    areas = Array.from(document.querySelectorAll('[data-tauri-drag-region]'));
    const next = new Set(areas);
    if (!modal) {
      for (const area of areas) {
        if (!area.getClientRects().length || area.closest('[inert]')) continue;
        regions.push(rect(area));
        for (const control of area.querySelectorAll(controlsSelector)) {
          next.add(control);
          controls.push(rect(control));
        }
      }
    }
    for (const element of observed) if (!next.has(element)) resize.unobserve(element);
    for (const element of next) if (!observed.has(element)) resize.observe(element);
    observed = next;
    const layout = JSON.stringify([regions, controls]);
    if (layout !== lastLayout && window.__TAURI_INTERNALS__) {
      lastLayout = layout;
      window.__TAURI_INTERNALS__.invoke('set_titlebar_regions', { regions, controls });
    }
  }

  function schedule() {
    if (!pending) {
      pending = true;
      requestAnimationFrame(publish);
    }
  }

  new MutationObserver(records => {
    // A keystroke or Monaco scroll changes the document body independently of its chrome.
    if (!areas.length || (modal && !modal.isConnected) || records.some(record =>
      record.type === 'attributes' || areas.some(area => !area.isConnected || area.contains(record.target))
    )) schedule();
  }).observe(document, {
    subtree: true, childList: true, attributes: true, attributeFilter: ['inert', 'open', 'data-rail', 'readonly']
  });
  window.addEventListener('resize', schedule);
  document.addEventListener('DOMContentLoaded', schedule);
  schedule();
})();
