using System.ComponentModel;
using System.Diagnostics;
using System.Reflection;
using System.Runtime.InteropServices;
using System.Text;
using System.Text.RegularExpressions;

// Optional acceptance-only harness. It never changes an account, ACL, token,
// lock state, or existing desktop window. The production helper does not use it.
internal static class IsolatedDesktop
{
    private const string ParentFlag = "--isolated-desktop";
    private const string ChildPrefix = "--isolated-child-desktop=";
    private const string DesktopPrefix = "AIHTrayAcceptance-";
    private const uint ReadObjects = 0x0001, CreateWindow = 0x0002, CreateMenu = 0x0004;
    private const uint HookControl = 0x0008, Enumerate = 0x0040, WriteObjects = 0x0080, Switch = 0x0100;
    private const uint Suspended = 0x00000004, ObjectSignaled = 0, WaitTimeout = 258, WaitFailed = 0xffffffff;
    private static string expectedDesktop = "Default";
    internal static string ExpectedInputDesktop => expectedDesktop;

    [StructLayout(LayoutKind.Sequential, CharSet = CharSet.Unicode)]
    private struct StartupInfo
    {
        public uint cb;
        public IntPtr reserved;
        public string? desktop, title;
        public uint x, y, xSize, ySize, xChars, yChars, fill, flags;
        public ushort show, reservedBytes;
        public IntPtr reservedData, stdin, stdout, stderr;
    }
    [StructLayout(LayoutKind.Sequential)]
    private struct ProcessInformation
    {
        public IntPtr process, thread;
        public uint processId, threadId;
    }
    [DllImport("user32.dll", CharSet = CharSet.Unicode, SetLastError = true, ExactSpelling = true)]
    private static extern IntPtr CreateDesktopW(string name, IntPtr device, IntPtr mode, uint flags, uint access, IntPtr security);
    [DllImport("user32.dll", SetLastError = true)] private static extern bool SwitchDesktop(IntPtr desktop);
    [DllImport("user32.dll", SetLastError = true)] private static extern bool SetThreadDesktop(IntPtr desktop);
    [DllImport("user32.dll", SetLastError = true)] private static extern IntPtr OpenInputDesktop(uint flags, bool inherit, uint access);
    [DllImport("user32.dll", SetLastError = true)] private static extern bool CloseDesktop(IntPtr desktop);
    [DllImport("user32.dll")] private static extern IntPtr GetThreadDesktop(uint thread);
    [DllImport("user32.dll")] private static extern IntPtr GetProcessWindowStation();
    [DllImport("user32.dll", CharSet = CharSet.Unicode, SetLastError = true, ExactSpelling = true)]
    private static extern bool GetUserObjectInformationW(IntPtr handle, int index, StringBuilder value, uint length, out uint needed);
    [DllImport("kernel32.dll")] private static extern uint GetCurrentThreadId();
    [DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true, ExactSpelling = true)]
    private static extern bool CreateProcessW(string application, StringBuilder command, IntPtr processSecurity,
        IntPtr threadSecurity, bool inheritHandles, uint flags, IntPtr environment, string directory,
        ref StartupInfo startup, out ProcessInformation information);
    [DllImport("kernel32.dll", SetLastError = true)] private static extern uint ResumeThread(IntPtr thread);
    [DllImport("kernel32.dll", SetLastError = true)] private static extern uint WaitForSingleObject(IntPtr handle, uint milliseconds);
    [DllImport("kernel32.dll", SetLastError = true)] private static extern bool GetExitCodeProcess(IntPtr process, out uint code);
    [DllImport("kernel32.dll", SetLastError = true)] private static extern bool TerminateProcess(IntPtr process, uint code);
    [DllImport("kernel32.dll", SetLastError = true)] private static extern bool CloseHandle(IntPtr handle);

    private static Exception Error(string action) => new Win32Exception(Marshal.GetLastWin32Error(), action);
    private static string ObjectName(IntPtr handle)
    {
        if (handle == IntPtr.Zero) throw new InvalidOperationException("Window station or desktop handle is unavailable");
        var buffer = new StringBuilder(256);
        if (!GetUserObjectInformationW(handle, 2, buffer, (uint)buffer.Capacity * 2, out _))
            throw Error("GetUserObjectInformationW");
        return buffer.ToString();
    }
    private static string CurrentInputName()
    {
        var input = OpenInputDesktop(0, false, ReadObjects);
        if (input == IntPtr.Zero) throw Error("OpenInputDesktop");
        try { return ObjectName(input); }
        finally { CloseDesktop(input); }
    }
    internal static bool IsExpectedInputDesktop()
    {
        try { return CurrentInputName() == expectedDesktop && ObjectName(GetProcessWindowStation()) == "WinSta0"; }
        catch { return false; }
    }
    internal static bool IsExpectedThreadDesktop()
    {
        try { return ObjectName(GetThreadDesktop(GetCurrentThreadId())) == expectedDesktop &&
            ObjectName(GetProcessWindowStation()) == "WinSta0"; }
        catch { return false; }
    }
    private static string OutputDirectory(string[] args)
    {
        string label = args.FirstOrDefault(a => a.StartsWith("--label=", StringComparison.Ordinal))?.Split('=', 2)[1] ?? "interactive";
        label = Regex.Replace(label, "[^a-zA-Z0-9_-]", "_");
        return Path.GetFullPath(args.FirstOrDefault(a => a.StartsWith("--output=", StringComparison.Ordinal))?.Split('=', 2)[1]
            ?? Path.Combine(AppContext.BaseDirectory, "tray-acceptance-" + label));
    }

    // true means this invocation is the parent harness (or failed preflight),
    // and Main must return before creating any WinForms window or input hook.
    internal static bool HandleEntry(string[] args)
    {
        bool parent = args.Contains(ParentFlag, StringComparer.Ordinal);
        var children = args.Where(a => a.StartsWith(ChildPrefix, StringComparison.Ordinal)).ToArray();
        if (!parent && children.Length == 0) return false;
        try
        {
            if (parent && children.Length != 0) throw new InvalidOperationException("Nested isolated-desktop flags are invalid");
            if (children.Length != 0)
            {
                if (children.Length != 1) throw new InvalidOperationException("Expected exactly one child desktop");
                string name = children[0][ChildPrefix.Length..];
                if (!Regex.IsMatch(name, "^" + DesktopPrefix + "[0-9a-f]{32}$", RegexOptions.CultureInvariant))
                    throw new InvalidOperationException("Invalid isolated child desktop name");
                expectedDesktop = name;
                if (!Environment.UserInteractive || !IsExpectedInputDesktop() || !IsExpectedThreadDesktop())
                    throw new InvalidOperationException("Child is not on its exact unlocked interactive desktop");
                return false;
            }
            Environment.ExitCode = RunOnNativeWorker(args);
        }
        catch (Exception ex)
        {
            Environment.ExitCode = 1;
            try { Directory.CreateDirectory(OutputDirectory(args));
                File.WriteAllText(Path.Combine(OutputDirectory(args), "isolated-entry-failure.log"), ex + Environment.NewLine); }
            catch { Console.Error.WriteLine(ex); }
        }
        return true;
    }

    // The STA entry thread can already own implicit runtime/OLE windows.
    // Desktop ownership changes belong on a fresh non-UI MTA thread.
    private static int RunOnNativeWorker(string[] args)
    {
        int result = 1;
        Exception? failure = null;
        var worker = new Thread(() =>
        {
            try { result = RunParent(args); }
            catch (Exception ex) { failure = ex; }
        }) { Name = "AIH isolated desktop owner", IsBackground = false };
        worker.SetApartmentState(ApartmentState.MTA);
        worker.Start();
        worker.Join();
        if (failure is not null) throw new InvalidOperationException("Isolated desktop worker failed", failure);
        return result;
    }

    private static void RestoreThreadDesktop(IntPtr original)
    {
        if (ObjectName(GetThreadDesktop(GetCurrentThreadId())) != "Default" && !SetThreadDesktop(original))
            throw Error("Restore original thread desktop");
        if (ObjectName(GetThreadDesktop(GetCurrentThreadId())) != "Default")
            throw new InvalidOperationException("Restored thread desktop is not Default");
    }

    // Always quote, including empty arguments and trailing backslashes. This is
    // the Windows CRT/CommandLineToArgvW escaping convention, not shell quoting.
    private static string Quote(string value)
    {
        if (value.Contains('\0')) throw new ArgumentException("NUL is not a command-line argument");
        var result = new StringBuilder("\"");
        int slashes = 0;
        foreach (char c in value)
        {
            if (c == '\\') { slashes++; continue; }
            if (c == '"') { result.Append('\\', slashes * 2 + 1); result.Append(c); }
            else { result.Append('\\', slashes); result.Append(c); }
            slashes = 0;
        }
        result.Append('\\', slashes * 2); result.Append('"');
        return result.ToString();
    }

    private static int RunParent(string[] args)
    {
        string directory = OutputDirectory(args);
        Directory.CreateDirectory(directory);
        using var log = new StreamWriter(Path.Combine(directory, "isolated-desktop.log"), false) { AutoFlush = true };
        bool failed = false, childFinished = false, switched = false;
        int result = 1;
        IntPtr originalThread = IntPtr.Zero, originalInput = IntPtr.Zero, created = IntPtr.Zero;
        var child = new ProcessInformation();
        string name = DesktopPrefix + Guid.NewGuid().ToString("N");
        void Write(string value) { try { log.WriteLine(value); } catch { failed = true; } }
        void CleanupFailure(string action, Exception? error = null)
        { failed = true; Write("FAIL_CLEANUP " + action + (error is null ? "" : ": " + error)); }
        try
        {
            if (!Environment.UserInteractive || ObjectName(GetProcessWindowStation()) != "WinSta0")
                throw new InvalidOperationException("Isolated acceptance requires the logged-in interactive WinSta0");
            originalThread = GetThreadDesktop(GetCurrentThreadId()); // borrowed, never CloseDesktop this handle
            if (ObjectName(originalThread) != "Default") throw new InvalidOperationException("Parent thread desktop is not Default");
            originalInput = OpenInputDesktop(0, false, ReadObjects | Switch);
            if (originalInput == IntPtr.Zero) throw Error("Open original input desktop with existing permissions");
            if (ObjectName(originalInput) != "Default") throw new InvalidOperationException("Initial input desktop is not Default; no switch attempted");
            Write("PARENT_DEFAULT_VERIFIED");
            Write("THREAD_BEFORE_CREATE " + ObjectName(GetThreadDesktop(GetCurrentThreadId())));
            created = CreateDesktopW(name, IntPtr.Zero, IntPtr.Zero, 0,
                ReadObjects | CreateWindow | CreateMenu | HookControl | Enumerate | WriteObjects | Switch, IntPtr.Zero);
            if (created == IntPtr.Zero) throw Error("CreateDesktopW with default security descriptor");
            Write("CREATED_DESKTOP " + name);
            // CreateDesktop can associate the calling thread with the new
            // desktop. Keep the parent on its original desktop before spawning.
            Write("THREAD_AFTER_CREATE " + ObjectName(GetThreadDesktop(GetCurrentThreadId())));
            RestoreThreadDesktop(originalThread);

            string application = Environment.ProcessPath ?? throw new InvalidOperationException("Current executable path is unavailable");
            application = Path.GetFullPath(application);
            var arguments = new List<string>();
            if (Path.GetFileNameWithoutExtension(application).Equals("dotnet", StringComparison.OrdinalIgnoreCase))
            {
                string entry = Assembly.GetEntryAssembly()?.Location ?? "";
                if (entry.Length == 0) throw new InvalidOperationException("dotnet-hosted entry assembly path is unavailable");
                arguments.Add(Path.GetFullPath(entry));
            }
            arguments.AddRange(args.Where(a => a != ParentFlag));
            arguments.Add(ChildPrefix + name);
            var command = new StringBuilder(Quote(application) + " " + string.Join(" ", arguments.Select(Quote)));
            if (command.Length >= 32767) throw new ArgumentException("Windows command line is too long");
            var startup = new StartupInfo { cb = (uint)Marshal.SizeOf<StartupInfo>(), desktop = "WinSta0\\" + name };
            if (!CreateProcessW(application, command, IntPtr.Zero, IntPtr.Zero, false, Suspended, IntPtr.Zero,
                Environment.CurrentDirectory, ref startup, out child)) throw Error("CreateProcessW on isolated desktop with current token");
            Write("CHILD_CREATED " + child.processId);
            if (CurrentInputName() != "Default") throw new InvalidOperationException("Input desktop changed before switch; no switch attempted");
            if (!SwitchDesktop(created)) throw Error("SwitchDesktop to own acceptance desktop");
            switched = true;
            if (CurrentInputName() != name) throw new InvalidOperationException("Isolated input desktop did not become current");
            if (ResumeThread(child.thread) == uint.MaxValue) throw Error("Resume own acceptance child");
            var clock = Stopwatch.StartNew();
            while (true)
            {
                uint wait = WaitForSingleObject(child.process, 250);
                if (wait == ObjectSignaled) { childFinished = true; break; }
                if (wait == WaitFailed) throw Error("Wait for own acceptance child");
                if (wait != WaitTimeout) throw new InvalidOperationException("Unexpected process wait result: " + wait);
                if (clock.ElapsedMilliseconds > 120000) throw new TimeoutException("Isolated acceptance child exceeded 120 seconds");
            }
            if (!GetExitCodeProcess(child.process, out uint code)) throw Error("Get own acceptance child exit code");
            result = unchecked((int)code); Write("CHILD_EXIT " + code);
            string content = File.ReadAllText(Path.Combine(directory, "acceptance.log"));
            if (code != 0 || !content.Split('\n').Any(line => line.TrimEnd('\r') == "INPUT_DESKTOP " + name) ||
                !content.Split('\n').Any(line => line.TrimEnd('\r') == "PASS_COMPLETE_NATIVE_INTERACTIVE"))
                throw new InvalidOperationException("Child exit, unique desktop identity, and current-run completion marker did not all pass");
            Write("PASS_CHILD_NATIVE_MATRIX " + name);
        }
        catch (Exception ex) { failed = true; Write("FAIL_ISOLATED " + ex); }
        finally
        {
            if (child.process != IntPtr.Zero && !childFinished)
            {
                try
                {
                    if (WaitForSingleObject(child.process, 0) != ObjectSignaled)
                    {
                        if (!TerminateProcess(child.process, 1) && WaitForSingleObject(child.process, 0) != ObjectSignaled)
                            throw Error("Terminate only own acceptance child");
                        if (WaitForSingleObject(child.process, 10000) != ObjectSignaled)
                            throw new InvalidOperationException("Own child did not terminate during cleanup");
                    }
                    Write("OWN_CHILD_STOPPED");
                }
                catch (Exception ex) { CleanupFailure("child", ex); }
            }
            if (created != IntPtr.Zero && originalThread != IntPtr.Zero)
            {
                try
                {
                    RestoreThreadDesktop(originalThread);
                    Write("RESTORED_THREAD_DEFAULT");
                }
                catch (Exception ex) { CleanupFailure("thread desktop", ex); }
            }
            if (switched && originalInput != IntPtr.Zero)
            {
                try
                {
                    string current = CurrentInputName();
                    if (current != name && current != "Default")
                        throw new InvalidOperationException("Input desktop changed externally; preserving that desktop");
                    if (!SwitchDesktop(originalInput)) throw Error("Restore original input desktop");
                    if (CurrentInputName() != "Default") throw new InvalidOperationException("Restored input desktop is not Default");
                    Write("RESTORED_INPUT_DEFAULT");
                }
                catch (Exception ex) { CleanupFailure("input desktop", ex); }
            }
            if (child.thread != IntPtr.Zero && !CloseHandle(child.thread)) CleanupFailure("close own thread handle", Error("CloseHandle"));
            if (child.process != IntPtr.Zero && !CloseHandle(child.process)) CleanupFailure("close own process handle", Error("CloseHandle"));
            if (created != IntPtr.Zero && !CloseDesktop(created)) CleanupFailure("close own desktop", Error("CloseDesktop"));
            if (originalInput != IntPtr.Zero && !CloseDesktop(originalInput)) CleanupFailure("close opened input handle", Error("CloseDesktop"));
        }
        if (failed) return 1;
        Write("PASS_COMPLETE_ISOLATED_DESKTOP");
        return failed ? 1 : result;
    }
}
