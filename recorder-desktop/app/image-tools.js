'use strict';

(() => {
  const dialog = get('image-tools');
  const canvas = get('image-base');
  const ctx = canvas.getContext('2d', { willReadFrequently: true });
  let tool = 'crop';
  let fromDisplay = false;
  let anchor;
  let selection;
  let generation = 0;
  let pendingOCR = false;
  function message(text) { get('tool-message').textContent = text; }
  function mode(name) {
    tool = name;
    for (const id of ['crop','sample']) get(id).setAttribute('aria-pressed', String(id === tool));
    canvas.style.cursor = name === 'crop' ? 'crosshair' : 'copy';
  }
  function bounds() { return selection || { x: 0, y: 0, w: canvas.width, h: canvas.height }; }
  function drawSelection() {
    const region = get('region');
    region.hidden = !selection;
    const { x, y, w, h } = bounds();
    Object.assign(region.style, {
      left: (100 * x / canvas.width) + '%', top: (100 * y / canvas.height) + '%',
      width: (100 * w / canvas.width) + '%', height: (100 * h / canvas.height) + '%'
    });
    get('pixel').textContent = w + ' × ' + h;
  }
  function point(event) {
    const box = canvas.getBoundingClientRect();
    return {
      x: Math.max(0, Math.min(canvas.width-1, Math.floor((event.clientX-box.left)*canvas.width/box.width))),
      y: Math.max(0, Math.min(canvas.height-1, Math.floor((event.clientY-box.top)*canvas.height/box.height)))
    };
  }
  function color(p) {
    const [r,g,b] = ctx.getImageData(p.x,p.y,1,1).data;
    const hex = '#' + [r,g,b].map(v=>v.toString(16).padStart(2,'0')).join('').toUpperCase();
    get('pixel').textContent = hex + ' · RGB(' + [r,g,b].join(', ') + ')';
    return hex;
  }
  function render(source, width, height, live) {
    if (!width || !height || width * height > 64e6) throw new Error('请选择 6400 万像素以内的图片');
    generation++;
    pendingOCR = false;
    get('ocr-region').disabled = false;
    canvas.width = width;
    canvas.height = height;
    ctx.drawImage(source,0,0,width,height);
    fromDisplay = live;
    anchor = selection = undefined;
    get('record-region').hidden = !live;
    get('recognition').hidden = true;
    get('transcript').value = '';
    get('alternatives').replaceChildren();
    drawSelection();
    mode('crop');
    message('拖动框选，或直接使用全图。');
    if (!dialog.open) dialog.showModal();
  }
  canvas.onpointerdown = event => {
    if (event.button !== 0) return;
    const p = point(event);
    if (tool === 'sample') {
      const hex = color(p);
      api['copy-text'](hex).then(()=>message(hex + ' 已复制'),e=>message(describe(e)));
      return;
    }
    canvas.setPointerCapture(event.pointerId);
    anchor = p;
    selection = { ...p, w:1, h:1 };
    drawSelection();
  };
  canvas.onpointermove = event => {
    const p = point(event);
    if (tool === 'sample') { color(p); return; }
    if (!anchor) return;
    selection = { x:Math.min(anchor.x,p.x), y:Math.min(anchor.y,p.y), w:Math.abs(p.x-anchor.x)+1, h:Math.abs(p.y-anchor.y)+1 };
    drawSelection();
  };
  canvas.onlostpointercapture = () => { anchor = undefined; };
  function action(id, handler) {
    get(id).addEventListener('click', () => Promise.resolve().then(handler).catch(e=>message(describe(e))));
  }
  async function png() {
    const {x,y,w,h} = bounds();
    const result = document.createElement('canvas');
    result.width=w;result.height=h;
    result.getContext('2d').drawImage(canvas,x,y,w,h,0,0,w,h);
    const blob = await new Promise(resolve=>result.toBlob(resolve,'image/png'));
    if (!blob) throw new Error('无法读取选区');
    return new Uint8Array(await blob.arrayBuffer());
  }
  async function openFile(file) {
    if (!file) return;
    if (!file.type.startsWith('image/') || file.size>20*1024*1024) throw new Error('请选择 20 MB 内的图片');
    const bitmap = await createImageBitmap(file);
    try { render(bitmap,bitmap.width,bitmap.height,false); } finally { bitmap.close(); }
  }
  get('image-file').onchange = async event => {
    try { await openFile(event.target.files[0]); } catch(e) { notice(describe(e)); }
    finally { event.target.value=''; }
  };
  document.addEventListener('paste', event=>{
    if (recording || preparing || (dialog.open && event.target.matches('textarea,input'))) return;
    const image = Array.from(event.clipboardData?.files||[]).find(f=>f.type.startsWith('image/'));
    if (image) { event.preventDefault();openFile(image).catch(e=>notice(describe(e))); }
  });
  bind('pick-color',async()=>{
    if (window.EyeDropper) {
      try {
        const {sRGBHex} = await new EyeDropper().open();
        await api['copy-text'](sRGBHex.toUpperCase());
        notice(sRGBHex.toUpperCase()+' 已复制');
        return;
      } catch(error) { if(error.name==='AbortError')return; }
    }
    useAudioMode(false);
    if (!display) await selectSource();
    if (display){render(video,video.videoWidth,video.videoHeight,true);mode('sample');message('点击画面中的像素复制 HEX。');}
  });
  bind('load-image',()=>get('image-file').click());
  bind('capture-tools',async ()=>{
    useAudioMode(false);
    if (!display) await selectSource();
    if (display) render(video,video.videoWidth,video.videoHeight,true);
  });
  action('close-tools',()=>dialog.close());
  dialog.onclose = () => {
    generation++;
    canvas.width = canvas.height = 1;
    get('transcript').value = '';
    get('alternatives').replaceChildren();
  };
  action('crop',()=>mode('crop'));
  action('sample',()=>{mode('sample');message('移动查看像素值，点击复制 HEX。');});
  action('clear-region',()=>{selection=undefined;drawSelection();});
  action('save-region',async()=>{await api.snapshot(await png());message('截图已保存');await refresh();});
  action('record-region',async()=>{
    if (!fromDisplay || !display?.active) throw new Error('请重新选择共享画面');
    cropRegion = {...bounds()};
    dialog.close();
    await startRecording();
  });
  action('copy-result',async()=>{await api['copy-text'](get('transcript').value); message('识别文字已复制');});
  async function recognize() {
    if (pendingOCR) return;
    pendingOCR = true;
    const epoch = generation;
    get('ocr-region').disabled = true;
    get('recognition').hidden = false;
    get('transcript').value = '';
    get('alternatives').replaceChildren();
    message('正在识别选区…');
    try {
      const result = await api['image-action']('ocr',await png(),get('ocr-mode').value);
      if (epoch !== generation) return;
      get('transcript').value = result.text;
      message(result.provider + ' · ' + ({agree:'引擎结果一致',review:'结果有分歧，可选择原文核对',single:'单引擎结果'})[result.agreement]);
      for (const candidate of result.candidates) {
        if (result.agreement !== 'review') break;
        const button = document.createElement('button');
        button.textContent = candidate.provider;
        button.onclick = ()=>{get('transcript').value = candidate.text;message('已选用 '+candidate.provider);};
        get('alternatives').append(button);
      }
      if(result.unavailable.length) {
        const details=document.createElement('details'),summary=document.createElement('summary');
        summary.textContent='其他引擎状态';details.append(summary,document.createTextNode(result.unavailable.join('；')));
        get('alternatives').append(details);
      }
    } catch (error) { if (epoch === generation) message(describe(error)); }
    finally { if (epoch === generation) { pendingOCR=false; get('ocr-region').disabled=false; } }
  }
  action('ocr-region',recognize);
  get('ocr-mode').onchange = recognize;
  action('translate-region',async()=>{await api['image-action']('translate',await png());message('图片已送入 Lingua');});
  function cropStream(source, rect) {
    const frame = document.createElement('canvas');
    frame.width=rect.w;frame.height=rect.h;
    const drawing=frame.getContext('2d');
    let next;
    function paintFrame() {
      drawing.drawImage(source,rect.x,rect.y,rect.w,rect.h,0,0,rect.w,rect.h);
      next=source.requestVideoFrameCallback(paintFrame);
    }
    paintFrame();
    const stream=frame.captureStream(30);
    return {stream,stop(){source.cancelVideoFrameCallback(next);stopTracks(stream);}};
  }
  function waveform(stream) {
    const context=new AudioContext(),analyser=context.createAnalyser(),input=context.createMediaStreamSource(stream);
    input.connect(analyser);
    const bytes=new Uint8Array(analyser.fftSize);
    const wave=get('wave'),pen=wave.getContext('2d');
    let next;
    function update() {
      analyser.getByteTimeDomainData(bytes);
      pen.clearRect(0,0,wave.width,wave.height);pen.beginPath();
      for(let i=0;i<wave.width;i++) {
        const y=bytes[Math.floor(i*bytes.length/wave.width)]*wave.height/256;
        if(i===0)pen.moveTo(i,y);else pen.lineTo(i,y);
      }
      pen.strokeStyle='#a4d9bd';pen.lineWidth=2;pen.stroke();
      next=requestAnimationFrame(update);
    }
    update();
    return ()=>{cancelAnimationFrame(next);input.disconnect();if(context.state!=='closed') void context.close().catch(()=>{});pen.clearRect(0,0,wave.width,wave.height);};
  }
  window.captureTools={cropStream,waveform};
})();
