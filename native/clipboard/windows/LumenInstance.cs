using System.Buffers.Binary;
using System.IO;
using System.IO.Pipes;
using System.Security.Principal;
using System.Text.Json;
using System.Windows.Threading;
using AihLumenClipboard.V15;

namespace AihLumenClipboard;

internal sealed record LumenOpenRequest(string Kind, string? Selection = null, string[]? Files = null)
{
    internal bool Valid => Kind switch
    {
        "workspace" => Selection?.Length is not > 1024 && Files is null,
        "orbit" or "toggle" or "prepare" => Selection is null && Files is null,
        "preview" => Files is { Length: > 0 and <= 256 } && Files.All(Path.IsPathFullyQualified),
        _ => false
    };
}

// Both installed executables host the same Lumen windows. Hold the kernel lock
// from before standalone WPF initialization until exit, including when hidden.
internal static class LumenInstance
{
    internal enum Result { Local, Forwarded, Unavailable }
    private const int MaxFrame = 128 * 1024;
    private static readonly string Name = "AIH-Lumen-v1-" + WindowsIdentity.GetCurrent().User!.Value;
    private static Mutex? owner;
    private static Action<LumenOpenRequest>? dispatch;
    internal static bool IsOpeningExplicitly { get; private set; }

    internal static void Bind(V15WinLibraryWindow workspace, V15WinOrbitController orbit)
    {
        dispatch = request =>
        {
            switch (request.Kind)
            {
                case "workspace": workspace.ShowWorkspace(request.Selection); break;
                case "orbit": orbit.ShowOrbit(); break;
                case "toggle": orbit.Toggle(); break;
                case "preview": V15WinQuickLookWindow.Shared.PresentLocalFiles(request.Files!); break;
            }
        };
    }

    // Called on the owning application's STA thread.
    internal static Result Resolve(LumenOpenRequest request)
    {
        if (owner is not null) return Result.Local;
        if (!request.Valid) return Result.Unavailable;
        try
        {
            var mutex = new Mutex(false, @"Global\" + Name);
            bool acquired;
            try { acquired = mutex.WaitOne(0); }
            catch (AbandonedMutexException) { acquired = true; }
            if (acquired)
            {
                owner = mutex;
                var ui = Dispatcher.CurrentDispatcher;
                _ = Task.Run(() => Listen(ui));
                return Result.Local;
            }
            mutex.Dispose();
            return Forward(request).GetAwaiter().GetResult() ? Result.Forwarded : Result.Unavailable;
        }
        catch (Exception) { return Result.Unavailable; }
    }

    private static async Task<bool> Forward(LumenOpenRequest request)
    {
        var data = JsonSerializer.SerializeToUtf8Bytes(request);
        if (data.Length > MaxFrame) return false;
        using var timeout = new CancellationTokenSource(TimeSpan.FromSeconds(6));
        var ct = timeout.Token;
        using var pipe = new NamedPipeClientStream(".", Name, PipeDirection.InOut,
            PipeOptions.Asynchronous | PipeOptions.CurrentUserOnly);
        await pipe.ConnectAsync(ct).ConfigureAwait(false);
        byte[] header = new byte[4];
        BinaryPrimitives.WriteInt32LittleEndian(header, data.Length);
        await pipe.WriteAsync(header, ct).ConfigureAwait(false);
        await pipe.WriteAsync(data, ct).ConfigureAwait(false);
        byte[] response = new byte[1];
        await pipe.ReadExactlyAsync(response, ct).ConfigureAwait(false);
        return response[0] == 1;
    }

    private static async Task Listen(Dispatcher ui)
    {
        while (!ui.HasShutdownStarted)
        {
            try
            {
                using var pipe = new NamedPipeServerStream(Name, PipeDirection.InOut, 1,
                    PipeTransmissionMode.Byte, PipeOptions.Asynchronous | PipeOptions.CurrentUserOnly);
                await pipe.WaitForConnectionAsync().ConfigureAwait(false);
                using var timeout = new CancellationTokenSource(TimeSpan.FromSeconds(6));
                var ct = timeout.Token;
                byte[] header = new byte[4];
                await pipe.ReadExactlyAsync(header, ct).ConfigureAwait(false);
                int size = BinaryPrimitives.ReadInt32LittleEndian(header);
                if (size is <= 0 or > MaxFrame) continue;
                byte[] data = new byte[size];
                await pipe.ReadExactlyAsync(data, ct).ConfigureAwait(false);
                var request = JsonSerializer.Deserialize<LumenOpenRequest>(data);
                if (request?.Valid != true) continue;
                bool accepted = await ui.InvokeAsync(() =>
                {
                    if (dispatch is null) return false;
                    IsOpeningExplicitly = true;
                    try { dispatch(request); }
                    finally { IsOpeningExplicitly = false; }
                    return true;
                }, DispatcherPriority.Normal, ct).Task.ConfigureAwait(false);
                await pipe.WriteAsync(new byte[] { accepted ? (byte)1 : (byte)0 }, ct).ConfigureAwait(false);
            }
            catch (Exception) { await Task.Delay(25).ConfigureAwait(false); }
        }
    }
}
