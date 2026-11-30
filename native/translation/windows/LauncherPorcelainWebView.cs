using System.Drawing;
using System.Drawing.Imaging;
using System.IO;
using System.Reflection;
using System.Runtime.InteropServices;
using System.Collections.Concurrent;
using System.Security.Cryptography;
using System.Text.Json;
using System.Windows.Forms;
using Microsoft.Web.WebView2.Core;
using Microsoft.Web.WebView2.WinForms;

namespace AihTranslation;

/// Shared Porcelain document hosted by WebView2. The WebView never receives
/// credentials, executable paths supplied by JS, or unrestricted native actions.
internal sealed class LauncherPorcelainWebView : WebView2
{
    private const string Host = "launcher.aih.invalid";
    private const string Entry = "https://" + Host + "/index.html";
    private static readonly string[] Resources =
    {
        "index.html", "fonts/Inter.ttf", "fonts/NotoSansSC.ttf",
        "fonts/Inter-OFL.txt", "fonts/NotoSansSC-OFL.txt"
    };

    private System.Windows.Forms.Timer? readyTimer;
    public bool Ready { get; private set; }
    public event Action<JsonElement>? Message;
    public event Action<string>? Failed;

    public LauncherPorcelainWebView()
    {
        Dock = DockStyle.Fill;
        DefaultBackgroundColor = Color.Transparent;
    }

    public async Task InitializeAsync()
    {
        try
        {
            string root = ExtractResources();
            string dataDir = Path.Combine(Path.GetDirectoryName(root)!, "webview-profile");
            var environment = await CoreWebView2Environment.CreateAsync(userDataFolder: dataDir);
            if (IsDisposed) return;
            await EnsureCoreWebView2Async(environment);
            if (IsDisposed) return;
            ZoomFactor = 1;
            var core = CoreWebView2;
            core.Settings.AreDevToolsEnabled = false;
            core.Settings.AreDefaultContextMenusEnabled = false;
            core.Settings.AreBrowserAcceleratorKeysEnabled = false;
            core.Settings.IsZoomControlEnabled = false;
            core.Settings.IsStatusBarEnabled = false;
            core.Settings.IsWebMessageEnabled = true;
            core.SetVirtualHostNameToFolderMapping(Host, root, CoreWebView2HostResourceAccessKind.DenyCors);
            core.NavigationStarting += (_, e) =>
            {
                if (!string.Equals(e.Uri, Entry, StringComparison.Ordinal)) e.Cancel = true;
            };
            core.NewWindowRequested += (_, e) => e.Handled = true;
            core.DownloadStarting += (_, e) => e.Cancel = true;
            core.WebMessageReceived += (_, e) =>
            {
                if (!string.Equals(e.Source, Entry, StringComparison.Ordinal)) return;
                try
                {
                    using var doc = JsonDocument.Parse(e.WebMessageAsJson);
                    if (doc.RootElement.ValueKind != JsonValueKind.Object) return;
                    var msg = doc.RootElement.Clone();
                    if (msg.TryGetProperty("type", out var type) && type.GetString() == "ready")
                    {
                        Ready = true;
                        StopReadyTimer();
                    }
                    Message?.Invoke(msg);
                }
                catch (JsonException) { }
            };
            core.NavigationCompleted += (_, e) =>
            {
                if (!e.IsSuccess) Failed?.Invoke("Porcelain 本地页面加载失败");
            };
            core.ProcessFailed += (_, _) => Failed?.Invoke("Porcelain WebView2 进程退出");
            core.Navigate(Entry);
            // A delayed async continuation can post to a disposed WinForms
            // synchronization context during a cooperative version handoff.
            // Use a UI-owned timer that is canceled with the renderer.
            readyTimer = new System.Windows.Forms.Timer { Interval = 12000 };
            readyTimer.Tick += (_, _) =>
            {
                StopReadyTimer();
                if (!Ready && !IsDisposed) Failed?.Invoke("Porcelain 渲染器或字体加载超时");
            };
            if (!Ready) readyTimer.Start(); else StopReadyTimer();
        }
        catch (Exception ex)
        {
            if (!IsDisposed) Failed?.Invoke("Porcelain WebView2 初始化失败：" + ex.Message);
        }
    }

    private void StopReadyTimer()
    {
        readyTimer?.Stop();
        readyTimer?.Dispose();
        readyTimer = null;
    }

    protected override void Dispose(bool disposing)
    {
        if (disposing) StopReadyTimer();
        base.Dispose(disposing);
    }

    public void Send(object message)
    {
        if (!Ready || IsDisposed || CoreWebView2 is null) return;
        _ = CoreWebView2.ExecuteScriptAsync("window.aihLauncher.receive(" + JsonSerializer.Serialize(message) + ")");
    }

    public void SendCatalog(IReadOnlyList<LauncherApp> apps) => Send(new { type = "catalog", apps });

    public void SendIcon(LauncherApp app, Bitmap bitmap)
    {
        try
        {
            using var data = new MemoryStream();
            bitmap.Save(data, ImageFormat.Png);
            Send(new { type = "icon", id = app.Id, url = "data:image/png;base64," + Convert.ToBase64String(data.ToArray()) });
        }
        catch { /* The neutral icon remains visible on artwork decoding failure. */ }
    }

    private static string ExtractResources()
    {
        var assembly = Assembly.GetExecutingAssembly();
        var files = new Dictionary<string, byte[]>();
        using var sha = IncrementalHash.CreateHash(HashAlgorithmName.SHA256);
        foreach (string name in Resources)
        {
            using var input = assembly.GetManifestResourceStream("AIH.Porcelain." + name)
                ?? throw new InvalidOperationException("缺少 Porcelain 资源：" + name);
            using var output = new MemoryStream();
            input.CopyTo(output);
            byte[] bytes = output.ToArray();
            files[name] = bytes;
            sha.AppendData(bytes);
        }

        // Per-user, versioned resource folder. No global font registration, CDN,
        // or machine-wide install. Atomic writes prevent partial font loading.
        string hash = Convert.ToHexString(sha.GetHashAndReset()).ToLowerInvariant();
        string root = Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData),
            "AIH", "launcher-porcelain", hash);
        foreach (var (name, bytes) in files)
        {
            string dest = Path.Combine(root, name.Replace('/', Path.DirectorySeparatorChar));
            Directory.CreateDirectory(Path.GetDirectoryName(dest)!);
            if (File.Exists(dest) && SHA256.HashData(File.ReadAllBytes(dest)).SequenceEqual(SHA256.HashData(bytes))) continue;
            string tmp = dest + "." + Guid.NewGuid().ToString("N") + ".tmp";
            try
            {
                File.WriteAllBytes(tmp, bytes);
                File.Move(tmp, dest, overwrite: true);
            }
            finally
            {
                if (File.Exists(tmp)) File.Delete(tmp);
            }
        }
        return root;
    }
}

/// Resolve both filesystem and virtual AppsFolder items using the same Shell
/// image factory as Explorer. All calls run on a dedicated STA worker.
internal static class LauncherShellIcons
{
    private static readonly BlockingCollection<(string Path, TaskCompletionSource<Bitmap?> Result)> Queue = new(128);
    private static readonly Thread Worker = StartWorker();

    private static Thread StartWorker()
    {
        var thread = new Thread(() =>
        {
            foreach (var item in Queue.GetConsumingEnumerable())
            {
                Bitmap? image = null;
                try { image = Load(item.Path); } catch { }
                item.Result.TrySetResult(image);
            }
        }) { IsBackground = true, Name = "AIH Shell artwork" };
        thread.SetApartmentState(ApartmentState.STA);
        thread.Start();
        return thread;
    }

    internal static Task<Bitmap?> LoadAsync(string path)
    {
        var result = new TaskCompletionSource<Bitmap?>(TaskCreationOptions.RunContinuationsAsynchronously);
        if (!Queue.TryAdd((path, result))) result.TrySetResult(null);
        return result.Task;
    }

    private static Bitmap? Load(string path)
    {
        var bitmap = LoadShell(path);
        if (bitmap is not null) return bitmap;
        const string apps = @"shell:AppsFolder\";
        if (path.StartsWith(apps, StringComparison.OrdinalIgnoreCase))
            return LoadShell(@"::{4234d49b-0245-4df3-b780-3893943456e1}\" + path[apps.Length..]);
        if (File.Exists(path))
        {
            using var icon = Icon.ExtractAssociatedIcon(path);
            return icon?.ToBitmap();
        }
        return null;
    }

    private static Bitmap? LoadShell(string path)
    {
        var iid = typeof(IShellItemImageFactory).GUID;
        if (SHCreateItemFromParsingName(path, IntPtr.Zero, ref iid, out var factory) < 0 || factory is null) return null;
        try
        {
            const uint iconOnly = 0x4, biggerSizeOk = 0x1;
            if (factory.GetImage(new SIZE { Width = 112, Height = 112 }, iconOnly | biggerSizeOk, out var handle) < 0 || handle == IntPtr.Zero)
                return null;
            try
            {
                // Shell provides a 32-bit DIB with alpha for transparent app artwork.
                if (GetObjectW(handle, Marshal.SizeOf<BITMAP>(), out var info) != 0 &&
                    info.Bits != IntPtr.Zero && info.BitsPixel == 32 &&
                    info.Width > 0 && info.Width <= 1024 && info.Height > 0 && info.Height <= 1024 &&
                    info.WidthBytes >= info.Width * 4)
                {
                    var result = new Bitmap(info.Width, info.Height, PixelFormat.Format32bppPArgb);
                    var pixels = result.LockBits(new Rectangle(0, 0, result.Width, result.Height),
                        ImageLockMode.WriteOnly, PixelFormat.Format32bppPArgb);
                    try
                    {
                        byte[] row = new byte[info.Width * 4];
                        for (int y = 0; y < info.Height; y++)
                        {
                            Marshal.Copy(IntPtr.Add(info.Bits, (info.Height - y - 1) * info.WidthBytes), row, 0, row.Length);
                            Marshal.Copy(row, 0, IntPtr.Add(pixels.Scan0, y * pixels.Stride), row.Length);
                        }
                    }
                    finally { result.UnlockBits(pixels); }
                    // Some shell providers return a DIB with no alpha channel.
                    // Use GDI+ conversion rather than rendering an invisible icon.
                    bool hasAlpha = false;
                    for (int y = 0; y < result.Height && !hasAlpha; y++)
                        for (int x = 0; x < result.Width && !hasAlpha; x++) hasAlpha = result.GetPixel(x, y).A != 0;
                    if (hasAlpha) return result;
                    result.Dispose();
                }
                return Bitmap.FromHbitmap(handle);
            }
            finally { DeleteObject(handle); }
        }
        finally { Marshal.ReleaseComObject(factory); }
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct SIZE { public int Width, Height; }
    [StructLayout(LayoutKind.Sequential)]
    private struct BITMAP
    {
        public int Type, Width, Height, WidthBytes;
        public ushort Planes, BitsPixel;
        public IntPtr Bits;
    }
    [ComImport, Guid("bcc18b79-ba16-442f-80c4-8a59c30c463b"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
    private interface IShellItemImageFactory
    {
        [PreserveSig] int GetImage(SIZE size, uint flags, out IntPtr bitmap);
    }
    [DllImport("shell32.dll", CharSet = CharSet.Unicode, PreserveSig = true)]
    private static extern int SHCreateItemFromParsingName(string path, IntPtr bindContext, ref Guid iid,
        [MarshalAs(UnmanagedType.Interface)] out IShellItemImageFactory? factory);
    [DllImport("gdi32.dll", EntryPoint = "GetObjectW")]
    private static extern int GetObjectW(IntPtr handle, int bytes, out BITMAP bitmap);
    [DllImport("gdi32.dll")]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool DeleteObject(IntPtr handle);
}
