using System.Diagnostics;
using System.IO;
using System.IO.Pipes;
using System.Reflection;
using System.Security.Cryptography;
using System.Security.Principal;
using System.Text;
using System.Text.Json;
using Microsoft.Web.WebView2.Core;

namespace AihTranslation;

// A per-user, per-session kernel mutex owns the entire integrated desktop helper.
// The pipe is cooperative and current-user-only. No process is killed by PID.
internal sealed class DesktopHelperLease : IDisposable
{
    internal sealed record State(bool Accepted, bool Visible, string Query);
    private const ulong RankLimit = 1000000000000000000UL;
    private readonly Mutex owner;
    private readonly Mutex systemOwner;
    private readonly string pipeName;
    private readonly string activationPipe;
    private readonly string versionKey;
    private readonly CancellationTokenSource stop = new();
    public State? Restored { get; }

    private DesktopHelperLease(Mutex owner, Mutex systemOwner, string pipeName, string activationPipe, string versionKey, State? restored)
    {
        this.owner = owner;
        this.systemOwner = systemOwner;
        this.pipeName = pipeName;
        this.activationPipe = activationPipe;
        this.versionKey = versionKey;
        Restored = restored;
    }

    private static bool Wait(Mutex mutex, int milliseconds)
    {
        try { return mutex.WaitOne(milliseconds); }
        catch (AbandonedMutexException) { return true; }
    }

    private static ulong ReadRank(string[] args)
    {
        int i = Array.IndexOf(args, "--launcher-release-rank");
        if (i >= 0)
            return i + 1 < args.Length && ulong.TryParse(args[i + 1], out ulong supplied) && supplied < RankLimit
                ? supplied : 0;
        var dir = Path.GetDirectoryName(Environment.ProcessPath);
        for (int depth = 0; dir is not null && depth < 6; depth++, dir = Path.GetDirectoryName(dir))
        {
            foreach (string name in new[] { "BUILD_INFO.json", "package.json" })
            {
                try
                {
                    using var doc = JsonDocument.Parse(File.ReadAllText(Path.Combine(dir, name)));
                    if (doc.RootElement.GetProperty("name").GetString() is not ("ai-home" or "proxy.meadeo.com")) continue;
                    string[] parts = (doc.RootElement.GetProperty("version").GetString() ?? "").Split('.');
                    if (parts.Length != 3) return 0;
                    ulong n = 0;
                    foreach (string part in parts)
                    {
                        if (part.Length is < 1 or > 6 || (part.Length > 1 && part[0] == '0') ||
                            part.Any(c => c < '0' || c > '9') || !ulong.TryParse(part, out ulong x)) return 0;
                        n = n * 1000000 + x;
                    }
                    return n;
                }
                catch (IOException) { }
                catch (JsonException) { }
                catch (KeyNotFoundException) { }
                catch (InvalidOperationException) { }
            }
        }
        return 0;
    }

    private static string LegacyKey(ulong rank) =>
        rank > 0 && rank < RankLimit ? rank.ToString("D18", System.Globalization.CultureInfo.InvariantCulture) + "1" + new string('0', 20) : "";

    private static bool ValidKey(string key) =>
        key.Length is >= 39 and <= 230 && key.All(c => c is >= '0' and <= '9' or >= 'a' and <= 'f' or '!');

    private static string ReadKey(string[] args, ulong rank)
    {
        int i = Array.IndexOf(args, "--launcher-release-key");
        if (i >= 0) return i + 1 < args.Length && ValidKey(args[i + 1]) ? args[i + 1] : "";
        return LegacyKey(rank);
    }

    private static bool CanUpgrade()
    {
        try
        {
            foreach (string name in new[] { "index.html", "fonts/Inter.ttf", "fonts/NotoSansSC.ttf",
                         "fonts/Inter-OFL.txt", "fonts/NotoSansSC-OFL.txt" })
            {
                using var stream = Assembly.GetExecutingAssembly().GetManifestResourceStream("AIH.Porcelain." + name);
                if (stream is null || stream.Length == 0) return false;
            }
            return !string.IsNullOrWhiteSpace(CoreWebView2Environment.GetAvailableBrowserVersionString());
        }
        catch { return false; }
    }

    private static string UserPrefix()
    {
        string sid = WindowsIdentity.GetCurrent().User?.Value ?? throw new InvalidOperationException("User SID unavailable");
        string suffix = Convert.ToHexString(SHA256.HashData(Encoding.UTF8.GetBytes(sid)))[..24];
        return "AIH-DesktopHelper-v2-" + suffix;
    }

    internal static DesktopHelperLease? Acquire(string[] args)
    {
        string prefix = UserPrefix();
        string pipe = prefix + "-" + Process.GetCurrentProcess().SessionId;
        ulong rank = ReadRank(args);
        string versionKey = ReadKey(args, rank);
        using var gate = new Mutex(false, @"Local\" + prefix + "-gate");
        if (!Wait(gate, 2500)) return null;
        var owner = new Mutex(false, @"Local\" + prefix);
        bool held = false, transferred = false;
        try
        {
            held = Wait(owner, 0);
            State? restored = null;
            if (!held)
            {
                if (versionKey.Length == 0 || !CanUpgrade()) return null;
                restored = RequestAsync(pipe, "key:" + versionKey).GetAwaiter().GetResult();
                if (restored is not { Accepted: true }) return null;
                held = Wait(owner, 3500);
                if (!held) return null;
            }
            // A pre-protocol helper may own the original launcher mutex. Do
            // not evict it, and do not create another integrated helper.
            if (Mutex.TryOpenExisting(@"Local\AIH-Launcher-Singleton-v1", out var legacy))
            {
                legacy.Dispose();
                return null;
            }
            // Retain the session lock and pipe for upgrades from existing releases.
            // The second lock also excludes a second login session for this SID.
            var systemOwner = new Mutex(false, @"Global\" + prefix);
            if (!Wait(systemOwner, 0))
            {
                systemOwner.Dispose();
                return null;
            }
            var lease = new DesktopHelperLease(owner, systemOwner, pipe, prefix + "-activate", versionKey, restored);
            transferred = true;
            return lease;
        }
        catch (Exception) { return null; }
        finally
        {
            if (!transferred)
            {
                if (held) owner.ReleaseMutex();
                owner.Dispose();
            }
            gate.ReleaseMutex();
        }
    }

    private static async Task<string> ReadFrame(Stream stream, CancellationToken ct)
    {
        using var output = new MemoryStream();
        byte[] one = new byte[1];
        while (output.Length < 8192)
        {
            if (await stream.ReadAsync(one.AsMemory(), ct).ConfigureAwait(false) == 0) throw new EndOfStreamException();
            if (one[0] == 10) return Encoding.UTF8.GetString(output.ToArray());
            output.WriteByte(one[0]);
        }
        throw new InvalidDataException("Oversized handoff frame");
    }

    private static async Task WriteFrame(Stream stream, string frame, CancellationToken ct)
    {
        await stream.WriteAsync(Encoding.UTF8.GetBytes(frame + "\n").AsMemory(), ct).ConfigureAwait(false);
        await stream.FlushAsync(ct).ConfigureAwait(false);
    }

    private static async Task<State?> RequestAsync(string name, string version)
    {
        using var timeout = new CancellationTokenSource(TimeSpan.FromSeconds(3));
        var ct = timeout.Token;
        using var pipe = new NamedPipeClientStream(".", name, PipeDirection.InOut,
            PipeOptions.Asynchronous | PipeOptions.CurrentUserOnly);
        try
        {
            await pipe.ConnectAsync(ct).ConfigureAwait(false);
            await WriteFrame(pipe, version, ct).ConfigureAwait(false);
            var response = JsonSerializer.Deserialize<State>(await ReadFrame(pipe, ct).ConfigureAwait(false));
            if (response is not { Accepted: true } || response.Query is null || response.Query.Length > 512) return null;
            await WriteFrame(pipe, "commit", ct).ConfigureAwait(false);
            return await ReadFrame(pipe, ct).ConfigureAwait(false) == "committed" ? response : null;
        }
        catch { return null; }
    }

    internal static async Task<bool> ActivateTranslation()
    {
        using var timeout = new CancellationTokenSource(TimeSpan.FromSeconds(4));
        var ct = timeout.Token;
        using var pipe = new NamedPipeClientStream(".", UserPrefix() + "-activate", PipeDirection.InOut,
            PipeOptions.Asynchronous | PipeOptions.CurrentUserOnly);
        try
        {
            await pipe.ConnectAsync(ct).ConfigureAwait(false);
            await WriteFrame(pipe, "show-translation", ct).ConfigureAwait(false);
            return await ReadFrame(pipe, ct).ConfigureAwait(false) == "shown";
        }
        catch { return false; }
    }

    private async Task MonitorActivation(Func<Task> activate)
    {
        while (!stop.IsCancellationRequested)
        {
            try
            {
                using var pipe = new NamedPipeServerStream(activationPipe, PipeDirection.InOut, 1,
                    PipeTransmissionMode.Byte, PipeOptions.Asynchronous | PipeOptions.CurrentUserOnly);
                await pipe.WaitForConnectionAsync(stop.Token).ConfigureAwait(false);
                using var timeout = CancellationTokenSource.CreateLinkedTokenSource(stop.Token);
                timeout.CancelAfter(TimeSpan.FromSeconds(4));
                var ct = timeout.Token;
                if (await ReadFrame(pipe, ct).ConfigureAwait(false) != "show-translation") continue;
                await activate().WaitAsync(ct).ConfigureAwait(false);
                await WriteFrame(pipe, "shown", ct).ConfigureAwait(false);
            }
            catch (OperationCanceledException) when (stop.IsCancellationRequested) { return; }
            catch { if (!stop.IsCancellationRequested) await Task.Delay(50).ConfigureAwait(false); }
        }
    }

    internal void Monitor(Func<Task<State>> snapshot, Action retire, Func<Task> activate)
    {
        _ = Task.Run(() => MonitorActivation(activate));
        _ = Task.Run(async () =>
        {
            while (!stop.IsCancellationRequested)
            {
                try
                {
                    using var pipe = new NamedPipeServerStream(pipeName, PipeDirection.InOut, 1,
                        PipeTransmissionMode.Byte, PipeOptions.Asynchronous | PipeOptions.CurrentUserOnly);
                    await pipe.WaitForConnectionAsync(stop.Token).ConfigureAwait(false);
                    using var request = CancellationTokenSource.CreateLinkedTokenSource(stop.Token);
                    request.CancelAfter(TimeSpan.FromSeconds(3));
                    var ct = request.Token;
                    string raw = await ReadFrame(pipe, ct).ConfigureAwait(false);
                    string candidateKey = raw.StartsWith("key:", StringComparison.Ordinal) ? raw[4..] :
                        (ulong.TryParse(raw, out ulong candidate) ? LegacyKey(candidate) : "");
                    bool accepted = ValidKey(candidateKey) && ValidKey(versionKey) &&
                        string.CompareOrdinal(candidateKey, versionKey) > 0;
                    var state = accepted ? await snapshot().WaitAsync(ct).ConfigureAwait(false) : new State(false, false, "");
                    await WriteFrame(pipe, JsonSerializer.Serialize(state), ct).ConfigureAwait(false);
                    if (!state.Accepted || await ReadFrame(pipe, ct).ConfigureAwait(false) != "commit") continue;
                    await WriteFrame(pipe, "committed", ct).ConfigureAwait(false);
                    retire();
                    return;
                }
                catch (OperationCanceledException) when (stop.IsCancellationRequested) { return; }
                catch { if (!stop.IsCancellationRequested) await Task.Delay(50).ConfigureAwait(false); }
            }
        });
    }

    public void Dispose()
    {
        stop.Cancel();
        systemOwner.ReleaseMutex();
        systemOwner.Dispose();
        owner.ReleaseMutex();
        owner.Dispose();
        // The listener observes cancellation; no UI thread wait or deadlock.
    }
}
