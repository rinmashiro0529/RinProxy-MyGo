param([int]$AppPid, [int]$Width, [int]$Height, [string]$Keys)
$ErrorActionPreference = 'Stop'
Add-Type @'
using System;
using System.ComponentModel;
using System.Runtime.InteropServices;
public static class DesktopProbe {
    [StructLayout(LayoutKind.Sequential)] public struct Rect { public int Left, Top, Right, Bottom; }
    [StructLayout(LayoutKind.Sequential)] struct Keyboard { public ushort vk, scan; public uint flags, time; public UIntPtr extra; }
    [StructLayout(LayoutKind.Sequential)] struct Mouse { public int x, y; public uint data, flags, time; public UIntPtr extra; }
    [StructLayout(LayoutKind.Explicit)] struct InputData { [FieldOffset(0)] public Keyboard key; [FieldOffset(0)] public Mouse mouse; }
    [StructLayout(LayoutKind.Sequential)] struct Input { public uint type; public InputData data; }
    public delegate bool EnumWindowsProc(IntPtr hwnd, IntPtr lParam);
    [DllImport("user32")] public static extern bool EnumWindows(EnumWindowsProc cb, IntPtr lParam);
    [DllImport("user32")] public static extern uint GetWindowThreadProcessId(IntPtr hwnd, out uint pid);
    [DllImport("user32")] public static extern bool IsWindowVisible(IntPtr hwnd);
    [DllImport("user32")] public static extern IntPtr GetWindow(IntPtr hwnd, uint cmd);
    [DllImport("user32")] public static extern bool ShowWindow(IntPtr hwnd, int cmd);
    [DllImport("user32")] public static extern IntPtr SetThreadDpiAwarenessContext(IntPtr context);
    [DllImport("user32")] public static extern uint GetDpiForWindow(IntPtr hwnd);
    [DllImport("user32")] public static extern uint GetDpiForSystem();
    [DllImport("user32")] public static extern bool GetWindowRect(IntPtr hwnd, out Rect rect);
    [DllImport("user32")] public static extern bool GetClientRect(IntPtr hwnd, out Rect rect);
    [DllImport("user32")] public static extern bool SetWindowPos(IntPtr hwnd, IntPtr after, int x, int y, int w, int h, uint flags);
    [DllImport("user32")] static extern bool SetForegroundWindow(IntPtr hwnd);
    [DllImport("user32")] static extern void SwitchToThisWindow(IntPtr hwnd, bool fAltTab);
    [DllImport("user32")] static extern bool BringWindowToTop(IntPtr hwnd);
    [DllImport("user32")] static extern IntPtr GetForegroundWindow();
    [DllImport("user32")] static extern bool AttachThreadInput(uint idAttach, uint idAttachTo, bool fAttach);
    [DllImport("kernel32")] static extern uint GetCurrentThreadId();
    [DllImport("user32")] static extern void keybd_event(byte vk, byte scan, uint flags, UIntPtr extra);
    [DllImport("user32", SetLastError=true)] static extern uint SendInput(uint count, Input[] inputs, int size);
    public static IntPtr FindMainWindow(int appPid) {
        IntPtr best = IntPtr.Zero;
        long bestArea = -1;
        EnumWindows((h, _) => {
            uint pid; GetWindowThreadProcessId(h, out pid);
            if ((int)pid != appPid || !IsWindowVisible(h) || GetWindow(h, 4) != IntPtr.Zero) return true;
            Rect r;
            if (GetWindowRect(h, out r)) {
                long w = r.Right - r.Left, ht = r.Bottom - r.Top;
                long area = w * ht;
                if (w >= 200 && ht >= 200 && area > bestArea) { best = h; bestArea = area; }
            }
            return true;
        }, IntPtr.Zero);
        return best;
    }
    public static void Chord(IntPtr hwnd, int[] vks) {
        SwitchToThisWindow(hwnd, true);
        SetWindowPos(hwnd, new IntPtr(-1), 0, 0, 0, 0, 0x0003);
        SetWindowPos(hwnd, new IntPtr(-2), 0, 0, 0, 0, 0x0003);
        SetForegroundWindow(hwnd);
        for(int i=0; i<20 && GetForegroundWindow()!=hwnd; i++) System.Threading.Thread.Sleep(25);
        if(GetForegroundWindow()!=hwnd) throw new Exception("Foreground denied; no input sent");
        var inputs = new Input[vks.Length*2];
        for(int i=0; i<inputs.Length; i++) {
            bool up = i >= vks.Length;
            inputs[i].type=1;
            inputs[i].data.key.vk=(ushort)vks[up ? inputs.Length-1-i : i];
            inputs[i].data.key.flags=up ? 2u : 0u;
        }
        if(SendInput((uint)inputs.Length, inputs, Marshal.SizeOf(typeof(Input)))!=inputs.Length) throw new Win32Exception(Marshal.GetLastWin32Error());
    }
}
'@
$hwnd = [DesktopProbe]::FindMainWindow($AppPid)
if ($hwnd -eq [IntPtr]::Zero) { $hwnd = (Get-Process -Id $AppPid).MainWindowHandle }
if (!$hwnd.ToInt64()) { throw 'No main window handle' }
$previous = [DesktopProbe]::SetThreadDpiAwarenessContext([IntPtr](-4)) # per-monitor aware V2, non-virtualized pixels
if ($previous -eq [IntPtr]::Zero) { throw 'Cannot obtain physical pixel coordinates' }
try {
    $dpi = [DesktopProbe]::GetDpiForWindow($hwnd)
    if (!$dpi) { throw 'Cannot determine window DPI' }
    $scale = $dpi / 96.0
    if ($Width -and $Height) {
        if (![DesktopProbe]::SetWindowPos($hwnd,[IntPtr]::Zero,0,0,[math]::Round($Width*$scale),[math]::Round($Height*$scale),0x16)) { throw 'SetWindowPos failed' }
    }
    if ($Keys) { [DesktopProbe]::Chord($hwnd,[int[]]$Keys.Split(',')) }
    $outer = New-Object DesktopProbe+Rect
    $client = New-Object DesktopProbe+Rect
    if (!([DesktopProbe]::GetWindowRect($hwnd,[ref]$outer) -and [DesktopProbe]::GetClientRect($hwnd,[ref]$client))) { throw 'Cannot read window bounds' }
    $w = $outer.Right-$outer.Left; $h = $outer.Bottom-$outer.Top
    [ordered]@{ hwnd=$hwnd.ToInt64(); systemDpi=[DesktopProbe]::GetDpiForSystem(); windowDpi=$dpi; scale=$scale; outerPx=@($w,$h); clientPx=@($client.Right,$client.Bottom); outerDip=@(($w/$scale),($h/$scale)) } | ConvertTo-Json -Compress
} finally { [void][DesktopProbe]::SetThreadDpiAwarenessContext($previous) }
