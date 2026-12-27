#!/usr/bin/env python3
"""Unit and CLI regression tests for uax29_tables.py --ucd-dir validation."""

from __future__ import annotations

import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

sys.dont_write_bytecode = True

GEN_DIR = Path(__file__).resolve().parent
GEN_SCRIPT = GEN_DIR / "uax29_tables.py"
OUT_FILE = GEN_DIR.parent / "text" / "uax29_tables_gen.go"

sys.path.insert(0, str(GEN_DIR))
import uax29_tables as ut  # noqa: E402


def write_ucd_headers(root: Path, version: str = "18.0.0", readme: str | None = None) -> None:
    if readme is not None:
        (root / "ReadMe.txt").write_text(readme, encoding="utf-8")
    for rel, stem in ut.UCD_FILES:
        p = root / rel
        p.parent.mkdir(parents=True, exist_ok=True)
        if stem == "emoji-data":
            header = f"# emoji-data.txt\n# Version: {version}\n"
        else:
            header = f"# {stem}-{version}.txt\n"
        p.write_text(header, encoding="utf-8")


def write_full_ucd_fixture(root: Path, readme: str | None = None) -> None:
    mod_dir, _ = ut.resolve_typesetting_dir(None)
    gb_text = (mod_dir / "internal/unicodedata/grapheme_break.go").read_text(encoding="utf-8")
    em_text = (mod_dir / "internal/unicodedata/emojis.go").read_text(encoding="utf-8")
    icb_text = (mod_dir / "internal/unicodedata/indic_conjunct_break.go").read_text(encoding="utf-8")
    wb_text = (mod_dir / "internal/unicodedata/word_break.go").read_text(encoding="utf-8")
    gc_text = (mod_dir / "internal/unicodedata/general_category.go").read_text(encoding="utf-8")

    gb_arr = ut.parse_go_array(gb_text, "gbUint8")
    gb_lim = ut.parse_limit(gb_text, "gbLookup")
    gb_c = ut.parse_go_consts(gb_text, "GB_", "GraphemeBreak")
    gb_m = {0: "Other", **{i + 1: gb_c[v][3:] for i, v in enumerate(sorted(gb_c))}}

    em_arr = ut.parse_go_array(em_text, "emojiUint8")
    em_lim = ut.parse_limit(em_text, "emojiLookup")

    icb_arr = ut.parse_go_array(icb_text, "indicCBUint8")
    icb_lim = ut.parse_limit(icb_text, "indicCBLookup")
    icb_c = ut.parse_go_consts(icb_text, "ICB", "IndicConjunctBreak")
    icb_m = {0: "None", **{i + 1: icb_c[v][3:] for i, v in enumerate(sorted(icb_c))}}

    wb_a16 = ut.parse_go_array(wb_text, "wbUint16")
    wb_a8 = ut.parse_go_array(wb_text, "wbUint8")
    wb_lim = ut.parse_limit(wb_text, "wbLookup")
    wb_c = ut.parse_go_consts(wb_text, "WB_", "WordBreak")
    wb_m = {0: "Other", **{i + 1: wb_c[v][3:] for i, v in enumerate(sorted(wb_c))}}

    gc_a16 = ut.parse_go_array(gc_text, "gcUint16")
    gc_a8 = ut.parse_go_array(gc_text, "gcUint8")
    gc_lim = ut.parse_limit(gc_text, "gcLookup")
    gc_m = ut.parse_go_enum_iota(gc_text, "GeneralCategory")

    def dump(rel: str, header: str, vals: list[str], skip: str, fmt) -> None:
        p = root / rel
        p.parent.mkdir(parents=True, exist_ok=True)
        lines = [header]
        r = 0
        n = len(vals)
        while r < n:
            v = vals[r]
            if v == skip:
                r += 1
                continue
            hi = r
            while hi + 1 < n and vals[hi + 1] == v:
                hi += 1
            span = f"{r:04X}" if r == hi else f"{r:04X}..{hi:04X}"
            lines.append(fmt(span, v))
            r = hi + 1
        p.write_text("\n".join(lines) + "\n", encoding="utf-8")

    gb = ["Other"] * ut.TOTAL_CODEPOINTS
    for u in range(gb_lim):
        s0 = ut.bits4(gb_arr, u >> 13)
        s1 = gb_arr[57 + (s0 << 4) + ((u >> 9) & 15)]
        s2 = gb_arr[265 + (s1 << 3) + ((u >> 6) & 7)]
        s3 = gb_arr[769 + (s2 << 2) + ((u >> 4) & 3)]
        s4 = gb_arr[1537 + (s3 << 2) + ((u >> 2) & 3)]
        gb[u] = gb_m[ut.bits4(gb_arr[2453:], (s4 << 2) + (u & 3))]

    ep = [""] * ut.TOTAL_CODEPOINTS
    for u in range(em_lim):
        s0 = ut.bits4(em_arr, u >> 10)
        s1 = em_arr[64 + (s0 << 4) + ((u >> 6) & 15)]
        if ut.bits1(em_arr[224:], (s1 << 6) + (u & 63)) == 1:
            ep[u] = "Extended_Pictographic"

    icb = ["None"] * ut.TOTAL_CODEPOINTS
    for u in range(icb_lim):
        s0 = ut.bits4(icb_arr, u >> 13)
        s1 = icb_arr[57 + (s0 << 4) + ((u >> 9) & 15)]
        s2 = icb_arr[249 + (s1 << 3) + ((u >> 6) & 7)]
        s3 = icb_arr[657 + (s2 << 2) + ((u >> 4) & 3)]
        icb[u] = icb_m[ut.bits2(icb_arr[1329:], (s3 << 4) + (u & 15))]

    wb = ["Other"] * ut.TOTAL_CODEPOINTS
    for u in range(wb_lim):
        s0 = wb_a8[u >> 12]
        s1 = wb_a8[226 + (s0 << 5) + ((u >> 7) & 31)]
        s2 = wb_a16[(s1 << 3) + ((u >> 4) & 7)]
        s3 = wb_a8[930 + (s2 << 2) + ((u >> 2) & 3)]
        wb[u] = wb_m[ut.bits4(wb_a8[2466:], (s3 << 2) + (u & 3))]

    gc = ["Unassigned"] * ut.TOTAL_CODEPOINTS
    for u in range(gc_lim):
        s0 = gc_a8[u >> 12]
        s1 = gc_a8[272 + (s0 << 4) + ((u >> 8) & 15)]
        s2 = gc_a16[(s1 << 4) + ((u >> 4) & 15)]
        s3 = gc_a8[848 + (s2 << 3) + ((u >> 1) & 7)]
        gc[u] = gc_m[gc_a8[6624 + (s3 << 1) + (u & 1)]]

    if readme is not None:
        (root / "ReadMe.txt").write_text(readme, encoding="utf-8")
    dump("auxiliary/GraphemeBreakProperty.txt", "# GraphemeBreakProperty-18.0.0.txt", gb, "Other", lambda s, v: f"{s} ; {v}")
    dump("emoji/emoji-data.txt", "# emoji-data.txt\n# Version: 18.0.0", ep, "", lambda s, v: f"{s} ; {v}")
    dump("DerivedCoreProperties.txt", "# DerivedCoreProperties-18.0.0.txt", icb, "None", lambda s, v: f"{s} ; InCB; {v}")
    dump("auxiliary/WordBreakProperty.txt", "# WordBreakProperty-18.0.0.txt", wb, "Other", lambda s, v: f"{s} ; {v}")
    dump("extracted/DerivedGeneralCategory.txt", "# DerivedGeneralCategory-18.0.0.txt", gc, "Unassigned", lambda s, v: f"{s} ; {v}")


class TestUCDVersionValidation(unittest.TestCase):
    def test_lowercase_official_readme_passes(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            write_ucd_headers(root, "18.0.0", "This directory contains final data files for version 18.0.0.\n")
            ut.verify_ucd_dir(root)

    def test_missing_readme_passes(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            write_ucd_headers(root, "18.0.0", readme=None)
            ut.verify_ucd_dir(root)

    def test_wrong_readme_version_rejected(self) -> None:
        for text in (
            "This directory contains final data files for version 17.0.0.\n",
            "This directory contains final data files for version 18.0.01.\n",
            "Unicode Character Database\n",
        ):
            with self.subTest(readme=text.strip()), tempfile.TemporaryDirectory() as tmp:
                root = Path(tmp)
                write_ucd_headers(root, "18.0.0", readme=text)
                with self.assertRaises(SystemExit):
                    ut.verify_ucd_dir(root)

    def test_each_ucd_file_missing_headerless_or_wrong_version_rejected(self) -> None:
        for rel, _ in ut.UCD_FILES:
            with self.subTest(rel=rel, kind="missing"), tempfile.TemporaryDirectory() as tmp:
                root = Path(tmp)
                write_ucd_headers(root, "18.0.0")
                (root / rel).unlink()
                with self.assertRaises(SystemExit):
                    ut.verify_ucd_dir(root)

            with self.subTest(rel=rel, kind="headerless"), tempfile.TemporaryDirectory() as tmp:
                root = Path(tmp)
                write_ucd_headers(root, "18.0.0")
                (root / rel).write_text("0041 ; ALetter\n", encoding="utf-8")
                with self.assertRaises(SystemExit):
                    ut.verify_ucd_dir(root)

            with self.subTest(rel=rel, kind="v17"), tempfile.TemporaryDirectory() as tmp:
                root = Path(tmp)
                write_ucd_headers(root, "18.0.0")
                p = root / rel
                p.write_text(p.read_text(encoding="utf-8").replace("18.0.0", "17.0.0"), encoding="utf-8")
                with self.assertRaises(SystemExit):
                    ut.verify_ucd_dir(root)

    def test_cli_ucd_dir_end_to_end(self) -> None:
        orig_bytes = OUT_FILE.read_bytes()
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            write_full_ucd_fixture(
                root,
                readme="This directory contains final data files for version 18.0.0.\n",
            )
            ok = subprocess.run(
                [sys.executable, "-B", str(GEN_SCRIPT), "--ucd-dir", str(root), "--check"],
                capture_output=True,
                text=True,
                check=False,
            )
            self.assertEqual(ok.returncode, 0, msg=ok.stderr)

            (root / "ReadMe.txt").unlink()
            ok_no_readme = subprocess.run(
                [sys.executable, "-B", str(GEN_SCRIPT), "--ucd-dir", str(root), "--check"],
                capture_output=True,
                text=True,
                check=False,
            )
            self.assertEqual(ok_no_readme.returncode, 0, msg=ok_no_readme.stderr)

            wb = root / "auxiliary/WordBreakProperty.txt"
            wb.write_text(wb.read_text(encoding="utf-8").replace("18.0.0", "17.0.0", 1), encoding="utf-8")
            bad = subprocess.run(
                [sys.executable, "-B", str(GEN_SCRIPT), "--ucd-dir", str(root)],
                capture_output=True,
                text=True,
                check=False,
            )
            self.assertNotEqual(bad.returncode, 0)
            self.assertEqual(OUT_FILE.read_bytes(), orig_bytes)


if __name__ == "__main__":
    unittest.main()
