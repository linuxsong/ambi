#!/usr/bin/env python3
"""Offline unit tests for date_locale.py and number_locale.py."""

import contextlib
import hashlib
import io
import json
from pathlib import Path
import runpy
import subprocess
import sys
import tarfile
import tempfile
import unittest
from unittest import mock

sys.dont_write_bytecode = True

GEN_DIR = Path(__file__).resolve().parent
sys.path.insert(0, str(GEN_DIR))

import date_locale  # noqa: E402
import number_locale  # noqa: E402


def _add_json_member(tf: tarfile.TarFile, name: str, payload: dict) -> None:
    raw = json.dumps(payload).encode("utf-8")
    info = tarfile.TarInfo(name=name)
    info.size = len(raw)
    tf.addfile(info, io.BytesIO(raw))


def _build_synthetic_cldr_fixture(root: Path) -> tuple[Path, str, Path, str]:
    coverage_bytes = b"en; modern\n"
    coverage_path = root / "coverageLevels.txt"
    coverage_path.write_bytes(coverage_bytes)
    coverage_sha = hashlib.sha256(coverage_bytes).hexdigest()

    buf = io.BytesIO()
    prefix = "cldr-json-fixture/cldr-json"
    with tarfile.open(fileobj=buf, mode="w:gz") as tf:
        _add_json_member(
            tf,
            f"{prefix}/cldr-core/supplemental/likelySubtags.json",
            {"supplemental": {"likelySubtags": {"en": "en-Latn-US"}}},
        )
        _add_json_member(
            tf,
            f"{prefix}/cldr-core/supplemental/parentLocales.json",
            {"supplemental": {"parentLocales": {"parentLocale": {}}}},
        )
        _add_json_member(
            tf,
            f"{prefix}/cldr-core/supplemental/weekData.json",
            {"supplemental": {"weekData": {"firstDay": {"001": "mon", "US": "sun"}}}},
        )
        _add_json_member(
            tf,
            f"{prefix}/cldr-core/supplemental/timeData.json",
            {"supplemental": {"timeData": {"001": {"_preferred": "H"}, "US": {"_preferred": "h"}}}},
        )
        months = {
            width: {str(m): f"{width[0]}{m}" for m in range(1, 13)}
            for width in ("wide", "abbreviated", "narrow")
        }
        days = {
            width: {d: d for d in ("sun", "mon", "tue", "wed", "thu", "fri", "sat")}
            for width in ("wide", "abbreviated", "narrow", "short")
        }
        _add_json_member(
            tf,
            f"{prefix}/cldr-dates-full/main/en/ca-gregorian.json",
            {
                "main": {
                    "en": {
                        "dates": {
                            "calendars": {
                                "gregorian": {
                                    "dateFormats": {"full": "EEEE, MMMM d, y"},
                                    "dateTimeFormats": {
                                        "availableFormats": {
                                            "yMd": "M/d/y",
                                            "yMMMM": "MMMM y",
                                            "hm": "h:mm a",
                                            "hms": "h:mm:ss a",
                                            "Hm": "HH:mm",
                                            "Hms": "HH:mm:ss",
                                        }
                                    },
                                    "dayPeriods": {"format": {"abbreviated": {"am": "AM", "pm": "PM"}}},
                                    "eras": {
                                        "eraNames": {"1": "Anno Domini"},
                                        "eraAbbr": {"1": "AD"},
                                        "eraNarrow": {"1": "A"},
                                    },
                                    "months": {"format": months, "stand-alone": months},
                                    "days": {"format": days, "stand-alone": days},
                                }
                            }
                        }
                    }
                }
            },
        )
        _add_json_member(
            tf,
            f"{prefix}/cldr-dates-full/main/en/dateFields.json",
            {
                "main": {
                    "en": {
                        "dates": {
                            "fields": {
                                "year": {"displayName": "year"},
                                "month": {
                                    "displayName": "month",
                                    "relative-type--1": "last month",
                                    "relative-type-1": "next month",
                                },
                                "day": {"displayName": "day", "relative-type-0": "today"},
                                "hour": {"displayName": "hour"},
                                "minute": {"displayName": "minute"},
                                "second": {"displayName": "second"},
                                "dayperiod": {"displayName": "AM/PM"},
                            }
                        }
                    }
                }
            },
        )
        _add_json_member(
            tf,
            f"{prefix}/cldr-numbers-full/main/en/numbers.json",
            {
                "main": {
                    "en": {
                        "numbers": {
                            "symbols-numberSystem-latn": {"decimal": ".", "group": ","},
                            "decimalFormats-numberSystem-latn": {"standard": "#,##0.###"},
                            "minimumGroupingDigits": "1",
                        }
                    }
                }
            },
        )
    archive_bytes = buf.getvalue()
    archive_path = root / "cldr-json.tar.gz"
    archive_path.write_bytes(archive_bytes)
    archive_sha = hashlib.sha256(archive_bytes).hexdigest()
    return coverage_path, coverage_sha, archive_path, archive_sha


class LocaleGenTests(unittest.TestCase):
    def test_render_go_and_sync_go_outputs(self):
        out_a = date_locale.render_go("cldr", ["const a = 1"])
        out_b = number_locale.render_go("localedata", ["const b = 2"])
        self.assertIn(b"package cldr\n", out_a)
        self.assertIn(b"package localedata\n", out_b)

        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            path_a = root / "sub" / "a_gen.go"
            path_b = root / "sub" / "b_gen.go"
            targets = [(path_a, out_a), (path_b, out_b)]

            # Write mode creates parent directories and writes exact bytes.
            date_locale.sync_go_outputs(targets, False, "python3 -B regen.py")
            self.assertEqual(path_a.read_bytes(), out_a)
            self.assertEqual(path_b.read_bytes(), out_b)

            # Check mode succeeds when all targets match.
            buf = io.StringIO()
            with contextlib.redirect_stdout(buf):
                date_locale.sync_go_outputs(targets, True, "python3 -B regen.py")
            self.assertIn("up to date", buf.getvalue())

            # Single file drift fails without rewriting.
            path_a.write_bytes(b"stale-a")
            with self.assertRaises(SystemExit) as ctx:
                date_locale.sync_go_outputs(targets, True, "python3 -B regen.py")
            self.assertIn(str(path_a), str(ctx.exception))
            self.assertEqual(path_a.read_bytes(), b"stale-a")

            # Dual file drift aggregates both mismatches without rewriting.
            path_b.write_bytes(b"stale-b")
            with self.assertRaises(SystemExit) as ctx:
                date_locale.sync_go_outputs(targets, True, "python3 -B regen.py")
            msg = str(ctx.exception)
            self.assertIn(str(path_a), msg)
            self.assertIn(str(path_b), msg)
            self.assertEqual(path_a.read_bytes(), b"stale-a")
            self.assertEqual(path_b.read_bytes(), b"stale-b")

            # Missing target fails cleanly.
            path_a.unlink()
            with self.assertRaises(SystemExit) as ctx:
                date_locale.sync_go_outputs(targets, True, "python3 -B regen.py")
            self.assertIn("does not exist", str(ctx.exception))

            # Directory target hits is_file() == False instead of IsADirectoryError.
            dir_target = root / "as_dir"
            dir_target.mkdir()
            with self.assertRaises(SystemExit) as ctx:
                date_locale.sync_go_outputs([(dir_target, out_a)], True, "python3 -B regen.py")
            self.assertIn("does not exist", str(ctx.exception))

    def test_synthetic_end_to_end_and_digest_mismatch(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            out_dir = root / "out"
            cov, cov_sha, arc, arc_sha = _build_synthetic_cldr_fixture(root)
            base_argv = ["--coverage", str(cov), "--archive", str(arc)]

            # Digest mismatch raises ValueError.
            with self.assertRaises(ValueError):
                date_locale.main(base_argv, out_dir=out_dir, coverage_sha256="0" * 64, archive_sha256=arc_sha)
            with self.assertRaises(ValueError):
                number_locale.main(base_argv, out_dir=out_dir, coverage_sha256=cov_sha, archive_sha256="0" * 64)

            # Generate all three outputs.
            date_locale.main(base_argv, out_dir=out_dir, coverage_sha256=cov_sha, archive_sha256=arc_sha)
            number_locale.main(base_argv, out_dir=out_dir, coverage_sha256=cov_sha, archive_sha256=arc_sha)

            date_out = out_dir / "cldr" / "date_locale_gen.go"
            pref_out = out_dir / "localedata" / "preferences_gen.go"
            num_out = out_dir / "localedata" / "number_locale_gen.go"
            self.assertIn(b"\npackage cldr\n", date_out.read_bytes())
            self.assertIn(b"\npackage localedata\n", pref_out.read_bytes())
            self.assertIn(b"\npackage localedata\n", num_out.read_bytes())

            # --check succeeds when untouched.
            with contextlib.redirect_stdout(io.StringIO()):
                date_locale.main([*base_argv, "--check"], out_dir=out_dir, coverage_sha256=cov_sha, archive_sha256=arc_sha)
                number_locale.main([*base_argv, "--check"], out_dir=out_dir, coverage_sha256=cov_sha, archive_sha256=arc_sha)

            # Tampering fails --check without overwriting.
            date_out.write_bytes(b"tampered-date")
            num_out.write_bytes(b"tampered-num")
            with self.assertRaises(SystemExit):
                date_locale.main([*base_argv, "--check"], out_dir=out_dir, coverage_sha256=cov_sha, archive_sha256=arc_sha)
            with self.assertRaises(SystemExit):
                number_locale.main([*base_argv, "--check"], out_dir=out_dir, coverage_sha256=cov_sha, archive_sha256=arc_sha)
            self.assertEqual(date_out.read_bytes(), b"tampered-date")
            self.assertEqual(num_out.read_bytes(), b"tampered-num")

            # Tampering both date_locale outputs reports both.
            pref_out.write_bytes(b"tampered-pref")
            with self.assertRaises(SystemExit) as ctx:
                date_locale.main([*base_argv, "--check"], out_dir=out_dir, coverage_sha256=cov_sha, archive_sha256=arc_sha)
            self.assertIn(str(date_out), str(ctx.exception))
            self.assertIn(str(pref_out), str(ctx.exception))

            # Deleting targets fails --check.
            pref_out.unlink()
            num_out.unlink()
            with self.assertRaises(SystemExit):
                date_locale.main([*base_argv, "--check"], out_dir=out_dir, coverage_sha256=cov_sha, archive_sha256=arc_sha)
            with self.assertRaises(SystemExit):
                number_locale.main([*base_argv, "--check"], out_dir=out_dir, coverage_sha256=cov_sha, archive_sha256=arc_sha)

    def test_cli_main_entrypoint(self):
        for name in ("date_locale.py", "number_locale.py"):
            script = GEN_DIR / name
            with (
                mock.patch.object(sys, "argv", [str(script), "--help"]),
                contextlib.redirect_stdout(io.StringIO()),
            ):
                with self.assertRaises(SystemExit) as ctx:
                    runpy.run_path(str(script), run_name="__main__")
            self.assertEqual(ctx.exception.code, 0)

            with (
                mock.patch.object(sys, "argv", [str(script), "--invalid-flag"]),
                contextlib.redirect_stderr(io.StringIO()),
            ):
                with self.assertRaises(SystemExit) as ctx:
                    runpy.run_path(str(script), run_name="__main__")
            self.assertEqual(ctx.exception.code, 2)

    def test_subprocess_no_pycache(self):
        pycache = GEN_DIR / "__pycache__"
        self.assertFalse(pycache.exists(), f"unexpected pre-existing {pycache}")
        proc = subprocess.run(
            [sys.executable, str(GEN_DIR / "number_locale.py"), "--help"],
            capture_output=True,
            text=True,
            check=True,
        )
        self.assertIn("--check", proc.stdout)
        self.assertFalse(pycache.exists(), f"generator unexpectedly created {pycache}")

    def test_repo_headers_and_go_generate_directives(self):
        internal_dir = GEN_DIR.parent
        repo_checks = (
            (internal_dir / "cldr" / "date_locale_gen.go", b"internal/gen/date_locale.py", b"\npackage cldr\n"),
            (internal_dir / "localedata" / "preferences_gen.go", b"internal/gen/date_locale.py", b"\npackage localedata\n"),
            (internal_dir / "localedata" / "number_locale_gen.go", b"internal/gen/number_locale.py", b"\npackage localedata\n"),
        )
        for path, generator, pkg_line in repo_checks:
            raw = path.read_bytes()
            self.assertIn(generator, raw, f"missing generator comment in {path}")
            self.assertIn(pkg_line, raw, f"missing package line in {path}")

        cldr_date = (internal_dir / "cldr" / "date_locale.go").read_text(encoding="utf-8")
        self.assertIn("//go:generate python3 -B ../gen/date_locale.py", cldr_date)
        localedata_num = (internal_dir / "localedata" / "number_locale.go").read_text(encoding="utf-8")
        self.assertIn("//go:generate python3 -B ../gen/number_locale.py", localedata_num)
        cldr_num = (internal_dir / "cldr" / "number_locale.go").read_text(encoding="utf-8")
        self.assertNotIn("//go:generate", cldr_num)


if __name__ == "__main__":
    unittest.main()
