using System;
using System.Collections.Generic;
using System.Windows;
using System.Windows.Threading;
using AihLumenClipboard.V15;

namespace AihLumenClipboard;

/// <summary>
/// Standalone Windows native WPF entry point for Paste Lumen V15 (<c>aih-lumen.exe</c>,
/// or <c>aih-translation.exe --lumen | --clipboard | --orbit | --preview</c>).
/// Hosts the V15 multi-screen non-activating Orbit Edge Rail (<see cref="V15WinOrbitController"/>)
/// with global <c>Alt+V</c> hotkey (<see cref="V15WinHotKeyManager"/>), the V15 App Management Window
/// (<see cref="V15WinLibraryWindow"/>), and the V15 Quick Look Peek Modal (<see cref="V15WinQuickLookWindow"/>)
/// on one shared reactive <see cref="LumenClipboardStore"/>.
/// </summary>
public static class LumenStandaloneEntry
{
    public const string DefaultOrbitShortcut = "Alt+V";

    [STAThread]
    public static void Main(string[] args)
    {
        RunStandalone(args ?? Array.Empty<string>());
    }

    public static void RunStandalone(string[] args)
    {
        var openOrbitFirst = false;
        var toggleOrbit = false;
        var keepAlive = false;
        var orbitShortcut = V15WinLibraryPrefs.OrbitHotkey;
        if (string.IsNullOrWhiteSpace(orbitShortcut)) orbitShortcut = DefaultOrbitShortcut;
        var previewPaths = new List<string>();
        var collectPreview = false;

        for (var i = 0; i < args.Length; i++)
        {
            var arg = (args[i] ?? string.Empty).Trim();
            if (string.IsNullOrEmpty(arg)) continue;

            if (arg.Equals("--orbit", StringComparison.OrdinalIgnoreCase) || arg.Equals("--toggle-orbit", StringComparison.OrdinalIgnoreCase))
            {
                openOrbitFirst = true;
                toggleOrbit = arg.Equals("--toggle-orbit", StringComparison.OrdinalIgnoreCase);
                collectPreview = false;
                continue;
            }
            if (arg.Equals("--keep-alive", StringComparison.OrdinalIgnoreCase))
            {
                keepAlive = true;
                collectPreview = false;
                continue;
            }
            if (arg.Equals("--hotkey", StringComparison.OrdinalIgnoreCase) && i + 1 < args.Length)
            {
                var custom = (args[++i] ?? string.Empty).Trim();
                if (!string.IsNullOrEmpty(custom)) orbitShortcut = custom;
                collectPreview = false;
                continue;
            }
            if (arg.Equals("--lumen", StringComparison.OrdinalIgnoreCase)
                || arg.Equals("--clipboard", StringComparison.OrdinalIgnoreCase))
            {
                collectPreview = false;
                continue;
            }
            if (arg.Equals("--preview", StringComparison.OrdinalIgnoreCase))
            {
                collectPreview = true;
                continue;
            }
            if (collectPreview && !arg.StartsWith("--", StringComparison.Ordinal))
            {
                try { previewPaths.Add(System.IO.Path.GetFullPath(arg)); }
                catch (Exception ex) when (ex is ArgumentException or NotSupportedException or System.IO.PathTooLongException) { }
            }
        }

        var request = previewPaths.Count > 0 ? new LumenOpenRequest("preview", Files: previewPaths.ToArray())
            : new LumenOpenRequest(toggleOrbit ? "toggle" : openOrbitFirst ? "orbit" : "workspace");
        var result = LumenInstance.Resolve(request);
        if (result != LumenInstance.Result.Local)
        {
            if (result == LumenInstance.Result.Unavailable) Environment.ExitCode = 1;
            return;
        }

        LumenWpfHost.EnsureInitialized(winFormsHosted: false);
        var app = Application.Current!;
        // Keep the WPF Application alive under explicit shutdown so closing/hiding the last
        // visible window or rebuilding multi-screen Orbit viewports never kills V15WinOrbitController.
        app.ShutdownMode = ShutdownMode.OnExplicitShutdown;

        var config = LumenLocalConfigLoader.Resolve();
        if (config.IsValid)
        {
            LumenClipboardStore.Shared.Configure(config.Origin, config.ManagementKey);
        }

        var workspace = new V15WinLibraryWindow();
        var orbit = new V15WinOrbitController();
        LumenInstance.Bind(workspace, orbit);
        var preview = V15WinQuickLookWindow.Shared;
        var hotKeyManager = new V15WinHotKeyManager();

        workspace.Configure(config.Origin, config.ManagementKey, enabled: true);
        orbit.Configure(config.Origin, config.ManagementKey, enabled: true, position: "bottom");

        var isOneShotPreview = previewPaths.Count > 0 && !openOrbitFirst && !keepAlive;
        var hotKeyRegistered = false;
        if (!isOneShotPreview)
        {
            LumenScreenshot.Configure(true);
            hotKeyRegistered = hotKeyManager.Register(orbitShortcut, () => orbit.Toggle());
            if (!hotKeyRegistered)
            {
                var error = GlobalChord.Error(orbitShortcut, hotKeyManager.RegistrationError);
                workspace.Loaded += (_, _) => workspace.ReportShortcutFailure(error);
            }
        }

        // Stay resident whenever Orbit is the requested surface, --keep-alive is passed,
        // or the global Alt+V hotkey is registered, so closing/hiding any window never kills the controller.
        var keepControllerResident = openOrbitFirst || keepAlive || hotKeyRegistered || (!isOneShotPreview && LumenScreenshot.Error is null);

        workspace.OpenOrbitRequested += () => orbit.Toggle();
        orbit.OpenWorkspaceRequested += () => workspace.ShowWorkspace();
        orbit.OpenWorkspaceWithSelectionRequested += itemId => workspace.ShowWorkspace(itemId);
        workspace.OrbitHotkeyChanged += nextHotkey =>
        {
            var effective = string.IsNullOrWhiteSpace(nextHotkey) ? DefaultOrbitShortcut : nextHotkey.Trim();
            if (!hotKeyManager.Register(effective, () => orbit.Toggle()))
                return GlobalChord.Error(effective, hotKeyManager.RegistrationError);
            hotKeyRegistered = true;
            keepControllerResident = true;
            return null;
        };
        workspace.QuickOrbitPositionChanged += nextPos =>
        {
            var latest = LumenLocalConfigLoader.Resolve(config.Origin, config.ManagementKey);
            orbit.Configure(latest.Origin, latest.ManagementKey, enabled: true, position: nextPos);
        };

        var shuttingDown = false;
        var launched = false;

        void ShutdownAll()
        {
            if (shuttingDown) return;
            shuttingDown = true;
            try { hotKeyManager.Dispose(); } catch { }
            try { preview.Shutdown(); } catch { }
            try { orbit.Shutdown(); } catch { }
            try { workspace.Shutdown(); } catch { }
            try { LumenPreviewCache.Shared.ClearAll(); } catch { }
            try { LumenClipboardStore.Shared.Dispose(); } catch { }
            if (!app.Dispatcher.HasShutdownStarted)
            {
                app.Shutdown();
            }
        }

        void ScheduleExitCheck()
        {
            if (!launched || shuttingDown || keepControllerResident) return;
            _ = app.Dispatcher.BeginInvoke(DispatcherPriority.Background, new Action(() =>
            {
                if (shuttingDown || keepControllerResident) return;
                if (!workspace.IsVisible && !orbit.HasVisibleViewport && !preview.IsPreviewVisible)
                {
                    ShutdownAll();
                }
            }));
        }

        workspace.IsVisibleChanged += (_, _) =>
        {
            if (!workspace.IsVisible) ScheduleExitCheck();
        };
        orbit.VisibilityChanged += visible =>
        {
            if (!visible) ScheduleExitCheck();
        };
        preview.IsVisibleChanged += (_, _) =>
        {
            if (!preview.IsVisible) ScheduleExitCheck();
        };

        app.Exit += (_, _) =>
        {
            if (!shuttingDown)
            {
                shuttingDown = true;
                try { hotKeyManager.Dispose(); } catch { }
                try { preview.Shutdown(); } catch { }
                try { orbit.Shutdown(); } catch { }
                try { workspace.Shutdown(); } catch { }
                try { LumenPreviewCache.Shared.ClearAll(); } catch { }
                try { LumenClipboardStore.Shared.Dispose(); } catch { }
            }
        };

        app.Dispatcher.BeginInvoke(DispatcherPriority.Normal, new Action(() =>
        {
            launched = true;
            if (previewPaths.Count > 0)
            {
                preview.PresentLocalFiles(previewPaths);
                if (!preview.IsPreviewVisible)
                {
                    if (openOrbitFirst) orbit.ShowOrbit();
                    else workspace.ShowWorkspace();
                }
            }
            else if (openOrbitFirst)
            {
                // Always display V15 Orbit directly; when credentials are missing,
                // V15WinOrbitController.ShowOrbit() still presents a visible V15 rail with status guidance.
                orbit.ShowOrbit();
            }
            else
            {
                workspace.ShowWorkspace();
            }
        }));

        app.Run();
    }
}
