.PHONY: check build test

STATICCHECK ?= $(shell command -v staticcheck 2>/dev/null || { gb="$$(go env GOBIN)"; [ -n "$$gb" ] && [ -x "$$gb/staticcheck" ] && echo "$$gb/staticcheck"; } || { gp="$$(go env GOPATH | cut -d: -f1)"; [ -n "$$gp" ] && [ -x "$$gp/bin/staticcheck" ] && echo "$$gp/bin/staticcheck"; })

check:
	@unformatted="$$(gofmt -l .)" || exit $$?; \
	if [ -n "$$unformatted" ]; then \
		echo "Files not gofmt-formatted:" >&2; \
		echo "$$unformatted" >&2; \
		exit 1; \
	fi
	go vet ./...
	CGO_ENABLED=0 go build -o /dev/null ./cmd/forkbox
	go test -race -count=1 ./...
	@if [ -n "$(STATICCHECK)" ]; then \
		"$(STATICCHECK)" ./...; \
	fi

build:
	@mkdir -p dist
	CGO_ENABLED=0 go build -trimpath -o dist/forkbox ./cmd/forkbox

test:
	go test -race -count=1 ./...
