using System;
using System.Collections.Generic;
using System.Linq;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Controls.Primitives;
using System.Windows.Media;

namespace AihLumenClipboard.V15;

// MARK: - V15 Windows Transport Paths & Live Rate Panel (Zero alert blocks, zero border-left bars)

public sealed class V15WinTransportPathsPanel : StackPanel
{
    private readonly TextBlock _summaryText = new();
    private readonly StackPanel _inFlightPanel = new();
    private readonly TextBlock _inFlightText = new();
    private readonly Border _progressTrack = new();
    private readonly Border _progressFill = new();
    private readonly UniformGrid _pathGrid = new() { Columns = 2 };

    private LumenClipboardStatus? _lastStatus;
    private bool _isDark;

    public V15WinTransportPathsPanel()
    {
        Orientation = Orientation.Vertical;
        Margin = new Thickness(0, 8, 0, 0);

        _summaryText.Text = "命中通道：探测中…";
        _summaryText.FontFamily = V15WinTokens.Typography.MonoFont;
        _summaryText.FontSize = 11.0;
        _summaryText.TextWrapping = TextWrapping.Wrap;
        Children.Add(_summaryText);

        _inFlightPanel.Orientation = Orientation.Vertical;
        _inFlightPanel.Margin = new Thickness(0, 6, 0, 0);
        _inFlightPanel.Visibility = Visibility.Collapsed;

        _inFlightText.FontFamily = V15WinTokens.Typography.MonoFont;
        _inFlightText.FontSize = 10.5;
        _inFlightText.TextWrapping = TextWrapping.Wrap;
        _inFlightPanel.Children.Add(_inFlightText);

        _progressTrack.Height = 5;
        _progressTrack.CornerRadius = new CornerRadius(3);
        _progressTrack.Margin = new Thickness(0, 4, 0, 0);
        _progressTrack.HorizontalAlignment = HorizontalAlignment.Stretch;

        _progressFill.Height = 5;
        _progressFill.CornerRadius = new CornerRadius(3);
        _progressFill.HorizontalAlignment = HorizontalAlignment.Left;
        _progressFill.Width = 0;
        _progressTrack.Child = _progressFill;
        _inFlightPanel.Children.Add(_progressTrack);

        Children.Add(_inFlightPanel);

        _pathGrid.Margin = new Thickness(0, 8, 0, 0);
        Children.Add(_pathGrid);
    }

    public void Update(LumenClipboardStatus? status, bool isDark)
    {
        _lastStatus = status;
        _isDark = isDark;
        var p = V15WinLibTokens.Palette(isDark);
        var transfer = status?.Transfer;
        var transports = status?.Transports ?? new List<LumenTransportStatus>();

        var activeLabel = transfer?.ActiveTransportLabel
            ?? transports.FirstOrDefault(t => t.IsActive)?.DisplayLabel
            ?? transfer?.ActiveTransport
            ?? "未命中";
        var activeRtt = transfer?.ActiveRttMs ?? transports.FirstOrDefault(t => t.IsActive)?.RttMs ?? 0;
        var currentBps = transfer?.CurrentBps ?? status?.Sync.CurrentBps ?? 0;
        var lastBps = transfer?.LastTransferBps ?? 0;

        var rateText = currentBps > 0
            ? $"实时速率 {LumenFormatters.Throughput(currentBps)}"
            : lastBps > 0
                ? $"最近速率 {LumenFormatters.Throughput(lastBps)}"
                : "速率 0 B/s";

        var summaryParts = new List<string> { $"命中通道：{activeLabel}" };
        if (activeRtt > 0) summaryParts.Add($"{activeRtt} ms");
        summaryParts.Add(rateText);
        if (transfer?.ActiveLanes is > 0) summaryParts.Add($"{transfer.ActiveLanes} 路分片");

        _summaryText.Text = string.Join("  ·  ", summaryParts);
        _summaryText.Foreground = V15WinColor.Brush(!string.IsNullOrEmpty(transfer?.ActiveTransport) ? p.Ink : p.Muted);

        if (transfer?.InFlight is { } flight)
        {
            var dir = string.Equals(flight.Direction, "download", StringComparison.OrdinalIgnoreCase) ? "正在接收" : "正在发送";
            var name = !string.IsNullOrWhiteSpace(flight.Preview) ? flight.Preview : "大文件";
            var done = LumenFormatters.ByteCount(flight.BytesTransferred ?? 0);
            var total = LumenFormatters.ByteCount(flight.TotalBytes ?? 0);
            var speed = LumenFormatters.Throughput(flight.CurrentBps ?? currentBps);
            _inFlightText.Text = $"{dir} {name} · {done} / {total} · {speed}";
            _inFlightText.Foreground = V15WinColor.Brush(p.Accent);
            _progressTrack.Background = V15WinColor.Brush(p.Line);
            _progressFill.Background = V15WinColor.Brush(p.Accent);

            var totalBytes = Math.Max(1L, flight.TotalBytes ?? 1L);
            var doneBytes = Math.Clamp(flight.BytesTransferred ?? 0L, 0L, totalBytes);
            var ratio = (double)doneBytes / totalBytes;
            var trackW = _progressTrack.ActualWidth > 20 ? _progressTrack.ActualWidth : 420.0;
            _progressFill.Width = Math.Max(4.0, trackW * ratio);
            _inFlightPanel.Visibility = Visibility.Visible;
        }
        else
        {
            _inFlightPanel.Visibility = Visibility.Collapsed;
        }

        RebuildCards(transports, p, isDark);
    }

    public void ApplyTheme(bool isDark)
    {
        Update(_lastStatus, isDark);
    }

    private void RebuildCards(List<LumenTransportStatus> transports, V15WinLibPalette p, bool isDark)
    {
        _pathGrid.Children.Clear();
        var greenColor = Color.FromRgb(0x22, 0xC5, 0x5E);
        for (var i = 0; i < transports.Count; i++)
        {
            var t = transports[i];
            var isActive = t.IsActive;
            var isReady = string.Equals(t.State, "ready", StringComparison.OrdinalIgnoreCase);

            var bg = isActive
                ? V15WinColor.WithAlpha(greenColor, isDark ? 0.14 : 0.09)
                : isReady
                    ? V15WinColor.WithAlpha(p.Accent, isDark ? 0.12 : 0.07)
                    : V15WinColor.WithAlpha(p.Panel, t.Available ? 0.72 : 0.38);

            var border = isActive
                ? V15WinColor.WithAlpha(greenColor, 0.55)
                : isReady
                    ? V15WinColor.WithAlpha(p.Accent, 0.44)
                    : p.Line;

            var card = new Border
            {
                CornerRadius = new CornerRadius(8),
                BorderThickness = new Thickness(1),
                Background = V15WinColor.Brush(bg),
                BorderBrush = V15WinColor.Brush(border),
                Padding = new Thickness(9, 6, 9, 6),
                Margin = new Thickness(i % 2 == 0 ? 0 : 4, 0, i % 2 == 0 ? 4 : 0, 8),
                ToolTip = string.Join(" · ", new[] { t.DisplayLabel, t.Endpoint, t.Detail }.Where(s => !string.IsNullOrWhiteSpace(s)))
            };

            var stack = new StackPanel { Orientation = Orientation.Vertical };
            var header = new Grid();
            header.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
            header.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });

            var title = new TextBlock
            {
                Text = t.DisplayLabel,
                FontFamily = V15WinTokens.Typography.UiFont,
                FontSize = 11.5,
                FontWeight = FontWeights.SemiBold,
                Foreground = V15WinColor.Brush(t.Available || isActive ? p.Ink : p.Muted),
                TextTrimming = TextTrimming.CharacterEllipsis
            };
            Grid.SetColumn(title, 0);
            header.Children.Add(title);

            var badge = new TextBlock
            {
                Text = BadgeText(t),
                FontFamily = V15WinTokens.Typography.MonoFont,
                FontSize = 10.0,
                FontWeight = FontWeights.Medium,
                Foreground = V15WinColor.Brush(isActive ? greenColor : isReady ? p.Accent : p.Muted),
                Margin = new Thickness(6, 0, 0, 0)
            };
            Grid.SetColumn(badge, 1);
            header.Children.Add(badge);

            stack.Children.Add(header);

            var metaParts = new List<string>();
            if (t.RttMs is > 0) metaParts.Add($"{t.RttMs} ms");
            if (t.ThroughputBps is > 0) metaParts.Add(LumenFormatters.Throughput(t.ThroughputBps.Value));
            if (!string.IsNullOrWhiteSpace(t.Detail)) metaParts.Add(t.Detail!);
            else if (!string.IsNullOrWhiteSpace(t.Endpoint)) metaParts.Add(t.Endpoint!);
            else metaParts.Add("-");

            var meta = new TextBlock
            {
                Text = string.Join(" · ", metaParts),
                FontFamily = V15WinTokens.Typography.UiFont,
                FontSize = 10.0,
                Foreground = V15WinColor.Brush(p.Muted),
                TextTrimming = TextTrimming.CharacterEllipsis,
                Margin = new Thickness(0, 3, 0, 0)
            };
            stack.Children.Add(meta);

            card.Child = stack;
            _pathGrid.Children.Add(card);
        }
    }

    private static string BadgeText(LumenTransportStatus t)
    {
        if (t.IsActive) return "命中";
        return t.State switch
        {
            "ready" => "就绪",
            "standby" => "待命",
            "logged_out" => "待登录",
            _ => t.Available ? "可用" : "不可达"
        };
    }
}
