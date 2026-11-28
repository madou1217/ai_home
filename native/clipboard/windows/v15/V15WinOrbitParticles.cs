using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.Linq;
using System.Windows;
using System.Windows.Media;
using System.Windows.Media.Imaging;

namespace AihLumenClipboard.V15;

// MARK: - Cached Soft Cotton-Light Radial Glow Sprites (§18.4, paste-lumen-v15.html `v13Sprite`)

internal sealed class V15WinSoftSpriteCache
{
    public static V15WinSoftSpriteCache Shared { get; } = new();

    private readonly Dictionary<string, BitmapSource> _cache = new(StringComparer.Ordinal);
    private readonly Queue<string> _order = new();
    private const int Capacity = 64;

    private V15WinSoftSpriteCache() { }

    public BitmapSource GetSprite(Color color, bool glowEnabled)
    {
        var rq = (int)Math.Round(color.R / 255.0 * 31.0);
        var gq = (int)Math.Round(color.G / 255.0 * 31.0);
        var bq = (int)Math.Round(color.B / 255.0 * 31.0);
        var key = $"{rq}_{gq}_{bq}_{(glowEnabled ? 1 : 0)}";
        if (_cache.TryGetValue(key, out var existing))
        {
            return existing;
        }

        const int size = 32;
        var pixels = new byte[size * size * 4];
        var rf = rq / 31.0;
        var gf = gq / 31.0;
        var bf = bq / 31.0;

        for (var y = 0; y < size; y++)
        {
            for (var x = 0; x < size; x++)
            {
                var dx = (x + 0.5) - 16.0;
                var dy = (y + 0.5) - 16.0;
                var dist = Math.Sqrt(dx * dx + dy * dy);
                double alpha = 0.0;

                if (glowEnabled)
                {
                    // Exact 5-stop soft radial gradient from `paste-lumen-v15.html` `v13Sprite`:
                    // 0.00 -> 0.88, 0.20 -> 0.60, 0.44 -> 0.27, 0.72 -> 0.07, 1.00 -> 0.00 over radius [1..15]
                    if (dist <= 15.0)
                    {
                        var t = Math.Clamp((dist - 1.0) / 14.0, 0.0, 1.0);
                        alpha = EvalGlowStop(t);
                    }
                    if (dist <= 1.4)
                    {
                        alpha = Math.Max(alpha, 0.64 + (1.0 - dist / 1.4) * 0.24);
                    }
                }
                else
                {
                    // Particles on, glow off: soft dot core radius 3.0
                    if (dist <= 3.6)
                    {
                        var edge = Math.Clamp(1.0 - Math.Max(0.0, dist - 2.4) / 1.2, 0.0, 1.0);
                        alpha = 0.64 * edge;
                    }
                }

                alpha = Math.Clamp(alpha, 0.0, 1.0);
                var idx = (y * size + x) * 4;
                // Premultiplied BGRA (PixelFormats.Pbgra32)
                pixels[idx + 0] = (byte)Math.Round(bf * alpha * 255.0);
                pixels[idx + 1] = (byte)Math.Round(gf * alpha * 255.0);
                pixels[idx + 2] = (byte)Math.Round(rf * alpha * 255.0);
                pixels[idx + 3] = (byte)Math.Round(alpha * 255.0);
            }
        }

        var bmp = BitmapSource.Create(size, size, 96, 96, PixelFormats.Pbgra32, null, pixels, size * 4);
        bmp.Freeze();

        if (_order.Count >= Capacity)
        {
            var victim = _order.Dequeue();
            _cache.Remove(victim);
        }
        _cache[key] = bmp;
        _order.Enqueue(key);
        return bmp;
    }

    private static double EvalGlowStop(double t)
    {
        if (t <= 0.20) return Lerp(0.88, 0.60, t / 0.20);
        if (t <= 0.44) return Lerp(0.60, 0.27, (t - 0.20) / 0.24);
        if (t <= 0.72) return Lerp(0.27, 0.07, (t - 0.44) / 0.28);
        return Lerp(0.07, 0.00, (t - 0.72) / 0.28);
    }

    private static double Lerp(double a, double b, double t) => a + (b - a) * Math.Clamp(t, 0.0, 1.0);
}

// MARK: - Real Card Texture Color Sampler (§16.3, §18.4)

internal sealed class V15WinTextureSampler
{
    private readonly int _width;
    private readonly int _height;
    private readonly byte[]? _pbgra;
    private readonly Color[] _fallback;

    public V15WinTextureSampler(BitmapSource? snapshot, Color[] fallbackPalette)
    {
        _fallback = fallbackPalette.Length > 0 ? fallbackPalette : V15WinTokens.Particles.FallbackPaletteDefault;
        if (snapshot is null || snapshot.PixelWidth <= 1 || snapshot.PixelHeight <= 1) return;

        try
        {
            var src = snapshot.Format == PixelFormats.Pbgra32
                ? snapshot
                : new FormatConvertedBitmap(snapshot, PixelFormats.Pbgra32, null, 0);
            var w = src.PixelWidth;
            var h = src.PixelHeight;
            var stride = w * 4;
            var raw = new byte[stride * h];
            src.CopyPixels(raw, stride, 0);
            _width = w;
            _height = h;
            _pbgra = raw;
        }
        catch
        {
            _pbgra = null;
        }
    }

    public Color Sample(double u, double v, int fallbackIndex)
    {
        if (_pbgra is null || _width <= 0 || _height <= 0)
        {
            return _fallback[Math.Abs(fallbackIndex) % _fallback.Length];
        }
        var px = Math.Clamp((int)Math.Round(u * (_width - 1)), 0, _width - 1);
        var py = Math.Clamp((int)Math.Round(v * (_height - 1)), 0, _height - 1);
        var off = (py * _width + px) * 4;
        var a = _pbgra[off + 3] / 255.0;
        if (a <= 0.15)
        {
            return _fallback[Math.Abs(fallbackIndex) % _fallback.Length];
        }
        var b = (byte)Math.Clamp(Math.Round((_pbgra[off + 0] / 255.0 / a) * 255.0), 0, 255);
        var g = (byte)Math.Clamp(Math.Round((_pbgra[off + 1] / 255.0 / a) * 255.0), 0, 255);
        var r = (byte)Math.Clamp(Math.Round((_pbgra[off + 2] / 255.0 / a) * 255.0), 0, 255);
        var sampled = Color.FromRgb(r, g, b);
        var lum = V15WinColor.RelativeLuminance(sampled);
        var liftRatio = lum < 0.25 ? 0.42 : 0.22;
        return V15WinColor.Mix(sampled, V15WinColor.Hex("#eaf6ff"), liftRatio);
    }
}

// MARK: - Particle Field & Shared-Clock Value Animation Models

internal readonly record struct V15WinSoftParticle(
    double U,
    double V,
    double Phase,
    double StartDelayMs,
    double LifeMs,
    double Dx,
    double Dy,
    double BaseSize,
    double Seed,
    Color Color);

internal enum V15WinParticleFieldKind
{
    Dissolve,
    Capture
}

internal sealed class V15WinParticleFieldTask
{
    public Guid Id { get; } = Guid.NewGuid();
    public string ItemId { get; }
    public V15WinParticleFieldKind Kind { get; }
    public double StartMs { get; }
    public double HoldDurationMs { get; }
    public bool ParticlesEnabled { get; }
    public bool GlowEnabled { get; }
    public BitmapSource? Snapshot { get; }
    public V15WinSoftParticle[] Particles { get; }
    public Func<Rect?> AnchorProvider { get; }
    public Action OnFinished { get; }
    public bool IsFinished { get; set; }

    public V15WinParticleFieldTask(
        string itemId,
        V15WinParticleFieldKind kind,
        double startMs,
        double holdDurationMs,
        bool particlesEnabled,
        bool glowEnabled,
        BitmapSource? snapshot,
        V15WinSoftParticle[] particles,
        Func<Rect?> anchorProvider,
        Action onFinished)
    {
        ItemId = itemId;
        Kind = kind;
        StartMs = startMs;
        HoldDurationMs = holdDurationMs;
        ParticlesEnabled = particlesEnabled;
        GlowEnabled = glowEnabled;
        Snapshot = snapshot;
        Particles = particles;
        AnchorProvider = anchorProvider;
        OnFinished = onFinished;
    }
}

internal sealed class V15WinValueAnimationTask
{
    public Guid Id { get; } = Guid.NewGuid();
    public double StartMs { get; }
    public double DurationMs { get; }
    public V15WinCubicBezier Curve { get; }
    public Action<double> OnUpdate { get; }
    public Action OnFinish { get; }

    public V15WinValueAnimationTask(
        double startMs,
        double durationMs,
        V15WinCubicBezier curve,
        Action<double> onUpdate,
        Action onFinish)
    {
        StartMs = startMs;
        DurationMs = durationMs;
        Curve = curve;
        OnUpdate = onUpdate;
        OnFinish = onFinish;
    }
}

// MARK: - Single-Clock Multi-Display Particle & Reflow Engine (§8, §17.2, §18.4)

/// <summary>
/// Coordinates ALL active Orbit visual effects across 1..N Windows display viewports on ONE
/// monotonic Stopwatch clock synchronized to WPF CompositionTarget.Rendering:
/// - Two-phase soft dissolution (480ms diagonal front, 320-500ms particles, peak alpha 0.58,
///   920ms hold waiting for all tail particles to extinguish, followed by 420ms continuous reflow).
/// - Reverse soft capture / undo aggregation (900ms, peak alpha 0.58).
/// - Shared-clock cross-display reflow, smooth scroll, and window frame transitions.
/// Automatically detaches from CompositionTarget.Rendering when idle (0% CPU/GPU when hidden).
/// </summary>
public sealed class V15WinOrbitParticleEngine
{
    private const double MinParticleFrameIntervalMs = 1000.0 / 60.0; // Strict 60fps cap on particle redraws

    private readonly Stopwatch _clock = Stopwatch.StartNew();
    private readonly List<V15WinParticleFieldTask> _fieldTasks = new();
    private readonly List<V15WinValueAnimationTask> _valueTasks = new();
    private readonly List<WeakReference<V15WinOrbitParticlesOverlay>> _overlays = new();
    private readonly Random _rng = new();
    private bool _renderingHooked;
    private double _lastParticleRenderMs;

    public bool HasActiveTasks => _fieldTasks.Count > 0 || _valueTasks.Count > 0;
    public bool IsRenderingHooked => _renderingHooked;
    public event Action? AllTasksCompleted;

    internal IReadOnlyList<V15WinParticleFieldTask> FieldTasks => _fieldTasks;
    internal double NowMs => _clock.Elapsed.TotalMilliseconds;

    public void AttachOverlay(V15WinOrbitParticlesOverlay overlay)
    {
        _overlays.RemoveAll(r => !r.TryGetTarget(out var target) || ReferenceEquals(target, overlay));
        _overlays.Add(new WeakReference<V15WinOrbitParticlesOverlay>(overlay));
    }

    public void DetachOverlay(V15WinOrbitParticlesOverlay overlay)
    {
        _overlays.RemoveAll(r => !r.TryGetTarget(out var target) || ReferenceEquals(target, overlay));
    }

    public Guid StartDissolve(
        string itemId,
        V15WinLogicalCategory category,
        Color? swatchColor,
        BitmapSource? snapshot,
        Rect initialFrame,
        bool particlesEnabled,
        bool glowEnabled,
        Func<Rect?> anchorProvider,
        Action onParticlesFinished)
    {
        CancelFieldTasks(itemId);

        var holdMs = particlesEnabled
            ? V15WinTokens.Particles.DissolveHoldDurationMs
            : V15WinTokens.Particles.DissolveNoParticlesHoldDurationMs;

        var palette = PaletteFor(category, swatchColor);
        var list = new List<V15WinSoftParticle>();

        if (particlesEnabled && initialFrame.Width > 8 && initialFrame.Height > 8)
        {
            var sampler = new V15WinTextureSampler(snapshot, palette);
            // Area-adaptive particle count (48..160) keeps soft dissolution crisp at <=60fps with zero stutter.
            var area = initialFrame.Width * initialFrame.Height;
            var maxCount = Math.Clamp((int)Math.Round(area / 360.0), 48, 160);
            var aspect = Math.Clamp(initialFrame.Width / Math.Max(1.0, initialFrame.Height), 0.5, 2.0);
            var nx = Math.Max(6, (int)Math.Round(Math.Sqrt(maxCount * aspect)));
            var ny = Math.Max(6, (int)Math.Round(maxCount / (double)nx));
            while (nx * ny > maxCount)
            {
                if (ny >= nx && ny > 6) ny--;
                else if (nx > 6) nx--;
                else break;
            }
            list.Capacity = nx * ny;

            for (var y = 0; y < ny; y++)
            {
                for (var x = 0; x < nx; x++)
                {
                    var u = (x + 0.18 + _rng.NextDouble() * 0.64) / nx;
                    var v = (y + 0.18 + _rng.NextDouble() * 0.64) / ny;
                    var phase = 0.62 * u + 0.38 * (1.0 - v) + _rng.NextDouble() * 0.12;
                    var startDelay = V15WinTokens.Particles.DissolveParticleStartBaseMs
                        + phase * V15WinTokens.Particles.DissolveParticlePhaseSpanMs;
                    var life = V15WinTokens.Particles.DissolveParticleLifeMinMs
                        + _rng.NextDouble() * V15WinTokens.Particles.DissolveParticleLifeRangeMs;
                    var clampedLife = Math.Min(life, Math.Max(220.0, holdMs - startDelay));
                    var dx = 8.0 + _rng.NextDouble() * 37.0 + (u - 0.5) * 22.0;
                    var dy = -10.0 - _rng.NextDouble() * 43.0 + (v - 0.5) * 18.0;
                    var size = 0.6 + Math.Pow(_rng.NextDouble(), 1.7) * 1.5;
                    var seed = _rng.NextDouble() * 2.0 * Math.PI;
                    var color = sampler.Sample(u, v, x + y * 3);

                    list.Add(new V15WinSoftParticle(u, v, phase, startDelay, clampedLife, dx, dy, size, seed, color));
                }
            }
        }

        var task = new V15WinParticleFieldTask(
            itemId,
            V15WinParticleFieldKind.Dissolve,
            NowMs,
            holdMs,
            particlesEnabled,
            glowEnabled,
            snapshot,
            list.ToArray(),
            anchorProvider,
            onParticlesFinished);

        _fieldTasks.Add(task);
        EnsureClockRunning();
        InvalidateOverlays();
        return task.Id;
    }

    public Guid StartCapture(
        string itemId,
        V15WinLogicalCategory category,
        Color? swatchColor,
        BitmapSource? snapshot,
        Rect initialFrame,
        bool glowEnabled,
        Func<Rect?> anchorProvider,
        Action onFinished)
    {
        CancelFieldTasks(itemId);

        // Cap concurrent capture fields to 3 under burst copy load (§16.4)
        var activeCaptures = _fieldTasks.Where(t => t.Kind == V15WinParticleFieldKind.Capture).ToList();
        if (activeCaptures.Count >= 3)
        {
            CancelFieldTask(activeCaptures[0].Id);
        }

        var palette = PaletteFor(category, swatchColor);
        var sampler = new V15WinTextureSampler(snapshot, palette);
        // Area-adaptive capture particle budget (48..140)
        var count = Math.Clamp((int)Math.Round((initialFrame.Width * initialFrame.Height) / 420.0), 48, 140);
        var particles = new V15WinSoftParticle[count];

        for (var i = 0; i < count; i++)
        {
            var u = _rng.NextDouble();
            var v = _rng.NextDouble();
            if (i % 4 == 0) u = (i % 8 == 0) ? 0.025 : 0.975;
            var phase = 0.62 * u + 0.38 * (1.0 - v);
            var angle = _rng.NextDouble() * 2.0 * Math.PI;
            var dist = 15.0 + _rng.NextDouble() * 62.0;
            var dx = Math.Cos(angle) * dist + 24.0;
            var dy = Math.Sin(angle) * dist - 28.0;
            var size = 0.5 + _rng.NextDouble() * 1.35;
            var seed = _rng.NextDouble() * 2.0 * Math.PI;
            var color = sampler.Sample(u, v, i);
            particles[i] = new V15WinSoftParticle(u, v, phase, 0, 530.0, dx, dy, size, seed, color);
        }

        var task = new V15WinParticleFieldTask(
            itemId,
            V15WinParticleFieldKind.Capture,
            NowMs,
            V15WinTokens.Particles.CaptureDurationMs,
            particlesEnabled: true,
            glowEnabled: glowEnabled,
            snapshot: snapshot,
            particles: particles,
            anchorProvider: anchorProvider,
            onFinished: onFinished);

        _fieldTasks.Add(task);
        EnsureClockRunning();
        InvalidateOverlays();
        return task.Id;
    }

    public void CancelFieldTasks(string itemId)
    {
        var matching = _fieldTasks.Where(t => string.Equals(t.ItemId, itemId, StringComparison.Ordinal)).ToList();
        if (matching.Count == 0) return;
        _fieldTasks.RemoveAll(t => string.Equals(t.ItemId, itemId, StringComparison.Ordinal));
        foreach (var task in matching)
        {
            if (!task.IsFinished)
            {
                task.IsFinished = true;
                if (task.Kind == V15WinParticleFieldKind.Capture)
                {
                    task.OnFinished();
                }
            }
        }
        InvalidateOverlays();
        StopClockIfIdle();
    }

    public void CancelFieldTask(Guid id)
    {
        var idx = _fieldTasks.FindIndex(t => t.Id == id);
        if (idx < 0) return;
        var task = _fieldTasks[idx];
        _fieldTasks.RemoveAt(idx);
        if (!task.IsFinished)
        {
            task.IsFinished = true;
            if (task.Kind == V15WinParticleFieldKind.Capture)
            {
                task.OnFinished();
            }
        }
        InvalidateOverlays();
        StopClockIfIdle();
    }

    public Guid StartValueAnimation(
        double durationMs,
        V15WinCubicBezier curve,
        Action<double> onUpdate,
        Action onFinish)
    {
        if (durationMs <= 0.0 || !V15WinMotion.IsEnabled)
        {
            onUpdate(1.0);
            onFinish();
            return Guid.Empty;
        }
        var task = new V15WinValueAnimationTask(NowMs, durationMs, curve, onUpdate, onFinish);
        _valueTasks.Add(task);
        EnsureClockRunning();
        return task.Id;
    }

    public void CancelValueAnimation(Guid? id)
    {
        if (!id.HasValue || id.Value == Guid.Empty) return;
        _valueTasks.RemoveAll(t => t.Id == id.Value);
        StopClockIfIdle();
    }

    public void StopAll()
    {
        var pendingCaptures = _fieldTasks.Where(t => t.Kind == V15WinParticleFieldKind.Capture && !t.IsFinished).ToList();
        _fieldTasks.Clear();
        _valueTasks.Clear();
        StopClock();
        foreach (var task in pendingCaptures)
        {
            task.IsFinished = true;
            task.OnFinished();
        }
        InvalidateOverlays();
    }

    public void PauseForIdle()
    {
        if (HasActiveTasks) return;
        StopClock();
    }

    private void EnsureClockRunning()
    {
        if (_renderingHooked) return;
        CompositionTarget.Rendering += OnRenderTick;
        _renderingHooked = true;
    }

    private void StopClockIfIdle()
    {
        if (_fieldTasks.Count == 0 && _valueTasks.Count == 0)
        {
            var wasHooked = _renderingHooked;
            StopClock();
            if (wasHooked)
            {
                AllTasksCompleted?.Invoke();
            }
        }
    }

    private void StopClock()
    {
        if (!_renderingHooked) return;
        CompositionTarget.Rendering -= OnRenderTick;
        _renderingHooked = false;
    }

    private void OnRenderTick(object? sender, EventArgs e)
    {
        try
        {
            var now = NowMs;

            // 1. Advance value animations (reflow, scroll, enter/exit window slides)
            if (_valueTasks.Count > 0)
            {
                List<V15WinValueAnimationTask>? completed = null;
                var snapshot = _valueTasks.ToArray();
                foreach (var task in snapshot)
                {
                    if (!_valueTasks.Contains(task)) continue;
                    var raw = Math.Clamp((now - task.StartMs) / Math.Max(1.0, task.DurationMs), 0.0, 1.0);
                    var eased = task.Curve.Evaluate(raw);
                    task.OnUpdate(eased);
                    if (raw >= 1.0)
                    {
                        _valueTasks.Remove(task);
                        completed ??= new List<V15WinValueAnimationTask>();
                        completed.Add(task);
                    }
                }
                if (completed is not null)
                {
                    foreach (var task in completed) task.OnFinish();
                }
            }

            // 2. Advance particle fields; dissolve completes ONLY after hold AND all tail particles extinguish
            if (_fieldTasks.Count > 0)
            {
                List<V15WinParticleFieldTask>? completedFields = null;
                for (var i = _fieldTasks.Count - 1; i >= 0; i--)
                {
                    var task = _fieldTasks[i];
                    var elapsed = now - task.StartMs;
                    bool done;
                    if (task.Kind == V15WinParticleFieldKind.Dissolve)
                    {
                        if (!task.ParticlesEnabled)
                        {
                            done = elapsed >= task.HoldDurationMs;
                        }
                        else
                        {
                            var tailDone = true;
                            for (var pIdx = 0; pIdx < task.Particles.Length; pIdx++)
                            {
                                var p = task.Particles[pIdx];
                                if (elapsed < p.StartDelayMs + p.LifeMs)
                                {
                                    tailDone = false;
                                    break;
                                }
                            }
                            done = elapsed >= task.HoldDurationMs && tailDone;
                        }
                    }
                    else
                    {
                        done = elapsed >= task.HoldDurationMs;
                    }

                    if (done || task.AnchorProvider() is null)
                    {
                        _fieldTasks.RemoveAt(i);
                        completedFields ??= new List<V15WinParticleFieldTask>();
                        completedFields.Add(task);
                    }
                }

                // Cap particle overlay invalidation strictly to 60fps (16.67ms) so high-refresh monitors stay cool
                if (completedFields is not null || (now - _lastParticleRenderMs) >= MinParticleFrameIntervalMs)
                {
                    _lastParticleRenderMs = now;
                    InvalidateOverlays();
                }

                if (completedFields is not null)
                {
                    for (var i = completedFields.Count - 1; i >= 0; i--)
                    {
                        var task = completedFields[i];
                        if (!task.IsFinished)
                        {
                            task.IsFinished = true;
                            task.OnFinished();
                        }
                    }
                }
            }
        }
        finally
        {
            StopClockIfIdle();
        }
    }

    private void InvalidateOverlays()
    {
        for (var i = _overlays.Count - 1; i >= 0; i--)
        {
            if (_overlays[i].TryGetTarget(out var view))
            {
                view.InvalidateVisual();
            }
            else
            {
                _overlays.RemoveAt(i);
            }
        }
    }

    private static Color[] PaletteFor(V15WinLogicalCategory category, Color? swatchColor)
    {
        if (category == V15WinLogicalCategory.Color && swatchColor.HasValue)
        {
            var s = swatchColor.Value;
            return new[] { s, s, V15WinColor.Hex("#d9edff"), Colors.White };
        }
        return category switch
        {
            V15WinLogicalCategory.Code => V15WinTokens.Particles.FallbackPaletteCode,
            V15WinLogicalCategory.Image => V15WinTokens.Particles.FallbackPaletteImage,
            V15WinLogicalCategory.Link => V15WinTokens.Particles.FallbackPaletteLink,
            _ => V15WinTokens.Particles.FallbackPaletteDefault
        };
    }
}

// MARK: - Per-Viewport Transparent Particle & Feathered Ghost Overlay

public sealed class V15WinOrbitParticlesOverlay : FrameworkElement
{
    private V15WinOrbitParticleEngine? _engine;

    public double RailRangeLowerBound { get; set; }
    public double RailOriginOffsetX { get; set; } // 38 DIP on leftmost viewport, 0 on others

    public V15WinOrbitParticlesOverlay()
    {
        IsHitTestVisible = false;
        ClipToBounds = true;
    }

    public void AttachEngine(V15WinOrbitParticleEngine engine)
    {
        _engine = engine;
        engine.AttachOverlay(this);
    }

    public void DetachEngine()
    {
        _engine?.DetachOverlay(this);
        _engine = null;
    }

    protected override void OnRender(DrawingContext dc)
    {
        var engine = _engine;
        if (engine is null || engine.FieldTasks.Count == 0) return;

        var now = engine.NowMs;
        var w = ActualWidth;
        var h = ActualHeight;
        if (w <= 1 || h <= 1) return;

        var railClip = new RectangleGeometry(new Rect(RailOriginOffsetX, 0, Math.Max(0, w - RailOriginOffsetX), h));
        railClip.Freeze();
        dc.PushClip(railClip);

        foreach (var task in engine.FieldTasks)
        {
            var globalRectOpt = task.AnchorProvider();
            if (!globalRectOpt.HasValue) continue;
            var g = globalRectOpt.Value;

            var localRect = new Rect(
                RailOriginOffsetX + (g.X - RailRangeLowerBound),
                g.Y,
                g.Width,
                g.Height);

            if (localRect.Right < -120 || localRect.Left > w + 120) continue;

            if (task.Kind == V15WinParticleFieldKind.Dissolve)
            {
                DrawDissolveTask(dc, task, localRect, now);
            }
            else
            {
                DrawCaptureTask(dc, task, localRect, now);
            }
        }

        dc.Pop();
    }

    private static void DrawDissolveTask(DrawingContext dc, V15WinParticleFieldTask task, Rect localRect, double now)
    {
        var elapsed = Math.Max(0.0, now - task.StartMs);
        var hold = Math.Max(1.0, task.HoldDurationMs);

        if (task.Snapshot is not null && localRect.Width > 1 && localRect.Height > 1)
        {
            if (!task.ParticlesEnabled)
            {
                var t = Math.Clamp(elapsed / hold, 0.0, 1.0);
                var scale = 1.0 - 0.045 * t;
                var dw = localRect.Width * scale;
                var dh = localRect.Height * scale;
                var drawRect = new Rect(
                    localRect.X + (localRect.Width - dw) * 0.5,
                    localRect.Y + (localRect.Height - dh) * 0.5 + 6.0 * t,
                    dw,
                    dh);
                var safeR = Math.Min(V15WinTokens.Card.CornerRadius, Math.Min(dw, dh) * 0.5);
                var clip = new RectangleGeometry(drawRect, safeR, safeR);
                dc.PushClip(clip);
                dc.PushOpacity(1.0 - t);
                dc.DrawImage(task.Snapshot, drawRect);
                dc.Pop();
                dc.Pop();
            }
            else
            {
                // Source: paste-lumen-v15.html line 663:
                // front = clamp(-0.13, 1.15, (elapsed - 15) / 480 * 1.30 - 0.19)
                var rawFront = ((elapsed - V15WinTokens.Particles.DissolveFrontStartDelayMs)
                    / V15WinTokens.Particles.DissolveFrontDurationMs) * 1.30 - 0.19;
                var front = Math.Clamp(rawFront, -0.13, 1.15);
                var ghostAlpha = 1.0 - 0.18 * Math.Min(1.0, elapsed / V15WinTokens.Particles.DissolveFrontDurationMs);
                if (front < 1.14 && ghostAlpha > 0.01)
                {
                    DrawFeatheredMaskedGhost(
                        dc,
                        task.Snapshot,
                        localRect,
                        V15WinTokens.Particles.DissolveMaskAngleDegrees,
                        front,
                        bandHalfWidth: 0.23,
                        innerStop1: -0.09,
                        innerAlpha1: 0.18,
                        innerStop2: 0.08,
                        innerAlpha2: 0.66,
                        opacity: ghostAlpha);
                }
            }
        }

        if (!task.ParticlesEnabled) return;

        foreach (var p in task.Particles)
        {
            var f = (elapsed - p.StartDelayMs) / Math.Max(1.0, p.LifeMs);
            if (f <= 0.0 || f >= 1.0) continue;
            var k = f * f * (3.0 - 2.0 * f); // smoothstep
            var curl = Math.Sin(f * Math.PI) * 5.0;
            var px = localRect.Left + p.U * localRect.Width + p.Dx * k + Math.Sin(p.Seed + f * 3.0) * curl;
            var py = localRect.Top + p.V * localRect.Height + p.Dy * k + Math.Cos(p.Seed + f * 3.0) * curl;
            var alpha = Math.Pow(Math.Sin(Math.PI * f), 1.25) * V15WinTokens.Particles.DissolvePeakAlpha;
            if (alpha <= 0.005) continue;
            var sz = p.BaseSize * (1.0 - 0.35 * f) * 8.0;
            var sprite = V15WinSoftSpriteCache.Shared.GetSprite(p.Color, task.GlowEnabled);
            dc.PushOpacity(alpha);
            dc.DrawImage(sprite, new Rect(px - sz * 0.5, py - sz * 0.5, sz, sz));
            dc.Pop();
        }
    }

    private static void DrawCaptureTask(DrawingContext dc, V15WinParticleFieldTask task, Rect localRect, double now)
    {
        var elapsed = Math.Max(0.0, now - task.StartMs);
        var t = Math.Clamp(elapsed / Math.Max(1.0, task.HoldDurationMs), 0.0, 1.0);
        var q = 1.0 - t; // reverse field: dispersed -> converged

        if (task.Snapshot is not null && localRect.Width > 1 && localRect.Height > 1)
        {
            var front = Math.Clamp((q - 0.08) / 0.72, -0.20, 1.20);
            var ghostAlpha = 1.0 - Math.Max(0.0, (q - 0.78) / 0.22);
            if (ghostAlpha > 0.01)
            {
                DrawFeatheredMaskedGhost(
                    dc,
                    task.Snapshot,
                    localRect,
                    V15WinTokens.Particles.CaptureMaskAngleDegrees,
                    front,
                    bandHalfWidth: 0.25,
                    innerStop1: -0.08,
                    innerAlpha1: 0.30,
                    innerStop2: 0.10,
                    innerAlpha2: 0.72,
                    opacity: ghostAlpha);
            }
        }

        foreach (var p in task.Particles)
        {
            var f = (q - p.Phase * 0.47) / 0.53;
            if (f <= 0.0 || f >= 1.0) continue;
            var ease = 1.0 - Math.Pow(1.0 - f, 2.0);
            var curl = Math.Sin(f * Math.PI) * 12.0;
            var px = localRect.Left + p.U * localRect.Width + p.Dx * ease + Math.Sin(p.Seed + f * 4.0) * curl;
            var py = localRect.Top + p.V * localRect.Height + p.Dy * ease + Math.Cos(p.Seed + f * 4.0) * curl;
            var alpha = Math.Pow(Math.Sin(Math.PI * f), 1.25) * V15WinTokens.Particles.CapturePeakAlpha;
            if (alpha <= 0.005) continue;
            var sz = p.BaseSize * (1.0 - 0.35 * f) * 8.0;
            var sprite = V15WinSoftSpriteCache.Shared.GetSprite(p.Color, task.GlowEnabled);
            dc.PushOpacity(alpha);
            dc.DrawImage(sprite, new Rect(px - sz * 0.5, py - sz * 0.5, sz, sz));
            dc.Pop();
        }
    }

    private static void DrawFeatheredMaskedGhost(
        DrawingContext dc,
        BitmapSource snapshot,
        Rect rect,
        double angleDegrees,
        double front,
        double bandHalfWidth,
        double innerStop1,
        double innerAlpha1,
        double innerStop2,
        double innerAlpha2,
        double opacity)
    {
        var safeR = Math.Max(0, Math.Min(V15WinTokens.Card.CornerRadius, Math.Min(rect.Width, rect.Height) * 0.5));
        var clip = new RectangleGeometry(rect, safeR, safeR);
        clip.Freeze();

        var (p0, p1) = V15WinColor.CssGradientPoints(angleDegrees);
        var l0 = Math.Clamp(front - bandHalfWidth, 0.0, 1.0);
        var l1 = Math.Clamp(front + innerStop1, l0, 1.0);
        var l2 = Math.Clamp(front + innerStop2, l1, 1.0);
        var l3 = Math.Clamp(front + bandHalfWidth, l2, 1.0);

        // Absolute mapping anchors the diagonal mask strictly to this card's localRect
        var mask = new LinearGradientBrush
        {
            MappingMode = BrushMappingMode.Absolute,
            StartPoint = new Point(rect.Left + p0.X * rect.Width, rect.Top + p0.Y * rect.Height),
            EndPoint = new Point(rect.Left + p1.X * rect.Width, rect.Top + p1.Y * rect.Height)
        };
        mask.GradientStops.Add(new GradientStop(Color.FromArgb(0, 255, 255, 255), l0));
        mask.GradientStops.Add(new GradientStop(Color.FromArgb((byte)Math.Round(innerAlpha1 * 255), 255, 255, 255), l1));
        mask.GradientStops.Add(new GradientStop(Color.FromArgb((byte)Math.Round(innerAlpha2 * 255), 255, 255, 255), l2));
        mask.GradientStops.Add(new GradientStop(Color.FromArgb(255, 255, 255, 255), l3));
        mask.Freeze();

        dc.PushClip(clip);
        dc.PushOpacity(opacity);
        dc.PushOpacityMask(mask);
        dc.DrawImage(snapshot, rect);
        dc.Pop();
        dc.Pop();
        dc.Pop();
    }
}

// MARK: - V15 Orbit Luminous Glass Shelf Backdrop (Zero Idle Rendering Loop, Hardware DWM Native Material)

public sealed class V15WinOrbitBackdropLayer : FrameworkElement
{
    private const double PointerMoveThrottleMs = 33.0; // <=30fps specular tracking when active; 0fps when idle-sleeping

    private readonly Stopwatch _clock = Stopwatch.StartNew();
    private double _lastPointerRedrawMs;

    private bool _isDark;
    private bool _glowEnabled = true;
    private bool _nativeDwmBackdropActive;
    private bool _isIdleSleeping;
    private double _pointerXRatio = 0.5;

    private Brush _glassBaseBrush = Brushes.Transparent;
    private Brush _tintBrush = Brushes.Transparent;
    private Brush _obliqueSheenBrush = Brushes.Transparent;
    private Brush _topRimBaseBrush = Brushes.Transparent;
    private Brush _haloBrush = Brushes.Transparent;
    private Brush _insetLineBrush = Brushes.Transparent;
    private Brush _secondaryGlowBrush = Brushes.Transparent;

    public V15WinOrbitBackdropLayer()
    {
        IsHitTestVisible = false;
        ClipToBounds = true;
        RebuildStaticBrushes();
    }

    public void SetIdleSleeping(bool sleeping)
    {
        _isIdleSleeping = sleeping;
    }

    public void SetNativeDwmBackdropActive(bool active)
    {
        if (_nativeDwmBackdropActive == active) return;
        _nativeDwmBackdropActive = active;
        RebuildStaticBrushes();
        InvalidateVisual();
    }

    public void ApplyAppearance(bool isDark, bool particlesEnabled, bool glowEnabled, bool isVisible)
    {
        _ = particlesEnabled;
        _ = isVisible;
        _isDark = isDark;
        _glowEnabled = glowEnabled;
        RebuildStaticBrushes();
        InvalidateVisual();
    }

    public void UpdatePointerX(double localX)
    {
        if (_isIdleSleeping || !_glowEnabled || ActualWidth <= 1) return;
        var clamped = Math.Clamp(localX / ActualWidth, 0.0, 1.0);
        if (Math.Abs(clamped - _pointerXRatio) < 0.02) return;
        var now = _clock.Elapsed.TotalMilliseconds;
        if ((now - _lastPointerRedrawMs) < PointerMoveThrottleMs) return;
        _lastPointerRedrawMs = now;
        _pointerXRatio = clamped;
        InvalidateVisual();
    }

    public void Stop()
    {
        _isIdleSleeping = true;
        // Zero background CompositionTarget.Rendering loop to detach (0% idle CPU).
    }

    private void RebuildStaticBrushes()
    {
        var reduceTransparency = V15WinMotion.IsReduceTransparencyActive;
        if (reduceTransparency || !_nativeDwmBackdropActive)
        {
            // Solid opaque hardware-composited V15 shelf (Win10 / ReduceTransparency / fallback)
            _glassBaseBrush = _isDark
                ? V15WinColor.CreateLinearGradient(180.0, V15WinColor.Hex("#182a45"), V15WinColor.Hex("#101d35"))
                : V15WinColor.CreateLinearGradient(180.0, V15WinColor.Hex("#dae8f8"), V15WinColor.Hex("#c4d7ee"));
            _tintBrush = Brushes.Transparent;
        }
        else if (_isDark)
        {
            // Exact V15 `.dark .orbit` 180° translucent gradient over Win11 GPU Acrylic blur
            _glassBaseBrush = V15WinColor.CreateLinearGradient(
                180.0,
                V15WinTokens.Shell.DarkGradientTop,
                V15WinTokens.Shell.DarkGradientBottom);
            _tintBrush = Brushes.Transparent;
        }
        else
        {
            // Exact V15 `.orbit` 180° translucent gradient (#e6f4ff39 -> #b3d0ed55 42% -> #9bb3db68) over Win11 GPU Acrylic blur
            _glassBaseBrush = V15WinColor.CreateLinearGradient(
                180.0,
                (0.0, V15WinTokens.Shell.LightGradientTop),
                (V15WinTokens.Shell.LightGradientMidLocation, V15WinTokens.Shell.LightGradientMid),
                (1.0, V15WinTokens.Shell.LightGradientBottom));
            _tintBrush = Brushes.Transparent;
        }

        _obliqueSheenBrush = V15WinColor.CreateLinearGradient(
            V15WinTokens.Shell.LightObliqueSheenDegrees,
            (0.0, Color.FromArgb(0, 255, 255, 255)),
            (V15WinTokens.Shell.LightObliqueSheenPeakLocation, V15WinTokens.Shell.LightObliqueSheenPeak),
            (1.0, Color.FromArgb(0, 255, 255, 255)));

        _topRimBaseBrush = V15WinColor.CreateLinearGradient(90.0, V15WinTokens.Shell.TopSpecularStops);

        var halo = new LinearGradientBrush(
            V15WinTokens.Shell.TopSpecularGlowColor,
            Color.FromArgb(0, 199, 232, 255),
            new Point(0, 0),
            new Point(0, 1));
        halo.Freeze();
        _haloBrush = halo;

        _insetLineBrush = V15WinColor.Brush(_isDark
            ? V15WinTokens.Shell.DarkTopInsetLine
            : V15WinTokens.Shell.LightTopInsetLine);

        var sColor = _isDark ? V15WinTokens.Shell.DarkSecondaryGlow : V15WinTokens.Shell.LightSecondaryGlow;
        var sec = new RadialGradientBrush(sColor, Colors.Transparent)
        {
            Center = new Point(0.80, 1.0),
            GradientOrigin = new Point(0.80, 1.0),
            RadiusX = 0.45,
            RadiusY = 0.45
        };
        sec.Freeze();
        _secondaryGlowBrush = sec;
    }

    protected override void OnRender(DrawingContext dc)
    {
        var w = ActualWidth;
        var h = ActualHeight;
        if (w <= 2 || h <= 2) return;
        var bounds = new Rect(0, 0, w, h);

        // 1. Lightweight V15 tint over DWM Acrylic (Win11) or clean opaque gradient (Win10/ReduceTransparency)
        dc.DrawRectangle(_glassBaseBrush, null, bounds);
        if (!ReferenceEquals(_tintBrush, Brushes.Transparent))
        {
            dc.DrawRectangle(_tintBrush, null, bounds);
        }

        // 2. Subtle pointer specular & cached secondary sheen (zero per-frame idle ticking)
        if (_glowEnabled)
        {
            var mx = _pointerXRatio * w;
            var pColor = _isDark ? V15WinTokens.Shell.DarkPointerGlow : V15WinTokens.Shell.LightPointerGlow;
            var pointerRadial = new RadialGradientBrush(pColor, Colors.Transparent)
            {
                MappingMode = BrushMappingMode.Absolute,
                Center = new Point(mx, 0),
                GradientOrigin = new Point(mx, 0),
                RadiusX = w * (_isDark ? 0.35 : 0.37),
                RadiusY = Math.Max(90, h * 0.50)
            };
            pointerRadial.Freeze();
            dc.DrawRectangle(pointerRadial, null, bounds);
            dc.DrawRectangle(_secondaryGlowBrush, null, bounds);
            if (!_isDark)
            {
                dc.DrawRectangle(_obliqueSheenBrush, null, bounds);
            }
        }

        // 3. `inset 0 1px 0` top hairline + `.orbit:after` 2px luminous top rim
        dc.DrawRectangle(_insetLineBrush, null, new Rect(0, 0, w, 1.0));
        if (_glowEnabled)
        {
            dc.DrawRectangle(_haloBrush, null, new Rect(0, 0, w, 10.0));
        }
        dc.DrawRectangle(_topRimBaseBrush, null, new Rect(0, 0, w, V15WinTokens.Shell.TopSpecularHeight));
    }
}
