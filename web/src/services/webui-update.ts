// Detect a newer application bundle even when the current tab is still running
// old JavaScript. Do not auto-reload: the user may have unsaved forms or chats.
let installed = false;
export function installWebUiUpdateCheck() {
  if (installed || typeof window === 'undefined' || process.env.NODE_ENV !== 'production') return;
  const scriptId = (doc: Document) => Array.from(doc.querySelectorAll<HTMLScriptElement>('script[src]'))
    .map(script => script.getAttribute('src') || '')
    .find(src => /(?:^|\/)umi\.[a-z0-9]+\.js(?:\?|$)/i.test(src)) || '';
  const loaded = scriptId(document);
  if (!loaded) return;
  installed = true;
  let checking = false;
  let shown = false;
  const check = async () => {
    if (checking || shown || document.visibilityState === 'hidden') return;
    checking = true;
    try {
      const response = await fetch('/ui/?_aih_version_check=' + Date.now(), { cache: 'no-store', credentials: 'same-origin' });
      if (!response.ok) return;
      const next = scriptId(new DOMParser().parseFromString(await response.text(), 'text/html'));
      if (!next || next === loaded) return;
      shown = true;
      const notice = document.createElement('div');
      notice.setAttribute('role', 'status');
      notice.setAttribute('aria-label', 'WebUI 版本更新');
      Object.assign(notice.style, {
        position:'fixed', bottom:'20px', left:'50%', transform:'translateX(-50%)',
        zIndex:'99999', display:'flex', flexWrap:'wrap', alignItems:'center', gap:'12px',
        padding:'12px 16px', borderRadius:'10px', background:'#172332', color:'#fff',
        border:'1px solid #60758a', boxShadow:'0 6px 24px #0005', maxWidth:'calc(100vw - 32px)'
      });
      const label = document.createElement('span');
      label.textContent = 'AIH WebUI 已更新，刷新后使用最新功能。';
      const refresh = document.createElement('button');
      refresh.type = 'button';
      refresh.textContent = '加载新版';
      Object.assign(refresh.style,{cursor:'pointer',border:'0',borderRadius:'10px',padding:'7px 12px',background:'#e3edf8',color:'#172332',fontWeight:'600'});
      refresh.onclick = () => {
        const url = new URL(location.href);
        url.searchParams.set('_aih_build', next.match(/umi\.([a-z0-9]+)\.js/i)?.[1] || String(Date.now()));
        location.replace(url.toString());
      };
      const later = document.createElement('button');
      later.type = 'button';
      later.textContent = '稍后';
      Object.assign(later.style,{cursor:'pointer',border:'1px solid #8594a3',borderRadius:'10px',padding:'7px 12px',background:'transparent',color:'#fff'});
      later.onclick = () => { notice.remove(); window.setTimeout(()=>{shown=false;}, 300000); };
      notice.append(label,refresh,later);
      document.body.appendChild(notice);
    } catch { /* Offline: keep the current application usable. */ }
    finally { checking = false; }
  };
  window.addEventListener('focus', () => void check());
  document.addEventListener('visibilitychange', () => void check());
  window.setInterval(() => void check(), 30000);
  if ('serviceWorker' in navigator) {
    navigator.serviceWorker.addEventListener('controllerchange', () => void check());
  }
  void check();
}
