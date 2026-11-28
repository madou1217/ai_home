using System;
using AihLumenClipboard.V15;

namespace AihLumenClipboard;

/// <summary>
/// Compatibility façade around the strict Paste Lumen V15 multi-screen Orbit controller
/// (<see cref="V15WinOrbitController"/>). Keeps the host API expected by
/// <c>aih-translation.exe</c> (<c>Program.cs</c>) while delegating 100% of Orbit rendering,
/// Optical Dots, particle physics, and multi-display rail coordination to V15.
/// </summary>
public sealed class QuickOrbitWindow : IDisposable
{
    private readonly V15WinOrbitController _controller = new();

    public event Action? OpenWorkspaceRequested
    {
        add => _controller.OpenWorkspaceRequested += value;
        remove => _controller.OpenWorkspaceRequested -= value;
    }

    public event Action<string?>? OpenWorkspaceWithSelectionRequested
    {
        add => _controller.OpenWorkspaceWithSelectionRequested += value;
        remove => _controller.OpenWorkspaceWithSelectionRequested -= value;
    }

    public event Action<bool>? VisibilityChanged
    {
        add => _controller.VisibilityChanged += value;
        remove => _controller.VisibilityChanged -= value;
    }

    public bool IsAvailable => _controller.IsAvailable;
    public bool IsOrbitVisible => _controller.IsOrbitVisible;
    public bool HasVisibleViewport => _controller.HasVisibleViewport;

    public bool GlobalAltVHotKeyActive
    {
        get => _controller.GlobalAltVHotKeyActive;
        set => _controller.GlobalAltVHotKeyActive = value;
    }

    public void Configure(string? origin, string? managementKey, bool enabled, string? position = "bottom")
        => _controller.Configure(origin, managementKey, enabled, position);

    public void Toggle() => _controller.Toggle();

    public void ShowOrbit() => _controller.ShowOrbit();

    public void HideOrbit(bool restoreFocus = true) => _controller.HideOrbit(restoreFocus);

    public void Shutdown() => _controller.Shutdown();

    public void Dispose() => _controller.Dispose();
}
