#!/usr/bin/env python3
"""Generate Unicode 18.0.0 UAX #29 Grapheme and Word tables for internal/text.

Source of truth:
  - Default offline frontend: the locked github.com/go-text/typesetting module
    resolved from go.mod at REPO_ROOT (verified by SHA-256).
  - Optional official UCD frontend (--ucd-dir): strictly verifies Unicode 18.0.0
    headers on all five UCD files (plus ReadMe.txt if present) and unconditionally
    cross-checks all 1,114,112 code points against the locked typesetting module
    before writing anything.
"""

from __future__ import annotations

import argparse
import hashlib
import re
import subprocess
from pathlib import Path

UNICODE_VERSION = "18.0.0"
TYPESETTING_MODULE = "github.com/go-text/typesetting"
MAX_RUNE = 0x10FFFF
TOTAL_CODEPOINTS = MAX_RUNE + 1
PLANE01_LIMIT = 0x20000

REPO_ROOT = Path(__file__).resolve().parents[2]
OUT_FILE = REPO_ROOT / "internal/text/uax29_tables_gen.go"

TYPESETTING_SHA256 = {
    "internal/unicodedata/grapheme_break.go": "307526ac600ebce6cf0ffa01dedeb43adb846edb084acc5acbb0b8a102a1741a",
    "internal/unicodedata/emojis.go": "4098ac5be117a0bb365153c18a622b893516b4d239982681c11a92c1236501c4",
    "internal/unicodedata/indic_conjunct_break.go": "1a966dae6c1aaf3b565c0e638dba9546f3b746d0919fd7ca26de4d74013600e7",
    "internal/unicodedata/word_break.go": "2b0a71d0152a011beaadc175803ba7d89d8d1d906358cb49a414c604c513a99d",
    "internal/unicodedata/general_category.go": "6d23ea47b924478fa27720a740ae37defd3081317719e86006fead57d5524295",
}

TYPESETTING_TEST_SHA256 = {
    "segmenter/test/GraphemeBreakTest.txt": "b0cf047ee94485bbdc846de2b902f5f8a815f6b674f9d04223cddadd91c9df31",
    "segmenter/test/WordBreakTest.txt": "3dd70c071781276067c680d87303f60434adce7b067bd063194af374edad86a5",
}

UCD_FILES = (
    ("auxiliary/GraphemeBreakProperty.txt", "GraphemeBreakProperty"),
    ("emoji/emoji-data.txt", "emoji-data"),
    ("DerivedCoreProperties.txt", "DerivedCoreProperties"),
    ("auxiliary/WordBreakProperty.txt", "WordBreakProperty"),
    ("extracted/DerivedGeneralCategory.txt", "DerivedGeneralCategory"),
)

# Grapheme enum values (0..14 stored in 4-bit leaves; 15..18 handled by fast paths).
GP_NAMES = (
    "gpOther",
    "gpControl",
    "gpExtend",
    "gpExtendNoICB",
    "gpExtendLinker",
    "gpOtherLinker",
    "gpConsonant",
    "gpZWJ",
    "gpSpacingMark",
    "gpPrepend",
    "gpRI",
    "gpExtPic",
    "gpL",
    "gpV",
    "gpT",
    "gpCR",
    "gpLF",
    "gpLV",
    "gpLVT",
)
GP = {name: i for i, name in enumerate(GP_NAMES)}

# Word enum values (0..14 stored in 4-bit leaves; 15..18 are ASCII-only fast paths).
WB_NAMES = (
    "wbOther",
    "wbNewline",
    "wbExtendFormat",
    "wbZWJ",
    "wbRegionalIndicator",
    "wbWSegSpace",
    "wbKatakana",
    "wbHebrewLetter",
    "wbALetter",
    "wbMidNumLet",
    "wbMidLetter",
    "wbMidNum",
    "wbNumeric",
    "wbExtendNumLet",
    "wbCJKWord",
    "wbCR",
    "wbLF",
    "wbSingleQuote",
    "wbDoubleQuote",
)
WB = {name: i for i, name in enumerate(WB_NAMES)}

CJK_WORD_GCS = frozenset(("Lu", "Ll", "Lt", "Lm", "Lo", "Nl"))

GB_NAME_MAP = {
    "Other": GP["gpOther"],
    "Control": GP["gpControl"],
    "CR": GP["gpCR"],
    "LF": GP["gpLF"],
    "ZWJ": GP["gpZWJ"],
    "SpacingMark": GP["gpSpacingMark"],
    "Prepend": GP["gpPrepend"],
    "Regional_Indicator": GP["gpRI"],
    "L": GP["gpL"],
    "V": GP["gpV"],
    "T": GP["gpT"],
    "LV": GP["gpLV"],
    "LVT": GP["gpLVT"],
}

WB_NAME_MAP = {
    "Other": WB["wbOther"],
    "CR": WB["wbCR"],
    "LF": WB["wbLF"],
    "Newline": WB["wbNewline"],
    "Extend": WB["wbExtendFormat"],
    "Format": WB["wbExtendFormat"],
    "ExtendFormat": WB["wbExtendFormat"],
    "ZWJ": WB["wbZWJ"],
    "Regional_Indicator": WB["wbRegionalIndicator"],
    "WSegSpace": WB["wbWSegSpace"],
    "Katakana": WB["wbKatakana"],
    "Hebrew_Letter": WB["wbHebrewLetter"],
    "ALetter": WB["wbALetter"],
    "Single_Quote": WB["wbSingleQuote"],
    "Double_Quote": WB["wbDoubleQuote"],
    "MidNumLet": WB["wbMidNumLet"],
    "MidLetter": WB["wbMidLetter"],
    "MidNum": WB["wbMidNum"],
    "Numeric": WB["wbNumeric"],
    "ExtendNumLet": WB["wbExtendNumLet"],
}


def sha256_file(path: Path) -> str:
    return hashlib.sha256(path.read_bytes()).hexdigest()


def verify_sha256(path: Path, expected: str) -> None:
    if not path.is_file():
        raise SystemExit(f"error: missing required file: {path}")
    actual = sha256_file(path)
    if actual != expected:
        raise SystemExit(
            f"error: SHA-256 mismatch for {path}\n"
            f"  expected: {expected}\n"
            f"  actual:   {actual}"
        )


def resolve_typesetting_dir(explicit: str | None) -> tuple[Path, str]:
    if explicit:
        mod_dir = Path(explicit).resolve()
        version = mod_dir.name.split("@", 1)[1] if "@" in mod_dir.name else "unknown"
    else:
        proc = subprocess.run(
            ["go", "list", "-m", "-f", "{{.Dir}}\t{{.Version}}", TYPESETTING_MODULE],
            cwd=REPO_ROOT,
            capture_output=True,
            text=True,
            check=False,
        )
        if proc.returncode != 0:
            raise SystemExit(f"error: go list failed for {TYPESETTING_MODULE}: {proc.stderr.strip()}")
        parts = proc.stdout.strip().split("\t")
        if len(parts) != 2 or not parts[0]:
            raise SystemExit(f"error: unexpected go list output: {proc.stdout!r}")
        mod_dir = Path(parts[0]).resolve()
        version = parts[1]

    for rel, digest in TYPESETTING_SHA256.items():
        verify_sha256(mod_dir / rel, digest)
    return mod_dir, version


def parse_go_array(text: str, name: str) -> list[int]:
    m = re.search(rf"var\s+{re.escape(name)}\s*=\s*\[\d+\]uint(?:8|16)\s*\{{([^}}]*)\}}", text, re.S)
    if not m:
        raise SystemExit(f"error: array {name} not found")
    return [int(x, 0) for x in re.findall(r"0x[0-9a-fA-F]+|\d+", m.group(1))]


def parse_go_consts(text: str, prefix: str, type_name: str) -> dict[int, str]:
    block_m = re.search(r"const\s*\((.*?)\)", text, re.S)
    if not block_m:
        raise SystemExit(f"error: const block for {type_name} not found")
    out: dict[int, str] = {}
    idx = 0
    for raw_line in block_m.group(1).splitlines():
        line = raw_line.split("//", 1)[0].strip()
        if not line:
            continue
        m_shift = re.match(rf"^({re.escape(prefix)}\w*)\s+{re.escape(type_name)}\s*=\s*1\s*<<\s*(\d+)$", line)
        if m_shift:
            out[1 << int(m_shift.group(2))] = m_shift.group(1)
            idx += 1
            continue
        m_iota = re.match(rf"^({re.escape(prefix)}\w*)(?:\s+{re.escape(type_name)}\s*=\s*1\s*<<\s*iota)?$", line)
        if m_iota:
            out[1 << idx] = m_iota.group(1)
            idx += 1
            continue
        raise SystemExit(f"error: unsupported const line in {type_name}: {line!r}")
    return out


def parse_go_enum_iota(text: str, type_name: str) -> dict[int, str]:
    block_m = re.search(r"const\s*\((.*?)\)", text, re.S)
    if not block_m:
        raise SystemExit(f"error: const block for {type_name} not found")
    out: dict[int, str] = {}
    idx = 0
    for raw_line in block_m.group(1).splitlines():
        line = raw_line.split("//", 1)[0].strip()
        if not line:
            continue
        m = re.match(rf"^(\w+)(?:\s+{re.escape(type_name)}\s*=\s*iota)?$", line)
        if not m:
            raise SystemExit(f"error: unsupported enum line in {type_name}: {line!r}")
        out[idx] = m.group(1)
        idx += 1
    return out


def parse_limit(text: str, func_name: str) -> int:
    m = re.search(rf"func\s+{re.escape(func_name)}\s*\(u rune\)\s*uint8\s*\{{\s*if\s*0\s*<=\s*u\s*&&\s*u\s*<\s*(\d+)", text)
    if not m:
        raise SystemExit(f"error: limit not found in {func_name}")
    return int(m.group(1))


def bits4(a: list[int], i: int) -> int:
    return (a[i >> 1] >> ((i & 1) << 2)) & 0xF


def bits2(a: list[int], i: int) -> int:
    return (a[i >> 2] >> ((i & 3) << 1)) & 0x3


def bits1(a: list[int], i: int) -> int:
    return (a[i >> 3] >> (i & 7)) & 0x1


def combine_props(
    gb_raw: list[str],
    ext_pic: list[bool],
    icb_raw: list[str],
    wb_raw: list[str],
    gc_raw: list[str],
) -> tuple[list[int], list[int]]:
    gp_table = [0] * TOTAL_CODEPOINTS
    wb_table = [0] * TOTAL_CODEPOINTS
    ext_pic_count = 0

    for r in range(TOTAL_CODEPOINTS):
        gb = gb_raw[r]
        ep = ext_pic[r]
        icb = icb_raw[r]

        if ep:
            ext_pic_count += 1
            if r < 0x00A9 or r >= PLANE01_LIMIT:
                raise SystemExit(f"error: Extended_Pictographic U+{r:04X} outside [0x00A9, 0x20000)")
            if gb != "Other" or icb != "None":
                raise SystemExit(f"error: unexpected overlap on U+{r:04X}: GB={gb} InCB={icb} ExtPic=true")
            gp_table[r] = GP["gpExtPic"]
        elif gb == "Extend":
            if icb == "Extend":
                gp_table[r] = GP["gpExtend"]
            elif icb == "Linker":
                gp_table[r] = GP["gpExtendLinker"]
            elif icb == "None":
                gp_table[r] = GP["gpExtendNoICB"]
            else:
                raise SystemExit(f"error: unexpected GB=Extend InCB={icb} on U+{r:04X}")
        elif gb == "Other":
            if icb == "Linker":
                gp_table[r] = GP["gpOtherLinker"]
            elif icb == "Consonant":
                gp_table[r] = GP["gpConsonant"]
            elif icb == "None":
                gp_table[r] = GP["gpOther"]
            else:
                raise SystemExit(f"error: unexpected GB=Other InCB={icb} on U+{r:04X}")
        elif gb == "ZWJ":
            if icb != "Extend":
                raise SystemExit(f"error: expected U+{r:04X} (ZWJ) to have InCB=Extend, got {icb}")
            gp_table[r] = GP["gpZWJ"]
        else:
            if icb != "None":
                raise SystemExit(f"error: unexpected GB={gb} InCB={icb} on U+{r:04X}")
            gp_table[r] = GB_NAME_MAP[gb]

        # Word_Break mapping (WB_ExtendFormat & WB_NewlineCRLF split by code point).
        wb = wb_raw[r]
        if wb == "NewlineCRLF":
            if r == 0x000D:
                wb_table[r] = WB["wbCR"]
            elif r == 0x000A:
                wb_table[r] = WB["wbLF"]
            else:
                wb_table[r] = WB["wbNewline"]
        elif wb == "ExtendFormat":
            wb_table[r] = WB["wbZWJ"] if r == 0x200D else WB["wbExtendFormat"]
        elif wb == "Other":
            if gc_raw[r] in CJK_WORD_GCS:
                wb_table[r] = WB["wbCJKWord"]
            else:
                wb_table[r] = WB["wbOther"]
        else:
            wb_table[r] = WB_NAME_MAP[wb]

        if wb_table[r] >= 15 and r >= 0x80:
            raise SystemExit(f"error: non-ASCII rune U+{r:04X} mapped to ASCII-only wordClass {WB_NAMES[wb_table[r]]}")

    if ext_pic_count != 2830:
        raise SystemExit(f"error: Extended_Pictographic count = {ext_pic_count}, want 2830")
    return gp_table, wb_table


def load_typesetting_props(mod_dir: Path) -> tuple[list[int], list[int]]:
    gb_text = (mod_dir / "internal/unicodedata/grapheme_break.go").read_text(encoding="utf-8")
    em_text = (mod_dir / "internal/unicodedata/emojis.go").read_text(encoding="utf-8")
    icb_text = (mod_dir / "internal/unicodedata/indic_conjunct_break.go").read_text(encoding="utf-8")
    wb_text = (mod_dir / "internal/unicodedata/word_break.go").read_text(encoding="utf-8")
    gc_text = (mod_dir / "internal/unicodedata/general_category.go").read_text(encoding="utf-8")

    for name, txt in (
        ("grapheme_break.go", gb_text),
        ("emojis.go", em_text),
        ("indic_conjunct_break.go", icb_text),
        ("word_break.go", wb_text),
        ("general_category.go", gc_text),
    ):
        if f"// Unicode version: {UNICODE_VERSION}" not in txt:
            raise SystemExit(f"error: {name} is not Unicode {UNICODE_VERSION}")

    gb_arr = parse_go_array(gb_text, "gbUint8")
    gb_limit = parse_limit(gb_text, "gbLookup")
    gb_consts = parse_go_consts(gb_text, "GB_", "GraphemeBreak")
    gb_val_to_name = {0: "Other"}
    for i, val in enumerate(sorted(gb_consts)):
        gb_val_to_name[i + 1] = gb_consts[val][3:]

    em_arr = parse_go_array(em_text, "emojiUint8")
    em_limit = parse_limit(em_text, "emojiLookup")

    icb_arr = parse_go_array(icb_text, "indicCBUint8")
    icb_limit = parse_limit(icb_text, "indicCBLookup")
    icb_consts = parse_go_consts(icb_text, "ICB", "IndicConjunctBreak")
    icb_val_to_name = {0: "None"}
    for i, val in enumerate(sorted(icb_consts)):
        icb_val_to_name[i + 1] = icb_consts[val][3:]

    wb_arr16 = parse_go_array(wb_text, "wbUint16")
    wb_arr8 = parse_go_array(wb_text, "wbUint8")
    wb_limit = parse_limit(wb_text, "wbLookup")
    wb_consts = parse_go_consts(wb_text, "WB_", "WordBreak")
    wb_val_to_name = {0: "Other"}
    for i, val in enumerate(sorted(wb_consts)):
        wb_val_to_name[i + 1] = wb_consts[val][3:]

    gc_arr16 = parse_go_array(gc_text, "gcUint16")
    gc_arr8 = parse_go_array(gc_text, "gcUint8")
    gc_limit = parse_limit(gc_text, "gcLookup")
    gc_val_to_name = parse_go_enum_iota(gc_text, "GeneralCategory")

    if re.findall(r"gbUint8\[(\d+)\+", gb_text) != ["1537", "769", "265", "57"]:
        raise SystemExit("error: unexpected gbLookup offsets")
    if "gbBits4(gbUint8[2453:]" not in gb_text:
        raise SystemExit("error: unexpected gbLookup leaf offset")
    if re.findall(r"emojiUint8\[(\d+)", em_text) != ["224", "64"]:
        raise SystemExit("error: unexpected emojiLookup offsets")
    if re.findall(r"indicCBUint8\[(\d+)", icb_text) != ["1329", "657", "249", "57"]:
        raise SystemExit("error: unexpected indicCBLookup offsets")
    if re.findall(r"wbUint8\[(\d+)", wb_text) != ["2466", "930", "226"]:
        raise SystemExit("error: unexpected wbLookup offsets")
    if re.findall(r"gcUint8\[(\d+)", gc_text) != ["6624", "848", "272"]:
        raise SystemExit("error: unexpected gcLookup offsets")

    gb_raw = ["Other"] * TOTAL_CODEPOINTS
    ext_pic = [False] * TOTAL_CODEPOINTS
    icb_raw = ["None"] * TOTAL_CODEPOINTS
    wb_raw = ["Other"] * TOTAL_CODEPOINTS
    gc_raw = ["Unassigned"] * TOTAL_CODEPOINTS

    # Exact verified transcriptions of all five typesetting lookups.
    for u in range(gb_limit):
        # Shifts match gbLookup's 4/3/2/2/2-bit trie levels (leaf index uses u&3).
        s0 = bits4(gb_arr, u >> 13)
        s1 = gb_arr[57 + (s0 << 4) + ((u >> 9) & 15)]
        s2 = gb_arr[265 + (s1 << 3) + ((u >> 6) & 7)]
        s3 = gb_arr[769 + (s2 << 2) + ((u >> 4) & 3)]
        s4 = gb_arr[1537 + (s3 << 2) + ((u >> 2) & 3)]
        gb_raw[u] = gb_val_to_name[bits4(gb_arr[2453:], (s4 << 2) + (u & 3))]

    for u in range(em_limit):
        s0 = bits4(em_arr, u >> 10)
        s1 = em_arr[64 + (s0 << 4) + ((u >> 6) & 15)]
        ext_pic[u] = bits1(em_arr[224:], (s1 << 6) + (u & 63)) == 1

    for u in range(icb_limit):
        s0 = bits4(icb_arr, u >> 13)
        s1 = icb_arr[57 + (s0 << 4) + ((u >> 9) & 15)]
        s2 = icb_arr[249 + (s1 << 3) + ((u >> 6) & 7)]
        s3 = icb_arr[657 + (s2 << 2) + ((u >> 4) & 3)]
        icb_raw[u] = icb_val_to_name[bits2(icb_arr[1329:], (s3 << 4) + (u & 15))]

    for u in range(wb_limit):
        s0 = wb_arr8[u >> 12]
        s1 = wb_arr8[226 + (s0 << 5) + ((u >> 7) & 31)]
        s2 = wb_arr16[(s1 << 3) + ((u >> 4) & 7)]
        s3 = wb_arr8[930 + (s2 << 2) + ((u >> 2) & 3)]
        wb_raw[u] = wb_val_to_name[bits4(wb_arr8[2466:], (s3 << 2) + (u & 3))]

    for u in range(gc_limit):
        s0 = gc_arr8[u >> 12]
        s1 = gc_arr8[272 + (s0 << 4) + ((u >> 8) & 15)]
        s2 = gc_arr16[(s1 << 4) + ((u >> 4) & 15)]
        s3 = gc_arr8[848 + (s2 << 3) + ((u >> 1) & 7)]
        gc_raw[u] = gc_val_to_name[gc_arr8[6624 + (s3 << 1) + (u & 1)]]

    return combine_props(gb_raw, ext_pic, icb_raw, wb_raw, gc_raw)


UCD_VERSION_RE = re.compile(rf"(?i)\bversion\s+{re.escape(UNICODE_VERSION)}\b")


def verify_ucd_readme(readme: Path) -> None:
    readme_text = readme.read_text(encoding="utf-8")
    if not UCD_VERSION_RE.search(readme_text):
        raise SystemExit(f"error: {readme} does not declare version {UNICODE_VERSION}")


def verify_ucd_header(path: Path, stem: str) -> None:
    if not path.is_file():
        raise SystemExit(f"error: missing UCD file: {path}")
    head_lines = path.read_text(encoding="utf-8").splitlines()[:20]
    expected_prefix = f"# {stem}-{UNICODE_VERSION}.txt"
    expected_version_line = f"# Version: {UNICODE_VERSION}"
    if not any(line.strip() == expected_prefix or line.strip() == expected_version_line for line in head_lines):
        raise SystemExit(
            f"error: UCD file {path} header does not declare Unicode {UNICODE_VERSION}"
        )


def verify_ucd_dir(ucd_dir: Path) -> None:
    readme = ucd_dir / "ReadMe.txt"
    if readme.is_file():
        verify_ucd_readme(readme)

    for rel, stem in UCD_FILES:
        verify_ucd_header(ucd_dir / rel, stem)


def parse_ucd_ranges(path: Path, wanted_prop: str | None = None) -> list[tuple[int, int, str]]:
    out: list[tuple[int, int, str]] = []
    for raw_line in path.read_text(encoding="utf-8").splitlines():
        line = raw_line.split("#", 1)[0].strip()
        if not line:
            continue
        fields = [part.strip() for part in line.split(";")]
        if len(fields) < 2:
            continue
        if wanted_prop is not None and fields[1] != wanted_prop:
            continue
        val = fields[2] if wanted_prop is not None else fields[1]
        if ".." in fields[0]:
            lo_s, hi_s = fields[0].split("..", 1)
            lo, hi = int(lo_s, 16), int(hi_s, 16)
        else:
            lo = hi = int(fields[0], 16)
        out.append((lo, hi, val))
    return out


def load_ucd_props(ucd_dir: Path) -> tuple[list[int], list[int]]:
    verify_ucd_dir(ucd_dir)

    gb_raw = ["Other"] * TOTAL_CODEPOINTS
    for lo, hi, val in parse_ucd_ranges(ucd_dir / "auxiliary/GraphemeBreakProperty.txt"):
        for r in range(lo, hi + 1):
            gb_raw[r] = val

    ext_pic = [False] * TOTAL_CODEPOINTS
    for lo, hi, val in parse_ucd_ranges(ucd_dir / "emoji/emoji-data.txt"):
        if val == "Extended_Pictographic":
            for r in range(lo, hi + 1):
                ext_pic[r] = True

    icb_raw = ["None"] * TOTAL_CODEPOINTS
    for lo, hi, val in parse_ucd_ranges(ucd_dir / "DerivedCoreProperties.txt", wanted_prop="InCB"):
        for r in range(lo, hi + 1):
            icb_raw[r] = val

    wb_raw = ["Other"] * TOTAL_CODEPOINTS
    for lo, hi, val in parse_ucd_ranges(ucd_dir / "auxiliary/WordBreakProperty.txt"):
        if val in ("CR", "LF", "Newline"):
            val = "NewlineCRLF"
        elif val in ("Extend", "Format", "ZWJ"):
            val = "ExtendFormat"
        for r in range(lo, hi + 1):
            wb_raw[r] = val

    gc_raw = ["Unassigned"] * TOTAL_CODEPOINTS
    for lo, hi, val in parse_ucd_ranges(ucd_dir / "extracted/DerivedGeneralCategory.txt"):
        for r in range(lo, hi + 1):
            gc_raw[r] = val

    return combine_props(gb_raw, ext_pic, icb_raw, wb_raw, gc_raw)


def build_trie_4bit(values: list[int], default_val: int) -> tuple[list[int], list[int], list[int], list[tuple[int, int, int]]]:
    """Build a (b1=3, b2=4) 3-level 4-bit packed trie over 0x0000..0x1FFFF plus high ranges."""
    leaf_map: dict[bytes, int] = {}
    leaves: list[int] = []
    s1_map: dict[tuple[int, ...], int] = {}
    stage1: list[int] = []
    stage0: list[int] = []

    for base_s0 in range(0, PLANE01_LIMIT, 128):
        block: list[int] = []
        for off_s1 in range(0, 128, 16):
            chunk = values[base_s0 + off_s1 : base_s0 + off_s1 + 16]
            packed = bytearray(8)
            for i, v in enumerate(chunk):
                if v < 0 or v > 14:
                    raise SystemExit(f"error: trie value {v} out of 4-bit range [0, 14] at U+{base_s0+off_s1+i:04X}")
                packed[i >> 1] |= v << ((i & 1) << 2)
            key = bytes(packed)
            idx = leaf_map.get(key)
            if idx is None:
                idx = len(leaf_map)
                leaf_map[key] = idx
                leaves.extend(packed)
            block.append(idx)
        bkey = tuple(block)
        bidx = s1_map.get(bkey)
        if bidx is None:
            bidx = len(s1_map)
            s1_map[bkey] = bidx
            stage1.extend(block)
        stage0.append(bidx)

    if len(s1_map) > 256:
        raise SystemExit(f"error: stage0 overflow ({len(s1_map)} > 256)")
    if len(leaf_map) > 65536:
        raise SystemExit(f"error: stage1 overflow ({len(leaf_map)} > 65536)")

    ranges: list[tuple[int, int, int]] = []
    r = PLANE01_LIMIT
    while r <= MAX_RUNE:
        v = values[r]
        if v == default_val:
            r += 1
            continue
        hi = r
        while hi + 1 <= MAX_RUNE and values[hi + 1] == v:
            hi += 1
        ranges.append((r, hi, v))
        r = hi + 1

    return stage0, stage1, leaves, ranges


def sim_lookup_gp(
    r: int,
    s0: list[int],
    s1: list[int],
    leaf: list[int],
    ranges: list[tuple[int, int, int]],
) -> int:
    if 0 <= r < 0x80:
        if r == 0x0D:
            return GP["gpCR"]
        if r == 0x0A:
            return GP["gpLF"]
        if r < 0x20 or r == 0x7F:
            return GP["gpControl"]
        return GP["gpOther"]
    if 0xAC00 <= r <= 0xD7A3:
        return GP["gpLV"] if (r - 0xAC00) % 28 == 0 else GP["gpLVT"]
    if 0 <= r < PLANE01_LIMIT:
        b = s0[r >> 7]
        l = s1[(b << 3) | ((r >> 4) & 7)]
        v = leaf[(l << 3) | ((r & 15) >> 1)]
        return (v >> ((r & 1) << 2)) & 0xF
    for lo, hi, prop in ranges:
        if r < lo:
            return GP["gpOther"]
        if r <= hi:
            return prop
    return GP["gpOther"]


def sim_lookup_wb(
    r: int,
    ascii_wb: list[int],
    s0: list[int],
    s1: list[int],
    leaf: list[int],
    ranges: list[tuple[int, int, int]],
) -> int:
    if 0 <= r < 0x80:
        return ascii_wb[r]
    if 0 <= r < PLANE01_LIMIT:
        b = s0[r >> 7]
        l = s1[(b << 3) | ((r >> 4) & 7)]
        v = leaf[(l << 3) | ((r & 15) >> 1)]
        return (v >> ((r & 1) << 2)) & 0xF
    for lo, hi, prop in ranges:
        if r < lo:
            return WB["wbOther"]
        if r <= hi:
            return prop
    return WB["wbOther"]


def grapheme_step_breaks(props: list[int]) -> list[bool]:
    """Reference transcription of internal/text/grapheme.go graphemeState.step."""
    started = False
    ri_odd = False
    in_cb = False
    picto = 0
    prev = 0
    breaks: list[bool] = []
    extend_all = (GP["gpExtend"], GP["gpExtendNoICB"], GP["gpExtendLinker"])
    control_all = (GP["gpCR"], GP["gpLF"], GP["gpControl"])
    icb_keep = (GP["gpExtend"], GP["gpExtendLinker"], GP["gpOtherLinker"], GP["gpZWJ"])

    for p in props:
        # Step 1: GB9c
        trig_gb9c = False
        if not in_cb:
            if p in (GP["gpExtendLinker"], GP["gpOtherLinker"]):
                in_cb = True
        else:
            if p in icb_keep:
                pass
            elif p == GP["gpConsonant"]:
                in_cb = False
                trig_gb9c = True
            else:
                in_cb = False

        # Step 2: GB11
        trig_gb11 = False
        if picto == 0:
            if p == GP["gpExtPic"]:
                picto = 1
        elif picto == 1:
            if p in extend_all:
                pass
            elif p == GP["gpZWJ"]:
                picto = 2
            elif p != GP["gpExtPic"]:
                picto = 0
        else:
            if p == GP["gpExtPic"]:
                picto = 1
                trig_gb11 = True
            else:
                picto = 0

        # Step 3: GB12/13
        trig_ri = False
        if p == GP["gpRI"]:
            trig_ri = ri_odd
            ri_odd = not ri_odd
        else:
            ri_odd = False

        # Step 4: boundary decision (never clear persistent sub-states on break).
        if not started:
            started = True
            prev = p
            breaks.append(True)
            continue

        if prev == GP["gpCR"] and p == GP["gpLF"]:
            is_break = False
        elif prev in control_all or p in control_all:
            is_break = True
        elif prev == GP["gpL"] and p in (GP["gpL"], GP["gpV"], GP["gpLV"], GP["gpLVT"]):
            is_break = False
        elif prev in (GP["gpLV"], GP["gpV"]) and p in (GP["gpV"], GP["gpT"]):
            is_break = False
        elif prev in (GP["gpLVT"], GP["gpT"]) and p == GP["gpT"]:
            is_break = False
        elif p in extend_all or p == GP["gpZWJ"]:
            is_break = False
        elif p == GP["gpSpacingMark"]:
            is_break = False
        elif prev == GP["gpPrepend"]:
            is_break = False
        elif trig_gb9c or trig_gb11 or trig_ri:
            is_break = False
        else:
            is_break = True

        prev = p
        breaks.append(is_break)
    breaks.append(True)
    return breaks


def word_step_breaks(runes: list[int], wb_fn, ep_fn) -> list[bool]:
    """Reference transcription of internal/text/word.go wordParserState.step."""
    classes = [wb_fn(r) for r in runes]
    ext_pics = [ep_fn(r) for r in runes]
    ext_set = (WB["wbExtendFormat"], WB["wbZWJ"])
    ah_set = (WB["wbALetter"], WB["wbHebrewLetter"])
    mid_num_let_q = (WB["wbMidNumLet"], WB["wbSingleQuote"])
    nl_set = (WB["wbCR"], WB["wbLF"], WB["wbNewline"])

    def next_eff(pos: int) -> int:
        while pos < len(classes):
            if classes[pos] not in ext_set:
                return classes[pos]
            pos += 1
        return WB["wbOther"]

    started = False
    ri_odd = False
    prev_eff = WB["wbOther"]
    prev_prev_eff = WB["wbOther"]
    prev_raw = WB["wbOther"]
    breaks: list[bool] = []

    for i, (curr, ep) in enumerate(zip(classes, ext_pics)):
        if not started:
            started = True
            prev_eff = curr
            prev_prev_eff = WB["wbOther"]
            prev_raw = curr
            ri_odd = curr == WB["wbRegionalIndicator"]
            breaks.append(True)
            continue

        prev_raw_nl = prev_raw in nl_set
        if prev_raw == WB["wbCR"] and curr == WB["wbLF"]:
            is_break = False
        elif prev_raw_nl:
            is_break = True
        elif curr in nl_set:
            is_break = True
        elif prev_raw == WB["wbZWJ"] and ep:
            is_break = False
        elif prev_raw == WB["wbWSegSpace"] and curr == WB["wbWSegSpace"]:
            is_break = False
        elif curr in ext_set:
            is_break = False
        elif (prev_eff in ah_set or prev_eff == WB["wbNumeric"]) and (curr in ah_set or curr == WB["wbNumeric"]):
            is_break = False
        elif prev_eff in ah_set and (curr == WB["wbMidLetter"] or curr in mid_num_let_q) and next_eff(i + 1) in ah_set:
            is_break = False
        elif prev_prev_eff in ah_set and (prev_eff == WB["wbMidLetter"] or prev_eff in mid_num_let_q) and curr in ah_set:
            is_break = False
        elif prev_eff == WB["wbHebrewLetter"] and curr == WB["wbSingleQuote"]:
            is_break = False
        elif prev_eff == WB["wbHebrewLetter"] and curr == WB["wbDoubleQuote"] and next_eff(i + 1) == WB["wbHebrewLetter"]:
            is_break = False
        elif prev_prev_eff == WB["wbHebrewLetter"] and prev_eff == WB["wbDoubleQuote"] and curr == WB["wbHebrewLetter"]:
            is_break = False
        elif prev_prev_eff == WB["wbNumeric"] and (prev_eff == WB["wbMidNum"] or prev_eff in mid_num_let_q) and curr == WB["wbNumeric"]:
            is_break = False
        elif prev_eff == WB["wbNumeric"] and (curr == WB["wbMidNum"] or curr in mid_num_let_q) and next_eff(i + 1) == WB["wbNumeric"]:
            is_break = False
        elif prev_eff == WB["wbKatakana"] and curr == WB["wbKatakana"]:
            is_break = False
        elif (prev_eff in ah_set or prev_eff in (WB["wbNumeric"], WB["wbKatakana"], WB["wbExtendNumLet"])) and curr == WB["wbExtendNumLet"]:
            is_break = False
        elif prev_eff == WB["wbExtendNumLet"] and (curr in ah_set or curr in (WB["wbNumeric"], WB["wbKatakana"])):
            is_break = False
        elif curr == WB["wbRegionalIndicator"] and ri_odd:
            is_break = False
        else:
            is_break = True

        if curr in ext_set and not prev_raw_nl:
            prev_raw = curr
        else:
            prev_prev_eff = prev_eff
            prev_eff = curr
            prev_raw = curr
            if curr == WB["wbRegionalIndicator"]:
                ri_odd = not ri_odd
            else:
                ri_odd = False
        breaks.append(is_break)
    breaks.append(True)
    return breaks


def parse_break_test(path: Path) -> list[tuple[list[int], list[bool]]]:
    cases: list[tuple[list[int], list[bool]]] = []
    for raw_line in path.read_text(encoding="utf-8").splitlines():
        line = raw_line.split("#", 1)[0].strip()
        if not line:
            continue
        tokens = line.split()
        runes: list[int] = []
        breaks: list[bool] = []
        for idx, tok in enumerate(tokens):
            if idx % 2 == 0:
                if tok not in ("÷", "×"):
                    raise SystemExit(f"error: bad break token {tok!r} in {path}: {raw_line}")
                breaks.append(tok == "÷")
            else:
                runes.append(int(tok, 16))
        if len(breaks) != len(runes) + 1:
            raise SystemExit(f"error: mismatched tokens in {path}: {raw_line}")
        cases.append((runes, breaks))
    return cases


def verify_tables(
    gp_table: list[int],
    wb_table: list[int],
    gp_s0: list[int],
    gp_s1: list[int],
    gp_leaf: list[int],
    gp_high: list[tuple[int, int, int]],
    ascii_wb: list[int],
    wb_s0: list[int],
    wb_s1: list[int],
    wb_leaf: list[int],
    wb_high: list[tuple[int, int, int]],
    mod_dir: Path | None,
) -> tuple[int, int]:
    ep_count = 0
    for r in range(TOTAL_CODEPOINTS):
        got_gp = sim_lookup_gp(r, gp_s0, gp_s1, gp_leaf, gp_high)
        if got_gp != gp_table[r]:
            raise SystemExit(f"error: gp table mismatch at U+{r:04X}: got {got_gp}, want {gp_table[r]}")
        got_ep = 0x00A9 <= r < PLANE01_LIMIT and got_gp == GP["gpExtPic"]
        want_ep = gp_table[r] == GP["gpExtPic"]
        if got_ep != want_ep:
            raise SystemExit(f"error: extPic derivation mismatch at U+{r:04X}")
        if got_ep:
            ep_count += 1
        got_wb = sim_lookup_wb(r, ascii_wb, wb_s0, wb_s1, wb_leaf, wb_high)
        if got_wb != wb_table[r]:
            raise SystemExit(f"error: wb table mismatch at U+{r:04X}: got {got_wb}, want {wb_table[r]}")

    if ep_count != 2830:
        raise SystemExit(f"error: derived Extended_Pictographic count = {ep_count}, want 2830")

    for bad in (-1, -128, -2147483648, 0x110000, 0x7FFFFFFF):
        if sim_lookup_gp(bad, gp_s0, gp_s1, gp_leaf, gp_high) != GP["gpOther"]:
            raise SystemExit(f"error: out-of-range gp lookup failed for {bad}")
        if sim_lookup_wb(bad, ascii_wb, wb_s0, wb_s1, wb_leaf, wb_high) != WB["wbOther"]:
            raise SystemExit(f"error: out-of-range wb lookup failed for {bad}")

    gb_cases_n = 0
    wb_cases_n = 0
    if mod_dir is not None:
        gb_path = mod_dir / "segmenter/test/GraphemeBreakTest.txt"
        wb_path = mod_dir / "segmenter/test/WordBreakTest.txt"
        verify_sha256(gb_path, TYPESETTING_TEST_SHA256["segmenter/test/GraphemeBreakTest.txt"])
        verify_sha256(wb_path, TYPESETTING_TEST_SHA256["segmenter/test/WordBreakTest.txt"])

        gb_cases = parse_break_test(gb_path)
        for runes, want in gb_cases:
            props = [sim_lookup_gp(r, gp_s0, gp_s1, gp_leaf, gp_high) for r in runes]
            got = grapheme_step_breaks(props)
            if got != want:
                cps = " ".join(f"{r:04X}" for r in runes)
                raise SystemExit(f"error: GraphemeBreakTest failed for [{cps}]: got {got}, want {want}")
        gb_cases_n = len(gb_cases)

        wb_fn = lambda r: sim_lookup_wb(r, ascii_wb, wb_s0, wb_s1, wb_leaf, wb_high)
        ep_fn = lambda r: 0x00A9 <= r < PLANE01_LIMIT and sim_lookup_gp(r, gp_s0, gp_s1, gp_leaf, gp_high) == GP["gpExtPic"]
        wb_cases = parse_break_test(wb_path)
        for runes, want in wb_cases:
            got = word_step_breaks(runes, wb_fn, ep_fn)
            if got != want:
                cps = " ".join(f"{r:04X}" for r in runes)
                raise SystemExit(f"error: WordBreakTest failed for [{cps}]: got {got}, want {want}")
        wb_cases_n = len(wb_cases)

    return gb_cases_n, wb_cases_n


def format_int_array(name: str, length: int, elem_type: str, values: list[int], per_line: int, hex_width: int = 0) -> list[str]:
    lines = [f"var {name} = [{length}]{elem_type}{{"]
    for i in range(0, len(values), per_line):
        chunk = values[i : i + per_line]
        if hex_width > 0:
            items = ", ".join(f"0x{v:0{hex_width}x}" for v in chunk)
        else:
            items = ", ".join(str(v) for v in chunk)
        lines.append(f"\t{items},")
    lines.append("}")
    return lines


def render_go(
    mod_version: str,
    gp_s0: list[int],
    gp_s1: list[int],
    gp_leaf: list[int],
    gp_high: list[tuple[int, int, int]],
    ascii_wb: list[int],
    wb_s0: list[int],
    wb_s1: list[int],
    wb_leaf: list[int],
    wb_high: list[tuple[int, int, int]],
) -> bytes:
    lines = [
        "// Code generated by internal/gen/uax29_tables.py; DO NOT EDIT.",
        f"// Source: Unicode {UNICODE_VERSION} UAX #29 properties via {TYPESETTING_MODULE}@{mod_version}.",
        "// Copyright © 1991–2026 Unicode, Inc. Unicode License v3 (SPDX: Unicode-3.0).",
        "",
        "package text",
        "",
        "type graphemeProp uint8",
        "",
        "const (",
    ]
    for i, name in enumerate(GP_NAMES):
        if i == 0:
            lines.append(f"\t{name} graphemeProp = iota")
        else:
            lines.append(f"\t{name}")
    lines.extend([
        ")",
        "",
        "type graphemeHighRange struct {",
        "\tlo, hi rune",
        "\tprop   graphemeProp",
        "}",
        "",
    ])
    lines.extend(format_int_array("graphemeStage0", len(gp_s0), "uint8", gp_s0, 16))
    lines.append("")
    lines.extend(format_int_array("graphemeStage1", len(gp_s1), "uint16", gp_s1, 16))
    lines.append("")
    lines.extend(format_int_array("graphemeLeaf", len(gp_leaf), "uint8", gp_leaf, 16, hex_width=2))
    lines.append("")
    lines.append(f"var graphemeHighRanges = [{len(gp_high)}]graphemeHighRange{{")
    for lo, hi, prop in gp_high:
        lines.append(f"\t{{0x{lo:05X}, 0x{hi:05X}, {GP_NAMES[prop]}}},")
    lines.extend([
        "}",
        "",
        "// lookupGraphemeProp returns the Unicode 18.0.0 grapheme classification for r.",
        "func lookupGraphemeProp(r rune) graphemeProp {",
        "\tif uint32(r) < 0x80 {",
        "\t\tswitch {",
        "\t\tcase r == '\\r':",
        "\t\t\treturn gpCR",
        "\t\tcase r == '\\n':",
        "\t\t\treturn gpLF",
        "\t\tcase r < 0x20 || r == 0x7F:",
        "\t\t\treturn gpControl",
        "\t\tdefault:",
        "\t\t\treturn gpOther",
        "\t\t}",
        "\t}",
        "\tif r >= 0xAC00 && r <= 0xD7A3 {",
        "\t\tif (r-0xAC00)%28 == 0 {",
        "\t\t\treturn gpLV",
        "\t\t}",
        "\t\treturn gpLVT",
        "\t}",
        "\tif uint32(r) < 0x20000 {",
        "\t\tb := graphemeStage0[r>>7]",
        "\t\tl := graphemeStage1[(int(b)<<3)|int((r>>4)&7)]",
        "\t\tv := graphemeLeaf[(int(l)<<3)|int((r&15)>>1)]",
        "\t\treturn graphemeProp((v >> (uint(r&1) << 2)) & 0xF)",
        "\t}",
        "\tfor _, rg := range graphemeHighRanges {",
        "\t\tif r < rg.lo {",
        "\t\t\treturn gpOther",
        "\t\t}",
        "\t\tif r <= rg.hi {",
        "\t\t\treturn rg.prop",
        "\t\t}",
        "\t}",
        "\treturn gpOther",
        "}",
        "",
        "type wordClass uint8",
        "",
        "const (",
    ])
    for i, name in enumerate(WB_NAMES):
        if i == 0:
            lines.append(f"\t{name} wordClass = iota")
        else:
            lines.append(f"\t{name}")
    lines.extend([
        ")",
        "",
        "type wordHighRange struct {",
        "\tlo, hi rune",
        "\tcls    wordClass",
        "}",
        "",
        f"var asciiWordClass = [{len(ascii_wb)}]wordClass{{",
    ])
    for i in range(0, len(ascii_wb), 8):
        chunk = ", ".join(WB_NAMES[v] for v in ascii_wb[i : i + 8])
        lines.append(f"\t{chunk},")
    lines.extend(["}", ""])
    lines.extend(format_int_array("wordStage0", len(wb_s0), "uint8", wb_s0, 16))
    lines.append("")
    lines.extend(format_int_array("wordStage1", len(wb_s1), "uint16", wb_s1, 16))
    lines.append("")
    lines.extend(format_int_array("wordLeaf", len(wb_leaf), "uint8", wb_leaf, 16, hex_width=2))
    lines.append("")
    lines.append(f"var wordHighRanges = [{len(wb_high)}]wordHighRange{{")
    for lo, hi, cls in wb_high:
        lines.append(f"\t{{0x{lo:05X}, 0x{hi:05X}, {WB_NAMES[cls]}}},")
    lines.extend([
        "}",
        "",
        "// lookupWordClassNonASCII returns the Unicode 18.0.0 word class for non-ASCII r.",
        "func lookupWordClassNonASCII(r rune) wordClass {",
        "\tif uint32(r) < 0x20000 {",
        "\t\tb := wordStage0[r>>7]",
        "\t\tl := wordStage1[(int(b)<<3)|int((r>>4)&7)]",
        "\t\tv := wordLeaf[(int(l)<<3)|int((r&15)>>1)]",
        "\t\treturn wordClass((v >> (uint(r&1) << 2)) & 0xF)",
        "\t}",
        "\tfor _, rg := range wordHighRanges {",
        "\t\tif r < rg.lo {",
        "\t\t\treturn wbOther",
        "\t\t}",
        "\t\tif r <= rg.hi {",
        "\t\t\treturn rg.cls",
        "\t\t}",
        "\t}",
        "\treturn wbOther",
        "}",
        "",
    ])

    raw = "\n".join(lines).encode("utf-8")
    return subprocess.check_output(["gofmt"], input=raw)


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--typesetting-dir", help="Explicit path to locked github.com/go-text/typesetting module")
    parser.add_argument("--ucd-dir", help="Path to official Unicode 18.0.0 UCD directory (always cross-checked against typesetting)")
    parser.add_argument("--check", action="store_true", help="Verify OUT_FILE matches generated bytes without writing")
    args = parser.parse_args()

    mod_dir, mod_version = resolve_typesetting_dir(args.typesetting_dir)
    ts_gp, ts_wb = load_typesetting_props(mod_dir)

    if args.ucd_dir:
        ucd_dir = Path(args.ucd_dir).resolve()
        ucd_gp, ucd_wb = load_ucd_props(ucd_dir)
        for r in range(TOTAL_CODEPOINTS):
            if ucd_gp[r] != ts_gp[r]:
                raise SystemExit(
                    f"error: UCD vs typesetting grapheme mismatch at U+{r:04X}: "
                    f"ucd={GP_NAMES[ucd_gp[r]]} typesetting={GP_NAMES[ts_gp[r]]}"
                )
            if ucd_wb[r] != ts_wb[r]:
                raise SystemExit(
                    f"error: UCD vs typesetting word mismatch at U+{r:04X}: "
                    f"ucd={WB_NAMES[ucd_wb[r]]} typesetting={WB_NAMES[ts_wb[r]]}"
                )
        gp_table, wb_table = ucd_gp, ucd_wb
    else:
        gp_table, wb_table = ts_gp, ts_wb

    # Fold ASCII and Hangul fast-path values to default 0 inside the grapheme trie
    # so stage0/stage1/leaf stay minimal and every stored nibble is in [0, 14].
    gp_trie_src = list(gp_table)
    for r in range(0x80):
        gp_trie_src[r] = GP["gpOther"]
    for r in range(0xAC00, 0xD7A4):
        gp_trie_src[r] = GP["gpOther"]

    ascii_wb = wb_table[:0x80]
    wb_trie_src = list(wb_table)
    for r in range(0x80):
        wb_trie_src[r] = WB["wbOther"]

    gp_s0, gp_s1, gp_leaf, gp_high = build_trie_4bit(gp_trie_src, GP["gpOther"])
    wb_s0, wb_s1, wb_leaf, wb_high = build_trie_4bit(wb_trie_src, WB["wbOther"])

    gb_n, wb_n = verify_tables(
        gp_table, wb_table,
        gp_s0, gp_s1, gp_leaf, gp_high,
        ascii_wb, wb_s0, wb_s1, wb_leaf, wb_high,
        mod_dir,
    )

    generated = render_go(
        mod_version,
        gp_s0, gp_s1, gp_leaf, gp_high,
        ascii_wb, wb_s0, wb_s1, wb_leaf, wb_high,
    )

    if args.check:
        if not OUT_FILE.is_file():
            raise SystemExit(f"error: {OUT_FILE} does not exist")
        if OUT_FILE.read_bytes() != generated:
            raise SystemExit(f"error: {OUT_FILE} is out of date; run python3 internal/gen/uax29_tables.py")
        print(
            f"OK: {OUT_FILE.relative_to(REPO_ROOT)} up to date "
            f"(gp={len(gp_s0)+len(gp_s1)*2+len(gp_leaf)}B+{len(gp_high)}r, "
            f"wb={len(wb_s0)+len(wb_s1)*2+len(wb_leaf)}B+{len(wb_high)}r+128B, "
            f"tests: GB={gb_n} WB={wb_n})"
        )
        return

    OUT_FILE.write_bytes(generated)
    print(
        f"wrote {OUT_FILE.relative_to(REPO_ROOT)} "
        f"(gp={len(gp_s0)+len(gp_s1)*2+len(gp_leaf)}B+{len(gp_high)}r, "
        f"wb={len(wb_s0)+len(wb_s1)*2+len(wb_leaf)}B+{len(wb_high)}r+128B, "
        f"tests: GB={gb_n} WB={wb_n})"
    )


if __name__ == "__main__":
    main()
