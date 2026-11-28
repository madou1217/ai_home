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
/// with global <c>Alt+V</c> hotkey (<see cref="V15WinHotKeyManager"/>), the App Management Window,
/// and the Quick Look Preview Window on one shared reactive <see cref="LumenClipboardStore"/>.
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
        var keepAlive = false;
        var orbitShortcut = DefaultOrbitShortcut;
        var previewPaths = new List<string>();
        var collectPreview = false;

        for (var i = 0; i < args.Length; i++)
        {
            var arg = (args[i] ?? string.Empty).Trim();
            if (string.IsNullOrEmpty(arg)) continue;

            if (arg.Equals("--orbit", StringComparison.OrdinalIgnoreCase))
            {
                openOrbitFirst = true;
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
                previewPaths.Add(arg);
            }
        }

        LumenWpfHost.EnsureInitialized(winFormsHosted: false);
        var app = Application.Current!;
        app.ShutdownMode = ShutdownMode.OnExplicitShutdown;

        var config = LumenLocalConfigLoader.Resolve();
        if (config.IsValid)
        {
            LumenClipboardStore.Shared.Configure(config.Origin, config.ManagementKey);
        }

        var workspace = new ClipboardWorkspaceWindow();
        var orbit = new V15WinOrbitController();
        var preview = LumenPreviewWindow.Shared;
        var hotKeyManager = new V15WinHotKeyManager();

        workspace.Configure(config.Origin, config.ManagementKey, enabled: true);
        orbit.Configure(config.Origin, config.ManagementKey, enabled: true, position: "bottom");

        var hotKeyRegistered = hotKeyManager.Register(orbitShortcut, () =>
        {
            if (orbit.IsAvailable)
            {
                orbit.Toggle();
            }
        });
        orbit.GlobalAltVHotKeyActive = hotKeyRegistered
            && orbitShortcut.Equals(DefaultOrbitShortcut, StringComparison.OrdinalIgnoreCase);

        workspace.OpenOrbitRequested += () => orbit.Toggle();
        orbit.OpenWorkspaceRequested += () => workspace.ShowWorkspace();
        orbit.OpenWorkspaceWithSelectionRequested += _ => workspace.ShowWorkspace();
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
            if (!launched || shuttingDown || keepAlive) return;
            _ = app.Dispatcher.BeginInvoke(DispatcherPriority.Background, new Action(() =>
            {
                if (shuttingDown) return;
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

        app.Dispatcher.BeginInvoke(DispatcherPriority.Loaded, new Action(() =>
        {
            launched = true;
            if (previewPaths.Count > 0)
            {
                preview.PresentLocalFiles(previewPaths);
                if (!preview.IsPreviewVisible)
                {
                    workspace.ShowWorkspace();
                }
            }
            else if (openOrbitFirst)
            {
                if (orbit.IsAvailable)
                {
                    orbit.ShowOrbit();
                }
                else
                {
                    // Fall back to the App Management Window when server credentials are not configured yet.
                    workspace.ShowWorkspace();
                }
            }
            else
            {
                workspace.ShowWorkspace();
            }
        }));

        app.Run();
    }
}
