.PHONY: run build test check fmt

run:
	go run ./cmd/labctl

build:
	go build -o bin/labctl ./cmd/labctl

test:
	go test -race ./...

fmt:
	gofmt -w .

# Everything CI runs.
check:
	@test -z "$$(gofmt -l .)" || { echo "needs gofmt:"; gofmt -l .; exit 1; }
	go vet ./...
	go test -race ./...
	go build ./...
