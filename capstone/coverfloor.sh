#!/bin/sh
# Reads the output of `go test -cover` and fails if a package is covered less
# than its floor: DEFAULT below, or the number beside its name in
# coverage-floors.txt. A package that is tested better than its floor says so,
# so that the floor can be raised and never slips back.
#
#   go test -cover ./... | ./coverfloor.sh
set -eu
DEFAULT=60
dir=$(dirname "$0")
awk -v default_floor="$DEFAULT" -v file="$dir/coverage-floors.txt" '
	BEGIN {
		while ((getline line < file) > 0) {
			if (line ~ /^#/ || line ~ /^[ \t]*$/) continue
			split(line, f, " ")
			floor[f[1]] = f[2]
		}
	}
	$1 == "ok" && match($0, /coverage: [0-9.]+%/) {
		pct = substr($0, RSTART + 10, RLENGTH - 11) + 0
		name = $2
		sub(/^.*\/capstone\//, "", name)
		want = (name in floor) ? floor[name] : default_floor
		if (pct < want) { printf "%s: %.1f%% is below its floor of %s%%\n", name, pct, want; bad = 1 }
		else if (name in floor && pct >= want + 10) printf "%s: %.1f%%, its floor of %s%% can be raised\n", name, pct, want
	}
	END { exit bad }
' 
