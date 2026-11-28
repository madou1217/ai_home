using System;
using System.Collections.Concurrent;
using System.Globalization;
using System.Windows;
using System.Windows.Media;

namespace AihLumenClipboard.V15;

// MARK: - V15 Operation & Semantic Content Glyphs (Pure Vector 24×24 Optical Grid)

public enum V15WinActionGlyph
{
    CloseX,      // V15 `paths.remove`: M7.25 7.25 16.75 16.75 M16.75 7.25 7.25 16.75
    Pin,         // V11 `paths.pin`
    Check,       // `paths.check`
    External,    // V10 link external arrow
    Play,        // video play triangle
    Lock,        // encrypted archive lock
    More,        // unknown source fallback
    Logo,        // Lumen brand mark
    Copy,        // `paths.copy`
    Trash,       // `paths.trash`
    Edit,        // `paths.edit`
    Search,      // `paths.search`
    Plus,        // `paths.plus`
    List,        // `paths.list`
    Grid,        // `paths.grid`
    Clock,       // `paths.clock`
    Settings,    // `paths.settings`
    Sun,         // `paths.sun`
    Moon,        // `paths.moon`
    Expand,      // preview / maximize
    Restore,     // unmaximize
    Left,        // previous
    Right,       // next
    ZoomIn,
    ZoomOut,
    Sidebar,     // pane toggle left
    Inspector    // pane toggle right
}

/// <summary>
/// Pure WPF vector DrawingImage / Geometry glyph renderer for Paste Lumen V15.
/// Every path follows the exact 24×24 SVG optical grid from docs/design/v15/paste-lumen-v15.html
/// (`paths`, `v14Type`, `v14Shapes`, `v14Lang`) and scales crisply at 100%/125%/150%/200% DPI.
/// </summary>
public static class V15WinGlyphs
{
    private static readonly ConcurrentDictionary<string, DrawingImage> Cache = new(StringComparer.Ordinal);
    private static readonly Typeface MonogramTypeface = new(
        V15WinTokens.Typography.UiFont,
        FontStyles.Normal,
        FontWeights.Bold,
        FontStretches.Normal);

    // MARK: Direct Geometry for GPU-Animated Close X Path

    /// <summary>
    /// Exact V15 Close X geometry in top-down DIP space of size × size.
    /// Source: README-Lumen-V15.md §19.1 (`M7.25 7.25 16.75 16.75 M16.75 7.25 7.25 16.75`),
    /// paste-lumen-v15.html line 194 (`13 × 13`, `stroke-width: 1.9`, `stroke-linecap: round`).
    /// </summary>
    public static Geometry CreateCloseXGeometry(double size)
    {
        var s = size / 24.0;
        var g = new StreamGeometry();
        using (var ctx = g.Open())
        {
            ctx.BeginFigure(new Point(7.25 * s, 7.25 * s), false, false);
            ctx.LineTo(new Point(16.75 * s, 16.75 * s), true, false);
            ctx.BeginFigure(new Point(16.75 * s, 7.25 * s), false, false);
            ctx.LineTo(new Point(7.25 * s, 16.75 * s), true, false);
        }
        g.Freeze();
        return g;
    }

    public static double CloseXStrokeThickness(double size)
        => V15WinTokens.Close.GlyphGridStrokeWidth * (size / 24.0);

    // MARK: Action Glyph DrawingImage

    public static DrawingImage ActionImage(V15WinActionGlyph glyph, Color color, double strokeWidth = 1.65)
    {
        var key = $"act:{(int)glyph}:{color.A}_{color.R}_{color.G}_{color.B}:{(int)Math.Round(strokeWidth * 100)}";
        return Cache.GetOrAdd(key, _ => BuildDrawingImage(dc => DrawAction(glyph, dc, color, strokeWidth)));
    }

    // MARK: Semantic Identity Glyph DrawingImage (§18.2)

    public static Color IdentityTintColor(V15WinContentIdentity identity, bool isDark)
        => identity.GetTintColor(isDark);

    public static DrawingImage IdentityImage(V15WinContentIdentity identity, bool isDark, Color? overrideColor = null)
    {
        var tint = overrideColor ?? identity.GetTintColor(isDark);
        var key = $"id:{identity.GlyphId}:{identity.Language ?? string.Empty}:{tint.A}_{tint.R}_{tint.G}_{tint.B}";
        return Cache.GetOrAdd(key, _ => BuildDrawingImage(dc => DrawIdentity(identity, dc, tint)));
    }

    private static DrawingImage BuildDrawingImage(Action<DrawingContext> render24x24)
    {
        var group = new DrawingGroup();
        using (var dc = group.Open())
        {
            // Invisible 24×24 bounding box guarantees optical centering and exact aspect preservation
            dc.DrawRectangle(Brushes.Transparent, null, new Rect(0, 0, 24, 24));
            render24x24(dc);
        }
        group.Freeze();
        var image = new DrawingImage(group);
        image.Freeze();
        return image;
    }

    private static Pen MakePen(Color color, double thickness)
    {
        var pen = new Pen(V15WinColor.Brush(color), thickness)
        {
            StartLineCap = PenLineCap.Round,
            EndLineCap = PenLineCap.Round,
            LineJoin = PenLineJoin.Round
        };
        pen.Freeze();
        return pen;
    }

    private static Geometry Parse(string pathData)
    {
        var g = Geometry.Parse(pathData);
        g.Freeze();
        return g;
    }

    // MARK: Action Paths (24×24 Grid)

    private static void DrawAction(V15WinActionGlyph glyph, DrawingContext dc, Color color, double strokeWidth)
    {
        var pen = MakePen(color, strokeWidth);
        var fill = V15WinColor.Brush(color);

        switch (glyph)
        {
            case V15WinActionGlyph.CloseX:
            {
                var closePen = MakePen(color, V15WinTokens.Close.GlyphGridStrokeWidth);
                dc.DrawLine(closePen, new Point(7.25, 7.25), new Point(16.75, 16.75));
                dc.DrawLine(closePen, new Point(16.75, 7.25), new Point(7.25, 16.75));
                break;
            }
            case V15WinActionGlyph.Pin:
                dc.DrawGeometry(null, pen, Parse("M 14.43,4.44 L 19.56,9.57 L 16.32,10.29 L 13.53,14.43 L 11.64,15.015 L 8.94,12.315 L 6.24,9.615 L 6.825,7.725 L 10.965,4.935 Z M 10.1,13.9 L 4.1,19.9"));
                break;
            case V15WinActionGlyph.Check:
                dc.DrawGeometry(null, pen, Parse("M 5,12 L 9,16 L 19,6"));
                break;
            case V15WinActionGlyph.External:
                dc.DrawGeometry(null, pen, Parse("M 14,5 H 19 V 10 M 19,5 L 10,14 M 17,13 V 18 A 1,1 0 0 1 16,19 H 6 A 1,1 0 0 1 5,18 V 8 A 1,1 0 0 1 6,7 H 11"));
                break;
            case V15WinActionGlyph.Play:
                dc.DrawGeometry(fill, null, Parse("M 9,7.5 L 17.5,12 L 9,16.5 Z"));
                break;
            case V15WinActionGlyph.Lock:
                dc.DrawRoundedRectangle(null, pen, new Rect(5, 11, 14, 9), 2, 2);
                dc.DrawGeometry(null, pen, Parse("M 8,11 V 8 A 4,4 0 0 1 16,8 V 11"));
                break;
            case V15WinActionGlyph.More:
                dc.DrawEllipse(fill, null, new Point(6, 12), 1.35, 1.35);
                dc.DrawEllipse(fill, null, new Point(12, 12), 1.35, 1.35);
                dc.DrawEllipse(fill, null, new Point(18, 12), 1.35, 1.35);
                break;
            case V15WinActionGlyph.Logo:
                dc.DrawGeometry(null, pen, Parse("M 4,13 C 5,8 9,5 13,5 C 18,5 21,8 21,11 C 21,16 16,19 11,19 C 8,19 6,18 6,16 C 6,13 10,11 13,11 C 15,11 17,12 17,14 M 5,17 L 3,20 M 16,5 L 19,3"));
                break;
            case V15WinActionGlyph.Copy:
                dc.DrawRoundedRectangle(null, pen, new Rect(8, 8, 12, 12), 2, 2);
                dc.DrawGeometry(null, pen, Parse("M 16,8 V 4 H 4 V 16 H 8"));
                break;
            case V15WinActionGlyph.Trash:
                dc.DrawGeometry(null, pen, Parse("M 4,7 H 20 M 9,7 V 4 H 15 V 7 M 6,7 L 7,20 H 17 L 18,7 M 10,11 V 16 M 14,11 V 16"));
                break;
            case V15WinActionGlyph.Edit:
                dc.DrawGeometry(null, pen, Parse("M 4,16 L 16,4 L 20,8 L 8,20 H 4 Z M 14,6 L 18,10"));
                break;
            case V15WinActionGlyph.Search:
                dc.DrawEllipse(null, pen, new Point(10.5, 10.5), 6.5, 6.5);
                dc.DrawLine(pen, new Point(16, 16), new Point(20, 20));
                break;
            case V15WinActionGlyph.Plus:
                dc.DrawLine(pen, new Point(12, 5), new Point(12, 19));
                dc.DrawLine(pen, new Point(5, 12), new Point(19, 12));
                break;
            case V15WinActionGlyph.List:
                dc.DrawLine(pen, new Point(5, 6), new Point(19, 6));
                dc.DrawLine(pen, new Point(5, 12), new Point(19, 12));
                dc.DrawLine(pen, new Point(5, 18), new Point(19, 18));
                break;
            case V15WinActionGlyph.Grid:
                dc.DrawRoundedRectangle(null, pen, new Rect(3.5, 3.5, 7, 7), 1.5, 1.5);
                dc.DrawRoundedRectangle(null, pen, new Rect(13.5, 3.5, 7, 7), 1.5, 1.5);
                dc.DrawRoundedRectangle(null, pen, new Rect(3.5, 13.5, 7, 7), 1.5, 1.5);
                dc.DrawRoundedRectangle(null, pen, new Rect(13.5, 13.5, 7, 7), 1.5, 1.5);
                break;
            case V15WinActionGlyph.Clock:
                dc.DrawEllipse(null, pen, new Point(12, 12), 8.5, 8.5);
                dc.DrawGeometry(null, pen, Parse("M 12,7 V 12 L 15,14"));
                break;
            case V15WinActionGlyph.Settings:
                dc.DrawEllipse(null, pen, new Point(12, 12), 3, 3);
                dc.DrawGeometry(null, pen, Parse("M 10,3 L 9,6 L 7,7 L 4,6.5 L 2,9.5 L 4,11.5 V 13.5 L 2,15.5 L 4,18.5 L 7,18 L 9,19 L 10,22 H 14 L 15,19 L 17,18 L 20,18.5 L 22,15.5 L 20,13.5 V 11.5 L 22,9.5 L 20,6.5 L 17,7 L 15,6 L 14,3 Z"));
                break;
            case V15WinActionGlyph.Sun:
                dc.DrawEllipse(null, pen, new Point(12, 12), 4, 4);
                dc.DrawGeometry(null, pen, Parse("M 12,2 V 4 M 12,20 V 22 M 2,12 H 4 M 20,12 H 22 M 5,5 L 7,7 M 17,17 L 19,19 M 5,19 L 7,17 M 17,7 L 19,5"));
                break;
            case V15WinActionGlyph.Moon:
                dc.DrawGeometry(null, pen, Parse("M 20,15 A 8.5,8.5 0 0 1 9,4 A 8.5,8.5 0 1 0 20,15 Z"));
                break;
            case V15WinActionGlyph.Expand:
                dc.DrawGeometry(null, pen, Parse("M 15,4 H 20 V 9 M 20,4 L 13.5,10.5 M 9,20 H 4 V 15 M 4,20 L 10.5,13.5"));
                break;
            case V15WinActionGlyph.Restore:
                dc.DrawGeometry(null, pen, Parse("M 14,10 H 20 M 14,10 V 4 M 20,4 L 14,10 M 10,14 H 4 M 10,14 V 20 M 4,20 L 10,14"));
                break;
            case V15WinActionGlyph.Left:
                dc.DrawGeometry(null, pen, Parse("M 15,6 L 9,12 L 15,18"));
                break;
            case V15WinActionGlyph.Right:
                dc.DrawGeometry(null, pen, Parse("M 9,6 L 15,12 L 9,18"));
                break;
            case V15WinActionGlyph.ZoomIn:
                dc.DrawEllipse(null, pen, new Point(10.5, 10.5), 6.5, 6.5);
                dc.DrawLine(pen, new Point(16, 16), new Point(20, 20));
                dc.DrawLine(pen, new Point(10.5, 7.5), new Point(10.5, 13.5));
                dc.DrawLine(pen, new Point(7.5, 10.5), new Point(13.5, 10.5));
                break;
            case V15WinActionGlyph.ZoomOut:
                dc.DrawEllipse(null, pen, new Point(10.5, 10.5), 6.5, 6.5);
                dc.DrawLine(pen, new Point(16, 16), new Point(20, 20));
                dc.DrawLine(pen, new Point(7.5, 10.5), new Point(13.5, 10.5));
                break;
            case V15WinActionGlyph.Sidebar:
                dc.DrawRoundedRectangle(null, pen, new Rect(3.5, 4.5, 17, 15), 2.5, 2.5);
                dc.DrawLine(pen, new Point(9.5, 4.5), new Point(9.5, 19.5));
                break;
            case V15WinActionGlyph.Inspector:
                dc.DrawRoundedRectangle(null, pen, new Rect(3.5, 4.5, 17, 15), 2.5, 2.5);
                dc.DrawLine(pen, new Point(14.5, 4.5), new Point(14.5, 19.5));
                break;
        }
    }

    // MARK: Semantic Identity Paths (24×24 Grid, §18.2)

    private static void DrawIdentity(V15WinContentIdentity identity, DrawingContext dc, Color color)
    {
        var pen = MakePen(color, 1.6); // paste-lumen-v15.html line 706 stroke-width="1.6"
        var fill = V15WinColor.Brush(color);

        if (identity.GlyphId.StartsWith("lang-", StringComparison.Ordinal))
        {
            DrawLanguageGlyph(identity.GlyphId[5..], dc, color, pen, fill);
            return;
        }

        switch (identity.GlyphId)
        {
            case "all":
                dc.DrawRoundedRectangle(null, pen, new Rect(3.5, 3.5, 7, 7), 1.5, 1.5);
                dc.DrawRoundedRectangle(null, pen, new Rect(13.5, 3.5, 7, 7), 1.5, 1.5);
                dc.DrawRoundedRectangle(null, pen, new Rect(3.5, 13.5, 7, 7), 1.5, 1.5);
                dc.DrawRoundedRectangle(null, pen, new Rect(13.5, 13.5, 7, 7), 1.5, 1.5);
                break;

            case "text":
                dc.DrawGeometry(null, pen, Parse("M 5,6 H 19 M 12,6 V 19 M 9,19 H 15 M 5,6 V 9 M 19,6 V 9"));
                break;

            case "image":
                dc.DrawRoundedRectangle(null, pen, new Rect(3.5, 4.5, 17, 15), 3, 3);
                dc.DrawEllipse(null, pen, new Point(9, 9), 1.4, 1.4);
                dc.DrawGeometry(null, pen, Parse("M 4,17 L 9,13 L 12,16 L 16,11 L 20,16"));
                break;

            case "color":
                dc.DrawGeometry(null, pen, Parse("M 12,3.7 C 15.4,8.5 18.6,11.3 18.6,14.7 A 6.6,6.6 0 1 1 5.4,14.7 C 5.4,11.3 8.6,8.5 12,3.7 Z M 8.3,15.5 C 8.3,17.0 9.3,18.0 10.8,18.2"));
                break;

            case "link":
                dc.DrawRoundedRectangle(null, pen, new Rect(3.5, 4, 17, 16), 4, 4);
                dc.DrawGeometry(null, pen, Parse("M 4,8.5 H 20 M 10,15.5 L 15,10.5 M 11,10.5 H 15 V 14.5"));
                dc.DrawEllipse(fill, null, new Point(6.5, 6.3), 0.7, 0.7);
                break;

            case "pdf":
                DrawFoldedPage(dc, pen);
                var ribbonPen = MakePen(color, 1.25);
                dc.DrawGeometry(null, ribbonPen, Parse("M 8.4,16.5 C 13.1,15.5 16.0,15.3 16.0,14.0 C 16.0,12.6 12.3,14.4 11.1,16.6 C 9.6,19.4 7.7,17.5 9.8,15.7 C 11.8,14.1 13.1,7.9 11.7,8.0 C 10.0,8.1 11.0,13.3 14.9,15.2"));
                break;

            case "doc":
                DrawFoldedPage(dc, pen);
                dc.DrawGeometry(null, pen, Parse("M 8.5,11 H 15.5 M 8.5,14 H 15.5 M 8.5,17 H 13.5"));
                break;

            case "sheet":
                DrawGridSheet(dc, pen, hasHeaderRule: false);
                break;

            case "csv":
                DrawGridSheet(dc, pen, hasHeaderRule: true);
                break;

            case "slides":
                dc.DrawRoundedRectangle(null, pen, new Rect(3.5, 4, 17, 13), 2, 2);
                dc.DrawGeometry(null, pen, Parse("M 12,17 V 21 M 8,21 H 16 M 7,13 L 10,10 L 13,12 L 17,7"));
                break;

            case "audio":
                dc.DrawGeometry(null, pen, Parse("M 9,17 V 6 L 19,4 V 15 M 9,9 L 19,7"));
                dc.DrawEllipse(null, pen, new Point(6.4, 17.5), 2.6, 2.0);
                dc.DrawEllipse(null, pen, new Point(16.4, 15.5), 2.6, 2.0);
                break;

            case "musicgroup":
                dc.DrawGeometry(null, pen, Parse("M 7,16 V 6 L 16,4 V 14 M 7,9 L 16,7 M 20,8 V 17 A 4,4 0 0 1 16,21 H 11"));
                dc.DrawEllipse(null, pen, new Point(4.8, 16.4), 2.2, 1.7);
                dc.DrawEllipse(null, pen, new Point(13.8, 14.4), 2.2, 1.7);
                break;

            case "video":
                dc.DrawRoundedRectangle(null, pen, new Rect(3.5, 5, 17, 14), 3, 3);
                dc.DrawGeometry(fill, null, Parse("M 10,9 L 15,12 L 10,15 Z"));
                break;

            case "batch":
                dc.DrawRoundedRectangle(null, pen, new Rect(7, 3.5, 13, 15), 2.5, 2.5);
                dc.DrawGeometry(null, pen, Parse("M 4,7 V 19 A 2,2 0 0 0 6,21 H 16 M 10,8 H 17 M 10,12 H 15"));
                break;

            case "archive":
                dc.DrawRoundedRectangle(null, pen, new Rect(4, 4, 16, 16), 3, 3);
                dc.DrawGeometry(null, pen, Parse("M 11,4 V 7 H 13 V 10 H 11 V 13 H 13 V 16"));
                dc.DrawRectangle(null, pen, new Rect(10, 16, 4, 2));
                break;

            case "folder":
                dc.DrawGeometry(null, pen, Parse("M 3.5,8 V 6.5 A 2,2 0 0 1 5.5,4.5 H 10.5 L 12.5,6.5 H 19 A 2,2 0 0 1 21,8.5 V 18 A 2,2 0 0 1 19,20 H 5.5 A 2,2 0 0 1 3.5,18 Z M 4,10 H 20"));
                break;

            case "font":
                dc.DrawGeometry(null, pen, Parse("M 4,19 L 10,5 L 16,19 M 6.5,14 H 13.5 M 17,13 H 21 M 19,13 V 19"));
                break;

            case "package":
                dc.DrawGeometry(null, pen, Parse("M 12,3 L 21,8 V 16 L 12,21 L 3,16 V 8 Z M 3,8 L 12,13 L 21,8 M 12,13 V 21 M 8,5.3 L 16,9.8"));
                break;

            case "database":
                DrawDatabaseCylinder(dc, pen);
                break;

            default:
                DrawFoldedPage(dc, pen);
                dc.DrawGeometry(null, pen, Parse("M 10,11.8 A 2,2 0 1 1 12,13.8 V 15.5"));
                dc.DrawEllipse(fill, null, new Point(12, 17.9), 0.8, 0.8);
                break;
        }
    }

    private static void DrawLanguageGlyph(string lang, DrawingContext dc, Color color, Pen pen, Brush fill)
    {
        switch (lang)
        {
            case "js":
                dc.DrawRoundedRectangle(fill, null, new Rect(3, 3, 18, 18), 4, 4);
                dc.DrawGeometry(null, MakePen(Colors.White, 1.7), Parse("M 11,8 V 15 Q 11,18 8,18 Q 6,18 5.5,16.3 M 17.8,9.2 Q 13.8,6.8 13.8,10.3 C 13.8,12.4 18.3,11.7 18.3,14.9 Q 18.3,18.5 13.3,16.5"));
                break;

            case "ts":
                dc.DrawRoundedRectangle(fill, null, new Rect(3, 3, 18, 18), 4, 4);
                dc.DrawGeometry(null, MakePen(Colors.White, 1.6), Parse("M 6,9 H 13 M 9.5,9 V 17 M 18.5,9.9 Q 14.9,7.8 14.9,10.9 C 14.9,12.8 18.9,12.1 18.9,14.9 Q 18.9,18.0 14.3,16.3"));
                break;

            case "go":
                dc.DrawGeometry(null, pen, Parse("M 2.5,8 H 6.5 M 1.5,12 H 6.5 M 3.5,16 H 6.5 M 13,9 A 3.8,3.8 0 1 0 13,15 V 12 H 10"));
                dc.DrawEllipse(null, pen, new Point(18.3, 12.0), 3.1, 4.1);
                break;

            case "php":
                dc.DrawEllipse(fill, null, new Point(12, 12), 10, 7);
                DrawMonogram("php", dc, Colors.White, 8.5);
                break;

            case "py":
                dc.DrawRoundedRectangle(fill, null, new Rect(5, 3, 10, 8), 3, 3);
                dc.DrawRoundedRectangle(fill, null, new Rect(2.5, 10.5, 8.5, 7.5), 3, 3);
                dc.DrawRoundedRectangle(V15WinColor.Brush(V15WinColor.WithAlphaMultiplier(color, 0.52)), null, new Rect(12, 9, 9, 12), 3, 3);
                dc.DrawEllipse(Brushes.White, null, new Point(9.25, 6.15), 0.75, 0.75);
                dc.DrawEllipse(Brushes.White, null, new Point(15.95, 18.25), 0.75, 0.75);
                break;

            case "rs":
                dc.DrawEllipse(null, pen, new Point(12, 12), 8, 8);
                dc.DrawGeometry(null, pen, Parse("M 12,2 V 4 M 12,20 V 22 M 2,12 H 4 M 20,12 H 22 M 5,5 L 6.5,6.5 M 17.5,17.5 L 19,19 M 5,19 L 6.5,17.5 M 17.5,6.5 L 19,5 M 9,16 V 8 H 13 A 2,2 0 0 1 13,12 H 9 M 13,12 L 16,16"));
                break;

            case "sh":
            case "zsh":
            case "fish":
            case "ps1":
            case "bat":
                dc.DrawRoundedRectangle(null, pen, new Rect(3, 4.5, 18, 15), 3, 3);
                dc.DrawGeometry(null, pen, Parse("M 7,9 L 10,12 L 7,15 M 13,15 H 17"));
                break;

            case "sql":
                DrawDatabaseCylinder(dc, pen);
                break;

            case "json":
                dc.DrawGeometry(null, pen, Parse("M 9,4 C 6,4 6,6 6,9 C 6,11 5,12 3,12 C 5,12 6,13 6,15 C 6,18 6,20 9,20 M 15,4 C 18,4 18,6 18,9 C 18,11 19,12 21,12 C 19,12 18,13 18,15 C 18,18 18,20 15,20"));
                break;

            case "css":
                dc.DrawGeometry(fill, null, Parse("M 5,3.5 H 19 L 17.6,19.5 L 12,21.5 L 6.4,19.5 Z"));
                dc.DrawGeometry(null, MakePen(Colors.White, 1.6), Parse("M 8.5,8 H 15.5 L 15,12 H 9 M 15,12 L 14.6,16 L 12,16.9 L 9.3,16 L 9.1,14.5"));
                break;

            case "yaml":
                dc.DrawRoundedRectangle(null, pen, new Rect(4, 4, 16, 16), 3, 3);
                dc.DrawGeometry(null, MakePen(color, 2.0), Parse("M 8,8 L 12,13 L 16,8 M 12,13 V 17"));
                break;

            case "html":
            case "unknown":
                dc.DrawGeometry(null, pen, Parse("M 8,7 L 3,12 L 8,17 M 16,7 L 21,12 L 16,17 M 13,5 L 11,19"));
                break;

            case "svg":
                dc.DrawGeometry(null, pen, Parse("M 5,17 L 12,5 L 19,17 Z"));
                dc.DrawEllipse(Brushes.White, pen, new Point(5, 17), 2, 2);
                dc.DrawEllipse(Brushes.White, pen, new Point(12, 5), 2, 2);
                dc.DrawEllipse(Brushes.White, pen, new Point(19, 17), 2, 2);
                break;

            case "md":
                dc.DrawRoundedRectangle(null, pen, new Rect(3, 5, 18, 14), 2, 2);
                dc.DrawGeometry(null, pen, Parse("M 6,15 V 9 L 9,12 L 12,9 V 15 M 16,9 V 15 M 14,13 L 16,15 L 18,13"));
                break;

            case "cpp":
            case "c":
            case "cs":
            {
                dc.DrawGeometry(fill, null, Parse("M 12,2 L 21,7 V 17 L 12,22 L 3,17 V 7 Z"));
                var label = lang == "cpp" ? "C++" : (lang == "cs" ? "C#" : "C");
                DrawMonogram(label, dc, Colors.White, lang == "c" ? 11.5 : 8.2);
                break;
            }
            case "java":
                dc.DrawGeometry(null, pen, Parse("M 6,12 H 16 V 16 A 4,4 0 0 1 12,20 H 10 A 4,4 0 0 1 6,16 Z M 16,13 H 18 A 2,2 0 0 1 18,17 H 16 M 4,21 H 20 M 11,10 C 7,7 17,6 13,2 M 14,10 C 12,8 17,7 16,5"));
                break;

            default:
            {
                var desc = V15WinContentIdentityRegistry.Shared.GetLanguageDescriptor(lang);
                var mono = desc.Monogram;
                var fontSize = mono.Length > 3 ? 9.0 : (mono.Length > 2 ? 10.0 : 12.5);
                DrawMonogram(mono, dc, color, fontSize);
                break;
            }
        }
    }

    private static void DrawFoldedPage(DrawingContext dc, Pen pen)
    {
        dc.DrawGeometry(null, pen, Parse("M 6,3.5 H 14 L 18,7.5 V 20.5 H 6 Z M 14,3.5 V 7.5 H 18"));
    }

    private static void DrawGridSheet(DrawingContext dc, Pen pen, bool hasHeaderRule)
    {
        dc.DrawRoundedRectangle(null, pen, new Rect(4, 4, 16, 16), 2.5, 2.5);
        dc.DrawLine(pen, new Point(4, 9), new Point(20, 9));
        dc.DrawLine(pen, new Point(4, 14.5), new Point(20, 14.5));
        dc.DrawLine(pen, new Point(10, 9), new Point(10, 20));
        dc.DrawLine(pen, new Point(15, 9), new Point(15, 20));
        if (hasHeaderRule)
        {
            dc.DrawLine(pen, new Point(6, 6.5), new Point(11, 6.5));
        }
    }

    private static void DrawDatabaseCylinder(DrawingContext dc, Pen pen)
    {
        dc.DrawEllipse(null, pen, new Point(12, 6), 7, 3);
        dc.DrawGeometry(null, pen, Parse("M 5,6 V 18 C 5,21.5 19,21.5 19,18 V 6 M 5,12 C 5,15.5 19,15.5 19,12"));
    }

    private static void DrawMonogram(string text, DrawingContext dc, Color color, double fontSize)
    {
        var ft = new FormattedText(
            text,
            CultureInfo.InvariantCulture,
            FlowDirection.LeftToRight,
            MonogramTypeface,
            fontSize,
            V15WinColor.Brush(color),
            1.0);
        var origin = new Point((24.0 - ft.Width) * 0.5, (24.0 - ft.Height) * 0.5);
        dc.DrawText(ft, origin);
    }
}
