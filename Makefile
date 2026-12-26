.PHONY: check build test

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

build:
	@mkdir -p dist
	CGO_ENABLED=0 go build -trimpath -o dist/forkbox ./cmd/forkbox

test:
	go test -race -count=1 ./...
