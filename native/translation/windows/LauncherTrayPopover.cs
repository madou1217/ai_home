using System.Drawing;
using System.Drawing.Drawing2D;
using System.Runtime.InteropServices;
using System.Windows.Forms;

namespace AihTranslation;

// No native ContextMenuStrip: the notification icon is only an anchor.
internal sealed class LauncherTrayPopover : Form
{
    private readonly Action open, quit;
    private readonly TrayRow openRow, quitRow;
    private readonly Label brand;
    private int dpi = 96;
    private bool closing;
    private Font? brandFont;
    private int brandFontDpi;
    private Point pendingAnchor;
    private string pendingShortcut="";
    private long shownAt, dismissedAt;
    private Point activeAnchor;
    private string activeShortcut="";
    private bool positioning, layoutQueued, outsideDismissQueued;
    private int presentation;
    private IntPtr outsideMouseHook;
    private readonly MouseHookProc outsideMouse;
    private readonly System.Windows.Forms.Timer showTimer=new(){Interval=80};
    private readonly System.Windows.Forms.Timer focusTimer=new(){Interval=80};
    private static readonly Color Surface = Color.FromArgb(248,249,251);
    private static readonly Color Border = Color.FromArgb(220,223,229);
    private static readonly Color Ink = Color.FromArgb(24,29,37);
    private static readonly Color Accent = Color.FromArgb(78,99,131);
    private static readonly Color Hover = Color.FromArgb(232,238,247);
    public LauncherTrayPopover(Action open, Action quit)
    {
        this.open=open; this.quit=quit;outsideMouse=OnOutsideMouse;
        FormBorderStyle=FormBorderStyle.None; ShowInTaskbar=false; TopMost=true;
        StartPosition=FormStartPosition.Manual; AutoScaleMode=AutoScaleMode.None;
        BackColor=Surface; DoubleBuffered=true; KeyPreview=true; Text="AI Home Launch menu";
        AccessibleName=Text;
        brand=new Label { Text="AI Home Launch", ForeColor=Ink, BackColor=Color.Transparent,
            TextAlign=ContentAlignment.MiddleLeft, AutoSize=false };
        openRow=new TrayRow(false, "打开启动器", () => InvokeAction(this.open));
        quitRow=new TrayRow(true, "退出 AIH 桌面助手", () => InvokeAction(this.quit));
        Controls.AddRange(new Control[]{brand,openRow,quitRow});
        showTimer.Tick += (_,_) => {showTimer.Stop();ToggleAt(pendingAnchor,pendingShortcut);};
        // A shell callback can be refused foreground activation without a
        // Deactivate event. Check for loss while visible, including that case.
        focusTimer.Tick += (_,_) => {
            if(!Visible){focusTimer.Stop();return;}
            if(Environment.TickCount64-shownAt>=240 && GetForegroundWindow()!=Handle)Dismiss();
        };
        Deactivate += (_,_) => {
            if(Visible && Environment.TickCount64-shownAt>=240)Dismiss();
        };
    }
    protected override CreateParams CreateParams
    {
        get { var p=base.CreateParams; p.ExStyle|=0x80; p.ClassStyle|=0x00020000; return p; }
    }
    private int S(float n)=>(int)Math.Round(n*dpi/96f);
    // Explorer can dismiss its overflow window after the notification callback.
    // Show on the next UI turn, rather than losing focus during the shell's
    // own mouse-up processing. Coalesce a double-click into the same panel.
    public void RequestToggle(Point anchor,string shortcut)
    {
        showTimer.Stop();
        // Clicking the notification icon may deactivate the panel before the
        // shell delivers MouseUp. Do not reopen the panel from that same click.
        if(Visible || dismissedAt!=0 && Environment.TickCount64-dismissedAt<160){Dismiss();return;}
        pendingAnchor=anchor;pendingShortcut=shortcut;
        showTimer.Start();
    }
    public void Dismiss()
    {
        showTimer.Stop();focusTimer.Stop();
        if(Visible){dismissedAt=Environment.TickCount64;Hide();}
    }
    public void ToggleAt(Point anchor,string shortcut)
    {
        if(Visible){Dismiss();return;}
        closing=false;presentation++;activeAnchor=anchor;activeShortcut=shortcut;
        var screen=Screen.FromPoint(anchor);
        positioning=true;
        try
        {
            // The HWND must first belong to the target monitor. Reading a
            // monitor DPI before the move can disagree with WinForms' HWND
            // DPI, particularly when reusing the panel on mixed-DPI screens.
            var area=screen.WorkingArea;
            Location=new Point(area.Left+(area.Width-Width)/2,area.Top+(area.Height-Height)/2);
            if(!IsHandleCreated)CreateHandle();
            LayoutCard(ReadWindowDpi(),screen);
        }
        finally {positioning=false;}
        shownAt=Environment.TickCount64;
        Show();
        // Child HWNDs can receive DPI messages during Show. Apply the same
        // absolute layout once more; never multiply their previous bounds.
        LayoutCard(ReadWindowDpi(),Screen.FromPoint(activeAnchor));
        BringToFront();ForceForeground();openRow.Focus();Invalidate();
        focusTimer.Start();StartOutsideMouseMonitor();
        Console.Error.WriteLine($"[aih tray] popup visible={Visible}; foreground={GetForegroundWindow()==Handle}; dpi={dpi}; bounds={Bounds}");
    }
    private int ReadWindowDpi()
    {
        uint value=GetDpiForWindow(Handle);
        return value is >=72 and <=768?(int)value:96;
    }
    private void LayoutCard(int value,Screen screen)
    {
        dpi=value;
        SuspendLayout();
        try
        {
            Size=new Size(S(260),S(184));
            var area=screen.WorkingArea;
            int margin=S(4);
            int left=area.Left+margin,top=area.Top+margin;
            int x0=Math.Clamp(activeAnchor.X-Width+S(16),left,Math.Max(left,area.Right-Width-margin));
            int y0=activeAnchor.Y>area.Top+area.Height/2?activeAnchor.Y-Height-S(10):activeAnchor.Y+S(10);
            Location=new Point(x0,Math.Clamp(y0,top,Math.Max(top,area.Bottom-Height-margin)));
            brand.Bounds=new Rectangle(S(51),S(10),S(199),S(42));
            if(brandFont is null || brandFontDpi!=dpi || !ReferenceEquals(brand.Font,brandFont))
            {
                AssignOwnedFont(brand,ref brandFont,new Font("Segoe UI Semibold",11f*dpi/72f,FontStyle.Regular,GraphicsUnit.Pixel));
                brandFontDpi=dpi;
            }
            openRow.Bounds=new Rectangle(S(8),S(70),Width-S(16),S(50));
            quitRow.Bounds=new Rectangle(S(8),S(132),Width-S(16),S(44));
            openRow.UpdateScale(dpi,activeShortcut);quitRow.UpdateScale(dpi,"");
            using var path=Round(new RectangleF(0,0,Width,Height),S(13));
            var old=Region;Region=new Region(path);old?.Dispose();
        }
        finally {ResumeLayout(false);}
        Invalidate(true);
    }
    protected override void OnDpiChanged(DpiChangedEventArgs e)
    {
        base.OnDpiChanged(e);
        if(positioning || layoutQueued || !IsHandleCreated || IsDisposed)return;
        layoutQueued=true;
        // Run after WinForms has updated child HWND DPI and fonts. Rebuild
        // from logical sizes, including fonts and the rounded window region.
        BeginInvoke((Action)(() => {
            layoutQueued=false;
            if(IsDisposed || !IsHandleCreated)return;
            positioning=true;
            try {LayoutCard(ReadWindowDpi(),Screen.FromHandle(Handle));}
            finally {positioning=false;}
        }));
    }
    protected override void OnVisibleChanged(EventArgs e)
    {
        base.OnVisibleChanged(e);
        if(!Visible){focusTimer.Stop();StopOutsideMouseMonitor();}
    }
    private void StartOutsideMouseMonitor()
    {
        if(outsideMouseHook==IntPtr.Zero)
            outsideMouseHook=SetWindowsHookEx(14,outsideMouse,GetModuleHandle(null),0);
    }
    private void StopOutsideMouseMonitor()
    {
        if(outsideMouseHook==IntPtr.Zero)return;
        UnhookWindowsHookEx(outsideMouseHook);outsideMouseHook=IntPtr.Zero;
    }
    private IntPtr OnOutsideMouse(int code,IntPtr message,IntPtr data)
    {
        // A nonactivating shell/overlay window need not cause Deactivate.
        // Observe outside presses only while open and always pass the input
        // unchanged. Schedule UI work rather than blocking the input hook.
        try
        {
            if(code>=0 && Visible && !outsideDismissQueued && message.ToInt64() is 0x0201 or 0x0204 or 0x0207 or 0x020b)
            {
                var point=Marshal.PtrToStructure<Point>(data);
                if(!Bounds.Contains(point))
                {
                    int current=presentation;outsideDismissQueued=true;
                    BeginInvoke((Action)(() => {
                        outsideDismissQueued=false;
                        if(!IsDisposed && Visible && presentation==current)Dismiss();
                    }));
                }
            }
        }
        catch {outsideDismissQueued=false;}
        return CallNextHookEx(IntPtr.Zero,code,message,data);
    }
    protected override void WndProc(ref Message m)
    {
        // A display removal or work-area change invalidates the tray anchor.
        // Dismiss; the next user click obtains the shell's new position.
        if(Visible && (m.Msg==0x007e || m.Msg==0x001a && m.WParam.ToInt64()==0x002f))Dismiss();
        base.WndProc(ref m);
    }
    private static void AssignOwnedFont(Control control,ref Font? owned,Font replacement)
    {
        var previous=owned;
        // Control.Font ignores an equal-value replacement and caches scaled
        // copies. Detach the old source before releasing it, otherwise a
        // subsequent paint can access a disposed GDI font.
        control.Font=null!;
        control.Font=replacement;
        owned=replacement;
        if(!ReferenceEquals(control.Font,previous))previous?.Dispose();
    }
    private void InvokeAction(Action action){if(closing)return;closing=true;Dismiss();action();}
    protected override bool ProcessCmdKey(ref Message msg, Keys keyData)
    {
        if(keyData==Keys.Escape){Dismiss();return true;}
        if(keyData is Keys.Up or Keys.Down){if(openRow.Focused)quitRow.Focus();else openRow.Focus();return true;}
        if(keyData==Keys.Enter || keyData==Keys.Space){if(quitRow.Focused)InvokeAction(quit);else InvokeAction(open);return true;}
        return base.ProcessCmdKey(ref msg,keyData);
    }
    private void ForceForeground()
    {
        var fg=GetForegroundWindow();
        uint thread=GetWindowThreadProcessId(fg,out _),current=GetCurrentThreadId();
        bool attached=thread!=0&&thread!=current&&AttachThreadInput(current,thread,true);
        try {Activate();SetForegroundWindow(Handle);}
        finally {if(attached)AttachThreadInput(current,thread,false);}
    }
    protected override void Dispose(bool disposing)
    {
        if(disposing){StopOutsideMouseMonitor();showTimer.Stop();showTimer.Dispose();focusTimer.Stop();focusTimer.Dispose();}
        base.Dispose(disposing);
        if(disposing){brandFont?.Dispose();brandFont=null;}
    }
    protected override void OnPaint(PaintEventArgs e)
    {
        base.OnPaint(e);var g=e.Graphics;g.SmoothingMode=SmoothingMode.AntiAlias;
        using var outline=Round(new RectangleF(.5f,.5f,Width-1,Height-1),S(13));
        using var border=new Pen(Border);g.DrawPath(border,outline);
        using var tile=Round(new RectangleF(S(17),S(17),S(26),S(26)),S(7));
        using var brush=new SolidBrush(Color.FromArgb(229,236,247));g.FillPath(brush,tile);
        using var p=new Pen(Color.FromArgb(57,94,155),S(1.7f)){StartCap=LineCap.Round,EndCap=LineCap.Round,LineJoin=LineJoin.Round};
        g.DrawLines(p,new[]{new PointF(S(22),S(37)),new PointF(S(30),S(22)),new PointF(S(38),S(37))});
        g.DrawLine(p,S(26),S(37),S(34),S(37));g.DrawLine(p,S(28),S(33),S(30),S(29));
        g.DrawLine(border,S(9),S(65),Width-S(9),S(65));g.DrawLine(border,S(9),S(126),Width-S(9),S(126));
    }
    private static GraphicsPath Round(RectangleF r,float radius)
    {
        float d=2*radius;var p=new GraphicsPath();
        p.AddArc(r.Left,r.Top,d,d,180,90);p.AddArc(r.Right-d,r.Top,d,d,270,90);
        p.AddArc(r.Right-d,r.Bottom-d,d,d,0,90);p.AddArc(r.Left,r.Bottom-d,d,d,90,90);p.CloseFigure();return p;
    }
    private sealed class TrayRow : Control
    {
        private readonly bool isQuit;private readonly Action action;private bool hover,pressed;
        private int scale=96;private string shortcut="";
        private Font? secondaryFont,rowFont;
        public TrayRow(bool isQuit,string title,Action action)
        {
            this.isQuit=isQuit;this.action=action;Text=title;AccessibleName=title;AccessibleRole=AccessibleRole.PushButton;
            SetStyle(ControlStyles.UserPaint|ControlStyles.AllPaintingInWmPaint|ControlStyles.OptimizedDoubleBuffer|ControlStyles.Selectable,true);
            TabStop=true;Cursor=Cursors.Hand;BackColor=Surface;
        }
        private int S(float n)=>(int)Math.Round(n*scale/96f);
        public void UpdateScale(int dpi,string key)
        {
            bool changed=scale!=dpi;scale=dpi;shortcut=key;
            if(rowFont is null || changed || !ReferenceEquals(Font,rowFont))
                AssignOwnedFont(this,ref rowFont,new Font("Segoe UI",10f*dpi/72f,FontStyle.Regular,GraphicsUnit.Pixel));
            if(secondaryFont is null || changed)
            {
                var previous=secondaryFont;
                secondaryFont=new Font("Segoe UI",9f*dpi/72f,FontStyle.Regular,GraphicsUnit.Pixel);
                previous?.Dispose();
            }
            Invalidate();
        }
        protected override void OnMouseEnter(EventArgs e){hover=true;Invalidate();base.OnMouseEnter(e);}
        protected override void OnMouseLeave(EventArgs e){hover=false;pressed=false;Invalidate();base.OnMouseLeave(e);}
        protected override void OnMouseDown(MouseEventArgs e){if(e.Button==MouseButtons.Left){pressed=true;Focus();Invalidate();}base.OnMouseDown(e);}
        protected override void OnMouseUp(MouseEventArgs e){bool click=pressed&&ClientRectangle.Contains(e.Location)&&e.Button==MouseButtons.Left;pressed=false;Invalidate();base.OnMouseUp(e);if(click)action();}
        protected override void OnGotFocus(EventArgs e){Invalidate();base.OnGotFocus(e);}
        protected override void OnLostFocus(EventArgs e){Invalidate();base.OnLostFocus(e);}
        protected override void OnPaint(PaintEventArgs e)
        {
            var g=e.Graphics;g.SmoothingMode=SmoothingMode.AntiAlias;g.Clear(Surface);
            if(hover||pressed||Focused&&ShowFocusCues){using var p=Round(new RectangleF(0,0,Width,Height),S(8));using var b=new SolidBrush(pressed?Color.FromArgb(218,228,242):Hover);g.FillPath(b,p);}
            int cy=Height/2;
            using var pen=new Pen(Accent,S(1.6f)){StartCap=LineCap.Round,EndCap=LineCap.Round,LineJoin=LineJoin.Round};
            if(isQuit){g.DrawLines(pen,new[]{new PointF(S(15),cy-S(6)),new PointF(S(11),cy-S(6)),new PointF(S(11),cy+S(6)),new PointF(S(15),cy+S(6))});g.DrawLine(pen,S(15),cy,S(24),cy);g.DrawLines(pen,new[]{new PointF(S(20),cy-S(4)),new PointF(S(24),cy),new PointF(S(20),cy+S(4))});}
            else {g.DrawEllipse(pen,S(11),cy-S(7),S(10),S(10));g.DrawLine(pen,S(19),cy+S(1),S(24),cy+S(6));}
            var flags=TextFormatFlags.VerticalCenter|TextFormatFlags.SingleLine|TextFormatFlags.NoPadding|TextFormatFlags.EndEllipsis;
            int reserve=shortcut.Length>0?S(75):S(8);
            TextRenderer.DrawText(g,Text,Font,new Rectangle(S(32),0,Width-S(32)-reserve,Height),Ink,flags);
            if(shortcut.Length>0)TextRenderer.DrawText(g,shortcut,secondaryFont??Font,new Rectangle(Width-reserve,0,reserve-S(8),Height),Color.FromArgb(98,105,115),flags|TextFormatFlags.Right);
        }
        protected override AccessibleObject CreateAccessibilityInstance()=>new RowAccessibleObject(this);
        private sealed class RowAccessibleObject : ControlAccessibleObject
        {
            private readonly TrayRow row;
            public RowAccessibleObject(TrayRow row):base(row){this.row=row;}
            public override string? DefaultAction=>"Press";
            public override void DoDefaultAction()=>row.action();
        }
        protected override void Dispose(bool disposing)
        {
            base.Dispose(disposing);
            if(disposing){secondaryFont?.Dispose();rowFont?.Dispose();secondaryFont=null;rowFont=null;}
        }
    }
    private delegate IntPtr MouseHookProc(int code,IntPtr message,IntPtr data);
    [DllImport("user32.dll",CharSet=CharSet.Unicode,SetLastError=true)] private static extern IntPtr SetWindowsHookEx(int kind,MouseHookProc callback,IntPtr module,uint thread);
    [DllImport("user32.dll",SetLastError=true)] private static extern bool UnhookWindowsHookEx(IntPtr hook);
    [DllImport("user32.dll")] private static extern IntPtr CallNextHookEx(IntPtr hook,int code,IntPtr message,IntPtr data);
    [DllImport("kernel32.dll",CharSet=CharSet.Unicode)] private static extern IntPtr GetModuleHandle(string? module);
    [DllImport("user32.dll")] private static extern IntPtr GetForegroundWindow();
    [DllImport("user32.dll")] private static extern bool SetForegroundWindow(IntPtr h);
    [DllImport("user32.dll")] private static extern uint GetWindowThreadProcessId(IntPtr h,out uint process);
    [DllImport("user32.dll")] private static extern bool AttachThreadInput(uint a,uint b,bool attach);
    [DllImport("kernel32.dll")] private static extern uint GetCurrentThreadId();
    [DllImport("user32.dll")] private static extern uint GetDpiForWindow(IntPtr h);
}
