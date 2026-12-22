# Adding to the capstone

`make ci` runs what CI runs that can run here: format, vet, the package map and every test. `make help` lists the rest.

## Before writing a helper

Look in the shared packages first, and use or extend what is there. [doc/packages.md](doc/packages.md) lists every package and how many others build on it, so the shared ones stand out. Among them are `serve` (config, keys, running servers, a local server for a demo), `jsonhttp` (JSON calls and replies), `backoff` (spacing out retries), `breaker` (leaving alone what keeps failing), `gobs` (gob to bytes and back), `record` (framed logs, sealed files), and `disk` (the filesystem and its faults). Look again before you open the pull request: a helper written early may have a twin by then.

## A new capstone

1. **The package** goes in `capstone/<name>/`, standard library only. Start its file with a package comment whose first sentence says what it is (`// Package lru is a cache that ...`). The package map is made from that sentence.
2. **Tests** go beside it. Run them with `-race`. A parser, a decoder, or anything that reads bytes it did not write also gets a `Fuzz` target: CI finds every `Fuzz` function by itself and runs it weekly.
3. **A command**, if it runs as a server, goes in `capstone/cmd/<name>/` and uses `serve`.
4. **The book page** goes in `doc/<name>.md`, and an entry in `doc/SUMMARY.md`. Include code from the package with `{{#include ../capstone/<name>/file.go:anchor}}` and mark the lines with `// ANCHOR: anchor` and `// ANCHOR_END: anchor`. The tests check that every link, include and anchor resolves, and that every package appears in some page.
5. **The README** gets a row in the capstone table, and `doc/introduction.md` the new count. `tests/test_docs.py` checks that they agree.
6. **The package map** is regenerated with `make map`. It also rewrites `doc/map-data.js`, which draws the map page. CI fails if either differs from the code.

## Checks

| What | Where |
|---|---|
| `gofmt`, `go vet`, `staticcheck`, the package map | CI `check` job, in `ci.yml`. `staticcheck` runs there only. |
| Python tests, book examples and links | `make test-py` |
| Go tests with `-race` | CI `test` job, split into groups that run side by side. Its run summary has a table of coverage per package, and a package below 60% fails, unless `capstone/coverage-floors.txt` names a lower floor for it. |
| Correctness lab, TLA+ spec, transport | CI `lab`, `spec`, `transport` jobs |
| New inputs for each `Fuzz` target | CI `Fuzz` workflow, Mondays |
| Speed against another revision | `Benchmarks` workflow, run by hand with a `base`; `cmd/benchcmp` compares the medians |

A pull request that touches only `doc/` skips the Go jobs, and one that touches only `capstone/` skips the Python tests. The book is still built when either changes, because it includes code from both. A push to `main` runs everything.
