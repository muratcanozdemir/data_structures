# One entry point for what the README lists. Run `make help`.
.PHONY: help test test-py test-go check book fuzz-seeds cover map ci

help: ## list the targets
	@grep -E '^[a-z-]+:.*##' $(MAKEFILE_LIST) | sed 's/:.*## /\t/'

test: test-py test-go ## all tests

test-py: ## Python tests, including the book's examples
	python3 -m unittest discover -t . -s tests

test-go: ## Go tests with the race detector
	cd capstone && go test -race ./...

check: ## what CI checks besides tests: format, vet and the package map (staticcheck runs in CI only)
	cd capstone && test -z "$$(gofmt -l .)" && go vet ./... && go run ./cmd/pkgmap | diff -u ../doc/packages.md - \
		&& go run ./cmd/pkgmap -js | diff -u ../doc/map-data.js - \
		|| { echo 'doc/packages.md or doc/map-data.js is stale: run make map'; false; }

map: ## rewrite doc/packages.md and the map page's data from the packages' imports and comments
	cd capstone && go run ./cmd/pkgmap > ../doc/packages.md && go run ./cmd/pkgmap -js > ../doc/map-data.js

cover: ## test coverage of each Go package
	cd capstone && go test -cover ./... | sed -nE 's|^ok[[:space:]]+[^[:space:]]+/capstone/(\S+).*coverage: ([0-9.]+)%.*|\2% \1|p' | sort -n

ci: check test ## what CI runs that can run here: checks, then every test, fuzz seeds included

book: ## preview the book
	mdbook serve --open

fuzz-seeds: ## run every fuzz target on its seed inputs only
	cd capstone && go test -run '^Fuzz' ./...
