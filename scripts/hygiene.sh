#!/bin/sh
# Checks that the tracked files under the paths given (the whole tree by default) carry nothing of one homelab
# (deployment.md, "Hygiene check"). It lists each match of the generic rules and fails when there is one:
#
#   - a home path, /Users/<name>/ or /home/<name>/, other than the placeholder user and the Homebrew prefix
#     (linuxbrew);
#   - a tailnet name, <name>.ts.net, other than one below example.ts.net;
#   - a GitHub URL of the owner of the module path in go.mod to a repository other than the module's own.
#
# The rules name no one: the owner and the repository come from go.mod. The patterns are built from parts, so that
# this file does not match them itself.
#
# A private denylist adds the owner's own terms. It is never committed: the check reads the file named by
# ATC_HYGIENE_DENYLIST or, when that variable is unset, ${XDG_CONFIG_HOME:-$HOME/.config}/codeatc/hygiene-denylist if
# it exists. ATC_HYGIENE_DENYLIST set to the empty string runs the generic rules only. A denylist inside the repository
# is refused. Each line of the file is a Perl regular expression, matched case-insensitively against each line of each
# tracked text file; blank lines and lines starting with # are ignored. A line starting with ! is an allow pattern:
# its matches are removed from a line before the deny patterns run. The module path from go.mod is always allowed.
# A denylist match is reported by the rule's line number in the denylist, never by the text it matched, so that the
# output (a CI log, say) does not publish the terms.
set -eu

cd "$(git rev-parse --show-toplevel)"
[ "$#" -gt 0 ] || set -- .

module=$(awk '$1 == "module" { print $2; exit }' go.mod)
owner=$(printf '%s\n' "$module" | cut -d/ -f2)
repo=$(printf '%s\n' "$module" | cut -d/ -f3)
if [ -z "$owner" ] || [ -z "$repo" ]; then
	echo "hygiene: go.mod names no module of the form <host>/<owner>/<repository>" >&2
	exit 2
fi

name='[A-Za-z0-9._-]+'
dot='[.]'
home_re="/(Users|home)/$name"
tailnet_re="([A-Za-z0-9-]+$dot)+ts${dot}net"
github="github${dot}com"
repo_re="(https?://$github/|git@$github:|ssh://git@$github/)$owner/$name"

# matches RULE REGEX PATH... prints "file:line: rule: match" for every match, case ignored.
matches() {
	rule=$1 re=$2
	shift 2
	git grep -I -n -o -i -E -e "$re" -- "$@" | awk -v rule="$rule" '{
		match($0, /^[^:]*:[0-9]+:/)
		print substr($0, 1, RLENGTH) " " rule ": " substr($0, RLENGTH + 1)
	}' || true
}

found=$(
	{
		matches home "$home_re" "$@" | awk '{
			n = split($NF, part, "/")
			if (part[3] != "user" && part[3] != "linuxbrew") print
		}'
		matches tailnet "$tailnet_re" "$@" | awk '{
			host = tolower($NF)
			if (host != "example.ts.net" && host !~ /[.]example[.]ts[.]net$/) print
		}'
		matches repository "$repo_re" "$@" | awk -v repo="$repo" '{
			n = split($NF, part, "/")
			name = tolower(part[n])
			sub(/[.]git$/, "", name)
			if (name != tolower(repo)) print
		}'
	} | sort -t: -k1,1 -k2,2n
)

# The private denylist, if any.
if [ "${ATC_HYGIENE_DENYLIST+set}" = set ]; then
	denylist=$ATC_HYGIENE_DENYLIST
else
	denylist="${XDG_CONFIG_HOME:-$HOME/.config}/codeatc/hygiene-denylist"
	[ -f "$denylist" ] || denylist=
fi
if [ -n "$denylist" ]; then
	if [ ! -f "$denylist" ] || [ ! -r "$denylist" ]; then
		echo "hygiene: the denylist $denylist is not a readable file" >&2
		exit 2
	fi
	top=$(pwd -P)
	dir=$(cd "$(dirname "$denylist")" && pwd -P)
	case "$dir/" in
	"$top"/*)
		echo "hygiene: the denylist must live outside the repository, not in $dir" >&2
		exit 2
		;;
	esac
	denied=$(git ls-files -z -- "$@" | perl -e '
		use strict;
		use warnings;
		my ($list, $module) = @ARGV;
		open(my $fh, "<", $list) or die "hygiene: cannot read the denylist: $!\n";
		my (@allow, @deny);
		while (my $rule = <$fh>) {
			$rule =~ s/\r?\n\z//;
			next if $rule =~ /^\s*(#|$)/;
			if ($rule =~ s/^!//) { push @allow, qr/$rule/i } else { push @deny, [$., qr/$rule/i] }
		}
		close $fh;
		my $own = qr/github[.]com[:\/]\Q$module\E\b/i;
		local $/ = "\0";
		while (my $file = <STDIN>) {
			chomp $file;
			next if -l $file || !-f $file || -B $file;
			open(my $in, "<", $file) or next;
			local $/ = "\n";
			while (my $line = <$in>) {
				$line =~ s/$own//g;
				$line =~ s/$_//g for @allow;
				for my $d (@deny) {
					print "$file:$.: denylist: rule $d->[0]\n" if $line =~ $d->[1];
				}
			}
			close $in;
		}
	' "$denylist" "$owner/$repo")
	found=$(printf '%s\n%s\n' "$found" "$denied" | sed '/^$/d' | sort -t: -k1,1 -k2,2n)
fi

rules="the generic rules"
[ -z "$denylist" ] || rules="the generic rules and the private denylist"
if [ -n "$found" ]; then
	printf '%s\n' "$found"
	echo "hygiene: $(printf '%s\n' "$found" | wc -l | tr -d ' ') matches of $rules (deployment.md, \"Hygiene check\")" >&2
	exit 1
fi
echo "hygiene: no match of $rules in $*"
