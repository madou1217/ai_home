using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.IO;
using System.IO.Compression;
using System.Linq;
using System.Text;
using System.Threading;
using System.Threading.Tasks;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Documents;
using System.Windows.Input;
using System.Windows.Media;

namespace AihLumenClipboard.V15;

// MARK: - V15 Additional Native Renderers Registered into LumenPreviewRegistry (ZIP, Folder, CSV)

/// <summary>
/// Idempotently registers native WPF ZIP, Folder, and CSV renderers into <see cref="LumenPreviewRegistry.Shared"/>
/// so Quick Look covers all 11 V15 content formats (PDF / Office / ZIP / URL / Folder / Media / Code / CSV / Text / Color / Image)
/// with genuine cancellable async parsing and clean Teardown().
/// </summary>
internal static class V15WinQuickLookRendererBootstrap
{
    private static int _registered;

    public static void EnsureRegistered()
    {
        if (Interlocked.Exchange(ref _registered, 1) != 0) return;
        LumenPreviewRegistry.Shared.Register(new V15WinFolderPreviewRenderer());
        LumenPreviewRegistry.Shared.Register(new V15WinZipPreviewRenderer());
        LumenPreviewRegistry.Shared.Register(new V15WinCsvPreviewRenderer());
    }

    internal static string? ResolveCandidatePath(LumenPreviewItem item)
    {
        if (!string.IsNullOrWhiteSpace(item.LocalPath)) return item.LocalPath.Trim();
        var primary = item.ClipboardItem?.PrimaryFilePath;
        return string.IsNullOrWhiteSpace(primary) ? null : primary.Trim();
    }

    internal static bool IsFolderItem(LumenPreviewItem item)
    {
        var path = ResolveCandidatePath(item);
        if (string.IsNullOrEmpty(path)) return false;
        return path.EndsWith('\\') || path.EndsWith('/') || Directory.Exists(path);
    }

    internal static bool IsZipItem(LumenPreviewItem item)
    {
        var path = ResolveCandidatePath(item);
        if (string.IsNullOrEmpty(path)) return false;
        return string.Equals(System.IO.Path.GetExtension(path), ".zip", StringComparison.OrdinalIgnoreCase);
    }

    internal static bool IsCsvItem(LumenPreviewItem item)
    {
        var path = ResolveCandidatePath(item);
        if (string.IsNullOrEmpty(path)) return false;
        var ext = System.IO.Path.GetExtension(path);
        return string.Equals(ext, ".csv", StringComparison.OrdinalIgnoreCase)
            || string.Equals(ext, ".tsv", StringComparison.OrdinalIgnoreCase);
    }
}

// MARK: - 1. Native ZIP Archive Preview Renderer (Priority 85)

internal sealed class V15WinZipPreviewRenderer : IPreviewRenderer
{
    public string RendererId => "v15.wpf.zip";
    public int Priority => 85;
    public bool CanRender(LumenPreviewItem item) => V15WinQuickLookRendererBootstrap.IsZipItem(item);
    public IPreviewRendererView CreateView(LumenPreviewItem item, LumenPreviewContext ctx)
        => new V15WinZipPreviewView(ctx.Palette.IsDark);
}

internal sealed class V15WinZipPreviewView : LumenPreviewRendererViewBase
{
    private sealed record ZipRowInfo(string FullName, bool IsDirectory, long UncompressedBytes, long CompressedBytes);

    private readonly TextBlock _summaryText = new();
    private readonly StackPanel _entriesStack = new();
    private readonly Border _memberPreviewPane = new();
    private readonly TextBlock _memberHeader = new();
    private readonly TextBox _memberTextBox = new();
    private CancellationTokenSource? _cts;
    private string? _zipPath;
    private bool _isDark;

    public V15WinZipPreviewView(bool isDark)
    {
        _isDark = isDark;
        Background = Brushes.Transparent;

        RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });
        RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });

        _summaryText.FontFamily = V15WinTokens.Typography.UiFont;
        _summaryText.FontSize = 11.5;
        _summaryText.FontWeight = FontWeights.Medium;
        _summaryText.Margin = new Thickness(2, 0, 2, 10);
        Typography.SetNumeralAlignment(_summaryText, FontNumeralAlignment.Tabular);
        SetRow(_summaryText, 0);
        Children.Add(_summaryText);

        var scroll = new ScrollViewer
        {
            VerticalScrollBarVisibility = ScrollBarVisibility.Auto,
            HorizontalScrollBarVisibility = ScrollBarVisibility.Disabled,
            Background = Brushes.Transparent,
            BorderThickness = new Thickness(0),
            Content = _entriesStack
        };
        _entriesStack.Orientation = Orientation.Vertical;
        SetRow(scroll, 1);
        Children.Add(scroll);

        // Optional inline text preview when user clicks a text entry inside the archive
        var previewGrid = new Grid();
        previewGrid.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        previewGrid.RowDefinitions.Add(new RowDefinition { Height = new GridLength(120) });

        _memberHeader.FontFamily = V15WinTokens.Typography.MonoFont;
        _memberHeader.FontSize = 11;
        _memberHeader.Margin = new Thickness(0, 0, 0, 6);
        _memberHeader.TextTrimming = TextTrimming.CharacterEllipsis;
        SetRow(_memberHeader, 0);
        previewGrid.Children.Add(_memberHeader);

        _memberTextBox.IsReadOnly = true;
        _memberTextBox.BorderThickness = new Thickness(0);
        _memberTextBox.Background = Brushes.Transparent;
        _memberTextBox.FontFamily = V15WinTokens.Typography.MonoFont;
        _memberTextBox.FontSize = 11.5;
        _memberTextBox.TextWrapping = TextWrapping.NoWrap;
        _memberTextBox.VerticalScrollBarVisibility = ScrollBarVisibility.Auto;
        _memberTextBox.HorizontalScrollBarVisibility = ScrollBarVisibility.Auto;
        SetRow(_memberTextBox, 1);
        previewGrid.Children.Add(_memberTextBox);

        _memberPreviewPane.CornerRadius = new CornerRadius(8);
        _memberPreviewPane.BorderThickness = new Thickness(1);
        _memberPreviewPane.Padding = new Thickness(10, 8, 10, 8);
        _memberPreviewPane.Margin = new Thickness(0, 10, 0, 0);
        _memberPreviewPane.Visibility = Visibility.Collapsed;
        _memberPreviewPane.Child = previewGrid;
        SetRow(_memberPreviewPane, 2);
        Children.Add(_memberPreviewPane);

        ApplyV15Colors();
    }

    public override void Load(LumenPreviewItem item, LumenPreviewContext ctx)
    {
        base.Load(item, ctx);
        CancelPending();
        _isDark = ctx.Palette.IsDark;
        ApplyV15Colors();

        var gen = NextGeneration();
        _entriesStack.Children.Clear();
        _memberPreviewPane.Visibility = Visibility.Collapsed;
        _memberTextBox.Text = string.Empty;
        _zipPath = V15WinQuickLookRendererBootstrap.ResolveCandidatePath(item);

        if (string.IsNullOrEmpty(_zipPath) || !File.Exists(_zipPath))
        {
            _summaryText.Text = "ZIP 压缩包（本地文件不存在或尚未同步）";
            return;
        }

        _summaryText.Text = "正在解析 ZIP 目录…";
        _cts = new CancellationTokenSource();
        var token = _cts.Token;
        var path = _zipPath;
        _ = Task.Run(() => ParseZipEntries(path, token), token).ContinueWith(t =>
        {
            if (token.IsCancellationRequested) return;
            LumenWpfHost.RunOnUi(() =>
            {
                if (!IsCurrentGeneration(gen) || token.IsCancellationRequested) return;
                if (t.IsFaulted)
                {
                    _summaryText.Text = $"无法读取 ZIP：{t.Exception?.GetBaseException().Message ?? "格式无效或已加密"}";
                    return;
                }
                var (rows, totalCount, totalUncompressed) = t.Result;
                RenderEntries(rows, totalCount, totalUncompressed);
            });
        }, TaskScheduler.Default);
    }

    public override void ApplyTheme(LumenPalette palette)
    {
        _isDark = palette.IsDark;
        ApplyV15Colors();
    }

    public override void Teardown()
    {
        base.Teardown();
        CancelPending();
        _entriesStack.Children.Clear();
        _memberTextBox.Text = string.Empty;
    }

    private void CancelPending()
    {
        try { _cts?.Cancel(); } catch { }
        try { _cts?.Dispose(); } catch { }
        _cts = null;
    }

    private void ApplyV15Colors()
    {
        var p = V15WinLibTokens.Palette(_isDark);
        _summaryText.Foreground = V15WinColor.Brush(p.Muted);
        _memberPreviewPane.Background = V15WinColor.Brush(p.Bg);
        _memberPreviewPane.BorderBrush = V15WinColor.Brush(p.Line);
        _memberHeader.Foreground = V15WinColor.Brush(p.Accent);
        _memberTextBox.Foreground = V15WinColor.Brush(p.Ink);
    }

    private static (List<ZipRowInfo> Rows, int TotalCount, long TotalUncompressed) ParseZipEntries(string path, CancellationToken ct)
    {
        const int maxRows = 200;
        var rows = new List<ZipRowInfo>();
        long totalBytes = 0;
        using var archive = ZipFile.OpenRead(path);
        var totalCount = archive.Entries.Count;
        foreach (var entry in archive.Entries)
        {
            ct.ThrowIfCancellationRequested();
            totalBytes += Math.Max(0L, entry.Length);
            if (rows.Count < maxRows)
            {
                var isDir = entry.FullName.EndsWith('/') || entry.FullName.EndsWith('\\');
                rows.Add(new ZipRowInfo(entry.FullName, isDir, entry.Length, entry.CompressedLength));
            }
        }
        return (rows, totalCount, totalBytes);
    }

    private void RenderEntries(List<ZipRowInfo> rows, int totalCount, long totalUncompressed)
    {
        var p = V15WinLibTokens.Palette(_isDark);
        _entriesStack.Children.Clear();
        var truncatedNote = totalCount > rows.Count ? $"（显示前 {rows.Count} 项）" : string.Empty;
        _summaryText.Text = $"ZIP 压缩包 · 共 {totalCount} 项 · 解压后 {LumenFormatters.ByteCount(totalUncompressed)}{truncatedNote}";

        foreach (var row in rows)
        {
            var itemBorder = new Border
            {
                CornerRadius = new CornerRadius(6),
                Padding = new Thickness(8, 5, 8, 5),
                Margin = new Thickness(0, 1, 0, 1),
                Background = Brushes.Transparent,
                Cursor = row.IsDirectory ? Cursors.Arrow : Cursors.Hand
            };
            var g = new Grid();
            g.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(16) });
            g.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(8) });
            g.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star), MinWidth = 0 });
            g.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });

            var identity = V15WinContentIdentityRegistry.Shared.ResolveFilePath(row.FullName);
            var icon = new Image
            {
                Width = 14,
                Height = 14,
                Source = V15WinGlyphs.IdentityImage(identity, _isDark),
                VerticalAlignment = VerticalAlignment.Center
            };
            SetColumn(icon, 0);
            g.Children.Add(icon);

            var nameTb = new TextBlock
            {
                Text = row.FullName,
                FontFamily = V15WinTokens.Typography.MonoFont,
                FontSize = 11.5,
                Foreground = V15WinColor.Brush(p.Ink),
                VerticalAlignment = VerticalAlignment.Center,
                TextTrimming = TextTrimming.CharacterEllipsis
            };
            SetColumn(nameTb, 2);
            g.Children.Add(nameTb);

            var sizeTb = new TextBlock
            {
                Text = row.IsDirectory ? "目录" : LumenFormatters.ByteCount(row.UncompressedBytes),
                FontFamily = V15WinTokens.Typography.UiFont,
                FontSize = 11.0,
                Foreground = V15WinColor.Brush(p.Muted),
                Margin = new Thickness(10, 0, 0, 0),
                VerticalAlignment = VerticalAlignment.Center
            };
            Typography.SetNumeralAlignment(sizeTb, FontNumeralAlignment.Tabular);
            SetColumn(sizeTb, 3);
            g.Children.Add(sizeTb);

            itemBorder.Child = g;
            if (!row.IsDirectory)
            {
                var captured = row;
                itemBorder.MouseEnter += (_, _) => itemBorder.Background = V15WinColor.Brush(p.RowHoverBg);
                itemBorder.MouseLeave += (_, _) => itemBorder.Background = Brushes.Transparent;
                itemBorder.MouseLeftButtonUp += (_, e) =>
                {
                    TryInspectZipMember(captured);
                    e.Handled = true;
                };
            }
            _entriesStack.Children.Add(itemBorder);
        }
    }

    private void TryInspectZipMember(ZipRowInfo row)
    {
        if (string.IsNullOrEmpty(_zipPath) || !File.Exists(_zipPath)) return;
        var ext = System.IO.Path.GetExtension(row.FullName).TrimStart('.').ToLowerInvariant();
        if (row.UncompressedBytes > 256 * 1024)
        {
            _memberHeader.Text = $"{row.FullName}（超过 256 KB，跳过内联文本预览）";
            _memberTextBox.Text = string.Empty;
            _memberPreviewPane.Visibility = Visibility.Visible;
            return;
        }
        try
        {
            using var archive = ZipFile.OpenRead(_zipPath);
            var entry = archive.GetEntry(row.FullName);
            if (entry is null) return;
            using var stream = entry.Open();
            using var ms = new MemoryStream();
            var buf = new byte[8192];
            int read;
            while ((read = stream.Read(buf, 0, buf.Length)) > 0 && ms.Length < 64 * 1024)
            {
                ms.Write(buf, 0, read);
            }
            var bytes = ms.ToArray();
            var isBinary = bytes.Take(512).Any(b => b == 0);
            _memberHeader.Text = row.FullName;
            _memberTextBox.Text = isBinary
                ? $"二进制文件（{ext.ToUpperInvariant()} · {LumenFormatters.ByteCount(row.UncompressedBytes)}）"
                : Encoding.UTF8.GetString(bytes);
            _memberPreviewPane.Visibility = Visibility.Visible;
        }
        catch (Exception ex)
        {
            _memberHeader.Text = row.FullName;
            _memberTextBox.Text = $"无法读取条目（可能受密码保护）：{ex.Message}";
            _memberPreviewPane.Visibility = Visibility.Visible;
        }
    }
}

// MARK: - 2. Native Folder Directory Preview Renderer (Priority 85)

internal sealed class V15WinFolderPreviewRenderer : IPreviewRenderer
{
    public string RendererId => "v15.wpf.folder";
    public int Priority => 85;
    public bool CanRender(LumenPreviewItem item) => V15WinQuickLookRendererBootstrap.IsFolderItem(item);
    public IPreviewRendererView CreateView(LumenPreviewItem item, LumenPreviewContext ctx)
        => new V15WinFolderPreviewView(ctx.Palette.IsDark);
}

internal sealed class V15WinFolderPreviewView : LumenPreviewRendererViewBase
{
    private sealed record FolderChild(string Name, string FullPath, bool IsDirectory, long ByteSize);

    private readonly TextBlock _summaryText = new();
    private readonly Border _openExplorerBtn = new();
    private readonly StackPanel _listStack = new();
    private CancellationTokenSource? _cts;
    private string? _folderPath;
    private bool _isDark;

    public V15WinFolderPreviewView(bool isDark)
    {
        _isDark = isDark;
        Background = Brushes.Transparent;

        RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });

        var head = new Grid { Margin = new Thickness(2, 0, 2, 10) };
        head.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star), MinWidth = 0 });
        head.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });

        _summaryText.FontFamily = V15WinTokens.Typography.UiFont;
        _summaryText.FontSize = 11.5;
        _summaryText.FontWeight = FontWeights.Medium;
        _summaryText.VerticalAlignment = VerticalAlignment.Center;
        _summaryText.TextTrimming = TextTrimming.CharacterEllipsis;
        Typography.SetNumeralAlignment(_summaryText, FontNumeralAlignment.Tabular);
        SetColumn(_summaryText, 0);
        head.Children.Add(_summaryText);

        _openExplorerBtn.CornerRadius = new CornerRadius(7);
        _openExplorerBtn.BorderThickness = new Thickness(1);
        _openExplorerBtn.Padding = new Thickness(10, 4, 10, 4);
        _openExplorerBtn.Margin = new Thickness(8, 0, 0, 0);
        _openExplorerBtn.Cursor = Cursors.Hand;
        _openExplorerBtn.Child = new TextBlock
        {
            Text = "在资源管理器中打开",
            FontFamily = V15WinTokens.Typography.UiFont,
            FontSize = 11.0,
            FontWeight = FontWeights.Medium
        };
        _openExplorerBtn.MouseLeftButtonUp += (_, e) => { OpenInExplorer(_folderPath); e.Handled = true; };
        SetColumn(_openExplorerBtn, 1);
        head.Children.Add(_openExplorerBtn);

        SetRow(head, 0);
        Children.Add(head);

        var scroll = new ScrollViewer
        {
            VerticalScrollBarVisibility = ScrollBarVisibility.Auto,
            HorizontalScrollBarVisibility = ScrollBarVisibility.Disabled,
            Background = Brushes.Transparent,
            BorderThickness = new Thickness(0),
            Content = _listStack
        };
        _listStack.Orientation = Orientation.Vertical;
        SetRow(scroll, 1);
        Children.Add(scroll);

        ApplyV15Colors();
    }

    public override void Load(LumenPreviewItem item, LumenPreviewContext ctx)
    {
        base.Load(item, ctx);
        CancelPending();
        _isDark = ctx.Palette.IsDark;
        ApplyV15Colors();

        var gen = NextGeneration();
        _listStack.Children.Clear();
        _folderPath = V15WinQuickLookRendererBootstrap.ResolveCandidatePath(item);

        if (string.IsNullOrEmpty(_folderPath) || !Directory.Exists(_folderPath))
        {
            _summaryText.Text = "文件夹不存在或已移动";
            _openExplorerBtn.Visibility = Visibility.Collapsed;
            return;
        }

        _openExplorerBtn.Visibility = Visibility.Visible;
        _summaryText.Text = "正在读取文件夹内容…";
        _cts = new CancellationTokenSource();
        var token = _cts.Token;
        var path = _folderPath;
        _ = Task.Run(() => ScanDirectory(path, token), token).ContinueWith(t =>
        {
            if (token.IsCancellationRequested) return;
            LumenWpfHost.RunOnUi(() =>
            {
                if (!IsCurrentGeneration(gen) || token.IsCancellationRequested) return;
                if (t.IsFaulted)
                {
                    _summaryText.Text = $"无法读取目录：{t.Exception?.GetBaseException().Message ?? "无访问权限"}";
                    return;
                }
                var (children, dirCount, fileCount) = t.Result;
                RenderChildren(children, dirCount, fileCount);
            });
        }, TaskScheduler.Default);
    }

    public override void ApplyTheme(LumenPalette palette)
    {
        _isDark = palette.IsDark;
        ApplyV15Colors();
    }

    public override void Teardown()
    {
        base.Teardown();
        CancelPending();
        _listStack.Children.Clear();
    }

    private void CancelPending()
    {
        try { _cts?.Cancel(); } catch { }
        try { _cts?.Dispose(); } catch { }
        _cts = null;
    }

    private void ApplyV15Colors()
    {
        var p = V15WinLibTokens.Palette(_isDark);
        _summaryText.Foreground = V15WinColor.Brush(p.Muted);
        _openExplorerBtn.Background = V15WinColor.Brush(p.Bg);
        _openExplorerBtn.BorderBrush = V15WinColor.Brush(p.Line);
        if (_openExplorerBtn.Child is TextBlock tb) tb.Foreground = V15WinColor.Brush(p.Ink);
    }

    private static (List<FolderChild> Children, int DirCount, int FileCount) ScanDirectory(string path, CancellationToken ct)
    {
        const int maxItems = 200;
        var dirs = new List<FolderChild>();
        var files = new List<FolderChild>();
        var dirCount = 0;
        var fileCount = 0;

        foreach (var d in Directory.EnumerateDirectories(path))
        {
            ct.ThrowIfCancellationRequested();
            dirCount++;
            if (dirs.Count < maxItems)
            {
                dirs.Add(new FolderChild(System.IO.Path.GetFileName(d), d, true, 0));
            }
        }
        foreach (var f in Directory.EnumerateFiles(path))
        {
            ct.ThrowIfCancellationRequested();
            fileCount++;
            if (dirs.Count + files.Count < maxItems)
            {
                long len = 0;
                try { len = new FileInfo(f).Length; } catch { }
                files.Add(new FolderChild(System.IO.Path.GetFileName(f), f, false, len));
            }
        }

        dirs.Sort((a, b) => StringComparer.CurrentCultureIgnoreCase.Compare(a.Name, b.Name));
        files.Sort((a, b) => StringComparer.CurrentCultureIgnoreCase.Compare(a.Name, b.Name));
        var combined = new List<FolderChild>(dirs.Count + files.Count);
        combined.AddRange(dirs);
        combined.AddRange(files);
        return (combined, dirCount, fileCount);
    }

    private void RenderChildren(List<FolderChild> items, int dirCount, int fileCount)
    {
        var p = V15WinLibTokens.Palette(_isDark);
        _listStack.Children.Clear();
        _summaryText.Text = $"文件夹 · {dirCount} 个子文件夹 · {fileCount} 个文件";

        if (items.Count == 0)
        {
            _listStack.Children.Add(new TextBlock
            {
                Text = "空文件夹",
                FontFamily = V15WinTokens.Typography.UiFont,
                FontSize = 12,
                Foreground = V15WinColor.Brush(p.Muted),
                HorizontalAlignment = HorizontalAlignment.Center,
                Margin = new Thickness(0, 28, 0, 0)
            });
            return;
        }

        foreach (var child in items)
        {
            var row = new Border
            {
                CornerRadius = new CornerRadius(6),
                Padding = new Thickness(8, 5, 8, 5),
                Margin = new Thickness(0, 1, 0, 1),
                Background = Brushes.Transparent,
                Cursor = Cursors.Hand
            };
            var g = new Grid();
            g.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(16) });
            g.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(8) });
            g.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star), MinWidth = 0 });
            g.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });

            var identity = V15WinContentIdentityRegistry.Shared.ResolveFilePath(child.IsDirectory ? child.FullPath + "\\" : child.FullPath);
            var icon = new Image
            {
                Width = 14,
                Height = 14,
                Source = V15WinGlyphs.IdentityImage(identity, _isDark),
                VerticalAlignment = VerticalAlignment.Center
            };
            SetColumn(icon, 0);
            g.Children.Add(icon);

            var nameTb = new TextBlock
            {
                Text = child.Name,
                FontFamily = V15WinTokens.Typography.UiFont,
                FontSize = 12.0,
                Foreground = V15WinColor.Brush(p.Ink),
                VerticalAlignment = VerticalAlignment.Center,
                TextTrimming = TextTrimming.CharacterEllipsis
            };
            SetColumn(nameTb, 2);
            g.Children.Add(nameTb);

            var sizeTb = new TextBlock
            {
                Text = child.IsDirectory ? "文件夹" : LumenFormatters.ByteCount(child.ByteSize),
                FontFamily = V15WinTokens.Typography.UiFont,
                FontSize = 11.0,
                Foreground = V15WinColor.Brush(p.Muted),
                Margin = new Thickness(10, 0, 0, 0),
                VerticalAlignment = VerticalAlignment.Center
            };
            Typography.SetNumeralAlignment(sizeTb, FontNumeralAlignment.Tabular);
            SetColumn(sizeTb, 3);
            g.Children.Add(sizeTb);

            row.Child = g;
            var targetPath = child.FullPath;
            row.MouseEnter += (_, _) => row.Background = V15WinColor.Brush(p.RowHoverBg);
            row.MouseLeave += (_, _) => row.Background = Brushes.Transparent;
            row.MouseLeftButtonDown += (_, e) =>
            {
                if (e.ClickCount >= 2)
                {
                    OpenInExplorer(targetPath);
                    e.Handled = true;
                }
            };
            _listStack.Children.Add(row);
        }
    }

    private static void OpenInExplorer(string? path)
    {
        if (string.IsNullOrWhiteSpace(path)) return;
        try
        {
            if (Directory.Exists(path))
            {
                Process.Start(new ProcessStartInfo("explorer.exe", $"\"{path}\"") { UseShellExecute = true });
            }
            else if (File.Exists(path))
            {
                Process.Start(new ProcessStartInfo("explorer.exe", $"/select,\"{path}\"") { UseShellExecute = true });
            }
        }
        catch { }
    }
}

// MARK: - 3. Native CSV / TSV Table Preview Renderer (Priority 85)

internal sealed class V15WinCsvPreviewRenderer : IPreviewRenderer
{
    public string RendererId => "v15.wpf.csv";
    public int Priority => 85;
    public bool CanRender(LumenPreviewItem item) => V15WinQuickLookRendererBootstrap.IsCsvItem(item);
    public IPreviewRendererView CreateView(LumenPreviewItem item, LumenPreviewContext ctx)
        => new V15WinCsvPreviewView(ctx.Palette.IsDark);
}

internal sealed class V15WinCsvPreviewView : LumenPreviewRendererViewBase
{
    private readonly TextBlock _summaryText = new();
    private readonly ScrollViewer _tableScroll = new();
    private CancellationTokenSource? _cts;
    private bool _isDark;

    public V15WinCsvPreviewView(bool isDark)
    {
        _isDark = isDark;
        Background = Brushes.Transparent;

        RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });

        _summaryText.FontFamily = V15WinTokens.Typography.UiFont;
        _summaryText.FontSize = 11.5;
        _summaryText.FontWeight = FontWeights.Medium;
        _summaryText.Margin = new Thickness(2, 0, 2, 10);
        Typography.SetNumeralAlignment(_summaryText, FontNumeralAlignment.Tabular);
        SetRow(_summaryText, 0);
        Children.Add(_summaryText);

        _tableScroll.VerticalScrollBarVisibility = ScrollBarVisibility.Auto;
        _tableScroll.HorizontalScrollBarVisibility = ScrollBarVisibility.Auto;
        _tableScroll.Background = Brushes.Transparent;
        _tableScroll.BorderThickness = new Thickness(0);
        SetRow(_tableScroll, 1);
        Children.Add(_tableScroll);

        ApplyV15Colors();
    }

    public override void Load(LumenPreviewItem item, LumenPreviewContext ctx)
    {
        base.Load(item, ctx);
        CancelPending();
        _isDark = ctx.Palette.IsDark;
        ApplyV15Colors();

        var gen = NextGeneration();
        _tableScroll.Content = null;
        var path = V15WinQuickLookRendererBootstrap.ResolveCandidatePath(item);
        if (string.IsNullOrEmpty(path) || !File.Exists(path))
        {
            _summaryText.Text = "CSV 文件不存在或尚未同步";
            return;
        }

        _summaryText.Text = "正在解析表格…";
        _cts = new CancellationTokenSource();
        var token = _cts.Token;
        var sep = string.Equals(System.IO.Path.GetExtension(path), ".tsv", StringComparison.OrdinalIgnoreCase) ? '\t' : ',';
        _ = Task.Run(() => ParseDelimited(path, sep, token), token).ContinueWith(t =>
        {
            if (token.IsCancellationRequested) return;
            LumenWpfHost.RunOnUi(() =>
            {
                if (!IsCurrentGeneration(gen) || token.IsCancellationRequested) return;
                if (t.IsFaulted)
                {
                    _summaryText.Text = $"无法解析表格：{t.Exception?.GetBaseException().Message ?? "格式无效"}";
                    return;
                }
                var (rows, totalRows, colCount) = t.Result;
                RenderTable(rows, totalRows, colCount);
            });
        }, TaskScheduler.Default);
    }

    public override void ApplyTheme(LumenPalette palette)
    {
        _isDark = palette.IsDark;
        ApplyV15Colors();
    }

    public override void Teardown()
    {
        base.Teardown();
        CancelPending();
        _tableScroll.Content = null;
    }

    private void CancelPending()
    {
        try { _cts?.Cancel(); } catch { }
        try { _cts?.Dispose(); } catch { }
        _cts = null;
    }

    private void ApplyV15Colors()
    {
        var p = V15WinLibTokens.Palette(_isDark);
        _summaryText.Foreground = V15WinColor.Brush(p.Muted);
    }

    private static (List<List<string>> Rows, int TotalRows, int ColCount) ParseDelimited(string path, char sep, CancellationToken ct)
    {
        const int maxRows = 150;
        const int maxCols = 24;
        var rows = new List<List<string>>();
        var totalRows = 0;
        var colCount = 0;

        using var reader = new StreamReader(path, Encoding.UTF8, detectEncodingFromByteOrderMarks: true);
        while (reader.ReadLine() is { } line)
        {
            ct.ThrowIfCancellationRequested();
            totalRows++;
            if (rows.Count >= maxRows) continue;
            var cols = SplitCsvLine(line, sep, maxCols);
            if (cols.Count > colCount) colCount = cols.Count;
            rows.Add(cols);
        }
        return (rows, totalRows, colCount);
    }

    private static List<string> SplitCsvLine(string line, char sep, int maxCols)
    {
        var cells = new List<string>();
        var sb = new StringBuilder();
        var inQuotes = false;
        for (var i = 0; i < line.Length; i++)
        {
            var ch = line[i];
            if (inQuotes)
            {
                if (ch == '"')
                {
                    if (i + 1 < line.Length && line[i + 1] == '"') { sb.Append('"'); i++; }
                    else inQuotes = false;
                }
                else sb.Append(ch);
            }
            else if (ch == '"') inQuotes = true;
            else if (ch == sep)
            {
                cells.Add(sb.ToString().Trim());
                sb.Clear();
                if (cells.Count >= maxCols) return cells;
            }
            else sb.Append(ch);
        }
        cells.Add(sb.ToString().Trim());
        return cells;
    }

    private void RenderTable(List<List<string>> rows, int totalRows, int colCount)
    {
        var p = V15WinLibTokens.Palette(_isDark);
        var truncNote = totalRows > rows.Count ? $"（显示前 {rows.Count} 行）" : string.Empty;
        _summaryText.Text = $"CSV 表格 · {totalRows} 行 × {colCount} 列{truncNote}";

        if (rows.Count == 0 || colCount == 0)
        {
            _tableScroll.Content = new TextBlock
            {
                Text = "空表格",
                FontFamily = V15WinTokens.Typography.UiFont,
                FontSize = 12,
                Foreground = V15WinColor.Brush(p.Muted),
                Margin = new Thickness(8, 24, 8, 0)
            };
            return;
        }

        var grid = new Grid();
        for (var c = 0; c < colCount; c++) grid.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        for (var r = 0; r < rows.Count; r++) grid.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });

        for (var r = 0; r < rows.Count; r++)
        {
            var isHeader = r == 0;
            var rowBg = isHeader
                ? V15WinColor.Brush(p.Panel)
                : (r % 2 == 0 ? V15WinColor.Brush(V15WinColor.WithAlpha(p.Bg, 0.55)) : Brushes.Transparent);
            var cols = rows[r];
            for (var c = 0; c < colCount; c++)
            {
                var cellText = c < cols.Count ? cols[c] : string.Empty;
                var cell = new Border
                {
                    Background = rowBg,
                    BorderBrush = V15WinColor.Brush(p.Line),
                    BorderThickness = new Thickness(0, 0, 1, 1),
                    Padding = new Thickness(10, 6, 10, 6),
                    MaxWidth = 220,
                    Child = new TextBlock
                    {
                        Text = cellText,
                        FontFamily = V15WinTokens.Typography.UiFont,
                        FontSize = 11.5,
                        FontWeight = isHeader ? FontWeights.SemiBold : FontWeights.Normal,
                        Foreground = V15WinColor.Brush(p.Ink),
                        TextTrimming = TextTrimming.CharacterEllipsis
                    }
                };
                SetRow(cell, r);
                SetColumn(cell, c);
                grid.Children.Add(cell);
            }
        }

        _tableScroll.Content = new Border
        {
            CornerRadius = new CornerRadius(8),
            BorderBrush = V15WinColor.Brush(p.Line),
            BorderThickness = new Thickness(1, 1, 0, 0),
            ClipToBounds = true,
            Child = grid
        };
    }
}
