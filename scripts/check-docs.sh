#!/usr/bin/env bash
# Fast docs-only gate: D1841 module-zip path check, Markdown conflict markers,
# DECISIONS.md anchor uniqueness, and relative .md link existence across Markdown files.
set -euo pipefail
cd "$(dirname "$0")/.."

# Module zips reject paths that golang.org/x/mod/module.CheckFilePath rejects,
# which breaks go mod download for importers. Mirror its character rule: ASCII
# letters, digits and !#$%&()+,-.=@[]^_{}~ or space; non-ASCII only letters, so
# CJK punctuation such as 、 or （ is not allowed (D1841).
# Check every path component for Windows device names (even with an
# extension) and trailing dots or spaces.
badpaths=$(git ls-files -z --cached --others --exclude-standard |
	perl -0 -CSD -ne '
		chomp;
		print "$_\n" if m{[^\p{L}0-9!#\$%&()+,\-.=\@\[\]^_{}~ /]}
			|| m{(?:\A|/)(?:CON|PRN|AUX|NUL|COM[1-9]|LPT[1-9])(?:\.|/|\z)}i
			|| m{[. ](?:/|\z)};
	')
if [[ -n $badpaths ]]; then
	echo "file names not allowed in Go module zips:"
	echo "$badpaths"
	exit 1
fi

# Check all tracked and untracked Markdown files for conflict markers, duplicate
# anchors in docs/DECISIONS.md, and broken relative .md links.
{ git ls-files -z '*.md' && git ls-files -z --others --exclude-standard '*.md'; } 2>/dev/null |
	perl -0 -e '
		use strict;
		use warnings;
		use File::Basename qw(dirname);
		use File::Spec;

		my @all_md;
		my %seen_path;
		while (<STDIN>) {
			chomp;
			next if $_ eq "" || $seen_path{$_}++;
			next unless -f $_;
			push @all_md, $_;
		}

		my $failed = 0;

		# 1. Conflict markers outside fenced code blocks.
		for my $file (@all_md) {
			open my $fh, "<:raw", $file or die "open $file: $!";
			my $fence = "";
			my $line_no = 0;
			while (my $line = <$fh>) {
				$line_no++;
				if ($line =~ /^\s*(```+|~~~+)/) {
					my $marker = substr($1, 0, 1);
					if ($fence eq "") {
						$fence = $marker;
					} elsif ($fence eq $marker) {
						$fence = "";
					}
					next;
				}
				next if $fence ne "";
				if ($line =~ /^(<{7} |>{7} )/) {
					print STDERR "$file:$line_no: leftover git conflict marker\n";
					$failed = 1;
				}
			}
			close $fh;
		}

		# 2. Unique anchor IDs in docs/DECISIONS.md.
		if (-f "docs/DECISIONS.md") {
			open my $fh, "<:raw", "docs/DECISIONS.md" or die "open docs/DECISIONS.md: $!";
			my %anchors;
			my $line_no = 0;
			while (my $line = <$fh>) {
				$line_no++;
				while ($line =~ /<a id="([^"]+)"><\/a>/g) {
					my $id = $1;
					if (exists $anchors{$id}) {
						print STDERR "docs/DECISIONS.md:$line_no: duplicate anchor id \"$id\" (first at line $anchors{$id})\n";
						$failed = 1;
					} else {
						$anchors{$id} = $line_no;
					}
				}
			}
			close $fh;
		}

		# 3. Relative .md links across Markdown files.
		for my $file (@all_md) {
			open my $fh, "<:raw", $file or die "open $file: $!";
			my $dir = dirname($file);
			my $fence = "";
			my $line_no = 0;
			while (my $line = <$fh>) {
				$line_no++;
				if ($line =~ /^\s*(```+|~~~+)/) {
					my $marker = substr($1, 0, 1);
					if ($fence eq "") {
						$fence = $marker;
					} elsif ($fence eq $marker) {
						$fence = "";
					}
					next;
				}
				next if $fence ne "";
				my $clean = $line;
				$clean =~ s/`[^`]*`//g;
				while ($clean =~ /\[[^\]]*\]\(([^)\s]+)\)/g) {
					my $href = $1;
					next if $href =~ m{^(?:https?://|mailto:|file://|<)};
					my ($target) = split(/#/, $href, 2);
					next if !defined($target) || $target eq "";
					next unless $target =~ /\.md$/;
					my $resolved = File::Spec->catfile($dir, $target);
					unless (-e $resolved) {
						print STDERR "$file:$line_no: broken doc link: $href\n";
						$failed = 1;
					}
				}
			}
			close $fh;
		}

		exit($failed ? 1 : 0);
	'

echo "check-docs: ok"
