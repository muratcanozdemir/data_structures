#!/bin/sh
# Model checks the specification, then replays through it what the Go shards did
# in the correctness lab. Needs Java, Go and distsql/spec/fetch.sh's download.
# Usage, from capstone/: distsql/spec/check.sh [all]
# "all" adds the configurations with moving keys, which take far longer.
set -eu
spec=$(cd "$(dirname "$0")" && pwd)
jar=$(cd "$spec/../.." && pwd)/data/tlc/tla2tools.jar
work=$(mktemp -d)
trap 'rm -rf "${work:?}"' EXIT

# tlc <directory> <configuration> <module> [option...]
tlc() {
	(
		cd "$1"
		config=$2 module=$3
		shift 3
		java -XX:+UseParallelGC -Xss16m -cp "$jar" tlc2.TLC -metadir "$work/states" \
			-config "$config" "$@" "$module" >"$work/log" 2>&1
	) || {
		cat "$work/log"
		exit 1
	}
}

models='writes skew'
[ "${1-}" != all ] || models="$models spare-skew moves-writes moves-skew"
for model in $models; do
	tlc "$spec" "MC-$model.cfg" MC.tla -workers auto
	echo "model $model: $(grep 'distinct states found' "$work/log" | tail -1)"
done

(cd "$spec/../.." && TLA_TRACES="$work/traces" go test ./lab -count=1 \
	-run '^(TestDistributedSQL|TestSplittingShards)$')
for trace in "$work"/traces/*/; do
	cp "$spec/Shard.tla" "$spec/Trace.tla" "$spec/Trace.cfg" "$trace"
	tlc "$trace" Trace.cfg Trace.tla -workers 1
	echo "trace $(basename "$trace"): $(grep -c '^\[kind' "$trace/Run.tla") events"
done
