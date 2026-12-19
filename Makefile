.PHONY: run build test integration check fmt

run:
	go run ./cmd/labctl

build:
	go build -o bin/labctl ./cmd/labctl

test:
	go test -race ./...

# Needs Docker and a free port 5432.
integration:
	go test -tags integration -count=1 -v -run Postgres ./internal/compose

fmt:
	gofmt -w .

# Everything CI runs.
check:
	@test -z "$$(gofmt -l .)" || { echo "needs gofmt:"; gofmt -l .; exit 1; }
	go vet ./...
	go test -race ./...
	go build ./...
