const fs = require('node:fs/promises');
const path = require('node:path');
const { reserveDuration } = require('./webm-duration.cjs');
const { randomUUID } = require('node:crypto');

const ownFile = /^AIH-[\dT.-]+Z-[a-f0-9]{8}\.(png|(?:partial\.)?(?:audio\.)?webm)$/;

class Recordings {
  constructor(folder) {
    this.folder = folder;
    this.active = null;
  }

  async create(suffix) {
    const stamp = new Date().toISOString().replace(/:/g, '-');
    const name = 'AIH-' + stamp + '-' + randomUUID().slice(0, 8) + suffix;
    await fs.mkdir(this.folder, { recursive: true });
    const file = path.join(this.folder, name);
    return { file, handle: await fs.open(file, 'wx', 0o600) };
  }

  async begin(kind = 'screen') {
    if (!['screen', 'audio'].includes(kind)) throw new Error('录制类型无效');
    if (this.active) throw new Error('已有录制进行中');
    const session = { queue: Promise.resolve(), error: null, first: true };
    this.active = session;
    try {
      Object.assign(session, await this.create(kind === 'audio' ? '.partial.audio.webm' : '.partial.webm'));
    } catch (error) {
      this.active = null;
      throw error;
    }
  }

  append(bytes) {
    const session = this.active;
    if (!session?.handle || session.finishing) throw new Error('录制已经结束');
    if (!(bytes instanceof Uint8Array) || !bytes.length || bytes.length > 16 * 1024 * 1024) {
      throw new Error('视频数据块无效');
    }
    const task = session.queue.then(() => {
      if (session.error) throw session.error;
      if (session.first) {
        session.first = false;
        const header = reserveDuration(bytes);
        session.offset = header.offset;
        return session.handle.writeFile(header.bytes);
      }
      return session.handle.writeFile(bytes);
    });
    session.queue = task.catch(error => { session.error = error; });
    return task;
  }

  async finish(complete, duration) {
    const session = this.active;
    if (!session?.handle || session.finishing) return;
    session.finishing = true;
    try {
      await session.queue;
      const { size } = await session.handle.stat();
      if (complete && !session.error && session.offset && Number.isFinite(duration) && duration > 0) {
        const value = Buffer.alloc(8);
        value.writeDoubleBE(duration);
        await session.handle.write(value, 0, value.length, session.offset);
      }
      await session.handle.close();
      if (!size) await fs.unlink(session.file);
      if (session.error) throw session.error;
      if (complete && !size) throw new Error('没有收到视频帧');
      if (complete && size) await fs.rename(session.file, session.file.replace('.partial.', '.'));
    } finally {
      await session.handle.close().catch(() => {});
      this.active = null;
    }
  }

  async snapshot(bytes) {
    if (!(bytes instanceof Uint8Array) || bytes.length > 150 * 1024 * 1024 ||
        !Buffer.from(bytes.subarray(0, 8)).equals(Buffer.from('89504e470d0a1a0a', 'hex'))) {
      throw new Error('图片数据无效');
    }
    const { file, handle } = await this.create('.png.part');
    try {
      await handle.writeFile(bytes);
      await handle.close();
      await fs.rename(file, file.slice(0, -5));
    } catch (error) {
      await handle.close().catch(() => {});
      await fs.unlink(file).catch(() => {});
      throw error;
    }
  }

  async list() {
    let entries;
    try { entries = await fs.readdir(this.folder, { withFileTypes: true }); }
    catch (error) { if (error.code === 'ENOENT') return []; throw error; }
    return entries.filter(entry => entry.isFile() && ownFile.test(entry.name) &&
      path.join(this.folder, entry.name) !== this.active?.file)
      .map(entry => entry.name).sort().reverse().slice(0, 30);
  }

  async resolve(name) {
    if (!ownFile.test(name)) throw new Error('文件名无效');
    const file = path.join(this.folder, name);
    if (!(await fs.lstat(file)).isFile()) throw new Error('文件已移动');
    return file;
  }
}

module.exports = { Recordings };
