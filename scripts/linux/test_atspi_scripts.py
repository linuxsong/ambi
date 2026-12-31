#!/usr/bin/env python3
"""Pure-Python unit tests for wpe-atspi-test.py and atspi-tree-test.py."""

import contextlib
import importlib.util
import io
import pathlib
import subprocess
import sys
import tempfile
import types
import unittest
from unittest import mock

HERE = pathlib.Path(__file__).resolve().parent


def _install_gi_stubs():
    class FakeGLibError(Exception):
        def __init__(self, remote_error, message=""):
            super().__init__(message or remote_error)
            self.remote_error = remote_error

    class FakeVariant:
        def __init__(self, sig, value):
            self.sig = sig
            self.value = value

    class FakeDBusError:
        @staticmethod
        def get_remote_error(err):
            return getattr(err, "remote_error", None)

    class FakeGio:
        DBusError = FakeDBusError
        DBusCallFlags = types.SimpleNamespace(NONE=0)
        DBusConnectionFlags = types.SimpleNamespace(
            AUTHENTICATION_CLIENT=1, MESSAGE_BUS_CONNECTION=2
        )
        BusType = types.SimpleNamespace(SESSION=1)

    class FakeGLib:
        Error = FakeGLibError
        Variant = FakeVariant

    class FakeRoleMeta(type):
        def __getattr__(cls, name):
            return name

    class FakeRole(metaclass=FakeRoleMeta):
        pass

    class FakeAtspi:
        Role = FakeRole

        @staticmethod
        def init():
            return 0

    repo = types.ModuleType("gi.repository")
    repo.Atspi = FakeAtspi
    repo.Gio = FakeGio
    repo.GLib = FakeGLib

    gi = types.ModuleType("gi")
    gi.require_version = lambda _name, _ver: None
    gi.repository = repo

    sys.modules["gi"] = gi
    sys.modules["gi.repository"] = repo
    return FakeGLibError


def _load_module(name, filename):
    spec = importlib.util.spec_from_file_location(name, HERE / filename)
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


class FakeDBusResult:
    def __init__(self, value):
        self._value = value

    def unpack(self):
        return self._value


class FakeBus:
    def __init__(self, handler):
        self._handler = handler

    def call_sync(self, destination, path, interface, method, args, *_rest):
        return FakeDBusResult(self._handler(destination, path, interface, method, args))


class TestAtspiScripts(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.FakeGLibError = _install_gi_stubs()
        cls.wpe = _load_module("wpe_atspi_test", "wpe-atspi-test.py")
        cls.tree = _load_module("atspi_tree_test", "atspi-tree-test.py")
        cls.bench = _load_module("atspi_bench", "atspi-bench.py")
        cls.orca = _load_module("orca_accept", "orca-accept.py")

    def test_wpe_large_output_premature_exit_and_timeout_terminate(self):
        # 1. Fast chatty exit (>256 KiB + invalid UTF-8) raises RuntimeError without deadlock.
        exit_code = (
            "import sys;"
            "sys.stdout.buffer.write(b'X' * 262144 + b'\\xff\\xfe');"
            "sys.stderr.buffer.write(b'Y' * 65536 + b'DONE_ERR\\n');"
            "sys.stdout.buffer.flush(); sys.stderr.buffer.flush();"
        )
        with self.assertRaises(RuntimeError) as ctx:
            self.wpe.run_fixture_with_log(
                [sys.executable, "-c", exit_code],
                env=None,
                poll_fn=lambda: (False, None),
                timeout=5.0,
                poll_interval=0.05,
                log_tail_bytes=65536,
            )
        msg = str(ctx.exception)
        self.assertIn("[truncated ", msg)
        self.assertIn("DONE_ERR", msg)

        # 2. Long-running chatty fixture (>256 KiB) times out, is terminated and waited, then tail is read.
        hang_code = (
            "import sys, time;"
            "sys.stdout.buffer.write(b'Z' * 300000 + b'\\xffBEFORE_WAIT\\n');"
            "sys.stdout.buffer.flush();"
            "time.sleep(30);"
        )
        # Allow headroom under concurrent load for Python startup + 300 KiB flush before timeout.
        ok, _res, tail = self.wpe.run_fixture_with_log(
            [sys.executable, "-c", hang_code],
            env=None,
            poll_fn=lambda: (False, None),
            timeout=2.0,
            poll_interval=0.05,
            log_tail_bytes=65536,
        )
        self.assertFalse(ok)
        self.assertIn("[truncated ", tail)
        self.assertIn("BEFORE_WAIT", tail)
        self.assertLessEqual(len(tail.encode("utf-8")), 66000)

        # 3. Chatty fixture (>256 KiB) completes normally when poll_fn succeeds.
        ok, res, tail = self.wpe.run_fixture_with_log(
            [sys.executable, "-c", hang_code],
            env=None,
            poll_fn=lambda: (True, "ok"),
            timeout=5.0,
            poll_interval=0.05,
            log_tail_bytes=65536,
        )
        self.assertTrue(ok)
        self.assertEqual(res, "ok")
        self.assertEqual(tail, "")

    def _make_registry(self, handler, enabled=True):
        reg = object.__new__(self.tree.Registry)
        reg.bus = FakeBus(handler)
        reg.is_enabled = lambda: enabled
        return reg

    def test_registry_app_skips_name_has_no_owner(self):
        err_cls = self.FakeGLibError
        dbus = self.tree.DBUS

        def handler(dest, path, iface, method, args):
            if method == "GetChildren":
                return ([ (":1.gone", self.tree.ROOT), (":1.live", self.tree.ROOT) ],)
            if method == "GetConnectionUnixProcessID":
                name = args.value[0]
                if name == ":1.gone":
                    raise err_cls(dbus + ".Error.NameHasNoOwner")
                return (4242,)
            raise AssertionError((dest, path, iface, method))

        reg = self._make_registry(handler)
        self.assertEqual(reg.app(4242), (":1.live", self.tree.ROOT))

        def bad_handler(dest, path, iface, method, args):
            if method == "GetChildren":
                return ([ (":1.bad", self.tree.ROOT) ],)
            raise err_cls(dbus + ".Error.AccessDenied")

        with self.assertRaises(err_cls):
            self._make_registry(bad_handler).app(4242)

    def test_registry_app_children_allow_disconnected(self):
        err_cls = self.FakeGLibError
        dbus = self.tree.DBUS

        for err_name in (dbus + ".Error.ServiceUnknown", dbus + ".Error.NameHasNoOwner"):
            reg = self._make_registry(lambda *_a, n=err_name: (_ for _ in ()).throw(err_cls(n)))
            self.assertIsNone(reg.app_children(":1.x", "/org/a", allow_disconnected=True))
            with self.assertRaises(err_cls):
                reg.app_children(":1.x", "/org/a", allow_disconnected=False)

    def test_registry_absent_allow_disconnected(self):
        err_cls = self.FakeGLibError
        dbus = self.tree.DBUS

        for err_name in (dbus + ".Error.ServiceUnknown", dbus + ".Error.NameHasNoOwner"):
            reg = self._make_registry(lambda *_a, n=err_name: (_ for _ in ()).throw(err_cls(n)))
            self.assertTrue(reg.absent((":1.x", "/org/a"), allow_disconnected=True))
            with self.assertRaises(err_cls):
                reg.absent((":1.x", "/org/a"), allow_disconnected=False)

    def test_withdrawn_disconnect_toctou_retries(self):
        err_cls = self.FakeGLibError
        dbus = self.tree.DBUS
        counts = {"introspect": 0, "app_children_err": 0, "disabled_absent": 0}

        for err_name in (dbus + ".Error.ServiceUnknown", dbus + ".Error.NameHasNoOwner"):
            # Case A: absent(old_branch) disconnects after is_enabled() returned True.
            def handler_absent(dest, _path, _iface, method, _args, n=err_name):
                if method == "GetChildren":
                    return ([ (":1.app", self.tree.ROOT) ],) if dest == self.tree.REGISTRY else ([],)
                if method == "GetConnectionUnixProcessID":
                    return (99,)
                if method == "Introspect":
                    counts["introspect"] += 1
                    raise err_cls(n)
                raise AssertionError(method)

            reg = self._make_registry(handler_absent, enabled=True)
            self.assertFalse(self.tree._check_withdrawn(reg, 99, (":1.app", "/old")))

            # Case B: app_children disconnects after app(pid) succeeded.
            def handler_children(dest, _path, _iface, method, _args, n=err_name):
                if method == "GetChildren":
                    if dest == self.tree.REGISTRY:
                        return ([ (":1.app", self.tree.ROOT) ],)
                    counts["app_children_err"] += 1
                    raise err_cls(n)
                if method == "GetConnectionUnixProcessID":
                    return (99,)
                raise AssertionError(method)

            reg2 = self._make_registry(handler_children, enabled=True)
            self.assertFalse(self.tree._check_withdrawn(reg2, 99, (":1.app", "/old")))

            # Case C: is_enabled() is already False and old branch is disconnected.
            def handler_disabled(dest, _path, _iface, method, _args, n=err_name):
                if method == "GetChildren":
                    return ([],) if dest == self.tree.REGISTRY else ([],)
                if method == "Introspect":
                    counts["disabled_absent"] += 1
                    raise err_cls(n)
                raise AssertionError(method)

            reg3 = self._make_registry(handler_disabled, enabled=False)
            self.assertTrue(self.tree._check_withdrawn(reg3, 99, (":1.app", "/old")))

        self.assertEqual(counts["introspect"], 2)
        self.assertEqual(counts["app_children_err"], 2)
        self.assertEqual(counts["disabled_absent"], 2)

        # Non-disconnect D-Bus error must still propagate immediately.
        def handler_denied(dest, _path, _iface, method, _args):
            if method == "GetChildren":
                return ([ (":1.app", self.tree.ROOT) ],) if dest == self.tree.REGISTRY else ([],)
            if method == "GetConnectionUnixProcessID":
                return (99,)
            raise err_cls(dbus + ".Error.AccessDenied")

        with self.assertRaises(err_cls):
            self.tree._check_withdrawn(self._make_registry(handler_denied, enabled=True), 99, (":1.app", "/old"))

    def test_env_sanitization_and_explicit_modes(self):
        polluted = {
            "PATH": "/usr/bin",
            "DISPLAY": ":99",
            "AMBI_A11Y": "0",
            "AMBI_ACCESSKIT": "0",
            "AMBI_ATSPI_NATIVE": "1",
            "AT_SPI_BUS_ADDRESS": "unix:path=/tmp/stale",
            "AMBI_AGENT": "unix:/tmp/stale.sock",
        }
        # atspi-tree-test.py
        default_env = self.tree.build_gallery_env(polluted, "/lib/ak.so", backend="wayland")
        for key in ("AMBI_A11Y", "AMBI_ACCESSKIT", "AMBI_ATSPI_NATIVE", "AT_SPI_BUS_ADDRESS"):
            self.assertNotIn(key, default_env)
        self.assertEqual(default_env["AMBI_AGENT"], "stdio")
        a11y_off_env = self.tree.build_gallery_env(polluted, "/lib/ak.so", disable_a11y=True)
        self.assertEqual(a11y_off_env["AMBI_A11Y"], "0")
        self.assertNotIn("AMBI_ACCESSKIT", a11y_off_env)
        compat_env = self.tree.build_gallery_env(polluted, "/lib/ak.so", disable_accesskit=True, native_atspi=True)
        self.assertEqual(compat_env["AMBI_ACCESSKIT"], "0")
        self.assertEqual(compat_env["AMBI_ATSPI_NATIVE"], "1")
        self.assertNotIn("AMBI_A11Y", compat_env)

        # atspi-bench.py
        orig_env = dict(self.bench.os.environ)
        try:
            self.bench.os.environ.clear()
            self.bench.os.environ.update(polluted)
            args = types.SimpleNamespace(
                scenario="D",
                library=pathlib.Path("/lib/ak.so"),
                output=pathlib.Path("/tmp/out"),
                disable_a11y=False,
                native_atspi=False,
            )
            env = self.bench.variant_env(args, "candidate")
            for key in ("AMBI_A11Y", "AMBI_ACCESSKIT", "AMBI_ATSPI_NATIVE", "AMBI_AGENT", "AT_SPI_BUS_ADDRESS"):
                self.assertNotIn(key, env)
            args.disable_a11y = True
            self.assertEqual(self.bench.variant_env(args, "candidate")["AMBI_A11Y"], "0")
            args.disable_a11y = False
            args.native_atspi = True
            self.assertEqual(self.bench.variant_env(args, "candidate")["AMBI_ATSPI_NATIVE"], "1")
        finally:
            self.bench.os.environ.clear()
            self.bench.os.environ.update(orig_env)

        # wpe-atspi-test.py
        wpe_default = self.wpe.build_fixture_env(polluted, "x11", "/lib/ak.so")
        for key in ("AMBI_A11Y", "AMBI_ACCESSKIT", "AMBI_ATSPI_NATIVE", "AT_SPI_BUS_ADDRESS", "AMBI_AGENT"):
            self.assertNotIn(key, wpe_default)
        self.assertEqual(self.wpe.build_fixture_env(polluted, "x11", "/lib/ak.so", disable_a11y=True)["AMBI_A11Y"], "0")
        self.assertEqual(self.wpe.build_fixture_env(polluted, "x11", "/lib/ak.so", native_atspi=True)["AMBI_ATSPI_NATIVE"], "1")

        # orca-accept.py
        with tempfile.TemporaryDirectory() as tmp:
            ak = pathlib.Path(tmp) / "libaccesskit.so"
            ak.write_bytes(b"")
            orca_default = self.orca.build_gallery_env(polluted, tmp, "wayland", "/tmp/g.sock", atspi_addr="unix:path=/tmp/a")
            for key in ("AMBI_A11Y", "AMBI_ACCESSKIT", "AMBI_ATSPI_NATIVE", "DISPLAY"):
                self.assertNotIn(key, orca_default)
            self.assertEqual(orca_default["AT_SPI_BUS_ADDRESS"], "unix:path=/tmp/a")
            self.assertEqual(orca_default["AMBI_ACCESSKIT_LIB"], str(ak))
            orca_off = self.orca.build_gallery_env(polluted, tmp, "x11", "/tmp/g.sock", extra_env={"AMBI_A11Y": "0"})
            self.assertEqual(orca_off["AMBI_A11Y"], "0")
            self.assertNotIn("AMBI_ACCESSKIT", orca_off)

    def test_wpe_pid_ownership_and_version_checks(self):
        err_cls = self.FakeGLibError
        dbus = self.wpe.DBUS

        def bus_handler(_dest, _path, _iface, method, args):
            if method == "GetConnectionUnixProcessID":
                name = args.value[0]
                if name == ":1.live":
                    return (100,)
                if name == ":1.gone":
                    raise err_cls(dbus + ".Error.NameHasNoOwner")
                raise err_cls(dbus + ".Error.AccessDenied")
            raise AssertionError(method)

        bus = FakeBus(bus_handler)
        self.assertEqual(self.wpe.connection_pid(bus, ":1.live"), 100)
        self.assertIsNone(self.wpe.connection_pid(bus, ":1.gone"))
        with self.assertRaises(err_cls):
            self.wpe.connection_pid(bus, ":1.bad")

        # Fake /proc tree with spaces and parentheses in comm.
        with tempfile.TemporaryDirectory() as proc_root:
            for pid, comm, ppid in (
                (100, "ambi (test) main", 1),
                (101, "WPEWebProcess", 100),
                (102, "sub helper", 101),
                (999, "stale fixture", 1),
            ):
                pdir = pathlib.Path(proc_root) / str(pid)
                pdir.mkdir()
                (pdir / "stat").write_text(f"{pid} ({comm}) S {ppid} 0 0 0 0\n", encoding="utf-8")
            self.assertEqual(self.wpe.read_process_tree_pids(100, proc_root=proc_root), {100, 101, 102})

        ambi_nodes = [
            (0, ":1.main", 100, "frame", "WebView Stage 3 Linux test"),
            (1, ":1.main", 100, "push button", "Ambi Host Button"),
            (1, ":1.main", 100, "label", "loaded:1 err:0"),
        ]
        wpe_nodes = [
            (2, ":1.web", 101, "heading", "Ambi WPE Accessibility Heading"),
            (2, ":1.web", 102, "push button", "Ambi Web DOM Button"),
        ]
        stale_nodes = [
            (0, ":1.stale", 999, role, name)
            for _, _, _, role, name in ambi_nodes + wpe_nodes
        ]
        allowed = {100, 101, 102}
        # Stale process nodes must never produce a false pass.
        done, flags = self.wpe.evaluate_wpe_atspi_nodes(stale_nodes, 100, allowed)
        self.assertFalse(done)
        self.assertEqual(flags, (False,) * 5)
        # Main process + descendant WPE process pass.
        done, flags = self.wpe.evaluate_wpe_atspi_nodes(ambi_nodes + wpe_nodes, 100, allowed)
        self.assertTrue(done)
        self.assertEqual(flags, (True,) * 5)
        # WPE nodes owned by an unrelated process fail.
        done, flags = self.wpe.evaluate_wpe_atspi_nodes(ambi_nodes + stale_nodes[3:], 100, allowed)
        self.assertFalse(done)
        self.assertEqual(flags, (True, True, True, False, False))
        # disable_a11y=True passes only when ambi nodes are absent and WPE nodes belong to the process tree.
        done, flags = self.wpe.evaluate_wpe_atspi_nodes(wpe_nodes, 100, allowed, disable_a11y=True)
        self.assertTrue(done)
        self.assertEqual(flags, (False, False, False, True, True))
        done, flags = self.wpe.evaluate_wpe_atspi_nodes(ambi_nodes + wpe_nodes, 100, allowed, disable_a11y=True)
        self.assertFalse(done)
        self.assertEqual(flags, (True,) * 5)
        # disable_a11y=True must reject even an empty/unnamed Pending root owned by target_pid.
        done, flags = self.wpe.evaluate_wpe_atspi_nodes(wpe_nodes, 100, allowed, disable_a11y=True, target_app_present=True)
        self.assertFalse(done)
        self.assertEqual(flags, (False, False, False, True, True))
        unnamed_target_root = [(0, ":1.main", 100, "application", "")]
        done, flags = self.wpe.evaluate_wpe_atspi_nodes(unnamed_target_root + wpe_nodes, 100, allowed, disable_a11y=True)
        self.assertFalse(done)
        self.assertEqual(flags, (False, False, False, True, True))
        # Narrowed check only treats depth == 0 as an ambient target app root;
        # a depth > 0 unnamed node owned by target_pid without ambi markers does not trip has_target_app.
        unnamed_target_child = [(1, ":1.main", 100, "panel", "")]
        done, flags = self.wpe.evaluate_wpe_atspi_nodes(unnamed_target_child + wpe_nodes, 100, allowed, disable_a11y=True)
        self.assertTrue(done)
        self.assertEqual(flags, (False, False, False, True, True))
        # A depth > 0 node carrying an ambi marker still fails disable_a11y=True.
        ambi_child = [(1, ":1.main", 100, "push button", "Ambi Host Button")]
        done, flags = self.wpe.evaluate_wpe_atspi_nodes(ambi_child + wpe_nodes, 100, allowed, disable_a11y=True)
        self.assertFalse(done)
        self.assertEqual(flags, (False, True, False, True, True))
        # Explicit target_app_present=True still fails even when nodes only have depth > 0 entries.
        done, flags = self.wpe.evaluate_wpe_atspi_nodes(
            unnamed_target_child + wpe_nodes, 100, allowed, disable_a11y=True, target_app_present=True
        )
        self.assertFalse(done)
        self.assertEqual(flags, (False, False, False, True, True))

        # at-spi2-core version checks (including subprocess timeout handling).
        self.assertEqual(self.wpe.parse_atspi_version("2.52.0-1ubuntu1"), (2, 52, 0))
        self.assertEqual(self.wpe.parse_atspi_version("2.62"), (2, 62, 0))
        self.assertIsNone(self.wpe.parse_atspi_version("unknown"))
        self.assertTrue(self.wpe.check_atspi_version((2, 52, 0))[0])
        self.assertTrue(self.wpe.check_atspi_version((2, 62, 1))[0])
        self.assertFalse(self.wpe.check_atspi_version((2, 51, 9))[0])
        self.assertFalse(self.wpe.check_atspi_version(None)[0])
        with mock.patch.object(
            self.wpe.subprocess,
            "run",
            side_effect=subprocess.TimeoutExpired(cmd=["dpkg-query"], timeout=5),
        ):
            self.assertEqual(self.wpe.detect_atspi_version(), (None, "unknown"))

    def test_wpe_walk_rechecks_child_dest_pid_and_caches(self):
        err_cls = self.FakeGLibError
        dbus = self.wpe.DBUS
        pid_queries = []

        def bus_handler(dest, path, _iface, method, args):
            if method == "GetConnectionUnixProcessID":
                name = args.value[0]
                pid_queries.append(name)
                if name == ":1.child":
                    return (101,)
                if name == ":1.stale":
                    return (999,)
                if name == ":1.gone":
                    raise err_cls(dbus + ".Error.NameHasNoOwner")
                return (100,)
            if method == "Get":
                return ({
                    (":1.main", "/root"): "Ambi Root",
                    (":1.child", "/web1"): "Ambi WPE Accessibility Heading",
                    (":1.child", "/web2"): "Ambi Web DOM Button",
                    (":1.stale", "/bad"): "Ambi WPE Accessibility Heading",
                }.get((dest, path), ""),)
            if method == "GetRoleName":
                return ("panel",)
            if method == "GetChildren":
                if (dest, path) == (":1.main", "/root"):
                    return ([(":1.stale", "/bad"), (":1.gone", "/dead"), (":1.child", "/web1"), (":1.child", "/web2")],)
                return ([],)
            raise AssertionError((dest, path, method))

        bus = FakeBus(bus_handler)
        nodes = []
        pid_cache = {":1.main": 100}
        allowed = {100, 101}
        self.wpe.walk(bus, ":1.main", 100, "/root", 0, 4, set(), nodes, pid_cache=pid_cache, allowed_pids=allowed)
        self.assertEqual(pid_queries, [":1.stale", ":1.gone", ":1.child"])
        self.assertEqual([(d, p, name) for _, d, p, _, name in nodes], [
            (":1.main", 100, "Ambi Root"),
            (":1.child", 101, "Ambi WPE Accessibility Heading"),
            (":1.child", 101, "Ambi Web DOM Button"),
        ])

        # Without allowed_pids filtering, child nodes carry their own resolved PID (never parent's).
        stale_nodes = []
        self.wpe.walk(bus, ":1.main", 100, "/root", 0, 4, set(), stale_nodes, pid_cache={":1.main": 100})
        stale_entries = [n for n in stale_nodes if n[1] == ":1.stale"]
        self.assertEqual(stale_entries, [(1, ":1.stale", 999, "panel", "Ambi WPE Accessibility Heading")])
        done, flags = self.wpe.evaluate_wpe_atspi_nodes(
            [(0, ":1.stale", 999, "heading", "Ambi WPE Accessibility Heading")], 100, allowed
        )
        self.assertFalse(done)
        self.assertEqual(flags, (False,) * 5)

    def test_tree_rejects_native_atspi_with_missing_library(self):
        stderr = io.StringIO()
        with mock.patch.object(sys, "argv", ["atspi-tree-test.py", "--native-atspi", "missing-library", "/bin/gallery", "/lib/missing.so"]):
            with contextlib.redirect_stderr(stderr):
                with self.assertRaises(SystemExit) as ctx:
                    self.tree.main()
        self.assertEqual(ctx.exception.code, 2)
        self.assertIn("--native-atspi", stderr.getvalue())
        self.assertIn("missing-library", stderr.getvalue())


if __name__ == "__main__":
    unittest.main()
