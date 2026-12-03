// One offline About surface for both Tauri apps. Only the native backend contacts GitHub.
class DesktopReleaseControl extends HTMLElement {
  connectedCallback() {
    if (this.shadowRoot) return;
    const shadow = this.attachShadow({ mode: 'open' });
    shadow.innerHTML = `<style>
      :host {display:block;font:13px/1.45 system-ui,sans-serif;color:inherit}
      button {font:inherit;cursor:pointer;color:inherit} button:focus-visible {outline:2px solid #519f7f;outline-offset:2px}
      .entry {display:flex;align-items:center;gap:8px;background:transparent;border:0;border-radius:6px;padding:7px 9px;text-align:start}
      .entry:hover,.close:hover {background:color-mix(in srgb,currentColor 9%,transparent)}
      .entry svg {width:15px;height:15px} .entry small {color:inherit;opacity:.8}
      dialog {color-scheme:light dark;color:CanvasText;background:Canvas;width:min(340px,calc(100vw - 48px));box-sizing:border-box;border:1px solid color-mix(in srgb,currentColor 18%,transparent);border-radius:15px;padding:22px;box-shadow:0 16px 60px #0003}
      dialog[open] {animation:appear .16s ease-out} dialog::backdrop {background:#15231c44}
      h2 {font-size:19px;line-height:1.25;margin:0 26px 8px 0} p {margin:8px 0} .version {font-variant-numeric:tabular-nums}
      .close {position:absolute;right:10px;top:10px;width:28px;height:28px;border:0;background:transparent;border-radius:6px;font-size:19px}
      .status {margin-top:18px;color:color-mix(in srgb,CanvasText 74%,Canvas);min-height:1.5em}
      footer {display:flex;gap:8px;justify-content:flex-end;margin-top:18px}
      footer button {border:1px solid color-mix(in srgb,currentColor 20%,transparent);border-radius:7px;padding:6px 12px;background:transparent}
      footer button:disabled {cursor:wait;opacity:.6} .download {background:#275d47;color:#fff}
      @keyframes appear {from {opacity:0;transform:translateY(4px)}} @media(prefers-reduced-motion:reduce){dialog[open]{animation:none}}
    </style>
    <button class="entry" type="button"><svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" aria-hidden="true"><circle cx="12" cy="12" r="9"/><path d="M12 10.5v6m0-10v1.8"/></svg>关于与更新 <small></small></button>
    <dialog aria-labelledby="name"><h2 id="name"></h2><button class="close" type="button" aria-label="关闭">×</button>
      <p class="version"></p><p class="status" role="status" aria-live="polite"></p>
      <footer><button class="check" type="button">检查更新</button><button class="download" type="button" hidden>前往 GitHub 下载</button></footer>
    </dialog>`;
    const el = selector => shadow.querySelector(selector);
    const invoke = (...args) => window.__TAURI__.core.invoke(...args);
    const name = this.getAttribute('product');
    const cacheKey = 'aih:desktop-release:' + name;
    const dialog = el('dialog');
    const entry = el('.entry');
    const checkButton = el('.check');
    const download = el('.download');
    const status = el('.status');
    el('h2').textContent = name;
    entry.setAttribute('aria-label', '关于 ' + name + ' 与更新');
    const show = () => { if (!dialog.open && this.isConnected) dialog.showModal(); };
    entry.onclick = show;
    el('.close').onclick = () => dialog.close();
    dialog.onclick = event => { if (event.target === dialog) {
      const bounds = dialog.getBoundingClientRect();
      if (event.clientX < bounds.left || event.clientX > bounds.right || event.clientY < bounds.top || event.clientY > bounds.bottom) dialog.close();
    }};
    let version;
    let latest;
    const paint = result => {
      latest = result.latest;
      status.textContent = result.available ? '可更新至 ' + latest : latest ? '已是最新可用版本' : 'GitHub 暂无适用于此平台的正式安装包';
      download.hidden = !result.available;
      el('.entry small').textContent = result.available ? '有更新' : version;
    };
    const check = async automatic => {
      if (checkButton.disabled || !version) return;
      checkButton.disabled = true;
      status.textContent = '正在检查 GitHub 发行版…';
      download.hidden = true;
      try {
        const result = await invoke('check_desktop_release');
        paint(result);
        localStorage.setItem(cacheKey, JSON.stringify({ version, checked: Date.now(), result }));
        if (automatic && result.available && localStorage.getItem(cacheKey + ':seen') !== latest && this.isConnected) {
          localStorage.setItem(cacheKey + ':seen', latest); show();
        }
      } catch (error) { status.textContent = String(error); }
      finally { checkButton.disabled = false; }
    };
    checkButton.onclick = () => check(false);
    download.onclick = () => invoke('open_desktop_release', { version: latest }).catch(error => { status.textContent = String(error); });
    const refresh = () => {
      if (!version || document.hidden || !this.isConnected) return;
      let cached;
      try { cached = JSON.parse(localStorage.getItem(cacheKey)); } catch { /* A fresh check replaces an old cache. */ }
      if (cached?.version === version && cached.result && Date.now() - cached.checked < 6 * 3600000) paint(cached.result);
      else void check(true);
    };
    this.refresh = refresh;
    window.addEventListener('focus', refresh);
    this.timer = setInterval(refresh, 6 * 3600000);
    invoke('desktop_release_info').then(info => {
      version = info.version;
      const os = { macos:'macOS', windows:'Windows', linux:'Linux' }[info.os] || info.os;
      el('.version').textContent = '版本 ' + version + ' · ' + os + ' ' + info.arch;
      el('.entry small').textContent = version;
      refresh();
    }).catch(error => { status.textContent = String(error); });
  }
  disconnectedCallback() {
    clearInterval(this.timer);
    window.removeEventListener('focus', this.refresh);
  }
}
customElements.define('aih-release-control', DesktopReleaseControl);
