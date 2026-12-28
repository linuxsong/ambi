"""Generate the number controls' locale tables from Unicode CLDR 49."""

import argparse
import hashlib
import io
import json
from pathlib import Path
import subprocess
import sys
import tarfile
import urllib.request

sys.dont_write_bytecode = True

from date_locale import locale_aliases, locale_parts, sync_go_outputs

INTERNAL_DIR = Path(__file__).resolve().parents[1]


CLDR = "96e54b273d2da4ec6fbad350ba19ff23fa24a588"
CLDR_JSON = "a4b67247b446fd51b475991017a2481911210c60"
COVERAGE = f"https://raw.githubusercontent.com/unicode-org/cldr/{CLDR}/common/properties/coverageLevels.txt"
ARCHIVE = f"https://codeload.github.com/unicode-org/cldr-json/tar.gz/{CLDR_JSON}"
COVERAGE_SHA256 = "73c6f3e924d948c3191742c17c1ead2341ae51ba83976fb68c3fb1b605033bb8"
ARCHIVE_SHA256 = "8523bc8590bbb45b27b317258f2f9ccfe9a32d38829e56d69333df42f200e536"


def checked_input(url, path, digest):
    if path is None:
        with urllib.request.urlopen(url) as response:
            data = response.read()
    else:
        data = path.read_bytes()
    actual = hashlib.sha256(data).hexdigest()
    if actual != digest:
        raise ValueError(f"unexpected CLDR input digest for {path or url}: {actual}")
    return data


def modern_locales(coverage):
    result = set()
    for line in coverage.decode().splitlines():
        fields = [item.strip() for item in line.split("#", 1)[0].split(";")]
        if len(fields) > 1 and fields[1] == "modern":
            result.add(fields[0].replace("_", "-"))
    return result


def inputs(archive):
    supplemental = {}
    numbers = {}
    with tarfile.open(fileobj=io.BytesIO(archive), mode="r|gz") as files:
        for item in files:
            parts = item.name.split("/", 2)
            if len(parts) != 3 or parts[1] != "cldr-json" or not item.isfile():
                continue
            package, kind, *name = parts[2].split("/")
            if package == "cldr-core" and kind == "supplemental" and name[0] in (
                "likelySubtags.json", "parentLocales.json"
            ):
                data = json.load(files.extractfile(item))["supplemental"]
                supplemental[name[0][:-5]] = data[name[0][:-5]]
            if package == "cldr-numbers-full" and kind == "main" and len(name) == 2 and name[1] == "numbers.json":
                locale, _ = name
                numbers[locale] = json.load(files.extractfile(item))["main"][locale]["numbers"]
    return supplemental, numbers


def parse_grouping(pattern):
    int_part = pattern.split(";")[0].split(".")[0]
    groups = [len(part) for part in int_part.split(",")[1:]]
    if not groups:
        return 3, 3
    primary = groups[-1]
    secondary = groups[-2] if len(groups) >= 2 else primary
    return primary, secondary


def number_resource(data):
    symbols = data["symbols-numberSystem-latn"]
    pattern = data["decimalFormats-numberSystem-latn"]["standard"]
    primary, secondary = parse_grouping(pattern)
    min_grouping = int(data["minimumGroupingDigits"])
    return symbols["decimal"], symbols["group"], primary, secondary, min_grouping


def number_tables(numbers, modern, supplemental):
    likely = supplemental["likelySubtags"]
    profiles = {}
    locales = {}
    for tag in sorted(numbers):
        language, script, _ = locale_parts(tag, likely)
        if f"{language}-{script}" not in modern:
            if language not in modern or script != locale_parts(language, likely)[1]:
                continue
        row = number_resource(numbers[tag])
        locales[tag] = profiles.setdefault(row, len(profiles))

    aliases = locale_aliases(locales, supplemental)

    # Normalize to lowercase lookup keys matching Go's NumberSymbols.
    full_map = {tag.lower(): index for tag, index in aliases.items()}
    default_profile = full_map["en"]

    def runtime_lookup(table, tag):
        cur = tag.lower()
        while cur:
            if cur in table:
                return table[cur]
            cur = cur.rpartition("-")[0]
        return default_profile

    # Prune entries whose runtime dash-truncation fallback already yields the
    # same profile, checking longest tags first so intermediate ancestors stay
    # intact whenever a descendant depends on them.
    pruned = dict(full_map)
    for tag in sorted(full_map, key=lambda k: (-k.count("-"), -len(k), k)):
        if tag == "en":
            continue
        want = pruned.pop(tag)
        if runtime_lookup(pruned, tag) != want:
            pruned[tag] = want

    for tag, want in full_map.items():
        got = runtime_lookup(pruned, tag)
        if got != want:
            raise AssertionError(f"pruning broke lookup for {tag}: got {got}, want {want}")

    profile_list = list(profiles)
    if len(profile_list) > 256:
        raise ValueError("too many CLDR number profiles for uint8 index")

    declarations = [
        f"// {len(locales)} modern locales share {len(profile_list)} number profiles.",
        "var numberProfiles = [...]NumberFormat{",
    ]
    for dec, grp, primary, secondary, min_grouping in profile_list:
        declarations.append(
            f"\t{{{literal(dec)}, {literal(grp)}, {primary}, {secondary}, {min_grouping}}},"
        )
    declarations.extend(("}", "", "var numberLocales = [...]numberLocaleProfile{"))
    for key in sorted(pruned):
        declarations.append(f"\t{{{literal(key)}, {pruned[key]}}},")
    declarations.extend(("}", "", f"const defaultNumberProfile = {default_profile}"))
    return declarations


def literal(value):
    return json.dumps(value, ensure_ascii=False)


def render_go(pkg, declarations):
    source = [
        "// Code generated by internal/gen/number_locale.py; DO NOT EDIT.",
        "// Source: Unicode CLDR 49 latn number symbols, decimal patterns, and supplemental data.",
        "// Copyright © 1991–2026 Unicode, Inc. Unicode License v3 (SPDX: Unicode-3.0).",
        f"package {pkg}",
        "",
        *declarations,
        "",
    ]
    return subprocess.check_output(["gofmt"], input="\n".join(source).encode())


def main(
    argv=None,
    *,
    out_dir=None,
    coverage_sha256=COVERAGE_SHA256,
    archive_sha256=ARCHIVE_SHA256,
):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--archive", type=Path, help="local copy of the pinned cldr-json archive")
    parser.add_argument("--coverage", type=Path, help="local copy of the pinned coverageLevels.txt")
    parser.add_argument("--check", action="store_true", help="verify generated files are up to date without writing")
    args = parser.parse_args(argv)
    modern = modern_locales(checked_input(COVERAGE, args.coverage, coverage_sha256))
    supplemental, numbers = inputs(checked_input(ARCHIVE, args.archive, archive_sha256))
    root = INTERNAL_DIR if out_dir is None else Path(out_dir)
    targets = [
        (root / "localedata" / "number_locale_gen.go", render_go("localedata", number_tables(numbers, modern, supplemental))),
    ]
    sync_go_outputs(targets, args.check, "python3 -B internal/gen/number_locale.py")


if __name__ == "__main__":
    main()
