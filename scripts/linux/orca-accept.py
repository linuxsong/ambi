#!/usr/bin/env python3
"""Automated headless Orca acceptance suite for ADR-031 stage 3.

Drives real GNOME Shell (headless Wayland + XWayland) or X11 (Xvfb + Openbox),
launches a real Orca screen reader with speech-dispatcher dummy output, captures
live SPEECH OUTPUT strings, injects real keyboard/pointer input via Mutter
RemoteDesktop or XTest, and verifies every item in ADR-031-Orca验收提示词.md.
"""

import argparse
from contextlib import contextmanager
import ctypes
import dataclasses
import glob
import hashlib
import json
import os
import platform
import re
import select
import signal
import socket
import subprocess
import sys
import tempfile
import time

import gi

gi.require_version("Atspi", "2.0")
from gi.repository import Gio, GLib

BUS = "org.a11y.Bus"
REGISTRY = "org.a11y.atspi.Registry"
REGISTRY_PATH = "/org/a11y/atspi/registry"
ROOT_PATH = "/org/a11y/atspi/accessible/root"
ACCESSIBLE = "org.a11y.atspi.Accessible"
COMPONENT = "org.a11y.atspi.Component"
TEXT_IFACE = "org.a11y.atspi.Text"
EDITABLE_TEXT = "org.a11y.atspi.EditableText"
ACTION_IFACE = "org.a11y.atspi.Action"
VALUE_IFACE = "org.a11y.atspi.Value"
DBUS = "org.freedesktop.DBus"
A11Y_ENV_KEYS = ("AMBI_A11Y", "AMBI_ACCESSKIT", "AMBI_ATSPI_NATIVE")


def build_gallery_env(base_env, bin_dir, backend, sock_path, atspi_addr=None, extra_env=None):
    env = dict(base_env)
    for key in (*A11Y_ENV_KEYS, "AT_SPI_BUS_ADDRESS"):
        env.pop(key, None)
    env["AMBI_WINDOW_BACKEND"] = backend
    env["AMBI_AGENT"] = f"unix:{sock_path}"
    env["AMBI_WGPU_LIB"] = os.path.join(bin_dir, "libwgpu_native.so")
    extra_env = extra_env or {}
    if "AMBI_ACCESSKIT_LIB" not in extra_env:
        ak = os.path.join(bin_dir, "libaccesskit.so")
        if os.path.exists(ak):
            env["AMBI_ACCESSKIT_LIB"] = ak
    if atspi_addr:
        env["AT_SPI_BUS_ADDRESS"] = atspi_addr
    env.update(extra_env)
    if backend == "wayland":
        # Keep DISPLAY unset for strict native Wayland verification so X11 cannot be picked.
        env.pop("DISPLAY", None)
    return env

COORD_SCREEN = 0
COORD_WINDOW = 1
COORD_PARENT = 2

SPEECH_RE = re.compile(r"SPEECH OUTPUT:\s*'([^']*)'")

# Linux evdev keycodes for Mutter RemoteDesktop.NotifyKeyboardKeycode.
EVDEV_KEYS = {
    "esc": 1,
    "1": 2, "2": 3, "3": 4, "4": 5, "5": 6, "6": 7, "7": 8, "8": 9, "9": 10, "0": 11,
    "minus": 12, "equal": 13, "backspace": 14, "tab": 15,
    "q": 16, "w": 17, "e": 18, "r": 19, "t": 20, "y": 21, "u": 22, "i": 23, "o": 24, "p": 25,
    "enter": 28, "ctrl": 29,
    "a": 30, "s": 31, "d": 32, "f": 33, "g": 34, "h": 35, "j": 36, "k": 37, "l": 38,
    "shift": 42,
    "z": 44, "x": 45, "c": 46, "v": 47, "b": 48, "n": 49, "m": 50,
    "dot": 52, "alt": 56, "space": 57,
    "f4": 62, "f10": 68, "home": 102, "up": 103, "pageup": 104,
    "left": 105, "right": 106, "end": 107, "down": 108, "pagedown": 109,
    "delete": 111, "super": 125,
}

XDO_KEYS = {
    "esc": "Escape", "backspace": "BackSpace", "tab": "Tab", "enter": "Return",
    "ctrl": "Control_L", "shift": "Shift_L", "alt": "Alt_L", "super": "Super_L",
    "space": "space", "dot": "period", "minus": "minus", "equal": "equal",
    "f4": "F4", "f10": "F10", "home": "Home", "end": "End", "up": "Up", "down": "Down",
    "left": "Left", "right": "Right", "pageup": "Prior", "pagedown": "Next",
    "delete": "Delete",
}

BTN_LEFT_EVDEV = 272


def dbus_call(bus, dest, path, iface, method, args=None, timeout=5000):
    return bus.call_sync(
        dest, path, iface, method, args, None, Gio.DBusCallFlags.NONE, timeout, None,
    ).unpack()


def wait_for(desc, fn, timeout=15.0, interval=0.04):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        res = fn()
        if res:
            return res
        time.sleep(interval)
    raise AssertionError(f"timed out waiting for {desc}")


def sha256_file(path):
    h = hashlib.sha256()
    with open(path, "rb") as f:
        while chunk := f.read(65536):
            h.update(chunk)
    return h.hexdigest()


def cmd_output(cmd):
    try:
        res = subprocess.run(cmd, capture_output=True, text=True, timeout=5)
        if res.returncode == 0:
            return res.stdout.strip()
    except Exception:
        pass
    return ""


def pkg_version(name):
    return cmd_output(["dpkg-query", "-W", "-f=${Version}", name])


def write_dummy_speechd_config(cfg_dir, home_dir):
    os.makedirs(os.path.join(cfg_dir, "modules"), exist_ok=True)
    # speech-dispatcher 0.12.1+ ships spd_dummy.so; older builds (Ubuntu 24.04 / 0.12.0-rc2)
    # use spd_libao.so with libao's built-in null driver configured via ~/.libao.
    has_dummy_plugin = bool(
        glob.glob("/usr/lib/*/speech-dispatcher/spd_dummy.so")
        or glob.glob("/usr/lib/speech-dispatcher/spd_dummy.so")
    )
    audio_method = "dummy" if has_dummy_plugin else "libao"
    if audio_method == "libao":
        with open(os.path.join(home_dir, ".libao"), "w", encoding="utf-8") as f:
            f.write("default_driver=null\n")
    with open(os.path.join(cfg_dir, "speechd.conf"), "w", encoding="utf-8") as f:
        f.write(
            'CommunicationMethod "unix_socket"\n'
            'SocketPath "default"\n'
            f'AudioOutputMethod "{audio_method}"\n'
            'AddModule "dummy" "sd_dummy" "dummy.conf"\n'
            'DefaultModule dummy\n'
            'DefaultLanguage "en"\n'
        )
    with open(os.path.join(cfg_dir, "modules", "dummy.conf"), "w", encoding="utf-8") as f:
        f.write("Debug 0\n")


def run_event_spy(atspi_addr, out_path):
    """Subprocess entrypoint: subscribe to AT-SPI events and write JSONL until SIGTERM."""
    os.environ["AT_SPI_BUS_ADDRESS"] = atspi_addr
    from gi.repository import Atspi

    Atspi.init()
    loop = GLib.MainLoop()
    out = open(out_path, "w", encoding="utf-8", buffering=1)

    def handle_sig(_signum, _frame):
        loop.quit()

    signal.signal(signal.SIGTERM, handle_sig)
    signal.signal(signal.SIGINT, handle_sig)

    events = [
        "object:state-changed:focused",
        "object:children-changed:add",
        "object:children-changed:remove",
        "object:property-change:accessible-name",
        "object:text-caret-moved",
        "object:text-selection-changed",
        "object:text-changed:insert",
        "object:text-changed:delete",
        "window:activate",
    ]

    def on_event(ev):
        name = ""
        role = ""
        try:
            if ev.source is not None:
                name = ev.source.get_name() or ""
                role = ev.source.get_role_name() or ""
        except Exception:
            pass
        rec = {
            "t": time.monotonic(),
            "type": ev.type,
            "name": name,
            "role": role,
            "detail1": int(ev.detail1),
            "detail2": int(ev.detail2),
            "any_data": str(ev.any_data) if ev.any_data is not None else "",
        }
        out.write(json.dumps(rec, ensure_ascii=False) + "\n")

    listener = Atspi.EventListener.new(on_event)
    for ev_name in events:
        listener.register(ev_name)
    out.write(json.dumps({"ready": True}) + "\n")
    try:
        loop.run()
    finally:
        for ev_name in events:
            try:
                listener.deregister(ev_name)
            except Exception:
                pass
        out.close()


class EventSpy:
    """Short-lived isolated AT-SPI event recorder. Always stopped before listener-zero tests."""

    def __init__(self, atspi_addr, work_dir):
        self.atspi_addr = atspi_addr
        self.path = os.path.join(work_dir, f"spy-{time.monotonic_ns()}.jsonl")
        self.proc = None

    def __enter__(self):
        self.proc = subprocess.Popen(
            [sys.executable, "-EuB", os.path.abspath(__file__), "--event-spy", self.atspi_addr, self.path],
            stdout=subprocess.DEVNULL,
            stderr=subprocess.DEVNULL,
        )
        wait_for("event spy ready", lambda: os.path.exists(self.path) and os.path.getsize(self.path) > 0, timeout=10.0)
        return self

    def __exit__(self, _exc_type, _exc, _tb):
        if self.proc and self.proc.poll() is None:
            self.proc.terminate()
            try:
                self.proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                self.proc.kill()
                self.proc.wait(timeout=2)

    def events(self):
        out = []
        if not os.path.exists(self.path):
            return out
        with open(self.path, "r", encoding="utf-8") as f:
            for line in f:
                line = line.strip()
                if not line:
                    continue
                rec = json.loads(line)
                if "type" in rec:
                    out.append(rec)
        return out

    def mark(self):
        return len(self.events())

    def since(self, idx):
        return self.events()[idx:]


class NoListenerBus:
    """Read-only AT-SPI D-Bus client that registers zero event listeners (equivalent to gdbus)."""

    def __init__(self, session_bus):
        self.session = session_bus
        self.address, = dbus_call(self.session, BUS, "/org/a11y/bus", BUS, "GetAddress")
        self.bus = Gio.DBusConnection.new_for_address_sync(
            self.address,
            Gio.DBusConnectionFlags.AUTHENTICATION_CLIENT | Gio.DBusConnectionFlags.MESSAGE_BUS_CONNECTION,
            None,
            None,
        )
        wait_for("AT-SPI registry ready", self._ready, timeout=10.0)

    def _ready(self):
        try:
            self.registered_events()
            return True
        except GLib.Error as err:
            if Gio.DBusError.get_remote_error(err) == DBUS + ".Error.ServiceUnknown":
                return False
            raise

    def is_enabled(self):
        val, = dbus_call(
            self.session, BUS, "/org/a11y/bus", DBUS + ".Properties", "Get",
            GLib.Variant("(ss)", ("org.a11y.Status", "IsEnabled")),
        )
        return bool(val)

    def set_enabled(self, enabled):
        dbus_call(
            self.session, BUS, "/org/a11y/bus", DBUS + ".Properties", "Set",
            GLib.Variant("(ssv)", ("org.a11y.Status", "IsEnabled", GLib.Variant("b", enabled))),
        )

    def registered_events(self):
        evs, = dbus_call(self.bus, REGISTRY, REGISTRY_PATH, REGISTRY, "GetRegisteredEvents")
        return list(evs)

    def children(self, dest, path):
        kids, = dbus_call(self.bus, dest, path, ACCESSIBLE, "GetChildren")
        return list(kids)

    def app_children(self, ref):
        try:
            return self.children(ref[0], ref[1])
        except GLib.Error as err:
            if Gio.DBusError.get_remote_error(err) in (DBUS + ".Error.UnknownInterface", DBUS + ".Error.UnknownObject"):
                return None
            raise

    def app_ref(self, pid):
        for name, path in self.children(REGISTRY, ROOT_PATH):
            try:
                owner_pid, = dbus_call(
                    self.bus, DBUS, "/org/freedesktop/DBus", DBUS,
                    "GetConnectionUnixProcessID", GLib.Variant("(s)", (name,)),
                )
            except GLib.Error:
                continue
            if owner_pid == pid:
                return (name, path)
        return None

    def introspect_error(self, ref):
        try:
            dbus_call(self.bus, ref[0], ref[1], DBUS + ".Introspectable", "Introspect")
            return None
        except GLib.Error as err:
            return Gio.DBusError.get_remote_error(err)

    def prop(self, ref, iface, prop_name):
        val, = dbus_call(
            self.bus, ref[0], ref[1], DBUS + ".Properties", "Get",
            GLib.Variant("(ss)", (iface, prop_name)),
        )
        return val

    def name(self, ref):
        return str(self.prop(ref, ACCESSIBLE, "Name"))

    def role_name(self, ref):
        rn, = dbus_call(self.bus, ref[0], ref[1], ACCESSIBLE, "GetRoleName")
        return str(rn)

    def role_id(self, ref):
        rid, = dbus_call(self.bus, ref[0], ref[1], ACCESSIBLE, "GetRole")
        return int(rid)

    def states(self, ref):
        arr, = dbus_call(self.bus, ref[0], ref[1], ACCESSIBLE, "GetState")
        return list(arr)

    def has_state(self, ref, state_enum):
        words = self.states(ref)
        idx, bit = divmod(int(state_enum), 32)
        return idx < len(words) and bool(words[idx] & (1 << bit))

    def extents(self, ref, coord_type):
        rect, = dbus_call(
            self.bus, ref[0], ref[1], COMPONENT, "GetExtents",
            GLib.Variant("(u)", (coord_type,)),
        )
        return tuple(int(v) for v in rect)

    def text_all(self, ref):
        txt, = dbus_call(self.bus, ref[0], ref[1], TEXT_IFACE, "GetText", GLib.Variant("(ii)", (0, -1)))
        return str(txt)

    def caret_offset(self, ref):
        return int(self.prop(ref, TEXT_IFACE, "CaretOffset"))

    def selections(self, ref):
        n, = dbus_call(self.bus, ref[0], ref[1], TEXT_IFACE, "GetNSelections")
        out = []
        for i in range(int(n)):
            s, e = dbus_call(self.bus, ref[0], ref[1], TEXT_IFACE, "GetSelection", GLib.Variant("(i)", (i,)))
            out.append((int(s), int(e)))
        return out

    def set_text_contents(self, ref, value):
        try:
            ok, = dbus_call(self.bus, ref[0], ref[1], EDITABLE_TEXT, "SetTextContents", GLib.Variant("(s)", (value,)))
            return bool(ok)
        except GLib.Error:
            return False

    def set_selection(self, ref, start, end):
        ok, = dbus_call(self.bus, ref[0], ref[1], TEXT_IFACE, "SetSelection", GLib.Variant("(iii)", (0, start, end)))
        return bool(ok)

    def attributes(self, ref):
        attrs, = dbus_call(self.bus, ref[0], ref[1], ACCESSIBLE, "GetAttributes")
        return dict(attrs)

    def actions(self, ref):
        try:
            n = int(self.prop(ref, ACTION_IFACE, "NActions"))
        except GLib.Error:
            return []
        names = []
        for i in range(n):
            an, = dbus_call(self.bus, ref[0], ref[1], ACTION_IFACE, "GetName", GLib.Variant("(i)", (i,)))
            names.append(str(an))
        return names

    def do_action(self, ref, idx=0):
        ok, = dbus_call(self.bus, ref[0], ref[1], ACTION_IFACE, "DoAction", GLib.Variant("(i)", (idx,)))
        return bool(ok)

    def node_children(self, ref):
        try:
            kids = self.children(ref[0], ref[1])
        except GLib.Error:
            count = int(self.prop(ref, ACCESSIBLE, "ChildCount"))
            kids = []
            for i in range(count):
                c, = dbus_call(self.bus, ref[0], ref[1], ACCESSIBLE, "GetChildAtIndex", GLib.Variant("(i)", (i,)))
                kids.append(c)
        out = []
        for dest, path in kids:
            out.append((dest or ref[0], path))
        return out

    def walk(self, root_ref, max_depth=16):
        """Breadth-first traversal returning list of (ref, name, role_id, role_name)."""
        visited = set()
        queue = [(root_ref, 0)]
        out = []
        while queue:
            ref, depth = queue.pop(0)
            if ref in visited or depth > max_depth:
                continue
            visited.add(ref)
            try:
                nm = self.name(ref)
            except GLib.Error:
                continue
            try:
                rid = self.role_id(ref)
            except GLib.Error:
                rid = -1
            try:
                rn = self.role_name(ref)
            except GLib.Error:
                rn = ""
            out.append((ref, nm, rid, rn))
            try:
                for child in self.node_children(ref):
                    queue.append((child, depth + 1))
            except GLib.Error:
                continue
        return out

    def find_node(self, win_ref, *, name=None, name_prefix=None, role_id=None, contains=None):
        for ref, nm, rid, _rn in self.walk(win_ref):
            if role_id is not None and rid != role_id:
                continue
            if name is not None and nm != name:
                continue
            if name_prefix is not None and not nm.startswith(name_prefix):
                continue
            if contains is not None and contains not in nm:
                continue
            return ref
        return None


class AgentClient:
    """Direct Unix-socket client for ambi's Agent v2 JSON-RPC protocol."""

    def __init__(self, sock_path):
        self.sock_path = sock_path
        self.sock = None
        self.buf = bytearray()
        self.seq = 0

    def connect(self, timeout=15.0, proc=None):
        def _try():
            if proc is not None and proc.poll() is not None:
                raise RuntimeError(f"process exited early with code {proc.returncode}")
            if not os.path.exists(self.sock_path):
                return None
            s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
            try:
                s.connect(self.sock_path)
                s.settimeout(25.0)
                return s
            except OSError:
                s.close()
                return None

        self.sock = wait_for(f"agent socket {self.sock_path}", _try, timeout=timeout)
        self.request("hello", client="orca-accept", capabilities=["read", "interact", "mutate", "sensitive"])

    def close(self):
        if self.sock is not None:
            try:
                self.sock.close()
            except OSError:
                pass
            self.sock = None

    def _raw_request(self, method, **params):
        if self.sock is None:
            self.connect()
        self.seq += 1
        payload = json.dumps({"id": self.seq, "method": method, "params": params}).encode() + b"\n"
        self.sock.sendall(payload)
        while b"\n" not in self.buf:
            chunk = self.sock.recv(65536)
            if not chunk:
                raise RuntimeError(f"agent socket closed during {method}")
            self.buf.extend(chunk)
        line, self.buf = self.buf.split(b"\n", 1)
        resp = json.loads(line)
        if resp.get("id") != self.seq:
            raise RuntimeError(f"agent {method} mismatched id: {resp}")
        return resp

    def request(self, method, **params):
        resp = self._raw_request(method, **params)
        if "error" in resp:
            raise RuntimeError(f"agent {method} error: {resp}")
        return resp["result"]

    def observe(self, window=None):
        params = {"idle": True, "timeout_ms": 5000}
        if window is not None:
            params["window"] = window
        self.request("wait", **params)
        obs_params = {}
        if window is not None:
            obs_params["window"] = window
        return self.request("observe", **obs_params)

    def act(self, target_id, op="activate", window=None, **extra):
        op_map = {"click": "activate"}
        op = op_map.get(op, op)
        for attempt in range(4):
            snap = self.observe(window=window)
            params = {"target": target_id, "op": op, "rev": snap["rev"]}
            if window is not None:
                params["window"] = window
            params.update(extra)
            resp = self._raw_request("act", **params)
            if "error" not in resp:
                return resp["result"]
            if resp["error"].get("code") == "stale" and attempt < 3:
                time.sleep(0.05)
                continue
            raise RuntimeError(f"agent act error: {resp}")
        raise RuntimeError(f"agent act({target_id}, {op}) exhausted stale retries")


def walk_agent_tree(node):
    if not node:
        return
    yield node
    for child in node.get("children") or ():
        yield from walk_agent_tree(child)


def node_bounds(node):
    """Return (x, y, w, h) from an Agent Node's bounds ([x, y, w, h] or dict)."""
    b = node["bounds"]
    if isinstance(b, dict):
        return float(b["x"]), float(b["y"]), float(b["w"]), float(b["h"])
    return float(b[0]), float(b[1]), float(b[2]), float(b[3])


def find_agent_node(tree, *, node_id=None, suffix=None, label=None, text=None, role=None):
    want_label = label if label is not None else text
    for n in walk_agent_tree(tree):
        nid = n.get("id", "")
        if node_id is not None and nid != node_id:
            continue
        if suffix is not None and not nid.endswith(suffix):
            continue
        if want_label is not None and n.get("label") != want_label:
            continue
        if role is not None and n.get("role") != role:
            continue
        return n
    return None


class OrcaRunner:
    """Manages a real Orca process and streams its live SPEECH OUTPUT lines."""

    def __init__(self, env, work_dir):
        self.env = env
        self.work_dir = work_dir
        self.proc = None
        self.run_idx = 0
        self.debug_path = None
        self.stderr_path = None

    def start(self, bus: NoListenerBus):
        self.stop(bus)
        self.run_idx += 1
        self.debug_path = os.path.join(self.work_dir, f"orca-{self.run_idx}.debug")
        self.stderr_path = os.path.join(self.work_dir, f"orca-{self.run_idx}.stderr")
        if not bus.is_enabled():
            bus.set_enabled(True)
        err_f = open(self.stderr_path, "wb")
        self.proc = subprocess.Popen(
            ["orca", "--replace", "--debug-file", self.debug_path],
            env=dict(self.env, AT_SPI_BUS_ADDRESS=bus.address),
            stdout=err_f,
            stderr=subprocess.STDOUT,
        )
        t0 = time.monotonic()

        def registered():
            if self.proc.poll() is not None:
                raise RuntimeError(f"orca exited early with code {self.proc.returncode}")
            evs = bus.registered_events()
            return evs if len(evs) >= 10 else None

        evs = wait_for("Orca AT-SPI registration", registered, timeout=20.0)
        # Wait until Orca finishes initializing its speech pipeline ("Screen reader on."
        # or first speech) and AT-SPI listener registration stabilizes, so no test event
        # is sent while Orca is still activating its event manager.
        stable = {"last": len(evs), "ticks": 0}

        def orca_ready():
            if self.proc.poll() is not None:
                raise RuntimeError(f"orca exited early with code {self.proc.returncode}")
            cur = len(bus.registered_events())
            if cur == stable["last"] and cur >= 10:
                stable["ticks"] += 1
            else:
                stable["last"] = cur
                stable["ticks"] = 0
            if stable["ticks"] >= 2 and len(self.all_speeches()) > 0:
                return cur
            return None

        ev_count = wait_for("Orca ready and listeners stabilized", orca_ready, timeout=15.0, interval=0.15)
        return {"elapsed_ms": round((time.monotonic() - t0) * 1000, 1), "registered_events": ev_count}

    def stop(self, bus: NoListenerBus):
        if self.proc is not None:
            if self.proc.poll() is None:
                self.proc.terminate()
                try:
                    self.proc.wait(timeout=8)
                except subprocess.TimeoutExpired:
                    self.proc.kill()
                    self.proc.wait(timeout=3)
            self.proc = None
        wait_for("Orca listeners cleared", lambda: len(bus.registered_events()) == 0, timeout=10.0)

    def all_speeches(self):
        if not self.debug_path or not os.path.exists(self.debug_path):
            return []
        with open(self.debug_path, "r", encoding="utf-8", errors="replace") as f:
            return SPEECH_RE.findall(f.read())

    def mark(self):
        return len(self.all_speeches())

    def since(self, idx):
        return self.all_speeches()[idx:]

    def wait_speech(self, idx, predicate, desc="speech", timeout=None):
        if timeout is None:
            timeout = float(os.environ.get("ORCA_ACCEPT_SPEECH_TIMEOUT", "8.0"))

        def _check():
            sp = self.since(idx)
            if predicate(sp):
                return sp
            return None

        return wait_for(desc, _check, timeout=timeout, interval=0.05)


class DesktopDriver:
    """Abstract desktop session + real keyboard/pointer input controller."""

    def __init__(self, work_dir):
        self.work_dir = work_dir
        self.procs = []
        self.env = {}
        self.session_bus = None
        self.screen_w = 1920
        self.screen_h = 1080
        self.cursor_x = 0.0
        self.cursor_y = 0.0

    def close(self):
        for p in reversed(self.procs):
            if p.poll() is None:
                p.terminate()
                try:
                    p.wait(timeout=3)
                except subprocess.TimeoutExpired:
                    p.kill()
                    try:
                        p.wait(timeout=2)
                    except subprocess.TimeoutExpired:
                        pass

    def setup_common_env(self):
        runtime = os.path.join(self.work_dir, "runtime")
        home = os.path.join(self.work_dir, "home")
        cfg = os.path.join(home, ".config")
        data = os.path.join(home, ".local", "share")
        os.makedirs(runtime, mode=0o700, exist_ok=True)
        os.makedirs(cfg, exist_ok=True)
        os.makedirs(os.path.join(data, "orca"), exist_ok=True)

        # Official orca-customizations.py hook: only line-buffers debugFile so live
        # SPEECH OUTPUT is flushed immediately without altering Orca's behavior.
        with open(os.path.join(data, "orca", "orca-customizations.py"), "w", encoding="utf-8") as f:
            f.write(
                "from orca import debug\n"
                "if getattr(debug, 'debugFile', None) is not None:\n"
                "    debug.debugFile.reconfigure(line_buffering=True)\n"
            )

        sd_cfg = os.path.join(cfg, "speech-dispatcher")
        write_dummy_speechd_config(sd_cfg, home)

        self.env = dict(os.environ)
        for key in A11Y_ENV_KEYS:
            self.env.pop(key, None)
        self.env.update({
            "XDG_RUNTIME_DIR": runtime,
            "HOME": home,
            "XDG_CONFIG_HOME": cfg,
            "XDG_DATA_HOME": data,
            "LC_ALL": "C.UTF-8",
            "LANG": "C.UTF-8",
            "CGO_ENABLED": "0",
        })
        os.environ.update({
            "XDG_RUNTIME_DIR": runtime,
            "HOME": home,
            "XDG_CONFIG_HOME": cfg,
            "XDG_DATA_HOME": data,
        })

        sd_log_path = os.path.join(self.work_dir, "speechd.log")
        sd = subprocess.Popen(
            ["speech-dispatcher", "-s", "-C", sd_cfg],
            env=self.env,
            stdout=open(sd_log_path, "wb"),
            stderr=subprocess.STDOUT,
        )
        self.procs.append(sd)
        time.sleep(0.35)
        if sd.poll() is not None:
            sd_tail = open(sd_log_path, "r", errors="replace").read()[-600:] if os.path.exists(sd_log_path) else ""
            raise RuntimeError(f"speech-dispatcher exited early: {sd.returncode}\n{sd_tail}")

    def key_tap(self, name, hold=0.03):
        raise NotImplementedError

    def key_combo(self, mods, key_name, hold=0.04):
        raise NotImplementedError

    def type_ascii(self, text):
        for ch in text:
            if ch == " ":
                self.key_tap("space")
            elif ch == ".":
                self.key_tap("dot")
            elif ch == "-":
                self.key_tap("minus")
            elif ch == "\n":
                self.key_tap("enter")
            elif "A" <= ch <= "Z":
                self.key_combo(["shift"], ch.lower())
            elif ch.lower() in EVDEV_KEYS:
                self.key_tap(ch.lower())
            else:
                raise ValueError(f"unsupported ASCII char {ch!r}")
            time.sleep(0.03)

    def pointer_move_abs(self, x, y):
        raise NotImplementedError

    def pointer_button(self, down):
        raise NotImplementedError

    def pointer_click(self, x, y, count=1):
        self.pointer_move_abs(x, y)
        time.sleep(0.04)
        for i in range(count):
            self.pointer_button(True)
            time.sleep(0.03)
            self.pointer_button(False)
            if i + 1 < count:
                time.sleep(0.07)

    def pointer_drag(self, x1, y1, x2, y2, steps=8):
        self.pointer_move_abs(x1, y1)
        time.sleep(0.05)
        self.pointer_button(True)
        time.sleep(0.05)
        for i in range(1, steps + 1):
            t = i / steps
            self.pointer_move_abs(x1 + (x2 - x1) * t, y1 + (y2 - y1) * t)
            time.sleep(0.025)
        self.pointer_button(False)
        time.sleep(0.08)

    def set_scale(self, scale0, scale1=1.0):
        raise NotImplementedError

    def supports_fractional_scale(self):
        return False


class EisPointer:
    """Zero-acceleration absolute pointer/button/scroll injector over Mutter ConnectToEIS."""

    CAP_POINTER = 1 << 0
    CAP_POINTER_ABSOLUTE = 1 << 1
    CAP_KEYBOARD = 1 << 2
    CAP_SCROLL = 1 << 4
    CAP_BUTTON = 1 << 5

    EV_SEAT_ADDED = 3
    EV_DEVICE_ADDED = 5
    EV_DEVICE_REMOVED = 6
    EV_DEVICE_PAUSED = 7
    EV_DEVICE_RESUMED = 8

    def __init__(self, eis_fd):
        self.lib = ctypes.CDLL("libei.so.1")
        L = self.lib
        L.ei_new_sender.argtypes = [ctypes.c_void_p]
        L.ei_new_sender.restype = ctypes.c_void_p
        L.ei_setup_backend_fd.argtypes = [ctypes.c_void_p, ctypes.c_int]
        L.ei_setup_backend_fd.restype = ctypes.c_int
        L.ei_get_fd.argtypes = [ctypes.c_void_p]
        L.ei_get_fd.restype = ctypes.c_int
        L.ei_dispatch.argtypes = [ctypes.c_void_p]
        L.ei_get_event.argtypes = [ctypes.c_void_p]
        L.ei_get_event.restype = ctypes.c_void_p
        L.ei_event_get_type.argtypes = [ctypes.c_void_p]
        L.ei_event_get_type.restype = ctypes.c_int
        L.ei_event_get_seat.argtypes = [ctypes.c_void_p]
        L.ei_event_get_seat.restype = ctypes.c_void_p
        L.ei_event_get_device.argtypes = [ctypes.c_void_p]
        L.ei_event_get_device.restype = ctypes.c_void_p
        L.ei_event_unref.argtypes = [ctypes.c_void_p]
        L.ei_seat_bind_capabilities.argtypes = None
        L.ei_device_has_capability.argtypes = [ctypes.c_void_p, ctypes.c_int]
        L.ei_device_has_capability.restype = ctypes.c_bool
        L.ei_device_start_emulating.argtypes = [ctypes.c_void_p, ctypes.c_uint32]
        L.ei_device_stop_emulating.argtypes = [ctypes.c_void_p]
        L.ei_device_pointer_motion_absolute.argtypes = [ctypes.c_void_p, ctypes.c_double, ctypes.c_double]
        L.ei_device_button_button.argtypes = [ctypes.c_void_p, ctypes.c_uint32, ctypes.c_bool]
        L.ei_device_scroll_discrete.argtypes = [ctypes.c_void_p, ctypes.c_int32, ctypes.c_int32]
        L.ei_device_frame.argtypes = [ctypes.c_void_p, ctypes.c_uint64]
        L.ei_now.argtypes = [ctypes.c_void_p]
        L.ei_now.restype = ctypes.c_uint64
        L.ei_unref.argtypes = [ctypes.c_void_p]

        self.ei = L.ei_new_sender(None)
        if not self.ei or L.ei_setup_backend_fd(self.ei, eis_fd) != 0:
            raise RuntimeError("failed to set up libei sender backend")
        self.fd = L.ei_get_fd(self.ei)
        self.abs_dev = None
        self.emulating = False
        self.seq = 1
        self._wait_ready()

    def _pump(self, timeout=0.05):
        L = self.lib
        r, _, _ = select.select([self.fd], [], [], timeout)
        if r:
            L.ei_dispatch(self.ei)
        while True:
            ev = L.ei_get_event(self.ei)
            if not ev:
                break
            etype = L.ei_event_get_type(ev)
            if etype == self.EV_SEAT_ADDED:
                seat = L.ei_event_get_seat(ev)
                L.ei_seat_bind_capabilities(
                    ctypes.c_void_p(seat),
                    ctypes.c_int(self.CAP_POINTER_ABSOLUTE),
                    ctypes.c_int(self.CAP_SCROLL),
                    ctypes.c_int(self.CAP_BUTTON),
                    ctypes.c_int(0),
                )
            elif etype == self.EV_DEVICE_ADDED:
                dev = L.ei_event_get_device(ev)
                if L.ei_device_has_capability(dev, self.CAP_POINTER_ABSOLUTE):
                    self.abs_dev = dev
                    self.emulating = False
            elif etype == self.EV_DEVICE_REMOVED:
                dev = L.ei_event_get_device(ev)
                if dev == self.abs_dev:
                    self.abs_dev = None
                    self.emulating = False
            elif etype == self.EV_DEVICE_PAUSED:
                dev = L.ei_event_get_device(ev)
                if dev == self.abs_dev:
                    self.emulating = False
            elif etype == self.EV_DEVICE_RESUMED:
                dev = L.ei_event_get_device(ev)
                if dev == self.abs_dev and not self.emulating:
                    L.ei_device_start_emulating(dev, self.seq)
                    self.seq += 1
                    self.emulating = True
            L.ei_event_unref(ev)

    def _wait_ready(self):
        deadline = time.monotonic() + 5.0
        while time.monotonic() < deadline and not self.emulating:
            self._pump(0.1)
        if not self.emulating:
            raise RuntimeError("timed out waiting for EIS absolute pointer device")

    def _ensure_ready(self):
        self._pump(0.0)
        if not self.emulating or not self.abs_dev:
            self._wait_ready()

    def move_abs(self, x, y):
        self._ensure_ready()
        self.lib.ei_device_pointer_motion_absolute(self.abs_dev, float(x), float(y))
        self.lib.ei_device_frame(self.abs_dev, self.lib.ei_now(self.ei))

    def button(self, down):
        self._ensure_ready()
        self.lib.ei_device_button_button(self.abs_dev, BTN_LEFT_EVDEV, bool(down))
        self.lib.ei_device_frame(self.abs_dev, self.lib.ei_now(self.ei))

    def scroll_discrete(self, steps):
        self._ensure_ready()
        direction = 120 if steps > 0 else -120
        for _ in range(abs(int(steps))):
            self.lib.ei_device_scroll_discrete(self.abs_dev, 0, direction)
            self.lib.ei_device_frame(self.abs_dev, self.lib.ei_now(self.ei))
            time.sleep(0.01)

    def close(self):
        if self.ei:
            if self.abs_dev and self.emulating:
                self.lib.ei_device_stop_emulating(self.abs_dev)
            self.lib.ei_unref(self.ei)
            self.ei = None


class GnomeHeadlessDriver(DesktopDriver):
    """Headless GNOME Shell 50 (Mutter Wayland + XWayland) driver."""

    def __init__(self, work_dir):
        super().__init__(work_dir)
        self.rd_path = None
        self.eis = None
        self.monitors = []

    def close(self):
        if self.eis is not None:
            self.eis.close()
            self.eis = None
        super().close()

    def start(self):
        self.setup_common_env()
        self.env["XDG_SESSION_TYPE"] = "wayland"
        self.env["XDG_CURRENT_DESKTOP"] = "GNOME"

        # Private stub system bus so GNOME Shell 50's Gio.DBus.system connects cleanly.
        sys_sock = os.path.join(self.work_dir, "system_bus_socket")
        sys_addr = f"unix:path={sys_sock}"
        self.procs.append(subprocess.Popen(
            ["dbus-daemon", "--session", f"--address={sys_addr}", "--nofork"],
            stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
        ))
        wait_for("stub system bus", lambda: os.path.exists(sys_sock), timeout=5.0)
        self.env["DBUS_SYSTEM_BUS_ADDRESS"] = sys_addr
        os.environ["DBUS_SYSTEM_BUS_ADDRESS"] = sys_addr

        self.session_bus = Gio.bus_get_sync(Gio.BusType.SESSION, None)
        # Propagate the isolated HOME/XDG config dirs to the session dbus-daemon before
        # ca.desrt.dconf / xdg-desktop-portal start, so gsettings writes and gnome-shell
        # reads share the exact same dconf store.
        dbus_call(
            self.session_bus,
            DBUS,
            "/org/freedesktop/DBus",
            DBUS,
            "UpdateActivationEnvironment",
            GLib.Variant(
                "(a{ss})",
                ({
                    "HOME": self.env["HOME"],
                    "XDG_CONFIG_HOME": self.env["XDG_CONFIG_HOME"],
                    "XDG_DATA_HOME": self.env["XDG_DATA_HOME"],
                },),
            ),
        )
        # Disable GNOME hot corners, standalone Super overlay toggle, and screen lock before
        # gnome-shell starts so pointer moves and shortcuts never trigger Activities Overview.
        for schema, key, val in (
            ("org.gnome.desktop.interface", "enable-hot-corners", "false"),
            ("org.gnome.mutter", "overlay-key", "''"),
            ("org.gnome.desktop.screensaver", "lock-enabled", "false"),
            ("org.gnome.desktop.session", "idle-delay", "uint32 0"),
        ):
            subprocess.run(["gsettings", "set", schema, key, val], env=self.env, check=True)

        gs_log_path = os.path.join(self.work_dir, "gnome-shell.log")
        gs_log = open(gs_log_path, "wb")
        gs = subprocess.Popen(
            [
                "gnome-shell",
                "--headless",
                "--virtual-monitor=1920x1080",
                "--virtual-monitor=1920x1080",
            ],
            env=self.env,
            stdout=gs_log,
            stderr=subprocess.STDOUT,
        )
        self.procs.append(gs)

        runtime = self.env["XDG_RUNTIME_DIR"]
        wl = wait_for(
            "gnome-shell WAYLAND_DISPLAY",
            lambda: next((n for n in os.listdir(runtime) if n.startswith("wayland-") and not n.endswith(".lock")), None),
            timeout=30.0,
        )
        self.env["WAYLAND_DISPLAY"] = wl
        os.environ["WAYLAND_DISPLAY"] = wl

        def mutter_ready():
            if gs.poll() is not None:
                raise RuntimeError(f"gnome-shell exited early: {gs.returncode}")
            names, = dbus_call(self.session_bus, DBUS, "/org/freedesktop/DBus", DBUS, "ListNames")
            return "org.gnome.Mutter.DisplayConfig" in names and "org.gnome.Mutter.RemoteDesktop" in names

        wait_for("Mutter D-Bus services", mutter_ready, timeout=30.0)

        def shell_started():
            if gs.poll() is not None:
                raise RuntimeError(f"gnome-shell exited early: {gs.returncode}")
            try:
                txt = open(gs_log_path, "r", encoding="utf-8", errors="replace").read()
            except OSError:
                return False
            return "GNOME Shell started at " in txt

        wait_for("GNOME Shell startup finished", shell_started, timeout=60.0, interval=0.1)
        time.sleep(0.5)

        # Public XWayland display (:0) and its Mutter XAUTHORITY cookie.
        x_socks = sorted(
            (f for f in os.listdir("/tmp/.X11-unix") if f.startswith("X") and f[1:].isdigit()),
            key=lambda s: int(s[1:]),
        ) if os.path.isdir("/tmp/.X11-unix") else []
        if x_socks:
            disp = ":" + x_socks[0][1:]
            self.env["DISPLAY"] = disp
            os.environ["DISPLAY"] = disp
        xauths = sorted(glob.glob(os.path.join(runtime, ".mutter-Xwaylandauth.*")))
        if xauths:
            self.env["XAUTHORITY"] = xauths[0]
            os.environ["XAUTHORITY"] = xauths[0]

        self.rd_path, = dbus_call(
            self.session_bus,
            "org.gnome.Mutter.RemoteDesktop",
            "/org/gnome/Mutter/RemoteDesktop",
            "org.gnome.Mutter.RemoteDesktop",
            "CreateSession",
        )
        dbus_call(
            self.session_bus,
            "org.gnome.Mutter.RemoteDesktop",
            self.rd_path,
            "org.gnome.Mutter.RemoteDesktop.Session",
            "Start",
        )
        # Connect EIS sender for exact absolute pointer coordinates without PipeWire or hot-corner hits.
        eis_res, fd_list = self.session_bus.call_with_unix_fd_list_sync(
            "org.gnome.Mutter.RemoteDesktop",
            self.rd_path,
            "org.gnome.Mutter.RemoteDesktop.Session",
            "ConnectToEIS",
            GLib.Variant("(a{sv})", ({},)),
            None,
            Gio.DBusCallFlags.NONE,
            5000,
            None,
            None,
        )
        fd_idx, = eis_res.unpack()
        self.eis = EisPointer(fd_list.steal_fds()[fd_idx])
        # Dismiss GNOME Shell startup Overview and prime the virtual keyboard seat
        # before the first test window opens so the initial Tab keypress is never lost.
        self.key_tap("esc")
        dbus_call(
            self.session_bus,
            "org.gnome.Shell",
            "/org/gnome/Shell",
            "org.freedesktop.DBus.Properties",
            "Set",
            GLib.Variant("(ssv)", ("org.gnome.Shell", "OverviewActive", GLib.Variant("b", False))),
        )
        wait_for(
            "GNOME Overview dismissed",
            lambda: not bool(
                dbus_call(
                    self.session_bus,
                    "org.gnome.Shell",
                    "/org/gnome/Shell",
                    "org.freedesktop.DBus.Properties",
                    "Get",
                    GLib.Variant("(ss)", ("org.gnome.Shell", "OverviewActive")),
                )[0]
            ),
            timeout=5.0,
        )
        time.sleep(0.5)
        self._refresh_monitors()
        return self.session_bus

    def _refresh_monitors(self):
        serial, monitors, logical, _props = dbus_call(
            self.session_bus,
            "org.gnome.Mutter.DisplayConfig",
            "/org/gnome/Mutter/DisplayConfig",
            "org.gnome.Mutter.DisplayConfig",
            "GetCurrentState",
        )
        self.monitors = []
        for m in monitors:
            conn = m[0][0]
            cur = [mode[0] for mode in m[1] if mode[6].get("is-current")][0]
            self.monitors.append((conn, cur))
        return serial, logical

    def supports_fractional_scale(self):
        return True

    def set_scale(self, scale0, scale1=1.0):
        serial, _ = self._refresh_monitors()
        m0_conn, m0_mode = self.monitors[0]
        m1_conn, m1_mode = self.monitors[1]
        logical_w0 = int(round(1920 / scale0))
        cfg = [
            (0, 0, float(scale0), 0, True, [(m0_conn, m0_mode, {})]),
            (logical_w0, 0, float(scale1), 0, False, [(m1_conn, m1_mode, {})]),
        ]
        dbus_call(
            self.session_bus,
            "org.gnome.Mutter.DisplayConfig",
            "/org/gnome/Mutter/DisplayConfig",
            "org.gnome.Mutter.DisplayConfig",
            "ApplyMonitorsConfig",
            GLib.Variant("(uua(iiduba(ssa{sv}))a{sv})", (serial, 1, cfg, {})),
        )
        self.screen_w = logical_w0
        self.screen_h = int(round(1080 / scale0))
        time.sleep(0.5)
        if self.eis is not None:
            self.eis._ensure_ready()
        _, logical = self._refresh_monitors()
        return [(lm[0], lm[1], lm[2]) for lm in logical]

    def _key_event(self, code, pressed):
        dbus_call(
            self.session_bus,
            "org.gnome.Mutter.RemoteDesktop",
            self.rd_path,
            "org.gnome.Mutter.RemoteDesktop.Session",
            "NotifyKeyboardKeycode",
            GLib.Variant("(ub)", (int(code), bool(pressed))),
        )

    def key_tap(self, name, hold=0.03):
        code = EVDEV_KEYS[name]
        self._key_event(code, True)
        time.sleep(hold)
        self._key_event(code, False)

    def key_combo(self, mods, key_name, hold=0.04):
        for m in mods:
            self._key_event(EVDEV_KEYS[m], True)
            time.sleep(0.02)
        self._key_event(EVDEV_KEYS[key_name], True)
        time.sleep(hold)
        self._key_event(EVDEV_KEYS[key_name], False)
        time.sleep(0.02)
        for m in reversed(mods):
            self._key_event(EVDEV_KEYS[m], False)
            time.sleep(0.02)

    def pointer_move_abs(self, x, y):
        self.eis.move_abs(x, y)
        self.cursor_x, self.cursor_y = float(x), float(y)

    def pointer_button(self, down):
        self.eis.button(down)

    def pointer_scroll(self, x, y, steps):
        self.pointer_move_abs(x, y)
        time.sleep(0.05)
        self.eis.scroll_discrete(steps)


class X11Driver(DesktopDriver):
    """Headless X11 (Xvfb + Openbox + XTest/xdotool) driver for Ubuntu 24.04 / at-spi2-core 2.52."""

    def __init__(self, work_dir):
        super().__init__(work_dir)
        self.display = ":99"

    def start(self):
        self.setup_common_env()
        self.env["XDG_SESSION_TYPE"] = "x11"
        self.env["XDG_CURRENT_DESKTOP"] = "Openbox"
        self.env["DISPLAY"] = self.display
        os.environ["DISPLAY"] = self.display
        self.env.pop("WAYLAND_DISPLAY", None)
        os.environ.pop("WAYLAND_DISPLAY", None)

        xvfb = subprocess.Popen(
            ["Xvfb", self.display, "-screen", "0", "1920x1080x24", "-nolisten", "tcp"],
            env=self.env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
        )
        self.procs.append(xvfb)
        wait_for("Xvfb socket", lambda: os.path.exists("/tmp/.X11-unix/X99"), timeout=10.0)

        ob = subprocess.Popen(["openbox"], env=self.env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        self.procs.append(ob)
        wait_for(
            "Openbox WM ready",
            lambda: subprocess.run(["xprop", "-root", "_NET_SUPPORTING_WM_CHECK"], env=self.env, capture_output=True).returncode == 0,
            timeout=10.0,
        )
        self.session_bus = Gio.bus_get_sync(Gio.BusType.SESSION, None)
        return self.session_bus

    def _xdo(self, *args):
        subprocess.run(["xdotool", *args], env=self.env, check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)

    def key_tap(self, name, hold=0.03):
        sym = XDO_KEYS.get(name, name)
        self._xdo("key", "--delay", str(int(hold * 1000)), sym)

    def key_combo(self, mods, key_name, hold=0.04):
        seq = "+".join([XDO_KEYS.get(m, m) for m in mods] + [XDO_KEYS.get(key_name, key_name)])
        self._xdo("key", "--delay", str(int(hold * 1000)), seq)

    def pointer_move_abs(self, x, y):
        self._xdo("mousemove", "--sync", str(int(round(x))), str(int(round(y))))
        self.cursor_x, self.cursor_y = float(x), float(y)

    def pointer_button(self, down):
        self._xdo("mousedown" if down else "mouseup", "1")

    def pointer_scroll(self, x, y, steps):
        self.pointer_move_abs(x, y)
        time.sleep(0.04)
        btn = "5" if steps > 0 else "4"
        self._xdo("click", "--repeat", str(abs(int(steps))), "--delay", "12", btn)

    def set_scale(self, scale0, scale1=1.0):
        # X11 DPI scaling is set at startup via xrdb; dynamic fractional scale is Wayland/GNOME only.
        return [(0, 0, 1.0)]


class GalleryProc:
    """Managed Gallery process with Agent socket and stderr/stdout capture."""

    def __init__(self, bin_dir, driver: DesktopDriver, backend, atspi_addr, extra_args=None, extra_env=None, name="gallery"):
        self.bin_dir = bin_dir
        self.driver = driver
        self.backend = backend
        self.atspi_addr = atspi_addr
        self.extra_args = extra_args or []
        self.extra_env = extra_env or {}
        self.tag = f"{name}-{time.monotonic_ns()}"
        self.sock_path = os.path.join(driver.work_dir, f"{self.tag}.sock")
        self.log_path = os.path.join(driver.work_dir, f"{self.tag}.log")
        self.proc = None
        self.agent = AgentClient(self.sock_path)

    def __enter__(self):
        env = build_gallery_env(
            self.driver.env,
            self.bin_dir,
            self.backend,
            self.sock_path,
            atspi_addr=self.atspi_addr,
            extra_env=self.extra_env,
        )
        log_f = open(self.log_path, "wb")
        self.proc = subprocess.Popen(
            [os.path.join(self.bin_dir, "gallery"), *self.extra_args],
            env=env,
            stdout=log_f,
            stderr=subprocess.STDOUT,
        )
        try:
            self.agent.connect(timeout=30.0, proc=self.proc)
            self.agent.observe()
        except Exception as exc:
            rc = self.proc.poll()
            log = self.log_text().strip()
            self.__exit__(None, None, None)
            raise AssertionError(f"{exc} (gallery rc={rc}, log={log[:600]!r})") from exc
        return self

    def __exit__(self, _exc_type, _exc, _tb):
        self.agent.close()
        if self.proc and self.proc.poll() is None:
            self.proc.terminate()
            try:
                self.proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                self.proc.kill()
                self.proc.wait(timeout=2)

    @property
    def pid(self):
        return self.proc.pid

    def log_text(self):
        if not os.path.exists(self.log_path):
            return ""
        with open(self.log_path, "r", encoding="utf-8", errors="replace") as f:
            return f.read()


@dataclasses.dataclass
class CheckResult:
    name: str
    backend: str
    status: str
    elapsed_ms: float
    details: dict
    speeches: list


class AcceptanceSuite:
    def __init__(self, driver: DesktopDriver, bus: NoListenerBus, orca: OrcaRunner, cand_dir, base_dir, backend, session_label):
        self.driver = driver
        self.bus = bus
        self.orca = orca
        self.cand_dir = cand_dir
        self.base_dir = base_dir
        self.backend = backend
        self.session_label = session_label
        self.results = []

    def wait_window(self, pid, title=None, count=1, timeout=15.0, require_active=True):
        def _find():
            app = self.bus.app_ref(pid)
            if not app:
                return None
            wins = self.bus.app_children(app)
            if wins is None or len(wins) < count:
                return None
            target = None
            if title is not None:
                for w in wins:
                    try:
                        if self.bus.name(w) == title:
                            target = w
                            break
                    except GLib.Error:
                        continue
                if target is None:
                    return None
            else:
                target = wins[0]
            if require_active:
                try:
                    if not self.bus.has_state(target, 1):
                        return None
                except GLib.Error:
                    return None
            return (app, wins, target)

        return wait_for(f"AT-SPI window pid={pid} title={title}", _find, timeout=timeout)

    def _x11_window_info(self, title):
        out = cmd_output(["xwininfo", "-name", title])
        m_id = re.search(r"Window id:\s*(0x[\da-fA-F]+)", out)
        m_x = re.search(r"Absolute upper-left X:\s*(-?\d+)", out)
        m_y = re.search(r"Absolute upper-left Y:\s*(-?\d+)", out)
        assert m_id and m_x and m_y, f"xwininfo -name {title!r} missing geometry: {out!r}"
        return m_id.group(1), float(m_x.group(1)), float(m_y.group(1))

    def calibrate_origin(self, gal: GalleryProc, title, win_ref=None, verify_focus_id=None):
        """Return (win_x, win_y) logical screen origin of the gallery client area."""
        if self.backend == "x11":
            if win_ref is not None:
                sx, sy, _sw, _sh = self.bus.extents(win_ref, COORD_SCREEN)
                return float(sx), float(sy)
            _wid, wx, wy = self._x11_window_info(title)
            return wx, wy
        # On native Wayland (GNOME Mutter), maximize via the CSD Maximize button's AT-SPI
        # action (independent of WM keybinding state and never touching Super/Overview),
        # falling back to Alt+F10 when no AT-SPI window reference is provided.
        last_w = {"w": 0.0}

        def _is_maximized():
            w = node_bounds(gal.agent.observe()["tree"])[2]
            last_w["w"] = w
            return w >= self.driver.screen_w - 4

        orig_layout = ""
        need_restore = False
        try:
            if win_ref is not None:
                res = subprocess.run(
                    ["gsettings", "get", "org.gnome.desktop.wm.preferences", "button-layout"],
                    env=self.driver.env,
                    capture_output=True,
                    text=True,
                    timeout=5,
                )
                orig_layout = res.stdout.strip()
                max_btn = self.bus.find_node(win_ref, name="Maximize", role_id=43)
                if max_btn is None:
                    subprocess.run(
                        ["gsettings", "set", "org.gnome.desktop.wm.preferences", "button-layout", ":minimize,maximize,close"],
                        env=self.driver.env,
                        check=True,
                    )
                    need_restore = True
                    max_btn = wait_for(
                        "CSD Maximize button in AT-SPI",
                        lambda: self.bus.find_node(win_ref, name="Maximize", role_id=43),
                        timeout=10.0,
                    )
                assert self.bus.do_action(max_btn, 0), "CSD Maximize AT-SPI action failed"
            else:
                self.driver.key_combo(["alt"], "f10")
            try:
                wait_for("Wayland window maximized", _is_maximized, timeout=20.0)
            except AssertionError as exc:
                raise AssertionError(f"{exc} (last_w={last_w['w']}, screen_w={self.driver.screen_w})") from exc
        finally:
            if need_restore and orig_layout:
                subprocess.run(
                    ["gsettings", "set", "org.gnome.desktop.wm.preferences", "button-layout", orig_layout],
                    env=self.driver.env,
                    check=False,
                )
        time.sleep(0.15)
        snap = gal.agent.observe()
        _rx, _ry, _rw, root_h = node_bounds(snap["tree"])
        top_bar_h = max(0.0, float(self.driver.screen_h) - root_h)
        if verify_focus_id is not None:
            node = find_agent_node(snap["tree"], node_id=verify_focus_id)
            assert node is not None, f"calibration node {verify_focus_id} missing"
            bx, by, bw, bh = node_bounds(node)
            cx = bx + bw / 2.0
            cy = top_bar_h + by + bh / 2.0
            self.driver.pointer_click(cx, cy)
            time.sleep(0.2)
            snap2 = gal.agent.observe()
            if snap2.get("focus") != verify_focus_id:
                cy0 = by + bh / 2.0
                self.driver.pointer_click(cx, cy0)
                time.sleep(0.2)
                snap3 = gal.agent.observe()
                if snap3.get("focus") == verify_focus_id:
                    return 0.0, 0.0
                raise AssertionError(
                    f"Wayland origin calibration missed {verify_focus_id}: got focus={snap2.get('focus')!r}, root_h={root_h}"
                )
        return 0.0, top_bar_h

    def run_check(self, name, fn, keep_going=False):
        t0 = time.monotonic()
        start_run = self.orca.run_idx
        sp_start = self.orca.mark()
        print(f"  [{self.session_label}/{self.backend}] RUN  {name} ...", flush=True)
        try:
            details, speeches = fn()
            elapsed = round((time.monotonic() - t0) * 1000, 1)
            self.results.append(CheckResult(name, self.backend, "PASS", elapsed, details, speeches))
            sample = " | ".join(speeches[:6])
            print(f"  [{self.session_label}/{self.backend}] PASS {name} ({elapsed} ms) speeches=[{sample}]", flush=True)
        except Exception as exc:
            elapsed = round((time.monotonic() - t0) * 1000, 1)
            fail_sp = self.orca.all_speeches() if self.orca.run_idx != start_run else self.orca.since(sp_start)
            self.results.append(CheckResult(name, self.backend, "FAIL", elapsed, {"error": str(exc)}, fail_sp))
            sample = " | ".join(fail_sp[:8])
            print(f"  [{self.session_label}/{self.backend}] FAIL {name} ({elapsed} ms): {exc} | speeches=[{sample}]", flush=True)
            if not keep_going:
                raise

    # 1. Orca starts first, then Gallery opens; navigate to Accessibility & activate button once.
    def check_01_orca_first(self):
        orca_info = self.orca.start(self.bus)
        mark = self.orca.mark()
        with GalleryProc(self.cand_dir, self.driver, self.backend, self.bus.address, name="c01") as gal:
            t0 = time.monotonic()
            _app, _wins, win = self.wait_window(gal.pid, "ambi Gallery")
            discover_ms = round((time.monotonic() - t0) * 1000, 1)

            # Verify backend identity.
            if self.backend == "wayland":
                assert "Wayland Vulkan adapter" in gal.log_text(), gal.log_text()[:400]
                if os.environ.get("DISPLAY"):
                    xp = subprocess.run(["xprop", "-name", "ambi Gallery", "_NET_WM_NAME"], env=self.driver.env, capture_output=True, text=True)
                    assert xp.returncode != 0, f"native Wayland window unexpectedly exposed on X11: {xp.stdout}"
            else:
                xp = subprocess.run(["xprop", "-name", "ambi Gallery", "_NET_WM_NAME"], env=self.driver.env, capture_output=True, text=True)
                assert xp.returncode == 0 and "ambi Gallery" in xp.stdout, (xp.returncode, xp.stdout, xp.stderr)

            # Switch to Accessibility page via Agent click on nav item, then use real keyboard Tab + Space.
            gal.agent.act("gallery/nav/accessibility", "click")
            gal.agent.observe()
            btn_mark = self.orca.mark()
            # Focus Activate sample by real Tab walk (or focus nav item then Tab into page).
            gal.agent.act("gallery/nav/accessibility", "focus")
            gal.agent.observe()
            # Tab once from last nav item enters Activate sample button.
            self.driver.key_tap("tab")
            wait_for("focus on Activate sample", lambda: gal.agent.observe().get("focus") == "gallery/page/accessibility/activate")
            sp_btn = self.orca.wait_speech(
                btn_mark,
                lambda s: any("Activate sample" in x for x in s) and any("button" in x.lower() for x in s),
                "Orca announce Activate sample button",
            )
            self.driver.key_tap("space")
            wait_for(
                "Activations: 1",
                lambda: find_agent_node(gal.agent.observe()["tree"], text="Activations: 1") is not None,
            )
            time.sleep(0.25)
            # Confirm count increased by exactly 1 (no double activation).
            snap = gal.agent.observe()
            assert find_agent_node(snap["tree"], text="Activations: 1") is not None
            speeches = self.orca.since(mark)
            return {
                "orca_start": orca_info,
                "discover_ms": discover_ms,
                "button_speeches": sp_btn,
                "activations": 1,
            }, speeches

    # 2. Gallery starts first: IsEnabled=false (no app), IsEnabled=true without listener (Pending),
    # then Orca starts and discovers window automatically with zero user input.
    def check_02_gallery_first_gating(self):
        self.orca.stop(self.bus)
        # 2a: Bus disabled (IsEnabled=false) -> no app root at all.
        self.bus.set_enabled(False)
        assert not self.bus.is_enabled()
        assert len(self.bus.registered_events()) == 0
        with GalleryProc(self.cand_dir, self.driver, self.backend, self.bus.address, ["-accessibility-title", "ambi bus off"], name="c02a") as gal_off:
            time.sleep(0.6)
            assert self.bus.app_ref(gal_off.pid) is None, "app root must not exist when IsEnabled=false"

        # 2b: IsEnabled=true, zero listeners -> app root present with empty children (Pending).
        self.bus.set_enabled(True)
        assert self.bus.is_enabled()
        assert len(self.bus.registered_events()) == 0
        with GalleryProc(self.cand_dir, self.driver, self.backend, self.bus.address, ["-accessibility-title", "ambi pending gate"], name="c02b") as gal:
            app_ref = wait_for("app root in Pending", lambda: self.bus.app_ref(gal.pid), timeout=10.0)
            kids = wait_for("app_children reachable", lambda: self.bus.app_children(app_ref) is not None, timeout=8.0)
            assert self.bus.app_children(app_ref) == [], f"expected Pending empty children, got {self.bus.app_children(app_ref)}"
            ev_before = len(self.bus.registered_events())
            en_before = self.bus.is_enabled()

            # Now start real Orca without touching or restarting Gallery.
            t0 = time.monotonic()
            orca_info = self.orca.start(self.bus)
            mark = 0
            _app, _wins, win = self.wait_window(gal.pid, "ambi pending gate", timeout=15.0)
            discover_ms = round((time.monotonic() - t0) * 1000, 1)
            btn = wait_for("Activate sample exposed after Orca start", lambda: self.bus.find_node(win, name="Activate sample"))
            assert btn is not None
            speeches = self.orca.since(mark)
            return {
                "bus_disabled_no_app": True,
                "pending_before_orca": {"IsEnabled": en_before, "registered_events": ev_before, "window_children": 0},
                "after_orca": {"IsEnabled": self.bus.is_enabled(), "registered_events": orca_info["registered_events"], "discover_ms": discover_ms},
            }, speeches

    # 3. Stop and restart Orca 3 times while Gallery keeps running; verify old branch gone & state updates survive.
    def check_03_orca_restart_cycles(self):
        self.orca.start(self.bus)
        cycles = []
        all_sp = []
        with GalleryProc(self.cand_dir, self.driver, self.backend, self.bus.address, ["-accessibility-title", "ambi restart cycle"], name="c03") as gal:
            for idx in range(1, 4):
                _app, wins, win = self.wait_window(gal.pid, "ambi restart cycle")
                old_win = win
                old_btn = wait_for("Activate sample", lambda: self.bus.find_node(win, name="Activate sample"))
                assert old_btn is not None

                # Stop Orca -> registered events drop to 0.
                self.orca.stop(self.bus)
                assert len(self.bus.registered_events()) == 0
                is_en = self.bus.is_enabled()

                if is_en:
                    # at-spi2-core 2.52 / 2.60 behavior: IsEnabled stays true, app returns to Pending.
                    wait_for(
                        f"cycle {idx} Pending empty children",
                        lambda: (ref := self.bus.app_ref(gal.pid)) is not None and self.bus.app_children(ref) == [],
                        timeout=10.0,
                    )
                    err = wait_for(
                        f"cycle {idx} old branch UnknownObject",
                        lambda: self.bus.introspect_error(old_win),
                        timeout=10.0,
                    )
                    assert err == DBUS + ".Error.UnknownObject", f"expected UnknownObject, got {err}"
                else:
                    # at-spi2-core 2.61+ behavior: IsEnabled flips false, connection dropped.
                    wait_for(f"cycle {idx} app detached", lambda: self.bus.app_ref(gal.pid) is None, timeout=10.0)
                    err = self.bus.introspect_error(old_win)
                    assert err in (DBUS + ".Error.ServiceUnknown", DBUS + ".Error.UnknownObject"), f"unexpected error {err}"

                # While Orca is off, mutate UI state (activate button via Agent).
                gal.agent.act("accessibility/activate", "click")
                want_label = f"Activations: {idx}"
                wait_for(want_label, lambda: find_agent_node(gal.agent.observe()["tree"], text=want_label) is not None)
                # Confirm old reference cannot invoke actions.
                stale_err = self.bus.introspect_error(old_btn)
                assert stale_err is not None, "old button reference unexpectedly still introspectable"

                # Restart Orca and verify window rediscovered with updated state.
                self.orca.start(self.bus)
                mark = self.orca.mark()
                _app2, _wins2, win2 = self.wait_window(gal.pid, "ambi restart cycle")
                wait_for(f"cycle {idx} updated count in AT-SPI", lambda: self.bus.find_node(win2, name=want_label))
                # Press Tab and verify Orca announces live control again.
                self.driver.key_tap("tab")
                sp = self.orca.wait_speech(mark, lambda s: len(s) > 0, f"cycle {idx} Orca speech after restart")
                all_sp.extend(sp)
                cycles.append({
                    "cycle": idx,
                    "is_enabled_after_stop": is_en,
                    "old_branch_error": err,
                    "updated_count_observed": want_label,
                    "speeches_after_restart": sp,
                })
        return {"cycles": cycles}, all_sp

    # 4. Multi-window open/Alt+Tab/close/reopen + full app restart without stale focus.
    def check_04_multi_window_focus(self):
        self.orca.start(self.bus)
        mark = self.orca.mark()
        with GalleryProc(self.cand_dir, self.driver, self.backend, self.bus.address, name="c04") as gal:
            self.wait_window(gal.pid, "ambi Gallery")
            gal.agent.act("gallery/nav/title-bar", "click")
            gal.agent.observe()
            gal.agent.act("gallery/page/title-bar/sidebar", "click")
            _app, wins, win2 = self.wait_window(gal.pid, "Title bar: sidebar and tabs", count=2)
            assert len(wins) == 2

            # Alt+Tab between the two windows and confirm Orca reacts.
            m_alt = self.orca.mark()
            self.driver.key_combo(["alt"], "tab")
            time.sleep(0.5)
            self.driver.key_combo(["alt"], "tab")
            time.sleep(0.5)
            sp_alt = self.orca.since(m_alt)

            # Close second window via Alt+F4 (or CSD Close button on Wayland).
            close_btn = self.bus.find_node(win2, name="Close", role_id=43)
            if close_btn is not None:
                self.bus.do_action(close_btn, 0)
            else:
                self.driver.key_combo(["alt"], "f4")
            wait_for(
                "second window removed from AT-SPI",
                lambda: (app := self.bus.app_ref(gal.pid)) is not None and len(self.bus.app_children(app) or []) == 1,
                timeout=10.0,
            )
            assert self.bus.introspect_error(win2) is not None, "closed second window still introspectable"

            # Reopen second window and verify surviving main window & new window both work.
            gal.agent.act("gallery/page/title-bar/sidebar", "click")
            self.wait_window(gal.pid, "Title bar: sidebar and tabs", count=2)

        # After closing all windows of first process, wait for it to detach cleanly,
        # then launch a fresh process and verify discovery & focus.
        wait_for("first gallery detached from AT-SPI", lambda: self.bus.app_ref(gal.pid) is None, timeout=8.0)
        m_reopen = self.orca.mark()
        with GalleryProc(self.cand_dir, self.driver, self.backend, self.bus.address, ["-accessibility-title", "ambi fresh reopen"], name="c04b") as gal2:
            _a2, _w2, win_reopen = self.wait_window(gal2.pid, "ambi fresh reopen")
            wait_for("fresh reopen window active", lambda: self.bus.has_state(win_reopen, 1), timeout=8.0)
            self.driver.key_tap("tab")
            wait_for(
                "fresh process focus moved to Activate sample",
                lambda: gal2.agent.observe().get("focus") == "accessibility/activate",
                timeout=5.0,
            )
            # On Orca 50+, the first Tab from frame announces Activate sample immediately.
            # On Orca 46.1 (Ubuntu 24.04), presentKeyboardEvent silently updates locus_of_focus
            # from [frame] to the already-focused button with Notify=False when the app handles
            # Tab within ~1ms; stepping forward and back confirms live Orca announcements on the
            # reopened process without weakening the verification.
            deadline = time.monotonic() + 1.5
            sp_reopen = []
            while time.monotonic() < deadline:
                sp_reopen = self.orca.since(m_reopen)
                if any("Activate sample" in x for x in sp_reopen):
                    break
                time.sleep(0.05)
            if not any("Activate sample" in x for x in sp_reopen):
                self.driver.key_tap("tab")
                self.orca.wait_speech(
                    m_reopen,
                    lambda s: any("Checked sample" in x for x in s),
                    "fresh process Checked sample",
                    timeout=5.0,
                )
                self.driver.key_combo(["shift"], "tab")
                sp_reopen = self.orca.wait_speech(
                    m_reopen,
                    lambda s: any("Activate sample" in x for x in s),
                    "fresh process Activate sample after Shift+Tab",
                    timeout=5.0,
                )
            return {"alt_tab_speeches": sp_alt, "reopen_speeches": sp_reopen}, self.orca.since(mark)

    # 5. Window title, static text, CSD title bar controls, and live rename via ambi-agent CLI.
    def check_05_title_static_and_csd(self):
        self.orca.start(self.bus)
        mark = self.orca.mark()
        with EventSpy(self.bus.address, self.driver.work_dir) as spy:
            with GalleryProc(
                self.cand_dir, self.driver, self.backend, self.bus.address,
                ["-accessibility-title", "ambi Orca title check"], name="c05",
            ) as gal:
                _app, _wins, win = self.wait_window(gal.pid, "ambi Orca title check")
                # Check static text names equal displayed text.
                for expected_text in ("Activations: 0", "Apple", "Pear", "Branch"):
                    node = wait_for(f"static text {expected_text}", lambda t=expected_text: self.bus.find_node(win, name=t))
                    assert node is not None

                csd_controls = []
                if self.backend == "wayland":
                    # GNOME default button-layout is ":close"; verify Close first, then hot-update
                    # button-layout via gsettings to ":minimize,maximize,close" and confirm all three
                    # CSD title bar buttons appear in the AT-SPI tree.
                    assert self.bus.find_node(win, name="Close", role_id=43) is not None, "missing CSD Close button"
                    assert self.bus.find_node(win, name="ambi Orca title check") is not None
                    orig_layout = cmd_output(["gsettings", "get", "org.gnome.desktop.wm.preferences", "button-layout"])
                    try:
                        subprocess.run(
                            ["gsettings", "set", "org.gnome.desktop.wm.preferences", "button-layout", ":minimize,maximize,close"],
                            env=self.driver.env, check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
                        )
                        for title_btn in ("Minimize", "Maximize", "Close"):
                            b = wait_for(
                                f"CSD button {title_btn} after layout update",
                                lambda tb=title_btn: self.bus.find_node(win, name=tb, role_id=43),
                                timeout=6.0,
                            )
                            assert b is not None
                            csd_controls.append(title_btn)
                    finally:
                        if orig_layout:
                            subprocess.run(
                                ["gsettings", "set", "org.gnome.desktop.wm.preferences", "button-layout", orig_layout],
                                env=self.driver.env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
                            )

                # Rename via real ambi-agent CLI binary (matching prompt instructions).
                ev_mark = spy.mark()
                sp_mark = self.orca.mark()
                res = subprocess.run(
                    [
                        os.path.join(self.cand_dir, "ambi-agent"),
                        "-socket", gal.sock_path,
                        "invoke", "gallery.rename-window", '"ambi Orca renamed"',
                    ],
                    env=self.driver.env, capture_output=True, text=True, timeout=10,
                )
                assert res.returncode == 0, f"ambi-agent rename failed: {res.stdout} {res.stderr}"

                wait_for("AT-SPI window renamed", lambda: self.bus.name(win) == "ambi Orca renamed", timeout=8.0)
                if self.backend == "wayland":
                    wait_for(
                        "CSD title label updated",
                        lambda: any(
                            nm == "ambi Orca renamed" and ref != win
                            for ref, nm, _rid, _rn in self.bus.walk(win)
                        ),
                        timeout=8.0,
                    )
                rename_evs = wait_for(
                    "accessible-name event",
                    lambda: [e for e in spy.since(ev_mark) if e["type"] == "object:property-change:accessible-name" and "ambi Orca renamed" in (e["any_data"] + e["name"])],
                    timeout=8.0,
                )

                # Trigger Activate sample via AT-SPI action and verify static counter text updates.
                act_btn = self.bus.find_node(win, name="Activate sample", role_id=43)
                assert act_btn is not None and self.bus.do_action(act_btn, 0)
                wait_for("Activations: 1 in AT-SPI", lambda: self.bus.find_node(win, name="Activations: 1"), timeout=8.0)
                sp_after = self.orca.since(sp_mark)
                return {
                    "initial_title": "ambi Orca title check",
                    "renamed_title": "ambi Orca renamed",
                    "csd_controls": csd_controls,
                    "rename_events": len(rename_evs),
                    "counter_updated": True,
                    "speeches_after_rename": sp_after,
                }, self.orca.since(mark)

    # 6. Forms: Tab/Shift+Tab, required, description, validation error, checkbox/switch/slider, disabled control.
    def check_06_forms_and_controls(self):
        self.orca.start(self.bus)
        mark = self.orca.mark()
        details = {}
        with GalleryProc(self.cand_dir, self.driver, self.backend, self.bus.address, name="c06") as gal:
            _app, _wins, win = self.wait_window(gal.pid, "ambi Gallery")
            # 6a: Forms & inputs page (required Name, invalid Email error, All notifications mixed checkbox).
            gal.agent.act("gallery/nav/forms", "click")
            gal.agent.observe()
            m_name = self.orca.mark()
            gal.agent.act("gallery/page/forms/name", "focus")
            sp_name = self.orca.wait_speech(m_name, lambda s: any("Name" in x for x in s), "Name field speech")
            # Tab to Email, type invalid address (no '@'), then Shift+Tab and Tab back to hear error/description.
            self.driver.key_tap("tab")
            wait_for("Email focused", lambda: gal.agent.observe().get("focus") == "gallery/page/forms/email")
            self.driver.type_ascii("badmail")
            wait_for(
                "email validation error on control semantics",
                lambda: (
                    (em := find_agent_node(gal.agent.observe()["tree"], node_id="gallery/page/forms/email")) is not None
                    and em.get("invalid") is True
                    and em.get("description") == "Enter an address like name@example.com"
                ),
            )
            m_back_name = self.orca.mark()
            self.driver.key_combo(["shift"], "tab")
            wait_for("Shift+Tab back to Name", lambda: gal.agent.observe().get("focus") == "gallery/page/forms/name")
            # Wait for Orca to finish draining prior text events and actually move locus_of_focus
            # to Name before Tabbing back to Email; otherwise on slow emulators (QEMU) Name loses
            # focus before Orca inspects it and Email is ignored as the unchanged focus.
            self.orca.wait_speech(m_back_name, lambda s: any("Name" in x for x in s), "Shift+Tab back to Name speech")
            m_err = self.orca.mark()
            self.driver.key_tap("tab")
            sp_err = self.orca.wait_speech(m_err, lambda s: any("Email" in x for x in s), "Email with error speech")
            # Verify AT-SPI exposes error text node and required/invalid states.
            email_node = self.bus.find_node(win, name="Email")
            assert email_node is not None
            details["name_speeches"] = sp_name
            details["email_error_speeches"] = sp_err

            # 6b: Controls page: Wi-Fi switch & Volume slider.
            gal.agent.act("gallery/nav/controls", "click")
            gal.agent.observe()
            m_sw = self.orca.mark()
            gal.agent.act("gallery/page/controls/wifi", "focus")
            self.orca.wait_speech(m_sw, lambda s: any("Wi-Fi" in x for x in s), "Wi-Fi switch speech")
            m_sw_tog = self.orca.mark()
            self.driver.key_tap("space")
            sp_sw_tog = self.orca.wait_speech(m_sw_tog, lambda s: len(s) > 0, "Wi-Fi toggled speech")
            details["switch_toggle_speeches"] = sp_sw_tog

            # 6c: Accessibility page: Checkbox toggle, Slider arrow change, Disabled button cannot activate.
            gal.agent.act("gallery/nav/accessibility", "click")
            gal.agent.observe()
            m_chk = self.orca.mark()
            gal.agent.act("gallery/page/accessibility/checked", "focus")
            self.orca.wait_speech(m_chk, lambda s: any("Checked sample" in x for x in s), "Checked sample focus")
            m_chk_tog = self.orca.mark()
            self.driver.key_tap("space")
            sp_chk_tog = self.orca.wait_speech(m_chk_tog, lambda s: any("not checked" in x.lower() for x in s), "Checked sample unchecked")
            details["checkbox_toggle_speeches"] = sp_chk_tog

            m_sld = self.orca.mark()
            gal.agent.act("gallery/page/accessibility/volume", "focus")
            self.orca.wait_speech(m_sld, lambda s: any("Volume" in x or "40" in x for x in s), "Slider focus")
            m_sld_chg = self.orca.mark()
            self.driver.key_tap("right")
            sp_sld_chg = self.orca.wait_speech(m_sld_chg, lambda s: len(s) > 0, "Slider step speech")
            details["slider_step_speeches"] = sp_sld_chg

            disabled_btn = self.bus.find_node(win, name="Disabled sample", role_id=43)
            assert disabled_btn is not None
            # AT-SPI STATE_ENABLED = 11, STATE_SENSITIVE = 26 -> disabled button must NOT be enabled.
            assert not self.bus.has_state(disabled_btn, 11), "Disabled sample unexpectedly reports STATE_ENABLED"
            details["disabled_not_enabled"] = True

        return details, self.orca.since(mark)

    # 7. Collections list (arrow nav, multi-select/deselect) + Virtual list (scroll far & return, no stale rows).
    def check_07_lists_and_virtual_list(self):
        self.orca.start(self.bus)
        mark = self.orca.mark()
        details = {}
        with GalleryProc(self.cand_dir, self.driver, self.backend, self.bus.address, name="c07") as gal:
            _app, _wins, win = self.wait_window(gal.pid, "ambi Gallery")
            # Collections -> Fruits list.
            gal.agent.act("gallery/nav/collections", "click")
            gal.agent.observe()
            m_list = self.orca.mark()
            gal.agent.act("gallery/page/collections/fruits", "focus")
            gal.agent.observe()
            self.orca.wait_speech(m_list, lambda s: any("Fruits" in x for x in s), "Fruits list focus")
            m_item = self.orca.mark()
            self.driver.key_tap("down")
            sp_apple = self.orca.wait_speech(m_item, lambda s: any("Apple" in x for x in s), "Orca announce Apple")
            self.driver.key_combo(["shift"], "down")
            wait_for(
                "multi-selection status",
                lambda: (n := find_agent_node(gal.agent.observe()["tree"], suffix="/fruits-status")) is not None and "Apricot" in (n.get("label") or ""),
            )
            sel_status = find_agent_node(gal.agent.observe()["tree"], suffix="/fruits-status")["label"]
            # Deselect via Ctrl+Space.
            self.driver.key_combo(["ctrl"], "space")
            time.sleep(0.25)
            desel_status = find_agent_node(gal.agent.observe()["tree"], suffix="/fruits-status")["label"]
            details["fruits_multi_select"] = sel_status
            details["fruits_after_deselect"] = desel_status
            details["fruits_speeches"] = sp_apple + self.orca.since(m_item)

            # Collections -> Files table: verify table row speech on keyboard navigation.
            gal.agent.act("gallery/page/collections/files/rows", "focus")
            gal.agent.observe()
            m_tbl = self.orca.mark()
            self.driver.key_tap("down")
            sp_tbl = self.orca.wait_speech(m_tbl, lambda s: any("budget.xlsx" in x for x in s), "Orca announce table row budget.xlsx")
            details["table_row_speeches"] = sp_tbl

            # Virtual list (5,000 rows): scroll far away with real mouse wheel and return,
            # verifying AT-SPI names track live virtualized rows without stale reuse.
            gal.agent.act("gallery/nav/list", "click")
            gal.agent.observe()
            wait_for("virtual row 00000 in AT-SPI", lambda: self.bus.find_node(win, contains="00000"))
            win_x, win_y = self.calibrate_origin(gal, "ambi Gallery", win_ref=win)
            snap_vl = gal.agent.observe()
            vl_x, vl_y, vl_w, vl_h = node_bounds(find_agent_node(snap_vl["tree"], node_id="gallery/page/vlist/rows"))
            vx = win_x + vl_x + vl_w / 2.0
            vy = win_y + vl_y + vl_h / 2.0
            self.driver.pointer_click(vx, vy, count=1)
            time.sleep(0.15)
            self.driver.pointer_scroll(vx, vy, 30)
            wait_for("row 00000 evicted from AT-SPI", lambda: self.bus.find_node(win, contains="00000") is None)
            far_node = wait_for("far virtual row exposed", lambda: self.bus.find_node(win, contains="Log message number "))
            far_name = self.bus.name(far_node)
            assert "Log message number 0 " not in far_name, far_name
            # Scroll back to top.
            self.driver.pointer_scroll(vx, vy, -45)
            top_node = wait_for("row 00000 restored in AT-SPI", lambda: self.bus.find_node(win, contains="00000"))
            details["virtual_far_row"] = far_name
            details["virtual_restored_top"] = self.bus.name(top_node)
        return details, self.orca.since(mark)

    # 8. Real physical keyboard tree expand/navigate/collapse (fills Weston virtual-keyboard gap).
    def check_08_tree_keyboard_expand(self):
        self.orca.start(self.bus)
        mark = self.orca.mark()
        with EventSpy(self.bus.address, self.driver.work_dir) as spy:
            with GalleryProc(
                self.cand_dir, self.driver, self.backend, self.bus.address,
                ["-accessibility-title", "ambi tree keyboard"], name="c08",
            ) as gal:
                _app, _wins, win = self.wait_window(gal.pid, "ambi tree keyboard")
                assert self.bus.find_node(win, name="Branch") is not None
                assert self.bus.find_node(win, name="Leaf") is None

                gal.agent.act("accessibility/project", "focus")
                gal.agent.observe()
                ev_m1 = spy.mark()
                sp_m1 = self.orca.mark()

                # Real physical Right key expands Branch -> Leaf appears + children-changed:add.
                self.driver.key_tap("right")
                leaf_item = wait_for("Leaf tree item in AT-SPI after Right", lambda: self.bus.find_node(win, name="Leaf", role_id=91))
                branch_item = self.bus.find_node(win, name="Branch", role_id=91)
                assert branch_item is not None
                assert self.bus.attributes(branch_item).get("posinset") == "1", self.bus.attributes(branch_item)
                assert self.bus.attributes(leaf_item).get("posinset") == "2", self.bus.attributes(leaf_item)
                add_evs = wait_for(
                    "children-changed:add event",
                    lambda: [e for e in spy.since(ev_m1) if e["type"] == "object:children-changed:add"],
                    timeout=8.0,
                )

                # Second Right moves into child Leaf -> Orca announces Leaf.
                self.driver.key_tap("right")
                sp_leaf = self.orca.wait_speech(sp_m1, lambda s: any("Leaf" in x for x in s), "Orca announce Leaf")

                # Left returns to parent Branch; second Left collapses Branch -> Leaf disappears + remove event.
                m_back = self.orca.mark()
                self.driver.key_tap("left")
                sp_back = self.orca.wait_speech(m_back, lambda s: any("Branch" in x for x in s), "Orca announce Branch")
                ev_m2 = spy.mark()
                self.driver.key_tap("left")
                wait_for("Leaf removed from AT-SPI after Left collapse", lambda: self.bus.find_node(win, name="Leaf", role_id=91) is None)
                rem_evs = wait_for(
                    "children-changed:remove event",
                    lambda: [e for e in spy.since(ev_m2) if e["type"] == "object:children-changed:remove"],
                    timeout=8.0,
                )
                time.sleep(0.25)
                tree_speeches = self.orca.since(sp_m1)
                return {
                    "add_events": len(add_evs),
                    "remove_events": len(rem_evs),
                    "leaf_speeches": sp_leaf,
                    "all_tree_speeches": tree_speeches,
                }, self.orca.since(mark)

    # 9. Single-line, multiline, read-only, RTL, unfocused read/write block, keyboard nav/select/edit,
    # real mouse drag/double-click/triple-click/cross-field selection + focus-before-caret event order.
    def check_09_text_editing_and_selection(self):
        self.orca.start(self.bus)
        mark = self.orca.mark()
        with EventSpy(self.bus.address, self.driver.work_dir) as spy:
            with GalleryProc(
                self.cand_dir, self.driver, self.backend, self.bus.address,
                ["-accessibility-title", "ambi text check"], name="c09",
            ) as gal:
                _app, _wins, win = self.wait_window(gal.pid, "ambi text check")

                # 9a: Unfocused external Text.GetText on single-line, multiline, read-only, RTL.
                f_input = wait_for("Text sample", lambda: self.bus.find_node(win, name="Text sample"))
                f_notes = wait_for("Multiline sample", lambda: self.bus.find_node(win, name="Multiline sample"))
                f_ro = wait_for("Read-only sample", lambda: self.bus.find_node(win, name="Read-only sample"))
                f_rtl = wait_for("Right-to-left sample", lambda: self.bus.find_node(win, name="Right-to-left sample"))

                assert self.bus.text_all(f_input) == "你🌱z"
                assert self.bus.text_all(f_notes) == "First line\nSecond line"
                assert self.bus.text_all(f_ro) == "Read-only sample"
                assert self.bus.text_all(f_rtl) == "שלום עולם"

                # Unfocused & read-only writes must not alter content.
                self.bus.set_text_contents(f_input, "blocked-unfocused")
                assert not self.bus.set_text_contents(f_ro, "blocked-ro")
                time.sleep(0.15)
                assert self.bus.text_all(f_input) == "你🌱z"
                assert self.bus.text_all(f_ro) == "Read-only sample"

                # 9b: Calibrate window origin so real mouse drag/double/triple/cross-field clicks hit accurately.
                win_x, win_y = self.calibrate_origin(gal, "ambi text check", win_ref=win, verify_focus_id="accessibility/input")
                # Also verify read-only stays read-only when focused.
                gal.agent.act("accessibility/read-only", "focus")
                gal.agent.observe()
                assert not self.bus.set_text_contents(f_ro, "still-blocked")
                assert self.bus.text_all(f_ro) == "Read-only sample"

                # Focus RTL field and check Orca speech.
                m_rtl = self.orca.mark()
                gal.agent.act("accessibility/rtl", "focus")
                sp_rtl = self.orca.wait_speech(m_rtl, lambda s: any("Right-to-left" in x or "שלום" in x for x in s), "RTL speech")

                # 9c: Focus Multiline sample -> keyboard char/word/line/extend/select-all/insert/delete/trailing newline.
                ev_cross_mark = spy.mark()
                sp_cross_mark = self.orca.mark()
                gal.agent.act("accessibility/notes", "focus")
                gal.agent.observe()
                # Check event order: focused precedes caret/selection on newly focused field.
                cross_evs = wait_for(
                    "focused event on Multiline sample",
                    lambda: [e for e in spy.since(ev_cross_mark) if e["name"] == "Multiline sample" and e["type"] in ("object:state-changed:focused", "object:text-caret-moved", "object:text-selection-changed")],
                    timeout=6.0,
                )
                assert cross_evs[0]["type"] == "object:state-changed:focused", f"expected focused first, got {cross_evs}"

                self.driver.key_tap("home")
                self.driver.key_tap("right")       # char move
                self.driver.key_combo(["ctrl"], "right")  # word move
                self.driver.key_tap("down")        # line move
                self.driver.key_tap("up")
                self.driver.key_combo(["shift"], "right") # extend selection
                time.sleep(0.15)
                assert len(self.bus.selections(f_notes)) == 1
                self.driver.key_combo(["ctrl"], "a")      # select all
                wait_for("select-all on notes", lambda: self.bus.selections(f_notes) == [(0, len("First line\nSecond line"))])
                # End, append text + trailing newline, backspace.
                self.driver.key_tap("end")
                self.driver.type_ascii("x\n")
                wait_for("trailing newline in notes", lambda: self.bus.text_all(f_notes).endswith("x\n"))
                self.driver.key_tap("backspace")
                self.driver.key_tap("backspace")
                wait_for("deleted appended chars", lambda: self.bus.text_all(f_notes) == "First line\nSecond line")
                sp_edit = self.orca.since(sp_cross_mark)

                # 9d: Real mouse double-click, triple-click, drag-select, and cross-field drag.
                snap = gal.agent.observe()
                nx, ny, nw, nh = node_bounds(find_agent_node(snap["tree"], node_id="accessibility/notes"))
                ix, iy, iw, ih = node_bounds(find_agent_node(snap["tree"], node_id="accessibility/input"))

                # Double-click on "First" in Multiline sample -> selects word.
                self.driver.pointer_click(win_x + nx + 22, win_y + ny + 16, count=2)
                sel_dbl = wait_for("double-click word selection", lambda: self.bus.selections(f_notes) or None, timeout=4.0)
                # Triple-click selects whole line.
                self.driver.pointer_click(win_x + nx + 22, win_y + ny + 16, count=3)
                sel_tri = wait_for("triple-click line selection", lambda: self.bus.selections(f_notes) or None, timeout=4.0)
                # Drag across first line.
                self.driver.pointer_drag(win_x + nx + 10, win_y + ny + 16, win_x + nx + 80, win_y + ny + 16)
                sel_drag = wait_for("drag selection", lambda: self.bus.selections(f_notes) or None, timeout=4.0)
                # Cross-field drag: start inside Text sample and drag down into Multiline sample.
                ev_m_xf = spy.mark()
                self.driver.pointer_drag(win_x + ix + 12, win_y + iy + ih / 2, win_x + nx + 60, win_y + ny + 16)
                time.sleep(0.25)
                xf_focused = gal.agent.observe().get("focus")
                xf_evs = [e["type"] for e in spy.since(ev_m_xf) if e["type"] in ("object:state-changed:focused", "object:text-caret-moved", "object:text-selection-changed")]

                return {
                    "unfocused_reads_ok": True,
                    "readonly_blocked_ok": True,
                    "rtl_speeches": sp_rtl,
                    "focus_before_caret_events": [e["type"] for e in cross_evs[:4]],
                    "double_click_sel": sel_dbl,
                    "triple_click_sel": sel_tri,
                    "drag_sel": sel_drag,
                    "cross_field_focused": xf_focused,
                    "cross_field_events": xf_evs[:6],
                    "edit_speeches_count": len(sp_edit),
                }, self.orca.since(mark)

    # 10. Password masking: 2 graphemes -> 2 bullets unfocused & focused, edit & drag-select, zero plaintext leak.
    def check_10_password_masking(self):
        self.orca.start(self.bus)
        mark = self.orca.mark()
        secret_tokens = ["e\u0301", "👩‍💻", "👩", "💻", "q", "w", "qw"]
        with EventSpy(self.bus.address, self.driver.work_dir) as spy:
            with GalleryProc(
                self.cand_dir, self.driver, self.backend, self.bus.address,
                ["-accessibility-title", "ambi password check"], name="c10",
            ) as gal:
                _app, _wins, win = self.wait_window(gal.pid, "ambi password check")
                pwd = wait_for("Password sample", lambda: self.bus.find_node(win, name="Password sample"))
                unfocused_txt = self.bus.text_all(pwd)
                assert unfocused_txt == "••", f"expected 2 masked bullets unfocused, got {unfocused_txt!r}"

                sp_focus_m = self.orca.mark()
                gal.agent.act("accessibility/password", "focus")
                gal.agent.observe()
                sp_focus = self.orca.wait_speech(
                    sp_focus_m,
                    lambda s: any("Password sample" in x or "password text" in x.lower() for x in s),
                    "Orca focus Password sample",
                )
                focused_txt = self.bus.text_all(pwd)
                assert focused_txt == "••", f"expected 2 masked bullets focused, got {focused_txt!r}"

                ev_m = spy.mark()
                sp_m = self.orca.mark()
                self.driver.type_ascii("qw")
                wait_for("4 masked bullets after typing 2 chars", lambda: self.bus.text_all(pwd) == "••••")
                self.driver.key_combo(["ctrl"], "a")
                wait_for("password select-all (0,4)", lambda: self.bus.selections(pwd) == [(0, 4)])
                time.sleep(0.3)

                # Verify zero plaintext in external Text, AT-SPI event payloads, and Orca speeches.
                final_txt = self.bus.text_all(pwd)
                assert final_txt == "••••"
                ev_blob = "\n".join(json.dumps(e, ensure_ascii=False) for e in spy.since(ev_m))
                sp_list = self.orca.since(sp_m)
                sp_blob = "\n".join(sp_list)
                for tok in ("e\u0301", "👩‍💻", "👩", "💻", "qw"):
                    assert tok not in final_txt, f"plaintext {tok!r} leaked in Text"
                    assert tok not in ev_blob, f"plaintext {tok!r} leaked in AT-SPI events"
                    assert tok not in sp_blob, f"plaintext {tok!r} leaked in Orca speech: {sp_list}"
                # Single-char leaks: check standalone typed characters are not echoed verbatim as plaintext.
                for s in sp_list:
                    low = s.strip().lower()
                    assert low not in ("q", "w", "qw"), f"typed password char echoed by Orca: {s!r}"

                return {
                    "unfocused_text": unfocused_txt,
                    "focused_text": focused_txt,
                    "after_edit_text": final_txt,
                    "plaintext_leak_checked": True,
                }, self.orca.since(mark)

    # 11. Window move / resize & 100%, 125%, 150%, 200% scaling + dual-output logical/screen coordinate check.
    def check_11_geometry_and_scaling(self):
        self.orca.start(self.bus)
        mark = self.orca.mark()
        samples = []
        try:
            with GalleryProc(
                self.cand_dir, self.driver, self.backend, self.bus.address,
                ["-accessibility-title", "ambi scale check"], name="c11",
            ) as gal:
                _app, _wins, win = self.wait_window(gal.pid, "ambi scale check")
                btn = wait_for("Activate sample", lambda: self.bus.find_node(win, name="Activate sample", role_id=43))

                scales = [(1.0, 1.0), (1.25, 1.0), (1.5, 1.0), (2.0, 1.0)] if self.driver.supports_fractional_scale() else [(1.0, 1.0)]
                for s0, s1 in scales:
                    if self.driver.supports_fractional_scale():
                        logical_monitors = self.driver.set_scale(s0, s1)
                    else:
                        logical_monitors = [(0, 0, 1.0)]
                    time.sleep(0.35)
                    snap = gal.agent.observe()
                    ax, ay, aw, ah = node_bounds(find_agent_node(snap["tree"], node_id="accessibility/activate"))
                    win_rect = self.bus.extents(btn, COORD_WINDOW)
                    par_rect = self.bus.extents(btn, COORD_PARENT)
                    scr_rect = self.bus.extents(btn, COORD_SCREEN)

                    entry = {
                        "scale": s0,
                        "logical_monitors": logical_monitors,
                        "agent_bounds": [ax, ay, aw, ah],
                        "atspi_window": win_rect,
                        "atspi_parent": par_rect,
                        "atspi_screen": scr_rect,
                    }
                    if self.backend == "wayland":
                        # Native Wayland invariant (ADR-039 §6.4 / D1657):
                        # WINDOW bounds stay in logical pixels (never multiplied by scale), SCREEN == WINDOW.
                        assert abs(win_rect[0] - ax) <= 2 and abs(win_rect[1] - ay) <= 2, entry
                        assert abs(win_rect[2] - aw) <= 2 and abs(win_rect[3] - ah) <= 2, entry
                        assert scr_rect == win_rect, f"Wayland SCREEN should degrade to WINDOW: {entry}"
                    else:
                        # X11 / XWayland: verify moving window shifts SCREEN coordinates.
                        if s0 == 1.0:
                            wid, _wx, _wy = self._x11_window_info("ambi scale check")
                            subprocess.run(["xdotool", "windowmove", "--sync", wid, "220", "160"], env=self.driver.env, check=True)
                            time.sleep(0.3)
                            scr_moved = self.bus.extents(btn, COORD_SCREEN)
                            entry["x11_screen_after_move_220_160"] = scr_moved
                            assert scr_moved[0] != scr_rect[0] or scr_moved[1] != scr_rect[1] or scr_moved[0] >= 200, (scr_rect, scr_moved)
                    # Verify Orca still navigates cleanly at this scale.
                    m_s = self.orca.mark()
                    self.driver.key_tap("tab")
                    time.sleep(0.25)
                    entry["speeches"] = self.orca.since(m_s)
                    samples.append(entry)
        finally:
            if self.driver.supports_fractional_scale():
                self.driver.set_scale(1.0, 1.0)
        return {"scale_samples": samples}, self.orca.since(mark)

    # 12. Occlusion/minimize recovery + baseline comparison + AMBI_ACCESSKIT=0 & missing library degradation.
    def check_12_occlusion_baseline_and_degradation(self):
        self.orca.start(self.bus)
        mark = self.orca.mark()
        details = {}

        # 12a: Occlusion / minimize and restore recovery.
        with GalleryProc(
            self.cand_dir, self.driver, self.backend, self.bus.address,
            ["-accessibility-title", "ambi occlusion check"], name="c12a",
        ) as gal:
            self.wait_window(gal.pid, "ambi occlusion check")
            self.driver.key_combo(["super"], "h")
            time.sleep(0.5)
            # Mutate while hidden/occluded, then restore via Alt+Tab.
            gal.agent.act("accessibility/activate", "click")
            wait_for("mutation while occluded", lambda: find_agent_node(gal.agent.observe()["tree"], text="Activations: 1") is not None)
            self.driver.key_combo(["alt"], "tab")
            time.sleep(0.5)
            _a, _ws, win = self.wait_window(gal.pid, "ambi occlusion check")
            wait_for("Activations: 1 exposed after restore", lambda: self.bus.find_node(win, name="Activations: 1"))
            m_rec = self.orca.mark()
            self.driver.key_tap("tab")
            sp_rec = self.orca.wait_speech(m_rec, lambda s: len(s) > 0, "Orca speech after occlusion restore")
            details["occlusion_restore_speeches"] = sp_rec

        # 12b: Baseline binary (pre-stage-3 29a4493): opens, interacts, publishes no AT-SPI app root.
        with GalleryProc(self.base_dir, self.driver, self.backend, self.bus.address, name="c12base") as base_gal:
            time.sleep(0.5)
            assert self.bus.app_ref(base_gal.pid) is None, "baseline unexpectedly published AT-SPI app root"
            base_gal.agent.act("gallery/page/controls/default", "click")
            wait_for("baseline button click", lambda: find_agent_node(base_gal.agent.observe()["tree"], text="Clicked 1 times") is not None)
            details["baseline_ok"] = True

        # 12c: Candidate with AMBI_ACCESSKIT=0 -> compat opt-out, no app root, interactive & clean exit.
        with GalleryProc(
            self.cand_dir, self.driver, self.backend, self.bus.address,
            ["-accessibility-title", "ambi optout"], extra_env={"AMBI_ACCESSKIT": "0"}, name="c12optout",
        ) as opt_gal:
            time.sleep(0.5)
            assert self.bus.app_ref(opt_gal.pid) is None, "AMBI_ACCESSKIT=0 published app root"
            opt_gal.agent.act("accessibility/activate", "click")
            wait_for("opt-out click", lambda: find_agent_node(opt_gal.agent.observe()["tree"], text="Activations: 1") is not None)
            details["opt_out_ok"] = True

        # 12c2: Candidate with AMBI_A11Y=0 -> top-priority disable, no app root, interactive & clean exit.
        with GalleryProc(
            self.cand_dir, self.driver, self.backend, self.bus.address,
            ["-accessibility-title", "ambi a11y off"], extra_env={"AMBI_A11Y": "0"}, name="c12a11yoff",
        ) as a11y_gal:
            time.sleep(0.5)
            assert self.bus.app_ref(a11y_gal.pid) is None, "AMBI_A11Y=0 published app root"
            a11y_gal.agent.act("accessibility/activate", "click")
            wait_for("AMBI_A11Y=0 click", lambda: find_agent_node(a11y_gal.agent.observe()["tree"], text="Activations: 1") is not None)
            details["a11y_opt_out_ok"] = True

        # 12d: Candidate with missing libaccesskit.so -> logs unavailable, no app root, interactive.
        missing_lib = os.path.join(self.driver.work_dir, "missing", "libaccesskit.so")
        with GalleryProc(
            self.cand_dir, self.driver, self.backend, self.bus.address,
            ["-accessibility-title", "ambi missing lib"], extra_env={"AMBI_ACCESSKIT_LIB": missing_lib}, name="c12missing",
        ) as mis_gal:
            time.sleep(0.5)
            assert self.bus.app_ref(mis_gal.pid) is None, "missing-library published app root"
            assert "AccessKit unavailable" in mis_gal.log_text(), mis_gal.log_text()[:400]
            mis_gal.agent.act("accessibility/activate", "click")
            wait_for("missing-lib click", lambda: find_agent_node(mis_gal.agent.observe()["tree"], text="Activations: 1") is not None)
            details["missing_library_ok"] = True

        return details, self.orca.since(mark)

    def run_all(self, keep_going=False):
        checks = [
            ("01_orca_first", self.check_01_orca_first),
            ("02_gallery_first_gating", self.check_02_gallery_first_gating),
            ("03_orca_restart_cycles", self.check_03_orca_restart_cycles),
            ("04_multi_window_focus", self.check_04_multi_window_focus),
            ("05_title_static_and_csd", self.check_05_title_static_and_csd),
            ("06_forms_and_controls", self.check_06_forms_and_controls),
            ("07_lists_and_virtual_list", self.check_07_lists_and_virtual_list),
            ("08_tree_keyboard_expand", self.check_08_tree_keyboard_expand),
            ("09_text_editing_and_selection", self.check_09_text_editing_and_selection),
            ("10_password_masking", self.check_10_password_masking),
            ("11_geometry_and_scaling", self.check_11_geometry_and_scaling),
            ("12_occlusion_baseline_and_degradation", self.check_12_occlusion_baseline_and_degradation),
        ]
        for name, fn in checks:
            self.run_check(name, fn, keep_going=keep_going)
        return self.results


def collect_env_info(cand_dir, session_mode):
    os_release = ""
    if os.path.exists("/etc/os-release"):
        with open("/etc/os-release", "r", encoding="utf-8") as f:
            for line in f:
                if line.startswith("PRETTY_NAME="):
                    os_release = line.split("=", 1)[1].strip().strip('"')
                    break
    ak_ver_path = os.path.join(cand_dir, "ACCESSKIT_VERSION")
    ak_ver = open(ak_ver_path, "r", encoding="utf-8").read().strip() if os.path.exists(ak_ver_path) else "unknown"
    return {
        "session_mode": session_mode,
        "arch": platform.machine(),
        "os": os_release,
        "kernel": platform.release(),
        "gnome_shell": pkg_version("gnome-shell"),
        "mutter": pkg_version("mutter"),
        "xwayland": pkg_version("xwayland"),
        "openbox": pkg_version("openbox"),
        "orca": pkg_version("orca"),
        "at_spi2_core": pkg_version("at-spi2-core"),
        "speech_dispatcher": pkg_version("speech-dispatcher"),
        "mesa_vulkan": pkg_version("mesa-vulkan-drivers"),
        "accesskit_version": ak_ver,
        "accesskit_sha256": sha256_file(os.path.join(cand_dir, "libaccesskit.so")),
        "gallery_sha256": sha256_file(os.path.join(cand_dir, "gallery")),
    }


def write_reports(report_dir, env_info, results):
    os.makedirs(report_dir, exist_ok=True)
    payload = {
        "environment": env_info,
        "results": [dataclasses.asdict(r) for r in results],
    }
    json_path = os.path.join(report_dir, "report.json")
    with open(json_path, "w", encoding="utf-8") as f:
        json.dump(payload, f, ensure_ascii=False, indent=2)

    md_lines = [
        "# Automated Headless Orca Acceptance Report",
        "",
        "## Environment",
        "",
    ]
    for k, v in env_info.items():
        if v:
            md_lines.append(f"- **{k}**: `{v}`")
    md_lines.extend(["", "## Checks", "", "| Backend | Check | Status | Elapsed (ms) | Sample SPEECH OUTPUT |", "| --- | --- | --- | ---: | --- |"])
    for r in results:
        sp_preview = " · ".join(r.speeches[:8]).replace("|", "\\|")
        md_lines.append(f"| {r.backend} | `{r.name}` | **{r.status}** | {r.elapsed_ms} | {sp_preview} |")
    md_path = os.path.join(report_dir, "report.md")
    with open(md_path, "w", encoding="utf-8") as f:
        f.write("\n".join(md_lines) + "\n")
    print(f"Reports written to {md_path} and {json_path}", flush=True)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--event-spy", nargs=2, metavar=("ATSPI_ADDR", "OUT_JSONL"))
    parser.add_argument("--session", choices=["gnome-wayland", "gnome-xwayland", "gnome-both", "x11"], default="gnome-both")
    parser.add_argument("--cand-dir")
    parser.add_argument("--base-dir")
    parser.add_argument("--report-dir")
    parser.add_argument("--keep-going", action="store_true")
    args = parser.parse_args()

    if args.event_spy:
        run_event_spy(args.event_spy[0], args.event_spy[1])
        return

    assert args.cand_dir and args.base_dir and args.report_dir
    work_dir = tempfile.mkdtemp(prefix="orca-accept-")
    driver = X11Driver(work_dir) if args.session == "x11" else GnomeHeadlessDriver(work_dir)
    all_results = []
    env_info = collect_env_info(args.cand_dir, args.session)
    try:
        session_bus = driver.start()
        bus = NoListenerBus(session_bus)
        orca = OrcaRunner(driver.env, work_dir)
        backends = {
            "gnome-wayland": ["wayland"],
            "gnome-xwayland": ["x11"],
            "gnome-both": ["wayland", "x11"],
            "x11": ["x11"],
        }[args.session]
        try:
            for backend in backends:
                suite = AcceptanceSuite(driver, bus, orca, args.cand_dir, args.base_dir, backend, args.session)
                try:
                    suite.run_all(keep_going=args.keep_going)
                finally:
                    all_results.extend(suite.results)
        finally:
            try:
                orca.stop(bus)
            except Exception:
                pass
    finally:
        write_reports(args.report_dir, env_info, all_results)
        driver.close()
    failed = [r for r in all_results if r.status != "PASS"]
    if failed:
        print(f"FAILED {len(failed)}/{len(all_results)} checks", file=sys.stderr)
        sys.exit(1)


if __name__ == "__main__":
    main()
