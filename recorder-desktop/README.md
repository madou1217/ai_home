# AIH Recorder

独立的桌面录屏工具。打开应用后选择屏幕或窗口，确认实时画面，再点击「开始录制」。麦克风默认关闭，可在录制前开启。录制中支持暂停和继续，点击「停止并保存」结束共享并保存 WebM。「相机」按钮保存当前画面的 PNG。

文件默认写入系统视频目录下的 `AIH Recorder`。点击「更改目录」可选择其他文件夹。点击「最近保存」里的文件可在应用内回放或查看截图，右侧文件夹按钮用于定位文件。意外中断时，已经写入磁盘的视频块保留在 `.partial.webm` 文件中。

## 开发与打包

使用 Node.js 22.12 或更高版本。

```sh
npm ci
npm start
npm run package -- darwin arm64
npm run package -- win32 x64
npm run package -- linux x64
```

输出位于 `out/`。macOS 应用在 Mac 上构建并进行本地签名。Windows 可解压完整目录后双击 `AIH Recorder.exe`。在 Debian 或 Ubuntu 上可将 Linux 目录制成带桌面入口的安装包：

```sh
tools/debian.sh 'out/AIH Recorder-linux-x64' AIH-Recorder-linux-amd64.deb
```

Windows 安装包使用 NSIS 构建，安装到当前用户的应用目录并添加开始菜单入口：

```sh
node tools/windows-installer.cjs 'out/AIH Recorder-win32-x64' AIH-Recorder-setup.exe
```
