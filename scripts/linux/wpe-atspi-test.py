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
import os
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


def walk(bus, dest, path, depth, max_depth, seen, out):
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
    out.append((depth, dest, role, name))
    try:
        children, = call(bus, dest, path, ACCESSIBLE, "GetChildren")
    except GLib.Error:
        return
    for child_dest, child_path in children[:64]:
        if child_dest and child_path:
            walk(bus, child_dest, child_path, depth + 1, max_depth, seen, out)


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


def run_fixture_with_log(cmd, env, poll_fn, timeout=15.0, poll_interval=0.15, log_tail_bytes=65536):
    # Redirect stdout+stderr to an unlinked temporary file instead of PIPE so
    # chatty fixtures (>64 KiB) never deadlock while the parent polls AT-SPI.
    with tempfile.TemporaryFile(mode="w+b") as logf:
        proc = subprocess.Popen(
            cmd,
            env=env,
            stdout=logf,
            stderr=subprocess.STDOUT,
        )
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
    ap.add_argument("binary")
    ap.add_argument("accesskit_lib")
    args = ap.parse_args()

    _session, a11y_bus, _a11y_addr, _listener = start_atspi_bus()

    env = os.environ.copy()
    env["AMBI_WINDOW_BACKEND"] = args.backend
    env["AMBI_ACCESSKIT_LIB"] = args.accesskit_lib
    # Let AccessKit and WPE discover the accessibility bus via org.a11y.Bus.
    env.pop("AT_SPI_BUS_ADDRESS", None)
    env.pop("AMBI_ACCESSKIT", None)
    env.pop("AMBI_AGENT", None)

    def poll_atspi():
        nodes = []
        seen = set()
        try:
            apps, = call(a11y_bus, REGISTRY, ROOT, ACCESSIBLE, "GetChildren")
        except GLib.Error:
            apps = []
        for dest, path in apps:
            walk(a11y_bus, dest, path, 0, 12, seen, nodes)
        flags = (
            any("WebView Stage 3 Linux test" in name for _, _, _, name in nodes),
            any("Ambi Host Button" in name for _, _, _, name in nodes),
            any("loaded:1 err:0" in name for _, _, _, name in nodes),
            any("Ambi WPE Accessibility Heading" in name for _, _, _, name in nodes),
            any("Ambi Web DOM Button" in name for _, _, _, name in nodes),
        )
        return all(flags), (nodes, flags)

    with tempfile.TemporaryDirectory(prefix="ambi-wpe-atspi-") as tmpdir:
        ok, result, tail = run_fixture_with_log(
            [args.binary, tmpdir],
            env=env,
            poll_fn=poll_atspi,
            timeout=15.0,
            poll_interval=0.15,
        )
        last_nodes, flags = result if result is not None else ([], (False,) * 5)
        (
            found_accesskit_window,
            found_accesskit_btn,
            found_accesskit_status,
            found_web_heading,
            found_web_button,
        ) = flags

        print(f"backend={args.backend} total_atspi_nodes={len(last_nodes)}")
        print(
            f"found_accesskit_window={found_accesskit_window} found_accesskit_btn={found_accesskit_btn} "
            f"found_accesskit_status={found_accesskit_status} found_web_heading={found_web_heading} "
            f"found_web_button={found_web_button}"
        )
        for depth, dest, role, name in last_nodes:
            if name:
                print(f"{'  ' * depth}[{role}] {name!r} ({dest})")
        if not ok:
            if tail:
                print(f"fixture log tail:\n{tail}", file=sys.stderr)
            return 1
        return 0


if __name__ == "__main__":
    sys.exit(main())
