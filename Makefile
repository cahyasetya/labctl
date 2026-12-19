VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null)

.PHONY: run build test integration check fmt

run:
	go run ./cmd/labctl

build:
	go build -ldflags "-X main.version=$(VERSION)" -o bin/labctl ./cmd/labctl

test:
	go test -race ./...

# Needs Docker and the catalog's ports free.
integration:
	go test -tags integration -count=1 -v -p 1 -timeout 20m ./internal/compose ./internal/backend

fmt:
	gofmt -w .

# Everything CI runs.
check:
	@test -z "$$(gofmt -l .)" || { echo "needs gofmt:"; gofmt -l .; exit 1; }
	go vet ./...
	go test -race ./...
	go build ./...
