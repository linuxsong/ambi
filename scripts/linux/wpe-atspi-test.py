#!/usr/bin/env python3
"""Verify AccessKit + WPE WebKit AT-SPI coexistence in a real Wayland or X11 window.

Runs inside a private `dbus-run-session` with an active Wayland compositor
(Weston headless) or X11 server (Xvfb). Enables org.a11y.Status.IsEnabled,
launches the Stage 3 WebView fixture with both libaccesskit.so and
libWPEWebKit-2.0.so.1 active in the same process, and asserts via AT-SPI that:

  1. ambi's AccessKit tree exposes "Ambi Host Button".
  2. WPE WebKit's AT-SPI tree exposes "Ambi WPE Accessibility Heading" and
     "Ambi Web DOM Button".
  3. The process stays live and responsive throughout inspection.
"""

import argparse
from collections import deque
import os
import re
import subprocess
import sys
import tempfile
import time

import gi

gi.require_version("Atspi", "2.0")
from gi.repository import Atspi, Gio, GLib

BUS = "org.a11y.Bus"
REGISTRY = "org.a11y.atspi.Registry"
REGISTRY_PATH = "/org/a11y/atspi/registry"
ROOT = "/org/a11y/atspi/accessible/root"
ACCESSIBLE = "org.a11y.atspi.Accessible"
DBUS = "org.freedesktop.DBus"
STRIPPED_ENV_KEYS = (
    "AT_SPI_BUS_ADDRESS",
    "AMBI_A11Y",
    "AMBI_ACCESSKIT",
    "AMBI_ATSPI_NATIVE",
    "AMBI_AGENT",
)
MIN_ATSPI_CORE_VERSION = (2, 52, 0)
AMBI_NODE_MARKERS = (
    "WebView Stage 3 Linux test",
    "Ambi Host Button",
    "loaded:1 err:0",
)
WPE_NODE_MARKERS = (
    "Ambi WPE Accessibility Heading",
    "Ambi Web DOM Button",
)


def call(bus, destination, path, interface, method, args=None):
    return bus.call_sync(
        destination, path, interface, method, args, None, Gio.DBusCallFlags.NONE, 2000, None
    ).unpack()


def get_prop(bus, destination, path, interface, prop):
    val, = call(
        bus,
        destination,
        path,
        DBUS + ".Properties",
        "Get",
        GLib.Variant("(ss)", (interface, prop)),
    )
    return val


def start_atspi_bus():
    session = Gio.bus_get_sync(Gio.BusType.SESSION, None)
    status = GLib.Variant("(ssv)", ("org.a11y.Status", "IsEnabled", GLib.Variant("b", True)))
    call(session, BUS, "/org/a11y/bus", DBUS + ".Properties", "Set", status)
    address, = call(session, BUS, "/org/a11y/bus", BUS, "GetAddress")
    os.environ["AT_SPI_BUS_ADDRESS"] = address
    bus = Gio.DBusConnection.new_for_address_sync(
        address,
        Gio.DBusConnectionFlags.AUTHENTICATION_CLIENT
        | Gio.DBusConnectionFlags.MESSAGE_BUS_CONNECTION,
        None,
        None,
    )
    deadline = time.monotonic() + 8.0
    while time.monotonic() < deadline:
        try:
            call(bus, REGISTRY, REGISTRY_PATH, REGISTRY, "GetRegisteredEvents")
            break
        except GLib.Error:
            time.sleep(0.05)
    else:
        raise RuntimeError("timed out waiting for AT-SPI registry")
    # Register an active AT-SPI listener (like Orca) so AccessKit leaves lazy
    # Pending mode and publishes the ambi native control tree alongside WPE.
    Atspi.init()
    listener = Atspi.EventListener.new(lambda _ev: None)
    listener.register("object:state-changed")
    return session, bus, address, listener


def parse_atspi_version(text):
    if not text:
        return None
    match = re.search(r"(\d+)\.(\d+)(?:\.(\d+))?", text)
    if not match:
        return None
    return (int(match.group(1)), int(match.group(2)), int(match.group(3) or 0))


def check_atspi_version(version, min_version=MIN_ATSPI_CORE_VERSION):
    if version is None:
        return False, "at-spi2-core version could not be determined"
    if version < min_version:
        found = ".".join(map(str, version))
        want = ".".join(map(str, min_version))
        return False, f"at-spi2-core version {found} is older than required {want}"
    return True, ".".join(map(str, version))


def detect_atspi_version():
    get_ver = getattr(Atspi, "get_version", None)
    if callable(get_ver):
        ver = get_ver()
        if isinstance(ver, tuple) and len(ver) >= 2:
            return (int(ver[0]), int(ver[1]), int(ver[2] if len(ver) >= 3 else 0)), "libatspi"
    try:
        res = subprocess.run(
            ["dpkg-query", "-W", "-f=${Version}", "at-spi2-core"],
            capture_output=True,
            text=True,
            timeout=5,
        )
        if res.returncode == 0:
            parsed = parse_atspi_version(res.stdout.strip())
            if parsed is not None:
                return parsed, res.stdout.strip()
    except (OSError, subprocess.SubprocessError):
        pass
    return None, "unknown"


def build_fixture_env(base_env, backend, accesskit_lib, disable_a11y=False, native_atspi=False):
    env = dict(base_env)
    # Let AccessKit/native AT-SPI and WPE discover the bus via org.a11y.Bus
    # without inheriting stale accessibility mode flags from the host shell.
    for key in STRIPPED_ENV_KEYS:
        env.pop(key, None)
    env["AMBI_WINDOW_BACKEND"] = backend
    env["AMBI_ACCESSKIT_LIB"] = accesskit_lib
    if disable_a11y:
        env["AMBI_A11Y"] = "0"
    elif native_atspi:
        env["AMBI_ATSPI_NATIVE"] = "1"
    return env


def connection_pid(bus, dest):
    try:
        pid, = call(
            bus,
            DBUS,
            "/org/freedesktop/DBus",
            DBUS,
            "GetConnectionUnixProcessID",
            GLib.Variant("(s)", (dest,)),
        )
        return int(pid)
    except GLib.Error as err:
        remote = Gio.DBusError.get_remote_error(err)
        if remote in (DBUS + ".Error.NameHasNoOwner", DBUS + ".Error.ServiceUnknown"):
            return None
        raise


def read_process_tree_pids(root_pid, proc_root="/proc"):
    if root_pid is None or root_pid <= 0:
        return set()
    allowed = {int(root_pid)}
    children = {}
    try:
        entries = os.listdir(proc_root)
    except OSError:
        return allowed
    for entry in entries:
        if not entry.isdigit():
            continue
        pid = int(entry)
        try:
            with open(os.path.join(proc_root, entry, "stat"), "r", encoding="utf-8", errors="replace") as f:
                stat = f.read()
        except OSError:
            continue
        rparen = stat.rfind(")")
        if rparen < 0:
            continue
        fields = stat[rparen + 2 :].split()
        if len(fields) < 2:
            continue
        try:
            ppid = int(fields[1])
        except ValueError:
            continue
        children.setdefault(ppid, []).append(pid)
    queue = deque([int(root_pid)])
    while queue:
        cur = queue.popleft()
        for child in children.get(cur, ()):
            if child not in allowed:
                allowed.add(child)
                queue.append(child)
    return allowed


def evaluate_wpe_atspi_nodes(nodes, target_pid, allowed_wpe_pids, disable_a11y=False, target_app_present=False):
    ambi_flags = tuple(
        any(owner_pid == target_pid and marker in name for _, _, owner_pid, _, name in nodes)
        for marker in AMBI_NODE_MARKERS
    )
    wpe_flags = tuple(
        any(owner_pid in allowed_wpe_pids and marker in name for _, _, owner_pid, _, name in nodes)
        for marker in WPE_NODE_MARKERS
    )
    has_target_app = bool(target_app_present) or any(
        depth == 0 and owner_pid == target_pid for depth, _, owner_pid, _, _ in nodes
    )
    flags = ambi_flags + wpe_flags
    if disable_a11y:
        return (all(wpe_flags) and not any(ambi_flags) and not has_target_app), flags
    return all(flags), flags


def walk(bus, dest, owner_pid, path, depth, max_depth, seen, out, pid_cache=None, allowed_pids=None):
    if pid_cache is None:
        pid_cache = {dest: owner_pid}
    key = (dest, path)
    if depth > max_depth or key in seen:
        return
    seen.add(key)
    name = ""
    role = ""
    try:
        name = get_prop(bus, dest, path, ACCESSIBLE, "Name") or ""
    except GLib.Error:
        pass
    try:
        role, = call(bus, dest, path, ACCESSIBLE, "GetRoleName")
    except GLib.Error:
        pass
    out.append((depth, dest, owner_pid, role, name))
    try:
        children, = call(bus, dest, path, ACCESSIBLE, "GetChildren")
    except GLib.Error:
        return
    for child_dest, child_path in children[:64]:
        if not child_dest or not child_path:
            continue
        if child_dest != dest:
            if child_dest not in pid_cache:
                pid_cache[child_dest] = connection_pid(bus, child_dest)
            child_pid = pid_cache[child_dest]
            if child_pid is None or (allowed_pids is not None and child_pid not in allowed_pids):
                continue
        else:
            child_pid = owner_pid
        walk(bus, child_dest, child_pid, child_path, depth + 1, max_depth, seen, out, pid_cache, allowed_pids)


def read_log_tail(logf, limit=65536):
    logf.flush()
    logf.seek(0, os.SEEK_END)
    size = logf.tell()
    start = max(0, size - limit)
    logf.seek(start)
    data = logf.read(limit)
    text = data.decode("utf-8", errors="replace")
    if start > 0:
        return f"[truncated {start} bytes]\n{text}"
    return text


def stop_process(proc, timeout=5):
    if proc.poll() is not None:
        return
    proc.terminate()
    try:
        proc.wait(timeout=timeout)
    except subprocess.TimeoutExpired:
        proc.kill()
        proc.wait(timeout=timeout)


def run_fixture_with_log(cmd, env, poll_fn, timeout=15.0, poll_interval=0.15, log_tail_bytes=65536, on_spawn=None):
    # Redirect stdout+stderr to an unlinked temporary file instead of PIPE so
    # chatty fixtures (>64 KiB) never deadlock while the parent polls AT-SPI.
    with tempfile.TemporaryFile(mode="w+b") as logf:
        proc = subprocess.Popen(
            cmd,
            env=env,
            stdout=logf,
            stderr=subprocess.STDOUT,
        )
        if on_spawn is not None:
            on_spawn(proc.pid)
        deadline = time.monotonic() + timeout
        last_result = None
        try:
            while time.monotonic() < deadline:
                if proc.poll() is not None:
                    proc.wait(timeout=2)
                    raise RuntimeError(
                        f"fixture exited prematurely rc={proc.returncode}\noutput:\n"
                        f"{read_log_tail(logf, log_tail_bytes)}"
                    )
                done, last_result = poll_fn()
                if done:
                    return True, last_result, ""
                time.sleep(poll_interval)
            stop_process(proc)
            return False, last_result, read_log_tail(logf, log_tail_bytes)
        finally:
            stop_process(proc)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--backend", choices=("wayland", "x11"), required=True)
    mode = ap.add_mutually_exclusive_group()
    mode.add_argument("--disable-a11y", action="store_true", help="set AMBI_A11Y=0 explicitly")
    mode.add_argument("--native-atspi", action="store_true", help="set AMBI_ATSPI_NATIVE=1 explicitly")
    ap.add_argument("binary")
    ap.add_argument("accesskit_lib")
    args = ap.parse_args()

    _session, a11y_bus, _a11y_addr, _listener = start_atspi_bus()
    version, version_source = detect_atspi_version()
    ver_ok, ver_detail = check_atspi_version(version)
    print(f"at_spi2_core={ver_detail} source={version_source}")
    if not ver_ok:
        print(f"wpe-atspi-test: {ver_detail}", file=sys.stderr)
        return 1

    env = build_fixture_env(
        os.environ,
        args.backend,
        args.accesskit_lib,
        disable_a11y=args.disable_a11y,
        native_atspi=args.native_atspi,
    )
    active_pid = [None]
    wpe_ready_since = [None]
    target_app_seen = [False]

    def poll_atspi():
        target_pid = active_pid[0]
        allowed_wpe_pids = read_process_tree_pids(target_pid)
        nodes = []
        seen = set()
        pid_cache = {}
        target_app_present = False
        try:
            apps, = call(a11y_bus, REGISTRY, ROOT, ACCESSIBLE, "GetChildren")
        except GLib.Error:
            apps = []
        for dest, path in apps:
            if dest not in pid_cache:
                pid_cache[dest] = connection_pid(a11y_bus, dest)
            owner_pid = pid_cache[dest]
            if owner_pid is None or owner_pid not in allowed_wpe_pids:
                continue
            if owner_pid == target_pid:
                target_app_present = True
            walk(a11y_bus, dest, owner_pid, path, 0, 12, seen, nodes, pid_cache=pid_cache, allowed_pids=allowed_wpe_pids)
        target_app_seen[0] = target_app_present
        done, flags = evaluate_wpe_atspi_nodes(
            nodes,
            target_pid,
            allowed_wpe_pids,
            disable_a11y=args.disable_a11y,
            target_app_present=target_app_present,
        )
        if args.disable_a11y:
            if target_app_present or any(flags[:3]):
                return True, (nodes, flags, target_app_present)
            if done:
                now = time.monotonic()
                if wpe_ready_since[0] is None:
                    wpe_ready_since[0] = now
                return (now - wpe_ready_since[0]) >= 0.3, (nodes, flags, target_app_present)
            wpe_ready_since[0] = None
        return done, (nodes, flags, target_app_present)

    with tempfile.TemporaryDirectory(prefix="ambi-wpe-atspi-") as tmpdir:
        ok, result, tail = run_fixture_with_log(
            [args.binary, tmpdir],
            env=env,
            poll_fn=poll_atspi,
            timeout=15.0,
            poll_interval=0.15,
            on_spawn=lambda pid: active_pid.__setitem__(0, pid),
        )
        last_nodes, flags, target_app_present = result if result is not None else ([], (False,) * 5, target_app_seen[0])
        (
            found_accesskit_window,
            found_accesskit_btn,
            found_accesskit_status,
            found_web_heading,
            found_web_button,
        ) = flags

        print(
            f"backend={args.backend} target_pid={active_pid[0]} disable_a11y={args.disable_a11y} "
            f"target_app_present={target_app_present} total_atspi_nodes={len(last_nodes)}"
        )
        print(
            f"found_accesskit_window={found_accesskit_window} found_accesskit_btn={found_accesskit_btn} "
            f"found_accesskit_status={found_accesskit_status} found_web_heading={found_web_heading} "
            f"found_web_button={found_web_button}"
        )
        for depth, dest, owner_pid, role, name in last_nodes:
            if name:
                print(f"{'  ' * depth}[{role}] {name!r} ({dest}, pid={owner_pid})")
        passed = ok and (
            (not target_app_present and not any(flags[:3]) and all(flags[3:]))
            if args.disable_a11y
            else all(flags)
        )
        if not passed:
            if tail:
                print(f"fixture log tail:\n{tail}", file=sys.stderr)
            return 1
        return 0


if __name__ == "__main__":
    sys.exit(main())
