using System;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Input;
using System.Windows.Interop;
using System.Windows.Media;
using System.Windows.Media.Imaging;
using System.Windows.Shapes;

namespace AihLumenClipboard;

internal sealed class ScreenshotSelection : Window
{
    private readonly ScreenshotDesktop desktop;
    private readonly RectangleGeometry selection = new();
    private Point? start;
    internal BitmapSource? Result { get; private set; }

    internal ScreenshotSelection(ScreenshotDesktop desktop)
    {
        this.desktop = desktop;
        Title = "Lumen 区域截屏";
        WindowStyle = WindowStyle.None;
        ResizeMode = ResizeMode.NoResize;
        WindowStartupLocation = WindowStartupLocation.Manual;
        ShowInTaskbar = false;
        Topmost = true;
        Cursor = Cursors.Cross;
        Background = Brushes.Black;
        var surface = new Grid();
        surface.Children.Add(new Image { Source = desktop.Image, Stretch = Stretch.Fill });
        var shade = new GeometryGroup { FillRule = FillRule.EvenOdd };
        var bounds = new RectangleGeometry();
        shade.Children.Add(bounds);
        shade.Children.Add(selection);
        surface.Children.Add(new System.Windows.Shapes.Path { Data = shade, Fill = new SolidColorBrush(Color.FromArgb(82, 0, 0, 0)) });
        surface.Children.Add(new System.Windows.Shapes.Path { Data = selection, Stroke = Brushes.White, StrokeThickness = 1 });
        surface.SizeChanged += (_, _) => bounds.Rect = new Rect(surface.RenderSize);
        Content = surface;
        SourceInitialized += (_, _) => desktop.Cover(new WindowInteropHelper(this).Handle);
        Loaded += (_, _) => { desktop.Cover(new WindowInteropHelper(this).Handle); Activate(); Focus(); };
        PreviewMouseLeftButtonDown += (_, e) => { start = e.GetPosition(surface); CaptureMouse(); e.Handled = true; };
        PreviewMouseMove += (_, e) => { if (start is Point from) selection.Rect = new Rect(from, e.GetPosition(surface)); };
        PreviewMouseLeftButtonUp += (_, e) =>
        {
            if (start is not Point from) return;
            var area = Rect.Intersect(new Rect(surface.RenderSize), new Rect(from, e.GetPosition(surface)));
            start = null;
            ReleaseMouseCapture();
            if (!area.IsEmpty && area.Width >= 1 && area.Height >= 1)
            {
                var sx = desktop.Image.PixelWidth / surface.ActualWidth;
                var sy = desktop.Image.PixelHeight / surface.ActualHeight;
                int x = (int)Math.Floor(area.Left * sx), y = (int)Math.Floor(area.Top * sy);
                int right = Math.Min(desktop.Image.PixelWidth, (int)Math.Ceiling(area.Right * sx));
                int bottom = Math.Min(desktop.Image.PixelHeight, (int)Math.Ceiling(area.Bottom * sy));
                if (right > x && bottom > y)
                {
                    Result = new CroppedBitmap(desktop.Image, new Int32Rect(x, y, right - x, bottom - y));
                    Result.Freeze();
                }
            }
            Close();
        };
        PreviewKeyDown += (_, e) => { if (e.Key == Key.Escape) { e.Handled = true; Close(); } };
        MouseRightButtonDown += (_, _) => Close();
    }
}
