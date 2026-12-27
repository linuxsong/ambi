#!/usr/bin/env bash
# The missing-Notify gate (D2082). Under AMBI_VERIFY_NOTIFY=1, examples and
# loads must pass, and the ui failures must be exactly the list in
# $AMBI_TEST_NOTIFY_KNOWN. A new failure fails the gate, and so does a listed
# test that passes or does not run, so the list can only shrink.
#   scripts/verify-notify.sh
set -euo pipefail
cd "$(dirname "$0")/.."
if [[ ${_AMBI_TEST_ENV_READY:-} != 1 ]]; then
	_ambi_env=$(scripts/test.sh env -sh) || exit 1
	eval "$_ambi_env"
	unset _ambi_env
fi
known=$AMBI_TEST_NOTIFY_KNOWN
skip=$AMBI_TEST_NOTIFY_SKIP
work=$(mktemp -d "${TMPDIR:-/tmp}/ambi-notify.XXXXXX")
trap 'rm -rf "$work"' EXIT

pre_pkgs=()
for d in examples internal/loads; do
	if [[ -d $d ]]; then
		pre_pkgs[${#pre_pkgs[@]}]="./$d/..."
	fi
done
if [[ ${#pre_pkgs[@]} -gt 0 ]]; then
	AMBI_VERIFY_NOTIFY=1 go test -count=1 "${pre_pkgs[@]}" || exit 1
fi
if [[ ! -d ui ]]; then
	echo "verify-notify: ./ui not present, skipped"
	exit 0
fi

rc=0
AMBI_VERIFY_NOTIFY=1 go test -json -count=1 -skip "$skip" ./ui >"$work/ui.json" || rc=$?
# Exit 1 is expected only for a complete run with failing tests. Check the
# event stream before comparing the failure list, even if the list is empty.
if ! perl -MJSON::PP -COE -e '
	use strict;
	my (%running, $result, $failed, $passed);
	while (<STDIN>) {
		my $event = decode_json($_);
		my ($action, $test) = @$event{qw(Action Test)};
		next if $action eq "build-output";
		die "unexpected package or build failure\n" if $event->{FailedBuild} || ($event->{Package} // "") ne "github.com/linuxsong/ambi/ui";
		die "event after package result\n" if defined $result;
		die "abnormal test exit\n" if ($event->{Output} // "") =~ /^(panic: |fatal error: |signal: |exit status )/;
		if ($action eq "run") {
			$running{$test}++;
		} elsif ($action =~ /^(pass|fail|skip)$/) {
			if (!defined $test) {
				$result = $action;
				next;
			}
			die "unexpected result for $test\n" unless $running{$test};
			delete $running{$test} if --$running{$test} == 0;
			$failed = 1 if $action eq "fail";
			$passed = 1 if $action eq "pass";
			print "$action $test\n";
		}
	}
	die "unfinished tests: ", join(", ", sort keys %running), "\n" if %running;
	die "no passing tests\n" unless $passed;
	die "missing or inconsistent package result\n" unless defined $result &&
		($failed ? $result eq "fail" && $ARGV[0] == 1 : $result eq "pass" && $ARGV[0] == 0);
' "$rc" <"$work/ui.json" >"$work/events"; then
	echo "verify-notify: the ui run did not complete (go test exit $rc):" >&2
	sed -n 's/.*"Output":"\(.*\)\\n".*/\1/p' "$work/ui.json" | grep -E 'panic|fatal error|cannot|undefined|FAIL|timed out' | sed -n 1,20p >&2
	exit 1
fi
sed -n 's/^fail //p' "$work/events" | sort -u >"$work/failed"
sed -n 's/^pass //p' "$work/events" | sort -u >"$work/passed"
sed '/^#/d; /^[[:space:]]*$/d' "$known" | sort -u >"$work/known"

ok=1
new=$(comm -13 "$work/known" "$work/failed")
if [[ -n $new ]]; then
	ok=0
	echo "verify-notify: new failures under AMBI_VERIFY_NOTIFY=1:"
	echo "$new" | sed 's/^/  /'
fi
gone=$(comm -23 "$work/known" "$work/failed")
if [[ -n $gone ]]; then
	ok=0
	fixed=$(echo "$gone" | comm -12 - "$work/passed")
	missing=$(echo "$gone" | comm -23 - "$work/passed")
	if [[ -n $fixed ]]; then
		echo "verify-notify: known failures that now pass; remove them from $known:"
		echo "$fixed" | sed 's/^/  /'
	fi
	if [[ -n $missing ]]; then
		echo "verify-notify: known failures that did not run (renamed or removed?):"
		echo "$missing" | sed 's/^/  /'
	fi
fi
[[ $ok == 1 ]] || exit 1
echo "verify-notify: ok ($(wc -l <"$work/failed" | tr -d ' ') known ui failures, $(wc -l <"$work/passed" | tr -d ' ') passed)"
