#!/usr/bin/env python3
"""Pure-Python unit tests for wpe-atspi-test.py and atspi-tree-test.py."""

import importlib.util
import pathlib
import sys
import types
import unittest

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
        ok, _res, tail = self.wpe.run_fixture_with_log(
            [sys.executable, "-c", hang_code],
            env=None,
            poll_fn=lambda: (False, None),
            timeout=0.4,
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


if __name__ == "__main__":
    unittest.main()
