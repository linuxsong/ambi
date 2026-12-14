# Foreground watcher of a scripts/windows/vm-test.sh job (D3404).
# run.cmd starts it in the background before the tests:
#   powershell -File vm-foreground.ps1 -Log <file> -Stop <file>
# It minimizes the console windows (the agent's cmd.exe runs in Windows
# Terminal or conhost), so they neither cover the test windows nor take the
# foreground back when a test window closes, then appends to the log every
# change of the foreground window, with its class, title and process, and
# every window minimized, restored, shown, cloaked or uncloaked, every focus
# and mouse capture change, and where the cursor was and which windows lay
# under it when no window had the foreground, until the stop file appears.
# A WinEvent hook reports changes that last only milliseconds; polling adds
# the moments without a foreground window, which raise no event. It writes
# nothing to standard output.
param([Parameter(Mandatory)][string]$Log, [Parameter(Mandatory)][string]$Stop)

$ErrorActionPreference = 'Stop'

try {
	Add-Type -TypeDefinition @'
using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.IO;
using System.Runtime.InteropServices;
using System.Text;

public static class AmbiForeground {
	delegate void WinEventProc(IntPtr hook, uint ev, IntPtr hwnd, int obj, int child, uint thread, uint time);

	[StructLayout(LayoutKind.Sequential)]
	struct MSG { public IntPtr hwnd; public uint message; public IntPtr wParam, lParam; public uint time; public int x, y; }

	[DllImport("user32.dll")] static extern IntPtr GetForegroundWindow();
	[DllImport("user32.dll", CharSet = CharSet.Unicode)] static extern int GetClassNameW(IntPtr hwnd, StringBuilder name, int size);
	[DllImport("user32.dll", CharSet = CharSet.Unicode)] static extern int GetWindowTextW(IntPtr hwnd, StringBuilder text, int size);
	[DllImport("user32.dll")] static extern uint GetWindowThreadProcessId(IntPtr hwnd, out uint pid);
	[DllImport("user32.dll")] static extern bool IsWindowVisible(IntPtr hwnd);
	[DllImport("user32.dll")] static extern bool ShowWindowAsync(IntPtr hwnd, int cmd);
	[DllImport("user32.dll", CharSet = CharSet.Unicode)] static extern IntPtr FindWindowExW(IntPtr parent, IntPtr after, string cls, string title);
	[DllImport("user32.dll")] static extern IntPtr SetWinEventHook(uint min, uint max, IntPtr module, WinEventProc proc, uint pid, uint thread, uint flags);
	[DllImport("user32.dll")] static extern bool UnhookWinEvent(IntPtr hook);
	[DllImport("user32.dll")] static extern uint MsgWaitForMultipleObjects(uint count, IntPtr[] handles, bool all, uint ms, uint mask);
	[DllImport("user32.dll")] static extern bool PeekMessageW(out MSG msg, IntPtr hwnd, uint min, uint max, uint remove);
	[DllImport("user32.dll")] static extern bool TranslateMessage(ref MSG msg);
	[DllImport("user32.dll")] static extern IntPtr DispatchMessageW(ref MSG msg);
	[DllImport("user32.dll")] static extern bool GetCursorPos(out POINT pt);
	[DllImport("user32.dll")] static extern IntPtr WindowFromPoint(POINT pt);
	[DllImport("user32.dll")] static extern IntPtr GetAncestor(IntPtr hwnd, uint flags);
	[DllImport("user32.dll")] static extern IntPtr GetTopWindow(IntPtr hwnd);
	[DllImport("user32.dll")] static extern IntPtr GetWindow(IntPtr hwnd, uint cmd);
	[DllImport("user32.dll")] static extern bool GetWindowRect(IntPtr hwnd, out RECT rect);
	[DllImport("user32.dll")] static extern int GetWindowLongW(IntPtr hwnd, int index);
	[DllImport("user32.dll")] static extern bool IsHungAppWindow(IntPtr hwnd);
	[DllImport("dwmapi.dll")] static extern int DwmGetWindowAttribute(IntPtr hwnd, uint attr, out int value, int size);

	[StructLayout(LayoutKind.Sequential)]
	struct POINT { public int x, y; }

	[StructLayout(LayoutKind.Sequential)]
	struct RECT { public int left, top, right, bottom; }

	const uint EventForeground = 0x3, EventCaptureStart = 0x8, EventCaptureEnd = 0x9,
		EventMinimizeStart = 0x16, EventMinimizeEnd = 0x17, EventShow = 0x8002, EventFocus = 0x8005,
		EventCloaked = 0x8017, EventUncloaked = 0x8018;

	static string log;
	static WinEventProc proc = OnEvent; // kept alive while hooked
	static IntPtr last;
	static Dictionary<uint, string> names = new Dictionary<uint, string>();

	static void Write(string line) {
		File.AppendAllText(log, DateTime.Now.ToString("HH:mm:ss.fff") + " " + line + "\r\n");
	}

	static string Describe(IntPtr hwnd) {
		if (hwnd == IntPtr.Zero) return "no window";
		var cls = new StringBuilder(256);
		var text = new StringBuilder(256);
		GetClassNameW(hwnd, cls, cls.Capacity);
		GetWindowTextW(hwnd, text, text.Capacity);
		uint pid;
		GetWindowThreadProcessId(hwnd, out pid);
		string name;
		if (!names.TryGetValue(pid, out name)) {
			name = "?";
			try { name = Process.GetProcessById((int)pid).ProcessName; } catch (Exception) {}
			names[pid] = name;
		}
		return String.Format("0x{0:x} class \"{1}\" title \"{2}\" pid {3} ({4})", hwnd.ToInt64(), cls, text, pid, name);
	}

	// Cursor describes the cursor position and the top-level window under
	// it, which would take an injected click.
	static string Cursor() {
		POINT pt;
		if (!GetCursorPos(out pt)) return "cursor unknown";
		return String.Format("cursor {0},{1} over {2}", pt.x, pt.y, Describe(GetAncestor(WindowFromPoint(pt), 2))); // GA_ROOT
	}

	// Stack lists, top to bottom, the visible top-level windows whose
	// rectangles contain the cursor, down to the first one that is enabled
	// and neither transparent nor cloaked. WindowFromPoint skips disabled
	// and transparent windows, which can still take a click.
	static string Stack() {
		POINT pt;
		if (!GetCursorPos(out pt)) return "";
		var sb = new StringBuilder();
		int n = 0;
		for (IntPtr hwnd = GetTopWindow(IntPtr.Zero); hwnd != IntPtr.Zero && n < 8; hwnd = GetWindow(hwnd, 2)) { // GW_HWNDNEXT
			if (!IsWindowVisible(hwnd)) continue;
			RECT r;
			if (!GetWindowRect(hwnd, out r) || pt.x < r.left || pt.x >= r.right || pt.y < r.top || pt.y >= r.bottom) continue;
			int style = GetWindowLongW(hwnd, -16), ex = GetWindowLongW(hwnd, -20); // GWL_STYLE, GWL_EXSTYLE
			int cloaked;
			if (DwmGetWindowAttribute(hwnd, 14, out cloaked, 4) != 0) cloaked = 0; // DWMWA_CLOAKED
			bool disabled = (style & 0x08000000) != 0, transparent = (ex & 0x20) != 0; // WS_DISABLED, WS_EX_TRANSPARENT
			sb.AppendFormat("\r\n    {0} style 0x{1:x} ex 0x{2:x}{3}{4}{5}", Describe(hwnd), style, ex,
				disabled ? " disabled" : "", cloaked != 0 ? " cloaked " + cloaked : "", IsHungAppWindow(hwnd) ? " hung" : "");
			n++;
			if (!disabled && !transparent && cloaked == 0) break;
		}
		return sb.ToString();
	}

	static void OnEvent(IntPtr hook, uint ev, IntPtr hwnd, int obj, int child, uint thread, uint time) {
		if (ev == EventFocus) {
			Write("focus " + Describe(hwnd));
			return;
		}
		if (obj != 0) return; // OBJID_WINDOW
		switch (ev) {
		case EventCaptureStart:
			Write("capture " + Describe(hwnd) + ", " + Cursor());
			break;
		case EventCaptureEnd:
			Write("capture released by " + Describe(hwnd));
			break;
		case EventShow:
			if (GetAncestor(hwnd, 2) == hwnd) Write("shown " + Describe(hwnd)); // top-level only
			break;
		case EventCloaked:
		case EventUncloaked:
			if (GetAncestor(hwnd, 2) == hwnd) { // top-level only
				RECT r;
				GetWindowRect(hwnd, out r);
				Write(String.Format("{0} {1} at {2},{3} {4}x{5}", ev == EventCloaked ? "cloaked" : "uncloaked",
					Describe(hwnd), r.left, r.top, r.right - r.left, r.bottom - r.top));
			}
			break;
		case EventForeground:
			last = hwnd;
			Write("foreground " + Describe(hwnd));
			break;
		case EventMinimizeStart:
			Write("minimized " + Describe(hwnd));
			break;
		case EventMinimizeEnd:
			Write("restored " + Describe(hwnd));
			break;
		}
	}

	public static void Run(string logPath, string stopPath) {
		log = logPath;
		last = GetForegroundWindow();
		Write("foreground at start: " + Describe(last));
		var hooks = new[] {
			SetWinEventHook(EventForeground, EventForeground, IntPtr.Zero, proc, 0, 0, 0),
			SetWinEventHook(EventCaptureStart, EventCaptureEnd, IntPtr.Zero, proc, 0, 0, 0),
			SetWinEventHook(EventMinimizeStart, EventMinimizeEnd, IntPtr.Zero, proc, 0, 0, 0),
			SetWinEventHook(EventShow, EventShow, IntPtr.Zero, proc, 0, 0, 0),
			SetWinEventHook(EventFocus, EventFocus, IntPtr.Zero, proc, 0, 0, 0),
			SetWinEventHook(EventCloaked, EventUncloaked, IntPtr.Zero, proc, 0, 0, 0),
		};
		foreach (var cls in new[] { "CASCADIA_HOSTING_WINDOW_CLASS", "ConsoleWindowClass" }) {
			for (IntPtr hwnd = IntPtr.Zero; ; ) {
				hwnd = FindWindowExW(IntPtr.Zero, hwnd, cls, null);
				if (hwnd == IntPtr.Zero) break;
				if (!IsWindowVisible(hwnd)) continue;
				Write("minimizing console " + Describe(hwnd));
				ShowWindowAsync(hwnd, 6); // SW_MINIMIZE
			}
		}
		while (!File.Exists(stopPath)) {
			MsgWaitForMultipleObjects(0, null, false, 100, 0x4FF); // QS_ALLINPUT
			MSG msg;
			while (PeekMessageW(out msg, IntPtr.Zero, 0, 0, 1)) { // PM_REMOVE
				TranslateMessage(ref msg);
				DispatchMessageW(ref msg);
			}
			if (last != IntPtr.Zero && GetForegroundWindow() == IntPtr.Zero) {
				last = IntPtr.Zero;
				Write("foreground no window, " + Cursor() + "; windows at the cursor:" + Stack());
			}
		}
		foreach (var h in hooks) UnhookWinEvent(h);
		Write("stopped");
	}
}
'@
	[AmbiForeground]::Run($Log, $Stop)
} catch {
	[IO.File]::AppendAllText($Log, (Get-Date).ToString('HH:mm:ss.fff') + ' error: ' + $_ + "`r`n")
}
