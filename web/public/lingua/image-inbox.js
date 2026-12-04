(() => {
  const transport = window.LinguaTransport;
  if (!transport.native) return;
  let opening = false;
  async function check(open = false) {
    if (opening) return;
    opening = true;
    try {
      const ids = await transport.invoke('queued_images');
      let entry = document.getElementById('incoming-image');
      if (!ids.length) { entry?.remove(); return; }
      if (open || (!src && !busy && (page === 'translate' || (page === 'ocr' && !selectedFile)))) {
        const id = ids[0];
        const bytes = await transport.invoke('read_queued_image', { id });
        const image = new File([bytes], 'AIH Recorder.png', { type: 'image/png' });
        go('ocr');
        await showFile(image);
        await transport.invoke('acknowledge_image', { id });
        entry?.remove();
        setTimeout(() => check(), 0);
        return;
      }
      if (!entry) {
        entry = document.createElement('button');
        entry.id = 'incoming-image';
        entry.className = 'btn';
        entry.addEventListener('click', () => check(true));
        document.querySelector('.sidebar-bottom').prepend(entry);
      }
      entry.textContent = '查看收到的图片（' + ids.length + '）';
    } catch (error) {
      toast('打开图片失败：' + String(error.message || error));
    } finally {
      opening = false;
    }
  }
  window.LinguaImages = { check };
})();
