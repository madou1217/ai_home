// Chromium writes a streaming Segment with finite Info and no Duration. Reserve
// the float in the first chunk so closing a long recording only writes 8 bytes.
function reserveDuration(chunk) {
  const infoId = Buffer.from([0x15, 0x49, 0xa9, 0x66]);
  const bytes = Buffer.from(chunk.buffer, chunk.byteOffset, chunk.byteLength);
  const start = bytes.subarray(0, 256).indexOf(infoId);
  if (start < 0) return { bytes };
  const sizeAt = start + infoId.length;
  const sizeByte = bytes[sizeAt];
  const size = sizeByte & 0x7f;
  const end = sizeAt + 1 + size;
  // Only adjust the short, explicitly sized Info shape used by MediaRecorder.
  // Other valid headers remain intact.
  if (!(sizeByte & 0x80) || size + 11 >= 127 || end > bytes.length) return { bytes };
  const info = bytes.subarray(sizeAt + 1, end);
  const scale = Buffer.from([0x2a, 0xd7, 0xb1, 0x83, 0x0f, 0x42, 0x40]);
  if (!info.includes(scale) || info.includes(Buffer.from([0x44, 0x89]))) return { bytes };
  const duration = Buffer.alloc(11);
  duration.set([0x44, 0x89, 0x88]);
  const result = Buffer.concat([bytes.subarray(0, end), duration, bytes.subarray(end)]);
  result[sizeAt] = 0x80 | (size + 11);
  return { bytes: result, offset: end + 3 };
}
module.exports = { reserveDuration };
