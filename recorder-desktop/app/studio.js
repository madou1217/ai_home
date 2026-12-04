'use strict';

const api = window.studio;
const get = id => document.getElementById(id);
const video = get('preview');
const picker = get('picker');
let display;
let microphone;
let recording;
let busy = false;
let micEnabled = false;
let selectedName = '';
let preparing = false;
let stopRequested = false;
let elapsed = 0;
let segmentStart = 0;

function clock() {
  const total = Math.floor((elapsed + (segmentStart ? performance.now() - segmentStart : 0)) / 1000);
  const parts = [Math.floor(total / 60) % 60, total % 60];
  if (total >= 3600) parts.unshift(Math.floor(total / 3600));
  get('time').textContent = parts.map(n => String(n).padStart(2, '0')).join(':');
}
setInterval(clock, 250);

function notice(text = '') {
  get('permission').hidden = true;
  get('notice').textContent = text;
  get('notice').hidden = !text;
}
function describe(error) {
  return String(error.message || error).replace(/^Error invoking remote method '[^']+': Error: /, '');
}
function paint() {
  const ready = Boolean(display);
  const active = Boolean(recording);
  const paused = recording?.state === 'paused';
  const working = busy || preparing || recording?.state === 'inactive';
  get('empty').hidden = ready;
  video.hidden = !ready;
  get('source-bar').hidden = !ready;
  get('select').disabled = working;
  get('disconnect').disabled = active || working;
  get('mic').disabled = active || working;
  get('mic').setAttribute('aria-pressed', String(micEnabled));
  get('mic').title = '麦克风 · ' + (micEnabled ? '开启' : '关闭');
  get('folder').disabled = active || working;
  get('shot').disabled = !ready || working;
  get('record').disabled = !ready || working;
  get('record').classList.toggle('live', active);
  get('record').querySelector('span').textContent = active ? '停止并保存' : '开始录制';
  get('pause').hidden = !active;
  get('pause').disabled = working;
  const pauseLabel = paused ? '继续录制' : '暂停录制';
  get('pause').setAttribute('aria-label', pauseLabel);
  get('pause').title = pauseLabel;
  get('pause').querySelector('use').setAttribute('href', paused ? '#i-play' : '#i-pause');
  get('state').textContent = preparing ? '准备中' : active ? (recording.state === 'inactive' ? '保存中' : paused ? '已暂停' : '录制中') : ready ? '预览中' : '待选画面';
  get('state').dataset.active = String(active);
  clock();
}
function icon(id) {
  const ns = 'http://www.w3.org/2000/svg';
  const svg = document.createElementNS(ns, 'svg');
  const use = document.createElementNS(ns, 'use');
  use.setAttribute('href', '#i-' + id);
  svg.append(use);
  return svg;
}
function bind(id, action) {
  get(id).addEventListener('click', () => Promise.resolve().then(action).catch(err => notice(describe(err))));
}
async function refresh() {
  const data = await api.studio();
  get('version').textContent = '版本 ' + data.version;
  get('folder-label').textContent = data.folder;
  get('folder-label').title = data.folder;
  get('no-files').hidden = data.files.length > 0;
  get('files').replaceChildren(...data.files.map(name => {
    const row = document.createElement('li');
    row.className = 'file';
    const open = document.createElement('button');
    const label = document.createElement('span');
    const shot = name.endsWith('.png');
    const stamp = name.slice(4, 23);
    label.textContent = (shot ? '截图' : name.endsWith('.partial.webm') ? '中断的录屏' : '录屏') + ' · ' +
      new Date(stamp.slice(0, 13) + ':' + stamp.slice(14, 16) + ':' + stamp.slice(17) + 'Z').toLocaleString();
    open.title = name;
    open.append(icon(shot ? 'camera' : 'movie'), label);
    open.onclick = () => openMedia(name, shot);
    const reveal = document.createElement('button');
    reveal.className = 'icon';
    reveal.title = '在文件夹中显示';
    reveal.setAttribute('aria-label', reveal.title);
    reveal.append(icon('folder'));
    reveal.onclick = () => api.reveal(name).catch(err => notice(describe(err)));
    row.append(open, reveal);
    return row;
  }));
}
function openMedia(name, shot) {
  const target = get(shot ? 'still' : 'playback');
  get('replay-title').textContent = shot ? '截图预览' : '录屏回放';
  target.hidden = false;
  target.src = 'aih-media://library/' + encodeURIComponent(name);
  get('replay').showModal();
  if (!shot) target.play().catch(() => {});
}
get('replay').addEventListener('close', () => {
  get('playback').pause();
  for (const id of ['playback', 'still']) {
    get(id).removeAttribute('src');
    get(id).hidden = true;
  }
  get('playback').load();
});
bind('close-replay', () => get('replay').close());
bind('permission', () => api['screen-settings']());
function stopTracks(stream) {
  for (const track of stream?.getTracks() || []) track.stop();
}
function disconnect() {
  stopTracks(display);
  display = undefined;
  video.srcObject = null;
  paint();
}
async function selectSource() {
  if (busy || display) return;
  busy = true;
  paint();
  notice();
  selectedName = '';
  try {
    display = await navigator.mediaDevices.getDisplayMedia({ video: { frameRate: { ideal: 30, max: 30 } }, audio: false });
    const track = display.getVideoTracks()[0];
    get('source-label').textContent = selectedName || track.label || '屏幕';
    track.onended = () => { stopRecording(); disconnect(); };
    video.srcObject = display;
    await video.play();
  } catch (error) {
    disconnect();
    const { screenAccess } = await api.studio();
    notice(screenAccess === 'denied' || screenAccess === 'restricted'
      ? '请在系统设置 → 隐私与安全性 → 屏幕与系统音频录制中允许 AIH Recorder，然后重新打开。'
      : error.name === 'NotAllowedError' ? '已取消或未获准共享画面。' : describe(error));
    get('permission').hidden = screenAccess !== 'denied' && screenAccess !== 'restricted';
  } finally {
    busy = false;
    paint();
  }
}

api.sources(sources => {
  const choices = sources.map(source => {
    const button = document.createElement('button');
    button.className = 'choice';
    const thumb = document.createElement('img');
    thumb.src = source.thumbnail;
    thumb.alt = '';
    const label = document.createElement('span');
    label.textContent = source.name;
    button.title = source.name;
    button.append(thumb, label);
    button.onclick = () => { selectedName = source.name; api.choose(source.id); };
    return button;
  });
  get('choices').replaceChildren(...choices);
  picker.showModal();
});
api['picker-closed'](() => { picker.close(); get('choices').replaceChildren(); });
picker.addEventListener('cancel', event => { event.preventDefault(); api.choose(null); });
bind('cancel', () => api.choose(null));

function freezeTime() {
  if (segmentStart) elapsed += performance.now() - segmentStart;
  segmentStart = 0;
}
function stopRecording() {
  if (preparing) stopRequested = true;
  if (recording && recording.state !== 'inactive') {
    freezeTime();
    recording.stop();
    paint();
  }
}
api['stop-before-close'](stopRecording);

async function startRecording() {
  preparing = true;
  stopRequested = false;
  paint();
  notice();
  let opened = false;
  try {
    if (micEnabled) microphone = await navigator.mediaDevices.getUserMedia({ audio: true, video: false });
    if (!display?.active) throw new Error('共享画面已结束');
    const tracks = [...display.getVideoTracks(), ...(microphone?.getAudioTracks() || [])];
    const stream = new MediaStream(tracks);
    const codecs = micEnabled ? ['vp9,opus', 'vp8,opus'] : ['vp9', 'vp8'];
    const mimeType = codecs.map(codec => 'video/webm;codecs=' + codec).find(type => MediaRecorder.isTypeSupported(type)) || 'video/webm';
    const recorder = new MediaRecorder(stream, { mimeType });
    await api.begin();
    opened = true;
    let pending = Promise.resolve();
    let error;
    let queued = 0;
    recorder.ondataavailable = event => {
      if (!event.data.size || error) return;
      queued += event.data.size;
      if (queued > 48 * 1024 * 1024) stopRecording();
      pending = pending.then(async () => {
        if (error) return;
        const bytes = new Uint8Array(await event.data.arrayBuffer());
        for (let i = 0; i < bytes.length; i += 4 * 1024 * 1024) {
          await api.append(bytes.subarray(i, i + 4 * 1024 * 1024));
        }
      }).catch(err => { error = err; stopRecording(); }).finally(() => { queued -= event.data.size; });
    };
    recorder.onerror = event => { error = event.error || new Error('编码失败'); stopRecording(); };
    recorder.onstop = async () => {
      freezeTime();
      stopTracks(microphone);
      microphone = undefined;
      disconnect();
      try {
        await pending;
        await api.finish(!error, elapsed);
        if (error) throw error;
        notice('录屏已保存');
      } catch (err) { notice(describe(err)); }
      finally {
        recording = undefined;
        paint();
        await refresh().catch(err => notice(describe(err)));
      }
    };
    recorder.start(800);
    recording = recorder;
    elapsed = 0;
    segmentStart = performance.now();
    if (stopRequested || !display?.active) stopRecording();
  } catch (err) {
    stopTracks(microphone);
    microphone = undefined;
    if (opened) await api.finish(false);
    notice(err.name === 'NotAllowedError' ? '未获准使用麦克风，可关闭麦克风再录制。' : describe(err));
  } finally {
    preparing = false;
    paint();
  }
}
async function screenshot() {
  if (!video.videoWidth || !video.videoHeight) throw new Error('请等待画面就绪');
  const canvas = document.createElement('canvas');
  canvas.width = video.videoWidth;
  canvas.height = video.videoHeight;
  canvas.getContext('2d').drawImage(video, 0, 0);
  const blob = await new Promise(resolve => canvas.toBlob(resolve, 'image/png'));
  if (!blob) throw new Error('截图失败');
  await api.snapshot(new Uint8Array(await blob.arrayBuffer()));
  notice('截图已保存');
  await refresh();
}
bind('select', selectSource);
bind('disconnect', disconnect);
bind('mic', () => { micEnabled = !micEnabled; paint(); });
bind('record', () => recording ? stopRecording() : startRecording());
bind('pause', () => {
  if (recording?.state === 'recording') { recording.pause(); freezeTime(); }
  else if (recording?.state === 'paused') { recording.resume(); segmentStart = performance.now(); }
  paint();
});
bind('shot', screenshot);
bind('folder', async () => { await api['choose-folder'](); await refresh(); });
bind('open-folder', () => api['open-folder']());
bind('about', () => get('info').showModal());
bind('close-info', () => get('info').close());
paint();
refresh().catch(error => notice(describe(error)));
