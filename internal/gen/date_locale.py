"""Generate the date controls' locale tables from Unicode CLDR 49."""

import argparse
import hashlib
import io
import json
from pathlib import Path
import re
import subprocess
import sys
import tarfile
import urllib.request

sys.dont_write_bytecode = True

INTERNAL_DIR = Path(__file__).resolve().parents[1]


CLDR = "96e54b273d2da4ec6fbad350ba19ff23fa24a588"
CLDR_JSON = "a4b67247b446fd51b475991017a2481911210c60"
COVERAGE = f"https://raw.githubusercontent.com/unicode-org/cldr/{CLDR}/common/properties/coverageLevels.txt"
ARCHIVE = f"https://codeload.github.com/unicode-org/cldr-json/tar.gz/{CLDR_JSON}"
COVERAGE_SHA256 = "73c6f3e924d948c3191742c17c1ead2341ae51ba83976fb68c3fb1b605033bb8"
ARCHIVE_SHA256 = "8523bc8590bbb45b27b317258f2f9ccfe9a32d38829e56d69333df42f200e536"

WEEKDAYS = ("sun", "mon", "tue", "wed", "thu", "fri", "sat")
WIDTHS = ("wide", "abbreviated", "narrow", "short")
CONTEXTS = ("format", "stand-alone")
MONTHS = tuple(str(n) for n in range(1, 13))
FIELDS = ("year", "month", "day", "hour", "minute", "second", "dayperiod")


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
    calendars = {}
    fields = {}
    selected_files = {"ca-gregorian.json": calendars, "dateFields.json": fields}
    with tarfile.open(fileobj=io.BytesIO(archive), mode="r|gz") as files:
        for item in files:
            parts = item.name.split("/", 2)
            if len(parts) != 3 or parts[1] != "cldr-json" or not item.isfile():
                continue
            package, kind, *name = parts[2].split("/")
            if package == "cldr-core" and kind == "supplemental" and name[0] in (
                "likelySubtags.json", "parentLocales.json", "weekData.json", "timeData.json"
            ):
                data = json.load(files.extractfile(item))["supplemental"]
                supplemental[name[0][:-5]] = data[name[0][:-5]]
            if package == "cldr-dates-full" and kind == "main" and len(name) == 2 and name[1] in selected_files:
                locale, filename = name
                selected_files[filename][locale] = json.load(files.extractfile(item))["main"][locale]["dates"]
    return supplemental, calendars, fields


def locale_parts(tag, likely):
    language, *rest = tag.split("-")
    script = next((part for part in rest if len(part) == 4 and part.isalpha()), "")
    region = next((part for part in rest if len(part) == 2 or len(part) == 3 and part.isdigit()), "")
    if not script:
        base = likely.get(language, "und-Zzzz-001")
        script = likely.get(f"{language}-{region}", base).split("-")[1]
    return language, script, region


def date_resources(calendar, fields):
    gregorian = calendar["calendars"]["gregorian"]
    available = gregorian["dateTimeFormats"]["availableFormats"]
    fields = fields["fields"]
    yield from (available["yMd"], gregorian["dateFormats"]["full"], available["yMMMM"])
    yield from (available[key] for key in ("hm", "hms", "Hm", "Hms"))
    day_periods = gregorian["dayPeriods"]["format"]["abbreviated"]
    yield day_periods["am"]
    yield day_periods["pm"]
    yield from (fields[key]["displayName"] for key in FIELDS)
    yield fields["day"]["relative-type-0"]
    yield fields["month"]["relative-type--1"]
    yield fields["month"]["relative-type-1"]
    yield from (gregorian["eras"][key]["1"] for key in ("eraNames", "eraAbbr", "eraNarrow"))
    for context in CONTEXTS:
        for width in WIDTHS[:-1]:  # CLDR defines no short month width.
            yield from (gregorian["months"][context][width][key] for key in MONTHS)
        for width in WIDTHS:
            yield from (gregorian["days"][context][width][key] for key in WEEKDAYS)


def locale_aliases(locales, supplemental):
    likely = supplemental["likelySubtags"]
    parents = supplemental["parentLocales"]["parentLocale"]
    aliases = dict(locales)

    def resolve(tag):
        while tag:
            if tag in aliases:
                return aliases[tag]
            if tag in parents:
                tag = parents[tag]
                continue
            language, script, region = locale_parts(tag, likely)
            if tag == f"{language}-{region}":
                full = f"{language}-{script}-{region}"
                if full in aliases:
                    return aliases[full]
                if f"{language}-{script}" in aliases:
                    return aliases[f"{language}-{script}"]
            tag = tag.rpartition("-")[0]
        return aliases["en"]

    for tag in sorted(parents):
        aliases.setdefault(tag, resolve(tag))

    # Include parent-only tags (pt-FR) as well as explicit resources
    # (zh-Hans-SG). Drop a script only when the region infers it.
    for tag, profile in list(aliases.items()):
        language, script, region = locale_parts(tag, likely)
        short = f"{language}-{region}" if region else language
        full = f"{language}-{script}-{region}" if region else f"{language}-{script}"
        if tag == short:
            aliases.setdefault(full, profile)
        elif tag == full and locale_parts(short, likely)[1] == script:
            aliases.setdefault(short, profile)

    # Infer regional scripts only after all parent and resource aliases
    # are present, independently of the order of likely subtags.
    for tag in sorted(likely):
        language, _, region = locale_parts(tag, likely)
        if region and tag == f"{language}-{region}" and language in locales:
            aliases.setdefault(tag, resolve(tag))
    return aliases


def date_tables(calendars, fields, modern, supplemental):
    likely = supplemental["likelySubtags"]
    profiles = {}
    strings = {}
    locales = {}
    for tag in sorted(calendars):
        language, script, _ = locale_parts(tag, likely)
        if f"{language}-{script}" not in modern:
            if language not in modern or script != locale_parts(language, likely)[1]:
                continue
        row = tuple(strings.setdefault(s, len(strings)) for s in date_resources(calendars[tag], fields[tag]))
        locales[tag] = profiles.setdefault(row, len(profiles))

    # Keep the raw CLDR string indexes stable. Point the two 12-hour
    # slots at complete patterns, counting runs outside quoted literals.
    raw = list(strings)
    rows = []
    for profile in profiles:
        row = list(profile)
        for index in (3, 4):  # Time12, Time12Seconds
            pattern = raw[row[index]]
            periods = re.findall(r"a+|b+|B+", re.sub(r"'[^']*'", " ", pattern))
            if len(periods) > 1:
                raise ValueError(f"multiple day periods in {pattern!r}")
            if not periods:
                row[index] = strings.setdefault(pattern + "\u202fa", len(strings))
        rows.append(row)

    aliases = locale_aliases(locales, supplemental)
    declarations = ["const dateStrings ="]
    offsets = [0]
    values = list(strings)
    for index, value in enumerate(values):
        declarations.append(f"\t{literal(value)}" + (" +" if index + 1 < len(values) else ""))
        offsets.append(offsets[-1] + len(value.encode()))
    if len(strings) > 1 << 16 or len(profiles) > 1 << 16:
        raise ValueError("too many CLDR date strings or profiles for uint16 indexes")
    declarations.extend(("", "var dateStringOffsets = [...]uint32{"))
    declarations.extend(array_rows(offsets))
    declarations.extend(("}", "", f"// {len(locales)} modern Gregorian locales share {len(profiles)} date profiles.",
                         "var dateProfiles = [...][dateResourceCount]uint16{"))
    for row in rows:
        declarations.append("\t{")
        declarations.extend(array_rows(row, indent="\t\t"))
        declarations.append("\t},")
    declarations.extend(("}", "", "var dateLocales = [...]localeProfile{"))
    for key, index in sorted(aliases.items(), key=lambda item: item[0].lower()):
        declarations.append(f"\t{{{literal(key.lower())}, {index}}},")
    declarations.extend(("}", "", f"const defaultDateProfile DateData = {aliases['en']}"))
    return declarations


def preference_tables(calendars, supplemental):
    likely = supplemental["likelySubtags"]
    languages = {tag.split("-")[0] for tag in calendars} - {"und"}
    first_days = supplemental["weekData"]["firstDay"]
    hours = supplemental["timeData"]
    territories = (first_days.keys() | hours.keys()) - {key for key in first_days if "-alt-" in key}
    declarations = ["var territoryPreferences = [...]territoryPreference{"]
    for territory in sorted(territories, key=str.lower):
        day = WEEKDAYS.index(first_days.get(territory, first_days["001"]))
        hour = hours.get(territory, hours["001"])["_preferred"]
        cycle = {"h": 12, "K": 12, "H": 24, "k": 24}[hour]
        declarations.append(f"\t{{{literal(territory.lower())}, {day}, {cycle}}},")
    declarations.extend(("}", "", "var likelyTerritories = [...]likelyTerritory{"))
    for tag, value in sorted(likely.items(), key=lambda item: item[0].lower()):
        language, separator, script = tag.partition("-")
        if language in languages and (not separator or len(script) == 4 and script.isalpha()):
            territory = value.split("-")[2].lower()
            declarations.append(f"\t{{{literal(tag.lower())}, {literal(territory)}}},")
    declarations.append("}")
    return declarations


def literal(value):
    return json.dumps(value, ensure_ascii=False)


def array_rows(values, indent="\t"):
    for start in range(0, len(values), 16):
        yield indent + ", ".join(str(value) for value in values[start:start + 16]) + ","


def render_go(pkg, declarations):
    source = ["// Code generated by internal/gen/date_locale.py; DO NOT EDIT.",
              "// Source: Unicode CLDR 49 Gregorian dates, date fields, and supplemental data.",
              "// Copyright © 1991–2026 Unicode, Inc. Unicode License v3 (SPDX: Unicode-3.0).",
              f"package {pkg}", "", *declarations, ""]
    return subprocess.check_output(["gofmt"], input="\n".join(source).encode())


def sync_go_outputs(targets, check, regen_cmd):
    if check:
        errors = []
        for out_path, generated in targets:
            if not out_path.is_file():
                errors.append(f"{out_path} does not exist")
            elif out_path.read_bytes() != generated:
                errors.append(f"{out_path} is out of date")
        if errors:
            raise SystemExit("error: " + "; ".join(errors) + "\nrun " + regen_cmd)
        names = ", ".join(str(out_path) for out_path, _ in targets)
        print(f"OK: {names} up to date")
        return
    for out_path, generated in targets:
        out_path.parent.mkdir(parents=True, exist_ok=True)
        out_path.write_bytes(generated)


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
    supplemental, calendars, fields = inputs(checked_input(ARCHIVE, args.archive, archive_sha256))
    root = INTERNAL_DIR if out_dir is None else Path(out_dir)
    targets = [
        (root / "cldr" / "date_locale_gen.go", render_go("cldr", date_tables(calendars, fields, modern, supplemental))),
        (root / "localedata" / "preferences_gen.go", render_go("localedata", preference_tables(calendars, supplemental))),
    ]
    sync_go_outputs(targets, args.check, "python3 -B internal/gen/date_locale.py")


if __name__ == "__main__":
    main()
