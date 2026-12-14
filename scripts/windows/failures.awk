# Prints the failures in a result.log of scripts/windows/vm-test.sh: for
# each failed test its "--- FAIL" line and the output it wrote under -v,
# and the first lines of a crash, each under the "### package" line.
#
#   LC_ALL=C awk -f scripts/windows/failures.awk last-result.log

/^### / {
	pkg = $0
	shown = 0
	crash = 0
	current = ""
	split("", out)
	next
}
crash {
	if (crash++ <= 60) print
	next
}
/^(panic: |fatal error: |Exception 0x)/ {
	if (!shown++) print pkg
	print
	crash = 1
	next
}
/^=== / {
	current = $3
	next
}
/^ *--- FAIL: / {
	if (!shown++) print pkg
	print
	printf "%s", out[$3]
	next
}
/^ *--- (PASS|SKIP): / {
	delete out[$3]
	next
}
current != "" {
	out[current] = out[current] $0 "\n"
}
