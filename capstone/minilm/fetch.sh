#!/bin/sh
# Downloads all-MiniLM-L6-v2 (Apache 2.0, about 90 MB) at one fixed revision and
# checks it. Usage: minilm/fetch.sh [directory], by default data/minilm.
set -eu
revision=1110a243fdf4706b3f48f1d95db1a4f5529b4d41
base=https://huggingface.co/sentence-transformers/all-MiniLM-L6-v2/resolve/$revision
dir=${1:-data/minilm}
mkdir -p "$dir"
cd "$dir"
for file in model.safetensors vocab.txt; do
	[ -f "$file" ] || curl -sSfL -o "$file" "$base/$file"
done
sha256sum -c - <<'SUMS'
53aa51172d142c89d9012cce15ae4d6cc0ca6895895114379cacb4fab128d9db  model.safetensors
07eced375cec144d27c900241f3e339478dec958f92fddbc551f295c992038a3  vocab.txt
SUMS
