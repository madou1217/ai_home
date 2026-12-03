using System;
using System.Diagnostics;
using System.Linq;
using System.Net.Http;
using System.Reflection;
using System.Runtime.InteropServices;
using System.Text.Json;
using System.Threading.Tasks;
using System.Windows;

namespace AihLumenClipboard;

internal static class DesktopRelease
{
    private static readonly HttpClient Client = new() { Timeout = TimeSpan.FromSeconds(15) };
    private static readonly Assembly Binary = typeof(DesktopRelease).Assembly;
    internal static string VersionText => Binary.GetName().Version?.ToString(3) ?? "未知";
    private static bool Standalone => Binary.GetName().Name == "aih-lumen";
    private static string Channel => Standalone ? "lumen-windows" : "desktop-windows";
    private static Task<Version?>? pending;
    private static DateTime nextCheck;
    private static Version? announced;

    private static async Task<Version?> Latest()
    {
        var prefix = Channel + "-v";
        var product = Standalone ? "Lumen" : "AIH-Desktop";
        var arch = RuntimeInformation.ProcessArchitecture.ToString().ToLowerInvariant();
        Version? best = null;
        for (int page = 1; ; page++)
        {
            using var request = new HttpRequestMessage(HttpMethod.Get,
                $"https://api.github.com/repos/madou1217/ai_home/releases?per_page=100&page={page}");
            request.Headers.UserAgent.ParseAdd("AIH-Desktop/" + VersionText);
            using var response = await Client.SendAsync(request);
            response.EnsureSuccessStatusCode();
            using var list = JsonDocument.Parse(await response.Content.ReadAsStreamAsync());
            foreach (var row in list.RootElement.EnumerateArray())
            {
                var tag = row.GetProperty("tag_name").GetString();
                if (row.GetProperty("draft").GetBoolean() || row.GetProperty("prerelease").GetBoolean() ||
                    tag == null || !tag.StartsWith(prefix, StringComparison.Ordinal)) continue;
                var value = tag.Substring(prefix.Length);
                if (!Version.TryParse(value, out var v) || v.Build < 0 || v.Revision != -1 ||
                    v.ToString() != value || best != null && v <= best) continue;
                var file = $"{product}-{v}-windows-{arch}.exe";
                if (row.GetProperty("assets").EnumerateArray().Any(a => a.GetProperty("name").GetString() == file &&
                    a.GetProperty("state").GetString() == "uploaded" && a.GetProperty("size").GetInt64() > 0)) best = v;
            }
            if (list.RootElement.GetArrayLength() < 100) return best;
        }
    }

    internal static async Task Check(string name, bool automatic = false)
    {
        if (automatic && (DateTime.UtcNow < nextCheck || pending != null)) return;
        nextCheck = DateTime.UtcNow.AddHours(6);
        try
        {
            var latest = await (pending ??= Latest());
            bool newer = latest != null && latest > Version.Parse(VersionText);
            if (automatic && (!newer || latest == announced)) return;
            string state = newer ? $"可更新至 {latest}。前往 GitHub 下载安装包？" :
                latest == null ? "GitHub 暂无适用于此系统的正式安装包。" : "已是最新可用版本。";
            if (newer) announced = latest;
            var choice = MessageBox.Show($"当前版本 {VersionText}\n{state}", name,
                newer ? MessageBoxButton.YesNo : MessageBoxButton.OK, MessageBoxImage.Information);
            if (newer && choice == MessageBoxResult.Yes)
                Process.Start(new ProcessStartInfo($"https://github.com/madou1217/ai_home/releases/tag/{Channel}-v{latest}") { UseShellExecute = true });
        }
        catch (Exception)
        {
            if (!automatic) MessageBox.Show("无法读取 GitHub 发行信息或打开浏览器，请稍后重试。", name);
        }
        finally { pending = null; }
    }

    internal static void About(string name)
    {
        if (MessageBox.Show($"版本 {VersionText}\n检查 GitHub 上的新版本？", "关于 " + name,
            MessageBoxButton.YesNo, MessageBoxImage.Information) == MessageBoxResult.Yes) _ = Check(name);
    }
}
