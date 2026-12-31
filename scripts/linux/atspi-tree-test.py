"""Exercise the real X11 or Wayland Gallery through a separate AT-SPI client."""

import argparse
from contextlib import contextmanager
import ctypes
import json
import os
import re
import select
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
TIMEOUT = 15
STARTUP_TIMEOUT = 30


def until(description, check):
    deadline = time.monotonic() + TIMEOUT
    context = GLib.MainContext.default()
    while time.monotonic() < deadline:
        while context.pending() and time.monotonic() < deadline:
            context.iteration(False)
        if result := check():
            return result
        time.sleep(0.025)
    raise AssertionError(f"timed out waiting for {description}")


def call(bus, destination, path, interface, method, args=None):
    return bus.call_sync(
        destination, path, interface, method, args, None, Gio.DBusCallFlags.NONE, 2000, None,
    ).unpack()


def _is_remote_dbus_error(err, names):
    return Gio.DBusError.get_remote_error(err) in names


def _check_withdrawn(registry, pid, old_branch):
    if not registry.is_enabled():
        return registry.app(pid) is None and registry.absent(old_branch, allow_disconnected=True)
    current = registry.app(pid)
    if current is None:
        return False
    children = registry.app_children(*current, allow_disconnected=True)
    if children != []:
        return False
    try:
        return registry.absent(old_branch)
    except GLib.Error as err:
        # Handle disconnect TOCTOU between is_enabled() and absent(): retry via
        # until() so the next iteration re-checks registry.is_enabled().
        if _is_remote_dbus_error(err, (DBUS + ".Error.ServiceUnknown", DBUS + ".Error.NameHasNoOwner")):
            return False
        raise


class Registry:
    def __init__(self, enabled):
        session = Gio.bus_get_sync(Gio.BusType.SESSION, None)
        status = GLib.Variant("(ssv)", ("org.a11y.Status", "IsEnabled", GLib.Variant("b", enabled)))
        call(session, BUS, "/org/a11y/bus", DBUS + ".Properties", "Set", status)
        address, = call(session, BUS, "/org/a11y/bus", BUS, "GetAddress")
        self.session = session
        self.bus = Gio.DBusConnection.new_for_address_sync(
            address, Gio.DBusConnectionFlags.AUTHENTICATION_CLIENT |
            Gio.DBusConnectionFlags.MESSAGE_BUS_CONNECTION, None, None,
        )
        until("AT-SPI registry service", self.ready)
        assert self.is_enabled() == enabled, f"could not set IsEnabled={enabled}"
        os.environ["AT_SPI_BUS_ADDRESS"] = address

    def is_enabled(self):
        enabled, = call(self.session, BUS, "/org/a11y/bus", DBUS + ".Properties", "Get",
                        GLib.Variant("(ss)", ("org.a11y.Status", "IsEnabled")))
        return enabled

    def events(self):
        events, = call(self.bus, REGISTRY, REGISTRY_PATH, REGISTRY, "GetRegisteredEvents")
        return events

    def ready(self):
        try:
            self.events()
        except GLib.Error as err:
            if not _is_remote_dbus_error(err, (DBUS + ".Error.ServiceUnknown",)):
                raise
            return False
        return True

    def children(self, destination, path):
        children, = call(self.bus, destination, path, ACCESSIBLE, "GetChildren")
        return children

    def app_children(self, destination, path, allow_disconnected=False):
        # AccessKit embeds the application root before registering
        # org.a11y.atspi.Accessible on that path; retry only those startup
        # not-ready errors (and disconnect errors when allowed) so other D-Bus
        # failures still surface immediately.
        allowed = (
            DBUS + ".Error.UnknownInterface",
            DBUS + ".Error.UnknownObject",
        )
        if allow_disconnected:
            allowed += (
                DBUS + ".Error.ServiceUnknown",
                DBUS + ".Error.NameHasNoOwner",
            )
        try:
            return self.children(destination, path)
        except GLib.Error as err:
            if _is_remote_dbus_error(err, allowed):
                return None
            raise

    def app(self, pid):
        for name, path in self.children(REGISTRY, ROOT):
            try:
                process, = call(self.bus, DBUS, "/org/freedesktop/DBus", DBUS, "GetConnectionUnixProcessID",
                                GLib.Variant("(s)", (name,)))
            except GLib.Error as err:
                if _is_remote_dbus_error(err, (DBUS + ".Error.NameHasNoOwner",)):
                    continue
                raise
            if process == pid:
                assert path == ROOT, (name, path)
                return name, path
        return None

    def absent(self, reference, allow_disconnected=False):
        name, path = reference
        allowed = (DBUS + ".Error.UnknownObject",)
        if allow_disconnected:
            allowed += (
                DBUS + ".Error.ServiceUnknown",
                DBUS + ".Error.NameHasNoOwner",
            )
        try:
            call(self.bus, name, path, DBUS + ".Introspectable", "Introspect")
        except GLib.Error as err:
            if not _is_remote_dbus_error(err, allowed):
                raise
            return True
        return False


class Agent:
    def __init__(self, process):
        self.process = process
        self.sequence = 0
        self.output = bytearray()

    def request(self, method, timeout=TIMEOUT, **params):
        self.sequence += 1
        request = {"id": self.sequence, "method": method, "params": params}
        self.process.stdin.write(json.dumps(request).encode() + b"\n")
        self.process.stdin.flush()
        deadline = time.monotonic() + timeout
        while b"\n" not in self.output:
            ready, _, _ = select.select([self.process.stdout], [], [], max(0, deadline - time.monotonic()))
            assert ready, f"Agent {method} reply timed out after {timeout}s (exit={self.process.poll()})"
            data = os.read(self.process.stdout.fileno(), 65536)
            assert data, f"Agent closed stdout during {method} (exit={self.process.poll()})"
            self.output.extend(data)
        line, self.output = self.output.split(b"\n", 1)
        response = json.loads(line)
        assert response["id"] == self.sequence and "error" not in response, response
        return response["result"]

    def observe(self):
        self.request("wait", idle=True, timeout_ms=5000)
        snapshot = self.request("observe")
        assert snapshot["tree"] and snapshot["frame"] > 0, snapshot
        return snapshot


class ProxyAgent:
    """Forward Agent RPCs from an isolated AT-SPI client subprocess to the parent."""

    def request(self, method, **params):
        sys.stdout.write(json.dumps({"method": method, "params": params}) + "\n")
        sys.stdout.flush()
        line = sys.stdin.readline()
        assert line, f"parent closed Agent proxy during {method}"
        response = json.loads(line)
        assert "error" not in response, response
        return response["result"]

    def observe(self):
        self.request("wait", idle=True, timeout_ms=5000)
        snapshot = self.request("observe")
        assert snapshot["tree"] and snapshot["frame"] > 0, snapshot
        return snapshot


STRIPPED_ENV_KEYS = ("AMBI_A11Y", "AMBI_ACCESSKIT", "AMBI_ATSPI_NATIVE", "AT_SPI_BUS_ADDRESS")


def build_gallery_env(base_env, library, backend="x11", disable_accesskit=False, disable_a11y=False, native_atspi=False):
    env = dict(base_env)
    for key in STRIPPED_ENV_KEYS:
        env.pop(key, None)
    env.update(
        AMBI_AGENT="stdio",
        AMBI_WINDOW_BACKEND=backend,
        AMBI_ACCESSKIT_LIB=library,
    )
    if disable_a11y:
        env["AMBI_A11Y"] = "0"
    elif disable_accesskit:
        env["AMBI_ACCESSKIT"] = "0"
    if native_atspi:
        env["AMBI_ATSPI_NATIVE"] = "1"
    return env


@contextmanager
def gallery(binary, title, library, backend="x11", disable_accesskit=False, disable_a11y=False, native_atspi=False):
    # Let the application discover the bus itself through org.a11y.Bus.
    env = build_gallery_env(
        os.environ,
        library,
        backend=backend,
        disable_accesskit=disable_accesskit,
        disable_a11y=disable_a11y,
        native_atspi=native_atspi,
    )
    with tempfile.TemporaryFile() as stderr, subprocess.Popen(
        [binary, "-accessibility-title", title], env=env,
        stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=stderr,
    ) as process:
        try:
            agent = Agent(process)
            hello = agent.request("hello", timeout=STARTUP_TIMEOUT, client="AT-SPI tree test", capabilities=["mutate"])
            assert [window["title"] for window in hello["windows"]] == [title], hello
            yield process.pid, agent
            assert process.poll() is None, f"Gallery exited unexpectedly with status {process.returncode}"
        finally:
            if process.poll() is None:
                process.terminate()
                try:
                    process.wait(timeout=3)
                except subprocess.TimeoutExpired:
                    process.kill()
                    process.wait()
            stderr.seek(0)
            output = stderr.read().decode(errors="replace")
            if output:
                print(output, end="")
            assert "ambi: ui: gpu surface:" not in output, "Gallery could not initialize its Vulkan surface"


def agent_nodes(node):
    yield node
    for child in node.get("children", []):
        yield from agent_nodes(child)


def atspi_nodes(node):
    yield node
    for index in range(node.get_child_count()):
        child = node.get_child_at_index(index)
        assert child is not None, f"missing child {index} of {node.get_name()!r}"
        yield from atspi_nodes(child)


def atspi_window(pid, title):
    desktop = Atspi.get_desktop(0)
    assert desktop is not None, "AT-SPI desktop root is missing"
    for index in range(desktop.get_child_count()):
        app = desktop.get_child_at_index(index)
        if app is not None and app.get_process_id() == pid:
            windows = [app.get_child_at_index(i) for i in range(app.get_child_count())]
            matches = [w for w in windows if w is not None and w.get_name() == title]
            assert len(matches) <= 1, f"duplicate AT-SPI windows: {title}"
            if matches:
                return matches[0]
    return None


def x_window(title):
    output = subprocess.check_output(["xwininfo", "-name", title], text=True, timeout=5)
    assert "Map State: IsViewable" in output, output
    return output


@contextmanager
def x_display():
    x11 = ctypes.CDLL("libX11.so.6")
    display_ptr = ctypes.c_void_p
    x11.XOpenDisplay.argtypes = (ctypes.c_char_p,)
    x11.XOpenDisplay.restype = display_ptr
    x11.XSync.argtypes = (display_ptr, ctypes.c_int)
    x11.XCloseDisplay.argtypes = (display_ptr,)
    display = x11.XOpenDisplay(None)
    assert display, "cannot open private X11 display"
    try:
        yield x11, display
        x11.XSync(display, 0)
    finally:
        x11.XCloseDisplay(display)


def position_and_focus(title):
    window_id = int(re.search(r"Window id: (0x[\da-f]+)", x_window(title))[1], 16)
    with x_display() as (x11, display):
        x11.XMoveWindow.argtypes = (ctypes.c_void_p, ctypes.c_ulong, ctypes.c_int, ctypes.c_int)
        x11.XSetInputFocus.argtypes = (ctypes.c_void_p, ctypes.c_ulong, ctypes.c_int, ctypes.c_ulong)
        x11.XMoveWindow(display, window_id, 37, 61)
        x11.XSetInputFocus(display, window_id, 2, 0)  # RevertToParent, CurrentTime.
    output = x_window(title)
    origin = tuple(int(re.search(rf"Absolute upper-left {axis}:\s+(-?\d+)", output)[1]) for axis in ("X", "Y"))
    assert origin == (37, 61), origin
    return origin


def press_key(keysym):
    with x_display() as (x11, display):
        x11.XKeysymToKeycode.argtypes = (ctypes.c_void_p, ctypes.c_ulong)
        x11.XKeysymToKeycode.restype = ctypes.c_ubyte
        keycode = x11.XKeysymToKeycode(display, keysym)
        assert keycode, f"no X11 keycode for keysym {keysym:#x}"
        xtest = ctypes.CDLL("libXtst.so.6")
        xtest.XTestFakeKeyEvent.argtypes = (ctypes.c_void_p, ctypes.c_uint, ctypes.c_int, ctypes.c_ulong)
        assert xtest.XTestFakeKeyEvent(display, keycode, 1, 0)
        assert xtest.XTestFakeKeyEvent(display, keycode, 0, 0)


@contextmanager
def listen_in_process(event_types):
    events = []

    def on_event(event):
        events.append((event.type, event.source.get_role(), event.source.get_name(), event.detail1))

    listener = Atspi.EventListener.new(on_event)
    registered = []
    try:
        for event_type in event_types:
            assert listener.register(event_type), f"could not register {event_type}"
            registered.append(event_type)
        yield events
    finally:
        for event_type in reversed(registered):
            assert listener.deregister(event_type), f"could not deregister {event_type}"


@contextmanager
def listen(registry, event_types):
    # Run the libatspi listener in a short-lived subprocess so closing it
    # both calls deregister() and disconnects its D-Bus client (matching real
    # AT exit; at-spi2-core 2.62 only clears GetRegisteredEvents on disconnect).
    with subprocess.Popen(
        [sys.executable, "-EuB", os.path.abspath(__file__), "--hold-listener", *event_types],
        stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True,
    ) as process:
        try:
            ready = process.stdout.readline().strip()
            assert ready == "READY", f"listener subprocess failed to start: {ready!r}"
            until("first AT-SPI listener", registry.events)
            yield
        finally:
            try:
                process.stdin.close()
            except OSError:
                pass
            if process.wait(timeout=TIMEOUT) != 0:
                raise AssertionError(f"listener subprocess exited with status {process.returncode}")
            until("zero AT-SPI listeners", lambda: not registry.events())


def run_hold_listener(event_types):
    assert Atspi.init() == 0, "libatspi initialization failed"
    Atspi.set_timeout(2000, 2000)
    with listen_in_process(event_types):
        sys.stdout.write("READY\n")
        sys.stdout.flush()
        sys.stdin.read()


# Compare protocol role enums rather than get_role_name() strings, which
# changed across libatspi versions (e.g. "push button" in 2.52 -> "button" in 2.62).
# The application wrapper is checked by PID. The window wrapper takes its
# name from the platform window title, separate from Agent's unnamed window root.
# TextRun nodes contribute to Text; they do not appear as children in the external tree.
ROLE_ALIASES = {
    "window": Atspi.Role.FRAME,
    "scrollarea": Atspi.Role.PANEL,
    "button": Atspi.Role.PUSH_BUTTON,
    "statictext": Atspi.Role.LABEL,
    "checkbox": Atspi.Role.CHECK_BOX,
    "slider": Atspi.Role.SLIDER,
    "textfield": Atspi.Role.ENTRY,
    "list": Atspi.Role.LIST_BOX,
    "row": Atspi.Role.LIST_ITEM,
    "tree": Atspi.Role.TREE,
    "treeitem": Atspi.Role.TREE_ITEM,
}

EVENT_TYPES = (
    "object:children-changed",
    "object:property-change:accessible-name",
    "object:selection-changed",
    "object:state-changed:focused",
    "object:text-changed",
)


def state(node, key):
    return node.get_state_set().contains(key)


def actions(node):
    if node.get_action_iface() is None:
        return []
    return [Atspi.Action.get_action_name(node, i) for i in range(Atspi.Action.get_n_actions(node))]


def expected_children(model):
    # Unnamed groups map to AccessKit GenericContainer, which accesskit_consumer
    # filters out and promotes its children (e.g. CSD title bar groups).
    children = []
    for child in model.get("children", []):
        if child["role"] == "group" and not child.get("label"):
            children.extend(expected_children(child))
        else:
            children.append(child)
    return children


def verify_bounds(model, node, origin, backend, parent_window):
    window = Atspi.Component.get_extents(node, Atspi.CoordType.WINDOW)
    screen = Atspi.Component.get_extents(node, Atspi.CoordType.SCREEN)
    # Agent bounds are logical pixels. At scale 1 (and at any Wayland output
    # scale, since Wayland publishes scale=1 logical coordinates), AT-SPI
    # endpoints are rounded to integers, which can move either endpoint by 1 px.
    bounds = (window.x, window.y, window.width, window.height)
    assert all(abs(a - b) <= 1 for a, b in zip(bounds, model["bounds"], strict=True)), (bounds, model)
    if backend == "x11":
        assert (screen.x, screen.y, screen.width, screen.height) == (
            window.x + origin[0], window.y + origin[1], window.width, window.height,
        ), (bounds, screen.x, screen.y, screen.width, screen.height)
    else:
        # Native Wayland never calls SetWindowBounds (ADR-039 §6.4 / D1666):
        # WINDOW and PARENT coordinates are exact logical window coordinates and
        # SCREEN degrades explicitly to window-relative coordinates (origin 0,0).
        parent = Atspi.Component.get_extents(node, Atspi.CoordType.PARENT)
        px, py = (0, 0) if parent_window is None else (parent_window.x, parent_window.y)
        expected_parent = (window.x - px, window.y - py, window.width, window.height)
        actual_parent = (parent.x, parent.y, parent.width, parent.height)
        assert all(abs(a - b) <= 1 for a, b in zip(actual_parent, expected_parent, strict=True)), (
            actual_parent, expected_parent, bounds, model,
        )
        assert (screen.x, screen.y, screen.width, screen.height) == bounds, (
            bounds, screen.x, screen.y, screen.width, screen.height,
        )
    return window


def projected_focus_id(model):
    """Return the active-descendant ID projected by AccessKit for a focused collection."""
    if not model.get("focused") or model.get("role") not in ("list", "tree"):
        return None
    selected = [
        c.get("id")
        for c in expected_children(model)
        if c.get("selected") and c.get("id")
    ]
    return selected[0] if len(selected) == 1 else None


def verify_node(model, node, title, origin, backend, parent_window, projected_focus=None):
    role = model["role"]
    name = title if role == "window" else model.get("label", "")
    external_role = Atspi.Role.PASSWORD_TEXT if model.get("secure") else ROLE_ALIASES[role]
    assert (node.get_role(), node.get_name()) == (external_role, name), (
        node.get_role(), node.get_role_name(), node.get_name(), external_role, name, model.get("id"),
    )
    assert node.get_description() == model.get("description", ""), name
    window_extents = verify_bounds(model, node, origin, backend, parent_window)
    states = {
        Atspi.StateType.CHECKED: "checked",
        Atspi.StateType.REQUIRED: "required",
        Atspi.StateType.READ_ONLY: "read_only",
        Atspi.StateType.SELECTED: "selected",
        Atspi.StateType.MULTISELECTABLE: "multiselectable",
    }
    for key, field in states.items():
        assert state(node, key) == model.get(field, False), (name, field, model)
    if role != "window":
        if projected_focus is not None:
            want_focused = model.get("id") == projected_focus
        elif projected_focus_id(model) is not None:
            want_focused = False
        else:
            want_focused = model.get("focused", False)
        assert state(node, Atspi.StateType.FOCUSED) == want_focused, (name, want_focused, model)
    assert state(node, Atspi.StateType.ENABLED) == (
        not model.get("disabled", False) and not model.get("read_only", False)
    ), name
    # The locked AT-SPI Action exposes Click; focus, numeric values and
    # editing use their own interfaces. D1653 records the tree-item gap.
    click = any(op in model.get("actions", []) for op in ("activate", "toggle", "select"))
    assert actions(node) == (["click"] if click else []), (name, actions(node), model)
    if role == "treeitem":
        assert not state(node, Atspi.StateType.EXPANDABLE), name
        assert not state(node, Atspi.StateType.EXPANDED), name
    elif role == "slider":
        assert node.get_value_iface() is not None, name
        assert Atspi.Value.get_current_value(node) == float(model["value"]), name
        assert Atspi.Value.get_minimum_value(node) == model["min"], name
        assert Atspi.Value.get_maximum_value(node) == model["max"], name
    elif role == "textfield":
        assert node.get_text_iface() is not None, name
        if model.get("secure"):
            assert "value" not in model, "Agent exposed the password value"
            value = "••"  # Two graphemes, each with more than one scalar.
        else:
            value = model["value"]
        actual = Atspi.Text.get_text(node, 0, -1)
        assert actual == value, (name, actual, value)
    if "index" in model:
        attrs = node.get_attributes() or {}
        assert attrs.get("posinset") == str(model["index"] + 1), (name, attrs, model)
    return window_extents


def verify_tree(model, node, title, origin, backend="x11", parent_window=None, projected_focus=None):
    window_extents = verify_node(model, node, title, origin, backend, parent_window, projected_focus)
    child_projected = projected_focus_id(model)
    children = expected_children(model)
    assert node.get_child_count() == len(children), (
        model.get("id"), node.get_name(), node.get_child_count(), len(children),
    )
    for i, child in enumerate(children):
        external = node.get_child_at_index(i)
        assert external is not None, (model.get("id"), i)
        verify_tree(child, external, title, origin, backend, window_extents, child_projected)


def by_name(window, name, role=None):
    matches = [
        n for n in atspi_nodes(window)
        if n.get_name() == name and (role is None or n.get_role() == role)
    ]
    assert len(matches) <= 1, f"duplicate AT-SPI name {name!r} (role={role})"
    return matches[0] if matches else None


def by_id(snapshot, suffix):
    target = "accessibility" if suffix == "" else "accessibility/" + suffix
    matches = [n for n in agent_nodes(snapshot["tree"]) if n.get("id") == target]
    assert len(matches) == 1, (suffix, matches)
    return matches[0]


def csd_title_bar(snapshot):
    matches = [n for n in agent_nodes(snapshot["tree"]) if n.get("id") == "window-controls/title-bar"]
    assert len(matches) <= 1, matches
    return matches[0] if matches else None


def expect_event(events, kind, name, detail=None, role=None):
    try:
        until(f"{kind} from {name!r}", lambda: any(
            event == kind and source == name
            and (detail is None or data == detail)
            and (role is None or source_role == role)
            for event, source_role, source, data in events
        ))
    except AssertionError as err:
        raise AssertionError(f"{err}; received {events}") from err


def after_action(agent, before):
    def changed():
        snapshot = agent.observe()
        return snapshot if snapshot["rev"] > before["rev"] else None

    return until(f"Agent revision after {before['rev']}", changed)


def agent_click(agent, count):
    before = agent.observe()
    agent.request("act", rev=before["rev"], target=by_id(before, "activate")["id"], op="activate")
    assert by_id(after_action(agent, before), "activations")["label"] == f"Activations: {count}"


def exercise_tree(pid, agent, window, title, origin, events, backend):
    snapshot = agent.observe()
    assert not snapshot["tree"].get("label"), "Agent window root acquired a platform title"
    has_csd = csd_title_bar(snapshot) is not None
    for marker in (" – renamed", " – 再次命名"):
        new_title = title + marker
        events.clear()
        agent.request("invoke", action="gallery.rename-window", arg=new_title)
        window = until(f"window renamed to {new_title}", lambda: atspi_window(pid, new_title))
        expect_event(events, "object:property-change:accessible-name", new_title, role=Atspi.Role.FRAME)
        if backend == "x11":
            x_window(new_title)
        if has_csd:
            expect_event(events, "object:property-change:accessible-name", new_title, role=Atspi.Role.LABEL)
            after = after_action(agent, snapshot)
            assert not after["tree"].get("label"), "Agent window root acquired a platform title"
            bar = csd_title_bar(after)
            assert bar is not None and [c.get("label") for c in bar.get("children", [])] == [new_title], bar
            assert by_id(after, "") == by_id(snapshot, ""), "CSD rename changed the content subtree"
            snapshot = after
            verify_tree(snapshot["tree"], window, new_title, origin, backend)
        else:
            after = agent.observe()
            assert after["rev"] == snapshot["rev"] and after["tree"] == snapshot["tree"], "rename changed the Agent tree"
    title = new_title

    events.clear()
    button = by_name(window, "Activate sample")
    assert Atspi.Action.do_action(button, 0), "external button action failed"
    snapshot = after_action(agent, snapshot)
    label = by_id(snapshot, "activations")["label"]
    assert label == "Activations: 1", label
    expect_event(events, "object:property-change:accessible-name", label)
    verify_tree(snapshot["tree"], window, title, origin, backend)

    events.clear()
    fruit = by_name(window, "Fruit")
    assert fruit.get_selection_iface() is not None and Atspi.Selection.select_child(fruit, 1)
    snapshot = after_action(agent, snapshot)
    assert by_id(snapshot, "fruit/Pear")["selected"]
    expect_event(events, "object:selection-changed", "Fruit")
    verify_tree(snapshot["tree"], window, title, origin, backend)

    project = by_name(window, "Project")
    events.clear()
    assert Atspi.Component.grab_focus(project), "cannot focus Project through AT-SPI"
    snapshot = after_action(agent, snapshot)
    assert snapshot["focus"] == by_id(snapshot, "project")["id"]
    # AccessKit projects tree focus to its active descendant ("Branch").
    expect_event(events, "object:state-changed:focused", "Branch", 1)

    for keysym, op, expanded, event in (
        (0xFF53, "expand", True, "object:children-changed:add"),  # Right
        (0xFF51, "collapse", False, "object:children-changed:remove"),  # Left
    ):
        events.clear()
        if backend == "x11":
            press_key(keysym)
        else:
            # Weston headless does not advertise zwp_virtual_keyboard_v1; drive
            # the tree item through Agent and verify the external AT-SPI tree
            # and children-changed events (real Wayland keyboard expansion is
            # covered by the GNOME Wayland Orca walkthrough).
            agent.request("act", rev=snapshot["rev"], target=by_id(snapshot, "project/Branch")["id"], op=op)
        snapshot = after_action(agent, snapshot)
        assert by_id(snapshot, "project/Branch")["expanded"] == expanded
        expect_event(events, event, "Project")
        assert (by_name(window, "Leaf", role=Atspi.Role.TREE_ITEM) is not None) == expanded
        verify_tree(snapshot["tree"], window, title, origin, backend)
        if expanded and backend == "x11":
            # Navigating into the child tree item moves projected AT-SPI focus to Leaf and back.
            events.clear()
            press_key(0xFF53)  # Right -> Leaf
            snapshot = after_action(agent, snapshot)
            expect_event(events, "object:state-changed:focused", "Leaf", 1)
            verify_tree(snapshot["tree"], window, title, origin, backend)
            events.clear()
            press_key(0xFF51)  # Left -> Branch
            snapshot = after_action(agent, snapshot)
            expect_event(events, "object:state-changed:focused", "Branch", 1)
            verify_tree(snapshot["tree"], window, title, origin, backend)

    field = by_name(window, "Text sample")
    events.clear()
    assert Atspi.Component.grab_focus(field), "cannot focus Text sample through AT-SPI"
    snapshot = after_action(agent, snapshot)
    assert snapshot["focus"] == by_id(snapshot, "input")["id"]
    expect_event(events, "object:state-changed:focused", "Text sample", 1)

    events.clear()
    assert Atspi.EditableText.set_text_contents(field, "Changed 🌿"), "external text edit failed"
    snapshot = after_action(agent, snapshot)
    assert by_id(snapshot, "input")["value"] == "Changed 🌿"
    expect_event(events, "object:text-changed:insert", "Text sample")
    verify_tree(snapshot["tree"], window, title, origin, backend)
    return title


def run_client_cycle(args):
    assert Atspi.init() == 0, "libatspi initialization failed"
    Atspi.set_timeout(2000, 2000)
    agent = ProxyAgent()
    origin = (args.origin_x, args.origin_y)
    title = args.title
    with listen_in_process(EVENT_TYPES) as events:
        window = until(f"published window in cycle {args.cycle + 1}", lambda: atspi_window(args.pid, title))
        snapshot = agent.observe()
        verify_tree(snapshot["tree"], window, title, origin, args.backend)
        until(f"focused {args.backend} window", lambda: state(window, Atspi.StateType.ACTIVE))
        if args.cycle == 0:
            title = exercise_tree(args.pid, agent, window, title, origin, events, args.backend)
        else:
            assert by_id(snapshot, "activations")["label"] == "Activations: 2"
            assert by_id(snapshot, "input")["value"] == "Changed 🌿"
    sys.stdout.write(json.dumps({"done": {"title": title}}) + "\n")
    sys.stdout.flush()


def run_external_cycle(registry, agent, pid, title, origin, backend, cycle):
    cmd = [
        sys.executable, "-EuB", os.path.abspath(__file__),
        "--client",
        "--backend", backend,
        "--pid", str(pid),
        "--title", title,
        "--origin-x", str(origin[0]),
        "--origin-y", str(origin[1]),
        "--cycle", str(cycle),
    ]
    with subprocess.Popen(cmd, stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True) as process:
        branch = None
        done = None
        try:
            for line in process.stdout:
                message = json.loads(line)
                if "done" in message:
                    done = message["done"]
                    break
                if branch is None:
                    assert registry.is_enabled(), f"IsEnabled was false during active cycle {cycle + 1}"
                    current = registry.app(pid)
                    if current is not None:
                        children = registry.app_children(*current)
                        if children:
                            (branch,) = children
                result = agent.request(message["method"], **message["params"])
                process.stdin.write(json.dumps({"result": result}) + "\n")
                process.stdin.flush()
            process.stdin.close()
        finally:
            if process.poll() is None:
                try:
                    process.stdin.close()
                except OSError:
                    pass
                try:
                    process.wait(timeout=TIMEOUT)
                except subprocess.TimeoutExpired:
                    process.kill()
                    process.wait()
        assert process.returncode == 0, f"AT-SPI client cycle {cycle + 1} failed with status {process.returncode}"
        assert done is not None, f"AT-SPI client cycle {cycle + 1} ended without completion payload"
        assert branch is not None, f"AT-SPI client cycle {cycle + 1} did not publish a window child"
        return done["title"], branch


def assert_pending(registry, app, description):
    def ready():
        children = registry.app_children(*app)
        if children is None:
            return False
        assert not registry.events() and not children, (
            f"{description}: events={registry.events()!r} children={children!r}"
        )
        return True

    until("Pending application root Accessible interface", ready)


def remains(description, check):
    # Allow registry notifications and at least several GUI frames to run.
    deadline = time.monotonic() + 0.3
    while time.monotonic() < deadline:
        assert check(), description
        time.sleep(0.025)


def external_tree(registry, binary, title, library, backend, native_atspi=False):
    with gallery(binary, title, library, backend, native_atspi=native_atspi) as (pid, agent):
        origin = position_and_focus(title) if backend == "x11" else (0, 0)
        app = until("Pending application root", lambda: registry.app(pid))
        assert_pending(registry, app, "window published before any AT-SPI listener registered")
        remains("window published before any AT-SPI listener registered",
                lambda: not registry.events() and not registry.children(*app))

        for cycle in range(2):
            title, (name, path) = run_external_cycle(registry, agent, pid, title, origin, backend, cycle)
            until("zero AT-SPI listeners", lambda: not registry.events())
            old_branch = name, path.rsplit("/", 1)[0]

            # at-spi2-core 2.52 keeps IsEnabled=true so the app stays Pending
            # with zero children; at-spi2-core 2.61+ flips IsEnabled=false on
            # zero listeners so AccessKit detaches the entire bus connection.
            def withdrawn():
                return _check_withdrawn(registry, pid, old_branch)

            until("window removed and old adapter branch unregistered", withdrawn)
            detached = not registry.is_enabled()
            agent_click(agent, 2 + cycle)
            if detached:
                remains("application reappeared or old branch returned while IsEnabled=false",
                        lambda: not registry.is_enabled() and registry.app(pid) is None
                        and registry.absent(old_branch, allow_disconnected=True))
            else:
                current = registry.app(pid)
                assert current is not None, "Pending application root disappeared while IsEnabled=true"
                remains("window republished or old branch returned without listeners",
                        lambda: registry.is_enabled() and not registry.children(*current)
                        and registry.absent(old_branch))


def available_without_tree(registry, binary, title, library, backend, scenario, native_atspi=False):
    def check_unpublished(disable_accesskit=False, disable_a11y=False):
        with gallery(
            binary,
            title,
            library,
            backend,
            disable_accesskit=disable_accesskit,
            disable_a11y=disable_a11y,
            native_atspi=native_atspi,
        ) as (pid, agent):
            if backend == "x11":
                position_and_focus(title)
            agent_click(agent, 1)
            remains("found a published application in the fallback scenario",
                    lambda: registry.app(pid) is None)

    if scenario == "disabled-bus":
        # at-spi2-core 2.52 keeps IsEnabled=false even while listeners exist;
        # at-spi2-core 2.61+ automatically enables IsEnabled whenever a listener
        # connects, so test IsEnabled=false without listeners there.
        with listen(registry, EVENT_TYPES):
            bus_tracks_listeners = registry.is_enabled()
            if not bus_tracks_listeners:
                check_unpublished()
        if bus_tracks_listeners:
            until("IsEnabled returned to false after probe listener exited", lambda: not registry.is_enabled())
            check_unpublished()
        assert not registry.is_enabled(), "IsEnabled turned true during disabled-bus check"
        return

    # A real listener is present. Missing AccessKit, AMBI_A11Y=0, and compat
    # AMBI_ACCESSKIT=0 must each independently prevent publication without
    # breaking the UI.
    with listen(registry, EVENT_TYPES):
        assert registry.is_enabled(), f"IsEnabled was false during {scenario}"
        check_unpublished(
            disable_accesskit=(scenario == "disabled-env"),
            disable_a11y=(scenario == "disabled-a11y"),
        )


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--backend", choices=("x11", "wayland"), default="x11")
    parser.add_argument("--native-atspi", action="store_true", help="set AMBI_ATSPI_NATIVE=1 explicitly")
    parser.add_argument("--hold-listener", nargs="+", metavar="EVENT")
    parser.add_argument("--client", action="store_true")
    parser.add_argument("--pid", type=int)
    parser.add_argument("--title")
    parser.add_argument("--origin-x", type=int, default=0)
    parser.add_argument("--origin-y", type=int, default=0)
    parser.add_argument("--cycle", type=int, default=0)
    parser.add_argument("scenario", nargs="?", choices=("external-tree", "missing-library", "disabled-bus", "disabled-env", "disabled-a11y"))
    parser.add_argument("gallery", nargs="?")
    parser.add_argument("library", nargs="?")
    args = parser.parse_args()
    if args.hold_listener:
        run_hold_listener(args.hold_listener)
        return
    if args.client:
        run_client_cycle(args)
        return
    if not (args.scenario and args.gallery and args.library):
        parser.error("scenario, gallery, and library are required")
    if args.native_atspi and args.scenario == "missing-library":
        parser.error("--native-atspi cannot be combined with missing-library before Stage 2B")
    enabled = args.scenario != "disabled-bus"
    registry = Registry(enabled)
    assert not registry.events(), "private registry already has listeners"
    title = f"ambi AT-SPI {args.backend} {args.scenario} {os.getpid()}"
    if args.scenario == "external-tree":
        external_tree(registry, args.gallery, title, args.library, args.backend, native_atspi=args.native_atspi)
    else:
        available_without_tree(registry, args.gallery, title, args.library, args.backend, args.scenario, native_atspi=args.native_atspi)
    if args.scenario == "disabled-bus":
        assert not registry.is_enabled(), "IsEnabled changed during disabled-bus"
    print(f"PASS AT-SPI {args.backend} {args.scenario}")


if __name__ == "__main__":
    main()
