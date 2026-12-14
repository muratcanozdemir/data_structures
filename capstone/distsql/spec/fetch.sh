#!/bin/sh
# Downloads the TLA+ tools (MIT, about 2 MB) at one release and checks them.
# Usage: distsql/spec/fetch.sh [directory], by default data/tlc.
set -eu
dir=${1:-data/tlc}
mkdir -p "$dir"
cd "$dir"
[ -f tla2tools.jar ] || curl -sSfL -o tla2tools.jar \
	https://github.com/tlaplus/tlaplus/releases/download/v1.7.4/tla2tools.jar
echo '936a262061c914694dfd669a543be24573c45d5aa0ff20a8b96b23d01e050e88  tla2tools.jar' | sha256sum -c -
