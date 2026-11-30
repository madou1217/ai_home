using AihTranslation;
using System.Diagnostics;
using System.Drawing.Imaging;
using System.Runtime.InteropServices;
using System.Text.RegularExpressions;
using System.Windows.Forms;

internal static class Probe
{
    [StructLayout(LayoutKind.Sequential)] private struct MouseInput
    { public int dx,dy; public uint data,flags,time; public UIntPtr extra; }
    [StructLayout(LayoutKind.Sequential)] private struct KeyInput
    { public ushort key,scan; public uint flags,time; public UIntPtr extra; }
    [StructLayout(LayoutKind.Explicit)] private struct InputUnion
    { [FieldOffset(0)] public MouseInput mouse; [FieldOffset(0)] public KeyInput key; }
    [StructLayout(LayoutKind.Sequential)] private struct Input
    { public uint type; public InputUnion u; }
    [DllImport("user32.dll")] private static extern IntPtr GetForegroundWindow();
    [DllImport("user32.dll",CharSet=CharSet.Unicode)] private static extern int GetWindowText(IntPtr window,System.Text.StringBuilder text,int count);
    [DllImport("user32.dll",CharSet=CharSet.Unicode)] private static extern int GetClassName(IntPtr window,System.Text.StringBuilder text,int count);
    [StructLayout(LayoutKind.Sequential)] private struct NativeRect{public int Left,Top,Right,Bottom;}
    [DllImport("user32.dll")] private static extern bool GetWindowRect(IntPtr window,out NativeRect rect);
    [DllImport("user32.dll")] private static extern bool IsWindowVisible(IntPtr window);
    private delegate bool EnumWindowsProc(IntPtr window,IntPtr data);
    [DllImport("user32.dll")] private static extern bool EnumWindows(EnumWindowsProc callback,IntPtr data);
    [DllImport("user32.dll")] private static extern uint GetDpiForWindow(IntPtr h);
    [DllImport("user32.dll")] private static extern bool SetForegroundWindow(IntPtr h);
    [DllImport("user32.dll")] private static extern IntPtr WindowFromPoint(Point p);
    [DllImport("user32.dll")] private static extern IntPtr GetAncestor(IntPtr h,uint flags);
    [DllImport("user32.dll")] private static extern uint GetWindowThreadProcessId(IntPtr h,out uint pid);
    [DllImport("user32.dll",EntryPoint="SendInput")] private static extern uint NativeSendInput(uint count,Input[] inputs,int size);
    private static uint SendInput(uint count,Input[] inputs,int size)
    {
        Check(IsolatedDesktop.IsExpectedInputDesktop(),"input desktop still matches before SendInput");
        return NativeSendInput(count,inputs,size);
    }
    [DllImport("user32.dll")] private static extern bool AttachThreadInput(uint a,uint b,bool attach);
    [DllImport("kernel32.dll")] private static extern uint GetCurrentThreadId();
    [DllImport("user32.dll",EntryPoint="SetCursorPos")] private static extern bool NativeSetCursorPos(int x,int y);
    private static bool SetCursorPos(int x,int y)=>IsolatedDesktop.IsExpectedInputDesktop()&&NativeSetCursorPos(x,y);
    private sealed class NonActivatingTarget : Form
    {
        public int Clicks;
        protected override bool ShowWithoutActivation=>true;
        protected override CreateParams CreateParams{get{var p=base.CreateParams;p.ExStyle|=0x08000000;return p;}}
        protected override void WndProc(ref Message m)
        {
            if(m.Msg==0x21){m.Result=new IntPtr(3);return;}
            if(m.Msg==0x201)Clicks++;
            base.WndProc(ref m);
        }
    }
    private static StreamWriter log=null!;
    private static string evidence="";
    private static int opens,quits,expectedDpi;
    private static readonly Stopwatch clock=Stopwatch.StartNew();
    private static void WindowState(LauncherTrayPopover card,string stage,bool capture=false)
    {
        var foreground=GetForegroundWindow();GetWindowThreadProcessId(foreground,out uint pid);
        var title=new System.Text.StringBuilder(512);GetWindowText(foreground,title,title.Capacity);
        var windowClass=new System.Text.StringBuilder(256);GetClassName(foreground,windowClass,windowClass.Capacity);
        var handle=card.IsHandleCreated?card.Handle:IntPtr.Zero;
        log.WriteLine($"STATE t={clock.ElapsedMilliseconds} stage={stage}; card=0x{handle.ToInt64():x}; visible={card.Visible}; focus={card.ContainsFocus}; dpi={card.DeviceDpi}; bounds={card.Bounds}; foreground=0x{foreground.ToInt64():x}; foregroundPid={pid}; foregroundTitle={title}; foregroundClass={windowClass}");
        if(capture&&card.Visible&&SystemInformation.VirtualScreen.Contains(card.Bounds))
        {
            using var image=new Bitmap(card.Width,card.Height);
            using(var graphics=Graphics.FromImage(image))graphics.CopyFromScreen(card.Location,Point.Empty,image.Size);
            image.Save(Path.Combine(evidence,"diagnostic-card-"+clock.ElapsedMilliseconds+".png"),ImageFormat.Png);
        }
    }
    private static void DiagnoseOwnWindows()
    {
        var foreground=GetForegroundWindow();
        EnumWindows((window,_)=>{
            GetWindowThreadProcessId(window,out uint pid);
            if(pid!=(uint)Environment.ProcessId)return true;
            var title=new System.Text.StringBuilder(512);GetWindowText(window,title,title.Capacity);
            var kind=new System.Text.StringBuilder(256);GetClassName(window,kind,kind.Capacity);
            GetWindowRect(window,out var rect);
            log.WriteLine($"OWN_WINDOW 0x{window.ToInt64():x}; visible={IsWindowVisible(window)}; class={kind}; title={title}; rect={rect.Left},{rect.Top},{rect.Right},{rect.Bottom}");
            if(window==foreground&&IsWindowVisible(window))
            {
                var bounds=Rectangle.FromLTRB(rect.Left,rect.Top,rect.Right,rect.Bottom);
                if(bounds.Width>0&&bounds.Height>0&&bounds.Width*bounds.Height<16000000&&SystemInformation.VirtualScreen.Contains(bounds))
                {
                    using var bitmap=new Bitmap(bounds.Width,bounds.Height);
                    using(var graphics=Graphics.FromImage(bitmap))graphics.CopyFromScreen(bounds.Location,Point.Empty,bounds.Size);
                    bitmap.Save(Path.Combine(evidence,"diagnostic-own-foreground.png"),ImageFormat.Png);
                }
            }
            return true;
        },IntPtr.Zero);
    }
    private static string expectedArchitecture="";
    [DllImport("user32.dll",SetLastError=true)] private static extern IntPtr OpenInputDesktop(uint flags,bool inherit,uint access);
    [DllImport("user32.dll")] private static extern bool CloseDesktop(IntPtr desktop);
    [DllImport("user32.dll",CharSet=CharSet.Unicode,SetLastError=true)] private static extern bool GetUserObjectInformation(IntPtr handle,int index,System.Text.StringBuilder value,uint length,out uint needed);
    private static string InputDesktopName()
    {
        var desktop=OpenInputDesktop(0,false,1);
        if(desktop==IntPtr.Zero)return "unavailable:"+Marshal.GetLastWin32Error();
        try{var name=new System.Text.StringBuilder(256);return GetUserObjectInformation(desktop,2,name,512,out _)?name.ToString():"unreadable:"+Marshal.GetLastWin32Error();}
        finally{CloseDesktop(desktop);}
    }
    private static void Check(bool pass,string label)
    { log.WriteLine((pass?"PASS ":"FAIL ")+label); if(!pass)throw new InvalidOperationException(label); }
    private static void Activate(Form window)
    {
        var fg=GetForegroundWindow();uint other=GetWindowThreadProcessId(fg,out _),current=GetCurrentThreadId();
        bool attached=other!=0&&other!=current&&AttachThreadInput(current,other,true);
        try {window.Activate();SetForegroundWindow(window.Handle);}
        finally {if(attached)AttachThreadInput(current,other,false);}
    }
    private static async Task AcquireTargetForeground(Form target)
    {
        Activate(target);
        await Task.Delay(250);
        if(GetForegroundWindow()!=target.Handle)
        {
            // Fresh hosted images can have an ordinary first-run account
            // window in front. Activate only our verified acceptance surface;
            // never dismiss or send input to that unrelated system window.
            bool previousTopMost=target.TopMost;
            try
            {
                target.TopMost=true;target.BringToFront();
                await Task.Delay(150);
                Check(IsolatedDesktop.IsExpectedInputDesktop(),"foreground setup stays on expected unlocked input desktop");
                var point=target.PointToScreen(new Point(target.ClientSize.Width/2,target.ClientSize.Height/2));
                var hit=GetAncestor(WindowFromPoint(point),2);
                GetWindowThreadProcessId(hit,out uint pid);
                Check(target.Visible&&hit==target.Handle&&pid==(uint)Environment.ProcessId,
                    "foreground setup mouse hit is exact own target HWND and PID");
                var bounds=SystemInformation.VirtualScreen;
                Check(bounds.Contains(point),"foreground setup target lies on actual desktop");
                int x=(int)Math.Round((point.X-bounds.Left)*65535d/(bounds.Width-1));
                int y=(int)Math.Round((point.Y-bounds.Top)*65535d/(bounds.Height-1));
                var input=new[]{
                    new Input{u=new(){mouse=new(){dx=x,dy=y,flags=0xc001}}},
                    new Input{u=new(){mouse=new(){flags=2}}},
                    new Input{u=new(){mouse=new(){flags=4}}}
                };
                Check(SendInput(3,input,Marshal.SizeOf<Input>())==3,"actual own-target activation click delivered");
                await Task.Delay(250);
                Check(GetForegroundWindow()==target.Handle,"actual activation click acquired own foreground");
            }
            finally{target.TopMost=previousTopMost;}
            await Task.Delay(250);
        }
        Check(GetForegroundWindow()==target.Handle,"acceptance target owns stable foreground before scenario");
    }
    private static void Key(LauncherTrayPopover card,ushort key)
    {
        Check(GetForegroundWindow()==card.Handle,"keyboard target is exact card HWND");
        var input=new[]{new Input{type=1,u=new(){key=new(){key=key}}},new Input{type=1,u=new(){key=new(){key=key,flags=2}}}};
        Check(SendInput(2,input,Marshal.SizeOf<Input>())==2,"SendInput key delivered");
    }
    private static void OutsideClick(LauncherTrayPopover card,Form target)
    {
        Check(GetForegroundWindow()==card.Handle,"outside-click starts from exact card HWND");
        var point=target.PointToScreen(new Point(target.ClientSize.Width/2,target.ClientSize.Height/2));
        Check(!card.Bounds.Contains(point),"outside-click point lies outside card");
        var hit=GetAncestor(WindowFromPoint(point),2);
        GetWindowThreadProcessId(hit,out var pid);
        Check(hit==target.Handle&&pid==(uint)Environment.ProcessId,"outside-click hits exact acceptance target");
        var bounds=SystemInformation.VirtualScreen;
        int x=(int)Math.Round((point.X-bounds.Left)*65535d/(bounds.Width-1));
        int y=(int)Math.Round((point.Y-bounds.Top)*65535d/(bounds.Height-1));
        var input=new[]{
            new Input{u=new(){mouse=new(){dx=x,dy=y,flags=0xc001}}},
            new Input{u=new(){mouse=new(){flags=2}}},
            new Input{u=new(){mouse=new(){flags=4}}}
        };
        Check(SendInput(3,input,Marshal.SizeOf<Input>())==3,"SendInput outside mouse click delivered");
    }
    private static void Screenshot(LauncherTrayPopover card,string name)
    {
        Check(GetForegroundWindow()==card.Handle,"screen capture is actual foreground card");
        using var bitmap=new Bitmap(card.Width,card.Height);
        using(var graphics=Graphics.FromImage(bitmap))graphics.CopyFromScreen(card.Location,Point.Empty,bitmap.Size);
        bitmap.Save(Path.Combine(evidence,name+".png"),ImageFormat.Png);
        log.WriteLine("SCREENSHOT "+name+".png");
    }
    private static async Task Show(LauncherTrayPopover card,Point anchor,int delay=360)
    {
        WindowState(card,"before-open");
        card.ToggleAt(anchor,"Alt+Space");
        WindowState(card,"after-open");
        await Task.Delay(delay);
        WindowState(card,"after-settle",!card.Visible||GetForegroundWindow()!=card.Handle);
        Check(card.Visible&&GetForegroundWindow()==card.Handle,"actual card remains foreground");
    }
    private static async Task Run(Form target,LauncherTrayPopover card,int expectedScreens)
    {
        log.WriteLine($"OS={Environment.OSVersion}; arch={RuntimeInformation.ProcessArchitecture}; osArch={RuntimeInformation.OSArchitecture}; pid={Environment.ProcessId}; session={Process.GetCurrentProcess().SessionId}");
        Check(RuntimeInformation.ProcessArchitecture==RuntimeInformation.OSArchitecture,"acceptance process runs on its native OS architecture");
        if(expectedArchitecture.Length>0)Check(string.Equals(RuntimeInformation.ProcessArchitecture.ToString(),expectedArchitecture,StringComparison.OrdinalIgnoreCase),"actual architecture matches requested runner");
        string desktop=InputDesktopName();log.WriteLine("INPUT_DESKTOP "+desktop);
        Check(desktop==IsolatedDesktop.ExpectedInputDesktop&&Environment.UserInteractive,"expected unlocked interactive input desktop is available");
        Check(IsolatedDesktop.IsExpectedThreadDesktop(),"native UI thread uses the expected interactive desktop");
        var screens=Screen.AllScreens;
        log.WriteLine($"SCREENS {screens.Length}; virtual={SystemInformation.VirtualScreen}");
        Check(screens.Length>=expectedScreens,"expected display count available");
        int index=0;
        foreach(var screen in screens)
        {
            var work=screen.WorkingArea;
            log.WriteLine($"DISPLAY {index} {screen.DeviceName}; bounds={screen.Bounds}; work={work}");
            target.Bounds=new Rectangle(work.Left+24,work.Top+24,Math.Min(420,work.Width/2),Math.Min(240,work.Height/2));
            await AcquireTargetForeground(target);
            var anchor=new Point(work.Right-8,work.Bottom-8);
            await Show(card,anchor);
            uint observed=GetDpiForWindow(card.Handle);
            log.WriteLine($"DPI actual={observed}; DeviceDpi={card.DeviceDpi}; bounds={card.Bounds}; font={card.Controls[0].Font.Size}/{card.Controls[0].Font.Unit}");
            Check(observed==(uint)card.DeviceDpi,"Win32 and WinForms agree on actual DPI");
            if(expectedDpi>0)Check(observed==expectedDpi,"actual monitor DPI matches requested acceptance scale");
            Check(Math.Abs(card.Width-260*observed/96d)<=1&&Math.Abs(card.Height-184*observed/96d)<=1,"logical 260x184 has correct physical size");
            Check(work.Contains(card.Bounds),"card stays inside actual monitor work area");
            Check(card.Controls.Cast<Control>().All(c=>card.ClientRectangle.Contains(c.Bounds)),"all controls fit actual card");
            Screenshot(card,$"display-{index}-dpi-{observed}");
            OutsideClick(card,target);await Task.Delay(350);
            Check(!card.Visible&&GetForegroundWindow()==target.Handle,"late actual outside click dismisses card and focuses target");
            await Show(card,anchor,80);
            OutsideClick(card,target);await Task.Delay(380);
            Check(!card.Visible&&GetForegroundWindow()==target.Handle,"early actual outside click dismisses after shell grace");
            using(var passive=new NonActivatingTarget{Text="AIH Nonactivating Target "+Environment.ProcessId,StartPosition=FormStartPosition.Manual,Bounds=target.Bounds,TopMost=true,BackColor=Color.FromArgb(224,233,245)})
            {
                passive.Show();await Task.Delay(120);
                await Show(card,anchor);
                OutsideClick(card,passive);await Task.Delay(350);
                Check(!card.Visible&&passive.Clicks==1,"actual outside click on nonactivating surface dismisses without swallowing click");
                passive.Close();
            }
            await Show(card,anchor);Key(card,27);await Task.Delay(150);
            Check(!card.Visible,"actual Escape key dismisses card");
            await Show(card,anchor);Key(card,40);await Task.Delay(80);
            Check(card.Controls.Cast<Control>().Single(c=>c.AccessibleName=="退出 AIH 桌面助手").Focused,"actual Down key focuses Quit");
            Key(card,38);await Task.Delay(80);
            Check(card.Controls.Cast<Control>().Single(c=>c.AccessibleName=="打开启动器").Focused,"actual Up key focuses Open");
            int before=opens;Key(card,13);await Task.Delay(150);
            Check(!card.Visible&&opens==before+1,"actual Enter opens exactly once and dismisses card");
            await Show(card,anchor);Key(card,9);await Task.Delay(80);
            Check(card.Controls.Cast<Control>().Single(c=>c.AccessibleName=="退出 AIH 桌面助手").Focused,"actual Tab key focuses Quit");
            before=quits;Key(card,32);await Task.Delay(150);
            Check(!card.Visible&&quits==before+1,"actual Space activates Quit exactly once and dismisses card");
            var corners=new[]{new Point(work.Left+2,work.Top+2),new Point(work.Right-2,work.Top+2),new Point(work.Left+2,work.Bottom-2),anchor};
            for(int corner=0;corner<corners.Length;corner++)
            {
                await Show(card,corners[corner]);
                Check(work.Contains(card.Bounds),$"display {index} corner {corner} clamps to actual work area");
                Screenshot(card,$"display-{index}-corner-{corner}");
                card.ToggleAt(corners[corner],"Alt+Space");Check(!card.Visible,"repeat toggle closes");
            }
            card.Dismiss();await Task.Delay(180);
            card.RequestToggle(anchor,"Alt+Space");card.Dismiss();await Task.Delay(200);
            Check(!card.Visible,"cancelled delayed request never opens");
            index++;
        }
        log.WriteLine("PASS_COMPLETE_NATIVE_INTERACTIVE");
    }
    [STAThread] private static void Main(string[] args)
    {
        if (IsolatedDesktop.HandleEntry(args)) return;
        Application.SetUnhandledExceptionMode(UnhandledExceptionMode.CatchException);
        ApplicationConfiguration.Initialize();
        string label=args.FirstOrDefault(x=>x.StartsWith("--label="))?.Split('=',2)[1]??"interactive";
        label=Regex.Replace(label,"[^a-zA-Z0-9_-]","_");
        expectedDpi=int.TryParse(args.FirstOrDefault(x=>x.StartsWith("--expected-dpi="))?.Split('=',2)[1],out var d)?d:0;
        int screens=int.TryParse(args.FirstOrDefault(x=>x.StartsWith("--expected-screens="))?.Split('=',2)[1],out var n)?n:1;
        expectedArchitecture=args.FirstOrDefault(x=>x.StartsWith("--expected-arch="))?.Split('=',2)[1]??"";
        evidence=args.FirstOrDefault(x=>x.StartsWith("--output="))?.Split('=',2)[1]??Path.Combine(AppContext.BaseDirectory,"tray-acceptance-"+label);
        Directory.CreateDirectory(evidence);
        using var writer=new StreamWriter(Path.Combine(evidence,"acceptance.log"),false){AutoFlush=true};log=writer;
        Console.SetError(writer);
        using var target=new Form{Text="AIH Tray Acceptance Target "+Environment.ProcessId,StartPosition=FormStartPosition.Manual,AutoScaleMode=AutoScaleMode.None,BackColor=Color.FromArgb(237,241,247),ShowInTaskbar=true};
        target.Controls.Add(new Label{Text="AI Home Launch\nNative tray acceptance target",AutoSize=true,Location=new Point(20,30)});
        using var card=new LauncherTrayPopover(()=>opens++,()=>quits++);
        card.Activated+=(_,_)=>WindowState(card,"card-activated");
        card.Deactivate+=(_,_)=>WindowState(card,"card-deactivated");
        card.VisibleChanged+=(_,_)=>WindowState(card,"card-visibility");
        target.Activated+=(_,_)=>WindowState(card,"target-activated");
        target.Deactivate+=(_,_)=>WindowState(card,"target-deactivated");
        Application.ThreadException+=(_,eventArgs)=>{
            Environment.ExitCode=1;log.WriteLine("FAIL_UI_EXCEPTION "+eventArgs.Exception);
            try{WindowState(card,"ui-exception");DiagnoseOwnWindows();}catch(Exception diagnostic){log.WriteLine("DIAGNOSTIC_FAILURE "+diagnostic);}
            card.Dismiss();target.Close();
        };
        var cursor=Cursor.Position;
        target.Shown+=async (_,_)=>{
            try {await Run(target,card,screens);}
            catch(Exception ex){Environment.ExitCode=1;log.WriteLine("FAIL_FINAL "+ex);DiagnoseOwnWindows();}
            finally{card.Dismiss();if(GetForegroundWindow()==target.Handle||GetForegroundWindow()==card.Handle)SetCursorPos(cursor.X,cursor.Y);target.Close();}
        };
        Application.Run(target);
    }
}
