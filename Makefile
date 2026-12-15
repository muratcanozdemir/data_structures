# One entry point for what the README lists. Run `make help`.
.PHONY: help test test-py test-go check book fuzz-seeds

help: ## list the targets
	@grep -E '^[a-z-]+:.*##' $(MAKEFILE_LIST) | sed 's/:.*## /\t/'

test: test-py test-go ## all tests

test-py: ## Python tests, including the book's examples
	python3 -m unittest discover -t . -s tests

test-go: ## Go tests with the race detector
	cd capstone && go test -race ./...

check: ## what CI checks besides tests: format and vet (staticcheck runs in CI only)
	cd capstone && test -z "$$(gofmt -l .)" && go vet ./...

book: ## preview the book
	mdbook serve --open

fuzz-seeds: ## run every fuzz target on its seed inputs only
	cd capstone && go test -run '^Fuzz' ./...
