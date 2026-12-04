using System;
using System.ComponentModel;
using System.Runtime.InteropServices;
using System.Threading.Tasks;
using System.Windows;
using AihLumenClipboard.V15;

namespace AihLumenClipboard;

internal static class LumenScreenshot
{
    internal const string Shortcut = "Ctrl+Alt+S";
    private static readonly V15WinHotKeyManager Binding = new();
    internal static string? Error { get; private set; }

    internal static void Configure(bool enabled)
    {
        if (!enabled) { Binding.Unregister(); Error = null; return; }
        if (LumenInstance.Resolve(new LumenOpenRequest("prepare")) != LumenInstance.Result.Local) return;
        Error = Binding.Register(Shortcut, Capture) ? null : GlobalChord.Error(Shortcut, Binding.RegistrationError);
    }

    private static bool capturing;

    internal static async void Capture()
    {
        if (capturing) return;
        capturing = true;
        try
        {
            var selection = new ScreenshotSelection(ScreenshotDesktop.Read());
            selection.ShowDialog();
            if (selection.Result is not { } image) return;
            for (var attempt = 0; ; attempt++)
            {
                try { Clipboard.SetImage(image); break; }
                catch (COMException) when (attempt < 4) { await Task.Delay(60); }
            }
        }
        catch (Exception e) when (e is Win32Exception or InvalidOperationException or ExternalException or ArgumentException)
        {
            MessageBox.Show(e.Message, "区域截屏失败");
        }
        finally { capturing = false; }
    }
}
