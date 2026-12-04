const path = require('node:path');
const fs = require('node:fs/promises');
const os = require('node:os');
const { execFileSync } = require('node:child_process');

async function build() {
  const { packager } = await import('@electron/packager');
  const root = path.resolve(__dirname, '..');
  const [platform = process.platform, arch = process.arch] = process.argv.slice(2);
  if (!['linux', 'win32', 'darwin'].includes(platform) || !['arm64', 'x64'].includes(arch)) {
    throw new Error('Use darwin, win32 or linux followed by arm64 or x64.');
  }
  const icon = path.join(__dirname, 'icons', 'recorder');
  const temp = await fs.mkdtemp(path.join(os.tmpdir(), 'aih-recorder-build-'));
  let output;
  try {
    const extraResource = platform === 'darwin' ? [require('./mac-shortcut.cjs').buildProbe(arch, path.join(temp,'shortcut-probe'))] : [];
    [output] = await packager({
      extraResource,
      tmpdir: temp,
      dir: root, out: path.join(root, 'out'), platform, arch, overwrite: true,
      asar: true, name: 'AIH Recorder', executableName: platform === 'linux' ? 'aih-recorder' : 'AIH Recorder',
      appBundleId: 'com.aihome.recorder', appCategoryType: 'public.app-category.video',
      icon: platform === 'linux' ? undefined : icon,
      electronZipDir: process.env.ELECTRON_ZIP_DIR,
      usageDescription: { Microphone: '在开启麦克风时录制解说。', ScreenCapture: '录制你选择的屏幕或窗口。' },
      win32metadata: { CompanyName: 'AI Home', FileDescription: 'AIH Recorder', ProductName: 'AIH Recorder' },
      ignore: [/^\/tools(?:\/|$)/, /^\/out(?:\/|$)/, /^\/\.gitignore$/, /^\/package-lock\.json$/, /^\/README\.md$/]
    });
  } finally {
    await fs.rm(temp, { recursive: true, force: true });
  }
  if (platform === 'darwin' && process.platform === 'darwin') {
    const bundle = path.join(output, 'AIH Recorder.app');
    execFileSync('codesign', ['--force', '--deep', '--sign', '-', bundle]);
    execFileSync('codesign', ['--verify', '--deep', '--strict', bundle]);
  }
  if (platform === 'linux') await fs.copyFile(path.join(root, 'app', 'icon.png'), path.join(output, 'aih-recorder.png'));
  console.log(output);
}
build().catch(error => { console.error(error); process.exitCode = 1; });
