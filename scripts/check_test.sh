#!/usr/bin/env bash
# Exercise the format and path gates in a disposable repository.
set -euo pipefail
cd "$(dirname "$0")/.."
work=$(mktemp -d "${TMPDIR:-/tmp}/ambi-check-test.XXXXXX")
trap 'rm -rf "$work"' EXIT
mkdir "$work/scripts"
cp scripts/check-docs.sh "$work/scripts/"
# Extract just the format gate. Never run the build matrix from this test.
sed -n '/^[[:space:]]*unformatted=/,/^[[:space:]]*if .*gofmt needed:/p' scripts/check.sh >"$work/format"
cd "$work"
git init -q
mkdir "folder space"
printf 'package example\n' >"folder space/中文.go"
git add -- "folder space/中文.go"
printf 'package example\n' >./-flag.go
printf 'package example\n' >'file[1].go'
printf 'package example\n' >'file1.go'
touch COM0 COM10 LPT10 AUXiliary .config 'space inside.md'
"$BASH" scripts/check-docs.sh
"$BASH" -eo pipefail format

printf 'package example;var n=1\n' >'file[1].go'
if "$BASH" -eo pipefail format >log || ! grep -Fxq 'file[1].go' log; then
	echo "format gate missed an unformatted literal path" >&2
	exit 1
fi
printf 'package example\n' >'file[1].go'
printf 'package\n' >'folder space/中文.go'
if "$BASH" -eo pipefail format >log 2>&1 || ! grep -Fq 'folder space/中文.go' log; then
	echo "format gate lost a gofmt error" >&2
	exit 1
fi

mkdir -p 'bad./sub' 'bad /sub' 'aUx.dir/sub'
touch 'bad./sub/f' 'bad /sub/f' 'aUx.dir/sub/f' 'end.' 'end ' 'prn' 'nUl.md' 'CON.tar.gz' '中、文'
git add -- 'CON.tar.gz'
for n in 1 2 3 4 5 6 7 8 9; do touch "CoM$n.txt" "lpt$n"; done
if "$BASH" scripts/check-docs.sh >log; then
	echo "path gate accepted invalid names" >&2
	exit 1
fi
for path in 'bad./sub/f' 'bad /sub/f' 'aUx.dir/sub/f' 'end.' 'end ' prn nUl.md CON.tar.gz '中、文' CoM*.txt lpt?; do
	grep -Fxq "$path" log || { echo "missing path: $path" >&2; exit 1; }
done
echo "check gate tests: ok"
